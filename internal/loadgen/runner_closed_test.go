package loadgen

import (
	"context"
	"testing"
	"time"
)

// indexUnit sleeps lat[i % len(lat)] and records a success with fixed
// tokens, so the busy time of a run is known from the unit indices.
func indexUnit(lat []time.Duration) Unit {
	return func(_ context.Context, i int64, rec *Recorder) {
		time.Sleep(lat[i%int64(len(lat))])
		rec.Record(&Result{TTFT: time.Millisecond, E2E: time.Millisecond, InputTokens: 3, OutputTokens: 5})
	}
}

// closedRates checks the rates of the total of a closed-loop run against
// workers ÷ mean latency (the throughput of busy workers), within 5 %.
func closedRates(t *testing.T, name string, res *RunResult, workers int, mean time.Duration) {
	t.Helper()
	s := res.Total.Stats
	want := float64(workers) / mean.Seconds()
	if rps := float64(s.Requests) / res.Total.Duration.Seconds(); !within(rps, want, 0.05) {
		t.Errorf("%s: %d requests in %v = %.2f req/s, want %.2f", name, s.Requests, res.Total.Duration, rps, want)
	}
	rep := Summarize(res.Total, "total")
	if !within(rep.RPS, want, 0.05) || !within(rep.OutputTokensPerS, 5*want, 0.05) || !within(rep.InputTokensPerS, 3*want, 0.05) {
		t.Errorf("%s: report rps %v in %v out %v, want %.2f req/s", name, rep.RPS, rep.InputTokensPerS, rep.OutputTokensPerS, want)
	}
	if res.Total.Workers != workers {
		t.Errorf("%s: %d active workers, want %d", name, res.Total.Workers, workers)
	}
}

// TestRunClosedLoopRequestsWindow: with --requests, the units in flight when
// the plan stops are counted, so the window of the rates must cover them
// (spec 015, "Medidas"): req/s is C ÷ mean latency, not C ÷ min latency.
func TestRunClosedLoopRequestsWindow(t *testing.T) {
	lat := []time.Duration{40 * time.Millisecond, 80 * time.Millisecond, 120 * time.Millisecond, 160 * time.Millisecond}
	const c = 4
	mean := 100 * time.Millisecond
	for _, n := range []int64{c, 5 * c} {
		res := mustRun(t, bg, RunConfig{Mode: ModeConcurrency, Concurrency: c, Requests: n}, indexUnit(lat))
		if res.Total.Stats.Requests != n {
			t.Fatalf("requests %d: got %d", n, res.Total.Stats.Requests)
		}
		closedRates(t, "requests", res, c, mean)
	}
	// Fewer requests than workers: only the workers that ran a unit count.
	res := mustRun(t, bg, RunConfig{Mode: ModeConcurrency, Concurrency: 8, Requests: c}, indexUnit(lat))
	if res.Total.Stats.Requests != c {
		t.Fatalf("requests < concurrency: got %d", res.Total.Stats.Requests)
	}
	closedRates(t, "requests < concurrency", res, c, mean)
}

// TestRunClosedLoopDurationWindow: a --duration that is not a multiple of
// the latency (each worker starts ceil(D/L) units), with and without warmup.
func TestRunClosedLoopDurationWindow(t *testing.T) {
	l := 140 * time.Millisecond
	for _, warm := range []time.Duration{0, 100 * time.Millisecond} {
		res := mustRun(t, bg, RunConfig{Mode: ModeConcurrency, Concurrency: 4, Duration: 300 * time.Millisecond, Warmup: warm}, indexUnit([]time.Duration{l}))
		if res.Total.Stats.Requests == 0 {
			t.Fatalf("warmup %v: nothing measured", warm)
		}
		closedRates(t, "duration warmup "+warm.String(), res, 4, l)
	}
}

// TestRunClosedLoopWarmupInterrupt: interrupted in the warmup, the closed
// loop measures nothing and its window is 0.
func TestRunClosedLoopWarmupInterrupt(t *testing.T) {
	ctx, cancel := context.WithTimeout(bg, 30*time.Millisecond)
	defer cancel()
	res := mustRun(t, ctx, RunConfig{Mode: ModeConcurrency, Concurrency: 2, Warmup: time.Second, Duration: time.Second}, okUnit(5*time.Millisecond))
	if !res.Interrupted || res.Total.Duration != 0 || res.Total.Stats.Requests != 0 || res.Total.Workers != 0 {
		t.Fatalf("warmup interrupt: %+v", res.Total)
	}
}
