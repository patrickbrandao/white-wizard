package gemini

import (
	"encoding/json"
	"strings"
	"testing"
)

// Gemini's Schema names its types in upper case and proto JSON writes its
// int64 fields as strings; the Google SDKs send both (spec 007, "Tool
// calls"; spec 006, 16.5). The arguments of a call and the JSON of a
// responseSchema follow the schema in that form as in JSON Schema's.

// upperTools declares one function the way the SDKs do.
const upperTools = `"tools": [{"functionDeclarations": [{"name": "get_weather", "description": "Weather of a city", "parameters": {
  "type": "OBJECT",
  "properties": {
    "city": {"type": "STRING"},
    "days": {"type": "INTEGER", "format": "int32", "minimum": 1, "maximum": 7},
    "celsius": {"type": "BOOLEAN"},
    "radius": {"type": "NUMBER", "format": "double"},
    "tags": {"type": "ARRAY", "items": {"type": "STRING"}, "minItems": "2", "maxItems": "3"},
    "note": {"type": "STRING", "nullable": true}
  },
  "required": ["city", "days", "celsius", "radius", "tags", "note"]}}]}],
  "toolConfig": {"functionCallingConfig": {"mode": "ANY"}}`

// checkUpperArgs fails unless args has every required property of
// upperTools with a value of its type.
func checkUpperArgs(t *testing.T, where string, raw json.RawMessage) {
	t.Helper()
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		t.Fatalf("%s: args %s: %v", where, raw, err)
	}
	if s, ok := args["city"].(string); !ok || s == "" {
		t.Errorf("%s: city is %#v in %s", where, args["city"], raw)
	}
	if n, ok := args["days"].(float64); !ok || n != float64(int64(n)) || n < 1 || n > 7 {
		t.Errorf("%s: days is %#v in %s", where, args["days"], raw)
	}
	if _, ok := args["celsius"].(bool); !ok {
		t.Errorf("%s: celsius is %#v in %s", where, args["celsius"], raw)
	}
	if _, ok := args["radius"].(float64); !ok {
		t.Errorf("%s: radius is %#v in %s", where, args["radius"], raw)
	}
	tags, ok := args["tags"].([]any)
	if !ok || len(tags) < 2 || len(tags) > 3 {
		t.Errorf("%s: tags is %#v in %s", where, args["tags"], raw)
	}
	for _, tag := range tags {
		if s, ok := tag.(string); !ok || s == "" {
			t.Errorf("%s: a tag is %#v in %s", where, tag, raw)
		}
	}
	if s, ok := args["note"].(string); !ok || s == "" {
		t.Errorf("%s: note is %#v in %s", where, args["note"], raw)
	}
}

// TestUpperCaseSchemaToolCall: with mode ANY the call carries arguments that
// follow the upper-case schema, whole, in an SSE stream and in a JSON-array
// stream.
func TestUpperCaseSchemaToolCall(t *testing.T) {
	base := startWWZ(t, testConfig)
	h := map[string]string{"x-goog-api-key": "<key>"}
	body := `{"contents": [{"role": "user", "parts": [{"text": "Weather in Lisbon?"}]}], ` + upperTools + `}`
	for _, c := range []struct{ name, path string }{
		{"whole", "/v1beta/models/gemini-2.5-flash:generateContent"},
		{"sse", "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse"},
		{"array", "/v1beta/models/gemini-2.5-flash:streamGenerateContent"},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, _, got := call(t, base, "POST", c.path, h, body)
			if status != 200 {
				t.Fatalf("%d %s", status, got)
			}
			chunks := []realResp{{}}
			if c.name == "whole" {
				if err := json.Unmarshal([]byte(got), &chunks[0]); err != nil {
					t.Fatalf("%v: %s", err, got)
				}
			} else {
				chunks = splitStream(t, got)
			}
			calls := 0
			for _, chunk := range chunks {
				for _, cand := range chunk.Candidates {
					for _, p := range cand.Content.Parts {
						if p.FunctionCall == nil {
							continue
						}
						calls++
						if p.FunctionCall.Name != "get_weather" {
							t.Errorf("call of %q", p.FunctionCall.Name)
						}
						checkUpperArgs(t, c.name, p.FunctionCall.Args)
					}
				}
			}
			if calls == 0 {
				t.Fatalf("no functionCall with mode ANY: %s", got)
			}
		})
	}
}

// TestUpperCaseResponseSchema: responseMimeType application/json with an
// upper-case responseSchema answers the object the schema describes, whole
// and in a stream.
func TestUpperCaseResponseSchema(t *testing.T) {
	base := startWWZ(t, testConfig)
	h := map[string]string{"x-goog-api-key": "<key>"}
	body := `{"contents": [{"role": "user", "parts": [{"text": "A recipe."}]}], "generationConfig": {"responseMimeType": "application/json", "responseSchema": {
  "type": "OBJECT",
  "properties": {
    "name": {"type": "STRING"},
    "minutes": {"type": "INTEGER"},
    "vegan": {"type": "BOOLEAN"},
    "steps": {"type": "ARRAY", "items": {"type": "OBJECT", "properties": {"text": {"type": "STRING"}}, "required": ["text"]}, "minItems": "1", "maxItems": "2"}
  },
  "required": ["name", "minutes", "vegan", "steps"],
  "propertyOrdering": ["name", "minutes", "vegan", "steps"]}}}`
	for _, c := range []struct{ name, path string }{
		{"whole", "/v1beta/models/gemini-2.5-flash:generateContent"},
		{"sse", "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse"},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, _, got := call(t, base, "POST", c.path, h, body)
			if status != 200 {
				t.Fatalf("%d %s", status, got)
			}
			chunks := []realResp{{}}
			if c.name == "whole" {
				if err := json.Unmarshal([]byte(got), &chunks[0]); err != nil {
					t.Fatalf("%v: %s", err, got)
				}
			} else {
				chunks = splitStream(t, got)
			}
			var text strings.Builder
			for _, chunk := range chunks {
				for _, cand := range chunk.Candidates {
					for _, p := range cand.Content.Parts {
						if p.Text != nil && !p.Thought {
							text.WriteString(*p.Text)
						}
					}
				}
			}
			var doc map[string]any
			if err := json.Unmarshal([]byte(text.String()), &doc); err != nil {
				t.Fatalf("the text is not a JSON object: %q (%v)", text.String(), err)
			}
			if s, ok := doc["name"].(string); !ok || s == "" {
				t.Errorf("name is %#v in %s", doc["name"], text.String())
			}
			if n, ok := doc["minutes"].(float64); !ok || n != float64(int64(n)) {
				t.Errorf("minutes is %#v in %s", doc["minutes"], text.String())
			}
			if _, ok := doc["vegan"].(bool); !ok {
				t.Errorf("vegan is %#v in %s", doc["vegan"], text.String())
			}
			steps, ok := doc["steps"].([]any)
			if !ok || len(steps) < 1 || len(steps) > 2 {
				t.Fatalf("steps is %#v in %s", doc["steps"], text.String())
			}
			for _, step := range steps {
				if m, ok := step.(map[string]any); !ok || m["text"] == nil || m["text"] == "" {
					t.Errorf("a step is %#v in %s", step, text.String())
				}
			}
		})
	}
}
