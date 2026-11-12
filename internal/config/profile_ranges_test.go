package config

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
)

// TestLatencyDistValidation: a latency stage names one of the six
// distributions and only their fields; an unknown dist, an unknown field or
// parameters that match no distribution are refused instead of becoming a
// zero delay (spec 008), in named profiles and inline.
func TestLatencyDistValidation(t *testing.T) {
	for _, c := range []struct{ stage, want string }{
		{`{dist: gaussian, mean: 500ms, stddev: 100ms}`, `unknown dist "gaussian" (want fixed, uniform, normal, lognormal, exponential or pareto)`},
		{`{dist: Normal, mean: 500ms, stddev: 100ms}`, `unknown dist "Normal"`},
		{`{dist: normal, mean: 450ms, stdev: 120ms}`, `unknown field "stdev"`},
		{`{mean: 450ms, std_dev: 120ms}`, `unknown field "std_dev"`},
		{`{shape: 2}`, `cannot infer dist from shape`},
		{`{stddev: 100ms}`, `cannot infer dist from stddev`},
		{`{p99: 8s}`, `cannot infer dist from p99`},
		{`{p99: 8s, shape: 1.5, stddev: 1ms}`, `cannot infer dist from stddev, p99, shape`},
	} {
		for _, doc := range []string{
			"profiles:\n  latency:\n    x:\n      ttft: " + c.stage + "\n",
			"profiles:\n  latency:\n    x: {itl: 1ms, queue: " + c.stage + "}\n",
			"models:\n  - id: m\n    latency: {finish_delay: " + c.stage + "}\n",
		} {
			_, err := Parse([]byte(doc))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: err %v, want %q", strings.TrimSpace(doc), err, c.want)
			}
		}
	}
}

