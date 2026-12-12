package launcher

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/nagayon-935/kuroko/internal/tui"
)

// Input is read one byte at a time on purpose: buffering would consume bytes
// meant for the child process that runs after the launcher exits.

// escState is the progress of escapeParser through a CSI/SS3 sequence.
type escState int

const (
	escIdle     escState = iota // not inside an escape sequence
	escAfterESC                 // ESC read; expecting '[' or 'O'
	escInSeq                    // collecting parameter bytes up to the final byte
)

// maxEscapeSeq bounds an unterminated sequence; longer input is dropped.
const maxEscapeSeq = 16

type escapeParser struct {
	state    escState
	sequence []byte
}

func (e *escapeParser) active() bool {
	return e.state != escIdle
}

func (e *escapeParser) start() {
	e.state = escAfterESC
	e.sequence = e.sequence[:0]
}

func (e *escapeParser) reset() {
	e.state = escIdle
	e.sequence = e.sequence[:0]
}

// step advances the CSI/SS3 escape state machine by one byte.
// When consumed is false, the byte after a bare ESC was not '[' or 'O' and
// should be handled as a normal key press.
func (e *escapeParser) step(key byte) (doneSeq string, consumed bool) {
	if e.state == escAfterESC {
		if key == '[' || key == 'O' {
			e.state = escInSeq
			return "", true
		}
		e.reset()
		return "", false
	}
	e.sequence = append(e.sequence, key)
	if key < '@' || key > '~' {
		if len(e.sequence) > maxEscapeSeq {
			e.reset()
		}
		return "", true
	}
	done := string(e.sequence)
	e.reset()
	return done, true
}

// lineEditor accumulates 1-byte UTF-8 input while filtering CSI/SS3 escape
// sequences, shared by the menu filter and the line prompt.
type lineEditor struct {
	buf []byte
	esc escapeParser
}

func (e *lineEditor) text() string {
	return string(e.buf)
}

func (e *lineEditor) ready() bool {
	return !e.esc.active() && utf8.Valid(e.buf)
}

func (e *lineEditor) handleByte(key byte) (seq string, edited, handled bool) {
	if e.esc.active() {
		doneSeq, consumed := e.esc.step(key)
		if consumed {
			return doneSeq, false, true
		}
	}
	switch key {
	case tui.KeyEsc:
		e.esc.start()
		return "", false, true
	case tui.KeyCtrlU:
		e.buf = nil
	case tui.KeyBackspace, tui.KeyDelete:
		if len(e.buf) > 0 {
			_, n := utf8.DecodeLastRune(e.buf)
			e.buf = e.buf[:len(e.buf)-n]
		}
	default:
		if key < 32 {
			return "", false, false
		}
		e.buf = append(e.buf, key)
	}
	return "", true, true
}

// readByte reads exactly one byte; EOF is reported as a cancellation.
func (p *prompt) readByte() (byte, error) {
	var b [1]byte
	if _, err := io.ReadFull(p.in, b[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return 0, errCancelled
		}
		return 0, err
	}
	return b[0], nil
}

// readKey reads one byte and maps Ctrl+C / Ctrl+D to errCancelled, so every
// input loop shares the same cancellation semantics (including mid-escape).
func (p *prompt) readKey() (byte, error) {
	key, err := p.readByte()
	if err != nil {
		return 0, err
	}
	if key == tui.KeyCtrlC || key == tui.KeyCtrlD {
		return 0, errCancelled
	}
	return key, nil
}

func (p *prompt) line(label string) (string, error) {
	var ed lineEditor
	for {
		if ed.ready() {
			fmt.Fprintf(p.out, "\r\x1b[2K%s%s", label, tui.Plain(ed.text()))
		}
		key, err := p.readKey()
		if err != nil {
			return "", err
		}
		if _, _, handled := ed.handleByte(key); handled {
			continue
		}
		switch key {
		case tui.KeyCtrlB:
			return "", errBack
		case tui.KeyCR, tui.KeyLF:
			fmt.Fprint(p.out, "\r\n")
			return strings.TrimSpace(ed.text()), nil
		}
	}
}
