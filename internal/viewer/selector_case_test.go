package viewer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nagayon-935/kuroko/internal/logstore"
)

func writeCaseLog(t *testing.T, dir, name, caseID string, gz bool) {
	t.Helper()
	content := logstore.FormatHeader(logstore.Summary{
		Started: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Command: "ssh x", Target: "x", Case: caseID,
	}) + "out\n" + logstore.FormatFooter(time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC), 0)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if gz {
		if _, err := logstore.CompressFile(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNewSelectorCaseFilter(t *testing.T) {
	dir := t.TempDir()
	writeCaseLog(t, dir, "a.log", "INC-1", false)
	writeCaseLog(t, dir, "b.log", "INC-1", true)
	writeCaseLog(t, dir, "c.log", "INC-2", false)
	writeCaseLog(t, dir, "d.log", "", false)
	tests := []struct {
		name   string
		caseID string
		want   int
	}{
		{"empty filter lists everything", "", 4},
		{"exact match includes gzip", "INC-1", 2},
		{"other case", "INC-2", 1},
		{"case-sensitive", "inc-1", 0},
		{"logs without a case are excluded", "INC-9", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := newSelectorCase(dir, tt.caseID)
			if err != nil {
				t.Fatal(err)
			}
			if len(s.items) != tt.want || len(s.filtered) != tt.want {
				t.Errorf("items=%d filtered=%d, want %d", len(s.items), len(s.filtered), tt.want)
			}
			for _, it := range s.items {
				if tt.caseID != "" && it.summary.Case != tt.caseID {
					t.Errorf("unexpected log %s with case %q", it.name, it.summary.Case)
				}
			}
		})
	}
}

func TestRunSelectorCaseNoMatchDoesNotOpenUI(t *testing.T) {
	dir := t.TempDir()
	writeCaseLog(t, dir, "a.log", "INC-1", false)

	err := RunSelectorCase(dir, "INC-2")

	if !errors.Is(err, ErrNoCaseMatch) {
		t.Fatalf("err = %v, want ErrNoCaseMatch", err)
	}
}
