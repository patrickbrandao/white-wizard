package typesafe

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
)

// TestPyScan: the messages and positions of CPython 3.13's json.loads.
func TestPyScan(t *testing.T) {
	for _, c := range []struct {
		in, msg string
		pos     int
	}{
		{`{"a":[1,-2.5e+3,0,true,false,null,"x\n\u00e9\/"],"b":{}}  `, "", 0},
		{`[]`, "", 0},
		{`1E5`, "", 0},
		{`[1.25,10.5e-2]`, "", 0},
		{``, "Expecting value", 0},
		{`  `, "Expecting value", 2},
		{`{bad`, "Expecting property name enclosed in double quotes", 1},
		{`{`, "Expecting property name enclosed in double quotes", 1},
		{`{"a"`, "Expecting ':' delimiter", 4},
		{`{"a" 1}`, "Expecting ':' delimiter", 5},
		{`{"a":}`, "Expecting value", 5},
		{`{"a":1`, "Expecting ',' delimiter", 6},
		{`{"a":1 "b":2}`, "Expecting ',' delimiter", 7},
		{`{"a":1,}`, "Illegal trailing comma before end of object", 6},
		{`{"a":1,2}`, "Expecting property name enclosed in double quotes", 7},
		{`{"a`, "Unterminated string starting at", 1},
		{`[1`, "Expecting ',' delimiter", 2},
		{`[1 2]`, "Expecting ',' delimiter", 3},
		{`[1,]`, "Illegal trailing comma before end of array", 2},
		{`[,]`, "Expecting value", 1},
		{`[`, "Expecting value", 1},
		{`{} x`, "Extra data", 3},
		{`"abc`, "Unterminated string starting at", 0},
		{`"a\`, "Unterminated string starting at", 0},
		{"\"a\tb\"", "Invalid control character at", 2},
		{`"a\x"`, `Invalid \escape: 'x'`, 2},
		{`"\u12G4"`, `Invalid \uXXXX escape`, 2},
		{`"\u12"`, `Invalid \uXXXX escape`, 2},
		{`nul`, "Expecting value", 0},
		{`tru`, "Expecting value", 0},
		{`fals`, "Expecting value", 0},
		{`-`, "Expecting value", 0},
		{`-x`, "Expecting value", 0},
		{`01`, "Extra data", 1},
		{`1.`, "Extra data", 1},
		{`1e`, "Extra data", 1},
		{`1e+`, "Extra data", 1},
		// The position counts characters, not bytes.
		{`["é" 1]`, "Expecting ',' delimiter", 5},
	} {
		got := pyScan([]byte(c.in))
		if got.msg != c.msg || got.pos != c.pos {
			t.Errorf("pyScan(%q) = %q at %d, want %q at %d", c.in, got.msg, got.pos, c.msg, c.pos)
		}
	}
	for _, in := range []string{`[NaN]`, `{"a":Infinity}`, `-Infinity`} {
		if got := pyScan([]byte(in)); got.msg != "" || !got.nonFinite {
			t.Errorf("pyScan(%q) = %+v, want accepted and non-finite", in, got)
		}
	}
	for _, open := range []string{"[", `{"a":`} {
		if got := pyScan([]byte(strings.Repeat(open, scanMaxDepth+2))); !got.deep || got.msg != "" {
			t.Errorf("deep %q: %+v", open, got)
		}
	}
	if e := syntax([]byte(strings.Repeat("[", scanMaxDepth+2))); e == nil || e.Message != nestingMessage {
		t.Errorf("syntax of a deep body: %+v", e)
	}
}

func TestJSONHelpers(t *testing.T) {
	for in, want := range map[string]byte{``: 'n', ` {}`: 'o', `[]`: 'a', `"s"`: 's', `null`: 'n', `true`: 'b', `false`: 'b', `12`: '0'} {
		if got := kindOf([]byte(in)); got != want {
			t.Errorf("kindOf(%q) = %c, want %c", in, got, want)
		}
	}
	es := entries([]byte(`{"a":1,"b":2,"a":3}`))
	if len(es) != 2 || es[0].key != "a" || string(es[0].raw) != "3" || es[1].key != "b" {
		t.Errorf("a repeated key keeps its place and its last value: %+v", es)
	}
	// What is not a whole object gives what could be read.
	if entries(nil) != nil || len(entries([]byte(`{"a":1,"b"`))) != 1 || len(entries([]byte(`{"a":1,"b":`))) != 1 || len(entries([]byte(`{"a":1,!`))) != 1 {
		t.Error("entries of a broken object")
	}
	if got := compact([]byte(`{bad`)); got != `{bad` {
		t.Errorf("compact of invalid JSON: %q", got)
	}
	if got := preview([]byte("  " + strings.Repeat("a", previewMax-1) + "éé ")); got != strings.Repeat("a", previewMax-1)+"…" {
		t.Errorf("preview cuts at a character: %q", got)
	}
	e := vErr{typ: "t", loc: []any{"body", 2}, msg: "m", input: "i", ctx: []kv{{"a", "x"}, {"n", 3}}}
	if got, want := e.json(), `{"type":"t","loc":["body",2],"msg":"m","input":"i","ctx":{"a":"x","n":3}}`; got != want {
		t.Errorf("vErr.json = %s, want %s", got, want)
	}
}

// refusal parses body and returns the 422 detail.
func refusal(t *testing.T, body string) string {
	t.Helper()
	h := driver.MapHeaders{"content-type": "application/json"}
	req, e := (&Driver{}).ParseRequest(driver.KindSystemOne, []byte(body), h)
	if e == nil || req != nil {
		t.Fatalf("accepted %s", body)
	}
	b, _ := e.Extra[extraBody].([]byte)
	if e.Status != 422 || !json.Valid(b) {
		t.Fatalf("%s: status %d body %s", body, e.Status, b)
	}
	return string(b)
}

// TestValidation: the 422 of each rule of the request schema.
func TestValidation(t *testing.T) {
	q := func(questions string) string { return `{"model":"m","state":"s","questions":` + questions + `}` }
	many := func(n int, item func(i int) string) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = item(i)
		}
		return strings.Join(parts, ",")
	}
	for _, c := range []struct{ name, body, want string }{
		{"model type", `{"model":1,"state":"s","questions":{"q":{"type":"noul"}}}`, `{"type":"string_type","loc":["body","model"],"msg":"Input should be a valid string","input":"1"}`},
		{"state type", `{"model":"m","state":7,"questions":{"q":{"type":"noul"}}}`, `{"type":"list_type","loc":["body","state","list[any]"],"msg":"Input should be a valid list","input":"7"}`},
		{"state null", `{"model":"m","state":null,"questions":{"q":{"type":"noul"}}}`, `"loc":["body","state","str"]`},
		{"questions type", q(`[]`), `{"type":"dict_type","loc":["body","questions"],"msg":"Input should be a valid dictionary","input":"[]"}`},
		{"questions empty", q(`{}`), `"msg":"Dictionary should have at least 1 item after validation, not 0","input":"{}","ctx":{"field_type":"Dictionary","min_length":1,"actual_length":0}`},
		{"question type", q(`{"q":3}`), `{"type":"model_attributes_type","loc":["body","questions","q"]`},
		{"no tag", q(`{"q":{}}`), `"msg":"Unable to extract tag using discriminator 'type'","input":"{}","ctx":{"discriminator":"'type'"}`},
		{"bad tag", q(`{"q":{"type":"essay"}}`), `"msg":"Input tag 'essay' found using 'type' does not match any of the expected tags: 'noul', 'choice', 'score', 'box'"`},
		{"tag not text", q(`{"q":{"type":5}}`), `"tag":"5"`},
		{"instructions", q(`{"q":{"type":"noul","instructions":5}}`), `"loc":["body","questions","q","noul","instructions","dict[str,any]"]`},
		{"choice missing", q(`{"q":{"type":"choice"}}`), `{"type":"missing","loc":["body","questions","q","choice","criteria"],"msg":"Field required"`},
		{"choice type", q(`{"q":{"type":"choice","criteria":[]}}`), `{"type":"dict_type","loc":["body","questions","q","choice","criteria"]`},
		{"choice empty", q(`{"q":{"type":"choice","criteria":{}}}`), `"type":"too_short","loc":["body","questions","q","choice","criteria"]`},
		{"choice long", q(`{"q":{"type":"choice","criteria":{` + many(maxChoices+1, func(i int) string {
			return `"o` + string(rune('0'+i/100)) + string(rune('0'+i/10%10)) + string(rune('0'+i%10)) + `":null`
		}) + `}}}`), `"msg":"Dictionary should have at most 255 items after validation, not 256"`},
		{"choice option", q(`{"q":{"type":"choice","criteria":{"a":1}}}`), `"loc":["body","questions","q","choice","criteria","a","str"]`},
		{"score missing", q(`{"q":{"type":"score"}}`), `"loc":["body","questions","q","score","criteria"],"msg":"Field required"`},
		{"score type", q(`{"q":{"type":"score","criteria":{}}}`), `{"type":"list_type","loc":["body","questions","q","score","criteria"]`},
		{"score empty", q(`{"q":{"type":"score","criteria":[]}}`), `"msg":"List should have at least 1 item after validation, not 0"`},
		{"score long", q(`{"q":{"type":"score","criteria":[` + many(maxLevels+1, func(int) string { return `"l"` }) + `]}}`), `"ctx":{"field_type":"List","max_length":10,"actual_length":11}`},
		{"score level", q(`{"q":{"type":"score","criteria":["a",null]}}`), `"loc":["body","questions","q","score","criteria",1,"str"]`},
		{"noul criteria type", q(`{"q":{"type":"noul","criteria":[]}}`), `{"type":"model_attributes_type","loc":["body","questions","q","noul","criteria"]`},
		{"noul criteria member", q(`{"q":{"type":"noul","criteria":{"true":1,"false":"no"}}}`), `"loc":["body","questions","q","noul","criteria","true","str"]`},
		{"assets type", `{"model":"m","state":"s","questions":{"q":{"type":"noul"}},"assets":[]}`, `{"type":"dict_type","loc":["body","assets"]`},
		{"assets empty", `{"model":"m","state":"s","questions":{"q":{"type":"noul"}},"assets":{}}`, `"type":"too_short","loc":["body","assets"]`},
		{"asset type", `{"model":"m","state":"s","questions":{"q":{"type":"noul"}},"assets":{"a":1}}`, `{"type":"model_attributes_type","loc":["body","assets","a"]`},
		{"asset fields", `{"model":"m","state":"s","questions":{"q":{"type":"noul"}},"assets":{"a":{"type":"video","format":"gif","data_base64":1,"part":2}}}`, `{"type":"literal_error","loc":["body","assets","a","type"],"msg":"Input should be 'image'","input":"\"video\"","ctx":{"expected":"'image'"}},{"type":"literal_error","loc":["body","assets","a","format"],"msg":"Input should be 'png', 'jpg' or 'jpeg'","input":"\"gif\"","ctx":{"expected":"'png', 'jpg' or 'jpeg'"}},{"type":"string_type","loc":["body","assets","a","data_base64"],"msg":"Input should be a valid string","input":"1"},{"type":"string_type","loc":["body","assets","a","part"]`},
	} {
		if got := refusal(t, c.body); !strings.Contains(got, c.want) {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
	// A valid request with everything optional present.
	ok := `{"model":"m","state":["s"],"questions":{"a":{"type":"noul","instructions":null,"criteria":{"true":"yes","false":null}},"b":{"type":"noul","criteria":null}},"assets":null}`
	if _, e := (&Driver{}).ParseRequest(driver.KindSystemOne, []byte(ok), driver.MapHeaders{"content-type": "application/json"}); e != nil {
		t.Errorf("refused %s: %+v", ok, e)
	}
	if _, e := (&Driver{}).ParseRequest(driver.KindChat, []byte(ok), driver.MapHeaders{}); e == nil || e.Kind != core.ErrNotFound {
		t.Errorf("another kind: %+v", e)
	}
}

func TestAnswers(t *testing.T) {
	if choiceConfidence([]float64{1}) != 1 || scoreConfidence([]float64{1}) != 1 {
		t.Error("a single option or level is certain")
	}
	// The documented examples (docs.typesafe.ai, confidence).
	if got := fnum(choiceConfidence([]float64{0.05, 0.92, 0.03})); got != "0.88" {
		t.Errorf("choice confidence %s, want 0.88", got)
	}
	if fnum(0) != "0.0" || fnum(1) != "1.0" || fnum(0.5) != "0.5" || fnum(0.25) != "0.25" {
		t.Error("numbers are written as Python writes floats")
	}
	// The three regions of a Noul: clear no, clear yes, unsettled.
	seen := map[string]bool{}
	for i := range 400 {
		switch v := noulValue(newRnd([]byte{byte(i), byte(i >> 8)})); {
		case v < 0 || v > 1:
			t.Fatalf("noul %v", v)
		case v < 0.3:
			seen["no"] = true
		case v > 0.7:
			seen["yes"] = true
		default:
			seen["middle"] = true
		}
	}
	if len(seen) != 3 {
		t.Errorf("noul values cover %v", seen)
	}
	// A scenario may give a whole answer.
	whole := `{"type":"noul","noul":0.123}`
	if got := answer(question{name: "q", typ: typeNoul}, nil, json.RawMessage(whole)); got != whole {
		t.Errorf("whole answer %s", got)
	}
	box := answer(question{name: "q", typ: typeBox}, nil, json.RawMessage(`{"top":"x","confidence":2}`))
	if !strings.HasSuffix(box, `"confidence":1.0}`) {
		t.Errorf("box with a clamped confidence: %s", box)
	}
}

func TestBodyEdges(t *testing.T) {
	// A body that inflates past the limit is a 413.
	var z bytes.Buffer
	zw := gzip.NewWriter(&z)
	chunk := bytes.Repeat([]byte{' '}, 1<<20)
	for range maxBodySize>>20 + 1 {
		_, _ = zw.Write(chunk)
	}
	_ = zw.Close()
	if _, e := inflate("gzip", z.Bytes()); e == nil || e.Kind != core.ErrRequestTooLarge {
		t.Errorf("inflate past the limit: %+v", e)
	}
	// Truncated streams and what is not zstd.
	if _, e := inflate("gzip", z.Bytes()[:z.Len()/2]); e == nil || e.Status != 400 {
		t.Errorf("truncated gzip: %+v", e)
	}
	if _, e := inflate("zstd", []byte("not zstd")); e == nil || e.Status != 400 {
		t.Errorf("bad zstd: %+v", e)
	}

	multi := func(ct, body string) string {
		_, _, e := readMultipart(ct, []byte(strings.ReplaceAll(body, "\n", "\r\n")))
		if e == nil {
			return ""
		}
		return e.Message
	}
	const ct = "multipart/form-data; boundary=B"
	part := func(name, data string) string {
		return "--B\nContent-Disposition: form-data; name=\"" + name + "\"\n\n" + data + "\n"
	}
	for _, c := range []struct{ ct, body, want string }{
		{"multipart/form-data", part("request", "{}") + "--B--\n", "boundary is missing"},
		{"multipart/form-data; boundary=", "", "boundary is missing"},
		{ct, "--B--\n", "first part must be named request"},
		{ct, part("request", "{}"), "malformed"},
		{ct, "--B\nContent-Disposition: form-data; name=\"request\"\n\n{}", "malformed"},
		{ct, part("other", "{}") + "--B--\n", "first part must be named request"},
		{ct, "--B\nno colon here\n\n{}\n--B--\n", "malformed"},
		{ct, part("request", "{}") + part(" ", "x") + "--B--\n", "non-empty name"},
		{ct, part("request", "{}") + part("request", "x") + "--B--\n", "reserved"},
		{ct, part("request", "{}") + part("a", "x") + part("a", "y") + "--B--\n", "more than once"},
	} {
		if got := multi(c.ct, c.body); !strings.Contains(got, c.want) {
			t.Errorf("multipart %q: %q, want %q", c.body, got, c.want)
		}
	}

	// One part cannot serve two assets.
	img := string(pngBytes(t, 300, 300))
	two := `{"model":"m","state":["a","b"],"questions":{"q":{"type":"noul"}},"assets":{"a":{"type":"image","part":"p"},"b":{"type":"image","part":"p"}}}`
	raw := "--B\r\nContent-Disposition: form-data; name=\"request\"\r\n\r\n" + two + "\r\n--B\r\nContent-Disposition: form-data; name=\"p\"\r\n\r\n" + img + "\r\n--B--\r\n"
	_, e := (&Driver{}).ParseRequest(driver.KindSystemOne, []byte(raw), driver.MapHeaders{"content-type": ct, "typesafe-danger-zone-images": "true"})
	if e == nil || !strings.Contains(e.Message, "more than one asset") {
		t.Errorf("a part used twice: %+v", e)
	}

	if e := checkImage("a", make([]byte, maxImageFile+1)); e == nil || e.Kind != core.ErrRequestTooLarge {
		t.Errorf("image over 16 MiB: %+v", e)
	}
	apng := append(pngBytes(t, 300, 300)[:33:33], "....acTL"...)
	apng = append(apng, pngBytes(t, 300, 300)[33:]...)
	if e := checkImage("a", apng); e == nil || !strings.Contains(e.Message, "animated") {
		t.Errorf("animated PNG: %+v", e)
	}
}

func TestWriters(t *testing.T) {
	d := &Driver{}
	req := &core.Request{Raw: []byte(`{"model":"m","state":"s","questions":{"q":{"type":"noul"}}}`)}

	// The stream ends once, as a body or as an error.
	w := core.NewMemWriter()
	sw := d.StreamWriter(w, req, nil)
	_ = sw.Start(&core.Response{Model: "m"})
	_ = sw.ToolCallStart(0, "id", "f")
	_ = sw.ToolArgsDelta(0, "{}")
	_ = sw.ToolCallEnd(0)
	_ = sw.Finish(core.FinishStop, core.Usage{PromptTokens: 3}, false)
	first := string(w.Body())
	_ = sw.Finish(core.FinishStop, core.Usage{PromptTokens: 9}, false)
	_ = sw.Error(&core.Error{Kind: core.ErrServerError})
	if string(w.Body()) != first || w.StatusCode() != 200 || !strings.Contains(first, `"input_tokens":3`) {
		t.Errorf("a finished stream changed: %d %s", w.StatusCode(), w.Body())
	}
	w = core.NewMemWriter()
	sw = d.StreamWriter(w, req, nil)
	_ = sw.Raw([]byte("raw"))
	if string(sw.LastFrame()) != "raw" || string(w.Body()) != "raw" {
		t.Errorf("raw frame: %q %q", sw.LastFrame(), w.Body())
	}

	// The listing: a model without configuration is skipped; the date
	// comes from a YAML date too.
	w = core.NewMemWriter()
	d.ListModels(w, req, []driver.ModelInfo{
		{},
		{Cfg: &config.ModelConfig{ID: "a", Extra: map[string]any{"release_date": time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)}}},
	})
	if got, want := string(w.Body()), `{"models":[{"name":"a","description":"`+defaultDescription+`","release_date":"2026-03-04"}]}`; got != want {
		t.Errorf("listing %s, want %s", got, want)
	}

	// Extra on a path that is not a resource, and with other headers.
	w = core.NewMemWriter()
	d.Extra(driver.KindResource, w, driver.MapHeaders{"x-wwz-path": "/nope"}, nil, driver.ExtraContext{})
	if w.StatusCode() != 404 {
		t.Errorf("Extra on an unknown path: %d", w.StatusCode())
	}
	if d.serves("/nope") || !d.serves(pathModels) || presentedKey(nil) {
		t.Error("serves or presentedKey")
	}
}
