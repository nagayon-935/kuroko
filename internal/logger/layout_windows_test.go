package logger

import (
	"path/filepath"
	"testing"
)

func TestWindowsLogComponents(t *testing.T) {
	for _, target := range []string{"AUX", "nul.txt", "trailing.", "2001:db8::1"} {
		args := []string{`C:\Windows\System32\OpenSSH\SSH.EXE`, "user@" + target}
		l, err := New(t.TempDir(), args, false)
		if err != nil {
			t.Fatalf("New(%q): %v", target, err)
		}
		if err := l.Close(0); err != nil {
			t.Fatal(err)
		}
		if group := filepath.Base(filepath.Dir(filepath.Dir(l.Path))); group != "ssh" {
			t.Errorf("log %q is grouped under %q", l.Path, group)
		}
	}
}
