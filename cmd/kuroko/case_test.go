package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nagayon-935/kuroko/internal/logstore"
	"github.com/nagayon-935/kuroko/internal/viewer"
)

func caseLogContent(caseID string) string {
	return logstore.FormatHeader(logstore.Summary{
		Started: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Command: "ssh x", Target: "x", Case: caseID,
	}) + "link down\n" + logstore.FormatFooter(time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC), 0)
}

func writeCaseTree(t *testing.T) string {
	t.Helper()
	logDir := isolate(t)
	writeTestLog(t, logDir, "ssh/a/1.log", caseLogContent("INC-1"))
	p := writeTestLog(t, logDir, "ssh/b/2.log", caseLogContent("INC-1"))
	if _, err := logstore.CompressFile(p); err != nil {
		t.Fatal(err)
	}
	writeTestLog(t, logDir, "ssh/c/3.log", caseLogContent("INC-2"))
	writeTestLog(t, logDir, "ssh/d/4.log", caseLogContent(""))
	return logDir
}

func TestGrepCase(t *testing.T) {
	logDir := writeCaseTree(t)
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantOut  string
	}{
		{"plain and gzip logs of the case", []string{"--case", "INC-1", "-l", "down"}, 0, "ssh/a/1.log\nssh/b/2.log.gz\n"},
		{"--case=value form", []string{"--case=INC-2", "-l", "down"}, 0, "ssh/c/3.log\n"},
		{"combined with -i prints matching lines", []string{"-i", "--case", "INC-2", "DOWN"}, 0, "ssh/c/3.log:"},
		{"old logs without case are excluded", []string{"--case", "INC-3", "-l", "down"}, 1, ""},
		{"no filter still searches everything", []string{"-l", "down"}, 0, "ssh/a/1.log\nssh/b/2.log.gz\nssh/c/3.log\nssh/d/4.log\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer

			code, err := runGrep(tt.args, logDir, &out, &errOut)

			if err != nil || code != tt.wantCode || !strings.HasPrefix(out.String(), tt.wantOut) {
				t.Errorf("code=%d err=%v out=%q, want code=%d out prefix %q", code, err, out.String(), tt.wantCode, tt.wantOut)
			}
		})
	}
}

func TestGrepCaseInvalid(t *testing.T) {
	logDir := writeCaseTree(t)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"empty value", []string{"--case", "", "down"}, "non-empty"},
		{"empty with equals", []string{"--case=", "down"}, "non-empty"},
		{"space", []string{"--case", "a b", "down"}, "invalid --case"},
		{"newline", []string{"--case", "a\nb", "down"}, "invalid --case"},
		{"too long", []string{"--case", strings.Repeat("a", 65), "down"}, "invalid --case"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer

			code, err := runGrep(tt.args, logDir, &out, &errOut)

			if code != 2 || err == nil || !strings.Contains(err.Error(), tt.want) || out.Len() != 0 {
				t.Errorf("code=%d err=%v out=%q", code, err, out.String())
			}
		})
	}
}

func TestGrepOpenRespectsCase(t *testing.T) {
	logDir := writeCaseTree(t)
	tests := []struct {
		name       string
		caseID     string
		wantCode   int
		wantLines  int
		wantPicker int
	}{
		{"single match opens the viewer", "INC-2", 0, 1, 0},
		{"several matches open the picker", "INC-1", 0, 0, 1},
		{"no match opens nothing", "INC-9", 1, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := stubOpeners(t, true)
			var out, errOut bytes.Buffer

			code, err := runGrep([]string{"--open", "--case", tt.caseID, "down"}, logDir, &out, &errOut)

			if err != nil || code != tt.wantCode || len(l.lines) != tt.wantLines || len(l.pickers) != tt.wantPicker {
				t.Fatalf("code=%d err=%v lines=%v pickers=%d", code, err, l.lines, len(l.pickers))
			}
			if tt.wantPicker == 1 && len(l.pickers[0]) != 2 {
				t.Errorf("picker offered %d matches, want 2", len(l.pickers[0]))
			}
		})
	}
}

func TestLogsCaseErrors(t *testing.T) {
	logDir := writeCaseTree(t)
	tests := []struct {
		name string
		args []string
		want string
		is   error
	}{
		{"empty value", []string{"--case", ""}, "non-empty", nil},
		{"invalid id", []string{"--case", "a b"}, "invalid --case", nil},
		{"combined with --info", []string{"--info", "--case", "INC-1"}, "cannot be combined", nil},
		{"no log matches", []string{"--case", "INC-9"}, "INC-9", viewer.ErrNoCaseMatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer

			err := runLogs(tt.args, logDir, &out, &errOut)

			if err == nil || !strings.Contains(err.Error(), tt.want) || (tt.is != nil && !errors.Is(err, tt.is)) {
				t.Errorf("err = %v, want containing %q", err, tt.want)
			}
		})
	}
}

func TestRunLogsCaseNoMatchExitsOne(t *testing.T) {
	logDir := writeCaseTree(t)
	var out, errOut bytes.Buffer

	code := run([]string{"-d", logDir, "logs", "--case", "INC-9"}, &out, &errOut)

	if code != 1 || !strings.Contains(errOut.String(), "no logs match the case \"INC-9\"") {
		t.Errorf("code=%d stderr=%q", code, errOut.String())
	}
}

func TestRunGrepCaseInvalidExitsTwo(t *testing.T) {
	logDir := writeCaseTree(t)
	var out, errOut bytes.Buffer

	code := run([]string{"-d", logDir, "grep", "--case", "bad id", "down"}, &out, &errOut)

	if code != 2 || !strings.Contains(errOut.String(), "\033[31m") {
		t.Errorf("code=%d stderr=%q", code, errOut.String())
	}
}
