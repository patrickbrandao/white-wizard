package loadgen

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	_ "github.com/patrickbrandao/white-wizard/internal/driver/openrouter"
	"github.com/patrickbrandao/white-wizard/internal/engine"
	"github.com/patrickbrandao/white-wizard/internal/limits"
	"github.com/patrickbrandao/white-wizard/internal/metrics"
	"github.com/patrickbrandao/white-wizard/internal/scenario"
	"github.com/patrickbrandao/white-wizard/internal/server"
)

const slowStartScenarioCfg = `
server: {seed: 42}
drivers: [{name: openrouter}]
profiles:
  latency:
    zero: {ttft: 0ms, itl: 0ms}
  generation:
    short:
      output_tokens: {dist: fixed, value: 8}
      reasoning_tokens: {min: 0, max: 0, probability: 0}
      tool_calls: {probability: 0, optional_param_probability: 1}
models:
  - {id: acme/agent, protocols: [openai], latency: zero, generation: short, errors: none,
     scenarios: [file-agent-flow]}
`

// TestConversationScenarioAppliedOnSlowStart (audit of 2026-11-12, report
// 462): file-agent-flow in streaming against the OpenRouter mount, what
// wwz-load --scenario runs. The delete step waits 2 s for its first event,
// longer than the gateway's keep-alive interval, so that stream opens with
// the PROCESSING comment; it still carries x-wwz-scenario and x-wwz-step,
// and no response counts as scenario_not_applied.
func TestConversationScenarioAppliedOnSlowStart(t *testing.T) {
	c, err := config.Parse([]byte(slowStartScenarioCfg))
	if err != nil {
		t.Fatal(err)
	}
	reg := scenario.NewRegistry()
	if _, errs := reg.LoadDir("../../scenarios"); len(errs) > 0 {
		t.Fatal(errs)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := engine.New(c, limits.NewMemory(), reg, engine.NewMetrics(metrics.New(1000), nil), log)
	s, err := server.New(eng, server.Options{Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(bg, 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	})

	sc, turns := loadScenarioFile(t, "file-agent-flow.yaml")
	plan := convPlan("http://"+ln.Addr().String(), OpenAI, true, sc, turns)
	plan.Template.URL = "http://" + ln.Addr().String() + "/api/v1/chat/completions"
	plan.Template.Model = "acme/agent"
	const n = 2
	res, rep := runConversations(t, plan, n)
	if tot := res.Total.Stats; tot.Requests != n*5 || tot.Errors != 0 {
		t.Fatalf("requests %d errors %v", tot.Requests, tot.ErrorsByType)
	}
	if rep.ScenarioNotApplied != 0 || rep.Completed != n || rep.Failed != 0 || rep.OrderViolations != 0 {
		t.Fatalf("report %+v", rep)
	}
}
