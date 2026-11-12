package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
	"github.com/patrickbrandao/white-wizard/internal/engine"
	"github.com/patrickbrandao/white-wizard/internal/generate"
	"github.com/patrickbrandao/white-wizard/internal/limits"
	"github.com/patrickbrandao/white-wizard/internal/metrics"
	"github.com/patrickbrandao/white-wizard/internal/scenario"
)

// Once Check admitted a request, Finish runs exactly once whatever the way
// out of Handle, a panic included (spec 010): the concurrency slot goes
// back, the reserved tokens are returned and the event tells a server error.

// panicDriver is the OpenAI driver with a panic at one point that runs after
// Check: in the plan (the response id is minted there), in the write of the
// non-streamed body, when the stream starts or after its first text frame.
type panicDriver struct {
	driver.Driver
	at string
}

func (d panicDriver) RequestID(_ driver.Kind, unique string) string { return unique }

func (d panicDriver) ResponseID(driver.Kind, *generate.RNG, time.Time) string {
	if d.at == "plan" {
		panic("boom at plan")
	}
	return "resp-test"
}

func (d panicDriver) ToolCallID(driver.Kind, *generate.RNG) string { return "call-test" }

func (d panicDriver) WriteResponse(w core.ResponseWriter, req *core.Request, resp *core.Response, rl *core.RateLimitState) error {
	if d.at == "write" {
		panic("boom at write")
	}
	return d.Driver.WriteResponse(w, req, resp, rl)
}

func (d panicDriver) StreamWriter(w core.ResponseWriter, req *core.Request, rl *core.RateLimitState) core.StreamWriter {
	if d.at == "stream start" {
		panic("boom at stream start")
	}
	sw := d.Driver.StreamWriter(w, req, rl)
	if d.at == "stream middle" {
		return &panicStream{StreamWriter: sw}
	}
	return sw
}

// panicStream writes the first text frame and blows up on the second.
type panicStream struct {
	core.StreamWriter
	frames int
}

func (s *panicStream) TextDelta(text string) error {
	if s.frames++; s.frames > 1 {
		panic("boom at stream middle")
	}
	return s.StreamWriter.TextDelta(text)
}

// finishCounter is the memory store that keeps every Finish it was asked;
// with broken set, Finish itself blows up after noting the call.
type finishCounter struct {
	limits.Store
	mu       sync.Mutex
	finishes []limits.FinishRequest
	broken   bool
}

func (s *finishCounter) Finish(ctx context.Context, req limits.FinishRequest) error {
	s.mu.Lock()
	s.finishes = append(s.finishes, req)
	s.mu.Unlock()
	if s.broken {
		panic("boom at finish")
	}
	return s.Store.Finish(ctx, req)
}

func (s *finishCounter) take() []limits.FinishRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.finishes
	s.finishes = nil
	return out
}

const panicFinishCfg = `
server: {seed: 42}
profiles:
  latency:
    fast: {ttft: 0ms, itl: 0ms}
  generation:
    long: {output_tokens: {dist: fixed, value: 40}}
models:
  - {id: m-panic, latency: fast, generation: long, errors: none}
keys:
  - {key: k-one, label: one, limits: {concurrency: 1, tpm: 100000}}
`

// handlePanic runs one request and returns what the transport saw: the
// writer and the panic that came out of Handle, if any (MemWriter runs the
// stream function in the caller's goroutine, so it comes out of Handle too).
func handlePanic(e *engine.Engine, drv driver.Driver, body string) (w *core.MemWriter, panicked any) {
	w = core.NewMemWriter()
	h := driver.MapHeaders{"authorization": "Bearer k-one", "x-test-id": "t-panic"}
	in := engine.Input{Driver: drv, Kind: driver.KindChat, Method: "POST", Path: "/v1/chat/completions", Headers: h, Body: []byte(body), ClientIP: "127.0.0.1"}
	defer func() { panicked = recover() }()
	e.Handle(context.Background(), in, w)
	return w, nil
}

// panicEngine is an engine over store, with the request recorder on.
func panicEngine(t *testing.T, store limits.Store) *engine.Engine {
	t.Helper()
	cfg, err := config.Parse([]byte(panicFinishCfg))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	e := engine.New(cfg, store, scenario.NewRegistry(), engine.NewMetrics(metrics.New(1000), nil), log)
	e.Recorder = engine.NewRecorder(100)
	return e
}

