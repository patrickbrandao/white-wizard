package server

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valyala/fasthttp"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
)

// A panic after the limits admitted the request (spec 010) never ends the
// process and never keeps the concurrency slot: before the first byte the
// client gets the driver's 500, streamed request or not; once the stream is
// on its way the connection is dropped.

// lateDriver is the OpenAI driver that blows up, when the request asks for
// it in x-test-panic, in a call the engine makes after Check.
type lateDriver struct{ driver.Driver }

func (d lateDriver) WriteResponse(w core.ResponseWriter, req *core.Request, resp *core.Response, rl *core.RateLimitState) error {
	if req.Headers["x-test-panic"] == "write" {
		panic("boom at write")
	}
	return d.Driver.WriteResponse(w, req, resp, rl)
}

func (d lateDriver) StreamWriter(w core.ResponseWriter, req *core.Request, rl *core.RateLimitState) core.StreamWriter {
	sw := d.Driver.StreamWriter(w, req, rl)
	switch req.Headers["x-test-panic"] {
	case "stream-start":
		panic("boom at stream start")
	case "stream-middle":
		return &lateStream{StreamWriter: sw}
	}
	return sw
}

// lateStream writes the first text frame and blows up on the second.
type lateStream struct {
	core.StreamWriter
	frames int
}

func (s *lateStream) TextDelta(text string) error {
	if s.frames++; s.frames > 1 {
		panic("boom at stream middle")
	}
	return s.StreamWriter.TextDelta(text)
}

func init() {
	driver.Register("fake-late-panic", func(opts map[string]string) (driver.Driver, error) {
		d, err := driver.New("openai", opts)
		if err != nil {
			return nil, err
		}
		return lateDriver{d}, nil
	})
}

const latePanicCfg = `
server: {auth: keys, seed: 42}
store: {kind: memory}
drivers: [{name: fake-late-panic}]
keys:
  - {key: k-one, label: one, limits: {concurrency: 1}}
profiles:
  latency: {zero: {}}
  generation:
    long: {output_tokens: {dist: fixed, value: 60}}
models:
  - {id: m-late, latency: zero, generation: long, errors: none}
`

func TestPanicAfterCheckOverHTTP(t *testing.T) {
	h := start(t, latePanicCfg, nil)
	auth := func(at string) map[string]string {
		return map[string]string{"Authorization": "Bearer k-one", "x-test-panic": at}
	}
	const plain = `{"model":"m-late","messages":[{"role":"user","content":"hello"}]}`
	const streamed = `{"model":"m-late","stream":true,"messages":[{"role":"user","content":"hello"}]}`
	// served: the key has one concurrency slot, so a request is answered 200
	// only when the panic before it gave the slot back.
	served := func(after string) {
		t.Helper()
		resp := h.do("POST", "/v1/chat/completions", auth(""), plain)
		if resp.StatusCode() != 200 {
			t.Fatalf("request after the panic at %s: %d %s", after, resp.StatusCode(), resp.Body())
		}
		resp = h.do("POST", "/v1/chat/completions", auth(""), streamed)
		if resp.StatusCode() != 200 || !strings.HasSuffix(strings.TrimSpace(string(resp.Body())), "data: [DONE]") {
			t.Fatalf("stream after the panic at %s: %d %s", after, resp.StatusCode(), resp.Body())
		}
	}
	// failed: the last event is the error of the panicked request, and no
	// stream is left open.
	failed := func(at string) {
		t.Helper()
		waitFor(t, "the stream of "+at+" to end", 2*time.Second, func() bool {
			return h.eng.M.Streams.Value("fake-late-panic") == 0 && h.eng.M.InFlight.Value("fake-late-panic") == 0
		})
		evs, err := h.eng.Store.Events(context.Background(), 1)
		if err != nil || len(evs) != 1 {
			t.Fatalf("%s: events %+v, %v", at, evs, err)
		}
		if ev := evs[0]; ev.Type != "error" || ev.Status != 500 || ev.Error != string(core.ErrServerError) || ev.Model != "m-late" {
			t.Fatalf("%s: event %+v", at, ev)
		}
	}
	served("nothing")

	// Before the first byte the answer is the provider's 500, in JSON, for
	// the streamed request too.
	for at, body := range map[string]string{"write": plain, "stream-start": streamed} {
		resp := h.do("POST", "/v1/chat/completions", auth(at), body)
		if resp.StatusCode() != 500 || !strings.Contains(string(resp.Body()), `"error"`) || strings.Contains(string(resp.Body()), "data:") {
			t.Fatalf("%s: %d %q %s", at, resp.StatusCode(), resp.Header.ContentType(), resp.Body())
		}
		if ct := string(resp.Header.ContentType()); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("%s: content type %q", at, ct)
		}
		failed(at)
		served(at)
	}

	// With the stream on its way the client had its 200: the connection is
	// dropped, the stream never ends with [DONE].
	req := fasthttp.AcquireRequest()
	defer fasthttp.ReleaseRequest(req)
	req.Header.SetMethod("POST")
	req.SetRequestURI("http://wwz/v1/chat/completions")
	for k, v := range auth("stream-middle") {
		req.Header.Set(k, v)
	}
	req.Header.SetContentType("application/json")
	req.SetBodyString(streamed)
	resp := &fasthttp.Response{}
	err := h.cl.DoTimeout(req, resp, 10*time.Second)
	if err == nil && strings.Contains(string(resp.Body()), "[DONE]") {
		t.Fatalf("a stream that panicked ended cleanly: %d %s", resp.StatusCode(), resp.Body())
	}
	failed("stream-middle")
	served("stream-middle")
}

