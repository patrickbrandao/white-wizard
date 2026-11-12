package server

import (
	"sort"
	"strings"
	"testing"

	"github.com/valyala/fasthttp"

	_ "github.com/patrickbrandao/white-wizard/internal/driver/azure"
)

// slowStartCfg mounts the five drivers whose stream writers ping. The
// models wait 150 ms for the first event and 100 ms before the closing
// frames, both several times the keep-alive interval; x-wwz-delay-ms: 0
// turns the same request into a stream without waits.
const slowStartCfg = `
server: {seed: 42, ping_interval: 20ms}
profiles:
  latency:
    slow: {ttft: 150ms, itl: 0ms, finish_delay: 100ms}
models:
  - {id: slow-1, latency: slow}
  - {id: acme/slow-1, latency: slow}
drivers:
  - {name: openai, prefix: /openai}
  - {name: azure, prefix: /azure}
  - {name: anthropic, prefix: /anthropic}
  - {name: opencode, prefix: /opencode}
  - {name: openrouter, prefix: /openrouter}
`

// perRequest reports a header whose value differs between two requests
// that are otherwise equal (ids, clocks, measured times, the state of the
// rate-limit windows): the slow stream must carry it, with whatever value.
func perRequest(name string) bool {
	switch name {
	case "date", "x-request-id", "request-id", "x-generation-id", "x-opencode-log-id", "apim-request-id", "openai-processing-ms":
		return true
	}
	return strings.Contains(name, "ratelimit") && (strings.Contains(name, "remaining") || strings.Contains(name, "reset"))
}

// responseHeaders returns the response headers by lower-cased name.
func responseHeaders(resp *fasthttp.Response) map[string]string {
	out := map[string]string{}
	resp.Header.VisitAll(func(k, v []byte) { out[strings.ToLower(string(k))] = string(v) })
	return out
}

