package admin

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// noTokenDo sends one request from a loopback peer to a server without a
// token, with the given Host and extra headers.
func noTokenDo(t *testing.T, s *Server, method, target, host, body string, hdr map[string]string) int {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:5000"
	req.Host = host
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	return w.Code
}

func TestNoTokenRefusesBrowserRequests(t *testing.T) {
	t.Setenv(TokenEnv, "")
	path := t.TempDir() + "/wwz.yaml"
	if err := os.WriteFile(path, []byte(fastCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newServer(t, fastCfg, func(o *Options) { o.Token = ""; o.ConfigPath = path })
	js := map[string]string{"Content-Type": "application/json"}
	cases := []struct {
		name, method, target, host, body string
		hdr                              map[string]string
		code                             int
	}{
		{"ipv4 host", "GET", "/admin/stats", "127.0.0.1:9000", "", nil, 200},
		{"ipv4 host without port", "GET", "/admin/stats", "127.0.0.1", "", nil, 200},
		{"localhost", "GET", "/admin/stats", "LocalHost:9000", "", nil, 200},
		{"ipv6 host", "GET", "/admin/stats", "[::1]:9000", "", nil, 200},
		{"ipv6 host without port", "GET", "/admin/stats", "[::1]", "", nil, 200},
		{"rebinding host", "GET", "/admin/stats", "evil.example:9000", "", nil, 403},
		{"other loopback ip", "GET", "/admin/stats", "127.0.0.2:9000", "", nil, 403},
		{"origin", "GET", "/admin/stats", "127.0.0.1:9000", "", map[string]string{"Origin": "http://evil.example"}, 403},
		{"same-origin post", "POST", "/admin/chaos/next", "127.0.0.1:9000", `{"type":"overloaded"}`, map[string]string{"Origin": "http://127.0.0.1:9000", "Content-Type": "application/json"}, 403},
		{"null origin", "POST", "/admin/reset", "127.0.0.1:9000", "", map[string]string{"Origin": "null", "Content-Type": "application/json"}, 403},
		{"text/plain", "POST", "/admin/chaos/next", "127.0.0.1:9000", `{"type":"overloaded"}`, map[string]string{"Content-Type": "text/plain"}, 415},
		{"form", "POST", "/admin/reset", "127.0.0.1:9000", "", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, 415},
		{"no content type", "POST", "/admin/entities/key/k/unblock", "127.0.0.1:9000", "", nil, 415},
		{"empty config reload as text", "POST", "/admin/config", "127.0.0.1:9000", "", map[string]string{"Content-Type": "text/plain"}, 415},
		{"empty config reload without type", "POST", "/admin/config", "127.0.0.1:9000", "", nil, 415},
		{"empty config reload as json", "POST", "/admin/config", "127.0.0.1:9000", "", js, 200},
		{"json reset", "POST", "/admin/reset", "127.0.0.1:9000", "", js, 200},
		{"merge patch", "POST", "/admin/config", "127.0.0.1:9000", `{"server":{"seed":7}}`, map[string]string{"Content-Type": "application/merge-patch+json"}, 200},
		{"scenarios yaml", "POST", "/admin/scenarios", "127.0.0.1:9000", "name: x\nsteps:\n  - respond: {text: hi}\n", map[string]string{"Content-Type": "application/yaml"}, 0},
		{"scenarios text/plain", "POST", "/admin/scenarios", "127.0.0.1:9000", "name: x\n", map[string]string{"Content-Type": "text/plain"}, 415},
		{"dashboard", "GET", "/dashboard", "evil.example", "", map[string]string{"Origin": "http://evil.example"}, 200},
		{"health", "GET", "/health", "evil.example", "", nil, 200},
	}
	for _, c := range cases {
		got := noTokenDo(t, s, c.method, c.target, c.host, c.body, c.hdr)
		if c.code == 0 {
			if got == 403 || got == 415 {
				t.Errorf("%s: refused with %d", c.name, got)
			}
			continue
		}
		if got != c.code {
			t.Errorf("%s: status %d, want %d", c.name, got, c.code)
		}
	}
}

// With a token the browser guard does not apply: the bearer is the defence.
func TestTokenSkipsBrowserGuard(t *testing.T) {
	s := newServer(t, fastCfg)
	req := httptest.NewRequest("POST", "/admin/reset", nil)
	req.Host = "evil.example"
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Authorization", "Bearer "+testToken)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}
