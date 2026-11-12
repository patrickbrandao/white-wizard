package engine_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
	"github.com/patrickbrandao/white-wizard/internal/engine"
	"github.com/patrickbrandao/white-wizard/internal/limits"
	"github.com/patrickbrandao/white-wizard/internal/metrics"
	"github.com/patrickbrandao/white-wizard/internal/scenario"
)

// The client leaving cancels the request's context, and the request is
// still settled in the store (specs 010 and 012): Finish runs on a context
// that does not carry that cancellation, so the concurrency slot goes back,
// the usage is debited and the event tells client_gone.

// goneStore is the memory store behind the rule of the Valkey client: a
// call on a cancelled context sends nothing and returns the context's
// error. It keeps what every Finish was asked and on which context, and the
// context of every other call it guards.
type goneStore struct {
	limits.Store
	mem  *limits.Memory
	fail error // returned by Finish, when set, after noting the call

	mu        sync.Mutex
	finishes  []limits.FinishRequest
	ctxErrs   []error
	checkErrs []error
	otherErrs map[string][]error // by method, Check and Finish apart
}

func newGoneStore() *goneStore {
	m := limits.NewMemory()
	return &goneStore{Store: m, mem: m, otherErrs: map[string][]error{}}
}

// gone notes the call of method and returns the error of its context.
func (s *goneStore) gone(ctx context.Context, method string) error {
	err := ctx.Err()
	s.mu.Lock()
	s.otherErrs[method] = append(s.otherErrs[method], err)
	s.mu.Unlock()
	return err
}

// calls returns the error of the context of every call of method so far.
func (s *goneStore) calls(method string) []error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]error(nil), s.otherErrs[method]...)
}

func (s *goneStore) Check(ctx context.Context, req limits.CheckRequest) (d limits.Decision, err error) {
	gone := ctx.Err()
	if err = gone; err == nil {
		d, err = s.Store.Check(ctx, req)
	}
	// Noted once the store answered: a Check seen by checks has taken
	// what it takes.
	s.mu.Lock()
	s.checkErrs = append(s.checkErrs, gone)
	s.mu.Unlock()
	return d, err
}

// checks returns the error of the context of every Check that returned.
func (s *goneStore) checks() []error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]error(nil), s.checkErrs...)
}

func (s *goneStore) Finish(ctx context.Context, req limits.FinishRequest) error {
	err := ctx.Err()
	s.mu.Lock()
	s.finishes = append(s.finishes, req)
	s.ctxErrs = append(s.ctxErrs, err)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if s.fail != nil {
		return s.fail
	}
	return s.Store.Finish(ctx, req)
}

func (s *goneStore) Attempts(ctx context.Context, conversation, step string, ttl time.Duration) (int, error) {
	if err := s.gone(ctx, "Attempts"); err != nil {
		return 0, err
	}
	return s.mem.Attempts(ctx, conversation, step, ttl)
}

func (s *goneStore) Strike(ctx context.Context, e limits.Entity, reason string, ttl time.Duration) (int, error) {
	if err := s.gone(ctx, "Strike"); err != nil {
		return 0, err
	}
	return s.mem.Strike(ctx, e, reason, ttl)
}

func (s *goneStore) Escalate(ctx context.Context, e limits.Entity, escalated bool, ttl time.Duration) (limits.Escalation, error) {
	if err := s.gone(ctx, "Escalate"); err != nil {
		return limits.Escalation{}, err
	}
	return s.mem.Escalate(ctx, e, escalated, ttl)
}

func (s *goneStore) Block(ctx context.Context, e limits.Entity, reason string, d time.Duration, by string) error {
	if err := s.gone(ctx, "Block"); err != nil {
		return err
	}
	return s.mem.Block(ctx, e, reason, d, by)
}

func (s *goneStore) Ban(ctx context.Context, e limits.Entity, reason, by string) error {
	if err := s.gone(ctx, "Ban"); err != nil {
		return err
	}
	return s.mem.Ban(ctx, e, reason, by)
}

func (s *goneStore) PromptCacheLookup(ctx context.Context, a limits.Entity, hashes []string, now time.Time) (int, error) {
	if err := s.gone(ctx, "PromptCacheLookup"); err != nil {
		return 0, err
	}
	return s.mem.PromptCacheLookup(ctx, a, hashes, now)
}

