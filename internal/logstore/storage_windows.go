package logstore

import (
	"fmt"
	"os"

	"github.com/nagayon-935/kuroko/internal/filelock"
)

func openRotationCandidate(path string) (*os.File, error) { return filelock.OpenNoFollow(path) }

func openCompressionSource(path string) (*os.File, error) {
	f, err := filelock.OpenNoFollow(path)
	if err != nil {
		return nil, err
	}
	if err := filelock.Try(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("locking log for compression: %w", err)
	}
	return f, nil
}

// The handle shares delete access. Keep the lock through removal.
func closeBeforeCompressionRemoval(*os.File) error { return nil }

func removeCompressionSource(f *os.File) error { return filelock.RemoveLocked(f) }
