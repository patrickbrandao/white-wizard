package server

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestCountTokensWithThinkingEnabled: count_tokens has no max_tokens, so
// thinking.budget_tokens has nothing to be compared with there: a body
// with thinking enabled is counted (200 with input_tokens) whatever the
// budget from 1024 up. The floor of 1024 stays, max_tokens stays refused
// on the route, and /v1/messages still wants max_tokens above the budget.
func TestCountTokensWithThinkingEnabled(t *testing.T) {
	h := start(t, fastCfg, nil)
	const count, messages = "/v1/messages/count_tokens", "/v1/messages"
	inputTokens := func(body string) int {
		t.Helper()
		resp := h.do("POST", count, anthAuth, body)
		var out struct {
			InputTokens int `json:"input_tokens"`
		}
		if err := json.Unmarshal(resp.Body(), &out); err != nil || resp.StatusCode() != 200 || out.InputTokens <= 0 {
			t.Fatalf("%s: %d %s", body, resp.StatusCode(), resp.Body())
		}
		return out.InputTokens
	}
	plain := inputTokens(`{"model":"wwz-fast",` + hiMsgs + `}`)
	for _, thinking := range []string{
		`{"type":"enabled","budget_tokens":1024}`,
		`{"type":"enabled","budget_tokens":16000}`,
		`{"type":"enabled","budget_tokens":1000000}`,
		`{"type":"adaptive"}`,
		`{"type":"disabled"}`,
	} {
		if n := inputTokens(`{"model":"wwz-fast","thinking":` + thinking + `,` + hiMsgs + `}`); n != plain {
			t.Errorf("thinking %s: input_tokens %d, without thinking %d", thinking, n, plain)
		}
	}
	refused := []struct{ path, body, msg string }{
		{count, `{"model":"wwz-fast","thinking":{"type":"enabled","budget_tokens":1023},` + hiMsgs + `}`, "thinking.budget_tokens: Input should be greater than or equal to 1024"},
		{count, `{"model":"wwz-fast","thinking":{"type":"enabled","budget_tokens":1024},"max_tokens":2048,` + hiMsgs + `}`, "max_tokens: Extra inputs are not permitted"},
		{messages, `{"model":"wwz-fast","max_tokens":1024,"thinking":{"type":"enabled","budget_tokens":1024},` + hiMsgs + `}`, "max_tokens must be greater than thinking.budget_tokens"},
		{messages, `{"model":"wwz-fast","max_tokens":1,"thinking":{"type":"enabled","budget_tokens":2000},` + hiMsgs + `}`, "max_tokens must be greater than thinking.budget_tokens"},
		{messages, `{"model":"wwz-fast","max_tokens":4096,"thinking":{"type":"enabled","budget_tokens":1023},` + hiMsgs + `}`, "thinking.budget_tokens: Input should be greater than or equal to 1024"},
	}
	for _, c := range refused {
		resp := h.do("POST", c.path, anthAuth, c.body)
		var env struct {
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(resp.Body(), &env); err != nil || resp.StatusCode() != 400 || env.Error.Type != "invalid_request_error" || env.Error.Message != c.msg {
			t.Errorf("%s %s: %d %s, want 400 %q", c.path, c.body, resp.StatusCode(), resp.Body(), c.msg)
		}
	}
	if resp := h.do("POST", messages, anthAuth, `{"model":"wwz-fast","max_tokens":2048,"thinking":{"type":"enabled","budget_tokens":1024},`+hiMsgs+`}`); resp.StatusCode() != 200 {
		t.Errorf("messages with max_tokens above the budget: %d %s", resp.StatusCode(), resp.Body())
	}
}

// TestOpenRouterMessagesThinkingWithoutMaxTokens: OpenRouter's Messages
// route accepts a body without max_tokens, and then an enabled thinking
// has no max_tokens to be under: the request is answered. With max_tokens
// from the client the comparison stays.
func TestOpenRouterMessagesThinkingWithoutMaxTokens(t *testing.T) {
	h := start(t, fastCfg+`
models:
  - {id: acme/think-1, latency: fast}
drivers:
  - {name: openrouter, prefix: /openrouter}
`, nil)
	const path = "/openrouter/api/v1/messages"
	const thinking = `"thinking":{"type":"enabled","budget_tokens":2000},` + hiMsgs
	resp := h.do("POST", path, oaiAuth, `{"model":"acme/think-1",`+thinking+`}`)
	var msg struct {
		Type       string `json:"type"`
		StopReason string `json:"stop_reason"`
	}
	if err := json.Unmarshal(resp.Body(), &msg); err != nil || resp.StatusCode() != 200 || msg.Type != "message" || msg.StopReason == "" {
		t.Errorf("without max_tokens: %d %s", resp.StatusCode(), resp.Body())
	}
	resp = h.do("POST", path, oaiAuth, `{"model":"acme/think-1","max_tokens":2000,`+thinking+`}`)
	if resp.StatusCode() != 400 || !strings.Contains(string(resp.Body()), "max_tokens must be greater than thinking.budget_tokens") {
		t.Errorf("with max_tokens equal to the budget: %d %s", resp.StatusCode(), resp.Body())
	}
}
