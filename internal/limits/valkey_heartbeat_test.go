package limits_test

import (
	"context"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/limits"
)

// instHash reads the heartbeat hash inst:{id} through c.
func instHash(t *testing.T, v *limits.Valkey, id string) map[string]string {
	t.Helper()
	c := v.Client()
	h, err := c.Do(context.Background(), c.B().Hgetall().Key("wwz:inst:{"+id+"}").Build()).AsStrMap()
	if err != nil {
		t.Fatalf("HGETALL inst:{%s}: %v", id, err)
	}
	return h
}

// TestValkeyHeartbeatStats (report 503): without a source the heartbeat
// publishes zeros and store ok; with SetInstanceStats it publishes the
// connections and requests in flight and the request rate since the
// previous beat; nil restores the zeros.
func TestValkeyHeartbeatStats(t *testing.T) {
	// openValkey, not newValkeyStore: the flush would drop the first beat.
	v := openValkey(t, func(_ *config.StoreConfig, o *limits.ValkeyOptions) {
		o.Instance, o.Heartbeat = "hb-stats", 20*time.Millisecond
	})
	h := instHash(t, v, "hb-stats")
	if h["rps"] != "0" || h["conns"] != "0" || h["inflight"] != "0" || h["store"] != "ok" {
		t.Fatalf("heartbeat without a source = %v", h)
	}

	var reqs atomic.Int64
	v.SetInstanceStats(func() limits.InstanceStats {
		return limits.InstanceStats{Requests: reqs.Add(50), Conns: 7, InFlight: 3}
	})
	waitFor(t, "heartbeat with the counters", func() bool {
		h = instHash(t, v, "hb-stats")
		rps, err := strconv.ParseFloat(h["rps"], 64)
		return err == nil && rps > 0 && h["conns"] == "7" && h["inflight"] == "3" && h["store"] == "ok"
	})
	// 50 requests per beat of 20 ms: about 2500/s (scheduling widens the
	// interval, never shortens it below the ticker).
	if rps, _ := strconv.ParseFloat(h["rps"], 64); rps > 2600 {
		t.Fatalf("rps = %v, want at most ~2500", h["rps"])
	}

	v.SetInstanceStats(nil)
	waitFor(t, "heartbeat back to zeros", func() bool {
		h = instHash(t, v, "hb-stats")
		return h["rps"] == "0" && h["conns"] == "0" && h["inflight"] == "0"
	})
}

// TestFallbackHeartbeatStoreState (report 503): the store field follows the
// circuit: ok while closed; with the circuit still open and Valkey back,
// local under on_down: local and open under allow or deny. The counters set
// on the Fallback reach the heartbeat.
func TestFallbackHeartbeatStoreState(t *testing.T) {
	addr, db := valkeyEnv(t)
	direct := newValkeyStore(t)
	for mode, want := range map[string]string{"local": "local", "allow": "open", "deny": "open"} {
		t.Run(mode, func(t *testing.T) {
			p := newProxy(t, addr)
			cfg := testStoreConfig(p.addr)
			cfg.ReadTimeout = 200 * time.Millisecond
			cfg.OnDown = mode
			id := "hb-" + mode
			// A probe interval of an hour keeps the circuit open after
			// Valkey comes back, so the beats show the open state.
			f := limits.OpenValkey(context.Background(), cfg,
				limits.ValkeyOptions{DB: db, Instance: id, Heartbeat: 20 * time.Millisecond},
				limits.FallbackOptions{ProbeInterval: time.Hour})
			t.Cleanup(func() { _ = f.Close() })
			f.SetInstanceStats(func() limits.InstanceStats { return limits.InstanceStats{Conns: 5, InFlight: 2} })
			waitFor(t, "heartbeat ok", func() bool {
				h := instHash(t, direct, id)
				return h["store"] == "ok" && h["conns"] == "5" && h["inflight"] == "2"
			})

			p.stop()
			ctx := context.Background()
			req := limits.CheckRequest{Subjects: []limits.Subject{{Entity: keyA, Limits: config.Limits{RPM: 1000}}}}
			for range 5 {
				req.Now = time.Now()
				if _, err := f.Check(ctx, req); err != nil {
					t.Fatal(err)
				}
			}
			if !f.CircuitOpen() {
				t.Fatal("circuit still closed after 5 failures")
			}
			p.start(p.addr)
			waitFor(t, "heartbeat with the open circuit", func() bool {
				h := instHash(t, direct, id)
				return h["store"] == want && h["conns"] == "5"
			})
			if !f.CircuitOpen() {
				t.Fatal("circuit closed by the heartbeat")
			}
		})
	}
}

// TestFallbackHeartbeatStatsLateConnect: counters set while Valkey is down
// at boot reach the heartbeat of the connection the probe makes later.
func TestFallbackHeartbeatStatsLateConnect(t *testing.T) {
	addr, db := valkeyEnv(t)
	direct := newValkeyStore(t)
	p := newProxy(t, addr)
	p.stop()
	cfg := testStoreConfig(p.addr)
	cfg.ReadTimeout = 200 * time.Millisecond
	f := limits.OpenValkey(context.Background(), cfg,
		limits.ValkeyOptions{DB: db, Instance: "hb-late", Heartbeat: 20 * time.Millisecond},
		limits.FallbackOptions{ProbeInterval: 20 * time.Millisecond})
	t.Cleanup(func() { _ = f.Close() })
	if !f.CircuitOpen() || f.Valkey() != nil {
		t.Fatal("Valkey reachable at boot")
	}
	f.SetInstanceStats(func() limits.InstanceStats { return limits.InstanceStats{Conns: 6} })
	p.start(p.addr)
	waitFor(t, "heartbeat after the late connection", func() bool {
		h := instHash(t, direct, "hb-late")
		return h["store"] == "ok" && h["conns"] == "6"
	})
}
