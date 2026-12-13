package viewer

import (
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nagayon-935/kuroko/internal/tui"
)

// testLogContent matches the format written by internal/logger.
const testLogContent = `# kuroko session log
# Started : 2026-06-18T12:00:00+09:00
# Command : ssh host
# --------------------------------------------------------------------

# kuroko:cmd:2026-06-18T12:00:01+09:00
user@host:~$ ls
file.txt

# kuroko:cmd:2026-06-18T12:00:02+09:00
user@host:~$ cat file.txt
hello world

# --------------------------------------------------------------------
# Ended   : 2026-06-18T12:00:03+09:00
# Exit    : 0
`

func TestNewViewer(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "test.log")
	if err := os.WriteFile(logPath, []byte(testLogContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer() error: %v", err)
	}

	if len(v.allCmds) != 3 {
		t.Fatalf("expected session plus 2 commands, got %d", len(v.allCmds))
	}
	if v.allCmds[1].Command != "ls" {
		t.Errorf("allCmds[0].Command = %q; want %q", v.allCmds[1].Command, "ls")
	}
	if v.allCmds[2].Command != "cat file.txt" {
		t.Errorf("allCmds[1].Command = %q; want %q", v.allCmds[2].Command, "cat file.txt")
	}
	// Timestamps should be parsed from the metadata lines
	if v.allCmds[1].Timestamp == "" {
		t.Error("allCmds[0].Timestamp should not be empty")
	}
	if !v.allCmds[0].WholeSession {
		t.Fatal("missing entire-session entry")
	}
	// Initial filter with empty query returns all commands
	if len(v.filteredIdx) != 3 {
		t.Errorf("expected session plus 2 filtered entries initially, got %d", len(v.filteredIdx))
	}
}

func TestHighlightQueryInvalidUTF8(t *testing.T) {
	line := "\xffmatch\xfe"
	got := highlightQuery(line, "match", false)
	want := "\xff\x1b[30;43mmatch\x1b[0m\xfe"
	if got != want {
		t.Errorf("highlightQuery = %q; want %q", got, want)
	}
}

func TestNewViewerFileNotFound(t *testing.T) {
	_, err := newViewer("/nonexistent/path/file.log")
	if err == nil {
		t.Error("expected error for missing file, got nil")
	}
}

