package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/nagayon-935/kuroko/internal/config"
	"github.com/nagayon-935/kuroko/internal/console"
	"github.com/nagayon-935/kuroko/internal/logstore"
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

func resolveLogArgument(args []string, logDir string) (string, error) {
	return logstore.ResolveViewFile(args, func() (string, error) { return resolveLogDir(logDir) })
}

// resolveLogDir returns the effective log directory (flag > env > config
// file > default) without creating it.
func resolveLogDir(logDir string) (string, error) {
	cfg, err := config.Resolve(config.Options{LogDir: logDir})
	if err != nil {
		return "", err
	}
	return cfg.LogDir, nil
}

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
	if last {
		if len(files) != 0 {
			return fmt.Errorf("use either --last or a log file, not both")
		}
		files = []string{"--last"}
	}
	if len(files) != 1 {
		return fmt.Errorf("%s", synopsis(exportUsage))
	}
	// ResolveViewFile treats a leading dash as an option; an explicit path
	// after export's -- delimiter is still a legitimate file.
	if strings.HasPrefix(files[0], "-") && !last {
		files[0] = "./" + files[0]
	}
	path, err := resolveLogArgument(files, logDir)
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