func (s *goneStore) PromptCacheCommit(ctx context.Context, a limits.Entity, entries []limits.PromptCacheEntry, now time.Time) (int, error) {
	if err := s.gone(ctx, "PromptCacheCommit"); err != nil {
		return 0, err
	}
	return s.mem.PromptCacheCommit(ctx, a, entries, now)
}

var (
	_ limits.Escalator    = (*goneStore)(nil)
	_ limits.PromptCacher = (*goneStore)(nil)
)

// take returns the Finish calls since the last take and the error of the
// context of each.
func (s *goneStore) take() ([]limits.FinishRequest, []error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, e := s.finishes, s.ctxErrs
	s.finishes, s.ctxErrs = nil, nil
	return f, e
}

const goneCfg = `
server: {seed: 42}
profiles:
  latency:
    fast: {ttft: 0ms, itl: 0ms}
    slow: {ttft: 30s, itl: 0ms}
    paced: {ttft: 0ms, itl: 15ms}
    ending: {ttft: 0ms, itl: 0ms, finish_delay: 30s}
  generation:
    long: {output_tokens: {dist: fixed, value: 40}}
models:
  - {id: m-cache, latency: fast, generation: long, errors: none, pricing: {input_per_m: 1000, output_per_m: 2000, cache_read_per_m: 100}, prompt_cache: {kind: automatic, min_tokens: 64, granularity: 32}}
  - {id: m-fast, latency: fast, generation: long, errors: none, pricing: {input_per_m: 1000, output_per_m: 2000}}
  - {id: m-slow, latency: slow, generation: long, errors: none, pricing: {input_per_m: 1000, output_per_m: 2000}}
  - {id: m-paced, latency: paced, generation: long, errors: none, pricing: {input_per_m: 1000, output_per_m: 2000}}
  - {id: m-ending, latency: ending, generation: long, errors: none, pricing: {input_per_m: 1000, output_per_m: 2000}}
keys:
  - {key: k-one, label: one, limits: {concurrency: 1, tpm: 100000}}
  - {key: k-rpm, label: rpm, limits: {rpm: 1}}
  - {key: k-free, label: free}
`

// goneAbuseCfg: the second 429 of a key within a minute blocks it for a
// minute (no ladder).
const goneAbuseCfg = `
server: {seed: 42, auth: keys}
profiles:
  latency:
    fast: {ttft: 0ms, itl: 0ms}
models:
  - {id: m-fast, latency: fast, errors: none}
keys:
  - {key: k-abuse, label: abuse, limits: {rpm: 1}}
abuse:
  enabled: true
  strike_429: {count: 2, window: 1m}
`

func goneEngine(t *testing.T, store limits.Store, logTo *bytes.Buffer) *engine.Engine {
	t.Helper()
	return goneEngineCfg(t, goneCfg, store, logTo)
}

