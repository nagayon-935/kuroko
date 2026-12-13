package viewer

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nagayon-935/kuroko/internal/textwidth"
	"github.com/nagayon-935/kuroko/internal/tui"
)

// ansiEscapeRegexp strips SGR/CSI escape sequences (colors, cursor moves,
// line-clear) from captured draw() output so tests can inspect the plain
// text that would actually occupy terminal columns.
var ansiEscapeRegexp = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func stripANSI(s string) string {
	return ansiEscapeRegexp.ReplaceAllString(s, "")
}

// captureStdout temporarily redirects os.Stdout to an in-memory pipe so a
// draw() call's rendered output can be inspected. draw() only needs
// os.Stdout to be a valid io.Writer (not a real terminal), so this works
// without a PTY.
func captureStdout(t *testing.T) func() string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe(): %v", err)
	}
	orig := os.Stdout
	os.Stdout = w
	return func() string {
		os.Stdout = orig
		w.Close()
		data, _ := io.ReadAll(r)
		r.Close()
		return string(data)
	}
}

func assertLinesFitWidth(t *testing.T, plain string, width int) {
	t.Helper()
	for i, line := range strings.Split(plain, "\r\n") {
		if line == "" {
			continue
		}
		if n := textwidth.String(line); n != width {
			t.Errorf("rendered line %d %q has display width %d; want exactly %d", i, line, n, width)
		}
	}
}

// TestViewerDraw verifies draw() renders header, timeline entries, and footer
// using the 80×24 fallback when stdout is not a real terminal.
func TestViewerDraw(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "test.log")
	if err := os.WriteFile(logPath, []byte(testLogContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}
	restore := captureStdout(t)
	v.draw()
	plain := stripANSI(restore())

	for _, want := range []string{"kuroko log viewer", "test.log", "[Timeline]", "[Session] Entire session", "ls", "cat file.txt"} {
		if !strings.Contains(plain, want) {
			t.Errorf("draw() output missing %q:\n%s", want, plain)
		}
	}
	assertLinesFitWidth(t, plain, v.width)
}

// TestViewerDrawInSearch exercises the search-mode footer branch in draw().
func TestViewerDrawInSearch(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "test.log")
	if err := os.WriteFile(logPath, []byte(testLogContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}
	v.inSearch = true
	v.prompt = "ls"
	restore := captureStdout(t)
	v.draw()
	plain := stripANSI(restore())

	if !strings.Contains(plain, "Search commands (Enter to confirm): ls_") {
		t.Errorf("draw() missing command search footer:\n%s", plain)
	}
	assertLinesFitWidth(t, plain, v.width)
}

// TestViewerDrawEmpty exercises draw() with no commands (empty viewer).
func TestViewerDrawEmpty(t *testing.T) {
	v := &Viewer{logPath: "/dev/null"}
	restore := captureStdout(t)
	v.draw()
	plain := stripANSI(restore())

	for _, want := range []string{"kuroko log viewer", "[ File: null ]", "[Timeline]"} {
		if !strings.Contains(plain, want) {
			t.Errorf("empty draw() output missing %q:\n%s", want, plain)
		}
	}
	assertLinesFitWidth(t, plain, v.width)
}

// TestViewerDrawLongCommandTruncation exercises the left-pane truncation path.
func TestViewerDrawLongCommandTruncation(t *testing.T) {
	longCmd := strings.Repeat("x", 50) // > leftWidth (30), triggers truncation
	content := fmt.Sprintf("# kuroko:cmd:2026-06-18T12:00:01+09:00\nuser@host:~$ %s\noutput\n", longCmd)
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "longcmd.log")
	if err := os.WriteFile(logPath, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}
	restore := captureStdout(t)
	v.draw()
	plain := stripANSI(restore())

	if !strings.Contains(plain, "...") {
		t.Errorf("draw() did not truncate long command with '...':\n%s", plain)
	}
	if strings.Contains(plain, longCmd) {
		t.Errorf("draw() emitted untruncated long command:\n%s", plain)
	}
	assertLinesFitWidth(t, plain, v.width)
}

// TestViewerDrawLongOutputTruncation exercises the right-pane truncation path.
func TestViewerDrawLongOutputTruncation(t *testing.T) {
	longOutput := strings.Repeat("y", 100) // > rightWidth (49), triggers truncation
	content := fmt.Sprintf("# kuroko:cmd:2026-06-18T12:00:01+09:00\nuser@host:~$ ls\n%s\n", longOutput)
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "longout.log")
	if err := os.WriteFile(logPath, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}
	restore := captureStdout(t)
	v.draw()
	plain := stripANSI(restore())

	if !strings.Contains(plain, "...") {
		t.Errorf("draw() did not truncate long output with '...':\n%s", plain)
	}
	if strings.Contains(plain, longOutput) {
		t.Errorf("draw() emitted untruncated long output:\n%s", plain)
	}
	assertLinesFitWidth(t, plain, v.width)
}

// TestViewerDrawScrollsToKeepSelectionVisible proves the timeline pane
// scrolls to reveal the selected command when it falls outside the first
// screenful of rows. Before the C1 fix, draw() always rendered
// filteredIdx[0:bodyHeight] regardless of v.selected, so a selection past
// the visible window was never shown no matter how far navigation moved.
func TestViewerDrawScrollsToKeepSelectionVisible(t *testing.T) {
	var sb strings.Builder
	const numCmds = 30 // comfortably exceeds the default 80x24 fallback's ~21-row body
	for i := 0; i < numCmds; i++ {
		fmt.Fprintf(&sb, "# kuroko:cmd:2026-06-18T12:%02d:00+09:00\nuser@host:~$ cmd%d\nout%d\n\n", i, i, i)
	}
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "many.log")
	if err := os.WriteFile(logPath, []byte(sb.String()), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}
	if len(v.allCmds) != numCmds+1 {
		t.Fatalf("expected %d commands, got %d", numCmds, len(v.allCmds))
	}

	v.selected = len(v.filteredIdx) - 1 // select the last command

	restore := captureStdout(t)
	v.draw()
	output := restore()

	lastCmd := v.allCmds[v.filteredIdx[v.selected]].Command
	if !strings.Contains(output, lastCmd) {
		t.Errorf("draw() output missing selected command %q; scrolling did not bring it into view", lastCmd)
	}
}

