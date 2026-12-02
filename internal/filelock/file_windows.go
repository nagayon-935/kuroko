package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows locks are mandatory. Reserve a byte at offset 2^62, well beyond
// any log data, so other handles can still read the contents.
func Try(f *os.File) error {
	region := windows.Overlapped{OffsetHigh: 1 << 30}
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &region)
}

func OpenNoFollow(path string) (*os.File, error) {
	return open(path, true)
}

func OpenShared(path string) (*os.File, error) {
	return open(path, false)
}

func open(path string, noFollow bool) (*os.File, error) {
	f, err := openFile(path, noFollow, windows.GENERIC_READ)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return f, nil
}

func openFile(path string, noFollow bool, access uint32) (*os.File, error) {
	if path == "" {
		return nil, windows.ERROR_FILE_NOT_FOUND
	}
	name, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if len(name) >= 248 && !strings.HasPrefix(name, "\\\\?\\") && !strings.HasPrefix(name, "\\\\.\\") {
		if strings.HasPrefix(name, "\\\\") {
			name = "\\\\?\\UNC\\" + name[2:]
		} else {
			name = "\\\\?\\" + name
		}
	}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.FILE_ATTRIBUTE_NORMAL)
	if noFollow {
		flags |= windows.FILE_FLAG_OPEN_REPARSE_POINT
	}
	// Delete sharing lets rotation and compression remove logs with readers open.
	h, err := windows.CreateFile(p, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, err
	}
	if noFollow {
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(h, &info); err != nil {
			windows.CloseHandle(h)
			return nil, err
		}
		if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			windows.CloseHandle(h)
			return nil, windows.ERROR_CANT_ACCESS_FILE
		}
	}
	return os.NewFile(uintptr(h), path), nil
}

// RemoveLocked opens a delete-capable handle and verifies its identity before
// deleting the file. Keeping the lifecycle lock on the original handle
// prevents another kuroko process from processing it in the meantime.
func RemoveLocked(f *os.File) error {
	path := f.Name()
	err := removeLocked(f, path)
	if err != nil {
		return &os.PathError{Op: "remove", Path: path, Err: err}
	}
	return nil
}

func removeLocked(f *os.File, path string) error {
	d, err := openFile(path, true, windows.GENERIC_READ|windows.DELETE)
	if err != nil {
		return err
	}
	defer d.Close()
	locked, err := f.Stat()
	if err != nil {
		return err
	}
	candidate, err := d.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(locked, candidate) {
		return errors.New("file replaced before removal")
	}

	// POSIX deletion unlinks the name while existing readers finish. Older
	// filesystems may only support delete-on-last-close.
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS)
	h := windows.Handle(d.Fd())
	err = windows.SetFileInformationByHandle(h, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		remove := byte(1) // FILE_DISPOSITION_INFO.DeleteFile
		err = windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &remove, 1)
	}
	return err
}

func IsReparsePoint(info os.FileInfo) bool {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return info.Mode()&os.ModeSymlink != 0 ||
		ok && data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
