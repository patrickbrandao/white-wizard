package typesafe

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"regexp"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/engine"
	"github.com/patrickbrandao/white-wizard/internal/limits"
	"github.com/patrickbrandao/white-wizard/internal/metrics"
	"github.com/patrickbrandao/white-wizard/internal/scenario"
	"github.com/patrickbrandao/white-wizard/internal/server"
)

// e2eConfig mounts typesafe at /typesafe and at the root, with Jev behind
// its two aliases and a model of another dialect that must stay out.
const e2eConfig = `
server: {listen: "127.0.0.1:0", auth: keys, seed: 7, max_request_body_mb: 32}
store: {kind: memory}
logging: {level: error}
drivers:
  - {name: typesafe, prefix: /typesafe}
  - {name: typesafe}
keys:
  - {key: ts-key}
  - {key: ts-rl, limits: {rpm: 1}}
profiles:
  latency: {zero: {}}
  generation:
    text: {mode: lorem, output_tokens: {dist: fixed, value: 12}}
models:
  - id: jev-1.14.0
    aliases: [jev-latest, jev-preview]
    protocols: [typesafe]
    context_window: 64000
    latency: zero
    generation: text
    extra: {description: "Jev 1.14", release_date: "2026-10-14"}
  - id: gpt-x
    protocols: [openai]
    latency: zero
    generation: text
`

func startWWZ(t *testing.T, cfg string) string {
	t.Helper()
	c, err := config.Parse([]byte(cfg))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := engine.NewMetrics(metrics.New(c.Metrics.MaxSeries), c.Metrics.Buckets)
	eng := engine.New(c, limits.NewMemory(), scenario.NewRegistry(), m, log)
	srv, err := server.New(eng, server.Options{Logger: log})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Shutdown(t.Context()) })
	return "http://" + ln.Addr().String()
}

type reply struct {
	status int
	header http.Header
	body   string
}

func (r reply) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(r.body), &m); err != nil {
		t.Fatalf("body %q: %v", r.body, err)
	}
	return m
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func do(t *testing.T, method, url string, hdr map[string]string, body []byte) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return reply{res.StatusCode, res.Header, string(b)}
}

func key(k string, more ...string) map[string]string {
	h := map[string]string{"authorization": "Bearer " + k, "content-type": "application/json"}
	for i := 0; i+1 < len(more); i += 2 {
		h[more[i]] = more[i+1]
	}
	return h
}

// reRequestID is "req_" and a UUID version 7 without dashes.
var reRequestID = regexp.MustCompile(`^req_[0-9a-f]{12}7[0-9a-f]{3}[89ab][0-9a-f]{15}$`)

func wantReply(t *testing.T, r reply, status int, body string) {
	t.Helper()
	if r.status != status || r.body != body {
		t.Errorf("got %d %s\nwant %d %s", r.status, r.body, status, body)
	}
	if id := r.header.Get("x-typesafe-request-id"); !reRequestID.MatchString(id) {
		t.Errorf("x-typesafe-request-id %q", id)
	}
	if ct := r.header.Get("content-type"); body != "" && ct != "application/json" {
		t.Errorf("content-type %q", ct)
	}
}

const mixed = `{"model":"jev-latest","state":"I was charged twice for my subscription this month. Please refund the extra charge.","questions":{
 "billing":{"type":"noul","instructions":"Is this message about billing?"},
 "tone":{"type":"choice","instructions":"What is the tone of this message?","criteria":{"angry":"An upset or hostile message","calm":"A neutral or polite message","excited":"An enthusiastic or eager message"}},
 "urgency":{"type":"score","instructions":"How urgent is this message?","criteria":["Can wait","Needs attention this week","Needs attention today"]}}}`

