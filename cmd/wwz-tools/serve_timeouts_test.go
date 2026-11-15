package main

import (
	"testing"
	"time"

	"github.com/patrickbrandao/white-wizard/internal/tools"
)

// TestWriteTimeout: the write deadline covers the longest simulated wait
// (latency or injected timeout) plus a margin, so it never cuts a call
// (audit 484).
func TestWriteTimeout(t *testing.T) {
	cfg := tools.DefaultConfig()
	if got := writeTimeout(cfg); got != tools.DefaultTimeout+writeMargin {
		t.Fatalf("default: %s", got)
	}
	cfg.Latency.Max = 2 * time.Minute
	if got := writeTimeout(cfg); got != 2*time.Minute+writeMargin {
		t.Fatalf("global latency: %s", got)
	}
	cfg.Tools[tools.ToolFetchURL] = tools.ToolConfig{Latency: &tools.Range{Max: 5 * time.Minute}}
	if got := writeTimeout(cfg); got != 5*time.Minute+writeMargin {
		t.Fatalf("tool latency: %s", got)
	}
}
