package migration

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func setTempFileTimes(f *os.File, modified time.Time) error {
	timestamp := windows.NsecToFiletime(modified.UnixNano())
	// Use the handle that performed the writes so closing it preserves
	// the copied timestamp.
	return windows.SetFileTime(windows.Handle(f.Fd()), nil, &timestamp, &timestamp)
}

// FlushFileBuffers does not support directory handles. The temporary
// file's data is synced before publication, and its published contents
// are verified before the source is removed.
func syncDir(string) error { return nil }

func isDirectoryNotEmpty(err error) bool { return errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) }
