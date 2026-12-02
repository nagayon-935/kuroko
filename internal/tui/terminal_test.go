//go:build !windows

package tui

import (
	"os"
	"testing"

	"github.com/creack/pty"
	"golang.org/x/term"
)

// withPTY points os.Stdin at a fresh PTY slave and discards os.Stdout for
// the duration of t.
func withPTY(t *testing.T) *os.File {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skip("pty.Open() unavailable:", err)
	}
	t.Cleanup(func() {
		tty.Close()
		ptmx.Close()
	})
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal("opening /dev/null:", err)
	}
	t.Cleanup(func() { devnull.Close() })

	origStdin, origStdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = tty, devnull
	t.Cleanup(func() { os.Stdin, os.Stdout = origStdin, origStdout })
	return tty
}

// getState returns the current mode of tty.
func getState(t *testing.T, tty *os.File) term.State {
	t.Helper()
	st, err := term.GetState(int(tty.Fd()))
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	return *st
}

func TestTerminalLifecycleTogglesRawMode(t *testing.T) {
	tty := withPTY(t)
	cooked := getState(t, tty)

	tm, err := Open()
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	raw := getState(t, tty)
	if raw == cooked {
		t.Fatal("Open did not switch the terminal into raw mode")
	}

	tm.Suspend()
	if got := getState(t, tty); got != cooked {
		t.Error("Suspend did not restore the original terminal mode")
	}
	tm.Suspend() // a second Suspend must be a no-op

	if err := tm.Resume(); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := getState(t, tty); got != raw {
		t.Error("Resume did not switch the terminal back into raw mode")
	}

	tm.Close()
	if got := getState(t, tty); got != cooked {
		t.Error("Close did not restore the original terminal mode")
	}
}

func TestResumeWhileActiveKeepsOriginalState(t *testing.T) {
	tty := withPTY(t)
	cooked := getState(t, tty)

	tm, err := Open()
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := tm.Resume(); err != nil { // no Suspend in between
		t.Fatalf("Resume: %v", err)
	}
	tm.Close()

	if got := getState(t, tty); got != cooked {
		t.Error("Close after a redundant Resume left the terminal in raw mode")
	}
}

func TestSizeReportsPTYWindowSize(t *testing.T) {
	tty := withPTY(t)
	if err := pty.Setsize(tty, &pty.Winsize{Cols: 120, Rows: 40}); err != nil {
		t.Skip("pty.Setsize unavailable:", err)
	}
	if w, h := Size(); w != 120 || h != 40 {
		t.Errorf("Size() = %d, %d; want 120, 40", w, h)
	}
}