// TestFastWriterStreamPanics: the stream function runs in a goroutine of the
// writer, where a panic would end the process. Before anything is written it
// comes out of Stream, in the handler's goroutine, and the writer is no
// longer a stream; after that the body ends as a reset does.
func TestFastWriterStreamPanics(t *testing.T) {
	w := newFastWriter(&fasthttp.RequestCtx{}, func() {}, time.Millisecond, false)
	func() {
		defer func() {
			if p := recover(); p != "early" {
				t.Fatalf("panic out of Stream: %v", p)
			}
		}()
		w.Stream(func(sw core.ResponseWriter) {
			sw.Status(200)
			sw.Header("content-type", "text/event-stream")
			panic("early")
		})
		t.Fatal("Stream returned")
	}()
	if w.isStreaming() {
		t.Fatal("a stream that never started is not a stream: the handler writes the error")
	}
	if n, err := w.Write([]byte("error body")); n != 10 || err != nil || string(w.ctx.Response.Body()) != "error body" {
		t.Fatalf("write after the early panic: %d %v %q", n, err, w.ctx.Response.Body())
	}

	// After the first write: Stream returns, what was flushed is read, then
	// the body fails and the request is over. The panic is logged, with the
	// stack of where it happened, when the writer has a logger.
	for _, logged := range []bool{false, true} {
		var out syncBuffer
		closed := 0
		w = newFastWriter(&fasthttp.RequestCtx{}, func() {}, time.Millisecond, false)
		w.onClose = func() { closed++ }
		if logged {
			w.log = slog.New(slog.NewTextHandler(&out, nil))
		}
		w.Stream(latePanic)
		if !w.isStreaming() {
			t.Fatal("the stream had started")
		}
		waitFor(t, "the stream function to end", 2*time.Second, func() bool {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.fault != ""
		})
		p := make([]byte, 64)
		if n, err := w.Read(p); err != nil || string(p[:n]) != "first" {
			t.Fatalf("read %q %v", p[:n], err)
		}
		if n, err := w.Read(p); n != 0 || err == nil {
			t.Fatalf("the body of a panicked stream ends in an error: %d %v", n, err)
		}
		if err := w.Flush(); err == nil {
			t.Fatal("nothing is written after the panic")
		}
		_ = w.Close()
		if closed != 1 {
			t.Fatalf("onClose ran %d times", closed)
		}
		if logged {
			waitFor(t, "the log of the panic", 2*time.Second, func() bool { return strings.Contains(out.String(), "latePanic") })
			if log := out.String(); !strings.Contains(log, "level=ERROR") || !strings.Contains(log, "panic=late") {
				t.Fatalf("log of the panic: %s", log)
			}
		}
	}
}

