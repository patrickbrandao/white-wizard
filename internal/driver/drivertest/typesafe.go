package drivertest

import (
	"encoding/hex"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
	"github.com/patrickbrandao/white-wizard/internal/generate"
)

// The TypeSafe dialect (spec 006 16.8, ADR 0078): POST /v1/systemone
// (driver.KindSystemOne) answers typed questions about a state in one JSON
// body and never streams; GET /v1/models lists names only; errors are
// FastAPI's {"detail": ...}. A driver with a KindSystemOne route runs these
// checks instead of the Chat Completions and Messages ones. The
// expectations marked "observed" were conferred against api.typesafe.ai on
// 2026-12-12 without a key; the others follow its OpenAPI document and
// docs.typesafe.ai.

// systemOne reports whether the driver speaks the TypeSafe dialect.
func (s *suite) systemOne() bool { return s.hasKind(driver.KindSystemOne) }

// runSystemOne is Run for a TypeSafe driver.
func (s *suite) runSystemOne(t *testing.T) {
	s.run(t, "Routes", s.systemOneRoutes)
	s.run(t, "Models", s.systemOneModels)
	s.run(t, "Auth", s.systemOneAuth)
	s.run(t, "Parse", s.systemOneParse)
	s.run(t, "Response", s.systemOneResponse)
	s.run(t, "Stream", s.systemOneStream)
	s.run(t, "Errors", s.systemOneErrors)
	s.run(t, "RateLimitHeaders", s.systemOneNoRateLimit)
	s.run(t, "IDs", s.systemOneIDs)
	s.run(t, "LimitPolicy", s.testLimitPolicy)
}

// systemOneBody is a request with one question of each type.
const systemOneBody = `{"model":"jev-latest","state":{"ticket":"My card was charged twice."},"questions":{` +
	`"is_billing":{"type":"noul","instructions":"Is this about billing?"},` +
	`"team":{"type":"choice","criteria":{"billing":"charges","tech":"bugs","sales":"plans"}},` +
	`"urgency":{"type":"score","criteria":["calm","annoyed","angry","furious"]},` +
	`"where":{"type":"box","instructions":"Where is the total?"}}}`

func systemOneHeaders(key string) driver.MapHeaders {
	// The Box question needs the images header (documented).
	h := driver.MapHeaders{
		"content-type": "application/json", "typesafe-danger-zone-images": "true",
		"x-wwz-path": "/v1/systemone", driver.MethodHeader: "POST",
	}
	if key != "" {
		h["authorization"] = "Bearer " + key
	}
	return h
}

// systemOneReq parses systemOneBody; the model is the versioned id the
// engine resolved.
func (s *suite) systemOneReq(t *testing.T) *core.Request {
	t.Helper()
	req, e := s.d.ParseRequest(driver.KindSystemOne, []byte(systemOneBody), systemOneHeaders("ts-wwztest"))
	if e != nil || req == nil {
		t.Fatalf("ParseRequest: %+v", e)
	}
	req.Headers, req.Received = systemOneHeaders("ts-wwztest"), time.Now()
	return req
}

func systemOneResp() *core.Response {
	return &core.Response{Model: "jev-1.14.0", Content: "prose the API never returns", Usage: core.Usage{PromptTokens: 57, CompletionTokens: 9}}
}

func (s *suite) systemOneRoutes(t *testing.T) {
	rs := s.routes()
	for _, r := range rs {
		switch r.Kind {
		case driver.KindSystemOne:
			if r.Method != "POST" || !strings.HasSuffix(r.Path, "/systemone") {
				t.Errorf("route %+v: system one is POST .../systemone", r)
			}
		case driver.KindModels, driver.KindResource:
			if r.Method != "GET" {
				t.Errorf("route %+v: the listing and the resources are GET", r)
			}
		default:
			t.Errorf("route %+v: a TypeSafe driver declares systemone, models and resource routes only", r)
		}
		if !strings.HasPrefix(r.Path, "/") || strings.Contains(r.Path, "//") {
			t.Errorf("route %+v: path must be absolute and clean", r)
		}
	}
	for _, want := range s.p.Routes {
		found := false
		for _, r := range rs {
			found = found || r == want
		}
		if !found {
			t.Errorf("missing route %s %s (%s)", want.Method, want.Path, want.Kind)
		}
	}
}

