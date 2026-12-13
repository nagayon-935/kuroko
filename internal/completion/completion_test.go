package completion

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/nagayon-935/kuroko/internal/config"
)

func TestCandidates(t *testing.T) {
	logDir := t.TempDir()
	for _, f := range []string{"20260617_180000_ssh_edgeSW03.log", "20260101_000000_bash.log.gz"} {
		if err := os.WriteFile(filepath.Join(logDir, f), []byte("x"), 0o600); err != nil {
			t.Fatalf("setup: %v", err)
		}
	}
	otherDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherDir, "20260101_010000_bash.log"), []byte("x"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}

	cfg := &config.Config{LogDir: logDir}

	tests := []struct {
		name string
		ctx  []string
		want []string
	}{
		{
			name: "empty context lists subcommands and global flags",
			ctx:  nil,
			want: []string{"logs", "view", "export", "migrate", "grep", "help", "config", "completion",
				"--log-dir", "-d", "--help", "-h", "--version", "-v"},
		},
		{
			name: "view lists log files from configured log dir",
			ctx:  []string{"view"},
			want: []string{"20260101_000000_bash.log.gz", "20260617_180000_ssh_edgeSW03.log", "--last", "--follow", "-f", "--line"},
		},
		{
			name: "config offers check",
			ctx:  []string{"config"},
			want: []string{"check"},
		},
		{
			name: "config check takes no arguments",
			ctx:  []string{"config", "check"},
		},
		{
			name: "logs offers storage info",
			ctx:  []string{"logs"},
			want: []string{"--info"},
		},
		{
			name: "help subcommand offers nothing",
			ctx:  []string{"help"},
			want: nil,
		},
		{
			name: "view takes a single file: nothing after its argument",
			ctx:  []string{"view", "-d", otherDir},
			want: nil,
		},
		{
			name: "completion takes a single shell: nothing after it",
			ctx:  []string{"completion", "bash"},
			want: nil,
		},
		{
			name: "--log-dir=DIR single token redirects view completion",
			ctx:  []string{"--log-dir=" + otherDir, "view"},
			want: []string{"20260101_010000_bash.log", "--last", "--follow", "-f", "--line"},
		},
		{
			name: "--log-dir = DIR split by COMP_WORDBREAKS redirects view completion",
			ctx:  []string{"--log-dir", "=", otherDir, "view"},
			want: []string{"20260101_010000_bash.log", "--last", "--follow", "-f", "--line"},
		},
		{
			name: "single-dash -log-dir form redirects view completion",
			ctx:  []string{"-log-dir", otherDir, "view"},
			want: []string{"20260101_010000_bash.log", "--last", "--follow", "-f", "--line"},
		},
		{
			name: "help flag short-circuits: main prints usage and exits",
			ctx:  []string{"-h", "view"},
			want: nil,
		},
		{
			name: "version flag short-circuits",
			ctx:  []string{"--version", "view"},
			want: nil,
		},
		{
			name: "help flag explicitly set false does not short-circuit",
			ctx:  []string{"--help=false", "view"},
			want: []string{"20260101_000000_bash.log.gz", "20260617_180000_ssh_edgeSW03.log", "--last", "--follow", "-f", "--line"},
		},
		{
			name: "empty log-dir value falls back to configured dir (like config.Load)",
			ctx:  []string{"--log-dir=", "view"},
			want: []string{"20260101_000000_bash.log.gz", "20260617_180000_ssh_edgeSW03.log", "--last", "--follow", "-f", "--line"},
		},
		{
			name: "last log-dir wins, and an empty last value means configured dir",
			ctx:  []string{"-d", otherDir, "-d=", "view"},
			want: []string{"20260101_000000_bash.log.gz", "20260617_180000_ssh_edgeSW03.log", "--last", "--follow", "-f", "--line"},
		},
		{
			name: "last non-empty log-dir wins",
			ctx:  []string{"-d", "/nonexistent", "-d", otherDir, "view"},
			want: []string{"20260101_010000_bash.log", "--last", "--follow", "-f", "--line"},
		},
		{
			name: "double dash terminates flags",
			ctx:  []string{"--", "view"},
			want: []string{"20260101_000000_bash.log.gz", "20260617_180000_ssh_edgeSW03.log", "--last", "--follow", "-f", "--line"},
		},
		{
			name: "completion subcommand lists supported shells",
			ctx:  []string{"completion"},
			want: []string{"bash", "zsh", "fish"},
		},
		{
			name: "log-dir override redirects view completion",
			ctx:  []string{"-d", otherDir, "view"},
			want: []string{"20260101_010000_bash.log", "--last", "--follow", "-f", "--line"},
		},
		{
			name: "unknown leading word (wrapped command) yields no candidates",
			ctx:  []string{"ssh"},
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Candidates(tt.ctx, cfg, "")
			sortedGot := append([]string(nil), got...)
			sortedWant := append([]string(nil), tt.want...)
			sort.Strings(sortedGot)
			sort.Strings(sortedWant)
			if !reflect.DeepEqual(sortedGot, sortedWant) {
				t.Fatalf("Candidates(%v) = %v, want %v", tt.ctx, got, tt.want)
			}
		})
	}
}

