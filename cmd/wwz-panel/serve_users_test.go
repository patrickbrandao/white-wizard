package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestServeYAMLUsersRemoved: serve disables a yaml user only when the
// panel.yaml declares the users key; a boot without the file leaves it
// active (ADR 0077, item 8).
func TestServeYAMLUsersRemoved(t *testing.T) {
	panelEnv(t)
	h, err := fast.Hash("pw")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "panel.yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	disabled := func() bool {
		t.Helper()
		p := setupPanel(t)
		u, err := p.st.Users.GetByName(context.Background(), "ana")
		if err != nil {
			t.Fatal(err)
		}
		return u.Disabled
	}
	t.Setenv("WWZ_PANEL_CONFIG", write("users:\n  - {name: ana, role: viewer, password_hash: \""+h+"\"}\n"))
	if disabled() {
		t.Fatal("ana desativada com o panel.yaml")
	}
	t.Setenv("WWZ_PANEL_CONFIG", "")
	if disabled() {
		t.Fatal("boot sem panel.yaml desativou ana")
	}
	t.Setenv("WWZ_PANEL_CONFIG", write("log_level: info\n"))
	if disabled() {
		t.Fatal("panel.yaml sem users desativou ana")
	}
	t.Setenv("WWZ_PANEL_CONFIG", write("users: []\n"))
	if !disabled() {
		t.Fatal("users vazio não desativou ana")
	}
}
