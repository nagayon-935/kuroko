package logsearch

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nagayon-935/kuroko/internal/logstore"
)

// writeCaseLogs builds a log tree with and without Case headers, plain and
// gzip, and returns its directory.
func writeCaseLogs(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, caseID string, gz bool) {
		t.Helper()
		content := logstore.FormatHeader(logstore.Summary{
			Started: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			Command: "ssh x", Target: "x", SessionID: "s", Operator: "op", Case: caseID,
		}) + "link down\n" + logstore.FormatFooter(time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC), 0)
		path := writeLog(t, dir, rel, content)
		if gz {
			if _, err := logstore.CompressFile(path); err != nil {
				t.Fatalf("CompressFile: %v", err)
			}
		}
	}
	write("ssh/a/1.log", "INC-1", false)
	write("ssh/b/2.log", "INC-1", true)
	write("ssh/c/3.log", "INC-2", false)
	write("ssh/d/4.log", "", false)
	write("ssh/e/5.log", "inc-1", false)
	return dir
}

func TestSearchCaseFilter(t *testing.T) {
	dir := writeCaseLogs(t)
	tests := []struct {
		name      string
		opt       Options
		wantFiles []string
		matched   bool
	}{
		{"no filter searches everything", Options{FilesOnly: true},
			[]string{"ssh/a/1.log", "ssh/b/2.log.gz", "ssh/c/3.log", "ssh/d/4.log", "ssh/e/5.log"}, true},
		{"exact case selects plain and gzip", Options{FilesOnly: true, Case: "INC-1"},
			[]string{"ssh/a/1.log", "ssh/b/2.log.gz"}, true},
		{"other case", Options{FilesOnly: true, Case: "INC-2"}, []string{"ssh/c/3.log"}, true},
		{"case is case-sensitive", Options{FilesOnly: true, Case: "inc-1"}, []string{"ssh/e/5.log"}, true},
		{"prefix does not match", Options{FilesOnly: true, Case: "INC"}, nil, false},
		{"unknown case matches nothing", Options{FilesOnly: true, Case: "INC-9"}, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, out, warn := searchResult(t, dir, "link down", tt.opt)
			var got []string
			if out != "" {
				got = strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			}
			if strings.Join(got, ",") != strings.Join(tt.wantFiles, ",") {
				t.Errorf("files = %v, want %v", got, tt.wantFiles)
			}
			if res.Matched != tt.matched || res.Skipped != 0 || warn != "" {
				t.Errorf("res = %+v warn = %q, want matched=%v", res, warn, tt.matched)
			}
		})
	}
}

func TestSearchCaseFilterPrintsLines(t *testing.T) {
	dir := writeCaseLogs(t)

	_, out, _ := search(t, dir, "link down", Options{Case: "INC-2"})

	if !strings.HasPrefix(out, "ssh/c/3.log:") || strings.Count(out, "\n") != 1 {
		t.Errorf("out = %q, want one line from ssh/c/3.log", out)
	}
}

func TestSearchCaseFilterIgnoresCaseTextInBody(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "a.log", "# kuroko session log\n# Command : x\n# ----\n\n# Case    : INC-1\nlink down\n")

	res, out, _ := searchResult(t, dir, "link down", Options{Case: "INC-1"})

	if res.Matched || out != "" {
		t.Errorf("body text must not count as a header: matched=%v out=%q", res.Matched, out)
	}
}

func TestCollectOptCaseFilter(t *testing.T) {
	dir := writeCaseLogs(t)
	tests := []struct {
		name string
		opt  Options
		want []string
	}{
		{"filtered", Options{Case: "INC-1"}, []string{"ssh/a/1.log", "ssh/b/2.log.gz"}},
		{"unfiltered", Options{}, []string{"ssh/a/1.log", "ssh/b/2.log.gz", "ssh/c/3.log", "ssh/d/4.log", "ssh/e/5.log"}},
		{"no match", Options{Case: "nope"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var warn bytes.Buffer

			matches, res, err := CollectOpt(dir, regexp.MustCompile("link down"), 0, tt.opt, &warn)

			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range matches {
				got = append(got, m.RelativePath)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("paths = %v, want %v", got, tt.want)
			}
			if res.Matched != (len(tt.want) > 0) || warn.Len() != 0 {
				t.Errorf("res = %+v warn = %q", res, warn.String())
			}
		})
	}
}

func TestSearchCaseFilterSkipsUnreadableLog(t *testing.T) {
	dir := writeCaseLogs(t)
	bad := filepath.Join(dir, "ssh", "z.log.gz")
	if err := os.WriteFile(bad, []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, out, warn := searchResult(t, dir, "link down", Options{FilesOnly: true, Case: "INC-2"})

	if res.Skipped != 1 || !strings.Contains(warn, "ssh/z.log.gz") || out != "ssh/c/3.log\n" {
		t.Errorf("res=%+v out=%q warn=%q", res, out, warn)
	}
}
