package toolargs

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/generate"
)

// The schema comes from the client: no valid JSON in it may make Parse,
// Generate, GenerateMap or Break panic, or make the document fail to encode
// (spec 007). Invalid numbers are best effort, never an error.

// hostileDocs are schemas whose numbers or nulls used to end in a panic or in
// a json.Marshal error.
var hostileDocs = []string{
	`{"$defs":{"x":null}}`,
	`{"type":"object","properties":{"a":{"$ref":"#/$defs/x"}},"required":["a"],"$defs":{"x":null}}`,
	`{"definitions":{"x":null},"$ref":"#/definitions/x"}`,
	`{"type":"array","minItems":-1}`,
	`{"type":"array","maxItems":-1}`,
	`{"type":"array","minItems":-1,"maxItems":-1}`,
	`{"type":"array","minItems":-9223372036854775808,"maxItems":9223372036854775807}`,
	`{"type":"array","minItems":0,"maxItems":9223372036854775807}`,
	`{"type":"array","minItems":-5,"maxItems":9223372036854775807,"items":{"type":"integer"}}`,
	`{"type":"array","items":null,"minItems":2}`,
	`{"type":"string","maxLength":-1}`,
	`{"type":"string","minLength":-1}`,
	`{"type":"string","minLength":-1,"maxLength":-1}`,
	`{"type":"string","minLength":-9223372036854775808,"maxLength":-9223372036854775808}`,
	`{"type":"string","minLength":9223372036854775807,"maxLength":9223372036854775807}`,
	`{"type":"object","properties":{"a":null}}`,
	`{"type":"object","properties":{"a":null},"required":["a"]}`,
	`{"type":"object","properties":{"a":null,"b":{"enum":["x"]}},"required":["a","b"]}`,
	`{"type":"object","properties":{"a":{"$ref":"#/$defs/x"}},"required":["a"],"$defs":{"x":null}}`,
	`{"oneOf":[null]}`,
	`{"anyOf":[null,null]}`,
	`{"allOf":[null,{"type":"object","properties":{"a":null},"required":["a"]}]}`,
	`{"type":"integer","maximum":9223372036854775807}`,
	`{"type":"integer","minimum":-9223372036854775808}`,
	`{"type":"integer","minimum":-9223372036854775808,"maximum":9223372036854775807}`,
	`{"type":"integer","maximum":1e300}`,
	`{"type":"integer","minimum":-1e300}`,
	`{"type":"integer","minimum":-1e300,"maximum":1e300}`,
	`{"type":"integer","minimum":-1.7976931348623157e308,"maximum":1.7976931348623157e308}`,
	`{"type":"integer","minimum":1e300}`,
	`{"type":"integer","maximum":-1e300}`,
	`{"type":"integer","minimum":1e300,"maximum":1e300,"multipleOf":1e300}`,
	`{"type":"integer","exclusiveMinimum":1.7976931348623157e308}`,
	`{"type":"integer","exclusiveMaximum":-1.7976931348623157e308}`,
	`{"type":"integer","minimum":4611686018427387904,"maximum":9223372036854775807}`,
	`{"type":"integer","maximum":18446744073709551615}`,
	`{"type":"integer","maximum":1e19,"multipleOf":1e19}`,
	`{"type":"integer","minimum":-9223372036854775808,"maximum":9223372036854775807,"multipleOf":-1}`,
	`{"type":"number","minimum":-1.7976931348623157e308,"maximum":-1.7976931348623157e308}`,
	`{"type":"number","minimum":1.7976931348623157e308,"maximum":1.7976931348623157e308}`,
	`{"type":"number","minimum":-1.7976931348623157e308,"maximum":1.7976931348623157e308}`,
	`{"type":"number","minimum":1e308,"maximum":1.7e308,"multipleOf":0.9e308}`,
	`{"type":"number","minimum":1e300,"maximum":1e300,"multipleOf":1e-300}`,
	`{"type":"number","exclusiveMinimum":1.7976931348623157e308}`,
	`{"type":"number","exclusiveMaximum":-1.7976931348623157e308}`,
	`{"const":null}`,
	`{"enum":[null]}`,
	`{"const":1e999}`,
	`{"enum":[{"a":1e999,"b":[1e999]}]}`,
	`null`,
	`{}`,
}

