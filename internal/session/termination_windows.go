package session

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
)

func terminationSignals() (chan os.Signal, func()) {
	ch := make(chan os.Signal, 1)
	// Go reports Ctrl+C/Ctrl+Break as Interrupt and console close,
	// logoff and shutdown as SIGTERM. Windows can still force exit.
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	return ch, func() { signal.Stop(ch) }
}

func windowsSignalExitCode(sig os.Signal) int {
	if sig == os.Interrupt {
		return 130
	}
	return 143
}

func (s *Session) handleTerminationSignals(_ *term.State) func() {
	signals, stop := terminationSignals()
	done := make(chan struct{})
	go func() {
		select {
		case sig := <-signals:
			code := windowsSignalExitCode(sig)
			s.signalExit.CompareAndSwap(0, int32(code))
			_ = s.cmd.Process.Kill()
			s.finish(code)
			os.Exit(code)
		case <-done:
		}
	}()
	return func() {
		stop()
		close(done)
	}
}
