package typesafe

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
)

// render writes the SystemOneResponse of req: model, one answer per
// question under the question's name and in the request's order, and
// usage (documented field order).
//
// The engine's generated text is not part of the API and is dropped, with
// one exception that lets scenarios script the answers: when the content is
// a JSON object, each member named after a question sets that question's
// answer (a number for a noul or the level of a score, the option of a
// choice, the edges of a box, or a whole answer object with "type").
func render(req *core.Request, resp *core.Response) []byte {
	p, _ := decode(req.Raw)
	var script []entry
	if c := []byte(strings.TrimSpace(resp.Content)); kindOf(c) == 'o' && json.Valid(c) {
		script = entries(c)
	}
	seed := [][]byte{[]byte(resp.Model), p.state}
	var b strings.Builder
	b.WriteString(`{"model":` + quote(resp.Model) + `,"answers":{`)
	for i, q := range p.questions {
		if i > 0 {
			b.WriteByte(',')
		}
		s, _ := field(script, q.name)
		b.WriteString(quote(q.name) + ":" + answer(q, seed, s))
	}
	b.WriteString(`},"usage":{"input_tokens":` + strconv.Itoa(resp.Usage.PromptTokens) +
		`,"output_tokens":` + strconv.Itoa(outputTokens(p.questions)) + `}}`)
	return []byte(b.String())
}

func (d *Driver) WriteResponse(w core.ResponseWriter, req *core.Request, resp *core.Response, _ *core.RateLimitState) error {
	writeJSON(w, req, render(req, resp), resp.Headers)
	return nil
}

// stream is the StreamWriter of an API that never streams: the request has
// no stream option, so the engine only reaches it when something else
// asks for a stream. It buffers the text and answers the same JSON body at
// the end.
type stream struct {
	d    *Driver
	w    core.ResponseWriter
	req  *core.Request
	resp core.Response
	text strings.Builder
	last []byte
	done bool
}

func (d *Driver) StreamWriter(w core.ResponseWriter, req *core.Request, _ *core.RateLimitState) core.StreamWriter {
	return &stream{d: d, w: w, req: req}
}

func (s *stream) Start(resp *core.Response) error {
	s.resp = *resp
	return nil
}
func (s *stream) ReasoningDelta(string) error             { return nil }
func (s *stream) TextDelta(t string) error                { s.text.WriteString(t); return nil }
func (s *stream) ToolCallStart(int, string, string) error { return nil }
func (s *stream) ToolArgsDelta(int, string) error         { return nil }
func (s *stream) ToolCallEnd(int) error                   { return nil }
func (s *stream) Ping() error                             { return nil }

func (s *stream) Finish(_ core.FinishReason, usage core.Usage, _ bool) error {
	if s.done {
		return nil
	}
	s.done = true
	s.resp.Content, s.resp.Usage = s.text.String(), usage
	s.last = render(s.req, &s.resp)
	writeJSON(s.w, s.req, s.last, s.resp.Headers)
	return nil
}

func (s *stream) Error(e *core.Error) error {
	if s.done {
		return nil
	}
	s.done = true
	s.d.WriteError(s.w, s.req, e, nil)
	return nil
}

func (s *stream) Raw(p []byte) error {
	s.last = p
	_, err := s.w.Write(p)
	return err
}
func (s *stream) LastFrame() []byte { return s.last }
func (s *stream) Close() error      { return s.w.Flush() }

// defaultDescription is the description of a model that declares none
// (the OpenAPI example).
const defaultDescription = "General-purpose system one model."

// ListModels answers GET /v1/models: {"models": [{"name", "description",
// "release_date"}]}. The real listing has the aliases and not the
// versioned ids (documented), so a model with aliases is listed once per
// alias and one without them by its id.
func (d *Driver) ListModels(w core.ResponseWriter, req *core.Request, models []driver.ModelInfo) {
	var items []string
	for _, m := range models {
		if m.Cfg == nil {
			continue
		}
		desc, date := defaultDescription, ""
		if m.Cfg.Created > 0 {
			date = time.Unix(m.Cfg.Created, 0).UTC().Format(time.DateOnly)
		}
		if v, ok := m.Cfg.Extra["description"]; ok {
			desc = fmt.Sprint(v)
		}
		switch v := m.Cfg.Extra["release_date"].(type) {
		case nil:
		case time.Time:
			date = v.UTC().Format(time.DateOnly)
		default:
			date = fmt.Sprint(v)
		}
		names := m.Cfg.Aliases
		if len(names) == 0 {
			names = []string{m.Cfg.ID}
		}
		for _, n := range names {
			items = append(items, `{"name":`+quote(n)+`,"description":`+quote(desc)+`,"release_date":`+quote(date)+`}`)
		}
	}
	writeJSON(w, req, []byte(`{"models":[`+strings.Join(items, ",")+`]}`), nil)
}

// GetModel: the API has no route for one model (observed: 404).
func (d *Driver) GetModel(w core.ResponseWriter, req *core.Request, _ *driver.ModelInfo, _ string) {
	d.WriteError(w, req, &core.Error{Kind: core.ErrNotFound}, nil)
}
