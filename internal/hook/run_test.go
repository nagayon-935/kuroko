package hook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type cancelOnOutput struct{ cancel context.CancelFunc }

func (w cancelOnOutput) Write(p []byte) (int, error) {
	w.cancel()
	return len(p), nil
}

func TestStopKillsProcessGroup(t *testing.T) {
	t.Run("timeout", func(t *testing.T) { testStopKillsProcessGroup(t, false) })
	t.Run("cancel", func(t *testing.T) { testStopKillsProcessGroup(t, true) })
}

func testStopKillsProcessGroup(t *testing.T, interrupt bool) {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "hook")
	// The leader exits on TERM. Its child ignores TERM and closes the output
	// pipes, so waiting for the leader alone cannot detect the surviving child.
	if err := os.WriteFile(script, []byte(`#!/bin/sh
trap '' TERM
sleep 86400 </dev/null >/dev/null 2>&1 &
echo "$$ $!" > pids
trap 'echo TERM > signal; exit 0' TERM
echo ready
wait
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var parent, child int
		data, _ := os.ReadFile(filepath.Join(dir, "pids"))
		if _, err := fmt.Sscan(string(data), &parent, &child); err == nil {
			_ = syscall.Kill(-parent, syscall.SIGKILL)
		}
	})
	info := Info{LogPath: filepath.Join(dir, "session.log"), Mode: "sync"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	timeout := 400 * time.Millisecond
	var output io.Writer = io.Discard
	if interrupt {
		output = cancelOnOutput{cancel}
		timeout = 5 * time.Second
	}
	result, err := run(ctx, []string{script}, info, timeout, 50*time.Millisecond, output)
	if err == nil || result.TimedOut == interrupt || result.Canceled != interrupt {
		t.Fatalf("interrupt=%t: result = %+v, err = %v", interrupt, result, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "signal")); err != nil || string(data) != "TERM\n" {
		t.Fatalf("leader did not handle TERM: %q, %v", data, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "pids"))
	if err != nil {
		t.Fatal(err)
	}
	var parent, child int
	if _, err := fmt.Sscan(string(data), &parent, &child); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{parent, child} {
		deadline := time.Now().Add(time.Second)
		for !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			// Orphans may remain zombies until the system reaper collects them.
			state, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
			if strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("process %d survived", pid)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestRunCapturesCombinedTail(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	script := filepath.Join(dir, "hook")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
if read -r input; then exit 99; fi
printf '%s' "$1"
printf '%s' "$2" >&2
exit 7
`), 0700); err != nil {
		t.Fatal(err)
	}
	first := strings.Repeat("a", 8192)
	second := " literal $(echo unsafe) \n"
	var output strings.Builder
	info := Info{LogPath: filepath.Join(dir, "x.log"), Mode: "sync", SessionID: "id"}
	result, err := Run(t.Context(), []string{"~/hook", first, second}, info, time.Second, &output)
	if err == nil || result.Exit != 7 || result.TimedOut || result.Mode != "sync" || result.Session != "id" || result.Time.IsZero() {
		t.Fatalf("unexpected result: exit=%d, mode=%s, err=%v", result.Exit, result.Mode, err)
	}
	want := first + second
	if output.String() != want || result.OutputTail != want[len(want)-4096:] {
		t.Errorf("unexpected mirrored output (%d bytes) or tail (%d bytes)", output.Len(), len(result.OutputTail))
	}
}

func TestRunStartFailure(t *testing.T) {
	result, err := Run(t.Context(), []string{filepath.Join(t.TempDir(), "missing")}, Info{SessionID: "id", Mode: "sync"}, time.Second, io.Discard)
	if err == nil || result.Exit != -1 || result.TimedOut || result.Session != "id" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
}
