package filelock

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenNoFollowRejectsWindowsReparsePoint(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "source.log")
	if err := os.WriteFile(target, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "alias.log")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("Windows symlink creation unavailable: %v", err)
	}
	if f, err := OpenNoFollow(link); err == nil {
		f.Close()
		t.Fatal("opened the symlink for migration")
	}
	if f, err := OpenShared(link); err != nil {
		t.Fatal(err)
	} else {
		f.Close()
	}
}
