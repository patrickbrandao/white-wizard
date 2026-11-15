package engine_test

import (
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/engine"
	"github.com/patrickbrandao/white-wizard/internal/limits"
)

// TestResilienceEvictsLeastRecent: spec 017 I15 — with the table full, a new
// test id is recorded and the least recently observed one leaves; an id
// observed again is not the one evicted.
func TestResilienceEvictsLeastRecent(t *testing.T) {
	rs := engine.NewResilience()
	for i := 0; i < engine.MaxResilienceTests; i++ {
		rs.Observe("t"+strconv.Itoa(i), nil, 200, nil)
	}
	rs.Observe("t0", nil, 200, nil) // t0 is now the most recent; t1 the least
	rs.Observe("new", nil, 200, nil)
	if rs.Report("new") == nil {
		t.Fatal("new test id not recorded with the table full")
	}
	if rs.Report("t1") != nil {
		t.Fatal("least recent test id not evicted")
	}
	if r := rs.Report("t0"); r == nil || r.Requests != 2 {
		t.Fatalf("recently observed test evicted: %+v", r)
	}
	if n := len(rs.List(0)); n != engine.MaxResilienceTests {
		t.Fatalf("table size %d", n)
	}
	if l := rs.List(2); len(l) != 2 || l[0].TestID != "new" || l[1].TestID != "t0" {
		t.Fatalf("list order: %+v", l)
	}
}

// TestResilienceCapsLongTestID: spec 017 I15 — a test id above 200 bytes is
// kept as its prefix + "~" + hash, and the report is found by the full id.
func TestResilienceCapsLongTestID(t *testing.T) {
	rs := engine.NewResilience()
	long := strings.Repeat("x", 5000)
	rs.Observe(long, nil, 429, nil)
	rs.Observe(long, nil, 200, nil)
	r := rs.Report(long)
	if r == nil || r.Requests != 2 || r.TestID != limits.CapEntityID(long) || len(r.TestID) > limits.MaxEntityID {
		t.Fatalf("report %+v", r)
	}
	if rs.Report(strings.Repeat("x", 4999)) != nil {
		t.Fatal("distinct long ids share a report")
	}
}

// TestResilienceObserveListRace: List copies the reports under the lock, so
// it runs alongside Observe without a data race (go test -race).
func TestResilienceObserveListRace(t *testing.T) {
	rs := engine.NewResilience()
	req := &core.Request{Raw: []byte(`{"model":"m"}`), Stream: true}
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(2)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				rs.Observe("t"+strconv.Itoa((g*500+i)%50), req, 200, nil)
			}
		}(g)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				for _, r := range rs.List(10) {
					_ = r.Last
				}
			}
		}()
	}
	wg.Wait()
	if len(rs.List(0)) != 50 {
		t.Fatalf("reports %d", len(rs.List(0)))
	}
}

// TestResilienceTrackOff: spec 017 I15 — with resilience.track: false the
// engine records nothing.
func TestResilienceTrackOff(t *testing.T) {
	e := newEngine(t, fastCfg+"resilience: {track: false}\n")
	call(t, e, "openai", "/v1/chat/completions", impHeaders(map[string]string{"x-test-id": "t-off"}), impBody("wwz-fast", ""))
	call(t, e, "openai", "/v1/chat/completions", map[string]string{"Authorization": "Bearer bad", "x-test-id": "t-off"}, impBody("wwz-fast", ""))
	if len(e.Resilience.List(0)) != 0 {
		t.Fatal("resilience.track: false still records")
	}
}

// TestResilienceFloodWithoutKey: 10 001 test ids with an invalid key do not
// keep a later legitimate test out of the report.
func TestResilienceFloodWithoutKey(t *testing.T) {
	e := newEngine(t, fastCfg)
	for i := 0; i <= engine.MaxResilienceTests; i++ {
		w := call(t, e, "openai", "/v1/chat/completions", map[string]string{"Authorization": "Bearer bad", "x-test-id": "flood-" + strconv.Itoa(i)}, impBody("wwz-fast", ""))
		if i == 0 && w.StatusCode() != 401 {
			t.Fatalf("invalid key: %d", w.StatusCode())
		}
	}
	w := call(t, e, "openai", "/v1/chat/completions", impHeaders(map[string]string{"x-test-id": "legit"}), impBody("wwz-fast", ""))
	if w.StatusCode() != 200 {
		t.Fatalf("legit: %d %s", w.StatusCode(), w.Body())
	}
	if r := e.Resilience.Report("legit"); r == nil || r.Requests != 1 {
		t.Fatalf("legit test not recorded: %+v", r)
	}
}
