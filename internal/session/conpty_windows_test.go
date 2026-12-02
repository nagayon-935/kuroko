package session

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

const conptyArg = `two words with "quotes" and trailing slash\`

func TestConPTYChild(t *testing.T) {
	if len(os.Args) != 4 || os.Args[2] != "--" {
		return
	}
	if os.Args[3] != conptyArg {
		os.Exit(2)
	}
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		os.Exit(5)
	}
	if _, err := term.MakeRaw(int(os.Stdin.Fd())); err != nil {
		os.Exit(3)
	}
	var input [1]byte
	if _, err := io.ReadFull(os.Stdin, input[:]); err != nil || input[0] != 'x' {
		os.Exit(4)
	}
	fmt.Fprintln(os.Stdout, "ConPTY session output")
	os.Exit(37)
}

func TestConPTYInputOutputAndExit(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := startPseudoConsole(windows.Coord{X: 90, Y: 30}, []string{exe, "-test.run=^TestConPTYChild$", "--", conptyArg})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	output := p.copyOutput(&buf)
	exited := p.wait()
	sent := make(chan error, 1)
	go func() { _, err := p.input.Write([]byte("x")); sent <- err }()
	var result processResult
	select {
	case result = <-exited:
	case <-time.After(10 * time.Second):
		p.terminate()
		result = <-exited
		t.Error("ConPTY child did not exit before the timeout")
	}
	if err := p.shutdown(output, nil); err != nil {
		t.Fatal(err)
	}
	if err := <-sent; err != nil {
		t.Fatalf("write to ConPTY: %v", err)
	}
	if result.err != nil || result.code != 37 || !bytes.Contains(buf.Bytes(), []byte("ConPTY session output")) {
		t.Fatalf("ConPTY exit = %+v, output = %q", result, buf.String())
	}
}
