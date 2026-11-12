package server

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

// strictDepthCfg: keys are required, so a wrong one is refused.
const strictDepthCfg = `
server: {auth: keys, seed: 42}
store: {kind: memory}
keys:
  - {key: wwz-key-01, label: api}
profiles:
  latency: {zero: {}}
  generation:
    text: {mode: lorem, output_tokens: {dist: fixed, value: 4}}
models:
  - {id: wwz-fast, latency: zero, generation: text}
`

// TestStrictSchemasDepth: the strict conference follows a schema 32 levels
// below its root and no further (spec 004, ADR 0077), and a schema nested as
// deep as JSON allows is not copied level by level, with a wrong key (the
// body is validated before the key is looked at) or a good one (the tools
// are parsed again to count their tokens).
func TestStrictSchemasDepth(t *testing.T) {
	h := start(t, strictDepthCfg, nil)
	const leaf = `{"type":"object"}`
	nest := func(n int) string { return strings.Repeat(`{"items":`, n) + leaf + strings.Repeat(`}`, n) }
	chat := func(schema string) string {
		return `{"model":"wwz-fast",` + hiMsgs + `,"tools":[` + strictTool("w", true, schema) + `]}`
	}
	responses := func(schema string) string {
		return `{"model":"wwz-fast","input":"hi","tools":[{"type":"function","name":"w","strict":true,"parameters":` + schema + `}]}`
	}
	routes := []struct {
		path  string
		body  func(string) string
		param string
	}{
		{"/v1/chat/completions", chat, "tools[0].function.parameters"},
		{"/v1/responses", responses, "tools[0].parameters"},
	}
	for _, r := range routes {
		resp := h.do("POST", r.path, oaiAuth, r.body(nest(32)))
		var out oaiEnvelope
		want := "Invalid schema for function 'w': In context=(" + strings.Repeat("'items', ", 31) + "'items'), " + apMsg
		if resp.StatusCode() != 400 || json.Unmarshal(resp.Body(), &out) != nil || out.Error.Message != want || str(out.Error.Param) != r.param {
			t.Errorf("%s, 32 levels: %d %s", r.path, resp.StatusCode(), resp.Body())
		}
		if resp := h.do("POST", r.path, oaiAuth, r.body(nest(33))); resp.StatusCode() != 200 {
			t.Errorf("%s, 33 levels: %d %s", r.path, resp.StatusCode(), resp.Body())
		}
	}
	// 9 990 levels of items: about 100 kB that the old walk turned into
	// more than 1 GiB, copying the rest of the schema at every level, before
	// the key was looked at; with a good key the count of the tool tokens
	// did the same. (Responses echoes the tools indented in its body, a cost
	// of its own: the good key is measured on Chat Completions only.)
	deep := nest(9990)
	wide := `{"properties":{"` + strings.Repeat("k", 512<<10) + `":{"anyOf":[` +
		strings.Repeat(`{"type":"object","additionalProperties":false},`, 11_154) + `{"type":"object","additionalProperties":false}]}}}`
	wrongKey := map[string]string{"Authorization": "Bearer wwz-key-wrong"}
	for _, c := range []struct {
		name, path string
		body       string
		headers    map[string]string
		status     int
		limit      uint64 // bytes allocated while the request is served
	}{
		{"chat, wrong key", "/v1/chat/completions", chat(deep), wrongKey, 401, 16 << 20},
		{"chat, no key", "/v1/chat/completions", chat(deep), nil, 401, 16 << 20},
		{"responses, wrong key", "/v1/responses", responses(deep), wrongKey, 401, 16 << 20},
		{"responses, no key", "/v1/responses", responses(deep), nil, 401, 16 << 20},
		{"chat, good key", "/v1/chat/completions", chat(deep), oaiAuth, 200, 128 << 20},
		// A long key above many alternatives (1 MiB): the old walk wrote the
		// path, key included, for every one of them (22 GiB).
		{"responses, wrong key, long key", "/v1/responses", responses(wide), wrongKey, 401, 64 << 20},
		{"chat, wrong key, long key", "/v1/chat/completions", chat(wide), wrongKey, 401, 64 << 20},
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		resp := h.do("POST", c.path, c.headers, c.body)
		runtime.ReadMemStats(&after)
		if resp.StatusCode() != c.status {
			t.Errorf("%s: %d %.300s", c.name, resp.StatusCode(), resp.Body())
		}
		if b := after.TotalAlloc - before.TotalAlloc; b > c.limit {
			t.Errorf("%s: a body of %d bytes allocated %d bytes", c.name, len(c.body), b)
		}
	}
}
