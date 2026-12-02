//go:build !windows

package migration

import (
	"errors"
	"os"
	"syscall"
	"time"
)

func setTempFileTimes(f *os.File, modified time.Time) error {
	return os.Chtimes(f.Name(), modified, modified)
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func isDirectoryNotEmpty(err error) bool { return errors.Is(err, syscall.ENOTEMPTY) }
