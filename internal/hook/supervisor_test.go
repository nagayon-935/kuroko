package hook

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testSessionID = "01JF3K7M8Q2R4S6T9V0W1X2Y3Z"

// TestMain lets StartAsync re-execute this test binary as the supervisor.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "__hook-run" {
		if err := Supervise(os.Args[2:]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func newLog(t *testing.T) *os.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "20260101_000000_ssh_r1.log")
	if err := os.WriteFile(path, []byte("log"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestSupervise(t *testing.T) {
	tests := []struct {
		name       string
		script     string
		timeout    time.Duration
		mutate     func(*supervisorRequest)
		args       []string
		wantErr    bool
		wantFailed string // suffix of the hooks.failed line; empty means no line
		wantExit   int
		wantTO     bool
	}{
		{name: "success", script: "echo ok", timeout: 5 * time.Second},
		{name: "non-zero exit", script: "exit 3", timeout: 5 * time.Second, wantErr: true, wantFailed: "3", wantExit: 3},
		{name: "timeout", script: "sleep 30", timeout: 200 * time.Millisecond, wantErr: true, wantFailed: "timeout", wantExit: -1, wantTO: true},
		{name: "empty command", timeout: 5 * time.Second, wantErr: true, wantFailed: "-1", wantExit: -1,
			mutate: func(r *supervisorRequest) { r.Command = nil }},
		{name: "invalid session id", script: "true", timeout: 5 * time.Second, wantErr: true, wantFailed: "-1", wantExit: -1,
			mutate: func(r *supervisorRequest) { r.Info.SessionID = "bad" }},
		{name: "extra arguments", script: "true", timeout: 5 * time.Second, wantErr: true, wantFailed: "-1", wantExit: -1,
			args: []string{"x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			log := newLog(t)
			req := supervisorRequest{
				Command: []string{"/bin/sh", "-c", tt.script},
				Info:    Info{LogPath: log.Name(), SessionID: testSessionID, Command: "ssh", Mode: "async"},
				Timeout: tt.timeout,
			}
			if tt.mutate != nil {
				tt.mutate(&req)
			}
			data, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv(requestEnv, string(data))

			err = supervise(context.Background(), tt.args, log, dir)

			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v; want error=%v", err, tt.wantErr)
			}
			lines := readLines(t, filepath.Join(dir, "hooks.log"))
			if len(lines) != 1 {
				t.Fatalf("hooks.log lines = %d; want 1", len(lines))
			}
			var got Result
			if err := json.Unmarshal([]byte(lines[0]), &got); err != nil {
				t.Fatal(err)
			}
			if got.Mode != "async" || got.Exit != tt.wantExit || got.TimedOut != tt.wantTO {
				t.Errorf("result = %+v; want exit=%d timed_out=%v mode=async", got, tt.wantExit, tt.wantTO)
			}
			failed := readLines(t, filepath.Join(dir, "hooks.failed"))
			if tt.wantFailed == "" {
				if len(failed) != 0 {
					t.Fatalf("hooks.failed = %q; want none", failed)
				}
				return
			}
			if len(failed) != 1 {
				t.Fatalf("hooks.failed lines = %q; want 1", failed)
			}
			fields := strings.Fields(failed[0])
			if len(fields) != 3 || fields[2] != tt.wantFailed {
				t.Errorf("hooks.failed line = %q; want reason %q", failed[0], tt.wantFailed)
			}
			if _, err := time.Parse(time.RFC3339, fields[0]); err != nil {
				t.Errorf("hooks.failed time: %v", err)
			}
			info, err := os.Stat(filepath.Join(dir, "hooks.failed"))
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("hooks.failed permissions: %v, %v", info, err)
			}
		})
	}
}

func TestSuperviseStripsPrivateEnvironment(t *testing.T) {
	dir := t.TempDir()
	log := newLog(t)
	req := supervisorRequest{
		Command: []string{"/bin/sh", "-c", "env > envdump"},
		Info:    Info{LogPath: log.Name(), SessionID: testSessionID, Command: "ssh", Mode: "async"},
		Timeout: 5 * time.Second,
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(requestEnv, string(data))
	t.Setenv(supervisorPrefix+"OTHER", "secret")

	if err := supervise(context.Background(), nil, log, dir); err != nil {
		t.Fatal(err)
	}

	dump, err := os.ReadFile(filepath.Join(filepath.Dir(log.Name()), "envdump"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dump), supervisorPrefix) {
		t.Errorf("private variables leaked into the hook:\n%s", dump)
	}
	if !strings.Contains(string(dump), "KUROKO_HOOK_MODE=async") {
		t.Errorf("KUROKO_HOOK_MODE=async missing:\n%s", dump)
	}
}

func TestSuperviseCancellation(t *testing.T) {
	dir := t.TempDir()
	log := newLog(t)
	req := supervisorRequest{
		Command: []string{"/bin/sh", "-c", "sleep 30"},
		Info:    Info{LogPath: log.Name(), SessionID: testSessionID, Command: "ssh", Mode: "async"},
		Timeout: time.Minute,
	}
	data, _ := json.Marshal(req)
	t.Setenv(requestEnv, string(data))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	if err := supervise(ctx, nil, log, dir); err == nil {
		t.Fatal("want an error for a canceled hook")
	}
	// The parent deadline surfaces as a timeout; either way the run is recorded as failed.
	if failed := readLines(t, filepath.Join(dir, "hooks.failed")); len(failed) != 1 {
		t.Fatalf("hooks.failed = %q; want 1 line", failed)
	}
}

func TestStartAsyncRunsDetachedSupervisor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	log := newLog(t)
	marker := filepath.Join(filepath.Dir(log.Name()), "ran")
	info := Info{LogPath: log.Name(), SessionID: testSessionID, Command: "ssh", Mode: "async"}

	if err := StartAsync([]string{"/bin/sh", "-c", "touch ran; exit 4"}, info, 10*time.Second); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(home, ".kuroko")
	deadline := time.Now().Add(10 * time.Second)
	for len(readLines(t, filepath.Join(dir, "hooks.failed"))) == 0 || len(readLines(t, filepath.Join(dir, "hooks.log"))) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("supervisor did not record the failed hook in time")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("hook did not run: %v", err)
	}
	// The supervisor has finished, so the transferred lock must be gone.
	probe, err := os.Open(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	for {
		err = syscall.Flock(int(probe.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("lock still held after the supervisor finished: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStartAsyncHoldsSharedLockWhileRunning(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	log := newLog(t)
	info := Info{LogPath: log.Name(), SessionID: testSessionID, Command: "ssh", Mode: "async"}
	if err := StartAsync([]string{"/bin/sh", "-c", "sleep 1"}, info, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	probe, err := os.Open(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	if err := syscall.Flock(int(probe.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
		t.Fatal("exclusive lock acquired while the hook was still running")
	}
	deadline := time.Now().Add(10 * time.Second)
	for syscall.Flock(int(probe.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		if time.Now().After(deadline) {
			t.Fatal("lock was not released after the hook finished")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
