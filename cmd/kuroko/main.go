package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"

	"github.com/nagayon-935/kuroko/internal/completion"
	"github.com/nagayon-935/kuroko/internal/config"
	"github.com/nagayon-935/kuroko/internal/console"
	"github.com/nagayon-935/kuroko/internal/launcher"
	"github.com/nagayon-935/kuroko/internal/session"
)

// version is overridden at build time via -ldflags "-X main.version=v1.2.3"
var version = "dev"

func init() {
	// `go install github.com/nagayon-935/kuroko/cmd/kuroko@v1.2.3` sets no
	// ldflags, but records the module version in the binary.
	if info, ok := debug.ReadBuildInfo(); ok && version == "dev" &&
		info.Main.Version != "" && info.Main.Version != "(devel)" {
		version = info.Main.Version
	}
}

const usage = `kuroko — record terminal sessions and browse their logs

Usage:
  kuroko [options]                       Choose an SSH or serial connection
  kuroko [options] <program> [args...]   Run a program and record its output
  kuroko [options] <subcommand> [args...]

Examples:
  kuroko ssh user@hostname    # Record an SSH session
  kuroko view --last          # Review it after disconnecting

Commands:
  logs          Choose a saved session from an interactive list
  view          Open a saved log or follow a live session
  grep          Search saved logs by regular expression
  export        Write a session or a single command and its output as text
  config check  Show effective settings and report configuration issues
  migrate       Move legacy logs and config to ~/.kuroko
  completion    Print a shell completion script for bash, zsh, or fish

Options:
  -d, --log-dir <dir>  Set the log directory (default: ~/.kuroko/logs/)
  -h, --help           Show this help
  -v, --version        Show the version

Run 'kuroko help <subcommand>' for details, e.g. 'kuroko help grep'.
`

func synopsis(usage string) string {
	return strings.SplitN(usage, "\n", 2)[0]
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes kuroko with the command-line arguments args (without the
// program name) and returns the process exit code. It is split from main so
// the dispatch can be tested without exiting the process.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("kuroko", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }

	var logDir string
	fs.StringVar(&logDir, "log-dir", "", "")
	fs.StringVar(&logDir, "d", "", "")

	var showHelp, showVersion bool
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")
	fs.BoolVar(&showVersion, "version", false, "")
	fs.BoolVar(&showVersion, "v", false, "")

	if err := fs.Parse(args); err != nil {
		return 1
	}

	if showHelp {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if showVersion {
		fmt.Fprintln(stdout, "kuroko "+version)
		return 0
	}

	rest := fs.Args()
	if len(rest) == 0 {
		var err error
		rest, err = launcher.Run()
		if err != nil {
			return fail(stderr, "connection selection: %v", err)
		}
		if len(rest) == 0 {
			return 0 // selection cancelled
		}
	}

	// Built-in sub-commands (after flag parsing)
	switch rest[0] {
	case "help":
		return runHelp(rest[1:], stdout, stderr)
	case "logs":
		if err := runLogs(rest[1:], logDir, stdout, stderr); err != nil {
			return fail(stderr, "logs error: %v", err)
		}
		return 0
	case "migrate":
		if err := runMigration(rest[1:], stdout, stderr); err != nil {
			return fail(stderr, "migration error: %v", err)
		}
		return 0
	case "view":
		if inViewer, err := runView(rest[1:], logDir, stdout, stderr); err != nil {
			if inViewer {
				return fail(stderr, "viewer error: %v", err)
			}
			return fail(stderr, "view error: %v", err)
		}
		return 0
	case "grep":
		code, err := runGrep(rest[1:], logDir, stdout, stderr)
		if err != nil {
			fail(stderr, "grep error: %v", err)
		}
		return code
	case "export":
		if err := runExport(rest[1:], logDir, stdout, stderr); err != nil {
			return fail(stderr, "export error: %v", err)
		}
		return 0
	case "config":
		return runConfig(rest[1:], logDir, stdout, stderr)
	case "completion":
		if err := runCompletion(rest[1:], stdout, stderr); err != nil {
			return fail(stderr, "completion error: %v", err)
		}
		return 0
	case "__complete":
		// Hidden helper invoked by the shell completion script; not
		// listed in usage. rest[1:] is the already-typed context
		// (kuroko itself and the word under the cursor excluded).
		report, err := config.Inspect(config.Options{LogDir: logDir})
		if err != nil {
			return 0 // completion must never surface errors to the shell
		}
		home, _ := os.UserHomeDir() // "" just skips ~/.ssh/config hosts
		_ = completion.Write(stdout, rest[1:], report.Config, home)
		return 0
	}

	cfg, err := config.Load(config.Options{LogDir: logDir})
	if err != nil {
		return fail(stderr, "config error: %v", err)
	}

	sess, err := session.New(cfg, rest)
	if err != nil {
		return fail(stderr, "session error: %v", err)
	}

	exitCode, err := sess.Run()
	if err != nil {
		console.Ferrorf(stderr, "error: %v", err)
	}
	return exitCode
}

func runHelp(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if len(args) > 1 {
		return fail(stderr, "usage: kuroko help [subcommand]")
	}
	switch args[0] {
	case "logs":
		fmt.Fprint(stdout, logsUsage)
	case "view":
		fmt.Fprint(stdout, viewUsage)
	case "grep":
		fmt.Fprint(stdout, grepUsage)
	case "export":
		fmt.Fprint(stdout, exportUsage)
	case "migrate":
		fmt.Fprint(stdout, migrateUsage)
	case "config":
		fmt.Fprint(stdout, configUsage)
	case "completion":
		fmt.Fprint(stdout, completionUsage)
	default:
		return fail(stderr, "unknown help topic %q", args[0])
	}
	return 0
}

const completionUsage = `usage: kuroko completion [bash|zsh|fish]
Print a completion script for the selected shell (default: bash).

To load completions in the current bash session:
  eval "$(kuroko completion bash)"

To install them for future bash sessions with bash-completion:
  mkdir -p ~/.local/share/bash-completion/completions
  kuroko completion bash > ~/.local/share/bash-completion/completions/kuroko
`

func runCompletion(args []string, stdout, stderr io.Writer) error {
	if isHelpFlag(args) {
		fmt.Fprint(stderr, completionUsage)
		return nil
	}
	if len(args) > 1 {
		return fmt.Errorf("%s", synopsis(completionUsage))
	}
	shell := "bash"
	if len(args) == 1 {
		shell = args[0]
	}
	return completion.WriteScript(stdout, shell)
}

func isHelpFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "-h" || arg == "--help" {
			return true
		}
	}
	return false
}

// fail reports an error on stderr and returns the exit code for it.
func fail(stderr io.Writer, format string, args ...any) int {
	console.Ferrorf(stderr, format, args...)
	return 1
}
