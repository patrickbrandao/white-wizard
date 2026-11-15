package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestProfileEnumsAndRangesRefusedEverywhere: an unknown latency dist, an
// unknown field inside a stage, an unknown latency model or clock, an error
// rate outside 0..100, an after_ratio outside 0..1 and a histogram bucket
// with a size below 1 are refused by `wwz validate`, by the boot of `wwz
// serve`, by the file reload and by a patch of POST /admin/config, and the
// previous configuration stays (spec 003).
func TestProfileEnumsAndRangesRefusedEverywhere(t *testing.T) {
	cleanEnv(t)
	dir := t.TempDir()
	bad := []struct{ name, yaml, patch, want string }{
		{
			"dist", "profiles:\n  latency:\n    x: {ttft: {dist: gaussian, mean: 500ms, stddev: 100ms}}\n",
			`{"profiles":{"latency":{"x":{"ttft":{"dist":"gaussian","mean":"500ms","stddev":"100ms"}}}}}`, `unknown dist \"gaussian\"`,
		},
		{
			"stage field", "profiles:\n  latency:\n    x: {ttft: {dist: normal, mean: 450ms, stdev: 120ms}}\n",
			`{"profiles":{"latency":{"x":{"ttft":{"dist":"normal","mean":"450ms","stdev":"120ms"}}}}}`, `unknown field \"stdev\"`,
		},
		{
			"model", "profiles:\n  latency:\n    x: {model: per-token}\n",
			`{"profiles":{"latency":{"x":{"model":"per-token"}}}}`, `config: profiles.latency.x.model must be one of`,
		},
		{
			"clock", "profiles:\n  latency:\n    x: {clock: virtual}\n",
			`{"profiles":{"latency":{"x":{"clock":"virtual"}}}}`, `config: profiles.latency.x.clock must be one of`,
		},
		{
			"rate", "profiles:\n  errors:\n    x: {rate: 150}\n",
			`{"profiles":{"errors":{"x":{"rate":150}}}}`, `config: profiles.errors.x.rate must be between 0 and 100, got 150`,
		},
		{
			"mid_stream_rate", "profiles:\n  errors:\n    x: {mid_stream_rate: -1}\n",
			`{"profiles":{"errors":{"x":{"mid_stream_rate":-1}}}}`, `config: profiles.errors.x.mid_stream_rate must be between 0 and 100, got -1`,
		},
		{
			"after_ratio", "profiles:\n  errors:\n    x: {after_ratio: 1.5}\n",
			`{"profiles":{"errors":{"x":{"after_ratio":1.5}}}}`, `config: profiles.errors.x.after_ratio must be between 0 and 1, got 1.5`,
		},
		{
			"bucket", "profiles:\n  generation:\n    x: {output_tokens: {dist: histogram, buckets: [[50, 0.5], [-4, 0.5]]}}\n",
			`{"profiles":{"generation":{"x":{"output_tokens":{"dist":"histogram","buckets":[[50,0.5],[-4,0.5]]}}}}}`, `config: profiles.generation.x.output_tokens.buckets[1]: size must be a finite number >= 1, got -4`,
		},
	}
	unquoted := func(s string) string { return strings.ReplaceAll(s, `\"`, `"`) }
	for _, c := range bad {
		p := tmpYAML(t, dir, "bad.yaml", c.yaml)
		if code, _, errs := runWWZ(t, "validate", "-config", p); code != exitError || !strings.Contains(errs, unquoted(c.want)) {
			t.Errorf("%s: validate: code %d, want %s: %s", c.name, code, unquoted(c.want), errs)
		}
		var out, errb bytes.Buffer
		// The deadline only matters if the boot is not refused: the server
		// would otherwise run until the test binary times out.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		code := run(ctx, []string{"serve", "-config", p, "-port", "0", "-admin-port", "0"}, &out, &errb)
		cancel()
		if code != exitError || !strings.Contains(out.String()+errb.String(), unquoted(c.want)) {
			t.Errorf("%s: boot: code %d, want %s: %s%s", c.name, code, unquoted(c.want), out.String(), errb.String())
		}
	}

	const good = "server: {seed: 7}\nkeys:\n  - {key: fake-key-k, label: k}\n"
	p := filepath.Join(dir, "reload.yaml")
	writeFile(t, p, good)
	in := startServe(t, "-config", p)
	admin := map[string]string{"Content-Type": "application/json"}
	for _, c := range bad {
		writeFile(t, p, good+c.yaml)
		if code, _, body := do(t, "POST", url(in.a.Admin, "/admin/config"), admin, ""); code != 400 || !strings.Contains(body, c.want) {
			t.Errorf("%s: reload: %d, want %s: %s", c.name, code, c.want, body)
		}
		if code, _, body := do(t, "POST", url(in.a.Admin, "/admin/config"), admin, c.patch); code != 400 || !strings.Contains(body, c.want) {
			t.Errorf("%s: patch: %d, want %s: %s", c.name, code, c.want, body)
		}
	}
	writeFile(t, p, good)
	h := map[string]string{"Authorization": "Bearer fake-key-k", "Content-Type": "application/json"}
	if code, _, body := do(t, "POST", url(in.a.Data, "/v1/chat/completions"), h, `{"model":"wwz-fast","messages":[{"role":"user","content":"hi"}]}`); code != 200 {
		t.Fatalf("data plane after the refused changes: %d %s", code, body)
	}
	if code, _, body := do(t, "GET", url(in.a.Admin, "/admin/config"), nil, ""); code != 200 || strings.Contains(body, "gaussian") || strings.Contains(body, `"x"`) {
		t.Fatalf("a refused change reached the configuration: %d %s", code, body)
	}
}