func headerNames(h map[string]string) []string {
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// TestSlowStartKeepsStreamHeaders (audit of 2026-11-12, report 462): a
// stream whose first event takes longer than server.ping_interval reaches
// the client with the headers of the same stream without the wait, and its
// body begins with the provider's first event. On the fasthttp writer the
// first body byte freezes the response head, so a keep-alive written before
// StreamWriter.Start would send the stream without Content-Type, without
// the provider's headers and without the x-wwz-* ones. One case per stream
// writer that pings.
func TestSlowStartKeepsStreamHeaders(t *testing.T) {
	h := start(t, slowStartCfg, nil)
	const (
		chat      = `{"model":"slow-1","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		chatOR    = `{"model":"acme/slow-1","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		responses = `{"model":"slow-1","stream":true,"input":"hi"}`
		respOR    = `{"model":"acme/slow-1","stream":true,"input":"hi"}`
		messages  = `{"model":"slow-1","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`
		msgOR     = `{"model":"acme/slow-1","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`
	)
	bearer := map[string]string{"Authorization": "Bearer wwz-key-01"}
	oc := map[string]string{"Authorization": "Bearer wwz-key-01", "x-opencode-session": "ses_1"}
	for _, tc := range []struct {
		name, path, body string
		auth             map[string]string
		// first is how the body of the stream begins: the provider's first
		// event, never a keep-alive.
		first string
		// ping is the keep-alive of the pauses after the first event.
		ping string
	}{
		{"openai chat", "/openai/v1/chat/completions", chat, bearer, `data: {"id":"chatcmpl-`, ": ping\n\n"},
		{"azure chat", "/azure/openai/deployments/slow-1/chat/completions?api-version=2024-10-21", chat, map[string]string{"api-key": "wwz-key-01"}, `data: {"id":"","object":"","created":0,"model":"","prompt_filter_results":`, ": ping\n\n"},
		{"openai responses", "/openai/v1/responses", responses, bearer, "event: response.created\n", ": ping\n\n"},
		{"azure responses", "/azure/openai/v1/responses", responses, map[string]string{"api-key": "wwz-key-01"}, "event: response.created\n", ": ping\n\n"},
		{"anthropic messages", "/anthropic/v1/messages", messages, anthAuth, "event: message_start\n", "event: ping\n"},
		{"opencode chat", "/opencode/zen/go/v1/chat/completions", chat, oc, `data: {"id":"`, ": ping\n\n"},
		{"opencode messages", "/opencode/zen/go/v1/messages", messages, oc, "event: message_start\n", "event: ping\n"},
		{"opencode responses", "/opencode/zen/go/v1/responses", responses, oc, "event: response.created\n", ": ping\n\n"},
		{"openrouter chat", "/openrouter/api/v1/chat/completions", chatOR, bearer, `data: {"id":"gen-`, ": OPENROUTER PROCESSING\n\n"},
		{"openrouter messages", "/openrouter/api/v1/messages", msgOR, bearer, "event: message_start\n", "event: ping\n"},
		{"openrouter responses", "/openrouter/api/v1/responses", respOR, bearer, `data: {"type":"response.created",`, ": OPENROUTER PROCESSING\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(extra map[string]string) (map[string]string, string) {
				hdr := map[string]string{"x-wwz-response": "slow start ok"}
				for k, v := range tc.auth {
					hdr[k] = v
				}
				for k, v := range extra {
					hdr[k] = v
				}
				resp := h.do("POST", tc.path, hdr, tc.body)
				if resp.StatusCode() != 200 {
					t.Fatalf("%v: %d %s", extra, resp.StatusCode(), resp.Body())
				}
				return responseHeaders(resp), string(resp.Body())
			}
			fast, fastBody := run(map[string]string{"x-wwz-delay-ms": "0"})
			slow, slowBody := run(nil)

			if !strings.HasPrefix(fast["content-type"], "text/event-stream") {
				t.Fatalf("fast stream: Content-Type %q, headers %v", fast["content-type"], fast)
			}
			if !strings.HasPrefix(fastBody, tc.first) {
				t.Fatalf("fast stream begins with %.80q, want %q", fastBody, tc.first)
			}
			if got, want := headerNames(slow), headerNames(fast); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("slow stream headers\n got %v\nwant %v", got, want)
			}
			for k, v := range fast {
				if perRequest(k) {
					if slow[k] == "" {
						t.Errorf("slow stream: header %s missing", k)
					}
					continue
				}
				if slow[k] != v {
					t.Errorf("slow stream: header %s = %q, want %q", k, slow[k], v)
				}
			}
			for _, k := range []string{"x-wwz-seed"} {
				if slow[k] == "" {
					t.Errorf("slow stream: header %s missing (headers %v)", k, slow)
				}
			}
			// No body byte before the provider's first event.
			if !strings.HasPrefix(slowBody, tc.first) {
				t.Errorf("slow stream begins with %.80q, want %q", slowBody, tc.first)
			}
			// After the first event a long pause still gets its keep-alive
			// (the Messages stream has one ping of its own, wait or not).
			if n, base := strings.Count(slowBody, tc.ping), strings.Count(fastBody, tc.ping); n <= base {
				t.Errorf("slow stream has %d %q, the fast one %d: no keep-alive in the pause before the closing frames\n%q", n, tc.ping, base, slowBody)
			}
		})
	}
	// The wait the client asks for (x-wwz-delay-ms above the interval, as a
	// router's TTFT-timeout test sends) is no different.
	t.Run("x-wwz-delay-ms", func(t *testing.T) {
		resp := h.do("POST", "/openai/v1/chat/completions",
			map[string]string{"Authorization": "Bearer wwz-key-01", "x-wwz-delay-ms": "100", "x-wwz-response": "ok"}, chat)
		hdr, body := responseHeaders(resp), string(resp.Body())
		if resp.StatusCode() != 200 || !strings.HasPrefix(hdr["content-type"], "text/event-stream") || hdr["x-request-id"] == "" || hdr["x-wwz-seed"] == "" {
			t.Errorf("%d, headers %v", resp.StatusCode(), hdr)
		}
		if !strings.HasPrefix(body, `data: {"id":"chatcmpl-`) || !strings.Contains(body, ": ping\n\n") {
			t.Errorf("body %q", body)
		}
	})
}
