package limits

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	fv "github.com/patrickbrandao/white-wizard/internal/limits/storetest/fakevalkey"
)

// evalRec records the EVALSHA calls the fake server receives.
type evalRec struct {
	mu    sync.Mutex
	calls [][]string
}

func (r *evalRec) handler(req fv.Request) string {
	if strings.HasPrefix(req.Name, "EVALSHA") {
		r.mu.Lock()
		r.calls = append(r.calls, req.Args)
		r.mu.Unlock()
	}
	return "" // the check fails: only what reached Valkey matters here
}

func (r *evalRec) take() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.calls
	r.calls = nil
	return out
}

// TestLocalFirstShareBelowOneGoesRemote: a unit whose per-instance share
// (limit/N) is below one token is evaluated in Valkey (mask bit off); a
// share of at least one keeps the check local, without touching Valkey.
func TestLocalFirstShareBelowOneGoesRemote(t *testing.T) {
	rec := &evalRec{}
	v, _ := internalStore(t, rec.handler, true)
	v.lf.setInstances(2)
	ctx := context.Background()
	for i, c := range []struct {
		lim  config.Limits
		mask string // "" = no Valkey call
	}{
		{config.Limits{RPS: 2, RPM: 2}, ""},
		{config.Limits{RPS: 1, Burst: 2}, ""},
		{config.Limits{RPS: 1}, "0"},
		{config.Limits{RPM: 1}, "0"},
		{config.Limits{RPS: 1, RPM: 4}, "2"},
		{config.Limits{RPS: 4, RPM: 1}, "1"},
		{config.Limits{RPS: 4, Burst: 1}, "0"},
	} {
		e := Entity{Kind: KindKey, ID: "k" + string(rune('a'+i))}
		d, err := v.Check(ctx, CheckRequest{Subjects: []Subject{{Entity: e, Limits: c.lim}}, Now: time.Now()})
		calls := rec.take()
		if c.mask == "" {
			if err != nil || !d.Allowed || len(calls) != 0 {
				t.Fatalf("%+v: local check = %+v %v, Valkey calls %d", c.lim, d, err, len(calls))
			}
			continue
		}
		if len(calls) != 1 {
			t.Fatalf("%+v: %d Valkey calls, want 1 (decision %+v %v)", c.lim, len(calls), d, err)
		}
		if got := calls[0][len(calls[0])-1]; got != c.mask {
			t.Fatalf("%+v: mask %s, want %s", c.lim, got, c.mask)
		}
	}
}

// TestLocalFirstShareTransition: the unit moves to Valkey when N grows past
// the limit and back to the local bucket when N shrinks; the local state of
// the remote unit is dropped, so sync_local sends no stale limits.
func TestLocalFirstShareTransition(t *testing.T) {
	rec := &evalRec{}
	v, _ := internalStore(t, rec.handler, true)
	ctx := context.Background()
	e := Entity{Kind: KindKey, ID: "k"}
	req := func() CheckRequest {
		return CheckRequest{Subjects: []Subject{{Entity: e, Limits: config.Limits{RPS: 2, RPM: 2}}}, Now: time.Now()}
	}
	if d, err := v.Check(ctx, req()); err != nil || !d.Allowed || len(rec.take()) != 0 {
		t.Fatalf("N=1 local: %+v %v", d, err)
	}
	v.lf.mu.Lock()
	le := v.lf.ents[e]
	le.usedRPS, le.usedRPM = 0, 0 // as after a sync round
	v.lf.mu.Unlock()

	v.lf.setInstances(3)
	_, _ = v.Check(ctx, req())
	if calls := rec.take(); len(calls) != 1 || calls[0][len(calls[0])-1] != "0" {
		t.Fatalf("N=3 must go to Valkey with mask 0: %v", calls)
	}
	v.lf.mu.Lock()
	if le.rpsCap != 0 || le.rpsRate != 0 || le.rpmCap != 0 || le.rpmRate != 0 || !le.rps.last.IsZero() || !le.rpm.last.IsZero() {
		t.Fatalf("remote units keep local state: %+v", *le)
	}
	v.lf.mu.Unlock()

	v.lf.setInstances(1)
	if d, err := v.Check(ctx, req()); err != nil || !d.Allowed || len(rec.take()) != 0 {
		t.Fatalf("back to N=1 local: %+v %v", d, err)
	}
	v.lf.mu.Lock()
	defer v.lf.mu.Unlock()
	if le.rpsCap != 2 || le.rpmCap != 2 || le.rps.cap != 2 || le.rps.tokens != 1 {
		t.Fatalf("local units after the way back: %+v", *le)
	}
}

// TestLocalFirstShareRemoteKeepsPending: a unit that turns remote with
// local consumption not yet synced keeps its current limits, so sync_local
// still folds that consumption into the global bucket.
func TestLocalFirstShareRemoteKeepsPending(t *testing.T) {
	rec := &evalRec{}
	v, _ := internalStore(t, rec.handler, true)
	ctx := context.Background()
	e := Entity{Kind: KindKey, ID: "k"}
	sub := []Subject{{Entity: e, Limits: config.Limits{RPS: 2}}}
	if d, err := v.Check(ctx, CheckRequest{Subjects: sub, Now: time.Now()}); err != nil || !d.Allowed {
		t.Fatalf("local: %+v %v", d, err)
	}
	v.lf.setInstances(3)
	_, _ = v.Check(ctx, CheckRequest{Subjects: sub, Now: time.Now()})
	v.lf.mu.Lock()
	defer v.lf.mu.Unlock()
	le := v.lf.ents[e]
	if le.usedRPS != 1 || le.rpsCap != 2 || le.rpsRate != 2 {
		t.Fatalf("pending consumption lost: %+v", *le)
	}
}
