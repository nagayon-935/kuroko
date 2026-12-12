package launcher

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestLineFragmentedUTF8(t *testing.T) {
	// Arrange: "é" is 0xC3 0xA9; the editor must not draw an invalid partial rune.
	var out bytes.Buffer
	p := prompt{in: strings.NewReader("a\xc3\xa9\n"), out: &out}

	// Act
	got, err := p.line("> ")

	// Assert
	if err != nil || got != "aé" {
		t.Fatalf("got %q, %v; want %q", got, err, "aé")
	}
	if strings.Contains(out.String(), "a\xc3\x1b") || strings.Contains(out.String(), "a\xc3\r") {
		t.Errorf("partial rune was rendered: %q", out.String())
	}
}

func TestLineBackspaceRemovesWholeRune(t *testing.T) {
	p := prompt{in: strings.NewReader("a\xc3\xa9\x7f\n"), out: &bytes.Buffer{}}
	got, err := p.line("> ")
	if err != nil || got != "a" {
		t.Fatalf("got %q, %v; want %q", got, err, "a")
	}
}

func TestLineOversizedEscapeSequenceIsDropped(t *testing.T) {
	// ESC [ followed by more than maxEscapeSeq non-final bytes is abandoned,
	// after which input is treated as ordinary text again.
	long := strings.Repeat("1", maxEscapeSeq+1)
	p := prompt{in: strings.NewReader("\x1b[" + long + "ab\n"), out: &bytes.Buffer{}}
	got, err := p.line("> ")
	if err != nil || got != "ab" {
		t.Fatalf("got %q, %v; want %q", got, err, "ab")
	}
}

func TestLineCompleteEscapeSequenceIgnored(t *testing.T) {
	p := prompt{in: strings.NewReader("a\x1b[Ab\n"), out: &bytes.Buffer{}}
	got, err := p.line("> ")
	if err != nil || got != "ab" {
		t.Fatalf("got %q, %v; want %q", got, err, "ab")
	}
}

func TestCancellationDuringEscapeSequence(t *testing.T) {
	for _, keys := range []string{"\x1b\x03", "\x1b[\x03", "\x1b[1\x04", "\x1b["} {
		in := strings.NewReader(keys + "untouched")
		p := prompt{in: in, out: &bytes.Buffer{}}
		_, err := p.line("> ")
		if keys == "\x1b[" {
			// Input ends inside the sequence: EOF cancels.
			if !errors.Is(err, errCancelled) {
				t.Errorf("line %q: err %v, want errCancelled", keys, err)
			}
			continue
		}
		if !errors.Is(err, errCancelled) || in.Len() != len("untouched") {
			t.Errorf("line %q: err %v, %d bytes remain", keys, err, in.Len())
		}

		in = strings.NewReader(keys + "untouched")
		p = prompt{in: in, out: &bytes.Buffer{}}
		_, err = p.selectItem("t", []string{"a"}, false, false)
		if !errors.Is(err, errCancelled) || in.Len() != len("untouched") {
			t.Errorf("menu %q: err %v, %d bytes remain", keys, err, in.Len())
		}
	}
}

func TestReadByteEOFIsCancellation(t *testing.T) {
	p := prompt{in: strings.NewReader(""), out: &bytes.Buffer{}}
	if _, err := p.readByte(); !errors.Is(err, errCancelled) {
		t.Fatalf("err %v, want errCancelled", err)
	}
}