// TestAdminConfigRoundTripKeepsLatencyStages: the document GET /admin/config
// serializes (built-in profiles and every distribution, written with and
// without dist) is accepted back by POST /admin/config with the strict stage
// decoder, and the stages come out the same.
func TestAdminConfigRoundTripKeepsLatencyStages(t *testing.T) {
	cleanEnv(t)
	path := filepath.Join(t.TempDir(), "wwz.yaml")
	writeFile(t, path, `
server: {seed: 7}
keys:
  - {key: fake-key-k, label: k}
profiles:
  latency:
    all:
      model: per_token
      clock: logical
      queue: {dist: lognormal, median: 20ms, p99: 300ms, max_value: 2s}
      ttft: {dist: normal, mean: 450ms, stddev: 120ms}
      prefill_overhead: 30ms
      prefill_per_token: {dist: uniform, min: 10us, max: 30us}
      itl: {dist: exponential, mean: 18ms}
      reasoning_itl: {mean: 12ms, stddev: 3ms}
      tool_call_delay: {dist: pareto, scale: 40ms, shape: 1.5}
      tool_args_itl: {scale: 2ms}
      finish_delay: {dist: fixed, value: 5ms}
      load_factor: 2.5
      concurrency: 8
models:
  - id: m-inline
    protocols: [openai]
    latency: {ttft: {scale: 1ms, shape: 3}, itl: 0ms, clock: logical}
`)
	in := startServe(t, "-config", path)
	admin := map[string]string{"Content-Type": "application/json"}
	profiles := func(doc string) string {
		t.Helper()
		start := strings.Index(doc, `"profiles":`)
		if start < 0 {
			t.Fatalf("no profiles in %s", doc)
		}
		return doc[start:]
	}
	code, _, before := do(t, "GET", url(in.a.Admin, "/admin/config"), nil, "")
	if code != 200 || !strings.Contains(before, `"dist":"pareto"`) || !strings.Contains(before, `"llama-70b-like"`) {
		t.Fatalf("GET /admin/config: %d %s", code, before)
	}
	if code, _, out := do(t, "POST", url(in.a.Admin, "/admin/config"), admin, before); code != 200 {
		t.Fatalf("round trip: %d %s", code, out)
	}
	code, _, after := do(t, "GET", url(in.a.Admin, "/admin/config"), nil, "")
	if code != 200 || after != before {
		t.Fatalf("the round trip changed the configuration: %d\nbefore: %s\nafter:  %s", code, profiles(before), profiles(after))
	}
	h := map[string]string{"Authorization": "Bearer fake-key-k", "Content-Type": "application/json"}
	if code, _, body := do(t, "POST", url(in.a.Data, "/v1/chat/completions"), h, `{"model":"m-inline","messages":[{"role":"user","content":"hi"}]}`); code != 200 {
		t.Fatalf("data plane after the round trip: %d %s", code, body)
	}
}
