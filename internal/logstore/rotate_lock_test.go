package logstore

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestRotateLogsSkipsLockedLog(t *testing.T) {
	const session = "# kuroko session log\n# Started : 2020-01-01T00:00:00Z\n# Command : ssh router\n# Target  : router\n# ----\n\noutput\n# ----\n# Ended   : 2020-01-01T00:01:00Z\n# Exit    : 0\n"
	path := filepath.Join(t.TempDir(), "20200101_000000_ssh_router.log")
	if err := os.WriteFile(path, []byte(session), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	holder, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}

	if err := RotateLogs(filepath.Dir(path), 7, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("log held by a shared lock was removed: %v", err)
	}

	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := RotateLogs(filepath.Dir(path), 7, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("released over-age log should be removed, stat error=%v", err)
	}
}
