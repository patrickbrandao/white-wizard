package admin

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The reload from the file (SIGHUP and empty POST /admin/config) and the
// patch log the warnings of the applied configuration, as the boot does
// (ADR 0077, item 5).
func TestReloadAndPatchLogWarnings(t *testing.T) {
	var buf bytes.Buffer
	path := filepath.Join(t.TempDir(), "wwz.yaml")
	if err := os.WriteFile(path, []byte(fastCfg+"logging: {http: true}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newServer(t, fastCfg, func(o *Options) {
		o.Logger = slog.New(slog.NewTextHandler(&buf, nil))
		o.ConfigPath = path
	})
	if _, err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "logging.http is accepted but has no effect") {
		t.Errorf("reload did not log the warning: %s", buf.String())
	}
	buf.Reset()
	if _, err := s.Patch([]byte(`{"metrics":{"enabled":false}}`)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "metrics.enabled is accepted but has no effect") {
		t.Errorf("patch did not log the warning: %s", buf.String())
	}
}
