package openrouter

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/valyala/fasthttp"
	"github.com/valyala/fasthttp/fasthttputil"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/engine"
	"github.com/patrickbrandao/white-wizard/internal/limits"
	"github.com/patrickbrandao/white-wizard/internal/metrics"
	"github.com/patrickbrandao/white-wizard/internal/scenario"
	"github.com/patrickbrandao/white-wizard/internal/server"
)

// keepAliveCfg: the first event takes 300 ms; server.ping_interval stays
// at its 15 s, so every comment before it is the gateway's own keep-alive.
const keepAliveCfg = `
server: {seed: 42}
profiles:
  latency:
    slow: {ttft: 300ms, itl: 0ms}
models:
  - {id: acme/slow-1, latency: slow}
drivers: [{name: openrouter}]
`

// chatOverServer sends one streamed chat through the real fasthttp data
// plane and returns the response headers (lower-cased names) and the body.
func chatOverServer(t *testing.T, extra map[string]string) (map[string]string, string) {
	t.Helper()
	cfg, err := config.Parse([]byte(keepAliveCfg))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := engine.New(cfg, limits.NewMemory(), scenario.NewRegistry(), engine.NewMetrics(metrics.New(1000), nil), log)
	srv, err := server.New(eng, server.Options{Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	ln := fasthttputil.NewInmemoryListener()
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	cl := &fasthttp.Client{Dial: func(string) (net.Conn, error) { return ln.Dial() }}
	req := fasthttp.AcquireRequest()
	defer fasthttp.ReleaseRequest(req)
	req.Header.SetMethod("POST")
	req.SetRequestURI("http://wwz/api/v1/chat/completions")
	req.Header.Set("Authorization", "Bearer wwz-key-01")
	req.Header.Set("x-wwz-response", "ok")
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	req.Header.SetContentType("application/json")
	req.SetBodyString(`{"model":"acme/slow-1","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	resp := &fasthttp.Response{}
	if err := cl.DoTimeout(req, resp, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode() != 200 {
		t.Fatalf("%d %s", resp.StatusCode(), resp.Body())
	}
	h := map[string]string{}
	resp.Header.VisitAll(func(k, v []byte) { h[strings.ToLower(string(k))] = string(v) })
	return h, string(resp.Body())
}

// TestKeepAliveOpensWithEveryHeader (audit of 2026-11-12, report 462): on
// the real data plane the first body byte sends the response head, so the
// PROCESSING comment that opens a slow chat stream must go out with the
// headers of a fast one: x-generation-id equal to the body's id, the
// x-wwz-* headers, Connection and X-Accel-Buffering.
func TestKeepAliveOpensWithEveryHeader(t *testing.T) {
	old := keepAliveEvery
	keepAliveEvery = 20 * time.Millisecond
	defer func() { keepAliveEvery = old }()

	fast, _ := chatOverServer(t, map[string]string{"x-wwz-delay-ms": "0"})
	slow, body := chatOverServer(t, nil)

	// The comments come first, then the provider's first chunk.
	first := strings.Index(body, "data: ")
	if first < 0 || !strings.HasPrefix(body, string(processing)) {
		t.Fatalf("slow stream begins with %.120q, want the keep-alive comment", body)
	}
	if n := strings.Count(body[:first], string(processing)); n < 2 || n*len(processing) != first {
		t.Fatalf("%d comments before the first chunk in %q", n, body[:first])
	}
	var chunk struct {
		ID string `json:"id"`
	}
	line, _, _ := strings.Cut(body[first+len("data: "):], "\n")
	if err := json.Unmarshal([]byte(line), &chunk); err != nil || !strings.HasPrefix(chunk.ID, "gen-") {
		t.Fatalf("first chunk %q: %v", line, err)
	}
	if slow["x-generation-id"] != chunk.ID {
		t.Errorf("x-generation-id %q, the body's id is %q", slow["x-generation-id"], chunk.ID)
	}
	for k, want := range map[string]string{
		"content-type": "text/event-stream", "cache-control": "no-cache", "connection": "keep-alive",
		"x-accel-buffering": "no", "x-wwz-seed": "42",
		"access-control-expose-headers": exposeHeaders, "access-control-allow-origin": allowOrigin,
	} {
		if slow[k] != want {
			t.Errorf("header %s = %q, want %q", k, slow[k], want)
		}
	}
	names := func(h map[string]string) string {
		out := make([]string, 0, len(h))
		for k := range h {
			out = append(out, k)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	if got, want := names(slow), names(fast); got != want {
		t.Errorf("slow stream headers\n got %s\nwant %s", got, want)
	}
}

// TestKeepAlivePreparedOpen: with the planned response handed over
// (core.StreamPreparer), the early open writes what Start writes, and
// Start writes it only once. A writer that refuses headers after the first
// body byte, as the data plane does, sees none.
func TestKeepAlivePreparedOpen(t *testing.T) {
	old := keepAliveEvery
	keepAliveEvery = 10 * time.Millisecond
	defer func() { keepAliveEvery = old }()
	d := newTestDriver(t)
	req := &core.Request{Endpoint: core.EndpointChat, Model: "m", Stream: true}
	resp := &core.Response{ID: "gen-1-AAAAAAAAAAAAAAAAAAAA", Model: "m", Headers: map[string]string{"x-wwz-seed": "7"}}

	w := &headWriter{MemWriter: core.NewMemWriter()}
	sw := d.StreamWriter(w, req, nil)
	p, ok := sw.(core.StreamPreparer)
	if !ok {
		t.Fatal("the chat stream writer does not take the planned response")
	}
	p.Prepare(resp)
	time.Sleep(60 * time.Millisecond)
	early := w.Headers()
	if !strings.HasPrefix(string(w.Body()), string(processing)) {
		t.Fatalf("no keep-alive while waiting: %q", w.Body())
	}
	for k, want := range map[string]string{
		"Content-Type": "text/event-stream", "Cache-Control": "no-cache", "Connection": "keep-alive",
		"X-Accel-Buffering": "no", "x-generation-id": resp.ID, "x-wwz-seed": "7",
		"Access-Control-Expose-Headers": exposeHeaders, "Access-Control-Allow-Origin": allowOrigin,
	} {
		if early[k] != want {
			t.Errorf("early open: header %s = %q, want %q", k, early[k], want)
		}
	}
	if err := sw.Start(resp); err != nil {
		t.Fatal(err)
	}
	if err := sw.Close(); err != nil {
		t.Fatal(err)
	}
	if w.late != nil {
		t.Errorf("headers written after the first body byte: %v", w.late)
	}
	if got := w.Headers(); len(got) != len(early) {
		t.Errorf("Start changed the headers: %v, were %v", got, early)
	}
}

// headWriter is a MemWriter that notes the status and the headers set after
// the first body byte, which a real transport has already sent.
type headWriter struct {
	*core.MemWriter
	late []string
}

func (w *headWriter) Status(code int) {
	if len(w.Body()) > 0 {
		w.late = append(w.late, "status")
	}
	w.MemWriter.Status(code)
}

func (w *headWriter) Header(k, v string) {
	if len(w.Body()) > 0 {
		w.late = append(w.late, k)
	}
	w.MemWriter.Header(k, v)
}