// TestLatencyDistInference: without dist the kind comes from the fields, as
// it always did, and {scale[, shape]} is pareto instead of a zero delay.
func TestLatencyDistInference(t *testing.T) {
	ms := time.Millisecond
	for stage, want := range map[string]Dist{
		`300ms`:                               {Kind: "fixed", Value: 300 * ms},
		`"300ms"`:                             {Kind: "fixed", Value: 300 * ms},
		`300`:                                 {Kind: "fixed", Value: 300 * ms},
		`{value: 5ms}`:                        {Kind: "fixed", Value: 5 * ms},
		`{value: 5ms, max_value: 9ms}`:        {Kind: "fixed", Value: 5 * ms, MaxValue: 9 * ms},
		`{max_value: 9ms}`:                    {Kind: "fixed", MaxValue: 9 * ms},
		`{mean: 0ms, stddev: 0ms}`:            {Kind: "fixed"},
		`{mean: 12ms, stddev: 3ms}`:           {Kind: "normal", Mean: 12 * ms, StdDev: 3 * ms},
		`{median: 20ms, p99: 300ms}`:          {Kind: "lognormal", Median: 20 * ms, P99: 300 * ms},
		`{min: 1ms, max: 9ms}`:                {Kind: "uniform", Min: 1 * ms, Max: 9 * ms},
		`{max: 9ms}`:                          {Kind: "uniform", Max: 9 * ms},
		`{mean: 7ms}`:                         {Kind: "exponential", Mean: 7 * ms},
		`{scale: 40ms, shape: 1.5}`:           {Kind: "pareto", Scale: 40 * ms, Shape: 1.5},
		`{scale: 40ms}`:                       {Kind: "pareto", Scale: 40 * ms},
		`{mean: 7ms, scale: 40ms}`:            {Kind: "exponential", Mean: 7 * ms, Scale: 40 * ms},
		`{value: 5ms, scale: 40ms}`:           {Kind: "fixed", Value: 5 * ms, Scale: 40 * ms},
		`{dist: pareto, mean: 7ms}`:           {Kind: "pareto", Mean: 7 * ms},
		`{dist: fixed}`:                       {Kind: "fixed"},
		`{dist: normal, stddev: 3ms}`:         {Kind: "normal", StdDev: 3 * ms},
		`{dist: exponential, mean: 7ms}`:      {Kind: "exponential", Mean: 7 * ms},
		`{dist: uniform, min: 1ms}`:           {Kind: "uniform", Min: 1 * ms},
		`{dist: lognormal, median: 20ms}`:     {Kind: "lognormal", Median: 20 * ms},
		`{dist: pareto, scale: 1ms, p99: 0s}`: {Kind: "pareto", Scale: 1 * ms},
	} {
		cfg, err := Parse([]byte("profiles:\n  latency:\n    x:\n      ttft: " + stage + "\n"))
		if err != nil {
			t.Errorf("%s: %v", stage, err)
			continue
		}
		if got := *cfg.Profiles.Latency["x"].TTFT; got != want {
			t.Errorf("%s: %+v, want %+v", stage, got, want)
		}
	}
	// Block style goes through the same strict decoder.
	cfg, err := Parse([]byte("profiles:\n  latency:\n    x:\n      ttft:\n        scale: 40ms\n        shape: 1.5\n      itl:\n        dist: uniform\n        min: 1ms\n        max: 2ms\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Profiles.Latency["x"]; p.TTFT.Kind != "pareto" || p.ITL.Kind != "uniform" || p.ITL.Max != 2*ms {
		t.Errorf("block style: %+v %+v", p.TTFT, p.ITL)
	}
	if _, err := Parse([]byte("profiles:\n  latency:\n    x:\n      ttft:\n        dist: normal\n        mean: 1ms\n        stdev: 1ms\n")); err == nil || !strings.Contains(err.Error(), `unknown field "stdev"`) {
		t.Errorf("block style, unknown field: %v", err)
	}
}

// TestLatencyModelAndClockValidation: latency.model and latency.clock are
// enums (spec 008); another value is refused citing the field instead of
// meaning constant and real in silence.
func TestLatencyModelAndClockValidation(t *testing.T) {
	for _, c := range []struct{ doc, want string }{
		{"profiles:\n  latency:\n    x: {model: per-token}\n", `config: profiles.latency.x.model must be one of constant, per_token, polynomial, got "per-token"`},
		{"profiles:\n  latency:\n    x: {model: linear}\n", `profiles.latency.x.model must be one of`},
		{"profiles:\n  latency:\n    x: {clock: Logical}\n", `config: profiles.latency.x.clock must be one of real, logical, got "Logical"`},
		{"profiles:\n  latency:\n    x: {clock: virtual}\n", `profiles.latency.x.clock must be one of`},
		{"models:\n  - id: m\n    latency: {model: poly}\n", `config: models[m].latency.model must be one of`},
		{"models:\n  - id: m\n    latency: {clock: wall}\n", `config: models[m].latency.clock must be one of`},
	} {
		_, err := Parse([]byte(c.doc))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", strings.TrimSpace(c.doc), err, c.want)
		}
	}
	cfg, err := Parse([]byte(`profiles:
  latency:
    a: {model: constant, clock: real}
    b: {model: per_token, clock: logical}
    c: {model: polynomial}
    d: {}
models:
  - id: m
    latency: {model: polynomial, clock: logical}
`))
	if err != nil {
		t.Fatal(err)
	}
	// A Config changed in code is checked too, dist included.
	p := cfg.Profiles.Latency["a"]
	p.ITL = &Dist{Kind: "gaussian"}
	cfg.Profiles.Latency["a"] = p
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), `config: profiles.latency.a.itl: unknown dist "gaussian"`) {
		t.Errorf("dist set in code: %v", err)
	}
	p.ITL = &Dist{} // an empty kind is fixed
	cfg.Profiles.Latency["a"] = p
	if err := cfg.Validate(); err != nil {
		t.Errorf("empty kind: %v", err)
	}
}

