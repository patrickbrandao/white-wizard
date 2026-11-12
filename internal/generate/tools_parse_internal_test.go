package generate

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/core"
)

// oldParseValue is parseValue as it was before the audit of 2026-11-12
// (report 458): a decoder and a copy of the value per level. Kept as the
// oracle: the single-pass parser must build the very same tree (key order,
// keyRaw, raw text of the scalars, str), so no token count changes.
func oldParseValue(raw []byte) *jsonNode {
	raw = bytes.TrimSpace(raw)
	switch raw[0] {
	case '{':
		dec := json.NewDecoder(bytes.NewReader(raw))
		_, _ = dec.Token()
		n := &jsonNode{kind: '{'}
		for dec.More() {
			t, _ := dec.Token()
			k, _ := t.(string)
			var v json.RawMessage
			_ = dec.Decode(&v)
			kr, _ := json.Marshal(k)
			n.keys = append(n.keys, k)
			n.keyRaw = append(n.keyRaw, string(kr))
			n.vals = append(n.vals, oldParseValue(v))
		}
		return n
	case '[':
		var items []json.RawMessage
		_ = json.Unmarshal(raw, &items)
		n := &jsonNode{kind: '['}
		for _, it := range items {
			n.items = append(n.items, oldParseValue(it))
		}
		return n
	}
	var buf bytes.Buffer
	_ = json.Compact(&buf, raw)
	n := &jsonNode{kind: 'v', raw: buf.String()}
	if raw[0] == '"' {
		n.kind = '"'
		_ = json.Unmarshal(raw, &n.str)
	}
	return n
}

func oldParseJSON(raw []byte) *jsonNode {
	if !json.Valid(raw) {
		return absent
	}
	return oldParseValue(raw)
}

// sameAsOld fails when the two parsers disagree on doc, in the tree or in
// any text rendered from it.
func sameAsOld(t *testing.T, label string, doc []byte) {
	t.Helper()
	got, want := parseJSON(doc), oldParseJSON(doc)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: the trees differ for %q", label, truncate(doc))
	}
	if got == absent {
		return
	}
	render := []func(*jsonNode) string{
		func(n *jsonNode) string { var b strings.Builder; writeSchemaJSON(&b, n, true); return b.String() },
		func(n *jsonNode) string { var b strings.Builder; writeSchemaJSON(&b, n, false); return b.String() },
		func(n *jsonNode) string { var b strings.Builder; writeTSType(&b, n, true); return b.String() },
		func(n *jsonNode) string { var b strings.Builder; writePyJSON(&b, n, true); return b.String() },
		func(n *jsonNode) string { var b strings.Builder; writePyJSON(&b, n, false); return b.String() },
	}
	for i, f := range render {
		if g, w := f(got), f(want); g != w {
			t.Fatalf("%s: rendering %d differs for %q:\ngot %q\nold %q", label, i, truncate(doc), g, w)
		}
	}
}

func truncate(doc []byte) []byte {
	if len(doc) > 600 {
		return doc[:600]
	}
	return doc
}

