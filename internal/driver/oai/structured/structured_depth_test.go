package structured

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// The walk as it was before the audit of 2026-11-12 (report 458): every
// level decoded its members into fresh copies and there was no depth cap.
// Kept here as the oracle: up to maxDepth the new walk must answer the same.
func oldViolation(raw []byte, path []string) string {
	fs, ok := oldMembers(raw)
	if !ok {
		return ""
	}
	props, _ := oldMembers(lookup(fs, "properties"))
	if oldIsObjectSchema(lookup(fs, "type")) {
		ctx := "In context=" + pyTuple(path) + ", "
		if ap := lookup(fs, "additionalProperties"); string(bytes.TrimSpace(ap)) != "false" {
			return ctx + "'additionalProperties' is required to be supplied and to be false."
		}
		have := map[string]bool{}
		for _, r := range oldElements(lookup(fs, "required")) {
			var s string
			if json.Unmarshal(r, &s) == nil {
				have[s] = true
			}
		}
		for _, p := range props {
			if !have[p.key] {
				return ctx + "'required' is required to be supplied and to be an array including every key in properties. Missing '" + p.key + "'."
			}
		}
	}
	for _, p := range props {
		if msg := oldViolation(p.val, appendPath(path, "properties", p.key)); msg != "" {
			return msg
		}
	}
	if msg := oldViolation(lookup(fs, "items"), appendPath(path, "items")); msg != "" {
		return msg
	}
	for i, s := range oldElements(lookup(fs, "anyOf")) {
		if msg := oldViolation(s, appendPath(path, "anyOf", strconv.Itoa(i))); msg != "" {
			return msg
		}
	}
	for _, k := range []string{"$defs", "definitions"} {
		defs, _ := oldMembers(lookup(fs, k))
		for _, d := range defs {
			if msg := oldViolation(d.val, appendPath(path, k, d.key)); msg != "" {
				return msg
			}
		}
	}
	return ""
}

// appendPath returns path plus segs without aliasing path's backing array
// (the old walk built one path per child).
func appendPath(path []string, segs ...string) []string {
	out := make([]string, 0, len(path)+len(segs))
	return append(append(out, path...), segs...)
}

func oldMembers(raw []byte) ([]member, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	var out []member
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, false
		}
		k, _ := t.(string)
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return nil, false
		}
		out = append(out, member{k, v})
	}
	return out, true
}

func oldElements(raw []byte) []json.RawMessage {
	var out []json.RawMessage
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func oldIsObjectSchema(raw []byte) bool {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s == "object"
	}
	for _, t := range oldElements(raw) {
		if json.Unmarshal(t, &s) == nil && s == "object" {
			return true
		}
	}
	return false
}

// chains are the five ways the walk descends one level: what opens and
// closes a level and the path segments it adds.
var chains = []struct {
	name, open, shut string
	segs             []string
}{
	{"items", `{"items":`, `}`, []string{"items"}},
	{"properties", `{"properties":{"p":`, `}}`, []string{"properties", "p"}},
	{"anyOf", `{"anyOf":[`, `]}`, []string{"anyOf", "0"}},
	{"$defs", `{"$defs":{"d":`, `}}`, []string{"$defs", "d"}},
	{"definitions", `{"definitions":{"d":`, `}}`, []string{"definitions", "d"}},
}

// chain nests leaf under n levels of open … shut.
func chain(open, shut, leaf string, n int) []byte {
	return []byte(strings.Repeat(open, n) + leaf + strings.Repeat(shut, n))
}

