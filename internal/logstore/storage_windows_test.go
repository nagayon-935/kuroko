package logstore_test

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/nagayon-935/kuroko/internal/follow"
	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/logsearch"
	"github.com/nagayon-935/kuroko/internal/logstore"
	"golang.org/x/sys/windows"
)

func TestWindowsLogLockAllowsReadersAndProtectsActiveLog(t *testing.T) {
	root := t.TempDir()
	l, err := logger.New(root, []string{"SSH.EXE", "user@::1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close(0) })
	r, err := logstore.OpenPlain(l.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	s, err := logstore.ReadSummary(l.Path)
	if err != nil || s.Target != "user@::1" {
		t.Fatalf("read locked log: %+v, %v", s, err)
	}
	if err := follow.Follow(context.Background(), l.Path, firstWrite{}, follow.Options{}); !errors.Is(err, errReadWhileLocked) {
		t.Fatalf("follow could not read the active log: %v", err)
	}
	result, err := logsearch.Search(root, regexp.MustCompile("user@::1"), logsearch.Options{}, io.Discard, io.Discard)
	if err != nil || !result.Matched || result.Skipped != 0 {
		t.Fatalf("grep of an active log: %+v, %v", result, err)
	}
	if _, err := logstore.CompressFile(l.Path); !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		t.Fatalf("compression of an active log: %v", err)
	}

	if err := l.Close(7); err != nil {
		t.Fatal(err)
	}
	archive, err := logstore.CompressFile(l.Path)
	if err != nil {
		t.Fatalf("compression with a log reader still open: %v", err)
	}
	data, err := io.ReadAll(r)
	if err != nil || !strings.Contains(string(data), "# Exit    : 7") {
		t.Fatalf("read original after compression: %q, %v", data, err)
	}
	s, err = logstore.ReadSummary(archive)
	if err != nil || s.ExitCode == nil || *s.ExitCode != 7 {
		t.Fatalf("read archive: %+v, %v", s, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.Path); !os.IsNotExist(err) {
		t.Fatalf("plain log still present: %v", err)
	}
}

var errReadWhileLocked = errors.New("received log bytes")

type firstWrite struct{}

func (firstWrite) Write([]byte) (int, error) { return 0, errReadWhileLocked }
