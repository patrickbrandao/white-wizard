package toolargs

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/generate"
)

// The schema comes from the client: what it asks for must not decide how
// much the generator builds or keeps (spec 007, ADR 0077). Each test below
// would take minutes, or the memory of the machine, without the ceilings.

// bounded runs f and fails when it takes or allocates too much. The limits
// are loose (race detector, slow runners): what they separate is bounded
// from proportional to the number in the schema.
func bounded(t *testing.T, name string, maxAlloc uint64, f func()) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	f()
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	if took > 5*time.Second {
		t.Errorf("%s: took %v", name, took)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > maxAlloc {
		t.Errorf("%s: allocated %d bytes, limit %d", name, got, maxAlloc)
	}
}

// resetCache empties the package cache, so a test sees its own totals.
func resetCache() {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.m.Clear()
	cache.nodes, cache.bytes = 0, 0
}

// cacheTotals walks the cache: entries, nodes and text really kept.
func cacheTotals() (entries, nodes, text int) {
	cache.m.Range(func(_, v any) bool {
		e := v.(*cachedSchema)
		entries++
		nodes += e.nodes
		text += len(e.text)
		return true
	})
	return entries, nodes, text
}

func heapInUse() int64 {
	var m runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}

func repeatJoin(unit string, n int) string {
	return strings.TrimSuffix(strings.Repeat(unit+",", n), ",")
}

// selfRefs is an object with n required properties that are the object
// itself: n^8 objects for the depth limit alone.
func selfRefs(n int) string {
	props, req := make([]string, n), make([]string, n)
	for i := range props {
		props[i] = `"p` + strconv.Itoa(i) + `":{"$ref":"#"}`
		req[i] = `"p` + strconv.Itoa(i) + `"`
	}
	return `{"type":"object","properties":{` + strings.Join(props, ",") + `},"required":[` + strings.Join(req, ",") + `]}`
}

func TestBudgetSpend(t *testing.T) {
	b := &budget{left: 10}
	if !b.spend(4) || b.left != 6 || !b.spend(0) {
		t.Fatalf("spend within the budget: %+v", b)
	}
	// What does not fit ends the budget, even if something smaller would fit.
	if b.spend(7) || b.left != 0 || b.spend(1) {
		t.Fatalf("spend past the budget: %+v", b)
	}
	if !b.spend(0) {
		t.Fatal("nothing costs nothing, even with the budget over")
	}
}

func TestArrayCeiling(t *testing.T) {
	opt := DefaultOptions()
	for _, doc := range []string{
		`{"type":"array","minItems":1000000000}`,
		`{"type":"array","minItems":1000000000,"maxItems":2000000000}`,
		`{"type":"array","minItems":1000000000,"items":{"type":"integer"}}`,
	} {
		var arr []any
		bounded(t, doc, 4<<20, func() { arr = genAny(t, doc, 1, opt).([]any) })
		if len(arr) != maxArrayItems {
			t.Fatalf("%s: %d items, want the ceiling %d", doc, len(arr), maxArrayItems)
		}
	}
	// Untyped items keep their names up to the ceiling.
	arr := genAny(t, `{"type":"array","minItems":300}`, 1, opt).([]any)
	if arr[0] != "item-1" || arr[maxArrayItems-1] != "item-"+strconv.Itoa(maxArrayItems) {
		t.Fatalf("untyped items: %v ... %v", arr[0], arr[len(arr)-1])
	}
	// At the ceiling and below it, the schema decides.
	for _, n := range []int{maxArrayItems, maxArrayItems - 1, 17} {
		doc := fmt.Sprintf(`{"type":"array","minItems":%d,"maxItems":%d,"items":{"type":"boolean"}}`, n, n)
		if arr := genAny(t, doc, 1, opt).([]any); len(arr) != n {
			t.Fatalf("minItems %d: %d items", n, len(arr))
		}
	}
}