// TestEquivalentToOldWalk: for well-formed schemas within the depth cap the
// zero-copy walk answers exactly what the copying one did (key decoding,
// duplicate keys, spaces, null in required and in type lists included).
func TestEquivalentToOldWalk(t *testing.T) {
	const ok = `"additionalProperties":false`
	cases := []string{
		`true`, `null`, `7`, `"object"`, `[]`, `[{"type":"object"}]`, `{}`, ` { } `,
		`{"type":"string"}`, `{"type":null}`, `{"type":{}}`, `{"type":[]}`,
		`{"type":"object",` + ok + `}`,
		`{"type":"object","additionalProperties": false }`,
		"\n\t{ \"type\" :\r\n\"object\" , \"additionalProperties\"\t:\tfalse , \"properties\" : { \"a\" : { } } , \"required\" : [ \"a\" ] }\n",
		`{"type":"object","additionalProperties":true}`,
		`{"type":"object","additionalProperties":"false"}`,
		`{"type":"object","additionalProperties":null}`,
		`{"type":["object","null"]}`, `{"type":["string","null"]}`, `{"type":[null,"object"]}`,
		`{"type":["object",null]}`, `{"type":["x",null]}`, `{"type":[7,"object"]}`, `{"type":7}`,
		`{"type":"object","type":"string"}`, `{"type":"string","type":"object"}`,
		`{"type":"object",` + ok + `,"properties":{"a":{},"b":{}},"required":"a"}`,
		`{"type":"object",` + ok + `,"properties":{"b":{},"a":{}},"required":["b",1]}`,
		`{"type":"object",` + ok + `,"properties":{"":{}},"required":[null]}`,
		`{"type":"object",` + ok + `,"properties":{"":{}},"required":[]}`,
		`{"type":"object",` + ok + `,"properties":{"a":{}},"required":null}`,
		`{"type":"object",` + ok + `,"properties":{"a":{},"a":{}},"required":["a"]}`,
		`{"type":"object",` + ok + `,"properties":{"a":{}},"properties":{"b":{}},"required":["b"]}`,
		`{"type":"object",` + ok + `,"properties":{"a\"b":{},"c\\d":{},"\u00e9":{},"é":{},"\ud83d\ude00":{},"\/":{}},"required":["a\"b","c\\d","é","\u00e9","😀","/"]}`,
		`{"type":"object",` + ok + `,"properties":{"\u0061":{}},"required":["a"]}`,
		`{"type":"object",` + ok + `,"properties":{"a":{}},"required":["\u0061"]}`,
		`{"type":"object",` + ok + `,"properties":{"\ud800":{}},"required":["\ud800"]}`,
		`{"type":"object",` + ok + `,"properties":{"\ud800":{}},"required":["x"]}`,
		"{\"type\":\"object\"," + ok + ",\"properties\":{\"a\xffb\":{}},\"required\":[\"a\xffb\"]}",
		"{\"type\":\"object\"," + ok + ",\"properties\":{\"a\xff\xfeb\":{}},\"required\":[\"a\\ufffdb\"]}",
		"{\"type\":\"object\"," + ok + ",\"properties\":{\"a\xffb\":{}},\"required\":[]}",
		"{\"properties\":{\"\xe2\x28\xa1\":{\"type\":\"object\"}}}",
		`{"\u0074ype":"object"}`, `{"t\u0079pe":"\u006fbject"}`,
		`{"\u0070roperties":{"it's":{"type":"object"}}}`,
		`{"properties":{"it's":{"type":"object"}}}`, `{"properties":{"a\\b":{"type":"object"}}}`,
		`{"properties":{"say \"x\"":{"type":"object"}}}`, `{"properties":{"a'b\"c":{"type":"object"}}}`,
		`{"properties":7}`, `{"properties":[]}`, `{"properties":null}`, `{"properties":{}}`,
		`{"properties":{"x":7,"y":null,"z":[{"type":"object"}],"w":{"type":"object"}}}`,
		`{"type":"array","items":{"type":"object"}}`, `{"items":[{"type":"object"}]}`, `{"items":null}`,
		`{"anyOf":[{"type":"string"},{"type":"object",` + ok + `,"properties":{"k":{}}}]}`,
		`{"anyOf":{}}`, `{"anyOf":null}`, `{"anyOf":[]}`, `{"anyOf":[ ]}`, `{"anyOf":[1,"a",null,[],{"type":"object"}]}`,
		`{"anyOf" : [ {"type":"string"} , {"type":"object"} ] }`,
		`{"$defs":{"A":{"type":"object",` + ok + `},"B":{"type":"object"}}}`,
		`{"definitions":{"C":{"type":"object"}}}`,
		`{"definitions":{"C":{"type":"object"}},"$defs":{"D":{"type":"object"}}}`,
		`{"oneOf":[{"type":"object"}],"allOf":[{"type":"object"}],"not":{"type":"object"}}`,
		`{"items":{"type":"object"},"properties":{"a":{"type":"object","additionalProperties":false}},"anyOf":[{"type":"object"}]}`,
		`{"type":"object",` + ok + `,"properties":{"x":{"type":"array","items":{"type":"object"}}},"required":["x"]}`,
		`{"type":"object",` + ok + `,"properties":{"n":{"type":"number","minimum":-1.5e+10,"maximum":1E3},"s":{"enum":["}","]","\"",",{"]}},"required":["n","s"],"x":"}{]["}`,
	}
	for _, c := range chains {
		for _, n := range []int{1, 2, maxDepth - 1, maxDepth} {
			cases = append(cases, string(chain(c.open, c.shut, `{"type":"object"}`, n)))
		}
	}
	// Long keys above many siblings, and wide lists: what the path stack
	// and the member scan must not get wrong.
	long := strings.Repeat(`k'\"\\é`, 700)
	objs := func(n int, last string) string {
		return strings.Repeat(`{"type":"object",`+ok+`},`, n) + last
	}
	cases = append(cases,
		`{"properties":{"`+long+`":{"anyOf":[`+objs(300, `{"type":"object",`+ok+`}`)+`]}}}`,
		`{"properties":{"`+long+`":{"anyOf":[`+objs(300, `{"type":"object"}`)+`]}}}`,
		`{"properties":{"`+long+`":{"anyOf":[`+objs(300, `{"type":"object",`+ok+`,"properties":{"`+long+`":{}}}`)+`]}}}`,
		`{"$defs":{"`+long+`":{"items":{"properties":{"a":{},"b":{"anyOf":[1,{"anyOf":[{},{},{"type":["null","object"]}]}]}}}}}}`,
		`{"properties":{`+strings.Repeat(`"a":{},`, 500)+`"z":{"type":"object"}}}`,
		`{"type":"object",`+ok+`,"properties":{`+strings.Repeat(`"a":{},`, 500)+`"z":{}},"required":["a"]}`,
		`{"type":"object",`+ok+`,"properties":{"a":{},"":{},"b":{}},"required":[1,{},[],true,"a",null,"b"]}`,
		`{"type":"object",`+ok+`,"properties":{"a":{},"":{},"b":{}},"required":[1,{},[],true,"a","b"]}`,
		`{"type":["\u006fbject"]}`, `{"type":[1,{},[],true,"string","object"]}`, `{"type":[["object"]]}`, `{"type":{"object":1}}`, `{"type":true}`,
		`{"type":"object ","additionalProperties":true}`, `{"type":"\u006fbject","additionalProperties": false}`,
		`{"anyOf":[`+strings.Repeat(`1,`, 2000)+`{"type":"object"}]}`,
	)
	for _, s := range cases {
		if !json.Valid([]byte(s)) {
			t.Fatalf("case is not valid JSON: %s", s)
		}
		if got, want := Violation([]byte(s)), oldViolation([]byte(s), nil); got != want {
			t.Errorf("%s:\ngot  %q\nold  %q", s, got, want)
		}
	}
}

