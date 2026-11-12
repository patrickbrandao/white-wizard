// Package structured holds the Structured Outputs rules of the OpenAI API
// (ADR 0029): a function or json_schema with strict: true must be a schema
// whose every object sets additionalProperties to false and lists every
// property in required. The walk order and the texts were conferred against
// the real OpenAI API (tools nested, items, anyOf, second tool,
// response_format; testdata/real/openai/validation/). The request
// validation of the server (openai, Responses API) and the azure driver
// share them (spec 004; not conferred on Azure).
package structured

import (
	"bytes"
	"encoding/json"
	"iter"
	"strconv"
	"strings"

	js "github.com/patrickbrandao/white-wizard/internal/driver/jsonscan"
)

// maxDepth is how many levels below the root the walk descends. Each level
// scans its whole subtree a fixed number of times to split it into members,
// so the walk costs depth × size: without a cap a body of nothing but
// nesting would cost its size squared, before the key is even looked at. Past the cap the schema is
// not conferred (no violation is reported): the real limit of nesting and
// its error were not conferred, and a refusal the provider does not give is
// not invented (ADR 0042, ADR 0077).
const maxDepth = 32

// Violation walks a JSON Schema depth first (the node, then its
// properties, items, anyOf, $defs and definitions) and returns the message
// tail of the first Structured Outputs violation ("In context=(...), ..."),
// or "" when the schema follows the rules, is not an object or is not
// well-formed JSON. The walk slices schema instead of copying it and stops
// descending maxDepth levels below the root.
func Violation(schema []byte) string {
	if !json.Valid(schema) { // the scan below is for well-formed JSON only
		return ""
	}
	var w walk
	return w.violation(schema, 0)
}

// walk is the state of one Violation: the path from the root to the node
// being conferred, pushed before descending and popped after. One stack for
// the whole walk, and the text of the path written only when a violation is
// returned: a node that follows the rules costs nothing that grows with the
// length of the keys above it or with the number of its siblings.
type walk struct {
	path []seg
}

// seg is one segment of the path: a keyword or a name, or the position of
// an anyOf alternative (index >= 0), kept as a number until it is printed.
type seg struct {
	name  string
	index int
}

func name(s string) seg { return seg{name: s, index: -1} }

// context is the head of a violation message at the current node.
func (w *walk) context() string {
	path := make([]string, len(w.path))
	for i, s := range w.path {
		path[i] = s.name
		if s.index >= 0 {
			path[i] = strconv.Itoa(s.index)
		}
	}
	return "In context=" + pyTuple(path) + ", "
}

func (w *walk) violation(raw []byte, depth int) string {
	if depth > maxDepth {
		return ""
	}
	fs, ok := members(raw)
	if !ok {
		return ""
	}
	props, _ := members(lookup(fs, "properties"))
	if isObjectSchema(lookup(fs, "type")) {
		if ap := lookup(fs, "additionalProperties"); string(bytes.TrimSpace(ap)) != "false" {
			return w.context() + "'additionalProperties' is required to be supplied and to be false."
		}
		have := map[string]bool{}
		for r := range elements(lookup(fs, "required")) {
			switch r[0] {
			case '"':
				have[unquote(r)] = true
			case 'n': // null decodes into a string as ""
				have[""] = true
			}
		}
		for _, p := range props {
			if !have[p.key] {
				return w.context() + "'required' is required to be supplied and to be an array including every key in properties. Missing '" + p.key + "'."
			}
		}
	}
	top := len(w.path)
	for _, p := range props {
		w.path = append(w.path[:top], name("properties"), name(p.key))
		if msg := w.violation(p.val, depth+1); msg != "" {
			return msg
		}
	}
	w.path = append(w.path[:top], name("items"))
	if msg := w.violation(lookup(fs, "items"), depth+1); msg != "" {
		return msg
	}
	i := 0
	for s := range elements(lookup(fs, "anyOf")) {
		w.path = append(w.path[:top], name("anyOf"), seg{index: i})
		if msg := w.violation(s, depth+1); msg != "" {
			return msg
		}
		i++
	}
	for _, k := range []string{"$defs", "definitions"} {
		defs, _ := members(lookup(fs, k))
		for _, d := range defs {
			w.path = append(w.path[:top], name(k), name(d.key))
			if msg := w.violation(d.val, depth+1); msg != "" {
				return msg
			}
		}
	}
	w.path = w.path[:top]
	return ""
}

