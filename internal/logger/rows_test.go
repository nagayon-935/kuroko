package logger

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

func (w *rowWindow) commit(row pendingRow) error {
	return w.commitBytes(row.meta, row.text)
}

type failNthWriter struct {
	buf       bytes.Buffer
	failAfter int
	writes    int
}

func (w *failNthWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.failAfter > 0 && w.writes >= w.failAfter {
		return 0, errors.New("injected write failure")
	}
	return w.buf.Write(p)
}

func TestRowWindowPartialFlushShiftsWrittenRows(t *testing.T) {
	// Each row without meta does 2 Write calls (text + newline).
	// Row 0 succeeds (writes 1, 2); row 1 fails on write 3 (text).
	fw := &failNthWriter{failAfter: 3}
	w := rowWindow{out: fw}
	for _, s := range []string{"row-0", "row-1", "row-2"} {
		if err := w.commit(pendingRow{text: []byte(s)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.flush(); err == nil {
		t.Fatal("expected flush error")
	}
	if got, want := fw.buf.String(), "row-0\n"; got != want {
		t.Fatalf("partial output = %q, want %q", got, want)
	}
	// Recover writer and flush remaining rows: row-0 must NOT reappear as a blank line.
	fw.failAfter = 0
	if err := w.flush(); err != nil {
		t.Fatal(err)
	}
	if got, want := fw.buf.String(), "row-0\nrow-1\nrow-2\n"; got != want {
		t.Fatalf("final output = %q, want %q", got, want)
	}
}

func TestRowWindowCursorUpOverwritesPendingRow(t *testing.T) {
	var out bytes.Buffer
	w := rowWindow{out: &out}
	for _, text := range []string{"header", "spinner 1"} {
		if err := w.commit(pendingRow{text: []byte(text)}); err != nil {
			t.Fatal(err)
		}
	}
	w.up(1)
	if err := w.commit(pendingRow{text: []byte("spinner 2")}); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("rows reached the output before they left the window: %q", out.String())
	}
	if err := w.flush(); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "header\nspinner 2\n"; got != want {
		t.Fatalf("flushed rows = %q, want %q", got, want)
	}
}

func TestRowWindowWritesRowsThatScrollOutOfReach(t *testing.T) {
	var out bytes.Buffer
	w := rowWindow{out: &out}
	if err := w.commit(pendingRow{meta: []byte("# kuroko:cmd:t\n"), text: []byte("first")}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxPendingRows; i++ {
		if err := w.commit(pendingRow{text: []byte("row")}); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := out.String(), "# kuroko:cmd:t\nfirst\n"; got != want {
		t.Fatalf("output = %q, want only the oldest row %q", got, want)
	}
	if len(w.rows) != maxPendingRows {
		t.Fatalf("window holds %d rows, want %d", len(w.rows), maxPendingRows)
	}
}

func TestRowWindowSetLimitWritesRowsAboveTheScreen(t *testing.T) {
	var out bytes.Buffer
	w := rowWindow{out: &out}
	for _, text := range []string{"a", "b", "c", "d"} {
		if err := w.commit(pendingRow{text: []byte(text)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.setLimit(2); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "a\nb\n"; got != want {
		t.Fatalf("after shrinking to 2 rows, output = %q, want %q", got, want)
	}
	if err := w.commit(pendingRow{text: []byte("e")}); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "a\nb\nc\n"; got != want {
		t.Fatalf("after one more row, output = %q, want %q", got, want)
	}
	// A redraw within the screen still collapses in place.
	w.up(1)
	if err := w.commit(pendingRow{text: []byte("E")}); err != nil {
		t.Fatal(err)
	}
	if err := w.flush(); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "a\nb\nc\nd\nE\n"; got != want {
		t.Fatalf("final output = %q, want %q", got, want)
	}
}

func TestLoggerSetScreenRowsLimitsUnwrittenOutput(t *testing.T) {
	l, err := New(t.TempDir(), []string{"bash"}, false)
	if err != nil {
		t.Fatal(err)
	}
	l.SetScreenRows(3)
	for i := 0; i < 10; i++ {
		if _, err := l.Write([]byte("line\r\n")); err != nil {
			t.Fatal(err)
		}
	}
	// Without Close, as after a SIGKILL: only the rows still on screen may
	// be missing from the file.
	data, err := os.ReadFile(l.Path)
	if err != nil {
		t.Fatal(err)
	}
	if got := bytes.Count(data, []byte("line\n")); got != 7 {
		t.Fatalf("file holds %d of 10 lines before Close; want 7 (all but one screen)", got)
	}
	if err := l.Close(0); err != nil {
		t.Fatal(err)
	}
	l.SetScreenRows(1) // after Close: ignored
	data, err = os.ReadFile(l.Path)
	if err != nil {
		t.Fatal(err)
	}
	if got := bytes.Count(data, []byte("line\n")); got != 10 {
		t.Fatalf("file holds %d of 10 lines after Close; want 10", got)
	}
}

// TestLoggerCursorUpRedrawCollapsed reproduces the live-redraw pattern used
// by Ink-style CLIs (e.g. Google's Antigravity CLI): a multi-line block is
// printed, then the cursor moves back up to the block's first line
// (ESC[<n>A) and reprints it with slightly different content, without ever
// entering the alternate screen. Before the fix, cursor-up was a no-op, so
// every redraw frame was permanently committed as new lines — a single
// animated box could balloon a session log to tens of thousands of
// duplicate lines. The logger must instead treat the redrawn block as an
// in-place overwrite of the still-pending (not yet flushed) rows.
func TestLoggerCursorUpRedrawCollapsed(t *testing.T) {
	tmp := t.TempDir()
	l, err := New(tmp, []string{"ssh", "host"}, false)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	frame := func(width int) string {
		return "line-a\nline-b\n" + strings.Repeat("-", width) + "\n"
	}

	// First frame: 3 lines.
	l.Write([]byte(frame(20)))
	// Redraw: move cursor up 3 lines and reprint with a narrower separator.
	l.Write([]byte("\x1b[3A"))
	l.Write([]byte(frame(10)))
	// Redraw again, narrower still — the final settled frame.
	l.Write([]byte("\x1b[3A"))
	l.Write([]byte(frame(5)))
	l.Close(0)

	data, err := os.ReadFile(l.Path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	content := string(data)
	lines := strings.Split(content, "\n")

	if got := strings.Count(content, "line-a"); got != 1 {
		t.Errorf("expected exactly one settled 'line-a', got %d occurrences:\n%s", got, content)
	}

	wantLine := strings.Repeat("-", 5)
	staleLines := []string{strings.Repeat("-", 20), strings.Repeat("-", 10)}
	found := false
	for _, ln := range lines {
		if ln == wantLine {
			found = true
		}
		for _, stale := range staleLines {
			if ln == stale {
				t.Errorf("stale redraw frame line %q should not survive in log:\n%s", stale, content)
			}
		}
	}
	if !found {
		t.Errorf("expected final settled separator line %q in log:\n%s", wantLine, content)
	}
}

// TestLoggerCommandLineWritesPreviousOutput: once a new command line is
// entered, the previous command and its output are on disk before Close, so
// an in-progress session can be exported up to the previous command.
func TestLoggerCommandLineWritesPreviousOutput(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		chunks  []string
		want    []string // must be in the file before Close
		pending []string // must not yet be in the file (still redrawable)
	}{
		{
			name: "network device prompt",
			args: []string{"ssh", "sw1"},
			chunks: []string{
				"SW1#show version\r\n", "Cisco IOS XE\r\n", "uptime 3 days\r\n",
				"SW1#show clock\r\n", "12:00:00 JST\r\n",
			},
			want:    []string{"SW1#show version", "Cisco IOS XE", "uptime 3 days"},
			pending: []string{"SW1#show clock", "12:00:00 JST"},
		},
		{
			name: "cisco pager last page",
			args: []string{"ssh", "sw1"},
			chunks: []string{
				"SW1#show running-config\r\n", "hostname SW1\r\n",
				" --More-- ", "\b\b\b\b\b\b\b\b\b\b          \b\b\b\b\b\b\b\b\b\b",
				"interface Gi1/0/1\r\n", "end\r\n", "\r\n",
				"SW1#show clock\r\n",
			},
			want:    []string{"SW1#show running-config", "hostname SW1", "interface Gi1/0/1", "end"},
			pending: []string{"SW1#show clock", "--More--"},
		},
		{
			name: "shell prompt",
			args: []string{"bash"},
			chunks: []string{
				"user@host:~$ ls\r\n", "a.txt\r\n",
				"user@host:~$ pwd\r\n", "/home/user\r\n",
			},
			want:    []string{"user@host:~$ ls", "a.txt"},
			pending: []string{"user@host:~$ pwd", "/home/user"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			l, err := New(t.TempDir(), tt.args, false)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close(0)
			l.SetScreenRows(50)

			// Act
			for _, c := range tt.chunks {
				if _, err := l.Write([]byte(c)); err != nil {
					t.Fatal(err)
				}
			}

			// Assert
			data, err := os.ReadFile(l.Path)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tt.want {
				if !bytes.Contains(data, []byte(w+"\n")) {
					t.Errorf("%q not on disk before Close:\n%s", w, data)
				}
			}
			for _, p := range tt.pending {
				if bytes.Contains(data, []byte(p)) {
					t.Errorf("%q written early; it should stay redrawable:\n%s", p, data)
				}
			}
		})
	}
}

// TestLoggerCommandLineDuringRedrawKeepsRows: a prompt-like row committed
// while the cursor is inside a redraw region must not write out the region.
func TestLoggerCommandLineDuringRedrawKeepsRows(t *testing.T) {
	// Arrange
	l, err := New(t.TempDir(), []string{"bash"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close(0)

	// Act: 3-row frame, cursor up 2, prompt-like row overwrites row 2.
	l.Write([]byte("frame-1\nframe-2\nframe-3\n\x1b[2Auser@host:~$ ls\n"))

	// Assert
	data, err := os.ReadFile(l.Path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("frame-")) {
		t.Errorf("redraw region written while cursor was inside it:\n%s", data)
	}
}

// TestLoggerIdlePromptWritesFinishedOutput: when a command's output ends and
// the prompt comes back (no Enter yet), the finished output is on disk, so a
// paged "show run" can be exported as soon as its last page is shown.
func TestLoggerIdlePromptWritesFinishedOutput(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		chunks  []string
		want    []string
		pending []string
	}{
		{
			name: "cisco pager then bare prompt",
			args: []string{"ssh", "sw1"},
			chunks: []string{
				"SW1#show running-config\r\n", "hostname SW1\r\n",
				" --More-- ", "\b\b\b\b\b\b\b\b\b\b          \b\b\b\b\b\b\b\b\b\b",
				"interface Gi1/0/1\r\n", "end\r\n", "\r\n", "SW1#",
			},
			want:    []string{"SW1#show running-config", "hostname SW1", "interface Gi1/0/1", "end"},
			pending: []string{"--More--"},
		},
		{
			name:   "shell prompt returns",
			args:   []string{"bash"},
			chunks: []string{"user@host:~$ ls\r\n", "a.txt\r\n", "user@host:~$ "},
			want:   []string{"user@host:~$ ls", "a.txt"},
		},
		{
			name:    "output line is not a prompt",
			args:    []string{"ssh", "sw1"},
			chunks:  []string{"SW1#show clock\r\n", "12:00:00 JST\r\n", "partial out"},
			pending: []string{"SW1#show clock", "12:00:00 JST"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			l, err := New(t.TempDir(), tt.args, false)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close(0)
			l.SetScreenRows(50)

			// Act
			for _, c := range tt.chunks {
				if _, err := l.Write([]byte(c)); err != nil {
					t.Fatal(err)
				}
			}

			// Assert
			data, err := os.ReadFile(l.Path)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tt.want {
				if !bytes.Contains(data, []byte(w+"\n")) {
					t.Errorf("%q not on disk before Close:\n%s", w, data)
				}
			}
			for _, p := range tt.pending {
				if bytes.Contains(data, []byte(p)) {
					t.Errorf("%q written early:\n%s", p, data)
				}
			}
		})
	}
}
