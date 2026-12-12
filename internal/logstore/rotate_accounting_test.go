package logstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	rotTestHeader = "# kuroko session log\n# Started : 2020-01-01T00:00:00Z\n# Command : ssh router\n# Target  : router\n# ----\n\n"
	rotTestFooter = "\n# ----------------------------------------------------------------------\n# Ended   : 2020-01-01T00:01:00Z\n# Exit    : 0\n"
	rotTestMiB    = 1 << 20
)

// writeRotationLog writes a finished session log of roughly size bytes (or a
// foreign payload when foreign is true) dated ageDays in the past.
func writeRotationLog(t *testing.T, path string, size int, ageDays int, foreign bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	content := rotTestHeader + strings.Repeat("x", size) + rotTestFooter
	if foreign {
		content = strings.Repeat("x", size)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	mtime := time.Now().Add(-time.Duration(ageDays) * 24 * time.Hour)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func assertExists(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Stat(path)
	if exists := err == nil; exists != want {
		t.Errorf("%s: exists = %v (err %v); want %v", filepath.Base(path), exists, err, want)
	}
}

func skipIfRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permission-based failures cannot be produced as root")
	}
}

func TestRotateLogsOpenFailureIsDroppedSilently(t *testing.T) {
	skipIfRoot(t)
	dir := t.TempDir()
	unreadable := filepath.Join(dir, "20200101_000000_ssh_a.log")
	newer := filepath.Join(dir, "20200101_000001_ssh_b.log")
	writeRotationLog(t, unreadable, 2*rotTestMiB, 10, false)
	writeRotationLog(t, newer, rotTestMiB*7/10, 1, false)
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}

	err := RotateLogs(dir, 0, 1)

	if err != nil {
		t.Errorf("open failure must not be reported, got %v", err)
	}
	assertExists(t, unreadable, true)
	// Dropping the unreadable file brings the total under the limit, so the
	// newer log must survive.
	assertExists(t, newer, true)
}

func TestRotateLogsUnidentifiableSessionNamedFileIsNeverRemoved(t *testing.T) {
	dir := t.TempDir()
	foreign := filepath.Join(dir, "20200101_000000_ssh_a.log")
	newer := filepath.Join(dir, "20200101_000001_ssh_b.log")
	writeRotationLog(t, foreign, 2*rotTestMiB, 10, true)
	writeRotationLog(t, newer, rotTestMiB*7/10, 1, false)

	if err := RotateLogs(dir, 0, 1); err != nil {
		t.Fatal(err)
	}

	assertExists(t, foreign, true)
	// Not counted once inspected, so the size pass has nothing to remove.
	assertExists(t, newer, true)
}

func TestRotateLogsNewerForeignFileDoesNotEvictOlderValidLog(t *testing.T) {
	dir := t.TempDir()
	validLog := filepath.Join(dir, "20260101_100000_ssh_router.log")
	foreign := filepath.Join(dir, "20260101_120000_other.log")

	now := time.Now()
	older := now.Add(-2 * time.Hour)
	validContent := FormatHeader(older.Add(-time.Minute), "ssh router", "router") +
		strings.Repeat("v", 600<<10) +
		FormatFooter(older, 0)
	if err := os.WriteFile(validLog, []byte(validContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(validLog, older, older); err != nil {
		t.Fatal(err)
	}

	foreignContent := strings.Repeat("unrelated text\n", (800<<10)/len("unrelated text\n")+1)[:800<<10]
	if err := os.WriteFile(foreign, []byte(foreignContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(foreign, now, now); err != nil {
		t.Fatal(err)
	}

	if err := RotateLogs(dir, 0, 1); err != nil {
		t.Fatal(err)
	}

	assertExists(t, validLog, true)
	assertExists(t, foreign, true)
}

func TestRotateLogsCombinedAgeAndSizeAccounting(t *testing.T) {
	tests := []struct {
		name  string
		files []struct {
			name      string
			size, age int
		}
		maxAge   int
		wantKept map[string]bool
	}{
		{
			name: "age removal frees enough so size pass removes nothing",
			files: []struct {
				name      string
				size, age int
			}{
				{"20200101_000000_ssh_old.log", rotTestMiB, 10},
				{"20200101_000001_ssh_new.log", rotTestMiB / 2, 1},
			},
			maxAge:   7,
			wantKept: map[string]bool{"20200101_000000_ssh_old.log": false, "20200101_000001_ssh_new.log": true},
		},
		{
			name: "size pass removes exactly the oldest remaining",
			files: []struct {
				name      string
				size, age int
			}{
				{"20200101_000000_ssh_old.log", rotTestMiB * 8 / 10, 10},
				{"20200101_000001_ssh_mid.log", rotTestMiB * 8 / 10, 3},
				{"20200101_000002_ssh_new.log", rotTestMiB * 8 / 10, 1},
			},
			maxAge: 7,
			wantKept: map[string]bool{
				"20200101_000000_ssh_old.log": false,
				"20200101_000001_ssh_mid.log": false,
				"20200101_000002_ssh_new.log": true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range tt.files {
				writeRotationLog(t, filepath.Join(dir, f.name), f.size, f.age, false)
			}

			if err := RotateLogs(dir, tt.maxAge, 1); err != nil {
				t.Fatal(err)
			}

			for name, kept := range tt.wantKept {
				assertExists(t, filepath.Join(dir, name), kept)
			}
		})
	}
}

func TestRotateLogsRemoveFailuresAreJoinedInOrderAndStayCounted(t *testing.T) {
	skipIfRoot(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a", "20200101_000000_ssh_a.log")
	b := filepath.Join(dir, "b", "20200101_000000_ssh_b.log")
	writeRotationLog(t, a, 100, 10, false)
	writeRotationLog(t, b, 100, 10, false)
	for _, d := range []string{filepath.Dir(a), filepath.Dir(b)} {
		if err := os.Chmod(d, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(d, 0o700) })
	}

	err := RotateLogs(dir, 1, 0)

	if err == nil {
		t.Fatal("want joined remove errors, got nil")
	}
	msg := err.Error()
	ia, ib := strings.Index(msg, "remove "+a), strings.Index(msg, "remove "+b)
	if ia < 0 || ib < 0 || ia > ib {
		t.Errorf("want both errors with a before b, got %q", msg)
	}
	assertExists(t, a, true)
	assertExists(t, b, true)
}