// every runs f for each document, seed and set of options, and reports the
// first failure of each document, a panic included, instead of ending the
// test run at the first one.
func every(t *testing.T, docs []string, f func(doc string, s *Schema, seed int64, opt Options) error) {
	t.Helper()
	opts := []Options{DefaultOptions(), {}, DefaultOptions(), DefaultOptions()}
	opts[2].OptionalProbability = 100
	opts[2].MinArrayLen, opts[2].MaxArrayLen = 0, 0
	opts[3].MinArrayLen, opts[3].MaxArrayLen = -3, 3 // an operator's mistake is not a panic either
	for _, doc := range docs {
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("%s: panic: %v", doc, p)
				}
			}()
			s, err := Parse([]byte(doc))
			if err != nil {
				t.Errorf("%s: Parse: %v", doc, err)
				return
			}
			for _, opt := range opts {
				for seed := int64(1); seed <= 60; seed++ {
					if err := f(doc, s, seed, opt); err != nil {
						t.Errorf("%s, seed %d: %v", doc, seed, err)
						return
					}
				}
			}
		}()
	}
}

func TestHostileSchemasNeverPanicNorFailToEncode(t *testing.T) {
	kinds := append(append([]string{}, AllMisbehaviours...), MisTruncated, MisTrailingComma, MisSingleQuotes, "no_such_kind")
	every(t, hostileDocs, func(_ string, s *Schema, seed int64, opt Options) error {
		r := generate.NewRNG(seed, "total")
		b, err := Generate(s, r, opt)
		if err != nil || !json.Valid(b) {
			return fmt.Errorf("Generate: %q, %v", b, err)
		}
		if _, err := json.Marshal(GenerateMap(s, r, opt)); err != nil {
			return fmt.Errorf("GenerateMap does not encode: %v", err)
		}
		for _, kind := range kinds {
			for _, valid := range [][]byte{b, []byte(`{"a":"x","b":"x"}`), []byte(`{}`), nil} {
				// A copy: the trailing comma is appended to what it is given.
				Break(s, append([]byte(nil), valid...), kind, r)
			}
		}
		return nil
	})
}

// TestBreakEnumMismatchSkipsNullProperties: a null property, or one whose
// $ref names a null definition, has no enum to break; the one that has is
// still found.
func TestBreakEnumMismatchSkipsNullProperties(t *testing.T) {
	for _, doc := range []string{
		`{"type":"object","properties":{"a":null}}`,
		`{"type":"object","properties":{"a":{"$ref":"#/$defs/x"}},"$defs":{"x":null}}`,
	} {
		out := Break(mustParse(t, doc), []byte(`{"a":"v"}`), MisEnumMismatch, generate.NewRNG(1, "b"))
		if string(out) != `{"a":"not-in-enum"}` {
			t.Fatalf("%s: %s", doc, out)
		}
	}
	doc := `{"type":"object","properties":{"a":null,"b":null,"c":null,"e":{"enum":["x"]},"f":null,"g":null}}`
	for i := 0; i < 50; i++ { // map order: every position of the enum among the nulls
		out := Break(mustParse(t, doc), []byte(`{"e":"x"}`), MisEnumMismatch, generate.NewRNG(1, "b"))
		if string(out) != `{"e":"not-in-enum"}` {
			t.Fatalf("%s", out)
		}
	}
}

// intOf reads the integer Generate wrote, whatever its size.
func intOf(t *testing.T, doc string, seed int64) *big.Int {
	t.Helper()
	b, err := Generate(mustParse(t, doc), generate.NewRNG(seed, "int"), DefaultOptions())
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	f, ok := new(big.Float).SetPrec(2048).SetString(string(b))
	if !ok {
		t.Fatalf("%s: not a number: %s", doc, b)
	}
	v, acc := f.Int(nil)
	if acc != big.Exact {
		t.Fatalf("%s: not an integer: %s", doc, b)
	}
	return v
}

func bigOf(t *testing.T, s string) *big.Int {
	t.Helper()
	f, ok := new(big.Float).SetPrec(2048).SetString(s)
	if !ok {
		t.Fatal(s)
	}
	v, _ := f.Int(nil)
	return v
}

