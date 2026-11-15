package oai

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Obj is a JSON object that keeps its keys in insertion order. The real
// providers never sort keys (spec 006 16.7), so every object the dialect
// writes is an Obj, never a map[string]any marshalled by encoding/json.
type Obj []Field

// Field is one key and value of an Obj.
type Field struct {
	Key string
	Val any
}

// O builds an Obj from alternating keys and values: O("a", 1, "b", 2).
func O(kv ...any) Obj {
	o := make(Obj, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		o = append(o, Field{Key: kv[i].(string), Val: kv[i+1]})
	}
	return o
}

// Get returns the value of k.
func (o Obj) Get(k string) (any, bool) {
	for _, f := range o {
		if f.Key == k {
			return f.Val, true
		}
	}
	return nil, false
}

// Set replaces the value of k in place, or appends k at the end.
func (o *Obj) Set(k string, v any) {
	for i := range *o {
		if (*o)[i].Key == k {
			(*o)[i].Val = v
			return
		}
	}
	*o = append(*o, Field{Key: k, Val: v})
}

// Delete removes k (a no-op when absent).
func (o *Obj) Delete(k string) {
	for i := range *o {
		if (*o)[i].Key == k {
			*o = append((*o)[:i], (*o)[i+1:]...)
			return
		}
	}
}

// Merge sets every key of m, in sorted key order so the output is stable;
// keys already present keep their position.
func (o *Obj) Merge(m map[string]any) {
	if len(m) == 0 {
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		o.Set(k, m[k])
	}
}

// Reorder returns o with the listed keys first, in that order, followed by
// the remaining keys in their current order. Listed keys that are absent
// are skipped. It is the building block of Hooks.Shape.
func (o Obj) Reorder(keys ...string) Obj {
	out := make(Obj, 0, len(o))
	used := make([]bool, len(o))
	for _, k := range keys {
		for i, f := range o {
			if !used[i] && f.Key == k {
				out = append(out, f)
				used[i] = true
				break
			}
		}
	}
	for i, f := range o {
		if !used[i] {
			out = append(out, f)
		}
	}
	return out
}

// MarshalJSON writes the object compactly, keys in order, escaping HTML
// characters like encoding/json.
func (o Obj) MarshalJSON() ([]byte, error) { return o.AppendJSON(nil) }

// AppendJSON appends the compact JSON of o to dst, escaping HTML
// characters like encoding/json.
func (o Obj) AppendJSON(dst []byte) ([]byte, error) { return encoder{html: true}.obj(dst, o) }

// Format is the byte layout of a whole body: Indent "" is compact; Newline
// appends "\n" after the closing brace; RawHTML leaves <, > and & as they
// are (OpenAI: "Expected a value <= 2") instead of encoding/json's <.
type Format struct {
	Indent  string
	Newline bool
	RawHTML bool
	// Prefix is written before the JSON (OpenRouter's keep-alive
	// whitespace before a non-streaming body).
	Prefix string
}

// Marshal renders v (usually an Obj) in the format f.
func (f Format) Marshal(v any) ([]byte, error) { return f.Append(nil, v) }

// Append appends v rendered in the format f to dst.
func (f Format) Append(dst []byte, v any) ([]byte, error) {
	dst = append(dst, f.Prefix...)
	if f.Indent == "" {
		b, err := encoder{html: !f.RawHTML}.value(dst, v)
		if err == nil && f.Newline {
			b = append(b, '\n')
		}
		return b, err
	}
	b, err := encoder{html: !f.RawHTML}.value(nil, v)
	if err != nil {
		return nil, err
	}
	// One pass to size the result, one to write it: the indented document
	// is allocated once, at its size.
	count := indentSink{count: true}
	indentJSON(&count, b, f.Indent)
	out := indentSink{buf: slices.Grow(dst, int(count.n)+1)}
	indentJSON(&out, b, f.Indent)
	if f.Newline {
		out.buf = append(out.buf, '\n')
	}
	return out.buf, nil
}

