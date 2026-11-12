package generate

import (
	"math"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/config"
)

// TestSampleOutputTokensBucketLimits: the histogram never panics, at the
// limits config.Validate accepts (size 1, weight 0, a size beyond int) and
// with a profile built in code that skipped it (size <= 0); the draw stays
// within 50%..100% of the bucket and is at least 1.
func TestSampleOutputTokensBucketLimits(t *testing.T) {
	r := NewRNG(7, "buckets")
	for _, c := range []struct {
		name     string
		buckets  [][]float64
		min, max int
	}{
		{"size 1", [][]float64{{1, 1}}, 1, 1},
		{"size 2", [][]float64{{2, 1}}, 1, 2},
		{"size 3", [][]float64{{3, 1}}, 1, 2},
		{"every weight 0", [][]float64{{50, 0}, {800, 0}}, 25, 50},
		{"weight 0 never drawn first", [][]float64{{800, 0}, {50, 1}}, 25, 800},
		{"size beyond int", [][]float64{{1e30, 1}}, 1, math.MaxInt},
		{"negative size set in code", [][]float64{{-4, 1}}, 1, 1},
		{"zero size set in code", [][]float64{{0, 1}}, 1, 1},
		{"minimal negative size set in code", [][]float64{{math.Inf(-1), 1}}, 1, 1},
	} {
		d := &config.TokenDist{Dist: "histogram", Buckets: c.buckets}
		for range 200 {
			if got := SampleOutputTokens(r, d, 0); got < c.min || got > c.max {
				t.Fatalf("%s: %d outside [%d, %d]", c.name, got, c.min, c.max)
			}
		}
	}
}
