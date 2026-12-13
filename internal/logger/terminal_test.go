package logger

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLoggerCarriageReturn(t *testing.T) {
	tmp := t.TempDir()
	l, err := New(tmp, []string{"ssh", "host"}, false)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	// readline-style overwrite: type partial command, \r, then full command
	l.Write([]byte("partial cmd\rfull command\n"))
	l.Close(0)

	data, _ := os.ReadFile(l.Path)
	content := string(data)

	if !strings.Contains(content, "full command") {
		t.Errorf("expected 'full command' after CR overwrite, got:\n%s", content)
	}
	// "partial" should not appear as a standalone prefix; overwritten content
	// must not bleed through.
	if strings.Contains(content, "partial cmd") {
		t.Errorf("overwritten 'partial cmd' should not survive in log:\n%s", content)
	}
}

// TestLoggerSplitCRLF reproduces the "cat command missing from log" bug.
//
// When the user presses Enter, the PTY emits \r\r\n (ONLCR doubling of \r\n).
// If that sequence is split across two Write calls — \r at the end of one
// write and \r\n (or just \n) at the start of the next — the stray \r was
// previously processed by processLine, resetting lineCol to 0 before the \n
// committed, producing a blank line instead of the command line.
func TestLoggerSplitCRLF(t *testing.T) {
	tmp := t.TempDir()
	l, err := New(tmp, []string{"ssh", "host"}, false)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	// Write 1: prompt + command + trailing \r  (Enter echo, split from \n)
	// Write 2: \n + first line of command output
	l.Write([]byte("user@host:~$ cat file.txt\r"))
	l.Write([]byte("\ncontents here\n"))
	l.Close(0)

	data, _ := os.ReadFile(l.Path)
	content := string(data)

	if !strings.Contains(content, "user@host:~$ cat file.txt") {
		t.Errorf("command line should be logged; got:\n%s", content)
	}
	if !strings.Contains(content, "contents here") {
		t.Errorf("command output should be logged; got:\n%s", content)
	}
}

// TestLoggerSplitDoubleCRLF covers the case where both \r of a \r\r\n end up
// at the tail of one write, with \n starting the next.
func TestLoggerSplitDoubleCRLF(t *testing.T) {
	tmp := t.TempDir()
	l, err := New(tmp, []string{"ssh", "host"}, false)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	l.Write([]byte("user@host:~$ ls\r\r"))
	l.Write([]byte("\nfile.txt\n"))
	l.Close(0)

	data, _ := os.ReadFile(l.Path)
	content := string(data)

	if !strings.Contains(content, "user@host:~$ ls") {
		t.Errorf("command line should be logged; got:\n%s", content)
	}
	if !strings.Contains(content, "file.txt") {
		t.Errorf("command output should be logged; got:\n%s", content)
	}
}

// TestLoggerProcessLineBehaviors is a table-driven test covering ESC[2K, non-CSI
// escape ignore, backspace-after-CR, space padding, and control byte discard.
func TestLoggerProcessLineBehaviors(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		want   []string
		absent []string
	}{
		{
			name:   "ESC[2K clears entire line",
			input:  "hello\x1b[2Kworld\n",
			want:   []string{"world"},
			absent: []string{"hello"},
		},
		{
			name: "non-CSI two-char escape ignored",
			// ESC+M is "Reverse Index" — processEscape returns early, surrounding text survives.
			input: "hello\x1bMworld\n",
			want:  []string{"helloworld"},
		},
		{
			name: "backspace after pendingCR resets col to 0",
			// "hello"\r sets pendingCR; \b clears it and resets lineCol=0 (no decrement
			// since 0 > 0 is false); "world" writes from col 0 → commits "world".
			input: "hello\r\bworld\n",
			want:  []string{"world"},
		},
		{
			name: "cursor-forward pads lineBuf with spaces",
			// "hi" (lineCol=2), ESC[5C → lineCol=7, 'X' triggers 5-space pad → "hi     X"
			input: "hi\x1b[5CX\n",
			want:  []string{"hi     X"},
		},
		{
			name:  "control byte below 0x20 discarded",
			input: "he\x01llo\n",
			want:  []string{"hello"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			l, err := New(tmp, []string{"ssh", "host"}, false)
			if err != nil {
				t.Fatalf("New() error: %v", err)
			}
			l.Write([]byte(tt.input))
			l.Close(0)

			data, err := os.ReadFile(l.Path)
			if err != nil {
				t.Fatalf("ReadFile %s: %v", l.Path, err)
			}
			content := string(data)
			for _, w := range tt.want {
				if !strings.Contains(content, w) {
					t.Errorf("expected %q in log, got:\n%s", w, content)
				}
			}
			for _, a := range tt.absent {
				if strings.Contains(content, a) {
					t.Errorf("expected %q absent from log, got:\n%s", a, content)
				}
			}
		})
	}
}