func (s *suite) systemOneModels(t *testing.T) {
	models := []driver.ModelInfo{
		{Cfg: &config.ModelConfig{
			ID: "jev-1.14.0", Aliases: []string{"jev-latest", "jev-preview"},
			Extra: map[string]any{"description": "Newest Jev.", "release_date": "2026-10-01"},
		}},
		{Cfg: &config.ModelConfig{ID: "jev-1.13.0", Created: 1782864000}},
	}
	req := &core.Request{Driver: s.d.Name(), Headers: systemOneHeaders("ts-wwztest")}
	s.run(t, "List", func(t *testing.T) {
		w := core.NewMemWriter()
		s.d.ListModels(w, req, models)
		body := expectJSONResponse(t, w, 200)
		// The real listing has the aliases, never the versioned id of a
		// model that has them (documented).
		if got := arr(body, "models"); len(got) != 3 {
			t.Fatalf("models: %d items, want 3 (two aliases and one id): %s", len(got), w.Body())
		}
		expectPath(t, body, "models.0.name", "jev-latest")
		expectPath(t, body, "models.0.description", "Newest Jev.")
		expectPath(t, body, "models.0.release_date", "2026-10-01")
		expectPath(t, body, "models.1.name", "jev-preview")
		expectPath(t, body, "models.2.name", "jev-1.13.0")
		expectPath(t, body, "models.2.release_date", "2026-07-01")
		if str(body, "models.2.description") == "" {
			t.Error("a model without a description still has the field")
		}
		s.systemOneRequestID(t, w.Headers())
	})
	s.run(t, "Empty", func(t *testing.T) {
		w := core.NewMemWriter()
		s.d.ListModels(w, req, nil)
		if got := string(w.Body()); got != `{"models":[]}` {
			t.Errorf("empty listing %s", got)
		}
	})
	s.run(t, "Get", func(t *testing.T) {
		// Observed: there is no route for one model.
		w := core.NewMemWriter()
		s.d.GetModel(w, req, &models[0], "jev-latest")
		if w.StatusCode() != 404 || string(w.Body()) != `{"detail":"Not Found"}` {
			t.Errorf("GetModel: %d %s", w.StatusCode(), w.Body())
		}
	})
}

func (s *suite) systemOneAuth(t *testing.T) {
	cases := []struct {
		name   string
		h      driver.MapHeaders
		key    string
		scheme string
	}{
		{"bearer", driver.MapHeaders{"authorization": "Bearer ts-1"}, "ts-1", "bearer"},
		{"lowercase", driver.MapHeaders{"authorization": "bearer ts-2"}, "ts-2", "bearer"},
		{"empty_token", driver.MapHeaders{"authorization": "Bearer "}, "", "none"},
		{"basic", driver.MapHeaders{"authorization": "Basic dTpw"}, "", "none"},
		{"x_api_key", driver.MapHeaders{"x-api-key": "ts-3"}, "", "none"},
		{"none", driver.MapHeaders{}, "", "none"},
	}
	for _, c := range cases {
		s.run(t, c.name, func(t *testing.T) {
			cr := s.d.Authenticate(c.h)
			if cr.Key != c.key || cr.Scheme != c.scheme || len(cr.Missing) > 0 {
				t.Errorf("Authenticate = %+v, want key %q scheme %q", cr, c.key, c.scheme)
			}
		})
	}
	s.run(t, "Sniff", func(t *testing.T) {
		// The bearer is OpenAI's too: only the API's own headers or an
		// SDK's User-Agent tell the dialect at a shared root.
		for _, h := range []driver.MapHeaders{
			{"typesafe-danger-zone-images": "true"},
			{"typesafe-danger-zone-long-context": "true"},
			{"user-agent": "TypeSafe/Python 0.2.0"},
		} {
			if !s.d.Sniff(h) {
				t.Errorf("Sniff must accept %v", h)
			}
		}
		for _, f := range append(s.p.Foreign, s.p.Credential) {
			if s.d.Sniff(driver.MapHeaders(f)) {
				t.Errorf("Sniff accepted a credential alone %v", f)
			}
		}
	})
}

