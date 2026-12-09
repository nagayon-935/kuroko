// Package completion computes shell tab-completion candidates for the
// kuroko CLI and renders the per-shell registration script that wires a
// shell's completion engine up to `kuroko __complete`.
package completion

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nagayon-935/kuroko/internal/config"
	"github.com/nagayon-935/kuroko/internal/logstore"
)

// subcommands are the built-in kuroko subcommand words (in addition to
// wrapping an arbitrary PATH command).
var subcommands = []string{"logs", "view", "export", "migrate", "grep", "help", "config", "completion"}

// globalFlags are accepted before the subcommand/wrapped-command word.
// Go's flag package stops parsing at the first non-flag word, so they are
// never offered after it.
var globalFlags = []string{"--log-dir", "-d", "--case", "--help", "-h", "--version", "-v"}

// logDirFlagNames are the names (leading dashes stripped) that take the
// log-directory value; flag accepts both -name and --name for each.
var logDirFlagNames = map[string]bool{"log-dir": true, "d": true}

// exitFlagNames are boolean flags that make main print and exit before any
// subcommand runs, so nothing after them is worth completing.
var exitFlagNames = map[string]bool{"help": true, "h": true, "version": true, "v": true}

// shells are the shell names accepted by `kuroko completion <shell>`.
var shells = []string{"bash", "zsh", "fish"}

// builtins are the subcommand words main handles itself; any other first
// non-flag word is a command for kuroko to wrap.
var builtins = map[string]bool{
	"logs": true, "view": true, "export": true, "migrate": true, "grep": true,
	"config": true, "help": true, "completion": true, "__complete": true, "__hook-run": true,
}

// Candidates returns the completion candidates for the word currently being
// typed, given ctx: the previously-typed words (kuroko itself and the word
// under the cursor already excluded). cfg supplies the default log
// directory, which ctx may override via -d/--log-dir. home is the user's
// home directory, used to find ~/.ssh/config; "" skips it.
func Candidates(ctx []string, cfg *config.Config, home string) []string {
	p := parseContext(ctx)
	if p.exits || p.needsCase {
		return nil
	}

	logDir := cfg.LogDir
	if p.logDirOverride != "" {
		logDir = p.logDirOverride
	}

	switch p.sub {
	case "":
		return slices.Concat(subcommands, globalFlags)
	case "view":
		return viewCandidates(p.args, logDir)
	case "grep":
		return grepCandidates(p.args)
	case "export":
		return exportCandidates(p.args, logDir)
	case "logs":
		return logsCandidates(p.args)
	case "migrate":
		if len(p.args) == 0 {
			return []string{"--from"}
		}
		return nil
	case "config":
		if len(p.args) == 0 {
			return []string{"check"}
		}
		return nil
	case "completion":
		if len(p.args) > 0 {
			return nil
		}
		return slices.Clone(shells)
	default:
		if builtins[p.sub] {
			return nil // help and the private commands take no completable arguments
		}
		return wrappedCandidates(p.sub, p.args, home)
	}
}

// parsedContext is what main's flag parsing would make of ctx.
type parsedContext struct {
	sub            string   // first non-flag word; "" if none yet
	subIndex       int      // index of sub in ctx; meaningful only if sub != ""
	args           []string // words after sub
	logDirOverride string   // last -d/--log-dir value; "" = use config
	exits          bool     // a help/version flag makes main exit early
	needsCase      bool     // the current word is the free-form case ID
}

// parseContext mirrors how main's flag.FlagSet reads ctx: flags are only
// recognised before the first non-flag word (the subcommand), "--" ends
// flag parsing, and the last -d/--log-dir wins. An empty override is kept
// as "" so that, as in config.Load, the configured directory applies.
//
// The log-dir value may be given as "-d DIR", "--log-dir=DIR", or — since
// bash's default COMP_WORDBREAKS splits on '=' — as "--log-dir", "=", "DIR".
func parseContext(ctx []string) parsedContext {
	var p parsedContext

	for i := 0; i < len(ctx); i++ {
		tok := ctx[i]

		if tok == "--" {
			return withSub(p, ctx, i+1)
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			return withSub(p, ctx, i)
		}

		name, value, hasValue := strings.Cut(strings.TrimLeft(tok, "-"), "=")
		switch {
		case exitFlagNames[name]:
			// Only an explicit false value lets parsing continue; an
			// invalid value makes flag.Parse fail, which also exits.
			if b, err := strconv.ParseBool(value); !hasValue || err != nil || b {
				p.exits = true
				return p
			}
		case logDirFlagNames[name] || name == "case":
			if !hasValue {
				value, i, hasValue = consumeFlagValue(ctx, i)
			}
			if name == "case" {
				p.needsCase = !hasValue
			} else if hasValue {
				p.logDirOverride = value
			}
		}
	}

	return p
}