// TestPanicInsideFinishIsNotFinishedAgain: Finish is asked once even when it
// is Finish that panics; the panic is the one the transport sees.
func TestPanicInsideFinishIsNotFinishedAgain(t *testing.T) {
	openai, err := driver.New("openai", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"model":"m-panic","messages":[{"role":"user","content":"hello"}]}`,
		`{"model":"m-panic","stream":true,"messages":[{"role":"user","content":"hello"}]}`,
	} {
		store := &finishCounter{Store: limits.NewMemory(), broken: true}
		e := panicEngine(t, store)
		w, p := handlePanic(e, openai, body)
		if p != "boom at finish" {
			t.Fatalf("panic out of Handle: %v (%d %s)", p, w.StatusCode(), w.Body())
		}
		if fin := store.take(); len(fin) != 1 || fin[0].Status != 200 {
			t.Fatalf("Finish was asked %d times: %+v", len(fin), fin)
		}
		if n := e.M.Requests.Value("openai", "m-panic", "chat", "500"); n != 0 {
			t.Fatalf("the request was already answered: %d counted as 500", n)
		}
	}
}

func TestPanicAfterCheckStillFinishesOnce(t *testing.T) {
	openai, err := driver.New("openai", nil)
	if err != nil {
		t.Fatal(err)
	}
	const msgs = `"messages":[{"role":"user","content":"hello"}]`
	for _, c := range []struct {
		at, body string
	}{
		{"plan", `{"model":"m-panic",` + msgs + `}`},
		{"plan", `{"model":"m-panic","stream":true,` + msgs + `}`},
		{"write", `{"model":"m-panic",` + msgs + `}`},
		{"stream start", `{"model":"m-panic","stream":true,` + msgs + `}`},
		{"stream middle", `{"model":"m-panic","stream":true,` + msgs + `}`},
	} {
		t.Run(c.at+" "+fmt.Sprint(strings.Contains(c.body, "stream")), func(t *testing.T) {
			store := &finishCounter{Store: limits.NewMemory()}
			e := panicEngine(t, store)

			// The panic reaches the transport, which answers the client.
			_, p := handlePanic(e, panicDriver{Driver: openai, at: c.at}, c.body)
			if p != "boom at "+c.at {
				t.Fatalf("panic out of Handle: %v", p)
			}

			// Finish ran once, as a server error that delivered nothing: the
			// whole output reservation goes back.
			fin := store.take()
			if len(fin) != 1 {
				t.Fatalf("Finish ran %d times: %+v", len(fin), fin)
			}
			f := fin[0]
			if f.Status != 500 || f.ErrorKind != core.ErrServerError || f.ActualOutput != 0 || f.ActualPrompt != 0 || f.CostMicroUSD != 0 || f.EstOutputTokens <= 0 || f.Denial != nil {
				t.Fatalf("Finish of the panicked request: %+v", f)
			}
			evs, err := e.Store.Events(context.Background(), 10)
			if err != nil || len(evs) != 1 {
				t.Fatalf("events: %+v, %v", evs, err)
			}
			if ev := evs[0]; ev.Type != "error" || ev.Status != 500 || ev.Error != string(core.ErrServerError) || ev.TestID != "t-panic" || ev.Model != "m-panic" || ev.RequestID == "" {
				t.Fatalf("event of the panicked request: %+v", ev)
			}
			recs := e.Recorder.Last(10, nil)
			if len(recs) != 1 || recs[0].Status != 500 || recs[0].Error != string(core.ErrServerError) {
				t.Fatalf("records: %+v", recs)
			}
			if n := e.M.Requests.Value("openai", "m-panic", "chat", "500"); n != 1 {
				t.Fatalf("wwz_requests_total 500 = %d\n%s", n, exposition(e))
			}
			if e.M.InFlight.Value("openai") != 0 || e.M.Streams.Value("openai") != 0 {
				t.Fatalf("in flight %d, streams %d", e.M.InFlight.Value("openai"), e.M.Streams.Value("openai"))
			}

			// The slot is free: with concurrency 1 the next requests of the
			// key are served, streamed or not, and each is finished once.
			for _, body := range []string{`{"model":"m-panic",` + msgs + `}`, `{"model":"m-panic","stream":true,` + msgs + `}`} {
				w, p := handlePanic(e, openai, body)
				if p != nil || w.StatusCode() != 200 {
					t.Fatalf("request after the panic: %d %s (panic %v)", w.StatusCode(), w.Body(), p)
				}
				if fin := store.take(); len(fin) != 1 || fin[0].Status != 200 || fin[0].ErrorKind != "" || fin[0].ActualOutput == 0 {
					t.Fatalf("Finish of the request after the panic: %+v", fin)
				}
			}
		})
	}
}

// TestToolArgumentsAboveMaxTokensLeaveNoRoomForText: with text before the
// tool call and arguments larger than max_tokens, the room left for the text
// is none, not a negative number of tokens (a BPE tokenizer slices by it).
func TestToolArgumentsAboveMaxTokensLeaveNoRoomForText(t *testing.T) {
	e := newEngine(t, `
server: {seed: 42}
profiles:
  latency:
    fast: {ttft: 0ms, itl: 0ms}
  generation:
    text-first: {text_before_tool_probability: 100}
models:
  - {id: m-bpe, tokenizer: "tiktoken:o200k_base", latency: fast, generation: text-first, errors: none}
`)
	body := `{"model":"m-bpe","max_tokens":4,"tool_choice":"required","messages":[{"role":"user","content":"go"}],
	  "tools":[{"type":"function","function":{"name":"save","parameters":{"type":"object","required":["text"],"properties":{"text":{"type":"string","minLength":400}}}}}]}`
	w := call(t, e, "openai", "/v1/chat/completions", map[string]string{"Authorization": "Bearer wwz-key-01"}, body)
	var out struct {
		Choices []struct {
			Message struct {
				Content   *string `json:"content"`
				ToolCalls []struct {
					Function struct {
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if w.StatusCode() != 200 || json.Unmarshal(w.Body(), &out) != nil || len(out.Choices) != 1 {
		t.Fatalf("status %d: %s", w.StatusCode(), w.Body())
	}
	m := out.Choices[0].Message
	if len(m.ToolCalls) != 1 || len(m.ToolCalls[0].Function.Arguments) < 400 || (m.Content != nil && *m.Content != "") {
		t.Fatalf("the arguments stay whole and the text is cut to nothing: %s", w.Body())
	}
}