func TestWriteScript(t *testing.T) {
	t.Run("bash returns a completion function sourced by name", func(t *testing.T) {
		var buf strings.Builder
		if err := WriteScript(&buf, "bash"); err != nil {
			t.Fatalf("WriteScript(bash) error = %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, "_kuroko") || !strings.Contains(out, "complete -F _kuroko kuroko") {
			t.Fatalf("bash script missing expected registration, got:\n%s", out)
		}
	})

	t.Run("empty shell defaults to bash", func(t *testing.T) {
		var buf strings.Builder
		if err := WriteScript(&buf, ""); err != nil {
			t.Fatalf("WriteScript(\"\") error = %v", err)
		}
		if !strings.Contains(buf.String(), "_kuroko") {
			t.Fatalf("expected bash script for empty shell, got:\n%s", buf.String())
		}
	})

	for _, tt := range []struct{ shell, header, marker string }{
		{"zsh", "#compdef kuroko", "compdef _kuroko kuroko"},
		{"fish", "# fish completion for kuroko", "complete -c kuroko"},
	} {
		t.Run(tt.shell+" script is served", func(t *testing.T) {
			var buf strings.Builder
			if err := WriteScript(&buf, tt.shell); err != nil {
				t.Fatalf("WriteScript(%s) error = %v", tt.shell, err)
			}
			out := buf.String()
			if !strings.HasPrefix(out, tt.header) {
				t.Fatalf("%s script does not start with %q:\n%.80s", tt.shell, tt.header, out)
			}
			if !strings.Contains(out, tt.marker) {
				t.Fatalf("%s script missing %q", tt.shell, tt.marker)
			}
		})
	}

	t.Run("unknown shell is an error", func(t *testing.T) {
		var buf strings.Builder
		if err := WriteScript(&buf, "tcsh"); err == nil {
			t.Fatal("WriteScript(tcsh) expected error, got nil")
		}
		if buf.Len() != 0 {
			t.Fatalf("unknown shell wrote output: %q", buf.String())
		}
	})
}

func TestGrepAndViewFollowCandidates(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "session.log"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{LogDir: dir}
	for _, tt := range []struct {
		name string
		ctx  []string
		want []string
	}{
		{"grep offers its flags", []string{"grep"}, []string{"-i", "-l", "--open"}},
		{"grep drops a flag already given", []string{"grep", "-i"}, []string{"-l", "--open"}},
		{"grep offers nothing once both flags are given", []string{"grep", "-i", "-l"}, nil},
		{"grep pattern is free text: nothing after it", []string{"grep", "error"}, nil},
		{"grep flags after the pattern are not offered", []string{"grep", "-i", "error"}, nil},
		{"grep after -- takes a pattern", []string{"grep", "--"}, nil},
		{"grep honours global log-dir flags before it", []string{"-d", dir, "grep"}, []string{"-i", "-l", "--open"}},
		{"view offers --follow with --last and files", []string{"view"}, []string{"session.log", "--last", "--follow", "-f", "--line"}},
		{"after --follow files and --last are offered", []string{"view", "--follow"}, []string{"session.log", "--last"}},
		{"after -f files and --last are offered", []string{"view", "-f"}, []string{"session.log", "--last"}},
		{"after --last only --follow remains", []string{"view", "--last"}, []string{"--follow", "-f", "--line"}},
		{"after --follow --last nothing remains", []string{"view", "--follow", "--last"}, nil},
		{"after --last --follow nothing remains", []string{"view", "--last", "-f"}, nil},
		{"after --follow and a file nothing remains", []string{"view", "--follow", "session.log"}, nil},
		{"grep --open excludes -l", []string{"grep", "--open"}, []string{"-i"}},
		{"grep -l excludes --open", []string{"grep", "-l"}, []string{"-i"}},
		{"grep --open -i nothing remains", []string{"grep", "--open", "-i"}, nil},
		{"after --line N files and --last are offered", []string{"view", "--line", "12"}, []string{"session.log", "--last"}},
		{"after --line=N files and --last are offered", []string{"view", "--line=12"}, []string{"session.log", "--last"}},
		{"the line number itself is free text", []string{"view", "--line"}, nil},
		{"after --last --line N nothing remains", []string{"view", "--last", "--line", "3"}, nil},
		{"after --line N a file leaves nothing to offer", []string{"view", "--line", "3", "session.log"}, nil},
		{"after a file compatible flags are offered without --last or a second file", []string{"view", "session.log"}, []string{"--follow", "-f", "--line"}},
		{"after a file and --line N nothing remains", []string{"view", "session.log", "--line", "3"}, nil},
		{"after a file and --line=N nothing remains", []string{"view", "session.log", "--line=3"}, nil},
		{"after a file and --line = N nothing remains", []string{"view", "session.log", "--line", "=", "3"}, nil},
		{"after a file and --line the line number is free text", []string{"view", "session.log", "--line"}, nil},
		{"after a file and --follow nothing remains", []string{"view", "session.log", "--follow"}, nil},
		{"after a file and -f nothing remains", []string{"view", "session.log", "-f"}, nil},
		{"after two files nothing remains", []string{"view", "session.log", "other.log"}, nil},
		{"after -- only files are offered", []string{"view", "--"}, []string{"session.log"}},
		{"after -- and a file nothing remains", []string{"view", "--", "session.log"}, nil},
		{"after a file and -- nothing remains", []string{"view", "session.log", "--"}, nil},
		{"unknown view flag stops completion", []string{"view", "--bogus"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Candidates(tt.ctx, cfg, ""); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Candidates(%v) = %v, want %v", tt.ctx, got, tt.want)
			}
		})
	}
}