// TestViewerDrawOutputPane exercises the PaneOutput branch in draw():
// highlighted border and output-pane footer (no matches).
func TestViewerDrawOutputPane(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "test.log")
	if err := os.WriteFile(logPath, []byte(testLogContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}
	v.activePane = PaneOutput
	restore := captureStdout(t)
	v.draw()
	raw := restore()
	plain := stripANSI(raw)

	if !strings.Contains(raw, tui.Yellow("|")) {
		t.Errorf("PaneOutput draw() missing highlighted yellow border")
	}
	if !strings.Contains(plain, "[Output]") {
		t.Errorf("PaneOutput draw() missing [Output] header:\n%s", plain)
	}
	if !strings.Contains(plain, "[j/k/PgUpDown]: Scroll") {
		t.Errorf("PaneOutput draw() missing scroll footer:\n%s", plain)
	}
	assertLinesFitWidth(t, plain, v.width)
}

// TestViewerDrawWithMatches exercises the match-count footer and highlightQuery
// paths (active + non-active) when outputQuery has multiple hits.
func TestViewerDrawWithMatches(t *testing.T) {
	// Build log content where two output lines both match the query.
	content := "# kuroko:cmd:2026-06-18T12:00:01+09:00\nuser@host:~$ ls\nfile1.txt\nfile2.txt\n"
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "multi.log")
	if err := os.WriteFile(logPath, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}
	v.activePane = PaneOutput
	v.outputQuery = "file"
	v.updateMatches()
	// Two matches: activeMatch=0 (active), matchLines[1] (non-active)
	if len(v.matchLines) < 2 {
		t.Fatalf("expected ≥2 matches for 'file', got %d", len(v.matchLines))
	}
	restore := captureStdout(t)
	v.draw()
	raw := restore()
	plain := stripANSI(raw)

	if !strings.Contains(raw, "\x1b[30;42m") {
		t.Errorf("draw() missing active match highlight (\\x1b[30;42m)")
	}
	if !strings.Contains(raw, "\x1b[30;43m") {
		t.Errorf("draw() missing inactive match highlight (\\x1b[30;43m)")
	}
	if !strings.Contains(plain, "1/2") {
		t.Errorf("draw() missing 1/2 match counter in footer:\n%s", plain)
	}
	assertLinesFitWidth(t, plain, v.width)
}

// TestViewerDrawSearchOutputMode exercises the "Find in output" footer branch.
func TestViewerDrawSearchOutputMode(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "test.log")
	if err := os.WriteFile(logPath, []byte(testLogContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}
	v.inSearch = true
	v.searchMode = SearchOutput
	v.prompt = "file"
	restore := captureStdout(t)
	v.draw()
	plain := stripANSI(restore())

	if !strings.Contains(plain, "Find in output (Enter to confirm): file_") {
		t.Errorf("draw() missing output search footer:\n%s", plain)
	}
	assertLinesFitWidth(t, plain, v.width)
}

// TestViewerDrawHeaderAndFooterAlignWithWideCharacters proves the header and
// footer bars (which embed a file path and, while filtering, the user's
// search query) pad and truncate by terminal display width rather than byte
// length. Before the C4 fix, header/footer construction used len() (bytes)
// and a raw header[:v.width] byte slice, which drifts out of alignment or
// slices mid-rune whenever the embedded path or query contains full-width
// Japanese characters.
func TestViewerDrawHeaderAndFooterAlignWithWideCharacters(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "スイッチ01.log")
	if err := os.WriteFile(logPath, []byte(testLogContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}
	v.width, v.height = 80, 24
	v.inSearch = true
	v.searchMode = SearchCommands
	v.prompt = "接続確認スイッチ"

	restore := captureStdout(t)
	v.draw()
	output := restore()

	assertLinesFitWidth(t, stripANSI(output), v.width)
}

func TestViewerAndSelectorSanitizeControlSequences(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "test.log")
	content := "# kuroko session log\n# Started : 2026-06-18T12:00:00+09:00\n# Command : ssh \x1b[2Jevil\u202ehost\n# Target  : \x1b[2Jevil\u202ehost\n# ---\n\n# kuroko:cmd:2026-06-18T12:00:01+09:00\nuser@host:~$ echo \x1b[2Jinjected\n\x1b[2Jinjected\u202eoutput\n"
	if err := os.WriteFile(logPath, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	v, err := newViewer(logPath)
	if err != nil {
		t.Fatalf("newViewer(): %v", err)
	}
	v.statusMessage = "bad \x1b[2J status"
	restore := captureStdout(t)
	v.draw()
	vOut := restore()
	if strings.Contains(vOut, "\x1b[2J") || strings.ContainsRune(vOut, '\u202e') {
		t.Fatalf("viewer emitted unsafe sequence: %q", vOut)
	}

	s, err := newSelector(tmp)
	if err != nil {
		t.Fatalf("newSelector(): %v", err)
	}
	restore = captureStdout(t)
	s.draw()
	sOut := restore()
	if strings.Contains(sOut, "\x1b[2J") || strings.ContainsRune(sOut, '\u202e') {
		t.Fatalf("selector emitted unsafe sequence: %q", sOut)
	}
}