func goneEngineCfg(t *testing.T, yaml string, store limits.Store, logTo *bytes.Buffer) *engine.Engine {
	t.Helper()
	cfg, err := config.Parse([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(logTo, &slog.HandlerOptions{Level: slog.LevelWarn}))
	e := engine.New(cfg, store, scenario.NewRegistry(), engine.NewMetrics(metrics.New(1000), nil), log)
	e.Recorder = engine.NewRecorder(100)
	return e
}

// hookWriter runs onWrite after every Write; the stream function gets the
// hooked writer.
type hookWriter struct {
	*core.MemWriter
	onWrite func(p []byte)
	broken  bool // every Write fails: the connection is closed
}

func (w *hookWriter) Write(p []byte) (int, error) {
	if w.broken {
		return 0, errors.New("write: broken pipe")
	}
	n, err := w.MemWriter.Write(p)
	if w.onWrite != nil {
		w.onWrite(p)
	}
	return n, err
}

func (w *hookWriter) Stream(fn func(core.ResponseWriter)) { fn(w) }

func goneHandle(ctx context.Context, t *testing.T, e *engine.Engine, w core.ResponseWriter, key, model, extra string, headers map[string]string) {
	t.Helper()
	drv, err := driver.New("openai", nil)
	if err != nil {
		t.Fatal(err)
	}
	h := driver.MapHeaders{"authorization": "Bearer " + key, "x-test-id": "t-gone"}
	for k, v := range headers {
		h[k] = v
	}
	body := `{"model":"` + model + `","messages":[{"role":"user","content":"hello"}]` + extra + `}`
	e.Handle(ctx, engine.Input{Driver: drv, Kind: driver.KindChat, Method: "POST", Path: "/v1/chat/completions", Headers: h, Body: []byte(body), ClientIP: "127.0.0.1"}, w)
}

func TestClientGoneStillFinishes(t *testing.T) {
	const words = "one two three four five six seven eight nine ten eleven twelve"
	for _, c := range []struct {
		name, model, extra string
		headers            map[string]string
		status             int
		// leave arranges the cancellation; it gets the writer of the request.
		leave func(cancel context.CancelFunc, w *hookWriter)
		// sent tells what of the body the client got before it left.
		sent func(body string) bool
	}{
		{
			name: "non-stream during the latency", model: "m-slow", status: 499,
			leave: func(cancel context.CancelFunc, _ *hookWriter) { time.AfterFunc(20*time.Millisecond, cancel) },
			sent:  func(body string) bool { return body == "" },
		},
		{
			name: "stream before the first byte", model: "m-slow", extra: `,"stream":true`, status: 200,
			leave: func(cancel context.CancelFunc, _ *hookWriter) { time.AfterFunc(20*time.Millisecond, cancel) },
			sent:  func(body string) bool { return body == "" },
		},
		{
			name: "stream in the middle", model: "m-paced", extra: `,"stream":true`, status: 200,
			headers: map[string]string{"x-wwz-response": words},
			leave: func(cancel context.CancelFunc, w *hookWriter) {
				frames := 0
				w.onWrite = func(p []byte) {
					if bytes.Contains(p, []byte("data: {")) {
						if frames++; frames == 3 {
							cancel()
						}
					}
				}
			},
			sent: func(body string) bool {
				return strings.Contains(body, "one") && !strings.Contains(body, "twelve") && !strings.Contains(body, "[DONE]")
			},
		},
		{
			name: "stream in the final wait", model: "m-ending", extra: `,"stream":true`, status: 200,
			headers: map[string]string{"x-wwz-response": words + " !"},
			leave: func(cancel context.CancelFunc, w *hookWriter) {
				// The last text frame carries the "!": the client leaves
				// once it is written, before the closing frames.
				w.onWrite = func(p []byte) {
					if bytes.Contains(p, []byte("!")) {
						cancel()
					}
				}
			},
			sent: func(body string) bool {
				return strings.Contains(body, "twelve") && strings.Contains(body, "!") && !strings.Contains(body, "[DONE]") && !strings.Contains(body, `"finish_reason":"stop"`)
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			store := newGoneStore()
			e := goneEngine(t, store, &logBuf)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w := &hookWriter{MemWriter: core.NewMemWriter()}
			c.leave(cancel, w)
			start := time.Now()
			goneHandle(ctx, t, e, w, "k-one", c.model, c.extra, c.headers)
			if ctx.Err() == nil {
				t.Fatal("the request ended before the client left")
			}
			if d := time.Since(start); d > 10*time.Second {
				t.Fatalf("the request went on for %s after the client left", d)
			}
			if body := string(w.Body()); !c.sent(body) {
				t.Fatalf("what the client got before leaving:\n%s", body)
			}

			// Finish ran once, on a context that is not cancelled, and
			// tells client_gone.
			fin, errs := store.take()
			if len(fin) != 1 {
				t.Fatalf("Finish ran %d times: %+v", len(fin), fin)
			}
			if errs[0] != nil {
				t.Fatalf("Finish ran on a context already ended (%v): the store would drop it", errs[0])
			}
			f := fin[0]
			if f.ErrorKind != "client_gone" || f.Status != c.status || f.Denial != nil || f.CostMicroUSD <= 0 || f.ActualOutput <= 0 {
				t.Fatalf("Finish of the abandoned request: %+v", f)
			}
			evs, err := e.Store.Events(context.Background(), 10)
			if err != nil || len(evs) != 1 {
				t.Fatalf("events: %+v, %v", evs, err)
			}
			if ev := evs[0]; ev.Type != "error" || ev.Error != "client_gone" || ev.Status != c.status || ev.TestID != "t-gone" || ev.Model != c.model {
				t.Fatalf("event of the abandoned request: %+v", ev)
			}
			st, err := e.Store.Get(context.Background(), limits.Entity{Kind: limits.KindKey, ID: "one"})
			if err != nil || st.SpendUSD <= 0 {
				t.Fatalf("spend of the key after the abandoned request: %+v, %v", st, err)
			}
			if e.M.InFlight.Value("openai") != 0 || e.M.Streams.Value("openai") != 0 {
				t.Fatalf("in flight %d, streams %d", e.M.InFlight.Value("openai"), e.M.Streams.Value("openai"))
			}
			if logBuf.Len() != 0 {
				t.Fatalf("log of a Finish that worked:\n%s", logBuf.String())
			}

			// The slot is free: with concurrency 1 the next requests of the
			// key are served, streamed or not.
			for _, extra := range []string{"", `,"stream":true`} {
				w := core.NewMemWriter()
				goneHandle(context.Background(), t, e, w, "k-one", "m-fast", extra, nil)
				if w.StatusCode() != 200 {
					t.Fatalf("request after the abandoned one: %d %s", w.StatusCode(), w.Body())
				}
				if fin, errs := store.take(); len(fin) != 1 || errs[0] != nil || fin[0].Status != 200 || fin[0].ErrorKind != "" {
					t.Fatalf("Finish of the request after the abandoned one: %+v %v", fin, errs)
				}
			}
		})
	}
}

// TestStreamFirstFrameNotWrittenIsClientGone: a stream whose first frame
// cannot be written (the connection closed with no cancellation seen yet) is
// finished as client_gone, like a write that fails in the middle.
func TestStreamFirstFrameNotWrittenIsClientGone(t *testing.T) {
	var logBuf bytes.Buffer
	store := newGoneStore()
	e := goneEngine(t, store, &logBuf)
	w := &hookWriter{MemWriter: core.NewMemWriter(), broken: true}
	goneHandle(context.Background(), t, e, w, "k-one", "m-fast", `,"stream":true`, nil)
	fin, errs := store.take()
	if len(fin) != 1 || errs[0] != nil || fin[0].ErrorKind != "client_gone" || fin[0].Status != 200 {
		t.Fatalf("Finish of the stream nobody read: %+v %v", fin, errs)
	}
	ok := core.NewMemWriter()
	goneHandle(context.Background(), t, e, ok, "k-one", "m-fast", "", nil)
	if ok.StatusCode() != 200 {
		t.Fatalf("request after the abandoned one: %d %s", ok.StatusCode(), ok.Body())
	}
}

// TestClientGoneBeforeCheckKeepsThePair: Check does not follow the client's
// cancellation either, so Check and Finish stay a pair. A request whose
// client is already gone is checked like any other: with the only slot of
// the key taken by a request in flight it is denied, and its Finish gives
// back nothing, so the slot stays with the request that holds it.
func TestClientGoneBeforeCheckKeepsThePair(t *testing.T) {
	var logBuf bytes.Buffer
	store := newGoneStore()
	e := goneEngine(t, store, &logBuf)

	// A holds the only slot of the key until its client leaves.
	ctxA, leaveA := context.WithCancel(context.Background())
	defer leaveA()
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		goneHandle(ctxA, t, e, core.NewMemWriter(), "k-one", "m-slow", "", nil)
	}()
	for deadline := time.Now().Add(5 * time.Second); len(store.checks()) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("request A never reached Check")
		}
	}

	// B arrives with its client already gone; C is an ordinary request.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	for _, ctx := range []context.Context{gone, context.Background()} {
		w := core.NewMemWriter()
		goneHandle(ctx, t, e, w, "k-one", "m-fast", "", nil)
		if w.StatusCode() != 429 {
			t.Fatalf("request with the slot taken (client gone: %v): %d %s", ctx.Err() != nil, w.StatusCode(), w.Body())
		}
		fin, errs := store.take()
		if len(fin) != 1 || errs[0] != nil || fin[0].Denial == nil || fin[0].Denial.Limit != "concurrency" {
			t.Fatalf("Finish of the denied request (client gone: %v): %+v %v", ctx.Err() != nil, fin, errs)
		}
	}
	for i, err := range store.checks() {
		if err != nil {
			t.Fatalf("Check %d ran on a context already ended (%v): the store would drop it", i, err)
		}
	}

	leaveA()
	<-doneA
	if fin, errs := store.take(); len(fin) != 1 || errs[0] != nil || fin[0].ErrorKind != "client_gone" {
		t.Fatalf("Finish of request A: %+v %v", fin, errs)
	}
	w := core.NewMemWriter()
	goneHandle(context.Background(), t, e, w, "k-one", "m-fast", "", nil)
	if w.StatusCode() != 200 {
		t.Fatalf("request after A left: %d %s", w.StatusCode(), w.Body())
	}
	if logBuf.Len() != 0 {
		t.Fatalf("store errors in the log:\n%s", logBuf.String())
	}
}