// TestLoggerEscClearPendingCR tests that processing an escape sequence after \r
// resolves the pendingCR so that a subsequent printable character is written
// at the cursor position updated by the escape sequence rather than resetting it to 0.
func TestLoggerEscClearPendingCR(t *testing.T) {
	tmp := t.TempDir()
	l, err := New(tmp, []string{"ssh", "host"}, false)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	// 1. Initial command: prompt + command "cat c9lab" (length: 13 + 9 = 22)
	l.Write([]byte("user@host:~$ cat c9lab"))

	// 2. Carriage return (sets pendingCR)
	l.Write([]byte("\r"))

	// 3. Move cursor right by 13 (to the start of the command "cat c9lab")
	l.Write([]byte("\x1b[13C"))

	// 4. Overwrite "cat" with "vim"
	l.Write([]byte("vim"))

	// Move cursor to the end of the line (6 characters to the right: " c9lab")
	l.Write([]byte("\x1b[6C"))

	// 5. Accept line (Enter)
	l.Write([]byte("\r\r\n"))
	l.Close(0)

	data, err := os.ReadFile(l.Path)
	if err != nil {
		t.Fatalf("ReadFile %s: %v", l.Path, err)
	}
	content := string(data)
	if !strings.Contains(content, "user@host:~$ vim c9lab") {
		t.Errorf("expected command to be 'user@host:~$ vim c9lab', got:\n%s", content)
	}
	if strings.Contains(content, "vimer@host:~$") {
		t.Errorf("prompt was contaminated: %s", content)
	}
}

func TestScreenClearKeepsRowsAlreadyLogged(t *testing.T) {
	tests := []struct {
		name  string
		clear string
	}{
		{"clear (ncurses)", "\x1b[3J\x1b[H\x1b[2J"},
		{"ctrl+l", "\x1b[H\x1b[2J"},
		{"erase scrollback only", "\x1b[3J"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange / Act
			got := withoutTimestamps(logBody(t, []string{"bash"},
				"user@h:~$ echo important\r\nimportant\r\nuser@h:~$ clear\r\n",
				tt.clear,
				"user@h:~$ echo after\r\nafter\r\n"))

			// Assert
			for _, want := range []string{"user@h:~$ echo important", "important", "user@h:~$ clear", "after"} {
				if !slices.Contains(got, want) {
					t.Errorf("row %q lost after screen clear; log:\n%s", want, strings.Join(got, "\n"))
				}
			}
		})
	}
}

func TestLoggerInvalidUTF8DoesNotDropFollowingBytes(t *testing.T) {
	tests := []struct {
		name   string
		chunks []string
		want   string
	}{
		{
			name:   "invalid prefix followed by ASCII",
			chunks: []string{"X\xe3AB\n"},
			want:   "X\ufffdAB",
		},
		{
			name:   "invalid byte at end of write followed by valid multi-byte rune",
			chunks: []string{"X\xe3", "あ\n"},
			want:   "X\ufffdあ",
		},
		{
			name:   "invalid byte at end of write followed by ASCII",
			chunks: []string{"X\xe3", "AB\n"},
			want:   "X\ufffdAB",
		},
		{
			name:   "valid multi-byte rune split across writes",
			chunks: []string{"X\xe3", "\x81\x82Y\n"},
			want:   "XあY",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, err := New(t.TempDir(), []string{"bash"}, false)
			if err != nil {
				t.Fatalf("New() error: %v", err)
			}
			for _, chunk := range tt.chunks {
				if _, err := l.Write([]byte(chunk)); err != nil {
					t.Fatalf("Write() error: %v", err)
				}
			}
			if err := l.Close(0); err != nil {
				t.Fatalf("Close() error: %v", err)
			}
			data, err := os.ReadFile(l.Path)
			if err != nil {
				t.Fatalf("ReadFile() error: %v", err)
			}
			if !strings.Contains(string(data), tt.want) {
				t.Errorf("log missing %q; got:\n%s", tt.want, string(data))
			}
		})
	}
}

