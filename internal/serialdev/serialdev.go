// Package serialdev finds the serial devices kuroko offers as screen targets.
package serialdev

import (
	"os"
	"path/filepath"
	"slices"
)

// patterns name USB serial adapters: tty.usbserial-* and
// tty.usbmodem* on macOS, and ttyUSB* (USB-serial converters) and ttyACM*
// (CDC ACM, e.g. console ports of network devices) on Linux.
var patterns = []string{"tty.usb*", "ttyUSB*", "ttyACM*"}

// List returns the USB serial character devices directly under root (normally
// /dev), sorted by path.
func List(root string) ([]string, error) {
	var devices []string
	for _, pattern := range patterns {
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, err
		}
		for _, path := range matches {
			info, err := os.Stat(path)
			if err == nil && info.Mode()&os.ModeCharDevice != 0 {
				devices = append(devices, path)
			}
		}
	}
	slices.Sort(devices)
	return devices, nil
}
