package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nagayon-935/kuroko/internal/config"
	"github.com/nagayon-935/kuroko/internal/hook"
	"github.com/nagayon-935/kuroko/internal/notifier"
)

func TestWaitResultNilError(t *testing.T) {
	code, err := waitResult(nil)
	if err != nil {
		t.Errorf("err = %v; want nil", err)
	}
	if code != 0 {
		t.Errorf("code = %d; want 0", code)
	}
}

type fileCheckingNotifier struct {
	endCalls int
	path     string
	err      error
}

func (n *fileCheckingNotifier) NotifyStart(notifier.SessionInfo) error { return nil }

func (n *fileCheckingNotifier) NotifyEnd(info notifier.SessionInfo, path string, code int, duration time.Duration) error {
	n.endCalls++
	n.path = path
	_, n.err = os.Stat(path)
	return n.err
}

func TestFinishNotifiesBeforeRotation(t *testing.T) {
	cfg := &config.Config{
		LogDir: t.TempDir(),
		Storage: config.StorageConfig{Rotation: config.RotationConfig{
			Enabled: true, MaxTotalSizeMB: 1,
		}},
	}
	s, err := New(cfg, []string{"bash"}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.log.Close(0) })
	// A completed log larger than the cap will be removed by rotation.
	if _, err := s.log.Write([]byte(strings.Repeat(strings.Repeat("x", 4096)+"\n", 300))); err != nil {
		t.Fatal(err)
	}
	n := &fileCheckingNotifier{}
	s.notifier = n
	s.start = time.Now()
	s.finish(0)
	if n.endCalls != 1 || n.err != nil {
		t.Fatalf("notification must read log before rotation: calls=%d, err=%v", n.endCalls, n.err)
	}
	if _, err := os.Stat(s.log.Path); !os.IsNotExist(err) {
		t.Fatalf("rotation did not finish: %v", err)
	}
}

func TestFinishConcurrentCallsCompressAndNotifyOnce(t *testing.T) {
	cfg := &config.Config{
		LogDir:  t.TempDir(),
		Storage: config.StorageConfig{CompressOnClose: true},
	}
	s, err := New(cfg, []string{"bash"}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.log.Close(0) })
	n := &fileCheckingNotifier{}
	s.notifier = n
	s.start = time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.finish(0)
		}()
	}
	wg.Wait()
	if n.endCalls != 1 || n.err != nil || !strings.HasSuffix(n.path, ".log.gz") {
		t.Fatalf("completed log notification: calls=%d, path=%s, err=%v", n.endCalls, n.path, n.err)
	}
	if _, err := os.Stat(s.log.Path); !os.IsNotExist(err) {
		t.Fatalf("uncompressed source still exists: %v", err)
	}
}

func TestWaitResultExitError(t *testing.T) {
	// "false" always exits 1, giving a real *exec.ExitError deterministically.
	waitErr := exec.Command("false").Run()

	code, err := waitResult(waitErr)
	if err != nil {
		t.Errorf("err = %v; want nil (ExitError must not be surfaced as a Go error)", err)
	}
	if code != 1 {
		t.Errorf("code = %d; want 1", code)
	}
}

func TestWaitResultNonExitError(t *testing.T) {
	// A generic, non-ExitError failure (here: a plain sentinel) must not be
	// silently swallowed as a successful exit.
	sentinel := errors.New("wait: i/o error")

	code, err := waitResult(sentinel)
	if err == nil {
		t.Fatal("err = nil; want non-nil for a non-ExitError Wait() failure")
	}
	if code != 1 {
		t.Errorf("code = %d; want 1", code)
	}
}

// TestRunPlainSurvivesLogWriteFailure simulates the log destination failing
// mid-session (e.g. disk full) by closing the log's underlying file before
// Run() writes to it. Before the fail-open fix, a write error from
// io.MultiWriter would propagate out of cmd.Run() as a non-ExitError and
// runPlain would report a spurious failure (or, for a PTY session producing
// enough output to fill the pipe buffer, hang indefinitely). This test
// documents the fix at the runPlain path, which is what `go test` actually
// exercises since os.Stdin is not a TTY under the test harness.
func TestRunPlainSurvivesLogWriteFailure(t *testing.T) {
	cfg := &config.Config{LogDir: t.TempDir()}
	s, err := New(cfg, []string{"echo", "hello"}, "")
	if err != nil {
		t.Fatalf("New(): %v", err)
	}

	// Force the log destination closed so any subsequent write fails.
	if err := s.log.Close(0); err != nil {
		t.Fatalf("pre-closing log: %v", err)
	}

	code, err := s.Run()
	if err != nil {
		t.Fatalf("Run() error = %v; want nil (fail-open must swallow the log write failure)", err)
	}
	if code != 0 {
		t.Errorf("code = %d; want 0 (echo's own exit code, unaffected by the log failure)", code)
	}
}

