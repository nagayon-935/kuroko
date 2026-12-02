package tui

import (
	"os"
	"testing"
)

func TestOpenFailsWhenStdinIsNotATerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = orig })

	if _, err := Open(); err == nil {
		t.Error("Open succeeded on a pipe; want error")
	}
}

func TestSizeFallsBackWhenStdinIsNotATerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = orig })

	if w, h := Size(); w != defaultWidth || h != defaultHeight {
		t.Errorf("Size() = %d, %d; want %d, %d", w, h, defaultWidth, defaultHeight)
	}
}

func TestReadKeyReturnsOneRead(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	orig := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = orig })

	if _, err := w.Write([]byte("\x1b[A")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	key, err := ReadKey()
	if err != nil {
		t.Fatalf("ReadKey: %v", err)
	}
	if string(key) != "\x1b[A" {
		t.Errorf("ReadKey() = %q; want %q", key, "\x1b[A")
	}

	w.Close()
	if _, err := ReadKey(); err == nil {
		t.Error("ReadKey after writer closed succeeded; want EOF")
	}
}