// TestParseJSONSameAsOldEdgeCases: what a client can write in a schema or in
// the arguments of a call.
func TestParseJSONSameAsOldEdgeCases(t *testing.T) {
	cases := []string{
		``, ` `, `{`, `{"a":1,}`, `[1 2]`, `{"a":1}x`, `nul`, "\xff",
		`null`, `true`, `false`, `0`, `-0`, `1.0`, `-1.5e+10`, `1E3`, `1e-7`, `123456789012345678901234567890`, `0.1E+2`,
		`""`, `"a"`, `" "`, `"a\"b"`, `"\\"`, `"\\\""`, `"\/"`, `"\b\f\n\r\t"`, `"\u0041"`, `"\u00e9"`, `"é"`, `"日本語"`,
		`"\ud83d\ude00"`, `"😀"`, `"\ud800"`, `"\udc00x"`, `"<a href='x'>&amp;</a>"`, "\"\u2028\u2029\"", `"\u2028"`,
		"\"a\xffb\"", "\"\xe2\x28\xa1\"", "\"\xc0\xaf\"", `"}{][,: "`, `"\u0000"`, `"\u007f"`, "\"\x7f\"",
		`[]`, `[ ]`, `{}`, `{ }`, `[[]]`, `[{}]`, `{"a":{}}`, `{"a":[]}`, `[[],{},"",0,null]`,
		" \t\r\n[ \t\r\n1 \t\r\n, \t\r\n\"a\" \t\r\n, \t\r\n{ \t\r\n\"k\" \t\r\n: \t\r\nnull \t\r\n} \t\r\n] \t\r\n",
		`[null,true,false,1,-2.5,"s",[1,[2,[3]]],{"a":{"b":{"c":null}}}]`,
		`{"":1}`, `{"":""}`, `{"a":1,"a":2}`, `{"a":1,"b":2,"a":3}`, `{" a ":1}`, `{"a b":1}`,
		`{"a\"b":1}`, `{"a\\b":1}`, `{"\u0061":1,"a":2}`, `{"\u00e9":1}`, `{"é":1}`, `{"\ud83d\ude00":1}`, `{"😀":1}`,
		`{"\ud800":1}`, "{\"a\xffb\":1}", "{\"\xff\xfe\":1,\"\\ufffd\\ufffd\":2}", `{"<&>":1}`, "{\"\u2028\":1}", `{"\/":1}`, `{"\t":1}`,
		`{"}":"{","]":"[",",":":","\"":"\\"}`,
		`{"type":"object","properties":{"q":{"type":"string","description":"line 1\nline 2","default":"x"},"n":{"type":["integer","null"],"enum":[1,2.0,3e0]}},"required":["q"],"additionalProperties":true}`,
		`{"type":"object","properties":{"u":{"anyOf":[{"type":"string"},{"type":"array","items":{"type":"object","properties":{}}}]}},"$defs":{"d":{"required":["x"],"additionalProperties":false}}}`,
		strings.Repeat(`[`, 200) + `"deep"` + strings.Repeat(`]`, 200),
		strings.Repeat(`{"k":`, 200) + `{"type":"string"}` + strings.Repeat(`}`, 200),
		strings.Repeat(`{"properties":{"p":`, 60) + `[1,{"a":[]}]` + strings.Repeat(`}}`, 60),
		strings.Repeat(`[ {"a" : `, 80) + ` 1e5 ` + strings.Repeat(`} , 2 ]`, 80),
	}
	for i, c := range cases {
		sameAsOld(t, "case "+strconv.Itoa(i), []byte(c))
	}
	if parseJSON([]byte(`{"a":1,}`)) != absent || parseJSON(nil) != absent {
		t.Fatal("invalid JSON should be absent")
	}
}

// TestParseJSONSameAsOldFixtures: every recorded fixture, and every JSON
// document found inside one (request and response bodies, tool arguments),
// parses to the same tree as before.
func TestParseJSONSameAsOldFixtures(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "real")
	files, docs := 0, 0
	var inner func(label string, n *jsonNode, depth int)
	inner = func(label string, n *jsonNode, depth int) {
		for _, c := range append(append([]*jsonNode(nil), n.vals...), n.items...) {
			inner(label, c, depth)
		}
		if s := strings.TrimSpace(n.str); depth < 3 && s != "" && (s[0] == '{' || s[0] == '[') && json.Valid([]byte(s)) {
			docs++
			sameAsOld(t, label, []byte(n.str))
			inner(label, parseJSON([]byte(n.str)), depth+1)
		}
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".json") {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files++
		sameAsOld(t, path, raw)
		inner(path, parseJSON(raw), 0)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 2000 || docs < 2000 {
		t.Fatalf("%d fixtures, %d inner documents: too few", files, docs)
	}
}

