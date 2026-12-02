package session

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type pseudoConsole struct {
	handle  windows.Handle
	process windows.Handle
	input   *os.File
	output  *os.File
}

var createPseudoConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("CreatePseudoConsole")

func startPseudoConsole(size windows.Coord, args []string) (*pseudoConsole, error) {
	if err := createPseudoConsole.Find(); err != nil {
		return nil, fmt.Errorf("ConPTY requires Windows 10 version 1809 or newer: %w", err)
	}
	executable, err := exec.LookPath(args[0])
	if err != nil {
		return nil, err
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return nil, err
	}
	if ext := filepath.Ext(executable); strings.EqualFold(ext, ".bat") || strings.EqualFold(ext, ".cmd") {
		return nil, fmt.Errorf("invoke batch files through cmd.exe: %s", executable)
	}
	app, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return nil, err
	}
	command, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{executable}, args[1:]...)))
	if err != nil {
		return nil, err
	}

	var inputRead, inputWrite windows.Handle
	if err := windows.CreatePipe(&inputRead, &inputWrite, nil, 0); err != nil {
		return nil, err
	}
	defer windows.CloseHandle(inputRead)
	input := os.NewFile(uintptr(inputWrite), "ConPTY input")
	var outputRead, outputWrite windows.Handle
	if err := windows.CreatePipe(&outputRead, &outputWrite, nil, 0); err != nil {
		input.Close()
		return nil, err
	}
	defer windows.CloseHandle(outputWrite)
	output := os.NewFile(uintptr(outputRead), "ConPTY output")
	var h windows.Handle
	if err := windows.CreatePseudoConsole(size, inputRead, outputWrite, 0, &h); err != nil {
		input.Close()
		output.Close()
		return nil, err
	}
	process, err := startConsoleProcess(h, app, command)
	if err != nil {
		// No child was attached, so there is no child output to drain.
		windows.ClosePseudoConsole(h)
		input.Close()
		output.Close()
		return nil, err
	}
	return &pseudoConsole{handle: h, process: process, input: input, output: output}, nil
}

func startConsoleProcess(h windows.Handle, app, command *uint16) (windows.Handle, error) {
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return 0, err
	}
	defer attrs.Delete()
	// This attribute takes the HPCON value as lpValue, per CreateProcess's
	// pseudoconsole contract. The Handle and pointer have the same size.
	value := *(*unsafe.Pointer)(unsafe.Pointer(&h))
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, value, unsafe.Sizeof(h)); err != nil {
		return 0, err
	}
	var startup windows.StartupInfoEx
	startup.Cb = uint32(unsafe.Sizeof(startup))
	// Leave the standard handles null so the child gets them from the
	// pseudoconsole even when Windows would copy the parent's redirected handles.
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.ProcThreadAttributeList = attrs.List()
	var process windows.ProcessInformation
	if err := windows.CreateProcess(app, command, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &startup.StartupInfo, &process); err != nil {
		return 0, err
	}
	windows.CloseHandle(process.Thread)
	return process.Process, nil
}

type processResult struct {
	code int
	err  error
}

func (p *pseudoConsole) wait() <-chan processResult {
	result := make(chan processResult, 1)
	go func() {
		_, err := windows.WaitForSingleObject(p.process, windows.INFINITE)
		var code uint32
		if err == nil {
			err = windows.GetExitCodeProcess(p.process, &code)
		}
		if err != nil {
			result <- processResult{1, fmt.Errorf("waiting for ConPTY command: %w", err)}
			return
		}
		result <- processResult{int(code), nil}
	}()
	return result
}

func (p *pseudoConsole) terminate() { _ = windows.TerminateProcess(p.process, 1) }

func (p *pseudoConsole) copyOutput(dst io.Writer) <-chan error {
	done := make(chan error, 1)
	go func() {
		defer p.output.Close()
		_, err := io.Copy(dst, p.output)
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) {
			err = nil
		}
		done <- err
	}()
	return done
}

func (p *pseudoConsole) shutdown(output <-chan error, stopResize func()) error {
	_ = windows.CloseHandle(p.process)
	// ClosePseudoConsole can synchronously emit a final frame on older Windows
	// versions. Leave the output reader running while shutdown proceeds.
	closed := make(chan struct{})
	go func() {
		if stopResize != nil {
			stopResize()
		}
		windows.ClosePseudoConsole(p.handle)
		_ = p.input.Close()
		close(closed)
	}()
	timer := time.NewTimer(drainTimeout)
	defer timer.Stop()
	var err error
	for output != nil || closed != nil {
		select {
		case err = <-output:
			output = nil
		case <-closed:
			closed = nil
		case <-timer.C:
			return errors.Join(err, errors.New("timed out draining ConPTY output"))
		}
	}
	return err
}
