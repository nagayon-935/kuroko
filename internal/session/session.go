package session

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"

	"github.com/nagayon-935/kuroko/internal/config"
	"github.com/nagayon-935/kuroko/internal/console"
	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/logstore"
	"github.com/nagayon-935/kuroko/internal/notifier"
)

type Session struct {
	cfg        *config.Config
	args       []string
	log        *logger.Logger
	notifier   notifier.Notifier
	info       notifier.SessionInfo // what notifications say about this session; set in Run
	cmd        *exec.Cmd            // set once the child process starts; read by terminateForSignal to propagate termination signals
	start      time.Time            // set at the beginning of Run(); read by terminateForSignal to compute NotifyEnd's duration
	finishOnce sync.Once            // normal exit and signal cleanup share one finalization
	logFailed  atomic.Bool
	// startNotified receives the result of the session-start notification,
	// which is sent in the background; nil when none was started.
	startNotified chan error
	// signalExit is the exit code (128+signal) of the termination signal
	// being handled, or 0. It is set before the child is signalled, so the
	// normal exit path — which sees the child die of that signal — reports
	// the same code as the signal handler, whichever finishes first.
	signalExit atomic.Int32
}

func New(cfg *config.Config, args []string) (*Session, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("no command specified")
	}
	log, err := logger.New(cfg.LogDir, args, cfg.Redaction.Enabled)
	if err != nil {
		return nil, fmt.Errorf("creating log file: %w", err)
	}

	n := notifier.New(notifier.Config{
		Type:        cfg.Notifier.Type,
		WebhookURL:  cfg.Notifier.WebhookURL,
		IncludeArgs: cfg.Notifier.IncludeArgs,
		IncludeLog:  cfg.Notifier.IncludeLog,
	})

	return &Session{
		cfg:      cfg,
		args:     args,
		log:      log,
		notifier: n,
	}, nil
}

func (s *Session) Run() (int, error) {
	target := s.resolveTarget()
	writeBannerFor(os.Stderr, s.args, target, s.cfg)
	s.info = notifier.SessionInfo{
		Args:     s.args,
		Target:   target.Alias,
		Address:  target.Hostname,
		User:     target.User,
		Operator: operatorName(),
	}

	console.Infof("logging → %s", s.log.Path)

	// The start notification is sent in the background: a slow or unreachable
	// webhook (an isolated lab network) must not hold up the connection.
	// finishLog collects the result, so the request is never cut short by the
	// process exiting and its warning never lands in the middle of the
	// session's output.
	s.startNotified = make(chan error, 1)
	go func(done chan<- error) { done <- s.notifier.NotifyStart(s.info) }(s.startNotified)

	s.start = time.Now()
	exitCode, err := s.runWithPTY()
	if code := s.signalExit.Load(); code != 0 {
		exitCode = int(code)
	}
	s.finish(exitCode)
	return exitCode, err
}

// finish completes the log and notification before rotating saved files.
// It must finish before main calls os.Exit, which does not wait for goroutines.
func (s *Session) finish(exitCode int) {
	s.finishOnce.Do(func() { s.finishLog(exitCode) })
}

func (s *Session) finishLog(exitCode int) {
	duration := time.Since(s.start)
	closeErr := s.log.Close(exitCode)
	if closeErr != nil {
		console.Warnf("log close error: %v", closeErr)
	}

	if s.startNotified != nil {
		if nerr := <-s.startNotified; nerr != nil {
			console.Warnf("notify error: %v", nerr)
		}
	}

	logPath := s.maybeCompressLog(closeErr)

	if nerr := s.notifier.NotifyEnd(s.notifyInfo(), logPath, exitCode, duration); nerr != nil {
		console.Warnf("notify error: %v", nerr)
	}

	if s.cfg.Storage.Rotation.Enabled {
		if rerr := logstore.RotateLogs(s.cfg.LogDir, s.cfg.Storage.Rotation.MaxAgeDays, s.cfg.Storage.Rotation.MaxTotalSizeMB); rerr != nil {
			console.Warnf("log rotation error: %v", rerr)
		}
	}
	writeCompletion(os.Stderr, logPath, exitCode, duration, closeErr, s.logFailed.Load())
}

func (s *Session) maybeCompressLog(closeErr error) string {
	if closeErr != nil || s.logFailed.Load() || !s.cfg.Storage.CompressOnClose {
		return s.log.Path
	}
	if s.cfg.Storage.CompressThresholdMB > 0 {
		if info, err := os.Stat(s.log.Path); err == nil {
			sizeMB := info.Size() / (1024 * 1024)
			if sizeMB < int64(s.cfg.Storage.CompressThresholdMB) {
				return s.log.Path
			}
		}
	}
	compressedPath, err := logstore.CompressFile(s.log.Path)
	if err != nil {
		console.Warnf("compression error: %v", err)
		return s.log.Path
	}
	return compressedPath
}

func (s *Session) logWriter() *failOpenWriter {
	w := newFailOpenWriter(s.log)
	w.onFailure = func() { s.logFailed.Store(true) }
	return w
}

func (s *Session) stdoutWriter(w io.Writer) *failOpenWriter {
	fw := newFailOpenWriter(w)
	fw.warn = func(err error) {
		console.Warnf("stdout write error: %v (continuing to drain PTY and record log)", err)
	}
	return fw
}

// drainPTY copies PTY output to stdout first and then to the session log until
// ptmx closes. Both sides are wrapped fail-open so a write error or short
// write on either (e.g. disk full on the log, or EIO on stdout) never aborts
// io.Copy and hangs the child process. Only a log failure sets s.logFailed.
func (s *Session) drainPTY(stdout io.Writer, ptmx io.Reader) {
	_, _ = io.Copy(io.MultiWriter(s.stdoutWriter(stdout), s.logWriter()), ptmx)
}

func (s *Session) runWithPTY() (int, error) {
	stdinFd := int(os.Stdin.Fd())
	if !term.IsTerminal(stdinFd) {
		return s.runPlain()
	}

	// Set raw mode before starting the child so a MakeRaw failure never
	// leaks a running process and the terminal is ready as soon as the PTY
	// opens.
	oldState, err := term.MakeRaw(stdinFd)
	if err != nil {
		return 1, fmt.Errorf("raw mode: %w", err)
	}
	defer term.Restore(stdinFd, oldState)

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

	// PTY master → stdout + log file. Both sides are wrapped fail-open so a
	// write error on either (e.g. disk full on the log, or EIO/broken pipe on
	// stdout) never aborts MultiWriter, stops draining the PTY, and hangs the
	// child process.
	s.drainPTY(os.Stdout, ptmx)

	return waitResult(cmd.Wait())
}

// waitResult converts the error returned by cmd.Wait() (or the error from
// cmd.Run(), which has the same shape) into a process exit code. A child
// killed by a signal is reported as 128+signal, as shells do; ExitCode
// returns -1 for it, which os.Exit would turn into 255. Split out so the
// exit-code mapping is unit-testable without a real PTY or process.
func waitResult(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return exitErr.ExitCode(), nil
	}
	return 1, fmt.Errorf("waiting for command: %w", err)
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

// runPlain is a non-PTY fallback for piped/scripted invocations.
func (s *Session) runPlain() (int, error) {
	cmd := exec.Command(s.args[0], s.args[1:]...)
	cmd.Stdin = os.Stdin
	// Each stream gets its own fail-open wrapper around the shared log: cmd
	// copies Stdout and Stderr concurrently in separate goroutines, and a
	// hard failure on one stream must not affect the other's independent
	// fail-open state.
	cmd.Stdout = io.MultiWriter(os.Stdout, s.logWriter())
	cmd.Stderr = io.MultiWriter(os.Stderr, s.logWriter())

	if err := cmd.Start(); err != nil {
		return 1, fmt.Errorf("starting command: %w", err)
	}
	s.cmd = cmd

	// Without this a SIGINT/SIGTERM/SIGHUP kills kuroko by default action,
	// leaving the log without its footer and the end notification unsent.
	// There is no terminal state to restore here.
	stopTermHandler := s.handleTerminationSignals(nil)
	defer stopTermHandler()

	return waitResult(cmd.Wait())
}
