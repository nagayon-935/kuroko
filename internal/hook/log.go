package hook

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/nagayon-935/kuroko/internal/console"
)

const maxLogSize = 1 << 20

// AppendResult appends one JSON line to hooks.log in the kuroko home directory.
func AppendResult(dir string, result Result) error {
	return recordResult(dir, result, result.Mode == "async" && (result.Exit != 0 || result.TimedOut || result.Canceled))
}

func recordResult(dir string, result Result, notifyFailure bool) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := lockDirectory(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if notifyFailure {
		err = appendFailure(dir, result)
	}
	return errors.Join(err, appendLog(dir, result))
}

// The directory lock stays valid across renames and removals of both files.
func lockDirectory(dir string) (*os.File, error) {
	lock, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func appendLog(dir string, result Result) error {
	line, err := json.Marshal(result)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "hooks.log")
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		if info.Mode().Perm() != 0600 {
			if err := os.Chmod(path, 0600); err != nil {
				return err
			}
		}
		if info.Size() > maxLogSize {
			if err := os.Rename(path, path+".1"); err != nil {
				return err
			}
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}

func appendFailure(dir string, result Result) error {
	status := strconv.Itoa(result.Exit)
	switch {
	case result.TimedOut:
		status = "timeout"
	case result.Canceled:
		status = "canceled"
	}
	f, err := os.OpenFile(filepath.Join(dir, "hooks.failed"), os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s %s %s\n", time.Now().Format(time.RFC3339), cmp.Or(result.Session, "-"), status)
	return errors.Join(err, f.Close())
}

// WarnFailures reports pending failures once, even when several sessions start
// while a supervisor is finishing. An absent kuroko directory stays absent.
func WarnFailures(dir string) error {
	lock, err := lockDirectory(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	path := filepath.Join(dir, "hooks.failed")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	n := 0
	for scanner.Scan() {
		n++
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if n > 0 {
		console.Warnf("%d post_session hook(s) failed since last run → ~/.kuroko/hooks.log", n)
	}
	return os.Remove(path)
}