// TestIntegerRangesBeyondInt64: an integer schema with bounds at or past the
// ends of int64 (what generators write for int64 and uint64 fields) gets a
// value inside [minimum, maximum], and the whole of a huge range is used.
func TestIntegerRangesBeyondInt64(t *testing.T) {
	const minInt, maxInt = "-9223372036854775808", "9223372036854775807"
	for _, c := range []struct {
		doc, lo, hi string
		// negative and high (above 2^61) tell that the draw is not stuck at
		// one end.
		negative, high bool
	}{
		{`{"type":"integer","maximum":9223372036854775807}`, "0", maxInt, false, true},
		{`{"type":"integer","minimum":-9223372036854775808}`, minInt, "100", true, false},
		{`{"type":"integer","minimum":-9223372036854775808,"maximum":9223372036854775807}`, minInt, maxInt, true, true},
		{`{"type":"integer","maximum":18446744073709551615}`, "0", maxInt, false, true},
		{`{"type":"integer","maximum":1e19}`, "0", maxInt, false, true},
		{`{"type":"integer","maximum":1e300}`, "0", maxInt, false, true},
		{`{"type":"integer","minimum":-1e300}`, minInt, "100", true, false},
		{`{"type":"integer","minimum":-1e300,"maximum":1e300}`, minInt, maxInt, true, true},
		{`{"type":"integer","minimum":-1.7976931348623157e308,"maximum":1.7976931348623157e308}`, minInt, maxInt, true, true},
		{`{"type":"integer","minimum":-4611686018427387904,"maximum":4611686018427387904}`, "-4611686018427387904", "4611686018427387904", true, true},
		{`{"type":"integer","minimum":4611686018427387904,"maximum":9223372036854775807}`, "4611686018427387904", maxInt, false, true},
		// No int64 is in the range: the value is still inside it.
		{`{"type":"integer","minimum":1e300}`, "1e300", "1e300", false, true},
		{`{"type":"integer","minimum":9223372036854775808,"maximum":1e19}`, "9223372036854775808", "1e19", false, true},
		{`{"type":"integer","minimum":-1e300,"maximum":-1e300}`, "-1e300", "-1e300", true, false},
		{`{"type":"integer","minimum":-1e300,"maximum":-1e299}`, "-1e300", "-1e299", true, false},
		{`{"type":"integer","exclusiveMinimum":-1e300,"exclusiveMaximum":-9223372036854775808}`, "-1e300", minInt, true, false},
	} {
		lo, hi := bigOf(t, c.lo), bigOf(t, c.hi)
		mark := new(big.Int).Lsh(big.NewInt(1), 61)
		var negative, high bool
		for seed := int64(1); seed <= 300; seed++ {
			v := intOf(t, c.doc, seed)
			if v.Cmp(lo) < 0 || v.Cmp(hi) > 0 {
				t.Fatalf("%s, seed %d: %s is outside [%s, %s]", c.doc, seed, v, lo, hi)
			}
			negative = negative || v.Sign() < 0
			high = high || v.Cmp(mark) > 0
		}
		if negative != c.negative || high != c.high {
			t.Errorf("%s: negative values %v (want %v), values above 2^61 %v (want %v)", c.doc, negative, c.negative, high, c.high)
		}
	}
}

