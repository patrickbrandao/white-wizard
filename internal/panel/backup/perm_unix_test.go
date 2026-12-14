//go:build unix

package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestSnapshotPrivate: the snapshot is a copy of the database (password
// hashes, session key), so it is 0600 under the common umask 022, also when
// it replaces a 0644 snapshot of the same day.
func TestSnapshotPrivate(t *testing.T) {
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })
	tmp := t.TempDir()
	st := seed(t, filepath.Join(tmp, "panel.db"))
	defer func() { _ = st.Close() }()
	dir := filepath.Join(tmp, "bk")
	for range 2 {
		p, err := Snapshot(context.Background(), st.DB(), dir, day0, 7)
		if err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Fatalf("snapshot com permissão %o, want 600", perm)
		}
		if err := Verify(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(p, 0o644) //nolint:gosec // G302: the old mode the next round replaces
	}
}

// TestSnapshotTmpBlocked: a read-only directory fails before VACUUM INTO.
func TestSnapshotTmpBlocked(t *testing.T) {
	tmp := t.TempDir()
	st := seed(t, filepath.Join(tmp, "panel.db"))
	defer func() { _ = st.Close() }()
	dir := filepath.Join(tmp, "bk")
	if os.Geteuid() == 0 {
		// Root bypasses directory permissions. An oversized name still fails.
		dir = filepath.Join(tmp, strings.Repeat("x", 1024))
	} else if err := os.MkdirAll(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(context.Background(), st.DB(), dir, day0, 7); err == nil {
		t.Fatal("temporário bloqueado aceito")
	}
}

// A legacy temporary path must not block or be removed by a new snapshot.
func TestSnapshotLegacyPath(t *testing.T) {
	tmp := t.TempDir()
	st := seed(t, filepath.Join(tmp, "panel.db"))
	defer func() { _ = st.Close() }()
	dir := filepath.Join(tmp, "bk")
	if err := os.MkdirAll(filepath.Join(dir, "."+Name(day0)+".tmp", "x"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(context.Background(), st.DB(), dir, day0, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "."+Name(day0)+".tmp", "x")); err != nil {
		t.Fatal(err)
	}
}
