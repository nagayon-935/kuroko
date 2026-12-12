package migration

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nagayon-935/kuroko/internal/config"
	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/logstore"
)

// A plan owns the complete list of sources and destinations before copying.
// All logs (including debug companions) precede the configuration transfer.
type migrationPlan struct {
	sources      []string
	files        []transfer
	logs         int
	configSource string
}

func planMigration(paths config.Paths, source string, configTransfer *transfer) (migrationPlan, error) {
	plan := migrationPlan{sources: []string{source}, configSource: paths.LegacyConfigFile}
	if paths.LegacyLogDirectory != source {
		if _, err := os.Lstat(paths.LegacyLogDirectory); err == nil {
			plan.sources = append(plan.sources, paths.LegacyLogDirectory)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return plan, err
		}
	}
	sources, err := dedupeRoots(plan.sources)
	if err != nil {
		return plan, err
	}
	plan.sources = sources
	reserved := map[string][32]byte{}
	for _, root := range plan.sources {
		batch, err := planLogs(root, paths.Directory, reserved)
		if err != nil {
			return plan, err
		}
		plan.files = append(plan.files, batch...)
	}
	plan.logs = len(plan.files)
	companions, err := planRawCompanions(plan.files, reserved)
	if err != nil {
		return plan, err
	}
	plan.files = append(plan.files, companions...)
	if configTransfer != nil {
		plan.files = append(plan.files, *configTransfer)
	}
	return plan, nil
}

func canonicalRoot(path string) (string, error) {
	clean := filepath.Clean(path)
	resolved, err := filepath.EvalSymlinks(clean)
	if errors.Is(err, fs.ErrNotExist) {
		return clean, nil
	}
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

// dedupeRoots removes any root that is equal to or nested inside another root,
// keeping the outermost directory so recursive scans never plan the same file
// twice. Original paths are preserved for surviving roots so symlink checks in
// planLogs and directory cleanup in cleanupSources keep working as expected.
func dedupeRoots(roots []string) ([]string, error) {
	if len(roots) <= 1 {
		return roots, nil
	}
	canon := make([]string, len(roots))
	for i, r := range roots {
		c, err := canonicalRoot(r)
		if err != nil {
			return nil, err
		}
		canon[i] = c
	}
	out := make([]string, 0, len(roots))
	for i, r := range roots {
		dropped := false
		for j := range roots {
			if i == j {
				continue
			}
			if canon[i] == canon[j] {
				if j < i {
					dropped = true
					break
				}
				continue
			}
			if withinDir(canon[j], canon[i]) {
				dropped = true
				break
			}
		}
		if !dropped {
			out = append(out, r)
		}
	}
	return out, nil
}

// rawCompanionPath returns the debug companion path for a log file.
// KUROKO_RAW_DEBUG creates <log>.raw alongside <log>, and later gzip
// compression renames only the log to <log>.gz, so the companion always drops
// any trailing ".gz" before appending ".raw".
func rawCompanionPath(path string) string {
	return strings.TrimSuffix(path, ".gz") + ".raw"
}

func planRawCompanions(logs []transfer, reserved map[string][32]byte) ([]transfer, error) {
	var companions []transfer
	seen := map[string]bool{}
	for _, log := range logs {
		raw := rawCompanionPath(log.source)
		if seen[raw] {
			continue
		}
		data, err := fingerprint(raw)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		seen[raw] = true
		destination, err := freeDestination(rawCompanionPath(log.destination), data.hash, reserved)
		if err != nil {
			return nil, err
		}
		if reserved != nil {
			reserved[destination] = data.hash
		}
		companions = append(companions, transfer{source: raw, destination: destination, sourceHash: data.hash, targetHash: data.hash, modified: data.modified})
	}
	return companions, nil
}

func planLogs(source, app string, reserved map[string][32]byte) ([]transfer, error) {
	info, err := os.Lstat(source)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("legacy log root is not a real directory: %s", source)
	}
	entries, err := logstore.ListLogFiles(source)
	if err != nil {
		return nil, err
	}
	var plans []transfer
	for _, entry := range entries {
		path := entry.Path
		summary, err := logstore.ReadSummary(path)
		if err != nil {
			return nil, fmt.Errorf("cannot validate legacy log %s: %w", entry.RelativePath, err)
		}
		subdir := "unclassified"
		args := strings.Fields(summary.Command)
		if len(args) > 0 {
			target := summary.Target
			if target == "" {
				target = logger.TargetAddress(args)
			}
			subdir = logger.LogSubdirFor(args[0], target)
		}
		dir, err := logstore.EnsureSubdir(app, filepath.Join("logs", subdir))
		if err != nil {
			return nil, err
		}
		data, err := fingerprint(path)
		if err != nil {
			return nil, err
		}
		target, err := freeDestination(filepath.Join(dir, filepath.Base(entry.RelativePath)), data.hash, reserved)
		if err != nil {
			return nil, err
		}
		reserved[target] = data.hash
		plans = append(plans, transfer{source: path, destination: target, sourceHash: data.hash, targetHash: data.hash, modified: data.modified})
	}
	return plans, nil
}

func freeDestination(path string, want [32]byte, reserved map[string][32]byte) (string, error) {
	ext := ".log"
	if strings.HasSuffix(path, ".log.gz") {
		ext = ".log.gz"
	} else if !strings.HasSuffix(path, ext) {
		ext = filepath.Ext(path)
	}
	base := strings.TrimSuffix(path, ext)
	for i := 0; ; i++ {
		candidate := path
		if i > 0 {
			candidate = fmt.Sprintf("%s_migrated_%d%s", base, i, ext)
		}
		if _, ok := reserved[candidate]; ok {
			continue
		}
		data, err := fingerprint(candidate)
		if errors.Is(err, fs.ErrNotExist) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		if data.hash == want {
			return candidate, nil
		}
	}
}
