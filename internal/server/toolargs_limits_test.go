package server

import (
	"encoding/json"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const toolArgsLimitsCfg = `
server: {auth: keys, seed: 42}
store: {kind: memory}
keys:
  - {key: wwz-key-01, label: api}
profiles:
  latency: {zero: {}}
models:
  - {id: wwz-fast, latency: zero}
`

// TestToolSchemaCannotSizeTheAnswer: a schema of a few hundred bytes that
// asks for a billion items, a hundred megabytes of text or an object that
// contains itself thirty times is answered 200 like any other, in bounded
// time and memory, as a forced tool call and as a json_schema answer
// (spec 007, ADR 0077). Nothing is refused: above the ceilings the
// arguments are best effort.
func TestToolSchemaCannotSizeTheAnswer(t *testing.T) {
	h := start(t, toolArgsLimitsCfg, nil)
	props, req := make([]string, 30), make([]string, 30)
	for i := range props {
		props[i] = `"p` + strconv.Itoa(i) + `":{"$ref":"#"}`
		req[i] = `"p` + strconv.Itoa(i) + `"`
	}
	schemas := []struct {
		name, schema string
		toolOnly     bool
	}{
		{"minItems 1e9", `{"type":"object","properties":{"list":{"type":"array","minItems":1000000000}},"required":["list"]}`, false},
		{"minLength 1e8", `{"type":"object","properties":{"text":{"type":"string","minLength":100000000}},"required":["text"]}`, false},
		{"$ref fan-out 30", `{"type":"object","properties":{` + strings.Join(props, ",") + `},"required":[` + strings.Join(req, ",") + `]}`, false},
		{"allOf of itself", `{"allOf":[` + strings.TrimSuffix(strings.Repeat(`{"$ref":"#"},`, 30), ",") + `]}`, false},
		{"arrays of arrays", strings.Repeat(`{"type":"array","minItems":1000000,"items":`, 8) + `{"type":"string","minLength":1000000}` + strings.Repeat(`}`, 8), false},
		// Each definition used to be walked once per node of the schema. As
		// a json_schema it counts whole as prompt and is above the context
		// window (a refusal of the real API), so it is sent as a tool only.
		{"28 000 definitions", `{"type":"object","$defs":{` + strings.TrimSuffix(defsList(28000), ",") + `}}`, true},
	}
	for _, sc := range schemas {
		name, schema := sc.name, sc.schema
		for _, c := range []struct {
			kind, body string
			// args finds the generated document in the answer.
			args func(body []byte) (string, bool)
		}{
			{
				"tool call",
				`{"model":"wwz-fast",` + hiMsgs + `,"tool_choice":"required","tools":[` + strictTool("w", false, schema) + `]}`,
				func(body []byte) (string, bool) {
					var out struct {
						Choices []struct {
							Message struct {
								ToolCalls []struct {
									Function struct {
										Arguments string `json:"arguments"`
									} `json:"function"`
								} `json:"tool_calls"`
							} `json:"message"`
						} `json:"choices"`
					}
					if json.Unmarshal(body, &out) != nil || len(out.Choices) != 1 || len(out.Choices[0].Message.ToolCalls) == 0 {
						return "", false
					}
					return out.Choices[0].Message.ToolCalls[0].Function.Arguments, true
				},
			},
			{
				"json_schema",
				`{"model":"wwz-fast",` + hiMsgs + `,"response_format":{"type":"json_schema","json_schema":{"name":"out","schema":` + schema + `}}}`,
				func(body []byte) (string, bool) {
					var out struct {
						Choices []struct {
							Message struct {
								Content string `json:"content"`
							} `json:"message"`
						} `json:"choices"`
					}
					if json.Unmarshal(body, &out) != nil || len(out.Choices) != 1 {
						return "", false
					}
					return out.Choices[0].Message.Content, true
				},
			},
		} {
			if sc.toolOnly && c.kind != "tool call" {
				continue
			}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			begin := time.Now()
			resp := h.do("POST", "/v1/chat/completions", oaiAuth, c.body)
			took := time.Since(begin)
			runtime.ReadMemStats(&after)
			args, ok := c.args(resp.Body())
			// The content of a json_schema answer is cut at max_tokens like
			// any other; tool arguments are always whole.
			valid := json.Valid([]byte(args)) || c.kind == "json_schema"
			if resp.StatusCode() != 200 || !ok || !valid || len(args) > 1<<20 {
				t.Errorf("%s, %s: %d, %d bytes of arguments (found: %v) in %.300s", name, c.kind, resp.StatusCode(), len(args), ok, resp.Body())
			}
			if b := after.TotalAlloc - before.TotalAlloc; b > 128<<20 || took > 5*time.Second {
				t.Errorf("%s, %s: a schema of %d bytes took %v and allocated %d bytes", name, c.kind, len(schema), took, b)
			}
		}
	}
}

// defsList is n empty definitions, comma-terminated.
func defsList(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(`"` + strconv.FormatInt(int64(i), 36) + `":{},`)
	}
	return b.String()
}