// TestArrayCeilingRespectsTheOperator: the ceiling binds what the client's
// schema asks for; max_array_len is the operator's and is not cut by it. The
// effective ceiling is the larger of the two, and the document budget holds
// either way.
func TestArrayCeilingRespectsTheOperator(t *testing.T) {
	op := DefaultOptions()
	op.MinArrayLen, op.MaxArrayLen = 1000, 1000
	// No minItems/maxItems: the operator's length, above maxArrayItems.
	for _, doc := range []string{`{"type":"array"}`, `{"type":"array","items":{"type":"boolean"}}`} {
		if arr := genAny(t, doc, 1, op).([]any); len(arr) != 1000 {
			t.Fatalf("%s with max_array_len 1000: %d items", doc, len(arr))
		}
	}
	op.MinArrayLen = 300
	for seed := int64(1); seed < 20; seed++ {
		if n := len(genAny(t, `{"type":"array"}`, seed, op).([]any)); n < 300 || n > 1000 {
			t.Fatalf("operator range 300..1000: %d items", n)
		}
	}
	// The client's huge minItems stops at the operator's maximum...
	var arr []any
	bounded(t, "minItems 1e9, max_array_len 1000", 4<<20, func() { arr = genAny(t, `{"type":"array","minItems":1000000000}`, 1, op).([]any) })
	if len(arr) != 1000 {
		t.Fatalf("minItems 1e9 with max_array_len 1000: %d items", len(arr))
	}
	// ...and at maxArrayItems when the operator's is smaller (the default 5).
	arr = genAny(t, `{"type":"array","minItems":1000000000}`, 1, DefaultOptions()).([]any)
	if len(arr) != maxArrayItems {
		t.Fatalf("minItems 1e9 with the default options: %d items", len(arr))
	}
	// An operator maximum of any size is still within the budget, and so is
	// the room reserved for the items.
	op.MinArrayLen, op.MaxArrayLen = 1, 1000000000
	for _, doc := range []string{`{"type":"array","minItems":1000000000}`, `{"type":"array","minItems":1000000000,"items":{"type":"boolean"}}`} {
		bounded(t, doc, 16<<20, func() { arr = genAny(t, doc, 1, op).([]any) }) // some 16 000 items, encoded and decoded
		// A typed item costs valueUnits plus one for its type.
		if n := len(arr); n < maxDocUnits/(valueUnits+1)-2 || n > maxDocUnits/valueUnits {
			t.Fatalf("%s with max_array_len 1e9: %d items for a budget of %d values", doc, n, maxDocUnits/valueUnits)
		}
	}
}

func TestStringCeiling(t *testing.T) {
	opt := DefaultOptions()
	var s string
	// The old concatenation copied the whole string for every word: 20 MiB
	// for these 16 KiB, and no end in sight for the 100 MB asked.
	bounded(t, "minLength 1e8", 1<<20, func() { s = genAny(t, `{"type":"string","minLength":100000000}`, 1, opt).(string) })
	if len(s) != maxStringBytes {
		t.Fatalf("minLength above the ceiling: %d bytes, want %d", len(s), maxStringBytes)
	}
	if strings.Contains(s, "  ") || strings.HasPrefix(s, " ") {
		t.Fatalf("padding must be words separated by one space: %q", s[:60])
	}
	// One byte above the ceiling is cut at the ceiling.
	if s := genAny(t, fmt.Sprintf(`{"type":"string","minLength":%d}`, maxStringBytes+1), 1, opt).(string); len(s) != maxStringBytes {
		t.Fatalf("minLength ceiling+1: %d bytes", len(s))
	}
	// At the ceiling and below it minLength is honoured with whole words,
	// as before.
	for _, n := range []int{maxStringBytes, 4096, 61} {
		for seed := int64(1); seed < 6; seed++ {
			s := genAny(t, fmt.Sprintf(`{"type":"string","minLength":%d}`, n), seed, opt).(string)
			if len(s) < n || len(s) > n+8 || strings.HasSuffix(s, " ") {
				t.Fatalf("minLength %d: %d bytes ending %q", n, len(s), s[len(s)-10:])
			}
		}
	}
	// maxLength still cuts what minLength padded.
	if s := genAny(t, `{"type":"string","minLength":100000000,"maxLength":300}`, 1, opt).(string); len(s) != 300 {
		t.Fatalf("maxLength after the ceiling: %d bytes", len(s))
	}
}