// Body is a value rendered in a Format and written in pieces (WriteTo)
// instead of held whole. The indentation of a deep document is far larger
// than its compact form, each level indenting every line below it: the
// Responses API echoes the client's tools indented, so a schema nested n
// levels makes a body of the order of n² bytes (spec 004).
type Body struct {
	f       Format
	compact []byte // v without indentation, the prefix and the newline
	size    int
	rd      *bytes.Reader // Read, rendered whole on its first call
}

// Body renders v in the format f, sized but not yet indented.
func (f Format) Body(v any) (*Body, error) {
	b, err := encoder{html: !f.RawHTML}.value(nil, v)
	if err != nil {
		return nil, err
	}
	n := len(b)
	if f.Indent != "" {
		count := indentSink{count: true}
		indentJSON(&count, b, f.Indent)
		n = int(count.n)
	}
	n += len(f.Prefix)
	if f.Newline {
		n++
	}
	return &Body{f: f, compact: b, size: n}, nil
}

// Len is the size of the body in bytes.
func (b *Body) Len() int { return b.size }

// bodyPiece is the size of the pieces WriteTo writes.
const bodyPiece = 32 << 10

// WriteTo writes the body to w in pieces of about bodyPiece bytes.
func (b *Body) WriteTo(w io.Writer) (int64, error) {
	s := indentSink{w: w, buf: make([]byte, 0, min(b.size, 2*bodyPiece))}
	put(&s, b.f.Prefix)
	if b.f.Indent == "" {
		put(&s, b.compact)
	} else {
		indentJSON(&s, b.compact, b.f.Indent)
	}
	if b.f.Newline {
		put(&s, "\n")
	}
	s.flush()
	return s.written, s.err
}

// Read reads the body for readers that do not use WriteTo; it renders the
// whole body on its first call.
func (b *Body) Read(p []byte) (int, error) {
	if b.rd == nil {
		var buf bytes.Buffer
		buf.Grow(b.size)
		_, _ = b.WriteTo(&buf) // a bytes.Buffer does not fail
		b.rd = bytes.NewReader(buf.Bytes())
	}
	return b.rd.Read(p)
}

// indentSink receives the indented JSON: it only counts it (count), appends
// it to buf, or, with w, writes buf to w whenever it passes bodyPiece.
type indentSink struct {
	count   bool
	buf     []byte
	w       io.Writer
	n       int64 // bytes received
	written int64 // bytes written to w
	err     error
	block   string // the indent repeated, for the start of deep lines
}

// put sends p to s. A run of the compact document longer than a piece goes
// to w as it is, without a copy.
func put[T string | []byte](s *indentSink, p T) {
	s.n += int64(len(p))
	if s.count || s.err != nil {
		return
	}
	if s.w == nil {
		s.buf = append(s.buf, p...)
		return
	}
	if len(s.buf)+len(p) > cap(s.buf) {
		s.flush()
		if len(p) >= bodyPiece {
			s.write([]byte(p)) // a []byte: strings are short (indents, prefix)
			return
		}
	}
	s.buf = append(s.buf, p...)
	if len(s.buf) >= bodyPiece {
		s.flush()
	}
}

func (s *indentSink) flush() {
	if len(s.buf) > 0 {
		s.write(s.buf)
		s.buf = s.buf[:0]
	}
}

func (s *indentSink) write(p []byte) {
	if s.err != nil {
		return
	}
	n, err := s.w.Write(p)
	s.written += int64(n)
	s.err = err
}

// shallow is the depth up to which a line start is written indent by indent.
const shallow = 16

// newline starts a line indented depth times.
func (s *indentSink) newline(indent string, depth int) {
	put(s, "\n")
	if s.count {
		s.n += int64(depth * len(indent))
		return
	}
	if depth <= shallow {
		for range depth {
			put(s, indent)
		}
		return
	}
	if s.block == "" {
		s.block = strings.Repeat(indent, 1024/len(indent)+1)
	}
	per := len(s.block) / len(indent)
	for depth > 0 {
		k := min(depth, per)
		put(s, s.block[:k*len(indent)])
		depth -= k
	}
}

