package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/panel/auth"
	"github.com/patrickbrandao/white-wizard/internal/panel/config"
	"github.com/patrickbrandao/white-wizard/internal/panel/store"
)

// setupPanel loads the configuration from the environment and builds the
// panel as serve does.
func setupPanel(t *testing.T) *panel {
	t.Helper()
	cfg, err := config.Load(config.Flags{}, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	p, err := setup(context.Background(), cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.close)
	return p
}

// proxied builds a request from the TCP peer remote with the given
// X-Forwarded-For and X-Real-IP ("" = absent).
func proxied(method, path, body, remote, xff, xri string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = remote
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}
	if xri != "" {
		r.Header.Set("X-Real-Ip", xri)
	}
	return r
}

// TestServeClientIPBehindProxy: with trusted_proxies, the login limiter,
// sessions.ip and audit.ip use the client derived from X-Forwarded-For of a
// trusted peer; an untrusted peer has its headers ignored (ADR 0077, item 7).
func TestServeClientIPBehindProxy(t *testing.T) {
	panelEnv(t)
	t.Setenv("WWZ_PANEL_TRUSTED_PROXIES", "192.0.2.0/24")
	p := setupPanel(t)
	h := p.routes()
	login := func(remote, xff, xri, password string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		body := `{"username":"chefe","password":"` + password + `"}`
		h.ServeHTTP(w, proxied(http.MethodPost, "/api/v1/login", body, remote, xff, xri))
		return w
	}
	const proxy = "192.0.2.1:40000"
	for i := range 10 {
		if w := login(proxy, "203.0.113.9", "", "errada"); w.Code != http.StatusUnauthorized {
			t.Fatalf("tentativa %d: %d", i+1, w.Code)
		}
	}
	if w := login(proxy, "203.0.113.9", "", "errada"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("11ª tentativa do mesmo cliente: %d", w.Code)
	}
	// Another client behind the same proxy is not blocked.
	w := login(proxy, "198.51.100.20, 192.0.2.5", "", "senha-forte")
	if w.Code != http.StatusOK {
		t.Fatalf("outro cliente atrás do proxy: %d %s", w.Code, w.Body)
	}
	if ip := sessionIP(t, p.st, w.Result().Cookies()); ip != "198.51.100.20" {
		t.Fatalf("sessions.ip: %q", ip)
	}
	// An untrusted peer forging the headers of the blocked client is keyed
	// (and recorded) by its own address.
	w = login("198.51.100.7:5555", "203.0.113.9", "203.0.113.9", "senha-forte")
	if w.Code != http.StatusOK {
		t.Fatalf("peer não confiável com XFF forjado: %d", w.Code)
	}
	if ip := sessionIP(t, p.st, w.Result().Cookies()); ip != "198.51.100.7" {
		t.Fatalf("sessions.ip do peer não confiável: %q", ip)
	}
	for _, c := range []struct{ remote, xff, xri, want string }{
		{proxy, "203.0.113.11", "", "203.0.113.11"},
		{proxy, "", "203.0.113.12", "203.0.113.12"},
		{"198.51.100.7:5555", "203.0.113.11", "203.0.113.12", "198.51.100.7"},
	} {
		if got := p.api.ActorOf(proxied(http.MethodPost, "/", "", c.remote, c.xff, c.xri)).IP; got != c.want {
			t.Errorf("ActorOf(%s, xff=%q, xri=%q) = %q, quer %q", c.remote, c.xff, c.xri, got, c.want)
		}
	}
}

// TestServeClientIPDefault: without trusted_proxies the panel trusts no
// proxy, not even private or documentation ranges: RemoteAddr wins.
func TestServeClientIPDefault(t *testing.T) {
	panelEnv(t)
	p := setupPanel(t)
	if got := p.api.ActorOf(proxied(http.MethodPost, "/", "", "192.0.2.1:40000", "203.0.113.11", "203.0.113.12")).IP; got != "192.0.2.1" {
		t.Fatalf("padrão: %q", got)
	}
}

// TestServeClientIPInvalid: an invalid list aborts the boot naming the field.
func TestServeClientIPInvalid(t *testing.T) {
	panelEnv(t)
	t.Setenv("WWZ_PANEL_TRUSTED_PROXIES", "192.0.2.0/24,proxy-do-traefik")
	var errb bytes.Buffer
	if code := runServe(context.Background(), nil, io.Discard, &errb, nil); code != exitError ||
		!strings.Contains(errb.String(), "WWZ_PANEL_TRUSTED_PROXIES") {
		t.Fatalf("lista inválida: %d %s", code, errb.String())
	}
}

// sessionIP reads sessions.ip of the session cookie in cookies.
func sessionIP(t *testing.T, st *store.Store, cookies []*http.Cookie) string {
	t.Helper()
	for _, c := range cookies {
		if c.Name != auth.SessionCookie {
			continue
		}
		body, _, _ := strings.Cut(c.Value, ".")
		raw, err := base64.RawURLEncoding.DecodeString(body)
		if err != nil {
			t.Fatal(err)
		}
		sess, err := st.Sessions.Get(context.Background(), store.HashSessionID(raw))
		if err != nil {
			t.Fatal(err)
		}
		return sess.IP
	}
	t.Fatal("sem cookie de sessão")
	return ""
}

// TestClientIPFuncInvalid covers the guard behind config validation.
func TestClientIPFuncInvalid(t *testing.T) {
	if _, err := clientIPFunc([]string{"10.0.0.0/33"}); err == nil || !strings.Contains(err.Error(), "trusted_proxies") {
		t.Fatalf("lista inválida: %v", err)
	}
}
