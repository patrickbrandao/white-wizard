package oai_test

import (
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver/oai"
)

// countRec counts the status and header writes.
type countRec struct {
	*rec
	sets int
}

func (r *countRec) Status(c int)       { r.sets++; r.rec.Status(c) }
func (r *countRec) Header(k, v string) { r.sets++; r.rec.Header(k, v) }

// TestStreamOpenOnce: Open writes the status and every header Start writes
// (the dialect's and the response's), and Start after it writes none
// again: a writer that opens the response before Start, as OpenRouter's
// keep-alive does, sends one complete head.
func TestStreamOpenOnce(t *testing.T) {
	h := oai.DefaultHooks()
	rp := resp()
	rp.Headers = map[string]string{"x-wwz-seed": "7"}

	plain := newRec()
	must(t, oai.NewStream(&h, plain, chatReq(), nil).Start(rp))

	w := &countRec{rec: newRec()}
	s := oai.NewStream(&h, w, chatReq(), nil)
	s.Open(rp)
	if w.status != 200 || w.headers["Content-Type"] != "text/event-stream; charset=utf-8" || w.headers["x-wwz-seed"] != "7" {
		t.Fatalf("Open: status %d, headers %v", w.status, w.headers)
	}
	if len(w.headers) != len(plain.headers) {
		t.Fatalf("Open wrote %v, Start alone writes %v", w.headers, plain.headers)
	}
	if w.body.Len() != 0 {
		t.Fatalf("Open wrote a body: %q", w.body.String())
	}
	n := w.sets
	must(t, s.Start(rp))
	must(t, s.Finish(core.FinishStop, core.Usage{}, false))
	if w.sets != n {
		t.Errorf("Start after Open set the status or a header again (%d writes, were %d)", w.sets, n)
	}
	if len(w.data(t)) == 0 {
		t.Error("no chunk after Start")
	}
}
