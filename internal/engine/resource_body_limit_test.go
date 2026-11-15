package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/core"
	"github.com/patrickbrandao/white-wizard/internal/driver"
	"github.com/patrickbrandao/white-wizard/internal/engine"
)

// TestResourceBodyTooLarge: server.max_request_body_mb also holds on the
// auxiliary routes (ADR 0077, item 16), answered in the driver's format
// and, as on the inference routes, before the credential is looked at.
func TestResourceBodyTooLarge(t *testing.T) {
	e := newEngine(t, covHandleCfg+"keys:\n  - {key: good-key}\n")
	big := `{"model": "h-plain", "pad": "` + strings.Repeat("x", 1100*1024) + `"}`
	for _, c := range []struct {
		drv, method, path string
		kind              driver.Kind
		headers           map[string]string
		status            int
		marker            string
	}{
		// Gemini's ErrRequestTooLarge is its 400 INVALID_ARGUMENT.
		{"gemini", "POST", "/v1beta/cachedContents", driver.KindResource, map[string]string{"x-goog-api-key": "bad-key"}, 400, "Request payload size exceeds the limit"},
		{"gemini", "POST", "/v1beta/cachedContents", driver.KindResource, map[string]string{"x-goog-api-key": "good-key"}, 400, "Request payload size exceeds the limit"},
		{"openrouter", "POST", "/api/v1/keys", driver.KindKeyInfo, map[string]string{"Authorization": "Bearer bad-key"}, 413, ""},
	} {
		h := driver.MapHeaders{"x-wwz-path": c.path}
		for k, v := range c.headers {
			h[strings.ToLower(k)] = v
		}
		drv, err := driver.New(c.drv, nil)
		if err != nil {
			t.Fatal(err)
		}
		in := resourceInput(drv, c.kind, c.method, c.path, h, big)
		w := core.NewMemWriter()
		e.Handle(context.Background(), in, w)
		if w.StatusCode() != c.status || !strings.Contains(string(w.Body()), c.marker) {
			t.Errorf("%s %s %v: %d %s", c.drv, c.path, c.headers, w.StatusCode(), w.Body())
		}
	}
	// Within the limit the route is served as before.
	h := driver.MapHeaders{"x-wwz-path": "/v1beta/cachedContents", "x-goog-api-key": "good-key"}
	drv, _ := driver.New("gemini", nil)
	w := core.NewMemWriter()
	e.Handle(context.Background(), resourceInput(drv, driver.KindResource, "GET", "/v1beta/cachedContents", h, ""), w)
	if w.StatusCode() != 200 {
		t.Fatalf("list within the limit: %d %s", w.StatusCode(), w.Body())
	}
}

func resourceInput(drv driver.Driver, kind driver.Kind, method, path string, h driver.MapHeaders, body string) engine.Input {
	h[driver.MethodHeader] = method // the data plane sets it
	return engine.Input{Driver: drv, Kind: kind, Method: method, Path: path, Headers: h, Body: []byte(body), ClientIP: "127.0.0.1"}
}