// TestToolTextsSameAsOldFixtures: the three texts whose tokens are counted
// (ToolsText, AnthropicToolsText, ResponseFormatText) are, for every tool
// and schema of the fixtures, what the old parser rendered.
func TestToolTextsSameAsOldFixtures(t *testing.T) {
	root := filepath.Join("..", "..", "testdata", "real")
	tools, schemas := 0, 0
	// oldTS and oldPy render with the old parser what the public functions
	// render with the new one.
	oldTS := func(td core.ToolDef) string {
		var b strings.Builder
		if p := oldParseJSON(td.Parameters); p.kind == '{' && len(p.get("properties").keys) > 0 {
			writeTSObject(&b, p, true)
		}
		return b.String()
	}
	newTS := func(td core.ToolDef) string {
		text := ToolsText([]core.ToolDef{td})
		if i := strings.Index(text, " = (_: "); i >= 0 {
			return strings.TrimSuffix(text[i+len(" = (_: "):], ") => any;\n\n} // namespace functions")
		}
		return ""
	}
	oldPy := func(td core.ToolDef, ascii bool) string {
		var b strings.Builder
		writePyJSON(&b, oldParseJSON(td.Parameters), ascii)
		return b.String()
	}
	var visit func(path string, n *jsonNode, depth int)
	visit = func(path string, n *jsonNode, depth int) {
		for i, k := range n.keys {
			v := n.vals[i]
			if (k == "parameters" || k == "input_schema" || k == "schema") && v.kind == '{' {
				var b strings.Builder
				writeSchemaJSON(&b, v, true)
				td := core.ToolDef{Name: "f", Parameters: json.RawMessage(b.String())}
				tools++
				if g, w := newTS(td), oldTS(td); g != w {
					t.Fatalf("%s: ToolsText\ngot %q\nold %q", path, g, w)
				}
				for _, ascii := range []bool{true, false} {
					text := anthropicToolsText([]core.ToolDef{td}, ascii)
					if w := oldPy(td, ascii); !strings.Contains(text, w) {
						t.Fatalf("%s: AnthropicToolsText %q does not hold %q", path, text, w)
					}
				}
				schemas++
				var ob strings.Builder
				writeSchemaJSON(&ob, oldParseJSON(td.Parameters), false)
				if g, w := ResponseFormatText("n", "", td.Parameters), "# Response Formats\n\n## n\n\n"+ob.String(); g != w {
					t.Fatalf("%s: ResponseFormatText\ngot %q\nold %q", path, g, w)
				}
			}
		}
		for _, c := range append(append([]*jsonNode(nil), n.vals...), n.items...) {
			visit(path, c, depth)
		}
		if s := strings.TrimSpace(n.str); depth < 2 && s != "" && s[0] == '{' {
			visit(path, parseJSON([]byte(n.str)), depth+1)
		}
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".json") {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		visit(path, parseJSON(raw), 0)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if tools < 300 || schemas < 300 {
		t.Fatalf("%d tool schemas in the fixtures: too few", tools)
	}
}

// TestParseJSONSameAsOldRandom compares the parsers on random documents
// (seeded: the same on every run), valid and broken.
func TestParseJSONSameAsOldRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(458, 20261112))
	valid := 0
	for i := range 6000 {
		doc := []byte(randomJSON(r, 0))
		if i%10 == 9 && len(doc) > 1 { // break one in ten
			switch j := r.IntN(len(doc)); r.IntN(3) {
			case 0:
				doc = doc[:j]
			case 1:
				doc = append(doc[:j:j], doc[j+1:]...)
			default:
				doc[j] = `{}[]",:\ x`[r.IntN(10)]
			}
		}
		if json.Valid(doc) {
			valid++
		}
		sameAsOld(t, "doc "+strconv.Itoa(i), doc)
	}
	if valid < 5400 {
		t.Fatalf("only %d of 6000 random documents are valid", valid)
	}
}

func randomJSON(r *rand.Rand, depth int) string {
	sp := func() string { return []string{"", "", "", " ", "  ", "\n", "\t", "\r\n", " \t\n\r "}[r.IntN(9)] }
	str := func() string {
		parts := []string{
			"", "a", "key", "type", "properties", " ", "é", "日本", "😀", `\"`, `\\`, `\/`, `\n`, `\t`, `\u0041`, `\u00e9`,
			`\ud83d\ude00`, `\ud800`, `\udc00`, `\u0000`, "<", ">", "&", "\u2028", "\xff", "\xc0", "\xe2\x28", "}", "{", "]", "[", ",", ":", "'", "\x7f",
		}
		var b strings.Builder
		b.WriteByte('"')
		for range r.IntN(4) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		b.WriteByte('"')
		return b.String()
	}
	scalar := func() string {
		switch r.IntN(9) {
		case 0:
			return "null"
		case 1:
			return "true"
		case 2:
			return "false"
		case 3:
			return []string{"0", "-0", "7", "-12", "1.5", "-0.25", "1e5", "1E-5", "2.5e+10", "0.0", "123456789012345678901234567890", "1.000"}[r.IntN(12)]
		}
		return str()
	}
	if depth > 6 {
		return scalar()
	}
	switch r.IntN(7) {
	case 0, 1:
		var ms []string
		for range r.IntN(5) {
			ms = append(ms, sp()+str()+sp()+":"+sp()+randomJSON(r, depth+1)+sp())
		}
		return sp() + "{" + sp() + strings.Join(ms, ",") + "}" + sp()
	case 2, 3:
		var is []string
		for range r.IntN(5) {
			is = append(is, sp()+randomJSON(r, depth+1)+sp())
		}
		return sp() + "[" + sp() + strings.Join(is, ",") + "]" + sp()
	}
	return sp() + scalar() + sp()
}

