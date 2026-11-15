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

// POST /admin/scenarios loads a scenario with repeat, goto and fallback
// (accepted and not executed, ADR 0077 item 6) and logs one warning for
// each; the response does not change.
func TestPostScenariosLogsInertFields(t *testing.T) {
	var buf bytes.Buffer
	s := newServer(t, fastCfg, func(o *Options) {
		o.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	})
	body := "name: inert\nfallback: echo\nsteps:\n  - id: s1\n    content: hi\n    repeat: {times: 2}\n    goto: s1\n"
	r := do(t, s, "POST", "/admin/scenarios", "application/yaml", body)
	want(t, r, 200)
	if strings.TrimSpace(string(r.body)) != `{"loaded":["inert"],"replaced":[]}` {
		t.Fatalf("body: %s", r.body)
	}
	if n := strings.Count(buf.String(), "is accepted but not executed in this version"); n != 3 {
		t.Fatalf("%d warnings, logs:\n%s", n, buf.String())
	}
}