// The answers of the real API to requests that need no key, byte for byte
// (observed on 2026-12-12).
func TestObservedWithoutKey(t *testing.T) {
	base := startWWZ(t, e2eConfig)
	const (
		noKey  = `{"detail":{"error_type":"authentication_error","message":"Must supply an API key! Check your request and try again."}}`
		badKey = `{"detail":{"error_type":"authentication_error","message":"Cannot authenticate with the server. Please check your API key and try again."}}`
		badJS  = `{"detail":[{"type":"json_invalid","loc":["body",1],"msg":"JSON decode error","input":"{}","ctx":{"error":"Expecting property name enclosed in double quotes"}}]}`
	)
	js := map[string]string{"content-type": "application/json"}
	for _, prefix := range []string{"", "/typesafe"} {
		u := base + prefix
		wantReply(t, do(t, "GET", u+"/v1/models", nil, nil), 403, noKey)
		wantReply(t, do(t, "GET", u+"/v1/models", map[string]string{"authorization": "Bearer sk-invalid"}, nil), 401, badKey)
		wantReply(t, do(t, "GET", u+"/v1/models", map[string]string{"authorization": "Basic abc"}, nil), 403, noKey)
		wantReply(t, do(t, "GET", u+"/v1/models", map[string]string{"authorization": "Bearer "}, nil), 403, noKey)
		wantReply(t, do(t, "GET", u+"/v1/models", map[string]string{"authorization": "bearer sk-invalid"}, nil), 401, badKey)
		wantReply(t, do(t, "GET", u+"/v1/models", map[string]string{"x-api-key": "ts-key"}, nil), 403, noKey)
		wantReply(t, do(t, "POST", u+"/v1/systemone", js, []byte(`{}`)), 403, noKey)
		wantReply(t, do(t, "POST", u+"/v1/systemone", key("sk-invalid"), []byte(`{}`)), 401, badKey)
		// The JSON syntax comes before the key, missing or invalid.
		wantReply(t, do(t, "POST", u+"/v1/systemone", js, []byte(`{bad`)), 422, badJS)
		wantReply(t, do(t, "POST", u+"/v1/systemone", key("sk-invalid"), []byte(`{bad`)), 422, badJS)
		// What Python's json accepts waits for the key.
		for _, body := range []string{``, `[]`, `{"a":NaN}`, `{"a":1e400}`, "\xef\xbb\xbf{}", "{\"a\":\"\xff\"}", `{"a":1,"a":2}`} {
			wantReply(t, do(t, "POST", u+"/v1/systemone", key("sk-invalid"), []byte(body)), 401, badKey)
		}
		wantReply(t, do(t, "POST", u+"/v1/systemone", key("sk-invalid", "content-type", "text/plain"), []byte(`{}`)), 401, badKey)
		wantReply(t, do(t, "POST", u+"/v1/systemone", key("sk-invalid", "content-encoding", "gzip"), []byte(`notgzip`)), 401, badKey)
		wantReply(t, do(t, "POST", u+"/v1/systemone", key("sk-invalid", "content-encoding", "identity"), []byte(`{}`)), 401, badKey)
		// The Content-Encoding comes before everything.
		wantReply(t, do(t, "POST", u+"/v1/systemone", map[string]string{"content-type": "application/json", "content-encoding": "br"}, []byte(`{}`)), 415,
			`{"detail":{"error_type":"api_usage_error","message":"Unsupported Content-Encoding 'br'; supported: gzip, zstd."}}`)
		wantReply(t, do(t, "POST", u+"/v1/systemone", key("sk-invalid", "content-encoding", "gzip, gzip"), []byte(`x`)), 415,
			`{"detail":{"error_type":"api_usage_error","message":"Unsupported Content-Encoding 'gzip, gzip'; supported: gzip, zstd."}}`)
		// Routes: the key is never looked at.
		r := do(t, "GET", u+"/v1/systemone", nil, nil)
		wantReply(t, r, 405, `{"detail":"Method Not Allowed"}`)
		if r.header.Get("allow") != "POST" {
			t.Errorf("allow %q", r.header.Get("allow"))
		}
		r = do(t, "POST", u+"/v1/models", nil, nil)
		wantReply(t, r, 405, `{"detail":"Method Not Allowed"}`)
		if r.header.Get("allow") != "GET" {
			t.Errorf("allow %q", r.header.Get("allow"))
		}
		wantReply(t, do(t, "GET", u+"/v1/nope", nil, nil), 404, `{"detail":"Not Found"}`)
		wantReply(t, do(t, "GET", u+"/v1/models/jev-latest", key("ts-key"), nil), 404, `{"detail":"Not Found"}`)
		r = do(t, "GET", u+"/v1/models/", key("sk-invalid"), nil)
		if r.status != 307 || r.header.Get("location") != u+"/v1/models" || r.body != "" {
			t.Errorf("trailing slash: %d %q %q", r.status, r.header.Get("location"), r.body)
		}
		r = do(t, "GET", u+"/health", nil, nil)
		if r.status != 200 || r.body != "" || r.header.Get("x-typesafe-request-id") != "" {
			t.Errorf("health: %d %q %v", r.status, r.body, r.header)
		}
		r = do(t, "GET", u+"/openapi.json", nil, nil)
		if r.status != 200 || !strings.Contains(r.body, `"/v1/systemone"`) {
			t.Errorf("openapi: %d", r.status)
		}
	}
	// The uppercase path is another path.
	wantReply(t, do(t, "GET", base+"/typesafe/V1/models", key("ts-key"), nil), 404, `{"detail":"Not Found"}`)
}

