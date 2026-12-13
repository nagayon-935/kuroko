package logstore

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"
	"time"
)

// abandonedLogAge is how long a log without a completion footer must have
// been untouched before retention cleanup treats it as abandoned (its session
// was killed or crashed) rather than as a session still running under an
// older kuroko that did not lock its log.
const abandonedLogAge = 24 * time.Hour

const (
	// maxAgeDaysLimit is the largest day count representable as a time.Duration.
	maxAgeDaysLimit = int64(math.MaxInt64 / (24 * time.Hour))
	// maxTotalSizeMBLimit is the largest MiB count representable as int64 bytes.
	maxTotalSizeMBLimit = math.MaxInt64 / (1 << 20)
)

// Match generateFilename's sanitized command and optional target, including
// the numeric suffix createLogFile adds on collisions.
const filenamePart = `[^/\\: *?"<>|\p{Cc}\p{Cf}]{1,96}`

var sessionLogName = regexp.MustCompile(`^[0-9]{8}_[0-9]{6}_` + filenamePart + `(_` + filenamePart + `)?(_[1-9][0-9]*)?\.log(\.gz)?$`)

// IsSessionLogName reports whether name looks like a log file written by a
// kuroko session (see logger's filename generation), as opposed to a foreign
// .log file that happens to live in the log directory. RotateLogs only ever
// removes files that match.
func IsSessionLogName(name string) bool { return sessionLogName.MatchString(name) }

// RotateLogs scans the logDir and removes old logs based on age and total
// session log size. Logs of sessions that are still running are never removed;
// they still count towards the total size.
//
// Files are opened only when they are age-expired or when the provisional size
// total exceeds the size budget: rotation runs at the end of every session, so
// it must not read every saved log while within budget.
func RotateLogs(logDir string, maxAgeDays int, maxTotalSizeMB int) error {
	entries, err := ListLogFiles(logDir)
	if err != nil {
		return err
	}

	if int64(maxAgeDays) > maxAgeDaysLimit {
		maxAgeDays = 0
	}

	pass := &rotationPass{now: time.Now()}
	files := pass.collect(entries, maxAgeDays)

	if maxTotalSizeMB <= 0 || int64(maxTotalSizeMB) > maxTotalSizeMBLimit {
		return pass.err
	}
	pass.pruneBySize(files, int64(maxTotalSizeMB)*(1<<20))
	return pass.err
}

// rotationFile is a session log that is still counted against the size budget.
type rotationFile struct {
	path    string
	size    int64
	modTime time.Time
}

// rotationPass carries the state shared by the age and size phases of one
// RotateLogs call: a single clock reading and the accumulated errors.
type rotationPass struct {
	now time.Time
	err error
}

// exclude asks removeRotationCandidate to remove f and reports whether f
// should leave the size accounting. Name matches count provisionally; a file
// is dropped only when it is removed, unidentifiable or gone. Identified
// active logs and logs whose removal failed still count against the budget.
// Removal errors are joined into p.err in call order.
func (p *rotationPass) exclude(f rotationFile) bool {
	drop, err := removeRotationCandidate(f.path, p.now.Sub(f.modTime))
	if err != nil {
		p.err = errors.Join(p.err, err)
	}
	return drop
}

// collect filters entries to session logs, removes those older than
// maxAgeDays (when positive) and returns the files that remain in the size
// accounting, in entry order. Files that could not be removed stay in it.
func (p *rotationPass) collect(entries []LogFile, maxAgeDays int) []rotationFile {
	var files []rotationFile
	var maxAge time.Duration
	if maxAgeDays > 0 {
		maxAge = time.Duration(maxAgeDays) * 24 * time.Hour
	}

	for _, entry := range entries {
		if !IsSessionLogName(filepath.Base(entry.Path)) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				p.err = errors.Join(p.err, fmt.Errorf("stat %s: %w", entry.RelativePath, err))
			}
			continue
		}

		f := rotationFile{path: entry.Path, size: info.Size(), modTime: info.ModTime()}
		// 1. Remove files older than maxAgeDays
		if maxAgeDays > 0 && p.now.Sub(f.modTime) > maxAge && p.exclude(f) {
			continue
		}
		files = append(files, f)
	}
	return files
}

// pruneBySize removes the oldest files until the total size of files is
// within limitBytes. Nothing is sorted or opened when the provisional total
// already fits. When over budget, counted files are first identified so
// unidentifiable, vanished, or unreadable files are dropped from the total
// before any log is removed.
func (p *rotationPass) pruneBySize(files []rotationFile, limitBytes int64) {
	var totalSize int64
	for _, f := range files {
		totalSize += f.size
	}
	if totalSize <= limitBytes {
		return
	}

	// Provisional total exceeds the budget: drop non-kuroko / unopenable files
	// from the accounting before evicting any real session logs.
	identified := files[:0]
	totalSize = 0
	for _, f := range files {
		if !identifyRotationCandidate(f.path) {
			continue
		}
		identified = append(identified, f)
		totalSize += f.size
	}
	if totalSize <= limitBytes {
		return
	}

	// 2. Sort by modTime (oldest first) and delete until total size is within the limit
	slices.SortFunc(identified, func(a, b rotationFile) int {
		return a.modTime.Compare(b.modTime)
	})

	for _, f := range identified {
		if totalSize <= limitBytes {
			break
		}
		if p.exclude(f) {
			totalSize -= f.size
		}
	}
}

// identifyRotationCandidate opens path and reports whether it is an
// identifiable kuroko session log without locking or removing it.
// Open failures (vanished or unreadable files) and non-kuroko files return
// false, matching removeRotationCandidate's drop rules.
func identifyRotationCandidate(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	identified, _ := RotationMetadata(f)
	return identified
}

// removeRotationCandidate removes the log at path if it is safe to do so and
// returns whether to drop the file from the size total. Outcomes:
//
//   - Open fails: dropped from accounting, nothing reported, nothing removed.
//     The file is gone or unreadable, so it cannot be identified as a kuroko
//     log and will never be removed. Reporting open failures would be a
//     behavior change left for a separate decision.
//   - Not identified as a kuroko log: dropped, never removed.
//   - Lock held by a running session, or no completion footer while idle is
//     under abandonedLogAge: kept and still counted.
//   - Removed (or already gone, ErrNotExist): dropped.
//   - Remove fails with any other error: kept, still counted, error reported.
func removeRotationCandidate(path string, idle time.Duration) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return true, nil
	}
	defer f.Close()
	lockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	identified, finished := RotationMetadata(f)
	if !identified {
		return true, nil
	}
	if lockErr != nil || (!finished && idle < abandonedLogAge) {
		return false, nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("remove %s: %w", path, err)
	}
	return true, nil
}