func TestNewViewerGzip(t *testing.T) {
	tmp := t.TempDir()
	gzPath := filepath.Join(tmp, "test.log.gz")

	f, err := os.Create(gzPath)
	if err != nil {
		t.Fatalf("create gzip file: %v", err)
	}
	gw := gzip.NewWriter(f)
	if _, err := gw.Write([]byte(testLogContent)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	gw.Close()
	f.Close()

	v, err := newViewer(gzPath)
	if err != nil {
		t.Fatalf("newViewer() for gzip: %v", err)
	}
	if len(v.allCmds) != 3 {
		t.Errorf("expected session plus 2 commands in gzip log, got %d", len(v.allCmds))
	}
}

func TestUpdateFilter(t *testing.T) {
	v := &Viewer{
		allCmds: []CommandMetadata{
			{Command: "ls"},
			{Command: "cat file.txt"},
			{Command: "vim config.go"},
		},
	}

	// Empty query: all commands included
	v.cmdFilter = ""
	v.updateFilter()
	if len(v.filteredIdx) != 3 {
		t.Errorf("empty query: expected 3 results, got %d", len(v.filteredIdx))
	}

	// Case-insensitive substring search
	v.cmdFilter = "CAT"
	v.updateFilter()
	if len(v.filteredIdx) != 1 {
		t.Errorf("'CAT' query: expected 1, got %d", len(v.filteredIdx))
	}
	if v.filteredIdx[0] != 1 {
		t.Errorf("'CAT' filter result: expected index 1, got %d", v.filteredIdx[0])
	}

	// Multi-match: "." is in "cat file.txt" and "vim config.go" but not "ls"
	v.cmdFilter = "."
	v.updateFilter()
	if len(v.filteredIdx) != 2 {
		t.Errorf("'.' query: expected 2, got %d", len(v.filteredIdx))
	}

	// No match: filteredIdx is empty, selected is clamped to 0
	v.cmdFilter = "xxxxxxxx"
	v.selected = 5
	v.updateFilter()
	if len(v.filteredIdx) != 0 {
		t.Errorf("no-match query: expected 0, got %d", len(v.filteredIdx))
	}
	if v.selected != 0 {
		t.Errorf("no-match: selected should clamp to 0, got %d", v.selected)
	}
}

// TestViewerRunNonTerminal calls Run on a real log file; in go test, stdin is
// not a TTY so loop() fails immediately at term.MakeRaw, returning an error.
func TestViewerRunNonTerminal(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "test.log")
	if err := os.WriteFile(logPath, []byte(testLogContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	err := Run(logPath)
	if err == nil {
		t.Error("expected error from Run when stdin is not a terminal")
	}
}

func TestViewerScrollAndFocus(t *testing.T) {
	v := &Viewer{
		activePane: PaneTimeline,
	}
	if v.activePane != PaneTimeline {
		t.Errorf("expected PaneTimeline, got %v", v.activePane)
	}

	v.outputScroll = 10
	v.selected = 1
	v.filteredIdx = []int{0, 1}
	v.allCmds = []CommandMetadata{{Offset: 0}, {Offset: 10}}
	v.logData = []byte(testLogContent)
	v.updateOutput()
	if v.outputScroll != 0 {
		t.Errorf("expected outputScroll to be reset to 0, got %d", v.outputScroll)
	}
}

func TestViewerOutputSearch(t *testing.T) {
	v := &Viewer{
		currentOutputLines: byteLines(
			"hello world",
			"test message",
			"HELLO anti-gravity",
			"some other output",
		),
	}

	v.outputQuery = "hello"
	v.updateMatches()

	if len(v.matchLines) != 2 {
		t.Fatalf("expected 2 matches, got %d", len(v.matchLines))
	}
	if v.matchLines[0] != 0 || v.matchLines[1] != 2 {
		t.Errorf("expected match lines at 0 and 2, got %v", v.matchLines)
	}
	if v.activeMatch != 0 {
		t.Errorf("expected activeMatch to be 0, got %d", v.activeMatch)
	}

	v.scrollToLine(v.matchLines[0], 5)
	if v.outputScroll != 0 {
		t.Errorf("expected outputScroll to be 0, got %d", v.outputScroll)
	}
}

func TestSelectorScanAndFilter(t *testing.T) {
	tmp := t.TempDir()

	files := []string{"a.log", "b.log.gz", "c.txt"}
	for _, f := range files {
		path := filepath.Join(tmp, f)
		if err := os.WriteFile(path, []byte("test"), 0o600); err != nil {
			t.Fatalf("writing test file: %v", err)
		}
	}

	s, err := newSelector(tmp)
	if err != nil {
		t.Fatalf("newSelector error: %v", err)
	}

	if len(s.items) != 2 {
		t.Errorf("expected 2 selector items, got %d", len(s.items))
	}

	s.searchQuery = "b.log"
	s.updateFilter()
	if len(s.filtered) != 1 {
		t.Errorf("expected 1 filtered item, got %d", len(s.filtered))
	}
	if s.filtered[0].name != "b.log.gz" {
		t.Errorf("expected b.log.gz, got %s", s.filtered[0].name)
	}
}

func TestHighlightQuery(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		query    string
		isActive bool
		want     string
	}{
		{"empty query", "hello", "", false, "hello"},
		{"active match", "Hello World", "world", true, "Hello \x1b[30;42mWorld\x1b[0m"},
		{"inactive match", "Hello World", "world", false, "Hello \x1b[30;43mWorld\x1b[0m"},
		{"no match", "hello world", "xyz", false, "hello world"},
		{"multiple occurrences", "file1 file2", "file", false,
			"\x1b[30;43mfile\x1b[0m1 \x1b[30;43mfile\x1b[0m2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := highlightQuery(tt.line, tt.query, tt.isActive)
			if got != tt.want {
				t.Errorf("highlightQuery(%q, %q, %v) = %q; want %q",
					tt.line, tt.query, tt.isActive, got, tt.want)
			}
		})
	}
}

