package engine

import (
	"context"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
	"github.com/patrickbrandao/white-wizard/internal/limits"
	"github.com/patrickbrandao/white-wizard/internal/metrics"
)

// gateway_timeout waits timeout_delay, 30 s when the profile sets none
// (specs 003 and 009; audit of 2026-11-15, report 499), or until the client
// goes away.

func gatewayTimeoutEngine(t *testing.T, delay string) *Engine {
	t.Helper()
	cfg, err := config.Parse([]byte(`
server: {seed: 42}
profiles:
  latency:
    fast: {ttft: 0ms, itl: 0ms}
  errors:
    gt: {rate: 100, types: [gateway_timeout]` + delay + `}
models:
  - {id: m-gt, latency: fast, errors: gt}
`))
	if err != nil {
		t.Fatal(err)
	}
	return New(cfg, limits.NewMemory(), nil, NewMetrics(metrics.New(100), nil), nil)
}

func gatewayTimeoutCall(ctx context.Context, t *testing.T, e *Engine) (int, time.Duration) {
	t.Helper()
	w := core.NewMemWriter()
	t0 := time.Now()
	e.Handle(ctx, Input{
		Driver: covDriver(t, "openai"), Kind: driver.KindChat, Method: "POST", Path: "/v1/chat/completions",
		Headers: driver.MapHeaders{"authorization": "Bearer wwz-key-01"},
		Body:    []byte(`{"model":"m-gt","messages":[{"role":"user","content":"hi"}]}`),
	}, w)
	return w.StatusCode(), time.Since(t0)
}

func TestGatewayTimeoutDefaultDelay(t *testing.T) {
	if defaultTimeoutDelay != 30*time.Second {
		t.Fatalf("default = %v", defaultTimeoutDelay)
	}
	old := defaultTimeoutDelay
	t.Cleanup(func() { defaultTimeoutDelay = old })
	defaultTimeoutDelay = 150 * time.Millisecond

	// Without timeout_delay the 504 comes after the default.
	if st, d := gatewayTimeoutCall(context.Background(), t, gatewayTimeoutEngine(t, "")); st != 504 || d < defaultTimeoutDelay {
		t.Fatalf("no timeout_delay: %d after %v", st, d)
	}
	// A configured timeout_delay wins.
	if st, d := gatewayTimeoutCall(context.Background(), t, gatewayTimeoutEngine(t, ", timeout_delay: 1ms")); st != 504 || d >= defaultTimeoutDelay {
		t.Fatalf("timeout_delay 1ms: %d after %v", st, d)
	}
}

func TestGatewayTimeoutDefaultDelayEndsWithClient(t *testing.T) {
	// The real 30 s default: the wait ends when the client goes away.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, d := gatewayTimeoutCall(ctx, t, gatewayTimeoutEngine(t, "")); d > 5*time.Second {
		t.Fatalf("wait outlived the client: %v", d)
	}
}
