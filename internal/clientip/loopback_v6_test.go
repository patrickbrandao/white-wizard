package clientip

import "testing"

// TestDefaultTrustsIPv6Loopback: with no configured list, a proxy on ::1 is
// trusted like one on 127.0.0.1, and its X-Forwarded-For is honoured
// (ADR 0077, item 27).
func TestDefaultTrustsIPv6Loopback(t *testing.T) {
	r, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, peer := range []string{"[::1]:40000", "127.0.0.1:40000"} {
		if got := r.Resolve(peer, "203.0.113.9", "").ClientIP; got != "203.0.113.9" {
			t.Errorf("peer %s: client IP %q, want the X-Forwarded-For one", peer, got)
		}
	}
}
