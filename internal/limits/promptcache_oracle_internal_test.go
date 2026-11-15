package limits

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"testing"
	"time"
)

// oracleEntry and oracleCommit are a copy of the memory registry before
// report 487 (map scan for the expired entries, full sort for the excess),
// with the cap as a parameter, kept as the oracle of the heap version.
type oracleEntry struct {
	exp, ttl, deadline int64
}

func oracleCommit(m map[string]oracleEntry, now int64, entries []PromptCacheEntry, maxEntries int) int {
	created := 0
	for _, en := range entries {
		ttl, life := en.TTL.Milliseconds(), en.MaxLife.Milliseconds()
		old, ok := m[en.Hash]
		var e oracleEntry
		if ok && old.exp > now {
			e.ttl = max(old.ttl, ttl)
			e.deadline = old.deadline
			e.exp = max(old.exp, now+e.ttl)
		} else {
			created++
			e.ttl = ttl
			if life > 0 {
				e.deadline = now + life
			}
			e.exp = now + ttl
		}
		if e.deadline > 0 && e.exp > e.deadline {
			e.exp = e.deadline
		}
		m[en.Hash] = e
	}
	pruned := 0
	for h, e := range m {
		if pruned == pcPrune {
			break
		}
		if e.exp <= now {
			delete(m, h)
			pruned++
		}
	}
	if over := len(m) - maxEntries; over > 0 {
		type he struct {
			h   string
			exp int64
		}
		all := make([]he, 0, len(m))
		for h, e := range m {
			all = append(all, he{h, e.exp})
		}
		sort.Slice(all, func(i, j int) bool {
			if all[i].exp != all[j].exp {
				return all[i].exp < all[j].exp
			}
			return all[i].h < all[j].h
		})
		for _, x := range all[:over] {
			delete(m, x.h)
		}
	}
	return created
}

// TestPromptCacheHeapMatchesOracle (report 487): random commits, renewals,
// expiries and excess leave the same live entries (and the same count) as
// the old algorithm. Which expired entries the old map scan pruned was up
// to the map order, so only the live ones are compared field by field;
// the heap prunes the smallest expiry like Valkey.
func TestPromptCacheHeapMatchesOracle(t *testing.T) {
	ttls := []time.Duration{0, time.Second, 5 * time.Second, 30 * time.Second, time.Minute}
	for seed := uint64(1); seed <= 40; seed++ {
		r := rand.New(rand.NewPCG(seed, 487))
		maxEntries := 20 + r.IntN(200)
		keys := maxEntries + 1 + r.IntN(3*maxEntries)
		a, m := newPCAccount(), map[string]oracleEntry{}
		now := int64(1_800_000_000_000)
		for step := 0; step < 400; step++ {
			now += int64(r.IntN(4000))
			es := make([]PromptCacheEntry, r.IntN(80))
			for i := range es {
				es[i] = PromptCacheEntry{
					// Short hashes collide often, so renewals and
					// duplicates in one commit are common.
					Hash: fmt.Sprintf("%04x", r.IntN(keys)),
					TTL:  ttls[r.IntN(len(ttls))],
				}
				if r.IntN(3) == 0 {
					es[i].MaxLife = time.Duration(r.IntN(90)) * time.Second
				}
			}
			got, want := a.commit(now, es, maxEntries), oracleCommit(m, now, es, maxEntries)
			if got != want {
				t.Fatalf("seed %d step %d: created %d, oracle %d", seed, step, got, want)
			}
			pcCompare(t, seed, step, a, m, now)
		}
	}
}

func pcCompare(t *testing.T, seed uint64, step int, a *pcAccount, m map[string]oracleEntry, now int64) {
	t.Helper()
	if len(a.byHash) != len(m) || len(a.byExp) != len(m) {
		t.Fatalf("seed %d step %d: %d entries (heap %d), oracle %d", seed, step, len(a.byHash), len(a.byExp), len(m))
	}
	for i, e := range a.byExp {
		if e.idx != i || a.byHash[e.hash] != e {
			t.Fatalf("seed %d step %d: heap index broken at %d", seed, step, i)
		}
	}
	live := 0
	for h, o := range m {
		if o.exp <= now {
			continue
		}
		live++
		e, ok := a.byHash[h]
		if !ok || e.exp != o.exp || e.ttl != o.ttl || e.deadline != o.deadline {
			t.Fatalf("seed %d step %d: %s = %+v, oracle %+v", seed, step, h, e, o)
		}
	}
	for _, e := range a.byHash {
		if e.exp > now {
			live--
		}
	}
	if live != 0 {
		t.Fatalf("seed %d step %d: live entries differ from the oracle by %d", seed, step, -live)
	}
}
