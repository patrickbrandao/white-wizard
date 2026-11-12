package engine

import (
	"bytes"
	"context"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/limits"
)

// finishCtxStore keeps the error of the context of every Finish.
type finishCtxStore struct {
	limits.Store
	ctxErrs []error
}

func (s *finishCtxStore) Finish(ctx context.Context, req limits.FinishRequest) error {
	s.ctxErrs = append(s.ctxErrs, ctx.Err())
	if err := ctx.Err(); err != nil {
		return err // what a store over the network does: nothing is sent
	}
	return s.Store.Finish(ctx, req)
}

// TestForgedRefusalEventWithClientGone: the error event of a refused forged
// request (spec 020) reaches the store even when the client is already
// gone: the engine sends it on a context that is not cancelled.
func TestForgedRefusalEventWithClientGone(t *testing.T) {
	var logBuf bytes.Buffer
	e, drv := strictEngine(t, "claude-code", &logBuf)
	store := &finishCtxStore{Store: e.Store}
	e.Store = store
	forged := bytes.Replace(ccFixture(t, "004-sdk-cli-apikey-turn.raw"), []byte("?beta=true"), nil, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := core.NewMemWriter()
	e.Handle(ctx, rawInput(t, drv, forged), w)
	if w.StatusCode() != 403 {
		t.Fatalf("%d %s", w.StatusCode(), w.Body())
	}
	if len(store.ctxErrs) != 1 || store.ctxErrs[0] != nil {
		t.Fatalf("Finish of the refusal ran on contexts with %v", store.ctxErrs)
	}
	evs, err := e.Store.Events(context.Background(), 1)
	if err != nil || len(evs) != 1 || evs[0].Type != "error" || evs[0].Error != "forged_request" || evs[0].Fields["reason"] != "query" {
		t.Fatalf("event of the refusal: %+v, %v", evs, err)
	}
}
