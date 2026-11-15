package server

import (
	"bufio"
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/valyala/fasthttp"
)

// A direct write of a stream gets directWriteIdle to make progress (audit
// of 2026-11-15, report 497): a client that stops reading without closing
// the connection counts as gone, the request finishes as client_gone and
// the concurrency slot comes back. The deadline bounds each write, never
// the stream.

const writeDeadlineCfg = `
server: {auth: keys, seed: 42}
store: {kind: memory}
keys:
  - {key: k-one, label: one, limits: {concurrency: 1}}
profiles:
  latency:
    zero: {}
    paced: {ttft: 0ms, pacing: {tokens_per_second: 100000}}
    gappy: {ttft: 0ms, itl: 150ms}
  generation:
    huge: {output_tokens: {dist: fixed, value: 400000}}
    few: {output_tokens: {dist: fixed, value: 4}}
models:
  - {id: m-huge, latency: paced, generation: huge, errors: none, max_output: 400000, context_window: 1000000}
  - {id: m-gappy, latency: gappy, generation: few, errors: none}
`

// smallBuffers shrinks the socket buffers of each accepted connection, so
// a client that stops reading blocks the server's writes within a few KiB.
type smallBuffers struct{ net.Listener }

func (l smallBuffers) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetWriteBuffer(4096)
	}
	return c, err
}

// serveLoopback starts yaml on a real loopback listener.
func serveLoopback(t *testing.T, yaml string) (*Server, string) {
	t.Helper()
	s, err := New(newEngine(t, yaml), Options{Logger: quietLog})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve(smallBuffers{ln}) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
		noLeaks(t)
	})
	return s, ln.Addr().String()
}

func shortWriteIdle(t *testing.T, d time.Duration) {
	t.Helper()
	old := directWriteIdle
	t.Cleanup(func() { directWriteIdle = old })
	directWriteIdle = d
}

func rawStreamRequest(model string) string {
	body := `{"model":"` + model + `","stream":true,"messages":[{"role":"user","content":"hello"}]}`
	return "POST /v1/chat/completions HTTP/1.1\r\nHost: wwz\r\nAuthorization: Bearer k-one\r\nContent-Type: application/json\r\nContent-Length: " +
		strconv.Itoa(len(body)) + "\r\n\r\n" + body
}

func TestStreamDirectWriteDeadline(t *testing.T) {
	shortWriteIdle(t, 50*time.Millisecond)
	s, addr := serveLoopback(t, writeDeadlineCfg)
	eng := s.eng.Load()

	// A client that reads the head of the stream and then stops reading.
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.(*net.TCPConn).SetReadBuffer(4096)
	if _, err := io.WriteString(c, rawStreamRequest("m-huge")); err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 512)
	if _, err := io.ReadAtLeast(c, head, 64); err != nil || !strings.HasPrefix(string(head), "HTTP/1.1 200") {
		t.Fatalf("head %q, %v", head, err)
	}
	waitFor(t, "the stuck stream to end", 10*time.Second, func() bool {
		return eng.M.Streams.Value("openai") == 0 && eng.M.InFlight.Value("openai") == 0
	})
	evs, err := eng.Store.Events(context.Background(), 1)
	if err != nil || len(evs) != 1 || evs[0].Type != "error" || evs[0].Error != "client_gone" || evs[0].Status != 200 {
		t.Fatalf("events %+v, %v", evs, err)
	}

	// The slot came back, and a stream whose writes are farther apart than
	// directWriteIdle, read normally, is not cut. The connection is then
	// reused for a plain response, which fasthttp writes without a deadline
	// of its own: the one left by the stream is gone.
	c2, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	_ = c2.SetDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(c2)
	if _, err := io.WriteString(c2, rawStreamRequest("m-gappy")); err != nil {
		t.Fatal(err)
	}
	if body := readChunked(t, br); !strings.HasSuffix(strings.TrimSpace(body), "data: [DONE]") {
		t.Fatalf("slow stream cut: %q", body)
	}
	time.Sleep(3 * directWriteIdle)
	plain := `{"model":"m-gappy","messages":[{"role":"user","content":"hello"}]}`
	if _, err := io.WriteString(c2, "POST /v1/chat/completions HTTP/1.1\r\nHost: wwz\r\nAuthorization: Bearer k-one\r\nContent-Type: application/json\r\nContent-Length: "+
		strconv.Itoa(len(plain))+"\r\n\r\n"+plain); err != nil {
		t.Fatal(err)
	}
	var resp fasthttp.Response
	if err := resp.Read(br); err != nil || resp.StatusCode() != 200 {
		t.Fatalf("plain response on the reused connection: %d, %v", resp.StatusCode(), err)
	}
}

// readChunked reads one chunked HTTP/1.1 response from br and returns the
// body.
func readChunked(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "HTTP/1.1 200") {
		t.Fatalf("status %q, %v", line, err)
	}
	for {
		line, err = br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	var body strings.Builder
	for {
		line, err = br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, ch := range strings.TrimSpace(line) {
			n *= 16
			switch {
			case ch >= '0' && ch <= '9':
				n += int(ch - '0')
			case ch >= 'a' && ch <= 'f':
				n += int(ch-'a') + 10
			default:
				t.Fatalf("chunk size %q", line)
			}
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(br, buf); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return body.String()
		}
		body.Write(buf[:n])
	}
}

// deadlineConn records the write deadlines set on it; writes vanish.
type deadlineConn struct {
	net.Conn
	deadlines []time.Time
}

func (c *deadlineConn) Write(p []byte) (int, error) { return len(p), nil }

func (c *deadlineConn) SetWriteDeadline(d time.Time) error {
	c.deadlines = append(c.deadlines, d)
	return nil
}

// TestStreamWriteDeadlineKeepsWriteTimeout: a chunk write gets
// directWriteIdle, never past the absolute server.write_timeout; at the end
// of the stream the deadline is cleared only when fasthttp would not reset
// it (no write_timeout).
func TestStreamWriteDeadlineKeepsWriteTimeout(t *testing.T) {
	for _, wt := range []time.Duration{0, 50 * time.Millisecond} {
		c := &deadlineConn{}
		w := newFastWriter(&fasthttp.RequestCtx{}, func() {}, 0, false)
		w.writeTimeout = wt
		t0 := time.Now()
		w.startStreaming(c)
		w.direct = true
		if err := w.WriteFrame([]byte("data: x\n\n")); err != nil {
			t.Fatal(err)
		}
		w.endStream()
		if _, err := w.Read(make([]byte, 16)); err != io.EOF {
			t.Fatalf("write_timeout %v: read %v", wt, err)
		}
		_ = w.Close()
		limit := t0.Add(directWriteIdle + time.Second)
		if wt > 0 {
			limit = t0.Add(wt + 10*time.Millisecond)
		}
		if len(c.deadlines) == 0 || c.deadlines[0].Before(t0) || c.deadlines[0].After(limit) {
			t.Fatalf("write_timeout %v: deadlines %v (start %v)", wt, c.deadlines, t0)
		}
		cleared := !c.deadlines[len(c.deadlines)-1].IsZero()
		if cleared == (wt == 0) {
			t.Fatalf("write_timeout %v: deadlines %v", wt, c.deadlines)
		}
	}
}
