//go:build !windows

package follow

import "os"

func deletePending(*os.File) bool { return false }
