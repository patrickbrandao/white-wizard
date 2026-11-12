package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
	_ "github.com/patrickbrandao/white-wizard/internal/driver/anthropic"
	_ "github.com/patrickbrandao/white-wizard/internal/driver/azure"
	_ "github.com/patrickbrandao/white-wizard/internal/driver/openai"
	_ "github.com/patrickbrandao/white-wizard/internal/driver/opencode"
	_ "github.com/patrickbrandao/white-wizard/internal/driver/openrouter"
	"github.com/patrickbrandao/white-wizard/internal/engine"
)

// headWriter behaves like the fasthttp writer of the data plane: the first
// body byte sends the response head, and a status or a header set after it
// is lost. It notes each one (MemWriter alone would accept them and hide a
// write that comes before StreamWriter.Start).
type headWriter struct {
	*core.MemWriter
	late []string
}

func (w *headWriter) Status(code int) {
	if len(w.Body()) > 0 {
		w.late = append(w.late, "status")
		return
	}
	w.MemWriter.Status(code)
}

func (w *headWriter) Header(k, v string) {
	if len(w.Body()) > 0 {
		w.late = append(w.late, k)
		return
	}
	w.MemWriter.Header(k, v)
}

// Stream hands the stream function this writer, not the embedded one.
func (w *headWriter) Stream(fn func(core.ResponseWriter)) { fn(w) }

// slowStartCfg: the first event waits 200 ms and the closing frames 50 ms,
// both several keep-alive intervals. On the logical clock nothing sleeps,
// but the engine still splits a wait at each interval.
const slowStartCfg = `
server: {seed: 42, ping_interval: 10ms}
profiles:
  latency:
    slow: {ttft: 200ms, itl: 0ms, finish_delay: 50ms, clock: logical}
models:
  - {id: slow-1, latency: slow}
  - {id: acme/slow-1, latency: slow}
`

// TestSlowStartWritesNothingBeforeStart (audit of 2026-11-12, report 462):
// with a first event that takes longer than server.ping_interval, also on
// the logical clock, the engine sends no keep-alive before
// StreamWriter.Start: every header is written before the first body byte
// and the body begins with the provider's first event. The pause before
// the closing frames, after Start, still gets its keep-alive.
func TestSlowStartWritesNothingBeforeStart(t *testing.T) {
	const (
		chat      = `{"model":"slow-1","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		chatOR    = `{"model":"acme/slow-1","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		responses = `{"model":"slow-1","stream":true,"input":"hi"}`
		respOR    = `{"model":"acme/slow-1","stream":true,"input":"hi"}`
		messages  = `{"model":"slow-1","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`
		msgOR     = `{"model":"acme/slow-1","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`
	)
	bearer := map[string]string{"authorization": "Bearer wwz-key-01"}
	azKey := map[string]string{"api-key": "wwz-key-01"}
	anth := map[string]string{"x-api-key": "wwz-key-01", "anthropic-version": "2023-06-01"}
	oc := map[string]string{"authorization": "Bearer wwz-key-01", "x-opencode-session": "ses_1"}
	for _, tc := range []struct {
		drv, path, body string
		auth            map[string]string
		first, ping     string
		// native is how many of ping the stream has without any wait.
		native int
	}{
		{"openai", "/v1/chat/completions", chat, bearer, `data: {"id":"chatcmpl-`, ": ping\n\n", 0},
		{"openai", "/v1/responses", responses, bearer, "event: response.created\n", ": ping\n\n", 0},
		{"azure", "/openai/v1/chat/completions", chat, azKey, `data: {"id":"","object":"","created":0,"model":"","prompt_filter_results":`, ": ping\n\n", 0},
		{"azure", "/openai/v1/responses", responses, azKey, "event: response.created\n", ": ping\n\n", 0},
		{"anthropic", "/v1/messages", messages, anth, "event: message_start\n", "event: ping\n", 1},
		{"opencode", "/zen/go/v1/chat/completions", chat, oc, `data: {"id":"`, ": ping\n\n", 0},
		{"opencode", "/zen/go/v1/messages", messages, oc, "event: message_start\n", "event: ping\n", 1},
		{"opencode", "/zen/go/v1/responses", responses, oc, "event: response.created\n", ": ping\n\n", 0},
		{"openrouter", "/api/v1/chat/completions", chatOR, bearer, `data: {"id":"gen-`, ": OPENROUTER PROCESSING\n\n", 0},
		{"openrouter", "/api/v1/messages", msgOR, bearer, "event: message_start\n", "event: ping\n", 1},
		{"openrouter", "/api/v1/responses", respOR, bearer, `data: {"type":"response.created",`, ": OPENROUTER PROCESSING\n\n", 0},
	} {
		t.Run(tc.drv+tc.path, func(t *testing.T) {
			e := newEngine(t, slowStartCfg)
			drv, err := driver.New(tc.drv, nil)
			if err != nil {
				t.Fatal(err)
			}
			var kind driver.Kind
			for _, rt := range drv.Routes() {
				if rt.Path == tc.path {
					kind = rt.Kind
				}
			}
			if kind == "" {
				t.Fatalf("no route for %s", tc.path)
			}
			h := driver.MapHeaders{"x-wwz-response": "slow start ok"}
			for k, v := range tc.auth {
				h[k] = v
			}
			w := &headWriter{MemWriter: core.NewMemWriter()}
			e.Handle(context.Background(), engine.Input{Driver: drv, Kind: kind, Method: "POST", Path: tc.path, Headers: h, Body: []byte(tc.body), ClientIP: "127.0.0.1"}, w)
			body := string(w.Body())
			if w.StatusCode() != 200 {
				t.Fatalf("%d %s", w.StatusCode(), body)
			}
			if w.late != nil {
				t.Errorf("set after the first body byte: %v", w.late)
			}
			hdr := w.Headers()
			if !strings.HasPrefix(hdr["Content-Type"], "text/event-stream") || hdr["x-wwz-seed"] != "42" {
				t.Errorf("headers %v", hdr)
			}
			if !strings.HasPrefix(body, tc.first) {
				t.Errorf("body begins with %.80q, want %q", body, tc.first)
			}
			if n := strings.Count(body, tc.ping); n <= tc.native {
				t.Errorf("%d %q in the stream: no keep-alive in the pause before the closing frames\n%q", n, tc.ping, body)
			}
		})
	}
}
