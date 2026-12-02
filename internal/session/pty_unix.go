//go:build !windows

package session

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/term"
)

func (s *Session) runWithPTY() (int, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return s.runPlain()
	}

	// Set raw mode before starting the child so a MakeRaw failure never
	// leaks a running process and the terminal is ready as soon as the PTY
	// opens.
	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return 1, fmt.Errorf("raw mode: %w", err)
	}
	defer term.Restore(int(os.Stdin.Fd()), oldState)

	cmd := exec.Command(s.args[0], s.args[1:]...)

	ptmx, err := pty.Start(cmd)
	if err != nil {
		return 1, fmt.Errorf("pty start: %w", err)
	}
	defer ptmx.Close()
	s.cmd = cmd

	stopResize := forwardResizeSignals(ptmx, s.log.SetScreenRows)
	defer stopResize()

	stopTermHandler := s.handleTerminationSignals(oldState)
	defer stopTermHandler()

	// stdin → PTY master. This goroutine intentionally outlives runWithPTY:
	// kuroko is a short-lived CLI process, so the blocked Stdin read is
	// reclaimed by the OS when the process exits — there is no long-running
	// server for it to leak into.
	go func() { io.Copy(ptmx, os.Stdin) }() //nolint:errcheck

	// PTY master → stdout + log file. The log side is wrapped fail-open so a
	// log write error (e.g. disk full) never stalls this copy: an unwrapped
	// MultiWriter aborts entirely on the first error/short write from any
	// writer, which would stop draining the PTY and hang the child process
	// (and this terminal) the next time it writes.
	io.Copy(io.MultiWriter(os.Stdout, s.logWriter()), ptmx)

	return waitResult(cmd.Wait())
}

// forwardResizeSignals forwards terminal resize events (SIGWINCH) to the PTY
// for as long as the session runs, and reports the PTY's resulting height to
// onResize (if non-nil) so the logger can size its redraw window. The
// returned stop function releases the signal channel and should be deferred
// by the caller.
func forwardResizeSignals(ptmx *os.File, onResize func(rows int)) (stop func()) {
	sigWinch := make(chan os.Signal, 1)
	signal.Notify(sigWinch, syscall.SIGWINCH)
	go func() {
		for range sigWinch {
			_ = pty.InheritSize(os.Stdin, ptmx)
			if onResize == nil {
				continue
			}
			if rows, _, err := pty.Getsize(ptmx); err == nil {
				onResize(rows)
			}
		}
	}()
	select {
	case sigWinch <- syscall.SIGWINCH:
	default:
	}
	return func() {
		signal.Stop(sigWinch)
		close(sigWinch)
	}
}

// handleTerminationSignals installs a SIGTERM/SIGHUP handler that restores
// the terminal and flushes the session log before the process exits.
// os.Exit skips deferred functions, so cleanup happens explicitly here.
// The returned stop function releases the signal channel and should be
// deferred by the caller.
func (s *Session) handleTerminationSignals(oldState *term.State) (stop func()) {
	sigTerm := make(chan os.Signal, 1)
	signal.Notify(sigTerm, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	go func() {
		sig, ok := <-sigTerm
		if !ok {
			return
		}
		os.Exit(s.terminateForSignal(sig, oldState))
	}()
	return func() {
		signal.Stop(sigTerm)
		close(sigTerm)
	}
}

// terminateForSignal restores the terminal and flushes the session log for
// termination signal sig, returning the process exit code to use. Split out
// from handleTerminationSignals so the cleanup logic can be unit tested
// without going through os.Exit.
func (s *Session) terminateForSignal(sig os.Signal, oldState *term.State) int {
	sysSig, hasSysSig := sig.(syscall.Signal)
	code := 128
	if hasSysSig {
		code += int(sysSig)
	}
	// Publish the code before the child can die of the signal: Run's normal
	// path may then reach finish first, and must record the same code.
	s.signalExit.CompareAndSwap(0, int32(code))

	if oldState != nil {
		_ = term.Restore(int(os.Stdin.Fd()), oldState)
	}
	if s.cmd != nil && s.cmd.Process != nil && hasSysSig {
		_ = s.cmd.Process.Signal(sysSig)
	}
	s.finish(code)

	return code
}