func TestSystemOne(t *testing.T) {
	base := startWWZ(t, e2eConfig) + "/typesafe"
	r := do(t, "POST", base+"/v1/systemone", key("ts-key"), []byte(mixed))
	if r.status != 200 || !reRequestID.MatchString(r.header.Get("x-typesafe-request-id")) || r.header.Get("content-type") != "application/json" {
		t.Fatalf("%d %v %s", r.status, r.header, r.body)
	}
	// Field order as documented; model is the versioned id, not the alias.
	re := regexp.MustCompile(`^\{"model":"jev-1\.14\.0","answers":\{"billing":\{"type":"noul","noul":[01]\.\d{1,2}\},` +
		`"tone":\{"type":"choice","choice":"(angry|calm|excited)","confidence":[01]\.\d{1,2},"probabilities":\{"angry":[01]\.\d{1,2},"calm":[01]\.\d{1,2},"excited":[01]\.\d{1,2}\}\},` +
		`"urgency":\{"type":"score","score":[0-2]\.\d{1,2},"confidence":[01]\.\d{1,2},"legend":\{"0":"Can wait","1":"Needs attention this week","2":"Needs attention today"\},` +
		`"probabilities":\{"0":[01]\.\d{1,2},"1":[01]\.\d{1,2},"2":[01]\.\d{1,2}\}\}\},"usage":\{"input_tokens":\d+,"output_tokens":73\}\}$`)
	if !re.MatchString(r.body) {
		t.Fatalf("body %s", r.body)
	}
	m := r.json(t)
	ans := m["answers"].(map[string]any)
	tone := ans["tone"].(map[string]any)
	probs := tone["probabilities"].(map[string]any)
	sum, top, best := 0.0, 0.0, ""
	for k, v := range probs {
		sum += v.(float64)
		if v.(float64) > top {
			top, best = v.(float64), k
		}
	}
	if math.Abs(sum-1) > 1e-9 || tone["choice"] != best {
		t.Errorf("choice %v, probabilities %v", tone["choice"], probs)
	}
	// (p_max - 1/n) / (1 - 1/n), two decimals.
	if want := round2((top - 1.0/3) / (1 - 1.0/3)); tone["confidence"] != want {
		t.Errorf("confidence %v, want %v", tone["confidence"], want)
	}
	urg := ans["urgency"].(map[string]any)
	up := urg["probabilities"].(map[string]any)
	p := []float64{up["0"].(float64), up["1"].(float64), up["2"].(float64)}
	if want := round2(p[1] + 2*p[2]); urg["score"] != want {
		t.Errorf("score %v, want %v (%v)", urg["score"], want, p)
	}
	if want := round2(scoreConfidence(p)); urg["confidence"] != want {
		t.Errorf("score confidence %v, want %v", urg["confidence"], want)
	}
	if in := m["usage"].(map[string]any)["input_tokens"].(float64); in < 20 {
		t.Errorf("input_tokens %v", in)
	}
	// The same request gets the same answers.
	again := do(t, "POST", base+"/v1/systemone", key("ts-key"), []byte(mixed))
	strip := regexp.MustCompile(`"usage".*`)
	if strip.ReplaceAllString(again.body, "") != strip.ReplaceAllString(r.body, "") {
		t.Errorf("answers changed:\n%s\n%s", r.body, again.body)
	}
	// The versioned id is accepted though the listing has the aliases.
	byID := strings.Replace(mixed, "jev-latest", "jev-1.14.0", 1)
	if r := do(t, "POST", base+"/v1/systemone", key("ts-key"), []byte(byID)); r.status != 200 {
		t.Errorf("by id: %d %s", r.status, r.body)
	}
}

func TestModels(t *testing.T) {
	base := startWWZ(t, e2eConfig) + "/typesafe"
	r := do(t, "GET", base+"/v1/models", key("ts-key"), nil)
	wantReply(t, r, 200, `{"models":[{"name":"jev-latest","description":"Jev 1.14","release_date":"2026-10-14"},{"name":"jev-preview","description":"Jev 1.14","release_date":"2026-10-14"}]}`)
}

