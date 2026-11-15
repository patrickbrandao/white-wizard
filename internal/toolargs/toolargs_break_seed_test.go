package toolargs

import (
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/generate"
)

// TestBreakSameSeedSameOutput: with several candidate fields, the field
// missing_required (no required list), wrong_type and enum_mismatch break is
// chosen by the seeded RNG over sorted keys, never by map iteration order, so
// the same seed reproduces the same broken arguments (spec 011).
func TestBreakSameSeedSameOutput(t *testing.T) {
	enums := mustParse(t, `{"type":"object","properties":{
		"a":{"type":"string","enum":["x","y"]},"b":{"type":"string","enum":["x","y"]},
		"c":{"type":"string","enum":["x","y"]},"d":{"type":"string","enum":["x","y"]},
		"e":{"type":"string","enum":["x","y"]},"f":{"type":"string","enum":["x","y"]}}}`)
	free := mustParse(t, `{"type":"object"}`)
	valid := []byte(`{"a":"x","b":"y","c":"x","d":"y","e":"x","f":"y"}`)
	cases := []struct {
		kind string
		s    *Schema
	}{
		{MisMissingRequired, free},
		{MisMissingRequired, nil},
		{MisWrongType, enums},
		{MisEnumMismatch, enums},
		{MisEnumMismatch, free}, // no enum in the schema: any key of the object
	}
	for _, c := range cases {
		seen := map[string]bool{}
		for seed := int64(1); seed <= 20; seed++ {
			want := string(Break(c.s, valid, c.kind, generate.NewRNG(seed, "break")))
			seen[want] = true
			for range 100 {
				if got := string(Break(c.s, valid, c.kind, generate.NewRNG(seed, "break"))); got != want {
					t.Fatalf("%s seed %d: %s, then %s", c.kind, seed, want, got)
				}
			}
		}
		// The RNG picks the field: the seeds do not all break the same one.
		if len(seen) < 2 {
			t.Fatalf("%s: every seed broke the same field: %v", c.kind, seen)
		}
	}
}
