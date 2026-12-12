package tui

import (
	"errors"
	"os"
	"testing"
	"time"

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

func TestOpenFailsWhenStdinIsNotATerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = orig })

	if _, err := Open(); err == nil {
		t.Error("Open succeeded on a pipe; want error")
	}
}

func TestSizeFallsBackWhenStdinIsNotATerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = orig })

	if w, h := Size(); w != defaultWidth || h != defaultHeight {
		t.Errorf("Size() = %d, %d; want %d, %d", w, h, defaultWidth, defaultHeight)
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

func TestReadKeyReturnsOneRead(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = orig })

	if _, err := w.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	key, err := ReadKey()
	if err != nil {
		t.Fatalf("ReadKey: %v", err)
	}
	if string(key) != "\x1b[A" {
		t.Errorf("ReadKey() = %q; want %q", key, "\x1b[A")
	}

	w.Close()
	if _, err := ReadKey(); err == nil {
		t.Error("ReadKey after writer closed succeeded; want EOF")
	}
}

func TestRunLoopDrawsAndStopsOnQuit(t *testing.T) {
	ptmx, tty := func() (*os.File, *os.File) {
		ptmx, tty, err := pty.Open()
		if err != nil {
			t.Skip("pty.Open() unavailable:", err)
		}
		t.Cleanup(func() {
			tty.Close()
			ptmx.Close()
		})
		return ptmx, tty
	}()
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { devnull.Close() })
	origStdin, origStdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = tty, devnull
	t.Cleanup(func() { os.Stdin, os.Stdout = origStdin, origStdout })

	draws := 0
	drawn := make(chan struct{}, 4)
	var seen []string
	errCh := make(chan error, 1)
	go func() {
		errCh <- Run(func() {
			draws++
			select {
			case drawn <- struct{}{}:
			default:
			}
		}, func(_ *Terminal, key []byte) (bool, error) {
			seen = append(seen, string(key))
			if IsQuitKey(key) {
				return true, nil
			}
			return false, nil
		})
	}()

	<-drawn
	_, _ = ptmx.Write([]byte("j"))
	<-drawn
	_, _ = ptmx.Write([]byte("q"))

	select {
	case err = <-errCh:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit on quit key")
	}
	if draws < 2 || len(seen) < 2 || seen[len(seen)-1] != "q" {
		t.Errorf("draws=%d seen=%v", draws, seen)
	}
}

func TestRunNestedSuspendsRunsAndResumesOnce(t *testing.T) {
	tty := withPTY(t)
	cooked := getState(t, tty)
	tm, err := Open()
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer tm.Close()
	raw := getState(t, tty)
	want := errors.New("viewer failed")
	calls := 0

	viewErr, resumeErr := tm.RunNested(func() error {
		calls++
		if got := getState(t, tty); got != cooked {
			t.Error("terminal was not restored to cooked mode while run executes")
		}
		return want
	})

	if calls != 1 {
		t.Errorf("run called %d times, want 1", calls)
	}
	if !errors.Is(viewErr, want) || resumeErr != nil {
		t.Errorf("viewErr=%v resumeErr=%v; want %v, nil", viewErr, resumeErr, want)
	}
	if got := getState(t, tty); got != raw {
		t.Error("terminal was not returned to raw mode")
	}
}

func TestRunNestedReportsResumeFailureAlongsideViewError(t *testing.T) {
	tty := withPTY(t)
	tm, err := Open()
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	want := errors.New("viewer failed")

	// Closing the tty inside run makes the subsequent MakeRaw fail.
	viewErr, resumeErr := tm.RunNested(func() error {
		tty.Close()
		return want
	})

	if resumeErr == nil {
		t.Fatal("expected a resume error when the terminal is gone")
	}
	if !errors.Is(viewErr, want) {
		t.Errorf("viewErr=%v, want it preserved alongside resumeErr", viewErr)
	}
}