// systemOneRefusals are bodies the API refuses, with the status and a
// fragment of the answer.
var systemOneRefusals = []struct {
	name, body, contentType, encoding string
	status                            int
	contains                          string
	beforeAuth                        bool
}{
	{"broken_json", `{bad`, "", "", 422, `"type":"json_invalid"`, true},
	{"encoding", `{}`, "", "br", 415, `Unsupported Content-Encoding 'br'; supported: gzip, zstd.`, true},
	{"bad_gzip", `{}`, "", "gzip", 400, `"error_type":"api_usage_error"`, false},
	{"empty", ``, "", "", 422, `"type":"missing","loc":["body"]`, false},
	{"not_json", `{}`, "text/plain", "", 422, `"type":"model_attributes_type"`, false},
	{"array", `[]`, "", "", 422, `"loc":["body"]`, false},
	{"missing_fields", `{}`, "", "", 422, `"loc":["body","model"]`, false},
	{"no_questions", `{"model":"m","state":"s","questions":{}}`, "", "", 422, `"loc":["body","questions"]`, false},
	{"unknown_type", `{"model":"m","state":"s","questions":{"q":{"type":"essay"}}}`, "", "", 422, `"type":"union_tag_invalid"`, false},
	{"no_type", `{"model":"m","state":"s","questions":{"q":{}}}`, "", "", 422, `"type":"union_tag_not_found"`, false},
	{"choice_without_criteria", `{"model":"m","state":"s","questions":{"q":{"type":"choice"}}}`, "", "", 422, `"loc":["body","questions","q","choice","criteria"]`, false},
	{"score_too_long", `{"model":"m","state":"s","questions":{"q":{"type":"score","criteria":[0,1,2,3,4,5,6,7,8,9,10]}}}`, "", "", 422, `"too_long"`, false},
	{"nan", `{"model":"m","state":NaN,"questions":{"q":{"type":"noul"}}}`, "", "", 400, `"error_type":"api_usage_error"`, false},
	{"bom", "\xef\xbb\xbf" + `{"model":"m","state":"s","questions":{"q":{"type":"noul"}}}`, "", "", 400, `"error_type":"api_usage_error"`, false},
	{"nesting", `{"model":"m","state":` + strings.Repeat("[", 65) + strings.Repeat("]", 65) + `,"questions":{"q":{"type":"noul"}}}`, "", "", 400, `"error_type":"api_usage_error"`, false},
}