// walk counts the values of a generated document and its nulls, and hands
// every object to object.
func walk(v any, values, nulls *int, object func(map[string]any)) {
	*values++
	switch x := v.(type) {
	case nil:
		*nulls++
	case map[string]any:
		if object != nil {
			object(x)
		}
		for _, c := range x {
			walk(c, values, nulls, object)
		}
	case []any:
		for _, c := range x {
			walk(c, values, nulls, object)
		}
	}
}

func TestRefFanOutWithinBudget(t *testing.T) {
	opt := DefaultOptions()
	for _, fan := range []int{8, 10, 30} {
		doc := selfRefs(fan)
		s := mustParse(t, doc)
		for seed := int64(1); seed <= 3; seed++ {
			name := fmt.Sprintf("fan-out %d, seed %d", fan, seed)
			var out []byte
			bounded(t, name, 16<<20, func() { out, _ = Generate(s, generate.NewRNG(seed, "x"), opt) })
			if len(out) > 1<<20 {
				t.Fatalf("%s: a schema of %d bytes produced %d bytes", name, len(doc), len(out))
			}
			var v any
			if err := json.Unmarshal(out, &v); err != nil {
				t.Fatalf("%s: invalid JSON: %v", name, err)
			}
			values, nulls := 0, 0
			walk(v, &values, &nulls, func(m map[string]any) {
				// required stays present in every object that was built;
				// the value is null where the budget had ended.
				if len(m) != fan {
					t.Fatalf("%s: object with %d of %d required properties", name, len(m), fan)
				}
			})
			if _, ok := v.(map[string]any); !ok || nulls == 0 {
				t.Fatalf("%s: want an object with nulls where the budget ended, got %d nulls", name, nulls)
			}
			if values > maxDocUnits/valueUnits+fan*(opt.MaxDepth+1) {
				t.Fatalf("%s: %d values for a budget of %d", name, values, maxDocUnits/valueUnits)
			}
		}
		// GenerateMap runs on the same budget.
		var m map[string]any
		bounded(t, fmt.Sprintf("fan-out %d, map", fan), 16<<20, func() { m = GenerateMap(s, generate.NewRNG(1, "x"), opt) })
		if len(m) != fan {
			t.Fatalf("fan-out %d: map with %d properties", fan, len(m))
		}
	}
	// allOf of self-references: the merge of nothing, in bounded time.
	doc := `{"allOf":[` + repeatJoin(`{"$ref":"#"}`, 30) + `]}`
	var v any
	bounded(t, "allOf of 30 self-references", 16<<20, func() { v = genAny(t, doc, 1, opt) })
	if m, ok := v.(map[string]any); !ok || len(m) != 0 {
		t.Fatalf("allOf of self-references: %v", v)
	}
}

// maxDocBytes is the longest document the budget can pay for: a generated
// value is at most maxValueBytes for its valueUnits, and everything copied
// from the schema is paid at the size it is written with.
const maxDocBytes = maxDocUnits * maxValueBytes / valueUnits

