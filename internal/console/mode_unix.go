//go:build !windows

package console

import (
	"os"

	"golang.org/x/term"
)

func EnableVTOutput(*os.File, bool) (func(), error) { return func() {}, nil }

func Size(in, _ *os.File) (int, int, error) { return term.GetSize(int(in.Fd())) }