func TestExportCandidates(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "session.log"), []byte("output"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{LogDir: dir}
	for _, tt := range []struct {
		ctx  []string
		want []string
	}{
		{[]string{"export"}, []string{"session.log", "--last", "--command", "--output", "-o"}},
		{[]string{"export", "--last"}, []string{"--command", "--output", "-o"}},
		{[]string{"export", "session.log"}, []string{"--command", "--output", "-o"}},
		{[]string{"export", "--command"}, nil},
		{[]string{"export", "-o"}, nil},
		{[]string{"export", "--last", "--command", "2"}, []string{"--output", "-o"}},
		{[]string{"export", "--last", "--command", "=", "2", "-o", "out.txt"}, nil},
	} {
		got := Candidates(tt.ctx, cfg, "")
		if !reflect.DeepEqual(got, tt.want) {
			t.Fatalf("Candidates(%v)=%v; want %v", tt.ctx, got, tt.want)
		}
	}
}

func TestNestedStorageCompletion(t *testing.T) {
	root := t.TempDir()
	relative := filepath.Join("ssh", "router", "session.log")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, relative)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, relative), []byte("log"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{LogDir: root}
	for _, tt := range []struct {
		ctx  []string
		want []string
	}{
		{[]string{"view"}, []string{relative, "--last", "--follow", "-f", "--line"}},
		{[]string{"logs"}, []string{"--info"}},
		{[]string{"logs", "--info"}, nil},
		{[]string{"migrate"}, []string{"--from"}},
	} {
		if got := Candidates(tt.ctx, cfg, ""); !reflect.DeepEqual(got, tt.want) {
			t.Fatalf("Candidates(%v)=%v; want %v", tt.ctx, got, tt.want)
		}
	}
}