// TestEquivalentToOldWalkRandom compares the two walks on random schemas
// (seeded: the same documents on every run).
func TestEquivalentToOldWalkRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(458, 20261112))
	violations := 0
	for i := range 4000 {
		s := randomSchema(r, 0)
		if !json.Valid([]byte(s)) {
			t.Fatalf("doc %d is not valid JSON: %s", i, s)
		}
		got, want := Violation([]byte(s)), oldViolation([]byte(s), nil)
		if got != want {
			t.Fatalf("doc %d %s:\ngot  %q\nold  %q", i, s, got, want)
		}
		if got != "" {
			violations++
		}
	}
	if violations < 500 || violations > 3500 {
		t.Fatalf("%d of 4000 random schemas violate: the generator lost its balance", violations)
	}
}

func randomSchema(r *rand.Rand, depth int) string {
	sp := func() string { return []string{"", "", "", " ", "\n\t", "\r\n "}[r.IntN(6)] }
	key := func() string {
		return []string{`"a"`, `"b"`, `""`, `"it's"`, `"a\"b"`, `"\u0061"`, `"é"`, `"\u00e9"`, "\"\xff\"", `"\ud800"`, `"x y"`, `"a\\b"`}[r.IntN(12)]
	}
	if depth > 5 || r.IntN(8) == 0 {
		return []string{`true`, `null`, `7`, `"object"`, `[]`, `{}`, `-1.5e+3`, `{"type":"string"}`}[r.IntN(8)]
	}
	var ms []string
	add := func(k, v string) { ms = append(ms, sp()+k+sp()+":"+sp()+v+sp()) }
	var props []string
	if r.IntN(2) == 0 {
		var ps []string
		for range r.IntN(4) {
			k := key()
			props = append(props, k)
			ps = append(ps, sp()+k+sp()+":"+sp()+randomSchema(r, depth+1))
		}
		add(`"properties"`, "{"+strings.Join(ps, ",")+sp()+"}")
	}
	switch r.IntN(6) {
	case 0, 1, 2:
		add(`"type"`, `"object"`)
	case 3:
		add(`"type"`, []string{`["null","object"]`, `[ "object" , null ]`, `"array"`, `null`, `["string"]`}[r.IntN(5)])
	}
	if r.IntN(5) > 0 {
		add(`"additionalProperties"`, []string{`false`, `false`, `false`, `false`, `true`, `{}`}[r.IntN(6)])
	}
	if r.IntN(5) > 0 {
		req := props
		if len(req) > 0 && r.IntN(6) == 0 {
			req = req[1:]
		}
		if r.IntN(8) == 0 {
			req = append([]string{`null`, `7`}, req...)
		}
		add(`"required"`, "["+sp()+strings.Join(req, sp()+","+sp())+"]")
	}
	if r.IntN(3) == 0 {
		add(`"items"`, randomSchema(r, depth+1))
	}
	if r.IntN(4) == 0 {
		var alts []string
		for range r.IntN(3) {
			alts = append(alts, randomSchema(r, depth+1))
		}
		add(`"anyOf"`, "["+strings.Join(alts, sp()+",")+sp()+"]")
	}
	if r.IntN(5) == 0 {
		add([]string{`"$defs"`, `"definitions"`, `"\u0024defs"`}[r.IntN(3)], "{"+key()+":"+randomSchema(r, depth+1)+"}")
	}
	if r.IntN(4) == 0 {
		add(`"description"`, []string{`"}{]["`, `"a\\"`, `"\\\""`, `"x"`}[r.IntN(4)])
	}
	r.Shuffle(len(ms), func(i, j int) { ms[i], ms[j] = ms[j], ms[i] })
	return sp() + "{" + strings.Join(ms, ",") + "}" + sp()
}

