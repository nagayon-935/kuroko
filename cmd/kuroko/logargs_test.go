package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

const (
	errViewUsage    = "usage: kuroko view <logfile> | kuroko view --last"
	errLastConflict = "use either --last or a log file, not both"
)

func TestViewArgumentDiagnostics(t *testing.T) {
	logDir := isolate(t)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no arguments", nil, errViewUsage},
		{"two files", []string{"a", "b"}, errViewUsage},
		{"last with file", []string{"--last", "a.log"}, errLastConflict},
		{"dash file after delimiter", []string{"--", "-x.log"}, `unknown view option "-x.log" (use --last or an explicit file path)`},
		{"last with no logs", []string{"--last"}, "no readable saved logs in " + logDir},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			_, err := runView(tt.args, logDir, &stdout, &stderr)
			if err == nil || err.Error() != tt.want {
				t.Fatalf("runView(%q) error = %v; want %q", tt.args, err, tt.want)
			}
		})
	}
}

func TestExportArgumentDiagnostics(t *testing.T) {
	logDir := isolate(t)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no arguments", nil, "usage: kuroko export (--last | <logfile>) [--command N] [-o <file>]"},
		{"two files", []string{"a", "b"}, "usage: kuroko export (--last | <logfile>) [--command N] [-o <file>]"},
		{"last with file", []string{"--last", "a.log"}, errLastConflict},
		{"bad command", []string{"--command", "0", "a"}, "--command must be a positive command number"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := runExport(tt.args, logDir, &stdout, &stderr)
			if err == nil || err.Error() != tt.want {
				t.Fatalf("runExport(%q) error = %v; want %q", tt.args, err, tt.want)
			}
		})
	}
}

func TestExportDashPrefixedFile(t *testing.T) {
	logDir := isolate(t)
	cwd := t.TempDir()
	t.Chdir(cwd)
	text := "# kuroko:cmd:2026-10-08T10:00:00+09:00\nRouter#show version\nversion 1\n"
	if err := os.WriteFile(filepath.Join(cwd, "-x.log"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := runExport([]string{"--command", "1", "--", "-x.log"}, logDir, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "Router#show version\nversion 1\n" {
		t.Fatalf("export of dash-prefixed file = %q", stdout.String())
	}
}

func TestViewExplicitDotSlashDashFile(t *testing.T) {
	logDir := isolate(t)
	l := stubOpeners(t, true)
	cwd := t.TempDir()
	t.Chdir(cwd)
	if err := os.WriteFile(filepath.Join(cwd, "-x.log"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runView([]string{"--line", "1", "./-x.log"}, logDir, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(l.lines) != 1 || l.lines[0] != "-x.log:1" {
		t.Fatalf("launched %+v", l)
	}
}

func TestResolveLogArgument(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plain.log")
	if err := os.WriteFile(path, []byte("plain output\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup := func() (string, error) { return dir, nil }
	if got, err := resolveLogArgument([]string{"--last"}, lookup); err != nil || got != path {
		t.Fatalf("--last=(%s,%v)", got, err)
	}
	for _, args := range [][]string{nil, {"one", "two"}, {"--unknown"}} {
		if _, err := resolveLogArgument(args, lookup); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}

func TestResolveLogArgumentResolvesLogDirLazily(t *testing.T) {
	calls := 0
	lookup := func() (string, error) { calls++; return t.TempDir(), nil }
	abs := filepath.Join(t.TempDir(), "x.log")
	for _, args := range [][]string{nil, {"--unknown"}, {abs}, {"./x.log"}} {
		_, _ = resolveLogArgument(args, lookup)
	}
	if calls != 0 {
		t.Fatalf("log dir resolved %d times for arguments that do not need it", calls)
	}
	_, _ = resolveLogArgument([]string{"--last"}, lookup)
	if calls != 1 {
		t.Fatalf("--last resolved log dir %d times; want 1", calls)
	}
}
