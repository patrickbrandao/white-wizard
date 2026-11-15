package metrics

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// TestWriteExpositionGolden pins the exposition text byte for byte (counter,
// gauge, gauge func and histogram, plain and labelled), so rendering to
// memory first changes nothing a scraper sees (audit 484).
func TestWriteExpositionGolden(t *testing.T) {
	r := New(0)
	c := r.NewCounter("t_total", "a counter", "k")
	c.Add(3, "b")
	c.Inc("a")
	g := r.NewGauge("t_gauge", "a gauge")
	g.Set(-2)
	r.NewGaugeFunc("t_func", "a func", func() int64 { return 7 })
	h := r.NewHistogram("t_seconds", "a histogram", []float64{0.5, 1}, "d")
	h.Observe(0.25, "x")
	h.Observe(2, "x")
	var b strings.Builder
	r.Write(&b)
	want := "# HELP t_total a counter\n# TYPE t_total counter\n" +
		"t_total{k=\"a\"} 1\nt_total{k=\"b\"} 3\n" +
		"# HELP t_gauge a gauge\n# TYPE t_gauge gauge\nt_gauge -2\n" +
		"# HELP t_func a func\n# TYPE t_func gauge\nt_func 7\n" +
		"# HELP t_seconds a histogram\n# TYPE t_seconds histogram\n" +
		"t_seconds_bucket{d=\"x\",le=\"0.5\"} 1\nt_seconds_bucket{d=\"x\",le=\"1\"} 1\nt_seconds_bucket{d=\"x\",le=\"+Inf\"} 2\n" +
		"t_seconds_sum{d=\"x\"} 2.250000\nt_seconds_count{d=\"x\"} 2\n" +
		"# HELP wwz_metrics_series_dropped_total Series dropped because max_series was reached\n" +
		"# TYPE wwz_metrics_series_dropped_total counter\nwwz_metrics_series_dropped_total 0\n"
	if got := b.String(); got != want {
		t.Fatalf("exposition:\n%s\nwant:\n%s", got, want)
	}
}

// countingWriter counts Write calls.
type countingWriter struct {
	n int
	b strings.Builder
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n++
	return w.b.Write(p)
}

func TestWriteIsASingleWrite(t *testing.T) {
	r := New(0)
	r.NewCounter("a_total", "a").Inc()
	r.NewHistogram("b_seconds", "b", nil).Observe(1)
	var w countingWriter
	r.Write(&w)
	if w.n != 1 || !strings.Contains(w.b.String(), "b_seconds_count 1\n") {
		t.Fatalf("writes = %d, text %q", w.n, w.b.String())
	}
}

// stuckWriter blocks the first Write that carries a series line of the
// metric under test until release is closed, like a peer that stopped
// reading.
type stuckWriter struct {
	marker  string
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *stuckWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.marker) {
		w.once.Do(func() { close(w.entered) })
		<-w.release
	}
	return len(p), nil
}

// TestSlowReaderDoesNotBlockNewSeries: while /metrics is stuck writing to a
// peer that does not read, creating a new series in the same metric (the
// write lock of that metric) must not wait for the peer (audit 484).
func TestSlowReaderDoesNotBlockNewSeries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		marker string
		setup  func(r *Registry) func()
	}{
		{"counter", "m_total{", func(r *Registry) func() {
			c := r.NewCounter("m_total", "m", "k")
			c.Inc("old")
			return func() { c.Inc("new") }
		}},
		{"gauge", "m_gauge{", func(r *Registry) func() {
			g := r.NewGauge("m_gauge", "m", "k")
			g.Set(1, "old")
			return func() { g.Set(2, "new") }
		}},
		{"histogram", "m_seconds_bucket{", func(r *Registry) func() {
			h := r.NewHistogram("m_seconds", "m", nil, "k")
			h.Observe(0.1, "old")
			return func() { h.Observe(0.2, "new") }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(0)
			add := tc.setup(r)
			w := &stuckWriter{marker: tc.marker, entered: make(chan struct{}), release: make(chan struct{})}
			wrote := make(chan struct{})
			go func() { r.Write(w); close(wrote) }()
			defer func() { close(w.release); <-wrote }()
			select {
			case <-w.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("Write never reached the series line")
			}
			done := make(chan struct{})
			go func() { add(); close(done) }()
			select {
			case <-done:
			case <-time.After(500 * time.Millisecond):
				t.Fatal("new series blocked behind a stuck /metrics writer")
			}
		})
	}
}
