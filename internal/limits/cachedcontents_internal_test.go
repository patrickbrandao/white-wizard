package limits

import (
	"context"
	"testing"
	"time"
)

// TestSharedCachedContentsLocal: before any store is shared, the gemini
// driver gets the process-local memory store.
func TestSharedCachedContentsLocal(t *testing.T) {
	prev := sharedCC.Swap(nil)
	t.Cleanup(func() { sharedCC.Store(prev) })
	if SharedCachedContents() != CachedContentStore(localCC) {
		t.Fatal("not the local store")
	}
}

func ccLen(m *Memory) (owners, entries int) {
	s := m.cachedContents()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, es := range s.m {
		owners++
		entries += len(es)
	}
	return owners, entries
}

// TestMemoryCachedContentsSweep: expired entries leave memory without a
// get or list of their owner: a write of the owner drops its expired
// ones, and any write sweeps every owner at most once per ccSweepEvery.
func TestMemoryCachedContentsSweep(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	t0 := time.UnixMicro(1_800_000_000_000_000)
	put := func(owner, name string, at time.Time, ttl time.Duration) {
		t.Helper()
		if err := m.CachedContentPut(ctx, CachedContent{Owner: owner, Name: name, Create: at, Update: at, Expire: at.Add(ttl)}); err != nil {
			t.Fatal(err)
		}
	}
	put("a", "cachedContents/1", t0, time.Second)
	put("a", "cachedContents/2", t0, time.Hour)
	put("b", "cachedContents/1", t0, time.Second)
	// The owner's own write drops its expired entry.
	put("a", "cachedContents/3", t0.Add(2*time.Second), time.Hour)
	if o, n := ccLen(m); o != 2 || n != 3 {
		t.Fatalf("after a's write: %d owners, %d entries; want 2, 3 (b swept later)", o, n)
	}
	// Another owner's write after ccSweepEvery sweeps b, which never comes back.
	put("c", "cachedContents/1", t0.Add(ccSweepEvery+time.Second), time.Hour)
	if o, n := ccLen(m); o != 2 || n != 3 {
		t.Fatalf("after the sweep: %d owners, %d entries; want 2 (a, c), 3", o, n)
	}
	// Deleting the last entry of an owner drops the owner.
	if err := m.CachedContentDelete(ctx, "c", "cachedContents/1"); err != nil {
		t.Fatal(err)
	}
	if o, _ := ccLen(m); o != 1 {
		t.Fatalf("owners after the delete: %d", o)
	}
}
