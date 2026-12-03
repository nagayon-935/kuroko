package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/nagayon-935/kuroko/internal/viewer"
)

const viewUsage = "usage: kuroko view [--follow | --line N] (--last | <logfile>)\nOpens a saved log in the split-pane viewer, or streams it with --follow (-f).\n  --last      open the most recent session\n  -f, --follow  stream the log to stdout until the session ends\n  --line N    open at 1-based raw log line N (cannot be combined with --follow)\n"

// runView implements `kuroko view`: --follow streams the log, --line opens
// the viewer at a line, otherwise the plain viewer runs. Argument and log
// resolution errors come back with inViewer false (main prints "view error");
// a failure of the viewer itself comes back with inViewer true ("viewer
// error").
func runView(args []string, logDir string, stdout, stderr io.Writer) (inViewer bool, err error) {
	fs := flag.NewFlagSet("view", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, viewUsage) }
	var follow, last bool
	var line int
	fs.BoolVar(&follow, "follow", false, "")
	fs.BoolVar(&follow, "f", false, "")
	fs.BoolVar(&last, "last", false, "")
	fs.IntVar(&line, "line", 0, "")

	flagArgs, posArgs, err := splitFlags(fs, args)
	if err != nil {
		return false, err
	}
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return false, nil
		}
		return false, err
	}
	var hasLine bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "line" {
			hasLine = true
		}
	})
	if follow && hasLine {
		return false, errors.New("--line cannot be combined with --follow")
	}
	if last {
		if len(posArgs) != 0 {
			return false, errors.New("use either --last or a log file, not both")
		}
		posArgs = []string{"--last"}
	}
	if follow {
		return false, runFollow(posArgs, logDir, stdout)
	}
	path, err := resolveLogArgument(posArgs, logDir)
	if err != nil {
		return false, err
	}
	if hasLine {
		return true, openAtLine(path, line)
	}
	return true, viewer.Run(path)
}