// indentJSON writes src, compact JSON as the encoder writes it (no
// whitespace outside strings: encoding/json compacts what it marshals), as
// json.Indent(dst, src, "", indent) writes it: a newline and depth indents
// after each opening bracket and comma and before each closing bracket,
// ": " after keys, and {} and [] kept empty.
func indentJSON(s *indentSink, src []byte, indent string) {
	depth, start := 0, 0 // start: first byte not yet sent
	needIndent, inStr, esc := false, false, false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		if needIndent && c != '}' && c != ']' {
			needIndent = false
			depth++
			s.newline(indent, depth)
		}
		switch c {
		case '"':
			inStr = true
		case '{', '[':
			put(s, src[start:i+1])
			start = i + 1
			needIndent = true // empty {} and [] stay on one line
		case ',':
			put(s, src[start:i+1])
			start = i + 1
			s.newline(indent, depth)
		case ':':
			put(s, src[start:i+1])
			start = i + 1
			put(s, " ")
		case '}', ']':
			put(s, src[start:i])
			start = i // the bracket goes out with the next piece
			if needIndent {
				needIndent = false
			} else {
				depth--
				s.newline(indent, depth)
			}
		}
	}
	put(s, src[start:])
}

// encoder writes JSON values; html escapes <, > and & as <… .
type encoder struct{ html bool }

func (e encoder) obj(dst []byte, o Obj) ([]byte, error) {
	dst = append(dst, '{')
	var err error
	for i, f := range o {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = e.str(dst, f.Key)
		dst = append(dst, ':')
		if dst, err = e.value(dst, f.Val); err != nil {
			return nil, err
		}
	}
	return append(dst, '}'), nil
}

func (e encoder) value(dst []byte, v any) ([]byte, error) {
	switch x := v.(type) {
	case nil:
		return append(dst, "null"...), nil
	case string:
		return e.str(dst, x), nil
	case bool:
		return strconv.AppendBool(dst, x), nil
	case int:
		return strconv.AppendInt(dst, int64(x), 10), nil
	case int64:
		return strconv.AppendInt(dst, x, 10), nil
	case Obj:
		return e.obj(dst, x)
	case []Obj:
		dst = append(dst, '[')
		var err error
		for i, o := range x {
			if i > 0 {
				dst = append(dst, ',')
			}
			if dst, err = e.obj(dst, o); err != nil {
				return nil, err
			}
		}
		return append(dst, ']'), nil
	case []any:
		dst = append(dst, '[')
		var err error
		for i, el := range x {
			if i > 0 {
				dst = append(dst, ',')
			}
			if dst, err = e.value(dst, el); err != nil {
				return nil, err
			}
		}
		return append(dst, ']'), nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(e.html)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return append(dst, bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})...), nil
}

const hexDigits = "0123456789abcdef"

// str quotes s exactly like encoding/json (control characters, U+2028 and
// U+2029 escaped, invalid UTF-8 replaced by U+FFFD, HTML characters when
// e.html), without the reflection and allocation of json.Marshal.
func (e encoder) str(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			if c >= 0x20 && c != '"' && c != '\\' && (!e.html || c != '<' && c != '>' && c != '&') {
				i++
				continue
			}
			dst = append(dst, s[start:i]...)
			switch c {
			case '"', '\\':
				dst = append(dst, '\\', c)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xF])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			dst = append(dst, s[start:i]...)
			dst = append(dst, `�`...)
			i += size
			start = i
			continue
		}
		if r == ' ' || r == ' ' {
			dst = append(dst, s[start:i]...)
			dst = append(dst, '\\', 'u', '2', '0', '2', hexDigits[r&0xF])
			i += size
			start = i
			continue
		}
		i += size
	}
	dst = append(dst, s[start:]...)
	return append(dst, '"')
}
