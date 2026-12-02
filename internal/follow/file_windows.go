package follow

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func deletePending(f *os.File) bool {
	// DeleteFile can leave the name pending deletion until the last handle
	// closes. Follow owns one of those handles, so check the open file itself.
	var info struct {
		allocationSize, endOfFile int64
		numberOfLinks             uint32
		deletePending, directory  uint8
	}
	err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileStandardInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err == nil && info.deletePending != 0
}
