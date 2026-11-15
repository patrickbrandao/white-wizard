package server

import (
	"context"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/valyala/fasthttp"
	"github.com/valyala/fasthttp/fasthttputil"

	_ "github.com/patrickbrandao/white-wizard/internal/driver/azure"
)

// TestResponsesTruncatedJSON (audit of 2026-11-15, report 489): truncated
// bodies that end in a quote right after '{' or ',', or whose length meets
// the capacity of the body copy, get the 400 invalid_json of the fixture
// (testdata/real/openai/responses/invalid_json.json) on the Responses API
// of the openai and azure drivers, with or without a key, and never reach
// the data plane's recover.
func TestResponsesTruncatedJSON(t *testing.T) {
	fx := loadResponsesFixture(t, "invalid_json")
	logs := &syncBuffer{}
	eng := newEngine(t, fastCfg+`
models:
  - {id: gpt-4o-mini, latency: fast}
drivers:
  - {name: openai, prefix: /openai}
  - {name: azure, prefix: /azure}
`)
	s, err := New(eng, Options{Logger: slog.New(slog.NewTextHandler(logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ln := fasthttputil.NewInmemoryListener()
	go func() { _ = s.Serve(ln) }()
	h := &harness{t: t, s: s, eng: eng, ln: ln}
	h.cl = &fasthttp.Client{Dial: func(string) (net.Conn, error) { return h.dial(nil) }}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
		noLeaks(t)
	})
	// Without a key both drivers keep their order: the missing key is
	// refused first (the panic came before that refusal too).
	key := map[string]string{"api-key": "wwz-key-01"}
	routes := []struct {
		name, path string
		auth       map[string]string
		status     int
	}{
		{"openai", "/openai/v1/responses", map[string]string{"Authorization": "Bearer wwz-key-01"}, fx.Response.Status},
		{"openai no key", "/openai/v1/responses", nil, 401},
		{"azure v1", "/azure/openai/v1/responses", key, fx.Response.Status},
		{"azure api-version v1", "/azure/openai/v1/responses?api-version=v1", key, fx.Response.Status},
		{"azure preview", "/azure/openai/v1/responses?api-version=preview", key, fx.Response.Status},
		{"azure no key", "/azure/openai/v1/responses", nil, 401},
	}
	for _, r := range routes {
		for _, body := range []string{`{"`, `{"a":1,"`, `{"model"`} {
			resp := h.do("POST", r.path, r.auth, body)
			if resp.StatusCode() != r.status {
				t.Errorf("%s %s: status %d: %s", r.name, body, resp.StatusCode(), resp.Body())
				continue
			}
			if r.status != fx.Response.Status {
				continue
			}
			if r.name == "openai" && string(resp.Body()) != *fx.Response.Body {
				t.Errorf("%s %s: body\n got  %s\n want %s", r.name, body, resp.Body(), *fx.Response.Body)
			}
			if !strings.Contains(string(resp.Body()), `"invalid_json"`) {
				t.Errorf("%s %s: body %s", r.name, body, resp.Body())
			}
		}
	}
	if strings.Contains(logs.String(), "data plane panic") {
		t.Fatalf("panic logged:\n%s", logs.String())
	}
}