// TestHighlightQueryCaseFoldingByteLengthMismatch covers a line containing
// U+212A (KELVIN SIGN), whose strings.ToLower result ("k", 1 byte) is
// shorter than the original rune's UTF-8 encoding (3 bytes). Before the C3
// fix, highlightQuery located the match in the lowercased copy and sliced
// that byte offset directly into the original (differently-sized) string,
// which can panic with "slice bounds out of range" or slice mid-rune. The
// fix must produce valid UTF-8 and never panic, regardless of the exact
// highlighting choice for this edge case.
func TestHighlightQueryCaseFoldingByteLengthMismatch(t *testing.T) {
	line := "Kelvin" // "Kelvin" spelled with the Kelvin sign as the leading rune
	got := highlightQuery(line, "k", false)
	if !utf8.ValidString(got) {
		t.Errorf("highlightQuery(%q, %q, false) = %q; not valid UTF-8", line, "k", got)
	}
}

func TestScrollToLineBranches(t *testing.T) {
	lines := make([][]byte, 100)
	v := &Viewer{currentOutputLines: lines}
	bodyHeight := 20

	// targetLine < 0: no-op
	v.outputScroll = 5
	v.scrollToLine(-1, bodyHeight)
	if v.outputScroll != 5 {
		t.Errorf("negative target: scroll = %d; want 5", v.outputScroll)
	}

	// targetLine >= len(currentOutputLines): no-op
	v.outputScroll = 5
	v.scrollToLine(100, bodyHeight)
	if v.outputScroll != 5 {
		t.Errorf("out-of-range target: scroll = %d; want 5", v.outputScroll)
	}

	// targetLine in visible window [scroll, scroll+bodyHeight): no change
	v.outputScroll = 10
	v.scrollToLine(15, bodyHeight)
	if v.outputScroll != 10 {
		t.Errorf("in-range target: scroll = %d; want 10", v.outputScroll)
	}

	// targetLine before visible window: scroll back (result < 0 → clamped to 0)
	v.outputScroll = 30
	v.scrollToLine(2, bodyHeight)
	// 2 - (20/2) = -8 → clamped to 0
	if v.outputScroll != 0 {
		t.Errorf("before-range clamp: scroll = %d; want 0", v.outputScroll)
	}

	// targetLine after visible window: scroll forward
	v.outputScroll = 0
	v.scrollToLine(50, bodyHeight)
	// 50 - (20/2) = 40
	if v.outputScroll != 40 {
		t.Errorf("after-range: scroll = %d; want 40", v.outputScroll)
	}
}