func TestFlushAtPromptLongNewlineFreeLineLinear(t *testing.T) {
	const chunkSize = 32 << 10
	chunk := bytes.Repeat([]byte{'a'}, chunkSize)

	measure := func(mib int) time.Duration {
		t.Helper()
		total := mib << 20
		l, err := New(t.TempDir(), []string{"ssh", "r1"}, false)
		if err != nil {
			t.Fatalf("New() error: %v", err)
		}
		start := time.Now()
		if _, err := l.Write([]byte("$ cat x\r\nheader\r\n")); err != nil {
			t.Fatalf("Write header error: %v", err)
		}
		for written := 0; written < total; written += chunkSize {
			if _, err := l.Write(chunk); err != nil {
				t.Fatalf("Write chunk error: %v", err)
			}
		}
		elapsed := time.Since(start)
		if err := l.Close(0); err != nil {
			t.Fatalf("Close() error: %v", err)
		}
		return elapsed
	}

	d1 := measure(1)
	d4 := measure(4)
	t.Logf("long newline-free line write timings: 1 MiB=%v, 4 MiB=%v (4M/1M=%.2fx)", d1, d4, float64(d4)/float64(max(d1, time.Nanosecond)))

	// A 4x input increase must stay well below quadratic (16x) growth.
	// Allow a loose factor and floor so GC/race jitter never flakes in CI.
	if d4 > max(10*d1, 250*time.Millisecond) {
		t.Errorf("4 MiB (%v) grew superlinearly relative to 1 MiB (%v)", d4, d1)
	}
}

func TestFlushAtPromptBoundPreservesPromptDetection(t *testing.T) {
	longMarkedPrompt := strings.Repeat("p", 600) + "> "
	tests := []struct {
		name      string
		args      []string
		chunks    []string
		wantFlush bool
	}{
		{
			name:      "marked prompt longer than maxBarePromptCols still flushes",
			args:      []string{"bash"},
			chunks:    []string{"user@h:~$ echo hi\r\nhi\r\n", "\x1b]133;A\x07" + longMarkedPrompt + "\x1b]133;B\x07"},
			wantFlush: true,
		},
		{
			name:      "marked prompt with trailing spaces still flushes",
			args:      []string{"bash"},
			chunks:    []string{"user@h:~$ echo hi\r\nhi\r\n", "\x1b]133;A\x07λ \x1b]133;B\x07    "},
			wantFlush: true,
		},
		{
			name:      "marked prompt with typed command does not flush",
			args:      []string{"bash"},
			chunks:    []string{"user@h:~$ echo hi\r\nhi\r\n", "\x1b]133;A\x07" + longMarkedPrompt + "\x1b]133;B\x07ls"},
			wantFlush: false,
		},
		{
			name:      "bare prompt with cursor moved far right still flushes",
			args:      []string{"bash"},
			chunks:    []string{"user@h:~$ echo hi\r\nhi\r\n", "user@h:~$ \x1b[600C"},
			wantFlush: true,
		},
		{
			name:      "row exceeding bound is not treated as bare prompt",
			args:      []string{"ssh", "r1"},
			chunks:    []string{"$ cat x\r\nhi\r\n", strings.Repeat("a", 1024)},
			wantFlush: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, err := New(t.TempDir(), tt.args, false)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close(0)
			l.SetScreenRows(50)

			for _, c := range tt.chunks {
				if _, err := l.Write([]byte(c)); err != nil {
					t.Fatal(err)
				}
			}
			data, err := os.ReadFile(l.Path)
			if err != nil {
				t.Fatal(err)
			}
			flushed := bytes.Contains(data, []byte("hi\n"))
			if flushed != tt.wantFlush {
				t.Errorf("flushed = %v; want %v (log:\n%s)", flushed, tt.wantFlush, data)
			}
		})
	}
}
