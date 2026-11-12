package scenario

import (
	"strings"
	"testing"
	"time"
)

// TestStepLatencyStagesAreStrict: the latency of a step is decoded by the
// same strict stage decoder as the profiles (spec 008): an unknown dist, an
// unknown field or parameters that match no distribution fail the scenario
// instead of becoming a zero delay.
func TestStepLatencyStagesAreStrict(t *testing.T) {
	doc := func(stage string) []byte {
		return []byte("name: s\nsteps:\n  - id: only\n    content: hi\n    latency: {ttft: " + stage + "}\n")
	}
	for stage, want := range map[string]string{
		`{dist: gaussian, mean: 500ms, stddev: 100ms}`: `unknown dist "gaussian"`,
		`{dist: normal, mean: 450ms, stdev: 120ms}`:    `unknown field "stdev"`,
		`{shape: 2}`: `cannot infer dist from shape`,
	} {
		if _, err := ParseYAML(doc(stage)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err %v, want %q", stage, err, want)
		}
	}
	s, err := ParseYAML(doc(`{scale: 40ms, shape: 1.5}`))
	if err != nil {
		t.Fatal(err)
	}
	if d := s.Steps[0].Latency.TTFT; d.Kind != "pareto" || d.Scale != 40*time.Millisecond || d.Shape != 1.5 {
		t.Errorf("{scale, shape}: %+v", d)
	}
	if s, err = ParseYAML(doc(`2s`)); err != nil || s.Steps[0].Latency.TTFT.Value != 2*time.Second {
		t.Errorf("scalar stage: %v", err)
	}
}