func TestUpdateMatchesNoMatch(t *testing.T) {
	v := &Viewer{
		currentOutputLines: byteLines("hello", "world"),
		activeMatch:        0,
	}
	// Non-empty query that matches nothing → activeMatch = -1
	v.outputQuery = "xyzzy_nomatch"
	v.updateMatches()
	if len(v.matchLines) != 0 {
		t.Errorf("no-match: len(matchLines) = %d; want 0", len(v.matchLines))
	}
	if v.activeMatch != -1 {
		t.Errorf("no-match: activeMatch = %d; want -1", v.activeMatch)
	}
}

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestViewerSearchPreservesCommandFilterAndSupportsCancel(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "test.log")
	if err := os.WriteFile(logPath, []byte(testLogContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}

	// 1. Filter timeline commands with "/" -> "cat" + Enter.
	v.handleKey('/')
	v.handleSearchKey([]byte("cat"))
	v.handleSearchKey([]byte{'\r'})
	if len(v.filteredIdx) != 1 || v.allCmds[v.filteredIdx[0]].Command != "cat file.txt" {
		t.Fatalf("filteredIdx after /cat = %v; want only 'cat file.txt'", v.filteredIdx)
	}

	// 2. Search output with "f" -> "hello" + Enter; timeline filter "cat" must remain intact.
	v.handleKey('f')
	v.handleSearchKey([]byte("hello"))
	if v.cmdFilter != "cat" {
		t.Errorf("command filter cmdFilter = %q during output search; want %q", v.cmdFilter, "cat")
	}
	v.handleSearchKey([]byte{'\r'})
	if v.cmdFilter != "cat" {
		t.Errorf("command filter cmdFilter = %q; want %q preserved after output search", v.cmdFilter, "cat")
	}
	if v.outputQuery != "hello" || len(v.matchLines) != 1 {
		t.Errorf("outputQuery = %q, matches = %v; want 'hello' with 1 match", v.outputQuery, v.matchLines)
	}

	// 3. Start another output search, type "nomatch", then cancel with Esc -> restores "hello".
	v.handleKey('f')
	v.handleSearchKey([]byte("nomatch"))
	v.handleSearchKey([]byte{27})
	if v.outputQuery != "hello" || len(v.matchLines) != 1 {
		t.Errorf("after Esc cancel: outputQuery = %q, matches = %v; want 'hello' restored", v.outputQuery, v.matchLines)
	}

	// 4. Start command search "/", type "zzz", then cancel with Esc -> restores "cat".
	v.handleKey('/')
	v.handleSearchKey([]byte("zzz"))
	v.handleSearchKey([]byte{27})
	if v.cmdFilter != "cat" || len(v.filteredIdx) != 1 {
		t.Errorf("after Esc cancel on /: cmdFilter = %q, filteredIdx = %v; want 'cat' restored", v.cmdFilter, v.filteredIdx)
	}
}

func TestViewerJumpAndPageNavigation(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&sb, "# kuroko:cmd:2026-06-18T12:%02d:00+09:00\nuser@host:~$ cmd%d\nout%d\n", i, i, i)
	}
	logPath := writeTemp(t, "jump.log", []byte(sb.String()))
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatal(err)
	}
	v.width, v.height = 80, 13 // bodyHeight = 10

	// Timeline jump G / g and PageDown / PageUp.
	v.handleKey('G')
	if v.selected != len(v.filteredIdx)-1 {
		t.Fatalf("G on timeline: selected = %d; want %d", v.selected, len(v.filteredIdx)-1)
	}
	v.handleEscapeKey([]byte("\x1b[5~")) // PageUp on timeline
	if v.selected != len(v.filteredIdx)-1-10 {
		t.Fatalf("PageUp on timeline: selected = %d; want %d", v.selected, len(v.filteredIdx)-11)
	}
	v.handleKey('g')
	if v.selected != 0 {
		t.Fatalf("g on timeline: selected = %d; want 0", v.selected)
	}
}

func TestLoadSessionErrorSaysOpeningFailedForMissingLog(t *testing.T) {
	_, err := loadSession(filepath.Join(t.TempDir(), "missing.log"))
	if err == nil || !strings.HasPrefix(err.Error(), "opening log file: ") {
		t.Errorf("loadSession(missing) error = %v; want prefix %q", err, "opening log file: ")
	}
}

func TestViewerClickFooterBarDoesNotSelectOffscreenRow(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&sb, "# kuroko:cmd:2026-06-18T12:%02d:00+09:00\nuser@host:~$ cmd%d\nout%d\n", i, i, i)
	}
	logPath := writeTemp(t, "footer_click.log", []byte(sb.String()))
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatal(err)
	}
	v.width, v.height = 80, 24 // rows 1..2 = header+spacer, rows 3..23 = 21 body rows, row 24 = footer
	v.selected = 0
	v.timelineScroll = 0

	// Click directly on the footer bar at Y = v.height (24) in the timeline column (X = 5).
	v.handleMouse(tui.Mouse{Button: tui.MouseLeft, X: 5, Y: 24})
	if v.selected != 0 {
		t.Fatalf("clicking footer bar at Y=24 changed selection from 0 to off-screen item %d", v.selected)
	}
}