// latePanic is a stream function that blows up after its first frame.
func latePanic(sw core.ResponseWriter) {
	_, _ = sw.Write([]byte("first"))
	_ = sw.Flush()
	_, _ = sw.Write([]byte("never flushed"))
	panic("late")
}

// syncBuffer is a log sink read while the stream goroutine may still write.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

const hostileSchemaCfg = `
server: {auth: keys, seed: 42}
store: {kind: memory}
keys:
  - {key: k-one, label: one, limits: {concurrency: 1}}
profiles:
  latency: {zero: {}}
  generation:
    text-first: {text_before_tool_probability: 100}
  errors:
    enum: {tool_misbehavior: {rate: 100, kinds: [enum_mismatch]}}
models:
  - {id: m-args, latency: zero, errors: none}
  - {id: m-enum, latency: zero, errors: enum}
  - {id: m-bpe, tokenizer: "tiktoken:o200k_base", latency: zero, generation: text-first, errors: none}
`

// TestHostileToolSchemasAreAnswered: the schemas whose numbers and nulls
// used to end in a panic are answered 200, as a forced tool call, as a
// broken tool call and as a json_schema answer, streamed or not; the key
// has one concurrency slot, so none of them may keep it (specs 007 and 010).
func TestHostileToolSchemasAreAnswered(t *testing.T) {
	h := start(t, hostileSchemaCfg, nil)
	auth := map[string]string{"Authorization": "Bearer k-one"}
	wrap := func(v string) string {
		return `{"type":"object","properties":{"v":` + v + `},"required":["v"]}`
	}
	schemas := []string{
		`{"type":"object","properties":{"a":{"$ref":"#/$defs/x"}},"required":["a"],"$defs":{"x":null}}`,
		`{"type":"object","properties":{"a":null},"required":["a"]}`,
		`{"type":"object","properties":{"a":null,"b":null}}`,
		wrap(`{"type":"array","minItems":-1}`),
		wrap(`{"type":"array","minItems":-1,"maxItems":-1}`),
		wrap(`{"type":"array","minItems":0,"maxItems":9223372036854775807}`),
		wrap(`{"type":"string","maxLength":-1}`),
		wrap(`{"type":"string","minLength":-1}`),
		wrap(`{"type":"integer","maximum":9223372036854775807}`),
		wrap(`{"type":"integer","minimum":-9223372036854775808,"maximum":9223372036854775807}`),
		wrap(`{"type":"integer","maximum":1e300}`),
		wrap(`{"type":"number","minimum":-1.7976931348623157e308,"maximum":-1.7976931348623157e308}`),
		// Arguments far above max_tokens, with text before the tool call.
		wrap(`{"type":"string","minLength":600}`),
	}
	for _, schema := range schemas {
		for _, model := range []string{"m-args", "m-enum", "m-bpe"} {
			for _, stream := range []string{"", `"stream":true,`} {
				bodies := map[string]string{
					"tool call": `{"model":"` + model + `",` + stream + `"max_tokens":16,` + hiMsgs + `,"tool_choice":"required","tools":[` + strictTool("w", false, schema) + `]}`,
				}
				if model == "m-args" {
					bodies["json_schema"] = `{"model":"` + model + `",` + stream + hiMsgs + `,"response_format":{"type":"json_schema","json_schema":{"name":"out","schema":` + schema + `}}}`
				}
				for kind, body := range bodies {
					resp := h.do("POST", "/v1/chat/completions", auth, body)
					if resp.StatusCode() != 200 {
						t.Fatalf("%s, %s on %s (stream %v): %d %.300s", schema, kind, model, stream != "", resp.StatusCode(), resp.Body())
					}
				}
			}
		}
	}
}
