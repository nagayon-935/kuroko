package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// installEnv is a throwaway home for running install.sh with LOCAL_BIN, as
// `make install` does. uname and id are stubbed to choose the OS and user.
type installEnv struct {
	home, stubs string
	extra       []string
}

func newInstallEnv(t *testing.T, goos, uid, shell string) installEnv {
	t.Helper()
	e := installEnv{home: t.TempDir(), stubs: t.TempDir()}
	e.extra = []string{"SHELL=/bin/" + shell}
	for name, out := range map[string]string{"uname": goos, "id": uid} {
		writeTestFile(t, filepath.Join(e.stubs, name), "#!/bin/sh\necho "+out+"\n", 0o700)
	}
	// Stands in for the built binary: registers a marker as completion.
	writeTestFile(t, filepath.Join(e.stubs, "built"), "#!/bin/sh\necho \"KUROKO_LOADED=$2\"\n", 0o700)
	return e
}

func writeTestFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func (e installEnv) environ() []string {
	bin := filepath.Join(e.home, "bin")
	return append([]string{
		"HOME=" + e.home,
		"PATH=" + strings.Join([]string{e.stubs, bin, os.Getenv("PATH")}, string(os.PathListSeparator)),
		"INSTALL_DIR=" + bin,
		"LOCAL_BIN=" + filepath.Join(e.stubs, "built"),
		"TERM=dumb",
	}, e.extra...)
}

func (e installEnv) run(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("sh", filepath.Join("..", "..", "install.sh"))
	cmd.Env = e.environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(e.home, "bin", "kuroko")); err != nil {
		t.Fatalf("binary not installed: %v\n%s", err, out)
	}
	return string(out)
}

func readOrEmpty(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func TestInstallScriptEnablesCompletion(t *testing.T) {
	tests := []struct {
		name, goos, shell, rc string
		existing              string // "" = rc does not exist
	}{
		{"zsh creates .zshrc", "Darwin", "zsh", ".zshrc", ""},
		{"zsh appends to .zshrc", "Linux", "zsh", ".zshrc", "alias a=b\n"},
		{"bash on Linux uses .bashrc", "Linux", "bash", ".bashrc", "alias a=b\n"},
		{"bash on macOS uses .bash_profile", "Darwin", "bash", ".bash_profile", "alias a=b\n"},
		{"file without a final newline is kept intact", "Linux", "bash", ".bashrc", "alias a=b"},
		{"a commented-out setup does not count", "Linux", "bash", ".bashrc", "# eval \"$(kuroko completion bash)\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newInstallEnv(t, tt.goos, "501", tt.shell)
			rc := filepath.Join(e.home, tt.rc)
			if tt.existing != "" {
				writeTestFile(t, rc, tt.existing, 0o600)
			}

			out := e.run(t)

			first := readOrEmpty(t, rc)
			if !strings.HasPrefix(first, tt.existing+"\n") {
				t.Fatalf("existing content changed:\n%s", first)
			}
			if !strings.Contains(out, "Enabled tab completion for "+tt.shell+" in "+rc) {
				t.Fatalf("output does not name the changed file:\n%s", out)
			}
			if out := e.run(t); !strings.Contains(out, "already set up") {
				t.Fatalf("second run output:\n%s", out)
			}
			if second := readOrEmpty(t, rc); second != first {
				t.Fatalf("second run changed the file:\n%s", second)
			}

			shell, err := exec.LookPath(tt.shell)
			if err != nil {
				t.Skipf("%s not installed", tt.shell)
			}
			cmd := exec.Command(shell, "-c", `. "$1"; echo "loaded=$KUROKO_LOADED"`, tt.shell, rc)
			cmd.Env = e.environ()
			loaded, err := cmd.CombinedOutput()
			if err != nil || strings.TrimSpace(string(loaded)) != "loaded="+tt.shell {
				t.Fatalf("sourcing %s: %v\n%s", tt.rc, err, loaded)
			}
		})
	}
}

func TestInstallScriptLeavesStartupFilesAlone(t *testing.T) {
	const original = "alias a=b\n"
	tests := []struct {
		name, goos, uid, shell, rc string
		setup                      func(t *testing.T, e *installEnv, rc string)
		want, output               string
	}{
		{name: "root", goos: "Linux", uid: "0", shell: "bash", rc: ".bashrc", want: original, output: "running as root"},
		{name: "unsupported shell", goos: "Linux", uid: "501", shell: "fish", rc: ".bashrc", want: original, output: "unsupported shell"},
		{
			name: "opt-out", goos: "Linux", uid: "501", shell: "bash", rc: ".bashrc", want: original,
			setup: func(_ *testing.T, e *installEnv, _ string) { e.extra = append(e.extra, "KUROKO_NO_COMPLETION=1") },
		},
		{
			name: "symbolic link", goos: "Linux", uid: "501", shell: "zsh", rc: ".zshrc", want: original, output: "symbolic link",
			setup: func(t *testing.T, e *installEnv, rc string) {
				target := filepath.Join(e.home, "dotfile")
				if err := os.Rename(rc, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, rc); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing .bash_profile on macOS is not created", goos: "Darwin", uid: "501", shell: "bash", rc: ".bash_profile", output: "does not exist",
			setup: func(t *testing.T, _ *installEnv, rc string) {
				if err := os.Remove(rc); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "read-only file does not fail the install", goos: "Linux", uid: "501", shell: "bash", rc: ".bashrc", want: original, output: "cannot write",
			setup: func(t *testing.T, _ *installEnv, rc string) {
				if os.Geteuid() == 0 {
					t.Skip("root ignores file permissions")
				}
				if err := os.Chmod(rc, 0o400); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newInstallEnv(t, tt.goos, tt.uid, tt.shell)
			rc := filepath.Join(e.home, tt.rc)
			writeTestFile(t, rc, original, 0o600)
			if tt.setup != nil {
				tt.setup(t, &e, rc)
			}

			out := e.run(t)

			if got := readOrEmpty(t, rc); got != tt.want {
				t.Fatalf("%s = %q, want %q", tt.rc, got, tt.want)
			}
			if !strings.Contains(out, tt.output) || strings.Contains(out, "Enabled") {
				t.Fatalf("output lacks %q:\n%s", tt.output, out)
			}
		})
	}
}