// TestDepthCap: the walk confers the root and maxDepth levels below it; a
// violation deeper than that is not looked for (spec 004, ADR 0077).
func TestDepthCap(t *testing.T) {
	const leaf = `{"type":"object"}`
	for _, c := range chains {
		var path []string
		for range maxDepth {
			path = append(path, c.segs...)
		}
		want := "In context=" + pyTuple(path) + ", " + apMsg
		if got := Violation(chain(c.open, c.shut, leaf, maxDepth)); got != want {
			t.Errorf("%s at the cap:\ngot  %q\nwant %q", c.name, got, want)
		}
		deeper := chain(c.open, c.shut, leaf, maxDepth+1)
		if oldViolation(deeper, nil) == "" {
			t.Fatalf("%s: the schema past the cap should hold a violation", c.name)
		}
		if got := Violation(deeper); got != "" {
			t.Errorf("%s past the cap: %q", c.name, got)
		}
	}
	// A violation within the cap is still found next to a branch that goes
	// past it.
	mixed := `{"properties":{"deep":` + string(chain(`{"items":`, `}`, leaf, 2*maxDepth)) + `,"near":` + leaf + `}}`
	if got, want := Violation([]byte(mixed)), "In context=('properties', 'near'), "+apMsg; got != want {
		t.Errorf("mixed:\ngot  %q\nwant %q", got, want)
	}
}