func TestRefusals(t *testing.T) {
	base := startWWZ(t, e2eConfig) + "/typesafe/v1/systemone"
	post := func(body string, more ...string) reply {
		return do(t, "POST", base, key("ts-key", more...), []byte(body))
	}

	wantReply(t, post(`{"model":"jev-9","state":"x","questions":{"a":{"type":"noul"}}}`), 400,
		`{"detail":{"error_type":"api_usage_error","message":"Unknown model 'jev-9'. Use GET /v1/models to list the available models."}}`)
	// A model of another dialect is not TypeSafe's.
	if r := post(`{"model":"gpt-x","state":"x","questions":{"a":{"type":"noul"}}}`); r.status != 400 {
		t.Errorf("foreign model: %d %s", r.status, r.body)
	}
	wantReply(t, post(`{"model":"jev-latest","questions":{"a":{"type":"noul"}}}`), 422,
		`{"detail":[{"type":"missing","loc":["body","state"],"msg":"Field required","input":"{\"model\":\"jev-latest\",\"questions\":{\"a\":{\"type\":\"noul\"}}}"}]}`)
	wantReply(t, post(`{"model":"jev-latest","state":"x","questions":{}}`), 422,
		`{"detail":[{"type":"too_short","loc":["body","questions"],"msg":"Dictionary should have at least 1 item after validation, not 0","input":"{}","ctx":{"field_type":"Dictionary","min_length":1,"actual_length":0}}]}`)
	wantReply(t, post(`{"model":"jev-latest","state":"x","questions":{"urgency":{"type":"score"}}}`), 422,
		`{"detail":[{"type":"missing","loc":["body","questions","urgency","score","criteria"],"msg":"Field required","input":"{\"type\":\"score\"}"}]}`)
	wantReply(t, post(`{"model":"jev-latest","state":"x","questions":{"q":{"type":"rank"}}}`), 422,
		`{"detail":[{"type":"union_tag_invalid","loc":["body","questions","q"],"msg":"Input tag 'rank' found using 'type' does not match any of the expected tags: 'noul', 'choice', 'score', 'box'","input":"{\"type\":\"rank\"}","ctx":{"discriminator":"'type'","tag":"rank","expected_tags":"'noul', 'choice', 'score', 'box'"}}]}`)
	wantReply(t, post(``), 422, `{"detail":[{"type":"missing","loc":["body"],"msg":"Field required","input":"null"}]}`)
	if r := post(`{"model":"jev-latest","state":"x","questions":{"a":{"type":"noul"}}}`, "content-type", "text/plain"); r.status != 422 || !strings.Contains(r.body, "model_attributes_type") {
		t.Errorf("text/plain: %d %s", r.status, r.body)
	}
	// Request rules, after the key (documented): 400.
	deep := `{"model":"jev-latest","state":` + strings.Repeat("[", 65) + strings.Repeat("]", 65) + `,"questions":{"a":{"type":"noul"}}}`
	for name, body := range map[string]string{
		"nan":  `{"model":"jev-latest","state":{"n":NaN},"questions":{"a":{"type":"noul"}}}`,
		"big":  `{"model":"jev-latest","state":{"n":1e400},"questions":{"a":{"type":"noul"}}}`,
		"bom":  "\xef\xbb\xbf" + `{"model":"jev-latest","state":"x","questions":{"a":{"type":"noul"}}}`,
		"utf8": "{\"model\":\"jev-latest\",\"state\":\"\xff\",\"questions\":{\"a\":{\"type\":\"noul\"}}}",
		"deep": deep,
	} {
		if r := post(body); r.status != 400 || !strings.Contains(r.body, `"error_type":"api_usage_error"`) {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	// 64 levels pass.
	ok := `{"model":"jev-latest","state":` + strings.Repeat("[", 64) + strings.Repeat("]", 64) + `,"questions":{"a":{"type":"noul"}}}`
	if r := post(ok); r.status != 200 {
		t.Errorf("64 levels: %d %s", r.status, r.body)
	}
	// The context length (64k tokens here).
	long := `{"model":"jev-latest","state":"` + strings.Repeat("word ", 80000) + `","questions":{"a":{"type":"noul"}}}`
	if r := post(long); r.status != 400 || !strings.Contains(r.body, `"error_type":"max_tokens_exceeded"`) {
		t.Errorf("context: %d %.200s", r.status, r.body)
	}
}

func TestCompression(t *testing.T) {
	base := startWWZ(t, e2eConfig) + "/typesafe/v1/systemone"
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(mixed))
	_ = zw.Close()
	for _, enc := range []string{"gzip", "x-gzip", "GZIP"} {
		if r := do(t, "POST", base, key("ts-key", "content-encoding", enc), gz.Bytes()); r.status != 200 {
			t.Errorf("%s: %d %s", enc, r.status, r.body)
		}
	}
	enc, _ := zstd.NewWriter(nil)
	if r := do(t, "POST", base, key("ts-key", "content-encoding", "zstd"), enc.EncodeAll([]byte(mixed), nil)); r.status != 200 {
		t.Errorf("zstd: %d %s", r.status, r.body)
	}
	for _, e := range []string{"gzip", "zstd"} {
		wantReply(t, do(t, "POST", base, key("ts-key", "content-encoding", e), []byte("not compressed")), 400,
			`{"detail":{"error_type":"api_usage_error","message":"Malformed compressed request body."}}`)
	}
	// A compressed body with broken JSON is the 422, after the key.
	gz.Reset()
	zw = gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(`{bad`))
	_ = zw.Close()
	if r := do(t, "POST", base, key("ts-key", "content-encoding", "gzip"), gz.Bytes()); r.status != 422 || !strings.Contains(r.body, "json_invalid") {
		t.Errorf("gzip bad json: %d %s", r.status, r.body)
	}
	if r := do(t, "POST", base, key("sk-invalid", "content-encoding", "gzip"), gz.Bytes()); r.status != 401 {
		t.Errorf("gzip bad json, bad key: %d %s", r.status, r.body)
	}
}

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestImages(t *testing.T) {
	base := startWWZ(t, e2eConfig) + "/typesafe/v1/systemone"
	img := base64.StdEncoding.EncodeToString(pngBytes(t, 300, 300))
	body := func(b64 string) string {
		return `{"model":"jev-preview","state":{"photo":"ref-1"},"questions":{"mug":{"type":"box","instructions":"the mug in photo"}},
			"assets":{"ref-1":{"type":"image","format":"png","data_base64":"` + b64 + `"}}}`
	}
	on := []string{"typesafe-danger-zone-images", "true"}
	r := do(t, "POST", base, key("ts-key", on...), []byte(body(img)))
	re := regexp.MustCompile(`^\{"model":"jev-1\.14\.0","answers":\{"mug":\{"type":"box","box":\{"top":0\.\d+,"bottom":[01]\.\d+,"left":0\.\d+,"right":[01]\.\d+\},"confidence":[01]\.\d+\}\},"usage":\{"input_tokens":\d+,"output_tokens":21\}\}$`)
	if r.status != 200 || !re.MatchString(r.body) {
		t.Fatalf("%d %s", r.status, r.body)
	}
	box := r.json(t)["answers"].(map[string]any)["mug"].(map[string]any)["box"].(map[string]any)
	if box["top"].(float64) >= box["bottom"].(float64) || box["left"].(float64) >= box["right"].(float64) || box["bottom"].(float64) > 1 || box["right"].(float64) > 1 {
		t.Errorf("box %v", box)
	}
	// Off by default.
	if r := do(t, "POST", base, key("ts-key"), []byte(body(img))); r.status != 400 || !strings.Contains(r.body, "TypeSafe-Danger-Zone-Images") {
		t.Errorf("no header: %d %s", r.status, r.body)
	}
	for name, c := range map[string]struct {
		body   string
		status int
	}{
		"small":      {body(base64.StdEncoding.EncodeToString(pngBytes(t, 16, 16))), 400},
		"large":      {body(base64.StdEncoding.EncodeToString(pngBytes(t, 1600, 300))), 413},
		"not image":  {body(base64.StdEncoding.EncodeToString([]byte("hello"))), 400},
		"bad base64": {body("@@@"), 400},
		"unused":     {strings.Replace(body(img), `{"photo":"ref-1"}`, `"nothing"`, 1), 400},
		"no format":  {strings.Replace(body(img), `"format":"png",`, ``, 1), 400},
		"part":       {strings.Replace(body(img), `"format":"png"`, `"part":"p"`, 1), 400},
		"empty ref":  {strings.ReplaceAll(body(img), `ref-1`, ` `), 400},
		"long ref":   {strings.ReplaceAll(body(img), `ref-1`, strings.Repeat("r", 1025)), 413},
	} {
		if r := do(t, "POST", base, key("ts-key", on...), []byte(c.body)); r.status != c.status {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	if r := do(t, "POST", base, key("ts-key", on...), []byte(strings.Replace(body(img), `"format":"png"`, `"format":"gif"`, 1))); r.status != 422 || !strings.Contains(r.body, "literal_error") {
		t.Errorf("format: %d %s", r.status, r.body)
	}

	// Multipart: the JSON in the part request, the image in its own part.
	form := func(parts ...[3]string) (string, []byte) {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		for _, p := range parts {
			h := textproto.MIMEHeader{}
			h.Set("Content-Disposition", `form-data; name="`+p[0]+`"`)
			if p[1] != "" {
				h.Set("Content-Type", p[1])
			}
			pw, _ := mw.CreatePart(h)
			_, _ = pw.Write([]byte(p[2]))
		}
		_ = mw.Close()
		return mw.FormDataContentType(), b.Bytes()
	}
	reqJSON := `{"model":"jev-latest","state":{"door":"a3-door"},"assets":{"a3-door":{"type":"image","part":"door-photo"}},
		"questions":{"person_present":{"type":"noul","instructions":"Is there a person in door?"}}}`
	raw := string(pngBytes(t, 300, 300))
	ct, mb := form([3]string{"request", "application/json", reqJSON}, [3]string{"door-photo", "image/png", raw})
	if r := do(t, "POST", base, key("ts-key", "content-type", ct, on[0], on[1]), mb); r.status != 200 || !strings.Contains(r.body, `"person_present":{"type":"noul"`) {
		t.Errorf("multipart: %d %s", r.status, r.body)
	}
	for name, parts := range map[string][][3]string{
		"request not first": {{"door-photo", "image/png", raw}, {"request", "application/json", reqJSON}},
		"missing part":      {{"request", "application/json", reqJSON}},
		"unused part":       {{"request", "application/json", reqJSON}, {"door-photo", "image/png", raw}, {"other", "image/png", raw}},
		"duplicate part":    {{"request", "application/json", reqJSON}, {"door-photo", "image/png", raw}, {"door-photo", "image/png", raw}},
		"content type":      {{"request", "application/json", reqJSON}, {"door-photo", "text/plain", raw}},
		"empty name":        {{"request", "application/json", reqJSON}, {"", "image/png", raw}},
		"second request":    {{"request", "application/json", reqJSON}, {"request", "image/png", raw}},
	} {
		ct, mb := form(parts...)
		if r := do(t, "POST", base, key("ts-key", "content-type", ct, on[0], on[1]), mb); r.status != 400 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	if r := do(t, "POST", base, key("ts-key", "content-type", "multipart/form-data", on[0], on[1]), mb); r.status != 400 {
		t.Errorf("no boundary: %d %s", r.status, r.body)
	}
}

// The engine's simulation features reach the driver in TypeSafe's shape.
func TestEngineFeatures(t *testing.T) {
	base := startWWZ(t, e2eConfig) + "/typesafe/v1/systemone"
	// Rate limit of the key: 429 with retry-after.
	if r := do(t, "POST", base, key("ts-rl"), []byte(mixed)); r.status != 200 {
		t.Fatalf("first: %d %s", r.status, r.body)
	}
	r := do(t, "POST", base, key("ts-rl"), []byte(mixed))
	if r.status != 429 || !strings.Contains(r.body, `{"detail":{"error_type":"rate_limit_error","message":`) || r.header.Get("retry-after") == "" {
		t.Errorf("rate limit: %d %v %s", r.status, r.header, r.body)
	}
	if !reRequestID.MatchString(r.header.Get("x-typesafe-request-id")) {
		t.Errorf("request id %q", r.header.Get("x-typesafe-request-id"))
	}
	// Injected errors.
	for kind, status := range map[string]int{"overloaded": 529, "server_error": 500, "rate_limit": 429, "bad_gateway": 502, "gateway_timeout": 504} {
		r := do(t, "POST", base, key("ts-key", "x-wwz-return-error", kind), []byte(mixed))
		if r.status != status || !strings.HasPrefix(r.body, `{"detail":{"error_type":"`) {
			t.Errorf("%s: %d %s", kind, r.status, r.body)
		}
	}
}
