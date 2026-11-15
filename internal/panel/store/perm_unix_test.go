//go:build unix

package store

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// wantPerm fails when path is not mode 0600.
func wantPerm(t *testing.T, path string) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if p := fi.Mode().Perm(); p != 0o600 {
		t.Errorf("%s: permissão %o, want 600", filepath.Base(path), p)
	}
}

// TestOpenPrivateFiles: the database holds password hashes and the session
// key, so it and its -wal/-shm are 0600 under the common umask 022, also
// when an older panel left them 0644.
func TestOpenPrivateFiles(t *testing.T) {
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })

	path := filepath.Join(t.TempDir(), "panel.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		wantPerm(t, p)
	}
	_ = s.Close()

	// Files of an older panel, 0644 (the -wal/-shm left by a crash).
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			if err := os.WriteFile(p, nil, 0o644); err != nil { //nolint:gosec // G306: the old mode under test
				t.Fatal(err)
			}
		}
		if err := os.Chmod(p, 0o644); err != nil { //nolint:gosec // G302: the old mode under test
			t.Fatal(err)
		}
	}
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		wantPerm(t, p)
	}
}

// TestOpenPrivateFilesError: a -wal that cannot be set 0600 (a symlink
// loop) fails Open instead of leaving it as it was.
func TestOpenPrivateFilesError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.db")
	if err := os.Symlink(path+"-wal", path+"-wal"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, path); err == nil {
		t.Fatal("-wal em laço de symlink aceito")
	}
}