// consumeFlagValue advances past a flag's separate value token in args[i+1:],
// skipping a standalone "=" produced by bash's COMP_WORDBREAKS splitting.
// ok is false when no value token follows in args.
func consumeFlagValue(args []string, i int) (value string, nextIdx int, ok bool) {
	if i+1 < len(args) && args[i+1] == "=" {
		i++
	}
	if i+1 >= len(args) {
		return "", i, false
	}
	return args[i+1], i + 1, true
}

// withSub records ctx[i] as the subcommand and the remainder as its args.
func withSub(p parsedContext, ctx []string, i int) parsedContext {
	if i >= len(ctx) {
		return p
	}
	p.sub = ctx[i]
	p.subIndex = i
	p.args = ctx[i+1:]
	return p
}

func logFileNames(logDir string) []string {
	entries, err := logstore.ListLogFiles(logDir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.RelativePath)
	}
	return names
}

// exportCandidates follows export's options, which may appear after its file.
func exportCandidates(args []string, logDir string) []string {
	var hasFile, hasLast, hasCommand, hasOutput bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if arg == "--" {
			return logFileNames(logDir)
		}
		if strings.HasPrefix(arg, "-") {
			switch name {
			case "last":
				hasLast = true
			case "command", "output", "o":
				if name == "command" {
					hasCommand = true
				} else {
					hasOutput = true
				}
				if !hasValue {
					var ok bool
					if _, i, ok = consumeFlagValue(args, i); !ok {
						return nil
					}
				}
			default:
				return nil
			}
		} else {
			hasFile = true
		}
	}
	var result []string
	if !hasFile && !hasLast {
		result = append(logFileNames(logDir), "--last")
	}
	if !hasCommand {
		result = append(result, "--command")
	}
	if !hasOutput {
		result = append(result, "--output", "-o")
	}
	return result
}

// viewCandidates follows view's flags, which must precede its log file
// (flag parsing stops at the first non-flag word): --last replaces the
// file, --follow/-f and --line N may be combined with either but not with
// each other. The line number is free text, so nothing is offered for it.
func viewCandidates(args []string, logDir string) []string {
	var hasLast, hasFollow, hasLine bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" || arg == "--" {
			return nil // the log file was given (or "--" ended the flags)
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch name {
		case "last":
			hasLast = true
		case "follow", "f":
			hasFollow = true
		case "line":
			hasLine = true
			if !hasValue {
				if i+1 >= len(args) {
					return nil // completing the line number itself
				}
				i++
			}
		default:
			return nil
		}
	}
	var result []string
	if !hasLast {
		result = append(logFileNames(logDir), "--last")
	}
	if !hasFollow {
		if !hasLine {
			result = append(result, "--follow", "-f")
		}
	}
	if !hasLine && !hasFollow {
		result = append(result, "--line")
	}
	return result
}

// logsCandidates offers logs' flags: --info and --case are mutually exclusive
// and each may be given once.
func logsCandidates(args []string) []string {
	for _, arg := range args {
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if name == "info" || name == "case" || !strings.HasPrefix(arg, "-") {
			return nil
		}
	}
	return []string{"--info", "--case"}
}

// grepCandidates offers grep's flags until the pattern (free text, so never
// completed) is typed. Flags are only recognised before the pattern. --open
// and -l are mutually exclusive; --case takes a value.
func grepCandidates(args []string) []string {
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || !strings.HasPrefix(arg, "-") || arg == "-" {
			return nil
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		seen[name] = true
		if name == "case" && !hasValue {
			if i+1 >= len(args) {
				return nil // the case ID is free text
			}
			i++ // skip the value
		}
	}
	var result []string
	if !seen["i"] {
		result = append(result, "-i")
	}
	if !seen["l"] && !seen["open"] {
		result = append(result, "-l")
	}
	if !seen["open"] && !seen["l"] {
		result = append(result, "--open")
	}
	if !seen["case"] {
		result = append(result, "--case")
	}
	return result
}