// TestBudgetChargesWhatTheSchemaCarries: the sizes a schema node makes the
// generator walk, hash or copy on every visit are paid like the values, at
// the size json.Marshal writes them, so a large node visited many times
// cannot multiply the work or the output. Every case asks for 65 536 values
// or more; none may pass maxDocBytes of output or 32 MiB of allocation.
func TestBudgetChargesWhatTheSchemaCarries(t *testing.T) {
	opt := DefaultOptions()
	all := opt
	all.OptionalProbability = 100
	none := opt
	none.OptionalProbability = 0
	list := func(item string) string { // 256 items asked for
		return `{"type":"array","minItems":256,"items":` + item + `}`
	}
	grid := func(item string) string { return list(list(item)) } // 65 536
	props := make([]string, 20000)
	for i := range props {
		props[i] = `"` + strconv.FormatInt(int64(i), 36) + `":null`
	}
	// One-byte names that json.Marshal writes with six: the control
	// characters and <, > and &.
	var escaped, escapedNull []string
	for c := 0; c < 0x20; c++ {
		escaped = append(escaped, fmt.Sprintf(`"\u%04x":{}`, c))
		escapedNull = append(escapedNull, fmt.Sprintf(`"\u%04x":null`, c))
	}
	for _, c := range []string{"<", ">", "&"} {
		escaped = append(escaped, `"`+c+`":{}`)
		escapedNull = append(escapedNull, `"`+c+`":null`)
	}
	big := strings.Repeat("A", 200000)
	nullRef := `{"$defs":{"x":null},` + list(list(list(`{"$ref":"x"}`)))[1:] // 16 777 216 asked for
	for _, c := range []struct {
		name, doc string
		opt       Options
		maxOut    int
	}{
		{"uuid strings", grid(`{"type":"string","format":"uuid"}`), opt, maxDocBytes},
		{"date-time strings", grid(`{"type":"string","format":"date-time"}`), opt, maxDocBytes},
		{"longest numbers", grid(`{"type":"number","minimum":-1.7976931348623157e306,"maximum":-1.7976931348623157e306}`), opt, maxDocBytes},
		{"padded strings", grid(`{"type":"string","minLength":100000}`), opt, maxDocBytes},
		{"objects of one uuid", grid(`{"type":"object","properties":{"a":{"type":"string","format":"uuid"}},"required":["a"]}`), opt, maxDocBytes},
		{"nulls 12 arrays deep", strings.Repeat(`{"type":"array","minItems":256,"items":`, 12) + `{}` + strings.Repeat(`}`, 12), opt, maxDocBytes},
		// A value that costs nothing but itself: the null of a $ref to a
		// null definition.
		{"$ref to a null definition", nullRef, opt, maxDocUnits / valueUnits * len("null,")},
		{"null property schemas", grid(`{"type":"object","properties":{"a":null,"b":null,"c":null},"required":["a","b","c"]}`), opt, maxDocBytes},
		{"20 000 properties, all generated", grid(`{"type":"object","properties":{` + strings.Join(props, ",") + `}}`), all, maxDocBytes},
		{"20 000 properties, none generated", grid(`{"type":"object","properties":{` + strings.Join(props, ",") + `}}`), none, 1 << 10},
		{"names that escape, objects", grid(`{"type":"object","properties":{` + strings.Join(escaped, ",") + `}}`), all, maxDocBytes},
		{"names that escape, nulls", grid(`{"type":"object","properties":{` + strings.Join(escapedNull, ",") + `}}`), all, maxDocBytes},
		{"50 000 required names", grid(`{"type":"object","required":[` + repeatJoin(`"a"`, 50000) + `]}`), opt, 1 << 10},
		{"30 000 types", grid(`{"type":[` + repeatJoin(`"null"`, 30000) + `]}`), opt, 1 << 10},
		{"200 kB of description", grid(`{"type":"string","description":"` + big + `"}`), opt, maxDocBytes},
		{"200 kB const", list(`{"const":"` + big + `"}`), opt, 1 << 10},
		{"200 kB enum value", list(`{"enum":["` + big + `"]}`), opt, 1 << 10},
		{"200 kB $ref", grid(`{"$ref":"#/$defs/` + big + `"}`), opt, 1 << 10},
		// What json.Marshal writes longer than it came: <, > and & (six
		// bytes each) and numbers in exponent form (21 digits for four).
		{"const of 100 <", grid(`{"const":"` + strings.Repeat("<", 100) + `"}`), opt, maxDocUnits / constUnits},
		{"enum of 100 &", grid(`{"enum":["` + strings.Repeat("&", 100) + `"]}`), opt, maxDocUnits / constUnits},
		{"const of 300 1e20", list(`{"const":[` + repeatJoin(`1e20`, 300) + `]}`), opt, maxDocUnits / constUnits},
		// What costs most to decode: containers, flat and nested.
		{"const of 300 arrays", list(`{"const":[` + repeatJoin(`[]`, 300) + `]}`), opt, maxDocUnits / constUnits},
		{"const of 150 objects", list(`{"const":[` + repeatJoin(`{"a":1}`, 150) + `]}`), opt, maxDocUnits / constUnits},
		{"const of 9 000 nested arrays", list(`{"const":` + strings.Repeat("[", 9000) + strings.Repeat("]", 9000) + `}`), opt, maxDocUnits / constUnits},
		{"const of 9 000 nested objects", list(`{"const":` + strings.Repeat(`{"a":`, 9000) + `1` + strings.Repeat("}", 9000) + `}`), opt, maxDocUnits / constUnits},
		{"enum of nested objects", grid(`{"enum":[{"a":{"b":{"c":[1,2,3]}}}]}`), opt, maxDocUnits / constUnits},
	} {
		s := mustParse(t, c.doc)
		for seed := int64(1); seed <= 3; seed++ {
			var out []byte
			var err error
			bounded(t, c.name, 32<<20, func() { out, err = Generate(s, generate.NewRNG(seed, "x"), c.opt) })
			if err != nil || !json.Valid(out) || len(out) > c.maxOut {
				t.Errorf("%s: %d bytes of output (error %v), limit %d", c.name, len(out), err, c.maxOut)
			}
		}
	}
	// Every value is paid before it exists, the null of a missing schema
	// too: no document has more values than the budget has valueUnits.
	values, nulls := 0, 0
	walk(genAny(t, nullRef, 1, opt), &values, &nulls, nil)
	if values > maxDocUnits/valueUnits || nulls < 10000 {
		t.Fatalf("$ref to a null definition: %d values (%d nulls) for a budget of %d", values, nulls, maxDocUnits/valueUnits)
	}
	// A value that does not fit in what is left comes out null and ends the
	// document: 2 kB per enum value at constUnits each, 256 asked for.
	doc := `{"type":"array","minItems":256,"maxItems":256,"items":{"enum":["` + strings.Repeat("e", 2046) + `"]}}`
	paid := (maxDocUnits - valueUnits - 1) / (valueUnits + constUnits*2048)
	arr := genAny(t, doc, 1, opt).([]any)
	if n := len(arr); n != paid+1 || arr[n-1] != nil || arr[n-2] == nil {
		t.Fatalf("enum past the budget: %d items, want %d and a null; last %v", len(arr), paid, arr[len(arr)-1])
	}
	// The path heuristic is decided when the schema is compiled.
	if s := mustParse(t, `{"type":"string","description":"the Path"}`); !s.pathLike {
		t.Fatal("description naming a path")
	}
	if s := mustParse(t, `{"type":"string","description":"a name"}`); s.pathLike {
		t.Fatal("plain description")
	}
}

