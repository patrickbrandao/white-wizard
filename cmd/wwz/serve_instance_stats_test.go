package main

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/engine"
	"github.com/patrickbrandao/white-wizard/internal/limits"
	"github.com/patrickbrandao/white-wizard/internal/metrics"
)

type statsSink struct {
	limits.Store
	fn func() limits.InstanceStats
}

func (s *statsSink) SetInstanceStats(fn func() limits.InstanceStats) { s.fn = fn }

// TestPublishInstanceStats (report 503): the heartbeat source sums
// wwz_requests_total and wwz_requests_in_flight over every driver and reads
// the open connections; a store without a heartbeat is left alone.
func TestPublishInstanceStats(t *testing.T) {
	m := engine.NewMetrics(metrics.New(1000), nil)
	m.Requests.Add(3, "openai", "m", "chat", "200")
	m.Requests.Add(2, "anthropic", "m", "messages", "429")
	m.InFlight.Inc("openai")
	m.InFlight.Add(2, "anthropic")
	sink := &statsSink{}
	publishInstanceStats(sink, m, func() int64 { return 4 })
	if sink.fn == nil {
		t.Fatal("source not set")
	}
	if got := sink.fn(); got != (limits.InstanceStats{Requests: 5, Conns: 4, InFlight: 3}) {
		t.Fatalf("stats = %+v", got)
	}
	m.InFlight.Dec("openai")
	if got := sink.fn(); got.InFlight != 2 {
		t.Fatalf("in flight after Dec = %+v", got)
	}
	publishInstanceStats(limits.NewMemory(), m, func() int64 { return 0 }) // no heartbeat: no-op
}

// TestPublishInstanceStatsValkey: through the Fallback of store.kind valkey
// the counters reach inst:{id} on the test Valkey.
func TestPublishInstanceStatsValkey(t *testing.T) {
	addr, c := testValkeyDB(t)
	cfg := config.StoreConfig{Kind: "valkey", Addr: []string{addr}, ReadTimeout: time.Second, Prefix: "wwz", OnDown: "local"}
	f := limits.OpenValkey(context.Background(), cfg,
		limits.ValkeyOptions{DB: valkeyDB, Instance: "stats-e2e", Heartbeat: 20 * time.Millisecond}, limits.FallbackOptions{})
	t.Cleanup(func() { _ = f.Close() })
	m := engine.NewMetrics(metrics.New(1000), nil)
	m.InFlight.Add(2, "openai")
	publishInstanceStats(f, m, func() int64 { return 9 })
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.Requests.Add(10, "openai", "m", "chat", "200")
		h, err := c.Do(context.Background(), c.B().Hgetall().Key("wwz:inst:{stats-e2e}").Build()).AsStrMap()
		if err != nil {
			t.Fatal(err)
		}
		rps, _ := strconv.ParseFloat(h["rps"], 64)
		if h["conns"] == "9" && h["inflight"] == "2" && rps > 0 && h["store"] == "ok" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("inst:{stats-e2e} = %v", h)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