// member is one key of a JSON object, in document order; val is a slice of
// the document, not a copy.
type member struct {
	key string
	val []byte
}

// members splits a well-formed JSON object into its members, keeping the
// key order; false when raw is not an object. It counts the members before
// decoding them, so the slice is allocated once, at its size.
func members(raw []byte) ([]member, bool) {
	i := js.SkipSpace(raw, 0)
	if i == len(raw) || raw[i] != '{' {
		return nil, false
	}
	i = js.SkipSpace(raw, i+1)
	n := 0
	for j := i; j < len(raw) && raw[j] == '"'; n++ {
		_, _, j = member1(raw, j)
	}
	if n == 0 {
		return nil, true
	}
	out := make([]member, 0, n)
	for i < len(raw) && raw[i] == '"' {
		var k, v []byte
		k, v, i = member1(raw, i)
		out = append(out, member{unquote(k), v})
	}
	return out, true
}

// member1 reads the member whose key starts at raw[i]: the key as written
// (quoted), the value and the index of the next key (or of the '}').
func member1(raw []byte, i int) (key, val []byte, next int) {
	end := js.SkipString(raw, i)
	key = raw[i:end]
	i = js.SkipSpace(raw, js.SkipSpace(raw, end)+1) // past the ':'
	end = js.SkipValue(raw, i)
	val = raw[i:end]
	if i = js.SkipSpace(raw, end); i < len(raw) && raw[i] == ',' {
		i = js.SkipSpace(raw, i+1)
	}
	return key, val, i
}

// unquote decodes the JSON string v as encoding/json does (escapes, invalid
// UTF-8 as U+FFFD): the keys of properties are compared with the strings of
// "required". Plain ASCII is what is between the quotes.
func unquote(v []byte) string {
	for _, c := range v {
		if c == '\\' || c >= 0x80 {
			var s string
			_ = json.Unmarshal(v, &s)
			return s
		}
	}
	return string(v[1 : len(v)-1])
}

// elements yields the values of a well-formed JSON array, as slices of it;
// nothing when raw is not an array.
func elements(raw []byte) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		i := js.SkipSpace(raw, 0)
		if i == len(raw) || raw[i] != '[' {
			return
		}
		for i = js.SkipSpace(raw, i+1); i < len(raw) && raw[i] != ']'; {
			end := js.SkipValue(raw, i)
			if !yield(raw[i:end]) {
				return
			}
			if i = js.SkipSpace(raw, end); i < len(raw) && raw[i] == ',' {
				i = js.SkipSpace(raw, i+1)
			}
		}
	}
}

func lookup(ms []member, k string) []byte {
	for _, m := range ms {
		if m.key == k {
			return m.val
		}
	}
	return nil
}

// isObjectSchema reports whether a schema's type is "object" or a type list
// containing it.
func isObjectSchema(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	switch raw[0] {
	case '"':
		return unquote(raw) == "object"
	case '[':
		for t := range elements(raw) {
			if t[0] == '"' && unquote(t) == "object" {
				return true
			}
		}
	}
	return false
}

// pyTuple renders path as Python's repr of a tuple of str, the form the
// OpenAI validator prints: (), ('a',), ('a', 'b').
func pyTuple(path []string) string {
	parts := make([]string, len(path))
	for i, p := range path {
		parts[i] = pyRepr(p)
	}
	s := strings.Join(parts, ", ")
	if len(path) == 1 {
		s += ","
	}
	return "(" + s + ")"
}

// pyRepr renders s as Python's repr of a str (printable ASCII): single
// quotes unless s holds a single quote and no double quote.
func pyRepr(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `\'`) + "'"
}