// TestParseJSONNestingLimit: json.Valid, which runs first, is what bounds
// the recursion of parseAt, at 10 000 levels.
func TestParseJSONNestingLimit(t *testing.T) {
	for _, c := range []struct{ open, shut string }{{`[`, `]`}, {`{"a":`, `}`}} {
		const limit = 10_000
		n := parseJSON([]byte(strings.Repeat(c.open, limit-1) + `[7]` + strings.Repeat(c.shut, limit-1)))
		depth := 0
		for n.kind == '{' || n.kind == '[' {
			depth++
			if n.kind == '{' {
				n = n.vals[0]
			} else {
				n = n.items[0]
			}
		}
		if depth != limit || n.raw != "7" {
			t.Fatalf("%s: depth %d, innermost %q", c.open, depth, n.raw)
		}
		if parseJSON([]byte(strings.Repeat(c.open, limit)+`[7]`+strings.Repeat(c.shut, limit))) != absent {
			t.Fatalf("%s: %d levels should be past what json.Valid accepts", c.open, limit+1)
		}
	}
}

// allocatedBytes is how many bytes f allocates (cumulative, so an upper
// bound of the peak).
func allocatedBytes(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestParseJSONDeepCost: the nesting does not multiply the memory. The old
// parser kept a copy of the value and a decoder buffer per level: 8 GiB for
// the first document below.
func TestParseJSONDeepCost(t *testing.T) {
	big := strings.Repeat("x", 3_900_000)
	cases := []struct {
		name  string
		doc   string
		limit uint64 // bytes
	}{
		// The body, the raw text and the decoded value of the string.
		{"1000 objects around 3.9 MB", strings.Repeat(`{"a":`, 1000) + `"` + big + `"` + strings.Repeat(`}`, 1000), 4 * 4 << 20},
		{"1000 arrays around 3.9 MB", strings.Repeat(`[`, 1000) + `"` + big + `"` + strings.Repeat(`]`, 1000), 4 * 4 << 20},
		// A node per level (the old parser: 88 MB and 970 MB). The limits
		// leave room for the race detector, under which the pools of
		// encoding/json keep less.
		{"9000 arrays", strings.Repeat(`[`, 9000) + strings.Repeat(`]`, 9000), 16 << 20},
		{"9000 objects", strings.Repeat(`{"a":`, 9000) + `1` + strings.Repeat(`}`, 9000), 64 << 20},
	}
	for _, c := range cases {
		doc := []byte(c.doc)
		var n *jsonNode
		b := allocatedBytes(func() { n = parseJSON(doc) })
		if n == absent {
			t.Fatalf("%s: not parsed", c.name)
		}
		if b > c.limit {
			t.Errorf("%s: %d bytes of JSON allocated %d bytes, limit %d", c.name, len(doc), b, c.limit)
		}
	}
	// The whole count of a tool whose parameters are such a schema, and the
	// texts that write the schema out (their builders grow with the text,
	// not with the nesting: one level and 1000 levels cost the same).
	nested := func(depth int) json.RawMessage {
		return json.RawMessage(strings.Repeat(`{"a":`, depth) + `"` + big + `"` + strings.Repeat(`}`, depth))
	}
	openAI := func(p json.RawMessage) func() {
		req := &core.Request{Tools: []core.ToolDef{{Name: "f", Parameters: p}}}
		return func() { _ = ToolSchemaTokens(Simulated{}, req) }
	}
	claude := func(p json.RawMessage) func() {
		req := &core.Request{
			Driver: "anthropic", Endpoint: core.EndpointMessages, Model: "claude-haiku-4-5",
			Tools: []core.ToolDef{{Name: "f", Parameters: p}},
		}
		return func() { _ = ToolSchemaTokens(Simulated{}, req) }
	}
	format := func(p json.RawMessage) func() {
		return func() { _ = ResponseFormatText("n", "", p) }
	}
	if b := allocatedBytes(openAI(nested(1000))); b > 4*4<<20 {
		t.Errorf("ToolSchemaTokens allocated %d bytes for 4 MiB of parameters", b)
	}
	for name, f := range map[string]func(json.RawMessage) func(){"openai": openAI, "anthropic": claude, "response format": format} {
		flat, deep := allocatedBytes(f(nested(1))), allocatedBytes(f(nested(1000)))
		if deep > flat+4<<20 {
			t.Errorf("%s: 1000 levels allocated %d bytes, one level %d", name, deep, flat)
		}
	}
}

// BenchmarkParseJSONDeep: the same size at growing depths costs the same.
func BenchmarkParseJSONDeep(b *testing.B) {
	const size = 256 << 10
	for _, depth := range []int{10, 100, 1000, 9000} {
		doc := []byte(strings.Repeat(`{"a":`, depth) + `"` + strings.Repeat("x", size-6*depth-2) + `"` + strings.Repeat(`}`, depth))
		b.Run(strconv.Itoa(depth), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(doc)))
			for b.Loop() {
				_ = parseJSON(doc)
			}
		})
	}
}
