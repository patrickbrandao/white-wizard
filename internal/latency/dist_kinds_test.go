package latency

import (
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/generate"
)

// TestSampleDrawsEveryConfigKind: every dist the configuration accepts
// (config.DistKinds) has its own draw in Sample. A kind without one would
// fall to the fixed value, which is zero for a stage that only gives the
// parameters of its distribution.
func TestSampleDrawsEveryConfigKind(t *testing.T) {
	ms := time.Millisecond
	params := map[string]config.Dist{
		"fixed":       {Value: 10 * ms},
		"uniform":     {Min: 5 * ms, Max: 15 * ms},
		"normal":      {Mean: 100 * ms, StdDev: 20 * ms},
		"lognormal":   {Median: 50 * ms, P99: 500 * ms},
		"exponential": {Mean: 20 * ms},
		"pareto":      {Scale: 10 * ms, Shape: 3},
	}
	r := generate.NewRNG(11, "kinds")
	for _, kind := range config.DistKinds {
		d, ok := params[kind]
		if !ok {
			t.Fatalf("config accepts dist %q and this test has no parameters for it", kind)
		}
		d.Kind = kind
		var sum time.Duration
		for range 200 {
			sum += Sample(&d, r)
		}
		if sum == 0 {
			t.Errorf("dist %q is always zero: Sample does not draw it", kind)
		}
	}
	if len(params) != len(config.DistKinds) {
		t.Errorf("config.DistKinds = %v, want the %d kinds Sample draws", config.DistKinds, len(params))
	}
}

// TestStagesFromYAMLAreNeverSilentlyZero: the stages a configuration may
// write without dist are drawn from the inferred distribution; {scale,
// shape} is pareto (>= scale), not a fixed zero.
func TestStagesFromYAMLAreNeverSilentlyZero(t *testing.T) {
	cfg, err := config.Parse([]byte(`profiles:
  latency:
    x:
      ttft: {scale: 40ms, shape: 1.5}
      itl: {scale: 2ms}
      queue: {mean: 12ms, stddev: 3ms}
      finish_delay: {median: 20ms, p99: 300ms}
`))
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Profiles.Latency["x"]
	r := generate.NewRNG(11, "yaml")
	for range 200 {
		plan := Build(&p, r, 10, 0, 1)
		if plan.TTFT < 40*time.Millisecond || plan.ITL < 2*time.Millisecond || plan.Queue <= 0 || plan.FinishDelay <= 0 {
			t.Fatalf("zero or below-scale stage: %+v", plan)
		}
	}
}
