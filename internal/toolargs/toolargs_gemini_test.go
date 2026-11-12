package toolargs

import (
	"bytes"
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/generate"
)

// Gemini's Schema (spec 007, "Tool calls"): the types are the names of its
// Type enum, in upper case (OBJECT, STRING, INTEGER, NUMBER, BOOLEAN, ARRAY,
// NULL), and its int64 fields (minItems, maxItems, minLength, maxLength) are
// written by proto JSON as strings. Both forms compile to the same schema as
// their JSON Schema twin.

// geminiTrip is a FunctionDeclaration.parameters as the Google SDKs send it.
const geminiTrip = `{
 "type":"OBJECT",
 "properties":{
   "city":{"type":"STRING"},
   "days":{"type":"INTEGER","format":"int32","minimum":1,"maximum":7},
   "budget":{"type":"NUMBER","format":"double"},
   "direct":{"type":"BOOLEAN"},
   "stops":{"type":"ARRAY","items":{"type":"STRING"},"minItems":"2","maxItems":"3"},
   "class":{"type":"STRING","format":"enum","enum":["economy","business"]},
   "note":{"type":"STRING","nullable":true},
   "nothing":{"type":"NULL"},
   "hotel":{"type":"OBJECT","properties":{"stars":{"type":"INTEGER","format":"int64"},"name":{"type":"STRING","minLength":"30","maxLength":"40"}},"required":["stars","name"]}
 },
 "required":["city","days","budget","direct","stops","class","note","nothing","hotel"]
}`

// lowerTypes rewrites every upper-case type of doc as JSON Schema names it.
func lowerTypes(doc string) string {
	for _, typ := range []string{"OBJECT", "STRING", "INTEGER", "NUMBER", "BOOLEAN", "ARRAY", "NULL"} {
		doc = strings.ReplaceAll(doc, `"type":"`+typ+`"`, `"type":"`+strings.ToLower(typ)+`"`)
	}
	return doc
}

// TestGeminiUpperCaseTypes: every type of Gemini's enum gives a value of that
// type and the required properties are all there.
func TestGeminiUpperCaseTypes(t *testing.T) {
	for seed := int64(1); seed <= 50; seed++ {
		m, ok := genAny(t, geminiTrip, seed, DefaultOptions()).(map[string]any)
		if !ok {
			t.Fatalf("seed %d: the arguments are not an object", seed)
		}
		if s, ok := m["city"].(string); !ok || s == "" {
			t.Fatalf("seed %d: STRING gave %#v", seed, m["city"])
		}
		if n, ok := m["days"].(float64); !ok || n != float64(int64(n)) || n < 1 || n > 7 {
			t.Fatalf("seed %d: INTEGER gave %#v", seed, m["days"])
		}
		if _, ok := m["budget"].(float64); !ok {
			t.Fatalf("seed %d: NUMBER gave %#v", seed, m["budget"])
		}
		if _, ok := m["direct"].(bool); !ok {
			t.Fatalf("seed %d: BOOLEAN gave %#v", seed, m["direct"])
		}
		stops, ok := m["stops"].([]any)
		if !ok || len(stops) < 2 || len(stops) > 3 {
			t.Fatalf("seed %d: ARRAY with minItems \"2\" and maxItems \"3\" gave %#v", seed, m["stops"])
		}
		for _, s := range stops {
			if _, ok := s.(string); !ok {
				t.Fatalf("seed %d: items of STRING gave %#v", seed, s)
			}
		}
		if c := m["class"]; c != "economy" && c != "business" {
			t.Fatalf("seed %d: enum gave %#v", seed, c)
		}
		if _, ok := m["note"].(string); !ok {
			t.Fatalf("seed %d: a nullable STRING gave %#v", seed, m["note"])
		}
		if v, ok := m["nothing"]; !ok || v != nil {
			t.Fatalf("seed %d: NULL gave %#v (present %v)", seed, v, ok)
		}
		hotel, ok := m["hotel"].(map[string]any)
		if !ok {
			t.Fatalf("seed %d: a nested OBJECT gave %#v", seed, m["hotel"])
		}
		if n, ok := hotel["stars"].(float64); !ok || n != float64(int64(n)) {
			t.Fatalf("seed %d: INTEGER int64 gave %#v", seed, hotel["stars"])
		}
		if s, ok := hotel["name"].(string); !ok || len(s) < 30 || len(s) > 40 {
			t.Fatalf("seed %d: minLength \"30\" and maxLength \"40\" gave %#v", seed, hotel["name"])
		}
	}
}

