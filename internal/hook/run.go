package hook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/nagayon-935/kuroko/internal/config"
)

type Result struct {
	Time       time.Time `json:"time"`
	Session    string    `json:"session"`
	Mode       string    `json:"mode"`
	Exit       int       `json:"exit"` // -1 when no exit status is available
	TimedOut   bool      `json:"timed_out"`
	Canceled   bool      `json:"canceled,omitempty"`
	DurationMS int64     `json:"duration_ms"`
	OutputTail string    `json:"output_tail"`
}

// Run executes a hook directly and mirrors its combined output to output if supplied.
// Cancellation and timeout both terminate the hook's process group.
// The result is suitable for logging even if the hook could not start.
func Run(ctx context.Context, command []string, info Info, timeout time.Duration, output io.Writer) (Result, error) {
	return run(ctx, command, info, timeout, 5*time.Second, output)
}

func run(ctx context.Context, command []string, info Info, timeout, grace time.Duration, output io.Writer) (result Result, err error) {
	start := time.Now()
	result = Result{Time: start, Session: info.SessionID, Mode: info.Mode, Exit: -1}
	defer func() {
		result.DurationMS = time.Since(start).Milliseconds()
		result.TimedOut = errors.Is(err, context.DeadlineExceeded)
		result.Canceled = errors.Is(err, context.Canceled)
	}()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if len(command) == 0 {
		return result, errors.New("empty hook command")
	}
	path, err := config.HookExecutable(command[0])
	if err != nil {
		return result, err
	}
	info.LogPath, err = filepath.Abs(info.LogPath)
	if err != nil {
		return result, err
	}

	cmd := exec.Command(path, command[1:]...)
	cmd.Dir = filepath.Dir(info.LogPath)
	cmd.Env = info.env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A nil Stdin connects the child to /dev/null. Own the output pipe so
	// a descendant that inherits it cannot hold Wait past the kill deadline.
	reader, writer, err := os.Pipe()
	if err != nil {
		return result, err
	}
	cmd.Stdout, cmd.Stderr = writer, writer
	err = cmd.Start()
	writer.Close()
	if err != nil {
		reader.Close()
		return result, err
	}

	capture := outputCapture{mirror: output}
	done := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(&capture, reader)
		reader.Close()
		done <- errors.Join(cmd.Wait(), copyErr)
	}()

	select {
	case err = <-done:
		if code := cmd.ProcessState.ExitCode(); code > 0 {
			err = fmt.Errorf("exit %d", code)
		}
	case <-ctx.Done():
		terminateGroup(cmd.Process.Pid, grace, reader, done)
		err = ctx.Err()
	}
	result.OutputTail = string(capture.tail)
	result.Exit = cmd.ProcessState.ExitCode()
	return result, err
}

func terminateGroup(pid int, grace time.Duration, reader *os.File, done <-chan error) {
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
		// The leader can exit while a child with redirected stdio survives.
		if errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
			return
		}
		done = nil
		<-timer.C
	case <-timer.C:
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	if done != nil {
		// Drain any final output, even if a process outside the group kept
		// the descriptor open.
		_ = reader.SetReadDeadline(time.Now().Add(grace))
		<-done
	}
}

type outputCapture struct {
	mirror io.Writer
	tail   []byte
}

func (c *outputCapture) Write(p []byte) (int, error) {
	const limit = 4 << 10
	if c.mirror != nil {
		if _, err := c.mirror.Write(p); err != nil {
			// A closed terminal should not stop us draining the hook's pipe.
			c.mirror = nil
		}
	}
	n := len(p)
	if n >= limit {
		c.tail = append(c.tail[:0], p[n-limit:]...)
	} else {
		keep := min(len(c.tail), limit-n)
		copy(c.tail, c.tail[len(c.tail)-keep:])
		c.tail = append(c.tail[:keep], p...)
	}
	return n, nil
}
