package console

import (
	"os"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

// EnableVTOutput leaves redirected output unchanged and returns a restoration
// function for a console screen buffer.
func EnableVTOutput(out *os.File, preserveNewlines bool) (func(), error) {
	h := windows.Handle(out.Fd())
	var old uint32
	if err := windows.GetConsoleMode(h, &old); err != nil {
		return func() {}, nil
	}
	mode := old | windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING
	if preserveNewlines {
		mode |= windows.DISABLE_NEWLINE_AUTO_RETURN
	}
	if err := windows.SetConsoleMode(h, mode); err != nil {
		return nil, err
	}
	return func() { _ = windows.SetConsoleMode(h, old) }, nil
}

// Size queries the visible console window through its output handle.
func Size(_, out *os.File) (int, int, error) { return term.GetSize(int(out.Fd())) }
