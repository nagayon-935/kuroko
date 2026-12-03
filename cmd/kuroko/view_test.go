package main

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestRunViewFollowStreamsFinishedLog(t *testing.T) {
	logDir := isolate(t)
	content := "# kuroko session log\nrouter output\n" + testFooter
	path := writeTestLog(t, logDir, "ssh/r1/20260617_180000_ssh_r1.log", content)

	for _, args := range [][]string{
		{"-d", logDir, "view", "--follow", "--last"},
		{"-d", logDir, "view", "--last", "-f"},
		{"-d", logDir, "view", "-f", path},
		{"-d", logDir, "view", path, "--follow"},
	} {
		code, stdout, stderr := runCLI(t, args...)
		if code != 0 || stdout != content {
			t.Errorf("run(%q) = %d, stdout %q, stderr %q; want 0 and the log", args, code, stdout, stderr)
		}
	}
}

func TestRunViewFollowReportsErrors(t *testing.T) {
	logDir := isolate(t)
	for _, args := range [][]string{
		{"-d", logDir, "view", "--follow"},                                  // no log argument
		{"-d", logDir, "view", "--follow", filepath.Join(logDir, "no.log")}, // missing file
		{"-d", logDir, "view", "--follow", "--bogus", "x.log"},              // unknown option still rejected
	} {
		code, _, stderr := runCLI(t, args...)
		if code != 1 {
			t.Errorf("run(%q) = %d, stderr %q; want 1", args, code, stderr)
		}
	}
}

func TestViewLine(t *testing.T) {
	logDir := isolate(t)
	path := writeTestLog(t, logDir, "ssh/a/20260101_000000_ssh_a.log", "one\ntwo\nthree\n")

	t.Run("opens the viewer at the line", func(t *testing.T) {
		for _, args := range [][]string{
			{"view", "--line", "2", path},
			{"view", "--line=2", path},
			{"view", path, "--line", "2"}, // anywhere in view's arguments
			{"view", "--last", "--line=2"},
		} {
			l := stubOpeners(t, true)
			if code, _, _ := runCLI(t, append([]string{"-d", logDir}, args...)...); code != 0 || !reflect.DeepEqual(l.lines, []string{path + ":2"}) {
				t.Errorf("run(%q) = %d, launched %+v; want 0, %s:2", args, code, l, path)
			}
		}
	})
	t.Run("rejects --follow", func(t *testing.T) {
		l := stubOpeners(t, true)
		for _, args := range [][]string{{"view", "--follow", "--line", "1", path}, {"view", "-f", "--line=1", "--last"}} {
			if code, stdout, _ := runCLI(t, append([]string{"-d", logDir}, args...)...); code != 1 || stdout != "" {
				t.Errorf("run(%q) = %d, %q; want a usage error (1) and no output", args, code, stdout)
			}
		}
		if len(l.lines) != 0 {
			t.Fatalf("launched %+v", l)
		}
	})
	t.Run("bad values are errors", func(t *testing.T) {
		l := stubOpeners(t, true)
		for _, args := range [][]string{{"view", "--line", "x", path}, {"view", path, "--line"}, {"view", "--follow", "--line"}} {
			if code, _, _ := runCLI(t, append([]string{"-d", logDir}, args...)...); code != 1 {
				t.Errorf("run(%q) = %d; want 1", args, code)
			}
		}
		if len(l.lines) != 0 {
			t.Fatalf("launched %+v", l)
		}
	})
	t.Run("out of range fails before the TUI", func(t *testing.T) {
		// The real viewer is used: it must reject the line without touching
		// the terminal.
		for _, line := range []string{"0", "4", "-2"} {
			if code, _, _ := runCLI(t, "-d", logDir, "view", "--line", line, path); code != 1 {
				t.Errorf("--line %s = %d; want 1", line, code)
			}
		}
	})
}
