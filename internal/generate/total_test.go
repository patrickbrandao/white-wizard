package generate

import (
	"math"
	"testing"
)

// TestBetweenAnyBounds: Between is in [lo, hi] for every pair of ints, the
// ones whose width does not fit an int included (a client's schema asks for
// 0 to MaxInt items), and a width that fits is drawn as IntN always drew it.
func TestBetweenAnyBounds(t *testing.T) {
	for _, c := range [][2]int{
		{0, math.MaxInt},
		{-1, math.MaxInt},
		{math.MinInt, math.MaxInt},
		{math.MinInt, 0},
		{math.MinInt, -1},
		{math.MinInt, math.MinInt + 1},
		{math.MaxInt - 1, math.MaxInt},
		{-5, math.MaxInt - 5},
		{-(1 << 62), 1 << 62},
	} {
		lo, hi := c[0], c[1]
		var low, high bool
		mid := lo + int((uint64(hi)-uint64(lo))/2) // the middle, without the width overflowing
		for seed := int64(1); seed <= 200; seed++ {
			v := NewRNG(seed, "between").Between(lo, hi)
			if v < lo || v > hi {
				t.Fatalf("Between(%d, %d) = %d", lo, hi, v)
			}
			low, high = low || v <= mid, high || v > mid
		}
		if !low || !high {
			t.Errorf("Between(%d, %d) stays on one side of the range", lo, hi)
		}
	}
	for _, c := range [][2]int{{0, 1}, {2, 4}, {-7, 7}, {8, 40}, {1, 1 << 40}, {math.MinInt, -1 << 62}, {0, math.MaxInt - 1}} {
		lo, hi := c[0], c[1]
		for seed := int64(1); seed <= 100; seed++ {
			was, now := NewRNG(seed, "between"), NewRNG(seed, "between")
			if got, want := now.Between(lo, hi), lo+was.IntN(hi-lo+1); got != want || now.Uint64() != was.Uint64() {
				t.Fatalf("Between(%d, %d), seed %d: %d, want %d and the same state of the RNG", lo, hi, seed, got, want)
			}
		}
	}
}

// TestTrimToTokensNegativeLimit: a negative limit is no room at all, with
// every kind of tokenizer.
func TestTrimToTokensNegativeLimit(t *testing.T) {
	for name, tk := range map[string]Tokenizer{"simulated": Simulated{}, "prefix": subTok{}, "join": joinTok{}} {
		for _, max := range []int{-1, -40, math.MinInt} {
			if got := TrimToTokens(tk, "some text to cut", max); got != "" {
				t.Errorf("%s, max %d: %q", name, max, got)
			}
			if got := TrimToTokens(tk, "", max); got != "" {
				t.Errorf("%s, max %d, empty text: %q", name, max, got)
			}
		}
	}
}
