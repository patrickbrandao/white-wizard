//go:build linux || darwin

package server

import (
	"errors"
	"net"
	"os"
	"sync"
	"syscall"
	"time"
)

// watchSupported reports whether watchDisconnect detects a client that went
// away while the response is still being prepared.
const watchSupported = true

// watchDisconnect calls onGone when the peer of c closes or resets the
// connection. It peeks at the socket (MSG_PEEK) through the runtime
// netpoller, so it consumes no bytes and costs one parked goroutine. Data
// from the client (a pipelined request) ends the watch without calling
// onGone. The returned stop function ends the watch and restores the read
// deadline; it must be called before fasthttp reads from c again and is safe
// to call more than once. Under TLS the socket below is watched, and a TLS
// alert record from the client (close_notify on a graceful close) counts as
// gone, like a FIN: see tlsAlert. Connections that are not sockets (in
// memory pipes) are not watched: stop is a no-op and the transport still
// notices the disconnect on the next streamed write.
func watchDisconnect(c net.Conn, onGone func()) (stop func()) {
	tlsRecords := false
	if raw := rawConn(c); raw != c {
		c, tlsRecords = raw, true
	}
	sc, ok := c.(syscall.Conn)
	if !ok {
		return func() {}
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return func() {}
	}
	var (
		mu      sync.Mutex
		stopped bool
		done    = make(chan struct{})
	)
	go func() {
		defer close(done)
		var buf [tlsHeader]byte
		peek := buf[:1]
		if tlsRecords {
			peek = buf[:]
		}
		for {
			gone := false
			err := rc.Read(func(fd uintptr) bool {
				n, _, rerr := syscall.Recvfrom(int(fd), peek, syscall.MSG_PEEK)
				if rerr == syscall.EAGAIN || rerr == syscall.EINTR {
					return false // wait for readability
				}
				if rerr == nil && tlsRecords && n > 0 {
					if n < tlsHeader {
						return false // wait for the rest of the record header
					}
					gone = tlsAlert(buf)
					return true
				}
				gone = n == 0 || rerr != nil
				return true
			})
			if err == nil {
				if gone {
					onGone()
				}
				return
			}
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				onGone() // the socket itself failed
				return
			}
			// A deadline fired: ours (stop) or fasthttp's read timeout,
			// which does not apply while the handler runs.
			mu.Lock()
			if stopped {
				mu.Unlock()
				return
			}
			_ = c.SetReadDeadline(time.Time{})
			mu.Unlock()
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			mu.Lock()
			stopped = true
			_ = c.SetReadDeadline(time.Unix(1, 0))
			mu.Unlock()
			<-done
			_ = c.SetReadDeadline(time.Time{})
		})
	}
}

// tlsHeader is the size of a TLS record header: type, version, length.
const tlsHeader = 5

// tlsAlert reports whether the record header h starts an alert from the
// client: TLS 1.2 sends it with the alert type (21) in the clear; TLS 1.3
// encrypts it as application data (23) of 19 bytes (the 2-byte alert, the
// inner type byte and the 16-byte AEAD tag of every TLS 1.3 suite). Any
// other record is data from the client (a pipelined request), which ends
// the watch without calling onGone. A client alert is close_notify or a
// fatal one: either way the client is done with the connection.
func tlsAlert(h [tlsHeader]byte) bool {
	length := int(h[3])<<8 | int(h[4])
	return h[0] == 21 || (h[0] == 23 && length == 19)
}