func TestPostSessionHookBeforeRotation(t *testing.T) {
	for _, incomplete := range []bool{false, true} {
		t.Run(fmt.Sprintf("incomplete=%t", incomplete), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.Mkdir("relative-logs", 0700); err != nil {
				t.Fatal(err)
			}
			// Age the log from inside the hook: successful rotation then proves
			// both that the hook could access the final path and that it ran first.
			const script = `set -eu
test -f "$KUROKO_LOG_PATH"
test . -ef "$(dirname "$KUROKO_LOG_PATH")"
touch -t 200001010000 "$KUROKO_LOG_PATH"
printf '%s\n' "$KUROKO_LOG_PATH" "$KUROKO_EXIT_CODE" "$KUROKO_LOG_INCOMPLETE" "$KUROKO_CASE" "$KUROKO_HOOK_MODE"
exit 7`
			cfg := &config.Config{
				LogDir: "relative-logs",
				Storage: config.StorageConfig{
					CompressOnClose: true,
					Rotation:        config.RotationConfig{Enabled: true, MaxAgeDays: 1},
				},
				Hooks: config.HooksConfig{PostSession: config.PostSessionHook{
					Command: []string{"sh", "-c", script}, Mode: "sync",
				}},
			}
			s, err := New(cfg, []string{"sh", "-c", "exit 17"}, "INC-7")
			if err != nil {
				t.Fatal(err)
			}
			s.logFailed.Store(incomplete)
			capture, err := os.CreateTemp(dir, "stderr")
			if err != nil {
				t.Fatal(err)
			}
			original := os.Stderr
			os.Stderr = capture
			t.Cleanup(func() { os.Stderr = original; capture.Close() })
			code, err := s.Run()
			if code != 17 || err != nil {
				t.Fatalf("wrapped command returned %d, %v", code, err)
			}
			path, err := filepath.Abs(s.log.Path)
			if err != nil {
				t.Fatal(err)
			}
			flag := "1"
			if !incomplete {
				flag = "0"
				path += ".gz"
			}
			want := strings.Join([]string{path, "17", flag, "INC-7", "sync", ""}, "\n")
			data, err := os.ReadFile(filepath.Join(config.PathsForHome(home).Directory, "hooks.log"))
			if err != nil {
				t.Fatal(err)
			}
			var r hook.Result
			if err := json.Unmarshal(data, &r); err != nil || r.Exit != 7 || r.Session != s.log.Header.SessionID || r.Mode != "sync" || r.OutputTail != want {
				t.Fatalf("unexpected hook record: %s, %v", data, err)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("expected rotation to remove %s, got %v", path, err)
			}
			stderr, err := os.ReadFile(capture.Name())
			if err != nil || !strings.Contains(string(stderr), "post_session hook failed: exit 7 (see ~/.kuroko/hooks.log)") {
				t.Errorf("missing hook warning: %s, %v", stderr, err)
			}
		})
	}
}

func TestPostSessionHookTarget(t *testing.T) {
	for _, tt := range []struct{ alias, want string }{
		{"edge01", "edge01"},
		{"", "admin@edge01"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			cfg := &config.Config{LogDir: t.TempDir()}
			cfg.Hooks.PostSession.Command = []string{"sh", "-c", `printf %s "$KUROKO_TARGET"`}
			s, err := New(cfg, []string{"ssh", "admin@edge01"}, "")
			if err != nil {
				t.Fatal(err)
			}
			s.target.Alias = tt.alias
			s.start = time.Now()
			s.finish(0)
			data, err := os.ReadFile(filepath.Join(config.PathsForHome(home).Directory, "hooks.log"))
			if err != nil {
				t.Fatal(err)
			}
			var result hook.Result
			if err := json.Unmarshal(data, &result); err != nil || result.Exit != 0 || result.OutputTail != tt.want {
				t.Fatalf("want hook target %q, got record %s, err=%v", tt.want, data, err)
			}
		})
	}
}

func TestInterruptDuringPostSessionHook(t *testing.T) {
	// Deliver SIGINT to the wrapper from inside the hook, once its process
	// group is running. Isolate the wrapper's signal handlers from go test.
	if os.Getenv("KUROKO_TEST_HOOK_INTERRUPT") == "1" {
		cfg := &config.Config{LogDir: t.TempDir()}
		cfg.Hooks.PostSession.Command = []string{"sh", "-c", `kill -INT "$PPID"; exec sleep 2`}
		s, err := New(cfg, []string{"sh", "-c", "exit 17"}, "")
		if err != nil {
			t.Fatal(err)
		}
		code, err := s.Run()
		if err != nil || code != 17 {
			t.Fatalf("wrapped exit = %d, err = %v", code, err)
		}
		return
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	cmd := exec.Command(os.Args[0], "-test.run=^TestInterruptDuringPostSessionHook$")
	cmd.Env = append(os.Environ(), "KUROKO_TEST_HOOK_INTERRUPT=1")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "post_session hook failed:") {
		t.Fatalf("wrapper: %v\n%s", err, output)
	}
	data, err := os.ReadFile(filepath.Join(config.PathsForHome(home).Directory, "hooks.log"))
	if err != nil {
		t.Fatal(err)
	}
	var result hook.Result
	if err := json.Unmarshal(data, &result); err != nil || !result.Canceled || result.TimedOut {
		t.Fatalf("expected canceled hook record, got %s, err=%v", data, err)
	}
}

func TestRunReportsFailedHooksOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := config.PathsForHome(home).Directory
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	failed := filepath.Join(dir, "hooks.failed")
	if err := os.WriteFile(failed, []byte("t1 s1 1\nt2 s2 timeout\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	capture, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stderr
	os.Stderr = capture
	t.Cleanup(func() { os.Stderr = original; capture.Close() })

	for range 2 {
		s, err := New(&config.Config{LogDir: t.TempDir()}, []string{"sh", "-c", "exit 0"}, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Run(); err != nil {
			t.Fatal(err)
		}
	}

	out, err := os.ReadFile(capture.Name())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(out), "2 post_session hook(s) failed since last run"); n != 1 {
		t.Errorf("notice printed %d times; want 1\n%s", n, out)
	}
	if _, err := os.Stat(failed); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("hooks.failed should be removed, got %v", err)
	}
}
