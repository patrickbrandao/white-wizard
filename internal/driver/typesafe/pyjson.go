package typesafe

import "unicode/utf8"

// scanResult is what pyScan found in a body.
type scanResult struct {
	// msg and pos are CPython's json.JSONDecodeError (msg and the index in
	// characters); msg "" means the text is JSON as json.loads reads it.
	msg string
	pos int
	// nonFinite: the text has NaN, Infinity or -Infinity, which json.loads
	// accepts and the API refuses later (spec 006 16.8).
	nonFinite bool
	// deep: the nesting went past scanMaxDepth and the scan stopped there.
	deep bool
}

// scanMaxDepth bounds the recursion: past it the body is refused by the
// nesting rule (64 levels) anyway, after the credential.
const scanMaxDepth = 1000

// pyScan reads b as CPython's json.loads does (the API is FastAPI: the
// 422 json_invalid carries the decoder's message and position; observed on
// 2026-12-12 for "{bad": "Expecting property name enclosed in double
// quotes" at 1). The other messages follow CPython 3.13's json/decoder.py
// and scanner.py (not conferred against the real API).
func pyScan(b []byte) scanResult {
	s := &pyScanner{b: b}
	i := s.ws(0)
	i, ok := s.value(i, 0)
	if !ok {
		return s.result()
	}
	if s.deep {
		return scanResult{deep: true, nonFinite: s.nonFinite}
	}
	if i = s.ws(i); i < len(b) {
		s.fail("Extra data", i)
	}
	return s.result()
}

type pyScanner struct {
	b         []byte
	msg       string
	at        int // byte offset of the error
	nonFinite bool
	deep      bool
}

func (s *pyScanner) result() scanResult {
	if s.msg == "" {
		return scanResult{nonFinite: s.nonFinite, deep: s.deep}
	}
	// CPython reports the index in characters of the decoded text.
	return scanResult{msg: s.msg, pos: utf8.RuneCount(s.b[:s.at]), nonFinite: s.nonFinite}
}

func (s *pyScanner) fail(msg string, at int) (int, bool) {
	s.msg, s.at = msg, at
	return at, false
}

func (s *pyScanner) ws(i int) int {
	for i < len(s.b) && (s.b[i] == ' ' || s.b[i] == '\t' || s.b[i] == '\n' || s.b[i] == '\r') {
		i++
	}
	return i
}

func (s *pyScanner) lit(i int, word string) bool {
	return len(s.b)-i >= len(word) && string(s.b[i:i+len(word)]) == word
}

// value scans one JSON value at i and returns the offset after it.
func (s *pyScanner) value(i, depth int) (int, bool) {
	if i >= len(s.b) {
		return s.fail("Expecting value", i)
	}
	switch c := s.b[i]; {
	case c == '"':
		return s.str(i)
	case c == '{':
		return s.object(i, depth)
	case c == '[':
		return s.array(i, depth)
	case c == 'n' && s.lit(i, "null"):
		return i + 4, true
	case c == 't' && s.lit(i, "true"):
		return i + 4, true
	case c == 'f' && s.lit(i, "false"):
		return i + 5, true
	case c == 'N' && s.lit(i, "NaN"):
		s.nonFinite = true
		return i + 3, true
	case c == 'I' && s.lit(i, "Infinity"):
		s.nonFinite = true
		return i + 8, true
	case c == '-' && s.lit(i, "-Infinity"):
		s.nonFinite = true
		return i + 9, true
	}
	if j := number(s.b, i); j > i {
		return j, true
	}
	return s.fail("Expecting value", i)
}

// number is the end of the number at i (scanner.py NUMBER_RE), or i.
func number(b []byte, i int) int {
	j := i
	if j < len(b) && b[j] == '-' {
		j++
	}
	switch {
	case j < len(b) && b[j] == '0':
		j++
	case j < len(b) && b[j] >= '1' && b[j] <= '9':
		for j < len(b) && isDigit(b[j]) {
			j++
		}
	default:
		return i
	}
	if j+1 < len(b) && b[j] == '.' && isDigit(b[j+1]) {
		j += 2
		for j < len(b) && isDigit(b[j]) {
			j++
		}
	}
	if j < len(b) && (b[j] == 'e' || b[j] == 'E') {
		k := j + 1
		if k < len(b) && (b[k] == '+' || b[k] == '-') {
			k++
		}
		if k < len(b) && isDigit(b[k]) {
			for k < len(b) && isDigit(b[k]) {
				k++
			}
			j = k
		}
	}
	return j
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHex(c byte) bool {
	return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// str scans the string that opens at i.
func (s *pyScanner) str(i int) (int, bool) {
	for j := i + 1; j < len(s.b); j++ {
		switch c := s.b[j]; {
		case c == '"':
			return j + 1, true
		case c < 0x20:
			return s.fail("Invalid control character at", j)
		case c == '\\':
			if j+1 >= len(s.b) {
				return s.fail("Unterminated string starting at", i)
			}
			switch e := s.b[j+1]; e {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				j++
			case 'u':
				if j+5 >= len(s.b) || !isHex(s.b[j+2]) || !isHex(s.b[j+3]) || !isHex(s.b[j+4]) || !isHex(s.b[j+5]) {
					return s.fail("Invalid \\uXXXX escape", j+1)
				}
				j += 5
			default:
				r, _ := utf8.DecodeRune(s.b[j+1:])
				return s.fail("Invalid \\escape: '"+string(r)+"'", j)
			}
		}
	}
	return s.fail("Unterminated string starting at", i)
}

func (s *pyScanner) object(i, depth int) (int, bool) {
	if depth >= scanMaxDepth {
		s.deep = true
		return len(s.b), true
	}
	j := s.ws(i + 1)
	if j < len(s.b) && s.b[j] == '}' {
		return j + 1, true
	}
	for {
		if j >= len(s.b) || s.b[j] != '"' {
			return s.fail("Expecting property name enclosed in double quotes", j)
		}
		var ok bool
		if j, ok = s.str(j); !ok {
			return j, false
		}
		if j = s.ws(j); j >= len(s.b) || s.b[j] != ':' {
			return s.fail("Expecting ':' delimiter", j)
		}
		if j, ok = s.value(s.ws(j+1), depth+1); !ok {
			return j, false
		}
		if s.deep {
			return j, true
		}
		j = s.ws(j)
		if j < len(s.b) && s.b[j] == '}' {
			return j + 1, true
		}
		if j >= len(s.b) || s.b[j] != ',' {
			return s.fail("Expecting ',' delimiter", j)
		}
		comma := j
		if j = s.ws(j + 1); j < len(s.b) && s.b[j] == '}' {
			return s.fail("Illegal trailing comma before end of object", comma)
		}
	}
}

func (s *pyScanner) array(i, depth int) (int, bool) {
	if depth >= scanMaxDepth {
		s.deep = true
		return len(s.b), true
	}
	j := s.ws(i + 1)
	if j < len(s.b) && s.b[j] == ']' {
		return j + 1, true
	}
	for {
		var ok bool
		if j, ok = s.value(j, depth+1); !ok {
			return j, false
		}
		if s.deep {
			return j, true
		}
		j = s.ws(j)
		if j < len(s.b) && s.b[j] == ']' {
			return j + 1, true
		}
		if j >= len(s.b) || s.b[j] != ',' {
			return s.fail("Expecting ',' delimiter", j)
		}
		comma := j
		if j = s.ws(j + 1); j < len(s.b) && s.b[j] == ']' {
			return s.fail("Illegal trailing comma before end of array", comma)
		}
	}
}
