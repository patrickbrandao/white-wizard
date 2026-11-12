package server

import (
	"encoding/json"
	"strings"
	"testing"

	_ "github.com/patrickbrandao/white-wizard/internal/driver/gemini"
)

// OpenCode's Gemini route takes the Schema of the Gemini API: types in upper
// case and int64 fields as strings (spec 007, "Tool calls"). The arguments
// of the call follow it, whole and in a stream.
func TestOpenCodeGoogleUpperCaseSchema(t *testing.T) {
	h := start(t, fastCfg+`
models:
  - {id: deepseek-v4.1-flash, protocols: [openai], drivers: [opencode], latency: fast}
drivers:
  - {name: opencode}
`, nil)
	oc := map[string]string{"Authorization": "Bearer wwz-key-01", "x-opencode-session": "ses_1"}
	const body = `{"contents":[{"role":"user","parts":[{"text":"Weather in Lisbon?"}]}],
"tools":[{"functionDeclarations":[{"name":"get_weather","parameters":{"type":"OBJECT","properties":{
  "city":{"type":"STRING"},"days":{"type":"INTEGER"},"tags":{"type":"ARRAY","items":{"type":"STRING"},"minItems":"2","maxItems":"2"}},
  "required":["city","days","tags"]}}]}],
"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}}`
	type answer struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					FunctionCall *struct {
						Name string         `json:"name"`
						Args map[string]any `json:"args"`
					} `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	for _, method := range []string{"generateContent", "streamGenerateContent?alt=sse"} {
		resp := h.do("POST", "/inference/go/google/v1beta/models/deepseek-v4.1-flash:"+method, oc, body)
		if resp.StatusCode() != 200 {
			t.Fatalf("%s: %d %s", method, resp.StatusCode(), resp.Body())
		}
		docs := []string{string(resp.Body())}
		if method != "generateContent" {
			docs = docs[:0]
			for _, line := range strings.Split(string(resp.Body()), "\n") {
				if data, ok := strings.CutPrefix(strings.TrimSpace(line), "data: "); ok {
					docs = append(docs, data)
				}
			}
		}
		calls := 0
		for _, doc := range docs {
			var a answer
			if err := json.Unmarshal([]byte(doc), &a); err != nil {
				t.Fatalf("%s: %v: %s", method, err, doc)
			}
			for _, c := range a.Candidates {
				for _, p := range c.Content.Parts {
					if p.FunctionCall == nil {
						continue
					}
					calls++
					args := p.FunctionCall.Args
					city, _ := args["city"].(string)
					days, isNumber := args["days"].(float64)
					tags, _ := args["tags"].([]any)
					if p.FunctionCall.Name != "get_weather" || city == "" || !isNumber || days != float64(int64(days)) || len(tags) != 2 {
						t.Errorf("%s: call %s with args %v", method, p.FunctionCall.Name, args)
					}
				}
			}
		}
		if calls == 0 {
			t.Errorf("%s: no functionCall with mode ANY: %s", method, resp.Body())
		}
	}
}
