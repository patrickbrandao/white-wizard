package limits

import (
	"fmt"
	"testing"
	"time"
)

var pcCostAcct = Entity{Kind: KindAccount, ID: "acct-pc-cost"}

// pcFilled returns a registry whose account holds n live entries with an
// hour of TTL, committed at now.
func pcFilled(n int, now time.Time) *pcShards {
	p := newPCShards()
	es := make([]PromptCacheEntry, 0, PromptCacheMaxCandidates)
	for i := 0; i < n; i++ {
		es = append(es, PromptCacheEntry{Hash: fmt.Sprintf("%032x", i), TTL: time.Hour})
		if len(es) == cap(es) || i == n-1 {
			p.commit(pcCostAcct, es, now)
			es = es[:0]
		}
	}
	return p
}

// pcCommitNew commits rounds fresh prefixes, one per commit, and returns
// the best average time of three passes.
func pcCommitNew(p *pcShards, now time.Time, rounds int, next *int) time.Duration {
	best := time.Duration(1<<63 - 1)
	for pass := 0; pass < 3; pass++ {
		start := time.Now()
		for i := 0; i < rounds; i++ {
			*next++
			p.commit(pcCostAcct, []PromptCacheEntry{{Hash: fmt.Sprintf("n%031x", *next), TTL: 2 * time.Hour}}, now)
		}
		best = min(best, time.Since(start)/time.Duration(rounds))
	}
	return best
}

// TestPromptCacheCommitCostIsNotLinear (report 487): with the account at
// the cap and new prefixes arriving, a commit costs about the same as with
// a small account. The old code scanned and sorted the whole map on every
// commit (64 times the entries here, so far above the margin).
func TestPromptCacheCommitCostIsNotLinear(t *testing.T) {
	const small = PromptCacheMaxEntries / 64
	now := time.UnixMilli(1_800_000_000_000)
	next := 0
	ps := pcFilled(small, now)
	tSmall := pcCommitNew(ps, now, 200, &next)
	pf := pcFilled(PromptCacheMaxEntries, now)
	tFull := pcCommitNew(pf, now, 200, &next)
	// The cap dropped the oldest entries, ties by hash.
	if i := pf.lookup(pcCostAcct, []string{fmt.Sprintf("%032x", 0), fmt.Sprintf("%032x", 600)}, now); i != 1 {
		t.Fatalf("lookup on the full account = %d, want 1", i)
	}
	t.Logf("commit: small account %v, full account %v", tSmall, tFull)
	if tFull > 16*tSmall+20*time.Microsecond {
		t.Fatalf("a commit on the full account took %v, %v on one with %d entries: cost grows with the account", tFull, tSmall, small)
	}
}

// BenchmarkPromptCacheCommit (report 487): one account at the cap, nothing
// expired; NewPrefix adds one prefix per commit (one entry over the cap),
// Renew renews a live one.
func BenchmarkPromptCacheCommit(b *testing.B) {
	now := time.UnixMilli(1_800_000_000_000)
	b.Run("NewPrefix", func(b *testing.B) {
		p := pcFilled(PromptCacheMaxEntries, now)
		es := make([][]PromptCacheEntry, b.N)
		for i := range es {
			es[i] = []PromptCacheEntry{{Hash: fmt.Sprintf("n%031x", i), TTL: 2 * time.Hour}}
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			p.commit(pcCostAcct, es[i], now)
		}
	})
	b.Run("Renew", func(b *testing.B) {
		p := pcFilled(PromptCacheMaxEntries, now)
		es := []PromptCacheEntry{{Hash: fmt.Sprintf("%032x", 7), TTL: time.Hour}}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			p.commit(pcCostAcct, es, now)
		}
	})
}