// TestClientGoneAbuseStrikesStillCount: the strikes of the abuse policy and
// what they escalate to (Strike, Escalate, Block) reach the store with the
// client already gone: the second 429 of the key blocks it, and the
// requests after it get the 403 of a suspended account.
func TestClientGoneAbuseStrikesStillCount(t *testing.T) {
	var logBuf bytes.Buffer
	store := newGoneStore()
	e := goneEngineCfg(t, goneAbuseCfg, store, &logBuf)
	w := core.NewMemWriter()
	goneHandle(context.Background(), t, e, w, "k-abuse", "m-fast", "", nil)
	if w.StatusCode() != 200 {
		t.Fatalf("first request: %d %s", w.StatusCode(), w.Body())
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	var got []int
	for range 4 {
		w := core.NewMemWriter()
		goneHandle(gone, t, e, w, "k-abuse", "m-fast", "", nil)
		got = append(got, w.StatusCode())
	}
	if want := []int{429, 429, 403, 403}; !slices.Equal(got, want) {
		t.Fatalf("denials with the client gone: %v, want %v\n%s", got, want, logBuf.String())
	}
	st, err := e.Store.Get(context.Background(), limits.Entity{Kind: limits.KindKey, ID: "abuse"})
	if err != nil || st.Status != limits.StatusSuspended || st.By != "abuse-ladder" {
		t.Fatalf("state of the key: %+v, %v", st, err)
	}
	for _, m := range []string{"Strike", "Escalate", "Block"} {
		errs := store.calls(m)
		if len(errs) == 0 {
			t.Fatalf("%s was never called", m)
		}
		for _, err := range errs {
			if err != nil {
				t.Fatalf("%s ran on a context already ended (%v): the store would drop it", m, err)
			}
		}
	}
	if logBuf.Len() != 0 {
		t.Fatalf("store errors in the log:\n%s", logBuf.String())
	}
}

// TestClientGoneScenarioAttemptStillCounts: the attempt of a scenario step
// is counted with the client already gone, so the retry is the second
// attempt (fail_first: the first fails, the second is served).
func TestClientGoneScenarioAttemptStillCounts(t *testing.T) {
	var logBuf bytes.Buffer
	store := newGoneStore()
	e := goneEngine(t, store, &logBuf)
	impAddScenario(t, e, `
name: gone-retry
steps:
  - id: s
    fail_first: {times: 1, error: rate_limit, retry_after_ms: 120}
    content: ok
`)
	h := map[string]string{"x-wwz-scenario": "gone-retry", "x-wwz-conversation-id": "c-gone"}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	w := core.NewMemWriter()
	goneHandle(gone, t, e, w, "k-free", "m-fast", "", h)
	if w.StatusCode() != 429 {
		t.Fatalf("first attempt: %d %s", w.StatusCode(), w.Body())
	}
	w = core.NewMemWriter()
	goneHandle(context.Background(), t, e, w, "k-free", "m-fast", "", h)
	if w.StatusCode() != 200 {
		t.Fatalf("second attempt: %d %s", w.StatusCode(), w.Body())
	}
	if errs := store.calls("Attempts"); len(errs) != 2 || errs[0] != nil || errs[1] != nil {
		t.Fatalf("Attempts ran on contexts with %v", errs)
	}
}

// TestClientGonePromptCacheStillRead: the prompt-cache lookup that comes
// before Check runs with the client already gone, so the request is checked
// and debited as the cache read it is.
func TestClientGonePromptCacheStillRead(t *testing.T) {
	var logBuf bytes.Buffer
	store := newGoneStore()
	e := goneEngine(t, store, &logBuf)
	drv, err := driver.New("openai", nil)
	if err != nil {
		t.Fatal(err)
	}
	// send runs the same long prompt and returns the Finish of the request.
	send := func(ctx context.Context) limits.FinishRequest {
		t.Helper()
		hd := driver.MapHeaders{"authorization": "Bearer k-free"}
		w := core.NewMemWriter()
		b := `{"model":"m-cache","messages":[{"role":"user","content":"` + longText(100) + `"}]}`
		e.Handle(ctx, engine.Input{Driver: drv, Kind: driver.KindChat, Method: "POST", Path: "/v1/chat/completions", Headers: hd, Body: []byte(b), ClientIP: "127.0.0.1"}, w)
		fin, errs := store.take()
		if w.StatusCode() != 200 || len(fin) != 1 || errs[0] != nil {
			t.Fatalf("status %d, Finish %+v %v", w.StatusCode(), fin, errs)
		}
		return fin[0]
	}
	if first := send(context.Background()); first.CachedTokens != 0 {
		t.Fatalf("first request read %d tokens from the cache", first.CachedTokens)
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if second := send(gone); second.CachedTokens < 64 {
		t.Fatalf("request with the client gone read %d tokens from the cache, want the prefix cached by the first", second.CachedTokens)
	}
	if errs := store.calls("PromptCacheLookup"); len(errs) != 2 || errs[0] != nil || errs[1] != nil {
		t.Fatalf("PromptCacheLookup ran on contexts with %v", errs)
	}
}

// TestClientGoneDenialStillPublishesEvent: the error event of a request
// refused by Check goes to the store even when the client is already gone.
func TestClientGoneDenialStillPublishesEvent(t *testing.T) {
	var logBuf bytes.Buffer
	store := newGoneStore()
	e := goneEngine(t, store, &logBuf)
	w := core.NewMemWriter()
	goneHandle(context.Background(), t, e, w, "k-rpm", "m-fast", "", nil)
	if w.StatusCode() != 200 {
		t.Fatalf("first request: %d %s", w.StatusCode(), w.Body())
	}
	store.take()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w = core.NewMemWriter()
	goneHandle(ctx, t, e, w, "k-rpm", "m-fast", "", nil)
	if w.StatusCode() != 429 {
		t.Fatalf("second request: %d %s", w.StatusCode(), w.Body())
	}
	fin, errs := store.take()
	if len(fin) != 1 || errs[0] != nil || fin[0].Denial == nil || fin[0].Denial.Limit != "rpm" {
		t.Fatalf("Finish of the denied request: %+v %v", fin, errs)
	}
	evs, err := e.Store.Events(context.Background(), 1)
	if err != nil || len(evs) != 1 || evs[0].Type != "error" || evs[0].Fields["denied"] != true {
		t.Fatalf("event of the denied request: %+v, %v", evs, err)
	}
}

// TestFinishErrorIsLogged: an error of Finish is not dropped in silence: it
// goes to the log as a warning, and the request is answered all the same.
func TestFinishErrorIsLogged(t *testing.T) {
	for _, extra := range []string{"", `,"stream":true`} {
		var logBuf bytes.Buffer
		store := newGoneStore()
		store.fail = errors.New("valkey: connection refused")
		e := goneEngine(t, store, &logBuf)
		w := core.NewMemWriter()
		goneHandle(context.Background(), t, e, w, "k-one", "m-fast", extra, nil)
		if w.StatusCode() != 200 || len(w.Body()) == 0 {
			t.Fatalf("status %d: %s", w.StatusCode(), w.Body())
		}
		if fin, _ := store.take(); len(fin) != 1 {
			t.Fatalf("Finish ran %d times", len(fin))
		}
		out := logBuf.String()
		if strings.Count(out, "\n") != 1 || !strings.Contains(out, "level=WARN") || !strings.Contains(out, `msg="limits store error"`) || !strings.Contains(out, "op=finish") || !strings.Contains(out, "connection refused") {
			t.Fatalf("log of the failed Finish:\n%s", out)
		}
	}
}
