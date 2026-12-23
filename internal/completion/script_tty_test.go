package completion

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestBashDirectoryCompletionOnTerminal presses TAB in a real interactive
// bash: whether readline appends "/" or a space is not visible in COMPREPLY.
func TestBashDirectoryCompletionOnTerminal(t *testing.T) {
	bash := requireShell(t, "bash")
	binDir, argsFile := writeFakeKuroko(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "zzdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	script := writeScriptFile(t, t.TempDir(), "kuroko.bash", bashScript)
	cmd := exec.Command(bash, "--norc", "--noprofile", "-i")
	cmd.Dir = dir
	cmd.Env = shellEnv(binDir, argsFile, ":wrapped=1\n", t.TempDir(), "INPUTRC=/dev/null")
	tty, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = tty.Close()
		_ = cmd.Wait()
	})
	chunks := make(chan string, 64)
	go func() {
		defer close(chunks)
		buf := make([]byte, 4096)
		for {
			n, err := tty.Read(buf)
			if n > 0 {
				chunks <- string(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	waitFor := func(want string) {
		t.Helper()
		var seen strings.Builder
		deadline := time.After(10 * time.Second)
		for !strings.Contains(seen.String(), want) {
			select {
			case s, ok := <-chunks:
				if !ok {
					t.Fatalf("bash exited; output %q lacks %q", seen.String(), want)
				}
				seen.WriteString(s)
			case <-deadline:
				t.Fatalf("output %q lacks %q", seen.String(), want)
			}
		}
	}
	send := func(s string) {
		t.Helper()
		if _, err := tty.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}

	send(". '" + script + "'; echo rea''dy\n")
	waitFor("ready")
	send("kuroko screen zzd\t")
	waitFor("zzdir/")
}