// TestEncodedGrowth: the bound is never below what json.Marshal really adds
// to a value it decoded, and it is zero for text that does not grow.
func TestEncodedGrowth(t *testing.T) {
	// written is the size of raw decoded and encoded again; ok is false
	// when it does not decode (a number out of range).
	written := func(raw string) (n int, ok bool) {
		var v any
		if json.Unmarshal([]byte(raw), &v) != nil {
			return 0, false
		}
		out, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		return len(out), true
	}
	// esc is a JSON escape of a code unit, as the six characters of the
	// text; lineSep is U+2028 itself, which json.Marshal escapes.
	esc := func(hex string) string { return `\` + `u` + hex }
	lineSep := string(rune(0x2028))
	for _, raw := range []string{
		`"celsius"`, `"e"`, `"1e20"`, `true`, `false`, `null`, `0`, `-12.50`, `123456789012345678901234567890`,
		`0.0000001`, `[1,2,3]`, `{"type":"x","e":[true,false,null]}`, `"a\"b\\c\/d"`,
		`"` + esc("0041") + esc("003c") + esc("0000") + `\n\t\b\f"`, `"` + esc("d83d") + esc("de00") + `"`, `"` + esc("d800") + `"`, `"` + esc("2028") + `"`,
		` { "a" : [ 1 , 2 ] } `, `""`, `[]`, `{}`,
	} {
		if n, ok := written(raw); !ok || n > len(raw) || encodedGrowth([]byte(raw)) != 0 {
			t.Errorf("%q: growth %d, written with %d bytes for %d", raw, encodedGrowth([]byte(raw)), n, len(raw))
		}
	}
	for _, raw := range []string{
		`"<"`, `">"`, `"&"`, `"<script>&amp;</script>"`, `{"<":"<"}`, `"\\<"`, `"\"<"`,
		`1e20`, `1E20`, `-1e20`, `1.5e20`, `1e+20`, `1e-6`, `1e-7`, `12345678901234567e4`, `[1e20,1e20,1e3,2E5]`, `1e400`,
		`"` + lineSep + `"`, `"` + string(rune(0x2029)) + `"`, `"é"`, `"日本語"`, "\"\xff\xfe\"", "\"a\xe2\x28\xa1b\"", `{"é<":["&",1e9,"` + lineSep + `"]}`,
	} {
		g := encodedGrowth([]byte(raw))
		if n, ok := written(raw); g == 0 || (ok && n > len(raw)+g) {
			t.Errorf("%q: growth %d, written with %d bytes for %d", raw, g, n, len(raw))
		}
	}
	// Any mix of the pieces that matter, as strings, names and numbers.
	pieces := []string{"<", ">", "&", lineSep, "é", "e", "E", `\\`, `\"`, esc("003c"), `\n`, "a", "1", " ", "\xff"}
	numbers := []string{"1e20", "2E19", "1e-5", "0", "-3.25", "7e0", "123456789e12"}
	r := generate.NewRNG(1, "growth")
	str := func() string {
		var b strings.Builder
		b.WriteByte('"')
		for n := r.IntN(8); n > 0; n-- {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		b.WriteByte('"')
		return b.String()
	}
	for i := 0; i < 2000; i++ {
		raw := `{` + str() + `:[` + str() + `,` + numbers[r.IntN(len(numbers))] + `,{"k":` + str() + `}],"n":` + numbers[r.IntN(len(numbers))] + `}`
		n, ok := written(raw)
		if limit := len(raw) + encodedGrowth([]byte(raw)); !ok || n > limit {
			t.Fatalf("%q: written with %d bytes (decoded: %v), bound %d", raw, n, ok, limit)
		}
	}
}

func TestParseLinearInDefinitions(t *testing.T) {
	resetCache()
	// 28 000 definitions in 250 kB. The old link walked every definition
	// once per node: 784 million steps, seconds; now each is linked once.
	const n = 28000
	defs := make([]string, n)
	for i := range defs {
		defs[i] = `"` + strconv.FormatInt(int64(i), 36) + `":{}`
	}
	doc := `{"type":"object","properties":{"first":{"$ref":"#/$defs/0"},"last":{"$ref":"#/$defs/` + strconv.FormatInt(n-1, 36) + `"}},"required":["first","last"],"$defs":{` + strings.Join(defs, ",") + `}}`
	if len(doc) > maxSchemaBytes {
		t.Fatalf("test schema of %d bytes is above the ceiling", len(doc))
	}
	start := time.Now()
	s := mustParse(t, doc)
	if took := time.Since(start); took > time.Second {
		t.Fatalf("Parse of %d definitions took %v", n, took)
	}
	if len(s.defs) != n {
		t.Fatalf("%d definitions", len(s.defs))
	}
	for name, d := range s.defs {
		if d.root != s {
			t.Fatalf("definition %s is not linked to the root", name)
		}
	}
	// Root, two properties and the definitions, each counted once.
	if _, nodes, _ := cacheTotals(); nodes != n+3 {
		t.Fatalf("%d nodes, want %d", nodes, n+3)
	}
	if m := genAny(t, doc, 1, DefaultOptions()).(map[string]any); m["first"] != "value" || m["last"] != "value" {
		t.Fatalf("refs to the definitions: %v", m)
	}
}

func TestParseSchemaTooLarge(t *testing.T) {
	resetCache()
	pad := func(doc string, size int) []byte { return []byte(doc + strings.Repeat(" ", size-len(doc))) }
	const doc = `{"type":"object","properties":{"a":{"const":1}},"required":["a"]}`
	// At the ceiling the schema is compiled and cached.
	atLimit := pad(doc, maxSchemaBytes)
	s, err := Parse(atLimit)
	if err != nil || s == tooLarge || len(s.Properties) != 1 {
		t.Fatalf("schema at the ceiling: %v %+v", err, s)
	}
	if again, _ := Parse(atLimit); again != s {
		t.Fatal("schema at the ceiling must be cached")
	}
	entries, _, text := cacheTotals()
	// One byte more: not compiled, not kept, arguments {} and no error,
	// whatever the text is.
	for _, raw := range [][]byte{pad(doc, maxSchemaBytes+1), []byte(strings.Repeat("{", maxSchemaBytes+1))} {
		var s *Schema
		var err error
		bounded(t, "schema above the ceiling", 64<<10, func() { s, err = Parse(raw) })
		if err != nil || s != tooLarge {
			t.Fatalf("schema above the ceiling: %v %+v", err, s)
		}
		if b, err := Generate(s, generate.NewRNG(1, "x"), DefaultOptions()); err != nil || string(b) != "{}" {
			t.Fatalf("arguments of a schema above the ceiling: %s %v", b, err)
		}
		if m := GenerateMap(s, generate.NewRNG(1, "x"), DefaultOptions()); len(m) != 0 {
			t.Fatalf("map of a schema above the ceiling: %v", m)
		}
	}
	if e, _, x := cacheTotals(); e != entries || x != text {
		t.Fatalf("a schema above the ceiling went to the cache: %d entries, %d bytes", e, x)
	}
}

func TestCacheStaysBelowItsCeilings(t *testing.T) {
	for _, c := range []struct {
		name   string
		count  int
		schema func(i int) string
	}{
		// 41 nodes in 150 bytes: the node ceiling ends each round.
		{"many nodes", 10000, func(i int) string { return fmt.Sprintf(`{"title":%d,"anyOf":[%s]}`, i, repeatJoin(`{}`, 40)) }},
		// One node and 120 kB of enum, the text that weighs most once
		// compiled: the text ceiling ends each round.
		{"heavy text", 40, func(i int) string { return fmt.Sprintf(`{"title":%d,"enum":[%s]}`, i, repeatJoin(`1`, 60000)) }},
		// What tools send: 1 kB, about 20 nodes.
		{"tool sized", 3000, func(i int) string {
			props := make([]string, 19)
			for p := range props {
				props[p] = fmt.Sprintf(`"p%d":{"type":"string","description":"parameter %d of the tool"}`, p, p)
			}
			return fmt.Sprintf(`{"type":"object","title":"tool %d","properties":{%s},"required":["p0"]}`, i, strings.Join(props, ","))
		}},
	} {
		resetCache()
		before := heapInUse()
		rounds, peakNodes, peakText := 0, 0, 0
		for i := 0; i < c.count; i++ {
			if _, err := Parse([]byte(c.schema(i))); err != nil {
				t.Fatal(err)
			}
			cache.mu.Lock()
			nodes, text := cache.nodes, cache.bytes
			cache.mu.Unlock()
			if nodes > maxCacheNodes || text > maxCacheBytes {
				t.Fatalf("%s: after %d schemas the cache holds %d nodes and %d bytes", c.name, i+1, nodes, text)
			}
			if nodes < peakNodes && text < peakText {
				rounds++
				peakNodes, peakText = 0, 0
			}
			peakNodes, peakText = max(peakNodes, nodes), max(peakText, text)
		}
		entries, nodes, text := cacheTotals()
		if nodes != cache.nodes || text != cache.bytes || entries == 0 {
			t.Fatalf("%s: totals %d nodes / %d bytes, cache holds %d entries with %d nodes / %d bytes", c.name, cache.nodes, cache.bytes, entries, nodes, text)
		}
		if rounds == 0 {
			t.Fatalf("%s: %d distinct schemas never passed a ceiling", c.name, c.count)
		}
		// ADR 0077: about 50 MB behind the cache in the worst mix measured;
		// each of these stays below 64 MiB.
		if grew := heapInUse() - before; grew > 64<<20 {
			t.Fatalf("%s: the cache retains %d bytes after %d distinct schemas", c.name, grew, c.count)
		}
		// The last schema is still served from the cache.
		last := []byte(c.schema(c.count - 1))
		a, _ := Parse(last)
		if b, _ := Parse(last); a != b {
			t.Fatalf("%s: the newest schema must be cached", c.name)
		}
	}
	resetCache()
}

func TestCacheTreeTooLargeIsNotKept(t *testing.T) {
	resetCache()
	doc := []byte(`{"anyOf":[` + repeatJoin(`{}`, maxCacheNodes) + `]}`) // maxCacheNodes+1 nodes in 98 kB
	a, err := Parse(doc)
	if err != nil || len(a.AnyOf) != maxCacheNodes {
		t.Fatalf("large tree: %v", err)
	}
	if b, _ := Parse(doc); a == b {
		t.Fatal("a tree above the node ceiling must not be cached")
	}
	if entries, nodes, text := cacheTotals(); entries != 0 || nodes != 0 || text != 0 || cache.nodes != 0 || cache.bytes != 0 {
		t.Fatalf("cache after a tree above the ceiling: %d entries, %d nodes, %d bytes", entries, nodes, text)
	}
	// It does not evict what is there either.
	small := mustParse(t, `{"type":"string"}`)
	if _, err := Parse(doc); err != nil {
		t.Fatal(err)
	}
	if mustParse(t, `{"type":"string"}`) != small {
		t.Fatal("a tree that is not kept must not empty the cache")
	}
	resetCache()
}

// TestCacheHitComparesTheText: one hash for two documents never hands the
// tree of one to the other; the seed of the hash is per process, and a hit
// is confirmed by the text.
func TestCacheHitComparesTheText(t *testing.T) {
	var c schemaCache
	a, b := &Schema{Type: []string{"string"}}, &Schema{Type: []string{"integer"}}
	docA, docB := []byte(`{"type":"string"}`), []byte(`{"type":"integer"}`)
	const key = 7
	if c.load(key, docA) != nil {
		t.Fatal("empty cache")
	}
	if c.store(key, docA, a, 1) != a || c.load(key, docA) != a {
		t.Fatal("stored tree must be served")
	}
	if got := c.load(key, docB); got != nil {
		t.Fatalf("same hash, other document: got the tree of %v", got.Type)
	}
	// The same document compiled twice at once: the first tree stays.
	if c.store(key, docA, &Schema{}, 1) != a || c.nodes != 1 || c.bytes != len(docA) {
		t.Fatalf("second store of the same document: %d nodes, %d bytes", c.nodes, c.bytes)
	}
	// The other document takes the slot, and the totals follow.
	if c.store(key, docB, b, 3) != b || c.load(key, docB) != b || c.load(key, docA) != nil {
		t.Fatal("the newer document must take the slot")
	}
	if c.nodes != 3 || c.bytes != len(docB) {
		t.Fatalf("totals after the replacement: %d nodes, %d bytes", c.nodes, c.bytes)
	}
	// Through Parse: documents that differ in one byte get their own trees.
	x, y := mustParse(t, `{"enum":["a"]}`), mustParse(t, `{"enum":["b"]}`)
	if x == y || string(x.Enum[0]) != `"a"` || string(y.Enum[0]) != `"b"` {
		t.Fatal("distinct documents must not share a tree")
	}
}

// TestCacheConcurrent: Parse and Generate from many goroutines, with enough
// distinct schemas to start the cache over many times (run with -race).
func TestCacheConcurrent(t *testing.T) {
	resetCache()
	shared := []byte(weather)
	want, _ := Generate(mustParse(t, weather), generate.NewRNG(5, "c"), DefaultOptions())
	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				own := fmt.Sprintf(`{"title":"%d-%d","type":"object","properties":{"v":{"const":%d}},"required":["v"],"anyOf":[%s]}`, g, i, i, repeatJoin(`{}`, 300))
				s, err := Parse([]byte(own))
				if err != nil || len(s.AnyOf) != 300 || string(s.Properties["v"].Const) != strconv.Itoa(i) {
					errs <- fmt.Sprintf("goroutine %d, schema %d: %v", g, i, err)
					return
				}
				w, err := Parse(shared)
				if err != nil {
					errs <- err.Error()
					return
				}
				if got, _ := Generate(w, generate.NewRNG(5, "c"), DefaultOptions()); string(got) != string(want) {
					errs <- fmt.Sprintf("goroutine %d: shared schema generated %s", g, got)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	entries, nodes, text := cacheTotals()
	if nodes != cache.nodes || text != cache.bytes || nodes > maxCacheNodes || text > maxCacheBytes || entries == 0 {
		t.Fatalf("totals %d nodes / %d bytes, cache holds %d entries with %d nodes / %d bytes", cache.nodes, cache.bytes, entries, nodes, text)
	}
	resetCache()
}
