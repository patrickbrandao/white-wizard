package engine_test

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/engine"
	"github.com/patrickbrandao/white-wizard/internal/limits"
	"github.com/patrickbrandao/white-wizard/internal/metrics"
	"github.com/patrickbrandao/white-wizard/internal/scenario"
)

const queueFullCfg = `
server: {seed: 7}
profiles:
  latency:
    held: {ttft: 250ms, itl: 0ms, concurrency: 1, max_queue: 1}
  generation:
    long: {output_tokens: {dist: fixed, value: 40}}
models:
  - id: q-held
    latency: held
    generation: long
    errors: none
    pricing: {input_per_m: 1000, output_per_m: 2000}
keys:
  - {key: k-queue, label: queue, limits: {tpm: 100000, otpm: 100000, credits_usd: 100}}
`

// TestQueueFullDebitsNothing: the 503 "Model queue is full" comes before any
// response, so its Finish carries no cost and no tokens of the plan that was
// dropped, and the key is debited only for what was served (spec 010).
func TestQueueFullDebitsNothing(t *testing.T) {
	cfg, err := config.Parse([]byte(queueFullCfg))
	if err != nil {
		t.Fatal(err)
	}
	store := &finishCounter{Store: limits.NewMemory()}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	e := engine.New(cfg, store, scenario.NewRegistry(), engine.NewMetrics(metrics.New(1000), nil), log)

	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			call(t, e, "openai", "/v1/chat/completions", map[string]string{"authorization": "Bearer k-queue"}, impBody("q-held", `,"max_tokens":64`))
		}()
		time.Sleep(10 * time.Millisecond)
	}
	wg.Wait()

	var full, served int
	var spent int64
	for _, f := range store.take() {
		switch f.Status {
		case 503:
			full++
			if f.ErrorKind != core.ErrOverloaded {
				t.Errorf("503 finished as %q", f.ErrorKind)
			}
			if f.CostMicroUSD != 0 || f.QuotaMicroUSD != 0 || f.ActualOutput != 0 || f.ActualPrompt != 0 || f.ReasoningTokens != 0 || len(f.ToolCalls) != 0 {
				t.Errorf("queue-full Finish carries a response that was never generated: cost %d, quota %d, output %d, prompt %d", f.CostMicroUSD, f.QuotaMicroUSD, f.ActualOutput, f.ActualPrompt)
			}
			if f.EstOutputTokens == 0 {
				t.Errorf("queue-full Finish lost the reservation to give back (request %s)", f.RequestID)
			}
		case 200:
			served++
			spent += f.CostMicroUSD
			if f.CostMicroUSD == 0 || f.ActualOutput == 0 {
				t.Errorf("served request finished without cost or output (request %s)", f.RequestID)
			}
		default:
			t.Errorf("unexpected status %d", f.Status)
		}
	}
	if full == 0 || served == 0 {
		t.Fatalf("want both outcomes, got %d full and %d served", full, served)
	}
	st, err := store.Get(context.Background(), limits.Entity{Kind: limits.KindKey, ID: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	if got := int64(st.SpendUSD*1e6 + 0.5); got != spent {
		t.Errorf("key spent %d micro-USD, want only the %d of the served requests", got, spent)
	}
}
