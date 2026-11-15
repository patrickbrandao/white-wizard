package limits_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/limits"
)

func lfShareTweak(id string) valkeyTweak {
	return func(c *config.StoreConfig, o *limits.ValkeyOptions) {
		c.LocalFirst = true
		o.SyncInterval = 20 * time.Millisecond
		o.Heartbeat = 50 * time.Millisecond
		o.Instance = id
	}
}

// hammer sends checks of sub from every store until d passes and returns
// how many were admitted.
func hammer(t *testing.T, stores []*limits.Valkey, sub []limits.Subject, d time.Duration) int64 {
	t.Helper()
	var allowed atomic.Int64
	var wg sync.WaitGroup
	deadline := time.Now().Add(d)
	for _, s := range stores {
		wg.Go(func() {
			for time.Now().Before(deadline) {
				dec, err := s.Check(context.Background(), limits.CheckRequest{Subjects: sub, Now: time.Now()})
				if err != nil {
					t.Error(err)
					return
				}
				if dec.Allowed {
					allowed.Add(1)
				}
				time.Sleep(2 * time.Millisecond)
			}
		})
	}
	wg.Wait()
	return allowed.Load()
}

// TestValkeyLocalFirstShareBelowOne: with two local_first instances, rps: 1
// and rpm: 1 (share 0.5 per instance) are admitted by the global bucket in
// Valkey, never zero and never above the limit of the cluster.
func TestValkeyLocalFirstShareBelowOne(t *testing.T) {
	a := newValkeyStore(t, lfShareTweak("lf-a"))
	b := openValkey(t, lfShareTweak("lf-b"))
	time.Sleep(200 * time.Millisecond) // both heartbeats seen: N = 2
	stores := []*limits.Valkey{a, b}

	// rps: 1, burst 1: 1 + 1 per second over 1.5 s.
	if n := hammer(t, stores, []limits.Subject{{Entity: keyA, Limits: config.Limits{RPS: 1}}}, 1500*time.Millisecond); n < 1 || n > 3 {
		t.Fatalf("rps: 1 across 2 instances admitted %d, want 1..3", n)
	}
	// rpm: 1: the one request of the minute.
	if n := hammer(t, stores, []limits.Subject{{Entity: keyB, Limits: config.Limits{RPM: 1}}}, 500*time.Millisecond); n != 1 {
		t.Fatalf("rpm: 1 across 2 instances admitted %d, want 1", n)
	}
}

// TestValkeyLocalFirstShareTransition: rps: 2 is local with one instance
// and moves to Valkey when three are alive (share 2/3), still admitting
// within the cluster limit.
func TestValkeyLocalFirstShareTransition(t *testing.T) {
	a := newValkeyStore(t, lfShareTweak("lf-a"))
	time.Sleep(200 * time.Millisecond) // N = 1
	sub := []limits.Subject{{Entity: keyA, Limits: config.Limits{RPS: 2}}}
	// Burst 2 plus 2 per second over 0.5 s, plus one sync of overshoot.
	if n := hammer(t, []*limits.Valkey{a}, sub, 500*time.Millisecond); n < 2 || n > 4 {
		t.Fatalf("N=1 admitted %d, want 2..4", n)
	}
	b := openValkey(t, lfShareTweak("lf-b"))
	c := openValkey(t, lfShareTweak("lf-c"))
	time.Sleep(200 * time.Millisecond) // N = 3
	// The global bucket refills 2 per second (burst 2): at most 2 + 2 × 1.7 s.
	if n := hammer(t, []*limits.Valkey{a, b, c}, sub, 1500*time.Millisecond); n < 1 || n > 6 {
		t.Fatalf("N=3 admitted %d, want 1..6", n)
	}
}
