//go:build !windows

// Package filelock provides nonblocking exclusive locks for session lifecycle and migration.
package filelock

import (
	"os"
	"syscall"
)

func Try(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func OpenNoFollow(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func RemoveLocked(f *os.File) error { return os.Remove(f.Name()) }

func OpenShared(path string) (*os.File, error) { return os.Open(path) }

func IsReparsePoint(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }
