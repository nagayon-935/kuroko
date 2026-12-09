package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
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
	"github.com/nagayon-935/kuroko/internal/hook"
	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/logstore"
	"github.com/nagayon-935/kuroko/internal/notifier"
)

type Session struct {
	cfg        *config.Config
	args       []string
	log        *logger.Logger
	notifier   notifier.Notifier
	target     logger.Target // resolved once for the banner and notifications
	cmd        *exec.Cmd     // set once the child process starts; read by terminateForSignal to propagate termination signals
	start      time.Time     // set at the beginning of Run(); read by terminateForSignal to compute NotifyEnd's duration
	finishOnce sync.Once     // normal exit and signal cleanup share one finalization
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

func New(cfg *config.Config, args []string, caseID string) (*Session, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("no command specified")
	}
	log, err := logger.NewWithCase(cfg.LogDir, args, cfg.Redaction.Enabled, caseID)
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
	if dir, err := hook.Directory(); err == nil {
		if err := hook.WarnFailures(dir); err != nil {
			console.Warnf("reading hooks.failed: %v", err)
		}
	}
	s.target = s.resolveTarget()
	writeBannerFor(os.Stderr, s.args, s.target, s.cfg)

	console.Infof("logging → %s", s.log.Path)

	// The start notification is sent in the background: a slow or unreachable
	// webhook (an isolated lab network) must not hold up the connection.
	// finishLog collects the result, so the request is never cut short by the
	// process exiting and its warning never lands in the middle of the
	// session's output.
	s.startNotified = make(chan error, 1)
	go func(done chan<- error) { done <- s.notifier.NotifyStart(s.notifyInfo()) }(s.startNotified)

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

	s.runPostSession(logPath, exitCode, duration, closeErr != nil || s.logFailed.Load())
	if s.cfg.Storage.Rotation.Enabled {
		if rerr := logstore.RotateLogs(s.cfg.LogDir, s.cfg.Storage.Rotation.MaxAgeDays, s.cfg.Storage.Rotation.MaxTotalSizeMB); rerr != nil {
			console.Warnf("log rotation error: %v", rerr)
		}
	}
	writeCompletion(os.Stderr, logPath, exitCode, duration, closeErr, s.logFailed.Load())
}

func (s *Session) runPostSession(logPath string, exitCode int, duration time.Duration, incomplete bool) {
	h := s.cfg.Hooks.PostSession
	if len(h.Command) == 0 || h.TimeoutSec < 0 {
		return
	}
	h.Mode = postSessionMode(h.Mode, s.signalExit.Load())
	if h.Mode != "sync" && h.Mode != "async" {
		return // config validation already warned about this mode
	}
	header := s.log.Header
	info := hook.Info{
		LogPath: logPath, SessionID: header.SessionID, Case: header.Case, Operator: header.Operator,
		Command: s.args[0], Target: cmp.Or(s.target.Alias, header.Target), Mode: h.Mode,
		ExitCode: exitCode, LogIncomplete: incomplete, Duration: duration,
	}
	seconds := min(int64(h.TimeoutSeconds()), math.MaxInt64/int64(time.Second))
	timeout := time.Duration(seconds) * time.Second
	var result hook.Result
	var runErr error
	if h.Mode == "async" {
		runErr = hook.StartAsync(h.Command, info, timeout)
		if runErr == nil {
			return
		}
		result = hook.Result{Time: time.Now(), Session: info.SessionID, Mode: info.Mode, Exit: -1, OutputTail: runErr.Error()}
	} else {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		defer stop() // keep handling signals until the result is recorded
		result, runErr = hook.Run(ctx, h.Command, info, timeout, os.Stderr)
	}
	dir, err := hook.Directory()
	if err == nil {
		err = hook.AppendResult(dir, result)
	}
	if err != nil {
		console.Warnf("writing hooks.log: %v", err)
	}
	if runErr != nil {
		console.Warnf("post_session hook failed: %v (see ~/.kuroko/hooks.log)", runErr)
	}
}

func postSessionMode(mode string, signalExit int32) string {
	if mode == "" || mode == "sync" {
		if signalExit == 128+int32(syscall.SIGHUP) {
			return "async"
		}
		return "sync"
	}
	return mode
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

	// PTY master → stdout + log file. The log side is wrapped fail-open so a
	// log write error (e.g. disk full) never stalls this copy: an unwrapped
	// MultiWriter aborts entirely on the first error/short write from any
	// writer, which would stop draining the PTY and hang the child process
	// (and this terminal) the next time it writes.
	io.Copy(io.MultiWriter(os.Stdout, s.logWriter()), ptmx)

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
