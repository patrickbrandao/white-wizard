package limits_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/limits"
)

// ccCapSuite: at CachedContentMaxPerOwner live entries of an owner a new
// name is refused with ErrCachedContentsFull and nothing is written; the
// replacement of an existing name (PATCH) still works, other owners are
// apart, and a delete or an expiry frees a slot.
func ccCapSuite(t *testing.T, s limits.CachedContentStore) {
	t.Helper()
	ctx := context.Background()
	t0 := time.UnixMicro(time.Now().UnixMicro())
	const owner = "p:cap/p"
	max := limits.CachedContentMaxPerOwner
	for i := range max - 1 {
		mustCCPut(t, s, ccEntry(owner, fmt.Sprintf("cachedContents/n%04d", i), t0, time.Hour))
	}
	short := ccEntry(owner, "cachedContents/short", t0, time.Minute)
	mustCCPut(t, s, short)
	extra := ccEntry(owner, "cachedContents/extra", t0, time.Hour)
	if err := s.CachedContentPut(ctx, extra); !errors.Is(err, limits.ErrCachedContentsFull) {
		t.Fatalf("put above the cap: %v", err)
	}
	if mustCCGet(t, s, owner, extra.Name, t0) != nil {
		t.Fatal("the refused entry was written")
	}
	// A PATCH (same name) is no new entry.
	upd := ccEntry(owner, "cachedContents/n0000", t0, 2*time.Hour)
	upd.Update = t0.Add(time.Second)
	mustCCPut(t, s, upd)
	if c := mustCCGet(t, s, owner, upd.Name, t0.Add(time.Second)); c == nil || !c.Expire.Equal(upd.Expire) {
		t.Fatalf("patch when full: %+v", c)
	}
	mustCCPut(t, s, ccEntry("a:other", "cachedContents/x", t0, time.Hour))
	// A delete frees a slot.
	if err := s.CachedContentDelete(ctx, owner, "cachedContents/n0001"); err != nil {
		t.Fatal(err)
	}
	mustCCPut(t, s, extra)
	if err := s.CachedContentPut(ctx, ccEntry(owner, "cachedContents/again", t0, time.Hour)); !errors.Is(err, limits.ErrCachedContentsFull) {
		t.Fatalf("put above the cap after the delete: %v", err)
	}
	// An expired entry no longer takes a slot.
	late := ccEntry(owner, "cachedContents/late", t0.Add(2*time.Minute), time.Hour)
	mustCCPut(t, s, late)
	if mustCCGet(t, s, owner, late.Name, late.Update) == nil {
		t.Fatal("entry written after an expiry not found")
	}
}

func TestMemoryCachedContentsCap(t *testing.T) { ccCapSuite(t, limits.NewMemory()) }

func TestValkeyCachedContentsCap(t *testing.T) { ccCapSuite(t, newValkeyStore(t)) }
