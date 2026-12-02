package commandname

import (
	"path/filepath"
	"runtime"
	"strings"
)

// Base recognizes the native spelling of a wrapped command on Windows.
func Base(command string) string {
	name := filepath.Base(command)
	if runtime.GOOS == "windows" {
		name = strings.TrimSuffix(strings.ToLower(name), ".exe")
	}
	return name
}