func (s *suite) systemOneParse(t *testing.T) {
	s.run(t, "Full", func(t *testing.T) {
		req := s.systemOneReq(t)
		if req.Model != "jev-latest" || req.Stream || len(req.Tools) != 0 {
			t.Errorf("model/stream/tools: %q %v %v", req.Model, req.Stream, req.Tools)
		}
		// The state and the questions are the input the engine counts,
		// limits and checks against the context window.
		if len(req.Messages) != 1 || req.Messages[0].Role != "user" {
			t.Fatalf("messages: %+v", req.Messages)
		}
		for _, want := range []string{"My card was charged twice.", "Is this about billing?", "furious", "Where is the total?"} {
			if !strings.Contains(req.Messages[0].Content, want) {
				t.Errorf("the input must carry %q: %q", want, req.Messages[0].Content)
			}
		}
		if req.MaxTokens <= 0 {
			t.Errorf("MaxTokens %d: the output of a system one request is bounded by its questions", req.MaxTokens)
		}
		if string(req.Raw) != systemOneBody {
			t.Error("Raw must keep the body: WriteResponse answers its questions")
		}
	})
	s.run(t, "State", func(t *testing.T) {
		for _, state := range []string{`"text"`, `{"a":1}`, `[1,"two",{"three":3}]`} {
			body := `{"model":"m","state":` + state + `,"questions":{"q":{"type":"noul"}}}`
			if _, e := s.d.ParseRequest(driver.KindSystemOne, []byte(body), systemOneHeaders("k")); e != nil {
				t.Errorf("state %s refused: %+v", state, e)
			}
		}
	})
	s.run(t, "BoxNeedsHeader", func(t *testing.T) {
		h := systemOneHeaders("k")
		delete(h, "typesafe-danger-zone-images")
		if _, e := s.d.ParseRequest(driver.KindSystemOne, []byte(systemOneBody), h); e == nil || e.Kind != core.ErrInvalidRequest {
			t.Errorf("a Box question without TypeSafe-Danger-Zone-Images: %+v", e)
		}
	})
	s.run(t, "Refusals", func(t *testing.T) {
		for _, c := range systemOneRefusals {
			s.run(t, c.name, func(t *testing.T) {
				h := systemOneHeaders("k")
				if c.contentType != "" {
					h["content-type"] = c.contentType
				}
				if c.encoding != "" {
					h["content-encoding"] = c.encoding
				}
				req, e := s.d.ParseRequest(driver.KindSystemOne, []byte(c.body), h)
				if e == nil || req != nil {
					t.Fatalf("accepted %q", c.body)
				}
				// Observed: the encoding and the JSON syntax are refused
				// before the key is looked at; the rest after it.
				if got := e.Extra[driver.ExtraBeforeAuth] == true; got != c.beforeAuth {
					t.Errorf("before auth = %v, want %v", got, c.beforeAuth)
				}
				w := core.NewMemWriter()
				s.d.WriteError(w, &core.Request{Driver: s.d.Name(), Headers: h}, e, nil)
				if w.StatusCode() != c.status || !strings.Contains(string(w.Body()), c.contains) {
					t.Errorf("answer %d %s, want %d with %s", w.StatusCode(), w.Body(), c.status, c.contains)
				}
				expectJSONResponse(t, w, c.status)
			})
		}
	})
}

// probabilities returns the probabilities at p in the order of keys, and
// checks that each has two decimals and that they add up to 1.
func probabilities(t *testing.T, body any, p string, keys []string) []float64 {
	t.Helper()
	out := make([]float64, len(keys))
	total := 0.0
	for i, k := range keys {
		v, ok := num(body, p+"."+k)
		if !ok || v < 0 || v > 1 || math.Abs(v*100-math.Round(v*100)) > 1e-9 {
			t.Errorf("%s.%s = %v, want a probability with two decimals", p, k, v)
		}
		out[i] = v
		total += v
	}
	if math.Abs(total-1) > 1e-9 {
		t.Errorf("%s adds up to %v, want 1", p, total)
	}
	return out
}