// TestInvalidSizesAreBestEffort: a negative minItems, maxItems, minLength or
// maxLength means nothing; the array is empty or of the size the valid bound
// allows, and the string is not cut.
func TestInvalidSizesAreBestEffort(t *testing.T) {
	sizes := func(doc string, opt Options) (lo, hi int) {
		lo = math.MaxInt
		for seed := int64(1); seed <= 200; seed++ {
			arr, ok := genAny(t, doc, seed, opt).([]any)
			if !ok {
				t.Fatalf("%s: not an array", doc)
			}
			lo, hi = min(lo, len(arr)), max(hi, len(arr))
		}
		return lo, hi
	}
	for _, c := range []struct {
		doc    string
		lo, hi int
	}{
		{`{"type":"array","minItems":-1}`, 0, 5},
		{`{"type":"array","minItems":-1,"maxItems":-1}`, 0, 0},
		{`{"type":"array","minItems":-9223372036854775808,"maxItems":-9223372036854775808}`, 0, 0},
		{`{"type":"array","maxItems":-1}`, 1, 1}, // below the default minimum: the minimum, as any maxItems below it
		{`{"type":"array","minItems":0,"maxItems":9223372036854775807}`, maxArrayItems, maxArrayItems},
		{`{"type":"array","minItems":-9223372036854775808,"maxItems":9223372036854775807}`, 0, maxArrayItems},
		{`{"type":"array","minItems":3,"maxItems":9223372036854775807,"items":{"type":"boolean"}}`, maxArrayItems, maxArrayItems},
	} {
		if lo, hi := sizes(c.doc, DefaultOptions()); lo != c.lo || hi != c.hi {
			t.Errorf("%s: sizes %d..%d, want %d..%d", c.doc, lo, hi, c.lo, c.hi)
		}
	}
	for _, doc := range []string{`{"type":"string","maxLength":-1}`, `{"type":"string","minLength":-1,"maxLength":-9223372036854775808}`} {
		for seed := int64(1); seed <= 50; seed++ {
			want := genAny(t, `{"type":"string"}`, seed, DefaultOptions())
			if got := genAny(t, doc, seed, DefaultOptions()); got != want || got == "" {
				t.Fatalf("%s, seed %d: %q, want the string without a maxLength, %q", doc, seed, got, want)
			}
		}
	}
	if got := genAny(t, `{"type":"string","minLength":-1,"maxLength":0}`, 1, DefaultOptions()); got != "" {
		t.Fatalf("maxLength 0 still cuts: %q", got)
	}
}

// TestNumbersAtTheEndsOfFloat64: bounds at the largest float64 give a value
// inside them; nothing overflows into a value JSON cannot write.
func TestNumbersAtTheEndsOfFloat64(t *testing.T) {
	const top = math.MaxFloat64
	for _, c := range []struct {
		doc    string
		lo, hi float64
	}{
		{`{"type":"number","minimum":-1.7976931348623157e308,"maximum":-1.7976931348623157e308}`, -top, -top},
		{`{"type":"number","minimum":1.7976931348623157e308,"maximum":1.7976931348623157e308}`, top, top},
		{`{"type":"number","minimum":-1.7976931348623157e308,"maximum":1.7976931348623157e308}`, -top, top},
		{`{"type":"number","minimum":1e307,"maximum":1.7976931348623157e308}`, 1e307, top},
		// multipleOf rounds to the nearest multiple, inside the range or not;
		// the multiple past float64 is not taken.
		{`{"type":"number","minimum":1e308,"maximum":1.7e308,"multipleOf":0.9e308}`, 0.9e308, 1.7e308},
		{`{"type":"number","minimum":1e300,"maximum":1e300,"multipleOf":1e-300}`, 1e300, 1e300},
		{`{"type":"number","exclusiveMinimum":1.7976931348623157e308}`, top, top},
		{`{"type":"number","minimum":-1.7976931348623157e308,"exclusiveMaximum":-1.7976931348623157e308}`, -top, -top},
	} {
		var negative, positive bool
		for seed := int64(1); seed <= 200; seed++ {
			v, ok := genAny(t, c.doc, seed, DefaultOptions()).(float64)
			if !ok || math.IsInf(v, 0) || math.IsNaN(v) || v < c.lo || v > c.hi {
				t.Fatalf("%s, seed %d: %v is outside [%v, %v]", c.doc, seed, v, c.lo, c.hi)
			}
			negative, positive = negative || v < 0, positive || v > 0
		}
		if c.lo == -top && c.hi == top && (!negative || !positive) {
			t.Errorf("%s: the whole range gives both signs", c.doc)
		}
	}
}

