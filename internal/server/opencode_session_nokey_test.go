package server

import (
	"strings"
	"testing"
)

// TestOpenCodeSessionWithoutKey (audit of 2026-11-15, report 504): the
// missing x-opencode-session is the gateway's first refusal (spec 006,
// "Ordem de validação"), with or without a key, whatever server.auth says;
// with the session nothing changes.
func TestOpenCodeSessionWithoutKey(t *testing.T) {
	const (
		chat    = `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`
		path    = "/inference/go/openai/v1/chat/completions"
		missing = "MissingSessionID"
	)
	models := `
models:
  - {id: deepseek-v4.1-flash, latency: fast}
drivers: [{name: opencode}]
`
	key := map[string]string{"Authorization": "Bearer wwz-key-01"}
	sess := map[string]string{"x-opencode-session": "ses_1"}
	both := map[string]string{"Authorization": "Bearer wwz-key-01", "x-opencode-session": "ses_1"}
	pub := map[string]string{"Authorization": "Bearer public"}
	for _, c := range []struct {
		name, cfg string
		h         map[string]string
		want      int
		has       string
	}{
		{"keys: neither", "server: {seed: 42}\n", nil, 400, missing},
		{"keys: key only", "server: {seed: 42}\n", key, 400, missing},
		{"keys: public only", "server: {seed: 42}\n", pub, 400, missing},
		{"keys: session only", "server: {seed: 42}\n", sess, 401, "Go requires a credential"},
		{"keys: both", "server: {seed: 42}\n", both, 200, `"chat.completion"`},
		{"none: neither", "server: {seed: 42, auth: none}\n", nil, 400, missing},
		{"none: key only", "server: {seed: 42, auth: none}\n", key, 400, missing},
		{"none: session only", "server: {seed: 42, auth: none}\n", sess, 200, `"chat.completion"`},
		{"none: both", "server: {seed: 42, auth: none}\n", both, 200, `"chat.completion"`},
	} {
		h := start(t, c.cfg+latCfg+models, nil)
		resp := h.do("POST", path, c.h, chat)
		if resp.StatusCode() != c.want || !strings.Contains(string(resp.Body()), c.has) {
			t.Errorf("%s: %d %s, want %d with %s", c.name, resp.StatusCode(), resp.Body(), c.want, c.has)
		}
	}
}
