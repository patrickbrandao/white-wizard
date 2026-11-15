package limits_test

import (
	"context"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/limits"
)

// TestValkeyOTPMDebtTTL (report 491): after a Finish that leaves the otpm
// bucket in debt, the real PTTL of P:tb:E covers the time until the bucket
// is full again (the TTL runs on the wall clock, so the contract suite with
// its injected clock cannot see it), a later Finish never shortens it and
// the TTL is capped at the 30 days an idle entity lives.
func TestValkeyOTPMDebtTTL(t *testing.T) {
	v := newValkeyStore(t)
	ctx := context.Background()
	c := v.Client()
	pttl := func(key string) int64 {
		t.Helper()
		n, err := c.Do(ctx, c.B().Pttl().Key(key).Build()).AsInt64()
		if err != nil {
			t.Fatalf("PTTL %s: %v", key, err)
		}
		return n
	}
	run := func(id string, otpm, out int) string {
		t.Helper()
		e := limits.Entity{Kind: limits.KindKey, ID: id}
		subs := []limits.Subject{{Entity: e, Limits: config.Limits{OTPM: otpm}}}
		if d := mustCheck(t, v, limits.CheckRequest{Subjects: subs, Now: time.Now()}); !d.Allowed {
			t.Fatalf("first check denied: %+v", d)
		}
		if err := v.Finish(ctx, limits.FinishRequest{Subjects: subs, Now: time.Now(), ActualOutput: out, Status: 200}); err != nil {
			t.Fatal(err)
		}
		return "wwz:tb:{key:" + id + "}"
	}

	// otpm 1000, output 10000: balance -9000, full again in 600 s.
	key := run("debt", 1000, 10000)
	if n := pttl(key); n < 600_000 || n > 601_000 {
		t.Fatalf("PTTL after a large debt = %d ms, want 600-601 s", n)
	}
	// A small output later must not shorten the TTL.
	subs := []limits.Subject{{Entity: limits.Entity{Kind: limits.KindKey, ID: "debt"}, Limits: config.Limits{OTPM: 1000}}}
	if err := v.Finish(ctx, limits.FinishRequest{Subjects: subs, Now: time.Now(), ActualOutput: 1, Status: 200}); err != nil {
		t.Fatal(err)
	}
	if n := pttl(key); n < 599_000 {
		t.Fatalf("PTTL after a small Finish = %d ms, shortened", n)
	}
	if d := mustCheck(t, v, limits.CheckRequest{Subjects: subs, Now: time.Now()}); d.Allowed || d.LimitName != "otpm" {
		t.Fatalf("check during the debt: %+v", d)
	}

	// No debt: the 120 s floor stays.
	if n := pttl(run("small", 1000, 10)); n < 119_000 || n > 120_000 {
		t.Fatalf("PTTL without debt = %d ms, want 120 s", n)
	}

	// A huge debt is capped at 30 days.
	const month = 30 * 24 * 3600 * 1000
	if n := pttl(run("huge", 1, 1_000_000_000)); n < month-60_000 || n > month {
		t.Fatalf("PTTL of a huge debt = %d ms, want 30 d", n)
	}
}
