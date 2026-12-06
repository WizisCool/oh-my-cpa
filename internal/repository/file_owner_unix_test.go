//go:build !windows

package repository

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRebuildStoppedDatabasePreservesOwnershipWhenRunAsRoot(t *testing.T) {
	t.Parallel()
	if os.Geteuid() != 0 {
		t.Skip("ownership preservation across UIDs requires root privileges")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "owned.db")
	seedLegacy4KDatabase(t, path)

	const serviceUID, serviceGID = 10001, 10001
	if err := os.Chown(path, serviceUID, serviceGID); err != nil {
		t.Fatalf("chown fixture: %v", err)
	}
	if _, err := RebuildStoppedDatabase(context.Background(), path, SQLiteTuning{}); err != nil {
		t.Fatalf("rebuild owned database: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("missing unix stat_t")
	}
	if stat.Uid != serviceUID || stat.Gid != serviceGID {
		t.Fatalf("rebuilt ownership = %d:%d, want %d:%d", stat.Uid, stat.Gid, serviceUID, serviceGID)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("rebuilt mode = %o, want 0600", info.Mode().Perm())
	}
}