// TestLatencyProfilesRoundTrip: what the server itself serializes (the
// built-in profiles and every distribution, as in GET /admin/config sent
// back to POST /admin/config) still loads with the strict stage decoder and
// yields the same profiles.
func TestLatencyProfilesRoundTrip(t *testing.T) {
	cfg, err := Parse([]byte(`profiles:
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
  - id: m
    latency: {ttft: {dist: pareto, scale: 1ms, shape: 3}, itl: 2ms}
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"default", "fast", "gpt-4o-like", "llama-70b-like", "deepseek-r1-like", "slow-flaky"} {
		if _, ok := cfg.Profiles.Latency[name]; !ok {
			t.Fatalf("built-in profile %q missing", name)
		}
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(out)
	if err != nil {
		t.Fatalf("the serialized configuration does not load: %v\n%s", err, out)
	}
	for name, want := range cfg.Profiles.Latency {
		got := back.Profiles.Latency[name]
		for stage, pair := range map[string][2]*Dist{
			"queue": {want.Queue, got.Queue}, "ttft": {want.TTFT, got.TTFT},
			"prefill_overhead": {want.PrefillOverhead, got.PrefillOverhead}, "prefill_per_token": {want.PrefillPerToken, got.PrefillPerToken},
			"itl": {want.ITL, got.ITL}, "reasoning_itl": {want.ReasoningITL, got.ReasoningITL},
			"tool_call_delay": {want.ToolCallDelay, got.ToolCallDelay}, "tool_args_itl": {want.ToolArgsITL, got.ToolArgsITL},
			"finish_delay": {want.FinishDelay, got.FinishDelay},
		} {
			if (pair[0] == nil) != (pair[1] == nil) || pair[0] != nil && *pair[0] != *pair[1] {
				t.Errorf("%s.%s: %+v became %+v", name, stage, pair[0], pair[1])
			}
		}
		if got.Model != want.Model || got.Clock != want.Clock || got.LoadFactor != want.LoadFactor || got.Concurrency != want.Concurrency {
			t.Errorf("%s: %+v became %+v", name, want, got)
		}
	}
	a, err := cfg.LatencyFor(cfg.FindModel("m"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := back.LatencyFor(back.FindModel("m"))
	if err != nil || *a.TTFT != *b.TTFT || *a.ITL != *b.ITL {
		t.Errorf("inline profile: %+v became %+v (%v)", a, b, err)
	}
}

// TestErrorProfileRanges: rate and mid_stream_rate are percentages,
// after_ratio a fraction and after_chunks and after_n counts, in named and
// inline profiles, with the rule POST /admin/chaos applies.
func TestErrorProfileRanges(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`{rate: 150}`, `.rate must be between 0 and 100, got 150`},
		{`{rate: -1}`, `.rate must be between 0 and 100, got -1`},
		{`{rate: .nan}`, `.rate must be between 0 and 100`},
		{`{mid_stream_rate: -1}`, `.mid_stream_rate must be between 0 and 100, got -1`},
		{`{mid_stream_rate: 100.5}`, `.mid_stream_rate must be between 0 and 100`},
		{`{after_ratio: 1.5}`, `.after_ratio must be between 0 and 1, got 1.5`},
		{`{after_ratio: -0.1}`, `.after_ratio must be between 0 and 1`},
		{`{after_ratio: .nan}`, `.after_ratio must be between 0 and 1`},
		{`{after_chunks: -1}`, `.after_chunks must be >= 0, got -1`},
		{`{after_n: -2}`, `.after_n must be >= 0, got -2`},
	} {
		for path, doc := range map[string]string{
			"config: profiles.errors.x": "profiles:\n  errors:\n    x: " + c.body + "\n",
			"config: models[m].errors":  "models:\n  - id: m\n    errors: " + c.body + "\n",
		} {
			_, err := Parse([]byte(doc))
			if err == nil || !strings.Contains(err.Error(), path+c.want) {
				t.Errorf("%s: err %v, want %q", strings.TrimSpace(doc), err, path+c.want)
			}
		}
	}
	if _, err := Parse([]byte("profiles:\n  errors:\n    x: {rate: 0, mid_stream_rate: 100, after_ratio: 1, after_chunks: 0, after_n: 3}\n    y: {rate: 100, after_ratio: 0}\n")); err != nil {
		t.Errorf("limits of the ranges: %v", err)
	}
	if err := (ErrorProfile{Rate: 5, MidStreamRate: 2}).CheckRanges(); err != nil {
		t.Errorf("CheckRanges: %v", err)
	}
	if err := (ErrorProfile{AfterRatio: 2}).CheckRanges(); err == nil || err.Error() != "after_ratio must be between 0 and 1, got 2" {
		t.Errorf("CheckRanges: %v", err)
	}
}

// TestOutputTokensBuckets: every histogram bucket is [size, weight] with
// size >= 1 and weight >= 0, both finite, in named and inline profiles; a
// negative size used to panic on every draw.
func TestOutputTokensBuckets(t *testing.T) {
	for _, c := range []struct{ buckets, want string }{
		{`[[50, 0.5], [-4, 0.5]]`, `.output_tokens.buckets[1]: size must be a finite number >= 1, got -4`},
		{`[[0, 1]]`, `.output_tokens.buckets[0]: size must be a finite number >= 1, got 0`},
		{`[[0.5, 1]]`, `.output_tokens.buckets[0]: size must be a finite number >= 1`},
		{`[[.inf, 1]]`, `.output_tokens.buckets[0]: size must be a finite number >= 1`},
		{`[[.nan, 1]]`, `.output_tokens.buckets[0]: size must be a finite number >= 1`},
		{`[[50, -0.1]]`, `.output_tokens.buckets[0]: weight must be a finite number >= 0, got -0.1`},
		{`[[50, .inf]]`, `.output_tokens.buckets[0]: weight must be a finite number >= 0`},
		{`[[50, .nan]]`, `.output_tokens.buckets[0]: weight must be a finite number >= 0`},
		{`[[50, 1], []]`, `.output_tokens.buckets[1] must be [size, weight], got 0 values`},
		{`[[50]]`, `.output_tokens.buckets[0] must be [size, weight], got 1 values`},
		{`[[50, 1, 2]]`, `.output_tokens.buckets[0] must be [size, weight], got 3 values`},
	} {
		for path, doc := range map[string]string{
			"config: profiles.generation.x": "profiles:\n  generation:\n    x: {output_tokens: {dist: histogram, buckets: " + c.buckets + "}}\n",
			"config: models[m].generation":  "models:\n  - id: m\n    generation: {output_tokens: {buckets: " + c.buckets + "}}\n",
		} {
			_, err := Parse([]byte(doc))
			if err == nil || !strings.Contains(err.Error(), path+c.want) {
				t.Errorf("%s: err %v, want %q", strings.TrimSpace(doc), err, path+c.want)
			}
		}
	}
	cfg, err := Parse([]byte("profiles:\n  generation:\n    x: {output_tokens: {dist: histogram, buckets: [[1, 0], [50, 0.4], [800, 0]]}}\n    y: {output_tokens: {dist: fixed, value: 7}}\n"))
	if err != nil {
		t.Fatalf("limits of the ranges: %v", err)
	}
	// A Config changed in code is checked too.
	cfg.Profiles.Generation["x"].OutputTokens.Buckets[0][0] = math.Inf(-1)
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "profiles.generation.x.output_tokens.buckets[0]: size") {
		t.Errorf("bucket set in code: %v", err)
	}
	// And a profile without output_tokens (built in code, before the
	// defaults) has nothing to check.
	g := cfg.Profiles.Generation["x"]
	g.OutputTokens = nil
	cfg.Profiles.Generation["x"] = g
	if err := cfg.Validate(); err != nil {
		t.Errorf("no output_tokens: %v", err)
	}
}

// TestLoadFactorWithoutConcurrencyWarns: load_factor only acts with
// concurrency (spec 008), so a profile the operator declares with the first
// and without the second is valid but warned about; the built-in
// llama-70b-like, kept as it always was, is not.
func TestLoadFactorWithoutConcurrencyWarns(t *testing.T) {
	has := func(c *Config, s string) bool {
		for _, w := range c.Warnings() {
			if strings.Contains(w, s) {
				return true
			}
		}
		return false
	}
	def, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := def.Profiles.Latency["llama-70b-like"]; p.LoadFactor != 2 || p.Concurrency != 0 {
		t.Fatalf("built-in llama-70b-like changed: %+v", p)
	}
	if has(def, "load_factor") {
		t.Errorf("the built-in profile must not warn: %v", def.Warnings())
	}
	cfg, err := Parse([]byte(`profiles:
  latency:
    mine: {ttft: 1ms, load_factor: 2.5}
    fine: {ttft: 1ms, load_factor: 2.5, concurrency: 8}
    one: {ttft: 1ms, load_factor: 1}
    llama-70b-like: {ttft: 1ms, load_factor: 3}
models:
  - id: a
    latency: {ttft: 1ms, load_factor: 4}
  - id: b
    latency: {ttft: 1ms, load_factor: 4, concurrency: 2}
  - id: c
    latency: mine
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"config: profiles.latency.mine: load_factor 2.5 has no effect without concurrency",
		"config: profiles.latency.llama-70b-like: load_factor 3 has no effect without concurrency",
		"config: models[a].latency: load_factor 4 has no effect without concurrency",
	} {
		if !has(cfg, want) {
			t.Errorf("missing warning %q in %v", want, cfg.Warnings())
		}
	}
	for _, not := range []string{"profiles.latency.fine", "profiles.latency.one", "models[b]", "models[c]"} {
		if has(cfg, not) {
			t.Errorf("unexpected warning about %s: %v", not, cfg.Warnings())
		}
	}
	// The configuration the server serializes (built-in profile included)
	// warns about the same profiles and nothing else.
	out, err := yaml.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if has(back, "load_factor") {
		t.Errorf("the serialized built-in profile must not warn: %v", back.Warnings())
	}
}
