//go:build linux || darwin

package server

import (
	"bufio"
	"crypto/tls"
	"errors"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valyala/fasthttp"
)

// With TLS on the data plane (audit of 2026-11-15, report 498) the reset
// faults and the disconnect watcher work on the socket under the TLS
// connection: connection_reset sends a RST, and a client that goes away
// while the response is being prepared cancels the request, whether it
// closes gracefully (close_notify) or abruptly.

const tlsWatchCfg = "server: {seed: 42, tls: {self_signed: true}}\n" + latCfg

func dialTLS(t *testing.T, base string) *tls.Conn {
	t.Helper()
	c, err := tls.Dial("tcp", strings.TrimPrefix(base, "https://"), &tls.Config{InsecureSkipVerify: true}) // #nosec G402 -- test certificate
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTLSClientGoneCancels(t *testing.T) {
	if !watchSupported {
		t.Skip("disconnect watcher not supported on this platform")
	}
	const body = `{"model":"wwz-fast","messages":[{"role":"user","content":"hi"}]}`
	slow := map[string]string{"Authorization": "Bearer wwz-key-01", "x-wwz-delay-ms": "5000"}
	for _, tc := range []struct {
		name  string
		close func(*tls.Conn)
	}{
		{"close_notify", func(c *tls.Conn) { _ = c.Close() }},
		{"fin", func(c *tls.Conn) { _ = c.NetConn().Close() }},
		// A TLS 1.2 alert record whose header arrives in two segments: the
		// watcher waits for the whole header.
		{"split_alert_header", func(c *tls.Conn) {
			_, _ = c.NetConn().Write([]byte{21, 3})
			time.Sleep(30 * time.Millisecond)
			_, _ = c.NetConn().Write([]byte{3, 0, 2})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, base := serveTLS(t, tlsWatchCfg)
			eng := s.eng.Load()
			c := dialTLS(t, base)
			defer c.Close()
			rawRequest(t, c, "/v1/chat/completions", body, slow)
			waitFor(t, "request in flight", 2*time.Second, func() bool { return eng.M.InFlight.Value("openai") == 1 })
			tc.close(c)
			waitFor(t, "request cancelled", 2*time.Second, func() bool { return eng.M.InFlight.Value("openai") == 0 })
		})
	}

	// Keep-alive over TLS: the watcher consumes no bytes, so the next
	// request on the connection is read whole.
	_, base := serveTLS(t, tlsWatchCfg)
	c := dialTLS(t, base)
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(c)
	auth := map[string]string{"Authorization": "Bearer wwz-key-01"}
	for i := 0; i < 3; i++ {
		rawRequest(t, c, "/v1/chat/completions", body, auth)
		var resp fasthttp.Response
		if err := resp.Read(br); err != nil || resp.StatusCode() != 200 {
			t.Fatalf("keep-alive request %d: %d, %v", i, resp.StatusCode(), err)
		}
	}
}

// TestTLSAlertRecord: a TLS 1.2 alert and a TLS 1.3 record of an alert's
// size count as the client leaving; a larger application data record (a
// pipelined request) or a handshake record does not.
func TestTLSAlertRecord(t *testing.T) {
	for _, tc := range []struct {
		h    [tlsHeader]byte
		want bool
	}{
		{[tlsHeader]byte{21, 3, 3, 0, 26}, true},   // TLS 1.2 alert (AES-GCM)
		{[tlsHeader]byte{23, 3, 3, 0, 19}, true},   // TLS 1.3 encrypted alert
		{[tlsHeader]byte{23, 3, 3, 0, 120}, false}, // application data
		{[tlsHeader]byte{22, 3, 3, 0, 19}, false},  // handshake
	} {
		if got := tlsAlert(tc.h); got != tc.want {
			t.Fatalf("%v: %v, want %v", tc.h, got, tc.want)
		}
	}
}

func TestTLSConnectionResetSendsRST(t *testing.T) {
	_, base := serveTLS(t, "server: {seed: 42, tls: {self_signed: true}}\n"+latCfg+`
models:
  - {id: m-f, latency: fast, errors: {rate: 100, types: [connection_reset]}}
`)
	for _, stream := range []bool{false, true} {
		c := dialTLS(t, base)
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		body := `{"model":"m-f","messages":[{"role":"user","content":"hi"}]}`
		if stream {
			body = `{"model":"m-f","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		}
		rawRequest(t, c, "/v1/chat/completions", body, map[string]string{"Authorization": "Bearer wwz-key-01"})
		var err error
		buf := make([]byte, 4096)
		for err == nil {
			_, err = c.Read(buf)
		}
		var ne net.Error
		if !errors.Is(err, syscall.ECONNRESET) || (errors.As(err, &ne) && ne.Timeout()) {
			t.Fatalf("stream %v: want a reset, got %v", stream, err)
		}
		_ = c.Close()
	}
}
