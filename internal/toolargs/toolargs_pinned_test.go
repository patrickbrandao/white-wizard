package toolargs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/generate"
)

// pinnedDocs are schemas far below every ceiling of the package: what tools
// really send.
var pinnedDocs = []string{
	weather,
	`{"type":"object"}`,
	`{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"string"}}}`,
	`{"type":"object","properties":{"self":{"$ref":"#"},"v":{"const":1}},"required":["self","v"]}`,
	`{
	  "type":"object",
	  "properties":{
	    "c":{"const":{"k":1}},
	    "e":{"enum":[1,2,3]},
	    "one":{"oneOf":[{"type":"string","enum":["o"]},{"type":"integer"}]},
	    "any":{"anyOf":[{"type":"boolean"},{"type":"null"}]},
	    "all":{"allOf":[{"type":"object","properties":{"a":{"const":1}},"required":["a"]},{"type":"object","properties":{"b":{"type":"number"}},"required":["b"]}]},
	    "def":{"$ref":"#/definitions/D"},
	    "dfs":{"$ref":"#/$defs/E"},
	    "missing":{"$ref":"#/$defs/nope"}
	  },
	  "required":["c","e","one","any","all","def","dfs","missing"],
	  "definitions":{"D":{"type":"string","enum":["d","dd"]}},
	  "$defs":{"E":{"type":"object","properties":{"n":{"$ref":"#/definitions/D"},"list":{"type":"array","items":{"$ref":"#/$defs/E"}}},"required":["n"]}}
	}`,
	`{"type":"array"}`,
	`{"type":"array","items":{"type":"integer"},"minItems":4,"maxItems":1}`,
	`{"type":"array","items":{"type":"array","items":{"type":"string","format":"uuid"},"minItems":3,"maxItems":9},"minItems":2,"maxItems":40}`,
	`{"type":"string","minLength":60}`,
	`{"type":"string","minLength":1,"maxLength":3}`,
	`{"type":"string","minLength":900,"maxLength":1000}`,
	`{"type":"string","pattern":"^/etc/.*"}`,
	`{"type":"object","properties":{"file":{"type":"string","description":"File PATH to read"},"at":{"type":"string","format":"date-time"},"mail":{"type":"string","format":"email"},"ip":{"type":"string","format":"ipv4"}},"required":["file"]}`,
	`{"type":"integer","minimum":5,"maximum":50,"multipleOf":10}`,
	`{"type":"number","exclusiveMinimum":1,"exclusiveMaximum":2}`,
	`{"type":["null","integer"],"minimum":4,"maximum":9}`,
	`{"description":"nothing"}`,
}

// TestGenerateDrawSequencePinned: for schemas below the ceilings, the
// arguments of a seed are the ones the generator produced before it had a
// budget (spec 007, ADR 0077): same draws from the RNG, in the same order,
// and the RNG left in the same state. The digest was taken from that
// generator; it changes only when the generation itself is meant to change.
func TestGenerateDrawSequencePinned(t *testing.T) {
	const want = "b030216181db9a9fc3602c928d40c3afaebb6d05c66ccebc57d5e1e03c087381"
	opts := []Options{DefaultOptions(), DefaultOptions(), DefaultOptions(), {}}
	opts[1].OptionalProbability = 100
	opts[2].OptionalProbability = 0
	opts[2].MinArrayLen, opts[2].MaxArrayLen = 2, 3
	h := sha256.New()
	for _, doc := range pinnedDocs {
		s := mustParse(t, doc)
		for _, opt := range opts {
			for seed := int64(1); seed <= 50; seed++ {
				r := generate.NewRNG(seed, "pinned")
				b, err := Generate(s, r, opt)
				if err != nil {
					t.Fatal(err)
				}
				m, _ := json.Marshal(GenerateMap(s, r, opt))
				fmt.Fprintf(h, "%s\n%s\n%d\n", b, m, r.IntN(1<<30))
			}
		}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		t.Fatalf("arguments changed for schemas below the ceilings: digest %s, want %s", got, want)
	}
}
