package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/nagayon-935/kuroko/internal/logstore"
	"github.com/nagayon-935/kuroko/internal/migration"
	"github.com/nagayon-935/kuroko/internal/viewer"
)

const logsUsage = "usage: kuroko logs [--info]\nWithout --info, opens the interactive log selector.\n  --info  show storage root, counts, sizes and groups\n"

func runLogs(args []string, logDir string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, logsUsage) }
	info := fs.Bool("info", false, "show storage root, counts, sizes and groups")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%s", synopsis(logsUsage))
	}
	dir, err := resolveLogDir(logDir)
	if err != nil {
		return err
	}
	if *info {
		return logstore.WriteInfo(stdout, dir)
	}
	return viewer.RunSelector(dir)
}

const migrateUsage = "usage: kuroko migrate [--from /absolute/log/directory]\nCopies legacy logs and config to ~/.kuroko, verifies SHA-256 checksums, then removes verified sources.\n"

func runMigration(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, migrateUsage) }
	from := fs.String("from", "", "override the legacy log root")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%s", synopsis(migrateUsage))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("locating home directory: %w", err)
	}
	r, err := migration.Run(home, *from)
	if err != nil {
		return fmt.Errorf("migrating logs: %w", err)
	}
	fmt.Fprintf(stdout, "Migration verified: %d logs, %d files, %d bytes\nStorage: %s\n", r.Logs, r.Files, r.Bytes, r.Destination)
	if r.ConfigMigrated {
		fmt.Fprintln(stdout, "Config: migrated and verified; legacy config removed")
	}
	if r.SourceRemaining {
		fmt.Fprintln(stdout, "Legacy directory contains other files and was retained")
	}
	return nil
}