// FuzzParseGenerateBreak: whatever the client sends as a schema, compiling
// it, generating from it and breaking the result never panics, and what is
// generated is always a JSON document. The seeds run in every go test.
func FuzzParseGenerateBreak(f *testing.F) {
	for i, doc := range append(append([]string{}, hostileDocs...), pinnedDocs...) {
		f.Add([]byte(doc), int64(i+1), uint8(i))
	}
	for _, doc := range []string{
		``, ` `, `[]`, `"x"`, `{"type":5}`, `{"type":["null"]}`, `{"required":true}`, `{"items":[{"type":"string"}]}`,
		`{"minItems":1.5}`, `{"minimum":"1"}`, `{"properties":[]}`, `{"enum":{}}`, `{"type":"string","format":"uuid","maxLength":-3}`,
		`{"type":"array","items":{"$ref":"#"},"minItems":-2,"maxItems":300}`,
		`{"type":"object","properties":{"a":{"$ref":"#/definitions/a"}},"definitions":{"a":{"$ref":"#/definitions/a"}},"required":["a"]}`,
		`{"allOf":[{"$ref":"#"},{"$ref":"#"}],"properties":{"n":{"type":"number","multipleOf":1e-320}}}`,
		`{"type":"integer","minimum":0.5,"maximum":0.7,"multipleOf":0.1}`,
		`{"type":"integer","exclusiveMinimum":9223372036854775807,"exclusiveMaximum":-9223372036854775808}`,
	} {
		f.Add([]byte(doc), int64(7), uint8(len(doc)))
	}
	kinds := append(append([]string{}, AllMisbehaviours...), MisTruncated, MisTrailingComma, MisSingleQuotes, "")
	f.Fuzz(func(t *testing.T, raw []byte, seed int64, pick uint8) {
		if len(raw) > 4<<10 {
			return // the size ceilings have tests of their own
		}
		s, err := Parse(raw)
		if err != nil {
			return // not a schema: the caller answers without arguments
		}
		if s == nil {
			t.Fatal("Parse returned neither a schema nor an error")
		}
		opt := DefaultOptions()
		if pick&1 == 1 {
			opt = Options{OptionalProbability: 100}
		}
		r := generate.NewRNG(seed, "fuzz")
		b, err := Generate(s, r, opt)
		if err != nil || !json.Valid(b) {
			t.Fatalf("Generate(%q): %q, %v", raw, b, err)
		}
		if len(b) > maxDocUnits*maxValueBytes/valueUnits {
			t.Fatalf("Generate(%q): %d bytes", raw, len(b))
		}
		if _, err := json.Marshal(GenerateMap(s, r, opt)); err != nil {
			t.Fatalf("GenerateMap(%q): %v", raw, err)
		}
		kind := kinds[int(pick>>1)%len(kinds)]
		Break(s, append([]byte(nil), b...), kind, r)
		Break(nil, b, kind, r)
	})
}

// TestIntegerDrawUnchangedInsideInt64: a range that int64 holds and counts is
// drawn with the expression the generator always used, so the arguments of a
// seed do not change (spec 007).
func TestIntegerDrawUnchangedInsideInt64(t *testing.T) {
	for _, c := range [][2]float64{
		{0, 100},
		{1, 7},
		{-5, 5},
		{0.5, 3.7},
		{0.9, 3.1},
		{-1, 1 << 53},
		{7, 7},
		{-(1 << 63), -(1 << 63)},
		{-(1 << 63), -1024},
		{-(1 << 62), 1 << 61},
		{0, 1<<63 - 1024},
		{1 << 62, 1<<63 - 1024},
	} {
		lo, hi := c[0], c[1]
		for seed := int64(1); seed <= 100; seed++ {
			was := generate.NewRNG(seed, "draw")
			want := int64(lo) + was.Int64N(int64(hi-lo)+1)
			now := generate.NewRNG(seed, "draw")
			got, ok := genInt(now, lo, hi)
			if !ok || got != want || now.Uint64() != was.Uint64() {
				t.Fatalf("[%v, %v], seed %d: %d (ok %v), want %d and the same state of the RNG", lo, hi, seed, got, ok, want)
			}
		}
	}
	// A maximum of 2^63 with a positive minimum: the one draw that used to
	// wrap past int64 is the last value instead.
	for seed := int64(1); seed <= 100; seed++ {
		v, ok := genInt(generate.NewRNG(seed, "draw"), 1<<62, 1<<63)
		if !ok || v < 1<<62 {
			t.Fatalf("seed %d: %d (ok %v)", seed, v, ok)
		}
	}
}