func near(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.005+1e-9 {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func (s *suite) systemOneResponse(t *testing.T) {
	render := func(t *testing.T, resp *core.Response) (*core.MemWriter, map[string]any) {
		t.Helper()
		w := core.NewMemWriter()
		if err := s.d.WriteResponse(w, s.systemOneReq(t), resp, testRL()); err != nil {
			t.Fatal(err)
		}
		return w, expectJSONResponse(t, w, 200)
	}
	s.run(t, "Shape", func(t *testing.T) {
		w, body := render(t, systemOneResp())
		s.systemOneRequestID(t, w.Headers())
		// model, answers and usage in this order, answers in the order
		// of the questions (documented); the JSON is compact.
		raw := string(w.Body())
		order := []string{`{"model":"jev-1.14.0","answers":{"is_billing":`, `"team":`, `"urgency":`, `"where":`, `"usage":{"input_tokens":57,"output_tokens":`}
		at := 0
		for _, part := range order {
			i := strings.Index(raw[at:], part)
			if i < 0 {
				t.Fatalf("%s out of order or missing in %s", part, raw)
			}
			at += i
		}
		if strings.Contains(raw, "prose") {
			t.Error("the API returns no generated text")
		}
		if out, _ := num(body, "usage.output_tokens"); out <= 0 {
			t.Errorf("usage.output_tokens %v", out)
		}

		expectPath(t, body, "answers.is_billing.type", "noul")
		if v, ok := num(body, "answers.is_billing.noul"); !ok || v < 0 || v > 1 {
			t.Errorf("noul %v, want a probability", v)
		}
		expectAbsent(t, body, "answers.is_billing.confidence")

		// Choice: the most likely option and (p_max - 1/n)/(1 - 1/n).
		expectPath(t, body, "answers.team.type", "choice")
		opts := []string{"billing", "tech", "sales"}
		p := probabilities(t, body, "answers.team.probabilities", opts)
		best := 0
		for i := range p {
			if p[i] > p[best] {
				best = i
			}
		}
		expectPath(t, body, "answers.team.choice", opts[best])
		conf, _ := num(body, "answers.team.confidence")
		near(t, "choice confidence", conf, (p[best]-1.0/3)/(1-1.0/3))

		// Score: the mean level, the legend and 1 - spread/even spread.
		expectPath(t, body, "answers.urgency.type", "score")
		for i, l := range []string{"calm", "annoyed", "angry", "furious"} {
			expectPath(t, body, "answers.urgency.legend."+strconv.Itoa(i), l)
		}
		p = probabilities(t, body, "answers.urgency.probabilities", []string{"0", "1", "2", "3"})
		mean, spread, top := 0.0, 0.0, 0
		for i, v := range p {
			mean += float64(i) * v
			if v > p[top] {
				top = i
			}
		}
		score, _ := num(body, "answers.urgency.score")
		near(t, "score", score, mean)
		// The distance is taken from the most likely level; the even
		// spread of 4 levels is 1 away from the middle on average.
		for i, v := range p {
			spread += v * math.Abs(float64(i-top))
		}
		conf, _ = num(body, "answers.urgency.confidence")
		near(t, "score confidence", conf, math.Max(0, 1-spread))

		// Box: normalized edges, top above bottom and left before right.
		expectPath(t, body, "answers.where.type", "box")
		edge := func(k string) float64 { v, _ := num(body, "answers.where.box."+k); return v }
		if edge("top") < 0 || edge("bottom") > 1 || edge("top") >= edge("bottom") || edge("left") < 0 || edge("right") > 1 || edge("left") >= edge("right") {
			t.Errorf("box %v", mustPath(body, "answers.where.box"))
		}
		if c, ok := num(body, "answers.where.confidence"); !ok || c < 0 || c > 1 {
			t.Errorf("box confidence %v", c)
		}
	})
	s.run(t, "Deterministic", func(t *testing.T) {
		a, _ := render(t, systemOneResp())
		b, _ := render(t, systemOneResp())
		if string(a.Body()) != string(b.Body()) {
			t.Error("the same request and model must get the same answers")
		}
		other := systemOneResp()
		other.Model = "jev-1.13.0"
		if c, _ := render(t, other); !strings.Contains(string(c.Body()), `"model":"jev-1.13.0"`) {
			t.Errorf("model: %s", c.Body())
		}
	})
	s.run(t, "Scripted", func(t *testing.T) {
		// A scenario scripts the answers with a JSON object as content.
		resp := systemOneResp()
		resp.Content = `{"is_billing":0.97,"team":"sales","urgency":3,"where":{"top":0.1,"bottom":0.2,"left":0.3,"right":0.4}}`
		_, body := render(t, resp)
		expectPath(t, body, "answers.is_billing.noul", 0.97)
		expectPath(t, body, "answers.team.choice", "sales")
		if v, _ := num(body, "answers.urgency.score"); v < 2 {
			t.Errorf("scripted score %v, want near 3", v)
		}
		expectPath(t, body, "answers.where.box", map[string]any{"top": 0.1, "bottom": 0.2, "left": 0.3, "right": 0.4})
	})
}

func (s *suite) systemOneStream(t *testing.T) {
	// The API never streams: a stream the engine was asked for ends as
	// the same JSON body.
	req := s.systemOneReq(t)
	want := core.NewMemWriter()
	noErr(t, s.d.WriteResponse(want, req, systemOneResp(), nil))

	w := core.NewMemWriter()
	sw := s.d.StreamWriter(w, req, nil)
	resp := systemOneResp()
	resp.Content = ""
	noErr(t, sw.Start(resp))
	noErr(t, sw.ReasoningDelta("thinking"))
	noErr(t, sw.TextDelta("prose the API "))
	noErr(t, sw.TextDelta("never returns"))
	noErr(t, sw.Ping())
	noErr(t, sw.Finish(core.FinishStop, resp.Usage, false))
	noErr(t, sw.Close())
	body := expectJSONResponse(t, w, 200)
	expectPath(t, body, "usage.input_tokens", 57)
	if string(w.Body()) != string(want.Body()) || string(sw.LastFrame()) != string(want.Body()) {
		t.Errorf("stream body %s, want %s", w.Body(), want.Body())
	}

	s.run(t, "Error", func(t *testing.T) {
		w := core.NewMemWriter()
		sw := s.d.StreamWriter(w, req, nil)
		noErr(t, sw.Start(systemOneResp()))
		noErr(t, sw.Error(&core.Error{Kind: core.ErrOverloaded}))
		noErr(t, sw.Close())
		expectJSONResponse(t, w, 529)
	})
}

var reSystemOneRequestID = regexp.MustCompile(`^req_[0-9a-f]{12}7[0-9a-f]{3}[89ab][0-9a-f]{15}$`)

// systemOneRequestID checks x-typesafe-request-id: "req_" and a UUID
// version 7 without dashes (observed).
func (s *suite) systemOneRequestID(t *testing.T, h map[string]string) {
	t.Helper()
	if v, _ := header(h, "x-typesafe-request-id"); !reSystemOneRequestID.MatchString(v) {
		t.Errorf("x-typesafe-request-id %q, want req_ and a UUIDv7 in hex", v)
	}
}

func (s *suite) systemOneErrors(t *testing.T) {
	errReq := func(h map[string]string) *core.Request {
		req := &core.Request{Driver: s.d.Name(), Model: "jev-9", Headers: systemOneHeaders("ts-wwztest"), Received: time.Now()}
		for k, v := range h {
			if v == "" {
				delete(req.Headers, k)
			} else {
				req.Headers[k] = v
			}
		}
		return req
	}
	s.run(t, "AllKinds", func(t *testing.T) {
		for _, kind := range AllErrorKinds {
			s.run(t, string(kind), func(t *testing.T) {
				w := core.NewMemWriter()
				s.d.WriteError(w, errReq(nil), &core.Error{Kind: kind}, nil)
				body := expectJSONResponse(t, w, w.StatusCode())
				if st := w.StatusCode(); st < 400 || st > 599 {
					t.Fatalf("status %d, want 4xx/5xx", st)
				}
				// FastAPI: detail is a string (404, 405) or an object
				// with error_type and message.
				if _, plain := body["detail"].(string); !plain && (str(body, "detail.error_type") == "" || str(body, "detail.message") == "") {
					t.Errorf("detail without error_type or message: %s", w.Body())
				}
				s.systemOneRequestID(t, w.Headers())
			})
		}
	})
	s.run(t, "StatusOverride", func(t *testing.T) {
		w := core.NewMemWriter()
		s.d.WriteError(w, errReq(nil), &core.Error{Kind: core.ErrServerError, Status: 418}, nil)
		if w.StatusCode() != 418 {
			t.Errorf("status %d, want the Error.Status override 418", w.StatusCode())
		}
	})
	s.run(t, "Cases", func(t *testing.T) {
		for _, c := range s.surface(driver.KindSystemOne).Errors {
			s.run(t, c.Name, func(t *testing.T) {
				w := core.NewMemWriter()
				s.d.WriteError(w, errReq(c.ReqHeaders), cloneErr(c.Err), testRL())
				if w.StatusCode() != c.Status {
					t.Errorf("status %d, want %d", w.StatusCode(), c.Status)
				}
				body := expectJSONResponse(t, w, w.StatusCode())
				for p, want := range c.Fields {
					expectPath(t, body, p, want)
				}
				if c.Body != "" && string(w.Body()) != c.Body {
					t.Errorf("body %s, want %s", w.Body(), c.Body)
				}
				for name, want := range c.Headers {
					expectHeader(t, w.Headers(), name, want)
				}
				for _, name := range c.NoHeaders {
					if v, ok := header(w.Headers(), name); ok {
						t.Errorf("header %s = %q, want absent", name, v)
					}
				}
			})
		}
	})
}

// systemOneNoRateLimit: no rate-limit header is documented but retry-after
// on a 429 or a 529 (the SDKs honour it).
func (s *suite) systemOneNoRateLimit(t *testing.T) {
	check := func(t *testing.T, h map[string]string, retry bool) {
		t.Helper()
		for k := range h {
			l := strings.ToLower(k)
			if strings.Contains(l, "ratelimit") || (l == "retry-after" && !retry) {
				t.Errorf("rate-limit header %s", k)
			}
		}
	}
	req := s.systemOneReq(t)
	w := core.NewMemWriter()
	_ = s.d.WriteResponse(w, req, systemOneResp(), testRL())
	check(t, w.Headers(), false)
	w = core.NewMemWriter()
	s.d.WriteError(w, req, &core.Error{Kind: core.ErrServerError, RetryAfter: 2 * time.Second}, testRL())
	check(t, w.Headers(), false)
	w = core.NewMemWriter()
	s.d.WriteError(w, req, &core.Error{Kind: core.ErrRateLimit, RetryAfter: 1500 * time.Millisecond}, testRL())
	check(t, w.Headers(), true)
	expectHeader(t, w.Headers(), "retry-after", "2")
}

func (s *suite) systemOneIDs(t *testing.T) {
	m, ok := s.minter()
	if !ok {
		t.Skip("driver mints no ids")
	}
	now := time.UnixMilli(1797087766123)
	id := m.ResponseID(driver.KindSystemOne, generate.NewRNG(1, "a"), now)
	if !reSystemOneRequestID.MatchString(id) {
		t.Fatalf("id %q, want req_ and a UUIDv7 in hex", id)
	}
	// The first 48 bits are the Unix milliseconds (observed against the
	// Date header of the answer).
	b, _ := hex.DecodeString(id[4:16])
	ms := int64(0)
	for _, x := range b {
		ms = ms<<8 | int64(x)
	}
	if ms != now.UnixMilli() {
		t.Errorf("id %q starts with %d, want the Unix milliseconds %d", id, ms, now.UnixMilli())
	}
	if id2 := m.ResponseID(driver.KindSystemOne, generate.NewRNG(1, "a"), now); id2 != id {
		t.Errorf("not reproducible under a seed: %q %q", id, id2)
	}
	a, b2 := m.RequestID(driver.KindSystemOne, "tok-a"), m.RequestID(driver.KindSystemOne, "tok-b")
	if !reSystemOneRequestID.MatchString(a) || a[16:] == b2[16:] {
		t.Errorf("request ids %q %q: UUIDv7, different per token", a, b2)
	}
	if c := m.ToolCallID(driver.KindSystemOne, generate.NewRNG(1, "b")); c != "" {
		t.Errorf("tool call id %q: the API has no tool calls", c)
	}
}

// --- profile ---

var credTypeSafe = map[string]string{"authorization": "Bearer ts-wwztest"}

// Observed bodies (api.typesafe.ai, 2026-12-12).
const (
	typeSafeNoKey  = `{"detail":{"error_type":"authentication_error","message":"Must supply an API key! Check your request and try again."}}`
	typeSafeBadKey = `{"detail":{"error_type":"authentication_error","message":"Cannot authenticate with the server. Please check your API key and try again."}}`
)

func typeSafeErrorCases() []ErrorCase {
	noKey := map[string]string{"authorization": ""}
	return []ErrorCase{
		{Name: "invalid_key", Err: core.Error{Kind: core.ErrInvalidAPIKey}, Status: 401, Body: typeSafeBadKey},
		{Name: "missing_key", Err: core.Error{Kind: core.ErrInvalidAPIKey}, ReqHeaders: noKey, Status: 403, Body: typeSafeNoKey},
		{Name: "not_bearer", Err: core.Error{Kind: core.ErrInvalidAPIKey}, ReqHeaders: map[string]string{"authorization": "Basic dTpw"}, Status: 403, Body: typeSafeNoKey},
		{Name: "not_found", Err: core.Error{Kind: core.ErrNotFound}, Status: 404, Body: `{"detail":"Not Found"}`},
		{Name: "method", Err: core.Error{Kind: core.ErrMethodNotAllowed, Extra: map[string]any{"header:allow": "POST"}}, Status: 405, Body: `{"detail":"Method Not Allowed"}`, Headers: map[string]string{"allow": "POST"}},
		{Name: "invalid_request", Err: core.Error{Kind: core.ErrInvalidRequest, Message: "bad"}, Status: 400, Fields: map[string]any{"detail.error_type": "api_usage_error", "detail.message": "bad"}},
		{Name: "context_length", Err: core.Error{Kind: core.ErrContextLength}, Status: 400, Fields: map[string]any{"detail.error_type": "max_tokens_exceeded"}},
		{Name: "unknown_model", Err: core.Error{Kind: core.ErrModelNotFound}, Status: 400, Fields: map[string]any{"detail.error_type": "api_usage_error", "detail.message": "Unknown model 'jev-9'. Use GET /v1/models to list the available models."}},
		{Name: "too_large", Err: core.Error{Kind: core.ErrRequestTooLarge}, Status: 413, Fields: map[string]any{"detail.error_type": "api_usage_error"}},
		{Name: "rate_limit", Err: core.Error{Kind: core.ErrRateLimit, RetryAfter: 1200 * time.Millisecond}, Status: 429, Fields: map[string]any{"detail.error_type": "rate_limit_error"}, Headers: map[string]string{"retry-after": "2"}},
		{Name: "quota", Err: core.Error{Kind: core.ErrQuota, RetryAfter: time.Hour}, Status: 429, NoHeaders: []string{"retry-after"}},
		{Name: "blocked", Err: core.Error{Kind: core.ErrAccountSuspended, RetryAfter: time.Hour}, Status: 403, Fields: map[string]any{"detail.error_type": "permission_error"}, NoHeaders: []string{"retry-after", "retry-after-ms"}},
		{Name: "overloaded", Err: core.Error{Kind: core.ErrOverloaded, RetryAfter: 3 * time.Second}, Status: 529, Fields: map[string]any{"detail.error_type": "overloaded_error"}, Headers: map[string]string{"retry-after": "3"}},
		{Name: "server_error", Err: core.Error{Kind: core.ErrServerError}, Status: 500, Fields: map[string]any{"detail.error_type": "internal_server_error"}},
		{Name: "bad_gateway", Err: core.Error{Kind: core.ErrBadGateway}, Status: 502},
		{Name: "gateway_timeout", Err: core.Error{Kind: core.ErrGatewayTimeout}, Status: 504},
	}
}

func typeSafeProfile() Profile {
	return Profile{
		Routes: concat(
			routes("POST", "systemone", "/v1/systemone"),
			routes("GET", "models", "/v1/models"),
			routes("GET", "resource", "/health", "/openapi.json"),
		),
		Credential: credTypeSafe, Key: "ts-wwztest",
		Foreign:  []map[string]string{credOpenAI, credAnthropic, credOpenCode, credOpenRouter, credGemini, credAzure},
		Models:   "typesafe",
		Policy:   driver.LimitPolicy{Entities: []string{"ip", "key", "project", "account"}, TPMReserve: "none", ResetFormat: "seconds"},
		Surfaces: map[driver.Kind]Surface{driver.KindSystemOne: {RateLimit: RLNone, Errors: typeSafeErrorCases()}},
	}
}
