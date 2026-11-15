package main

import (
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"
)

// TestAdminHTTPServerDeadlines: the control plane bounds writes and idle
// keep-alives, so a peer that stops reading cannot hold a connection (and
// what it was writing) forever (audit 484).
func TestAdminHTTPServerDeadlines(t *testing.T) {
	hs := adminHTTPServer(http.NotFoundHandler(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if hs.ReadHeaderTimeout != 10*time.Second || hs.WriteTimeout != 30*time.Second || hs.IdleTimeout != 2*time.Minute || hs.ErrorLog == nil {
		t.Fatalf("server = %+v", hs)
	}
}