// TestGeminiSchemaEqualsItsJSONSchemaTwin: the upper-case types and the
// sizes written as strings draw what the lower-case types and the numbers
// draw, value by value, and leave the RNG in the same state.
func TestGeminiSchemaEqualsItsJSONSchemaTwin(t *testing.T) {
	twin := lowerTypes(geminiTrip)
	for _, size := range []string{"2", "3", "30", "40"} {
		twin = strings.ReplaceAll(twin, `:"`+size+`"`, ":"+size)
	}
	if strings.Contains(twin, "OBJECT") || strings.Contains(twin, `"2"`) || twin == geminiTrip {
		t.Fatalf("the twin is not JSON Schema: %s", twin)
	}
	docs := [][2]string{
		{geminiTrip, twin},
		{`{"type":"ARRAY","items":{"type":"INTEGER"}}`, `{"type":"array","items":{"type":"integer"}}`},
		{`{"type":["NULL","Integer"],"minimum":4,"maximum":9}`, `{"type":["null","integer"],"minimum":4,"maximum":9}`},
		// A lower-case root with upper-case children, and the other way round.
		{`{"type":"object","properties":{"a":{"type":"BOOLEAN"},"b":{"type":"NUMBER"}},"required":["a","b"]}`, `{"type":"object","properties":{"a":{"type":"boolean"},"b":{"type":"number"}},"required":["a","b"]}`},
		{`{"type":"OBJECT","properties":{"a":{"type":"array","items":{"type":"STRING"}}},"required":["a"]}`, `{"type":"object","properties":{"a":{"type":"array","items":{"type":"string"}}},"required":["a"]}`},
		{`{"type":"STRING","minLength":"60"}`, `{"type":"string","minLength":60}`},
		{`{"type":"STRING","maxLength":"3"}`, `{"type":"string","maxLength":3}`},
		{`{"type":"ARRAY","minItems":"-1","maxItems":"+2"}`, `{"type":"array","minItems":-1,"maxItems":2}`},
	}
	for _, d := range docs {
		gem, std := mustParse(t, d[0]), mustParse(t, d[1])
		for _, opt := range []Options{DefaultOptions(), {OptionalProbability: 100}} {
			for seed := int64(1); seed <= 50; seed++ {
				rg, rs := generate.NewRNG(seed, "twin"), generate.NewRNG(seed, "twin")
				got, err := Generate(gem, rg, opt)
				if err != nil {
					t.Fatal(err)
				}
				want, err := Generate(std, rs, opt)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) || rg.Uint64() != rs.Uint64() {
					t.Fatalf("%s, seed %d: %s, want %s and the same state of the RNG", d[0], seed, got, want)
				}
			}
		}
	}
}

// TestGeminiResponseSchemaRoot: an upper-case root alone, as responseSchema
// sends it, is the object and not the placeholder of an unknown type.
func TestGeminiResponseSchemaRoot(t *testing.T) {
	for _, doc := range []string{`{"type":"OBJECT"}`, `{"type":"Object"}`} {
		if m, ok := genAny(t, doc, 1, DefaultOptions()).(map[string]any); !ok || len(m) != 0 {
			t.Fatalf("%s: %#v, want the empty object", doc, m)
		}
	}
	if s := mustParse(t, `{"type":["NULL","STRING"]}`); len(s.Type) != 2 || s.Type[0] != "null" || s.Type[1] != "string" {
		t.Fatalf("type list: %v", s.Type)
	}
}

// TestSizesWrittenAsStrings: a size is a JSON integer or the same integer in
// a string; anything else is still not a schema.
func TestSizesWrittenAsStrings(t *testing.T) {
	s := mustParse(t, `{"minItems":"2","maxItems":"9","minLength":"0","maxLength":"-1","items":null}`)
	if s.MinItems == nil || *s.MinItems != 2 || s.MaxItems == nil || *s.MaxItems != 9 || s.MinLength == nil || *s.MinLength != 0 || s.MaxLength == nil || *s.MaxLength != -1 {
		t.Fatalf("sizes: %v %v %v %v", s.MinItems, s.MaxItems, s.MinLength, s.MaxLength)
	}
	if s := mustParse(t, `{"minItems":null,"maxLength":null}`); s.MinItems != nil || s.MaxLength != nil {
		t.Fatalf("a null size is no size: %v %v", s.MinItems, s.MaxLength)
	}
	for _, doc := range []string{
		`{"minItems":"two"}`, `{"minItems":""}`, `{"maxItems":"1.5"}`, `{"maxItems":1.5}`, `{"minLength":" 2"}`, `{"minLength":"1e2"}`, `{"minLength":1e2}`,
		`{"maxLength":true}`, `{"maxLength":[2]}`, `{"maxLength":{}}`, `{"minItems":"9223372036854775808"}`, `{"minItems":9223372036854775808}`,
		`{"properties":{"a":{"items":{"maxItems":"x"}}}}`,
	} {
		if s, err := Parse([]byte(doc)); err == nil || !strings.Contains(err.Error(), "tool schema") {
			t.Errorf("%s: schema %+v, error %v; want an error of the schema", doc, s, err)
		}
	}
}