// allocated is how many bytes f allocates (cumulative, not the peak).
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestDeepSchemaCost: a strict schema nested as deep as encoding/json
// accepts (10 000 levels) is conferred without copying it per level. The
// old walk allocated more than 1 GiB for the ~100 kB chain of items and
// tens of GiB for the 4 MiB one.
func TestDeepSchemaCost(t *testing.T) {
	const leaf = `{"type":"object"}`
	for _, c := range chains {
		// Each level of items is one level of JSON; the others are two.
		n := 9990
		if c.name != "items" {
			n = 4990
		}
		schema := chain(c.open, c.shut, leaf, n)
		if !json.Valid(schema) {
			t.Fatalf("%s: %d levels should be valid JSON", c.name, n)
		}
		var got string
		if b := allocated(func() { got = Violation(schema) }); b > 256<<10 {
			t.Errorf("%s: %d levels (%d bytes) allocated %d bytes", c.name, n, len(schema), b)
		}
		if got != "" {
			t.Errorf("%s: %q", c.name, got)
		}
	}
	// The largest body the engine accepts (4 MiB): maximum nesting around a
	// large innermost node.
	pad := `{"type":"object","description":"` + strings.Repeat("x", 4<<20-110_000) + `"}`
	schema := chain(`{"items":`, `}`, pad, 9990)
	if !json.Valid(schema) {
		t.Fatal("the 4 MiB schema should be valid JSON")
	}
	var got string
	if b := allocated(func() { got = Violation(schema) }); b > 256<<10 {
		t.Errorf("4 MiB schema allocated %d bytes", b)
	}
	if got != "" {
		t.Errorf("4 MiB schema: %q", got)
	}
}

// TestWideSchemaCost: a node that follows the rules costs nothing that grows
// with the keys above it, and a level costs one slice entry per member,
// whatever its depth. The old walk wrote the path of every object node (a
// 2 MiB key above 44 618 alternatives: hundreds of GiB) and copied the path
// for every child (1 GiB for 600 000 properties 31 levels down).
func TestWideSchemaCost(t *testing.T) {
	const good = `{"type":"object","additionalProperties":false}`
	key := strings.Repeat("k", 2<<20)
	alts := strings.Repeat(good+",", 44_617)
	under := func(leaf string) []byte { return chain(`{"items":`, `}`, leaf, maxDepth-1) }
	cases := []struct {
		name   string
		schema []byte
		limit  uint64 // bytes
		want   string
	}{
		{"long key, many alternatives", []byte(`{"properties":{"` + key + `":{"anyOf":[` + alts + good + `]}}}`), 32 << 20, ""},
		{
			"long key, the last alternative violates", []byte(`{"properties":{"` + key + `":{"anyOf":[` + alts + `{"type":"object"}]}}}`), 48 << 20,
			"In context=('properties', '" + key + "', 'anyOf', '44617'), " + apMsg,
		},
		{"many properties, deep", under(`{"properties":{` + strings.Repeat(`"a":{},`, 599_000) + `"a":{}}}`), 64 << 20, ""},
		{"many empty keys, deep", under(`{"properties":{` + strings.Repeat(`"":0,`, 838_000) + `"":0}}`), 64 << 20, ""},
		{"many definitions, deep", under(`{"$defs":{` + strings.Repeat(`"a":{},`, 599_000) + `"a":{}}}`), 64 << 20, ""},
		{"wide anyOf", []byte(`{"anyOf":[` + strings.Repeat(`1,`, 2_000_000) + `1]}`), 1 << 20, ""},
		{"wide required", []byte(`{"type":"object","additionalProperties":false,"required":[` + strings.Repeat(`1,`, 2_000_000) + `1]}`), 1 << 20, ""},
		{"wide type", []byte(`{"type":[` + strings.Repeat(`1,`, 2_000_000) + `1]}`), 1 << 20, ""},
	}
	for _, c := range cases {
		if !json.Valid(c.schema) {
			t.Fatalf("%s: not valid JSON", c.name)
		}
		var got string
		if b := allocated(func() { got = Violation(c.schema) }); b > c.limit {
			t.Errorf("%s: %d bytes of schema allocated %d bytes, limit %d", c.name, len(c.schema), b, c.limit)
		}
		if got != c.want {
			t.Errorf("%s: got %.80q (%d bytes), want %.80q (%d bytes)", c.name, got, len(got), c.want, len(c.want))
		}
	}
}

// BenchmarkViolationDeep: the cost does not grow with the nesting.
func BenchmarkViolationDeep(b *testing.B) {
	for _, n := range []int{10, 100, 1000, 9990} {
		schema := chain(`{"items":`, `}`, `{"type":"object","additionalProperties":false}`, n)
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(schema)))
			for b.Loop() {
				_ = Violation(schema)
			}
		})
	}
}
