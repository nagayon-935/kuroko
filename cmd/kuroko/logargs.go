package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/nagayon-935/kuroko/internal/config"
	"github.com/nagayon-935/kuroko/internal/logstore"
)

// lastFlag is the positional spelling the --last flag is rewritten to so that
// resolveLogArgument handles both forms through one path.
const lastFlag = "--last"

// resolveLogArgument accepts either one log path or the convenience --last
// flag. logDir is only called when the log directory is actually needed.
func resolveLogArgument(args []string, logDir func() (string, error)) (string, error) {
	if len(args) != 1 {
		return "", fmt.Errorf("usage: kuroko view <logfile> | kuroko view --last")
	}
	if args[0] == lastFlag {
		dir, err := logDir()
		if err != nil {
			return "", err
		}
		return logstore.LatestLogFile(dir)
	}
	if strings.HasPrefix(args[0], "-") {
		return "", fmt.Errorf("unknown view option %q (use --last or an explicit file path)", args[0])
	}
	return logstore.ResolveLogFile(args[0], logDir)
}

// applyLastFlag folds a parsed --last flag into the positional arguments. It
// rejects combining --last with an explicit log file. view and export share
// the same wording, so they share this check.
func applyLastFlag(last bool, files []string) ([]string, error) {
	if !last {
		return files, nil
	}
	if len(files) != 0 {
		return nil, errors.New("use either --last or a log file, not both")
	}
	return []string{lastFlag}, nil
}

// protectDashPath makes an explicit path that begins with a dash (one given
// after a "--" delimiter) survive resolveLogArgument, which would otherwise
// report it as an unknown option.
func protectDashPath(file string) string {
	if strings.HasPrefix(file, "-") {
		return "./" + file
	}
	return file
}

// lazyLogDir defers log directory resolution until a caller needs it.
func lazyLogDir(logDir string) func() (string, error) {
	return func() (string, error) { return resolveLogDir(logDir) }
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
