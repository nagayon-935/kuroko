package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/nagayon-935/kuroko/internal/console"
	"github.com/nagayon-935/kuroko/internal/viewer"
)

const exportUsage = `usage: kuroko export (--last | <logfile>) [--command N] [-o <file>]
Write the full session to stdout by default.

  --last               Select the most recent session
  --command N          Export command N and its output (numbered from 1)
  -o, --output <file>  Write to a file

Example:
  kuroko export --last --command 1 -o command.txt
`

func runExport(args []string, logDir string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, exportUsage) }
	var last bool
	var command int
	var output string
	fs.BoolVar(&last, "last", false, "")
	fs.IntVar(&command, "command", 0, "")
	fs.StringVar(&output, "output", "", "")
	fs.StringVar(&output, "o", "", "")

	flags, files, err := splitFlags(fs, args)
	if err != nil {
		return err
	}
	if err := fs.Parse(flags); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	var hasCommand bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "command" {
			hasCommand = true
		}
	})
	if hasCommand && command <= 0 {
		return fmt.Errorf("--command must be a positive command number")
	}
	files, err = applyLastFlag(last, files)
	if err != nil {
		return err
	}
	if len(files) != 1 {
		return fmt.Errorf("%s", synopsis(exportUsage))
	}
	// resolveLogArgument treats a leading dash as an option; an explicit path
	// after export's -- delimiter is still a legitimate file.
	if !last {
		files[0] = protectDashPath(files[0])
	}
	path, err := resolveLogArgument(files, lazyLogDir(logDir))
	if err != nil {
		return err
	}
	if output == "" || output == "-" {
		return viewer.Export(path, command, stdout)
	}
	if err := viewer.ExportToFile(path, command, output); err != nil {
		return err
	}
	abs, err := filepath.Abs(output)
	if err != nil {
		abs = output
	}
	console.Finfof(stderr, "exported → %s", abs)
	return nil
}
