package session

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/nagayon-935/kuroko/internal/console"
	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

const (
	resizeInterval = 100 * time.Millisecond
	drainTimeout   = 2 * time.Second
)

func (s *Session) runWithPTY() (int, error) {
	in, out := os.Stdin, os.Stdout
	if !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) {
		return s.runPlain()
	}

	signals, stopSignals := terminationSignals()
	defer stopSignals()
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return 1, fmt.Errorf("raw mode: %w", err)
	}
	restoreOutput, err := console.EnableVTOutput(out, true)
	if err != nil {
		_ = term.Restore(int(in.Fd()), state)
		return 1, fmt.Errorf("enabling console VT output: %w", err)
	}
	defer func() {
		_ = term.Restore(int(in.Fd()), state)
		restoreOutput()
	}()

	size := consoleSize(out)
	p, err := startPseudoConsole(size, s.args)
	if err != nil {
		return 1, fmt.Errorf("starting ConPTY: %w", err)
	}
	s.log.SetScreenRows(int(size.Y))
	stopResize := p.watchSize(out, size, s.log.SetScreenRows)
	// A pending console read can last until the CLI exits. The input pipe
	// is also closed during ConPTY shutdown to unblock pending writes.
	go func() {
		defer p.input.Close()
		_, _ = io.Copy(p.input, in)
	}()
	output := p.copyOutput(io.MultiWriter(out, s.logWriter()))
	exited := p.wait()

	var outputErr error
	for {
		select {
		case result := <-exited:
			if err := p.shutdown(output, stopResize); err != nil {
				s.logFailed.Store(true)
				outputErr = errors.Join(outputErr, err)
			}
			return result.code, errors.Join(result.err, outputErr)
		case outputErr = <-output:
			// A broken output destination must not leave the child blocked.
			output = nil
			if outputErr != nil {
				s.logFailed.Store(true)
				p.terminate()
			}
		case sig := <-signals:
			s.signalExit.CompareAndSwap(0, int32(windowsSignalExitCode(sig)))
			p.terminate()
		}
	}
}

func consoleSize(out *os.File) windows.Coord {
	w, h, err := console.Size(nil, out)
	if err != nil || w <= 0 || h <= 0 {
		w, h = 80, 24
	}
	return windows.Coord{X: int16(w), Y: int16(h)}
}

func (p *pseudoConsole) watchSize(out *os.File, size windows.Coord, onResize func(int)) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(resizeInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				next := consoleSize(out)
				if next != size && windows.ResizePseudoConsole(p.handle, next) == nil {
					size = next
					onResize(int(size.Y))
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}
