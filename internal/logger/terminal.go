package logger

import (
	"bytes"
	"io"
	"time"
	"unicode/utf8"

	"github.com/nagayon-935/kuroko/internal/logstore"
)

// terminal is a minimal terminal emulator that turns the PTY byte stream
// into log rows. Control characters and CSI sequences edit the current row
// (lineBuffer) or move between rows still held in memory (rowWindow); each
// newline commits the row, tagged as a command when promptTracker finds a
// prompt on it, and masked by the redactor when redaction is enabled.
type terminal struct {
	line           lineBuffer
	rows           rowWindow
	prompts        promptTracker
	redactor       *redactor           // nil when redaction is disabled
	streamRedactor *lineStreamRedactor // lazily allocated on first spill when redaction is enabled

	pendingCR      bool              // \r was the last control char seen; defer reset until next char
	esc            escapeParser      // escape sequence in progress, possibly split across feed calls
	runeBuf        [utf8.UTFMax]byte // incomplete UTF-8 rune carried across feed calls
	runeLen        int               // valid prefix length in runeBuf
	lineScratch    []byte            // reusable buffer for rendering the current line
	metaScratch    []byte            // reusable buffer for formatting command metadata
	maxCols        int               // spill threshold in display columns; 0 means maxBufferedCols
	spillAt        int               // precomputed spill threshold (colLimit() if spill allowed, math.MaxInt otherwise)
	spillChunkSize int               // spill write buffer size in bytes; 0 means streamChunkSize
	spilled        bool              // current row has spilled past colLimit() directly to rows.out
	spillBuf       []byte            // chunk buffer for printable UTF-8 bytes while spilled
}

func newTerminal(out io.Writer, redactionEnabled, networkMode bool) *terminal {
	t := &terminal{
		rows:    rowWindow{out: out},
		prompts: promptTracker{networkMode: networkMode},
	}
	if redactionEnabled {
		t.redactor = &redactor{}
	}
	t.setSpillLimit(0)
	return t
}

// feed runs data through the terminal simulation. It handles the control
// characters that readline uses for in-place line editing:
//   - \r  (0x0D) carriage return — set pendingCR; the reset to column 0 is
//     deferred until the next printable character arrives.
//   - \b  (0x08) backspace — move cursor one column left
//   - \n  (0x0A) newline    — commit the current line
//
// pendingCR is the key to handling the PTY driver's ONLCR behaviour: the
// driver converts \r\n → \r\r\n, and that sequence is often split across
// two successive write calls (\r at the end of one, \n at the start of the
// next).  By NOT resetting the cursor immediately on \r, the content built
// up in the line survives until the \n commits it.  If a printable char
// follows \r instead (readline overwrite), the deferred reset fires then.
//
// The prompt snapshot handles the readline "accept-line" redraw: just before
// executing a command, bash/readline erases the prompt and redraws only the
// bare command text (e.g. "cat foo" instead of "user@host:~$ cat foo").  The
// first bare \r snapshots the full prompt+command; if the subsequent
// overwrite produces fewer chars, the snapshot is committed so the prompt is
// preserved.
func (t *terminal) feed(data []byte) error {
	for len(data) > 0 {
		var (
			n   int
			err error
		)
		if t.spilled {
			n, err = t.feedSpilled(data)
		} else {
			n, err = t.feedBuffered(data)
		}
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return t.flushAtPrompt()
}

// feedBuffered processes bytes while the current row is in Buffered mode. It
// returns the number of bytes consumed before either reaching the end of data
// or transitioning into Spilled mode.
func (t *terminal) feedBuffered(data []byte) (int, error) {
	for i, b := range data {
		if t.esc.active() {
			if seq, done := t.esc.feed(b); done {
				if err := t.handleEscape(seq); err != nil {
					return 0, err
				}
			}
			continue
		}
		if b == 0x1b {
			if t.runeLen > 0 {
				if err := t.flushRuneBuf(); err != nil {
					return 0, err
				}
				if t.spilled {
					return i, nil
				}
			}
			if t.pendingCR {
				t.snapshotLine()
			}
			t.esc.start()
			continue
		}

		switch b {
		case '\n':
			if t.runeLen > 0 {
				if err := t.flushRuneBuf(); err != nil {
					return 0, err
				}
				if t.spilled {
					return i, nil
				}
			}
			// If pendingCR is set the \r was the CR half of a CRLF pair —
			// do not reset the cursor; commit the content that is already there.
			t.pendingCR = false
			if err := t.commitLine(); err != nil {
				return 0, err
			}
		case '\r':
			if t.runeLen > 0 {
				if err := t.flushRuneBuf(); err != nil {
					return 0, err
				}
				if t.spilled {
					return i, nil
				}
			}
			t.pendingCR = true
		case '\b':
			if t.runeLen > 0 {
				if err := t.flushRuneBuf(); err != nil {
					return 0, err
				}
				if t.spilled {
					return i, nil
				}
			}
			if t.pendingCR {
				t.line.home()
				t.pendingCR = false
			}
			t.line.backspace()
		default:
			if b < 0x20 {
				if t.runeLen > 0 {
					if err := t.flushRuneBuf(); err != nil {
						return 0, err
					}
					if t.spilled {
						return i, nil
					}
				}
				continue // discard other non-printable control bytes
			}
			// Accumulate UTF-8 bytes until a full rune is available; a
			// multi-byte character (e.g. Japanese) may be split across
			// several PTY bytes, or even across Write() calls, since this
			// state persists between calls.
			if b < utf8.RuneSelf && t.runeLen == 0 {
				// ASCII outside a pending multi-byte rune is a complete
				// rune by itself: skip the buffer round trip.
				if t.pendingCR {
					t.snapshotLine()
				}
				t.line.put(rune(b))
				if t.line.col >= t.spillAt {
					if err := t.beginSpill(); err != nil {
						return 0, err
					}
					return i + 1, nil
				}
				continue
			}
			t.runeBuf[t.runeLen] = b
			t.runeLen++
			for t.runeLen > 0 && utf8.FullRune(t.runeBuf[:t.runeLen]) {
				r, size := utf8.DecodeRune(t.runeBuf[:t.runeLen])
				t.runeLen = copy(t.runeBuf[:], t.runeBuf[size:t.runeLen])
				if t.pendingCR {
					t.snapshotLine()
				}
				t.line.put(r)
				if t.line.col >= t.spillAt {
					if err := t.beginSpill(); err != nil {
						return 0, err
					}
					if err := t.drainSpillRuneBuf(); err != nil {
						return 0, err
					}
					return i + 1, nil
				}
			}
		}
	}
	return len(data), nil
}

// flushAtPrompt writes out the pending rows once the prompt is back on the
// current row with nothing typed after it: the previous command's output is
// complete (e.g. the last page of a paged "show run"), so it is put on disk
// without waiting for the next command. It is skipped while a redraw is in
// progress, and is cheap when nothing is pending.
func (t *terminal) flushAtPrompt() error {
	if t.spilled || len(t.rows.rows) == 0 || t.rows.cursor != len(t.rows.rows) || t.line.col == 0 {
		return nil
	}
	if t.line.visibleLenExceeds(t.prompts.barePromptColLimit()) {
		return nil
	}
	raw := t.line.textInto(t.lineScratch[:0])
	t.lineScratch = raw
	if !t.prompts.isBarePrompt(raw) {
		return nil
	}
	return t.rows.flushAbove()
}

// commitLine records the current row in the row window, tagged with a
// command marker when it carries a prompt, and starts a fresh row.
func (t *terminal) commitLine() error {
	raw := t.line.textInto(t.lineScratch[:0])
	t.lineScratch = raw
	out, hasCommand := t.prompts.classify(raw)

	var meta []byte
	if hasCommand {
		meta = logstore.AppendCommandMeta(t.metaScratch[:0], time.Now())
		t.metaScratch = meta
		// A new command began, so the previous one's output is final.
		if err := t.rows.flushAbove(); err != nil {
			return err
		}
	}

	if t.redactor != nil {
		out = t.redactor.redact(out)
	}
	if err := t.rows.commitBytes(meta, out); err != nil {
		t.releaseScratch()
		return err
	}
	t.line.reset()
	t.prompts.lineCommitted()
	t.releaseScratch()
	return nil
}

// snapshotLine hands the row, up to the cursor, to the prompt tracker and
// then performs the carriage return deferred by pendingCR. It runs on the
// first escape or printable byte to arrive after a bare \r, just before that
// byte overwrites the row — see feed for why this snapshot is needed to
// survive readline's accept-line redraw.
func (t *terminal) snapshotLine() {
	if t.line.col > 0 {
		raw := t.line.textInto(t.lineScratch[:0])
		t.lineScratch = raw
		t.prompts.snapshot(raw)
	}
	t.line.home()
	t.pendingCR = false
}

// handleEscape applies the sequences that affect what the log records: CSI
// cursor and erase controls, and OSC 133 prompt marks. Everything else
// (colors, titles, hyperlinks, charset switches, …) is dropped.
//
// It returns an error only when rows had to be written out and the write
// failed.
func (t *terminal) handleEscape(seq escapeSeq) error {
	switch seq.kind {
	case '[':
		return t.handleCSI(seq.data)
	case ']':
		t.handleOSC(seq.data)
	}
	return nil
}

// handleOSC applies OSC 133 semantic prompt marks (the FinalTerm shell
// integration protocol emitted by fish, VS Code, WezTerm, iTerm2, kitty,
// Ghostty and the snippets in the README): "A" starts a prompt and "B" ends
// it, so the text between them is known to be the prompt without guessing.
func (t *terminal) handleOSC(payload []byte) {
	mark, ok := bytes.CutPrefix(payload, []byte("133;"))
	if !ok || len(mark) == 0 {
		return
	}
	switch mark[0] {
	case 'A':
		t.prompts.clearMark()
	case 'B':
		// The prompt ends at the cursor; anything right of it (a right
		// prompt drawn before the mark) is not part of it.
		raw := t.line.textToCursorInto(t.lineScratch[:0])
		t.lineScratch = raw
		t.prompts.markPromptEnd(raw)
	}
}

// handleCSI applies a complete CSI sequence (seq starts with ESC [).
func (t *terminal) handleCSI(seq []byte) error {
	final := seq[len(seq)-1]
	params := seq[2 : len(seq)-1]
	if !isStandardCSIParams(params) {
		return nil
	}

	switch final {
	case 'K': // Clear line from cursor
		switch string(params) {
		case "", "0":
			t.line.eraseToEnd()
		case "2":
			t.line.reset()
		}
	case 'C': // Cursor Forward (Right)
		t.line.forward(csiCount(params))
	case 'D': // Cursor Backward (Left)
		t.line.backward(csiCount(params))
	case 'A': // Cursor Up
		t.rows.up(csiCount(params))
	case 'B': // Cursor Down
		t.rows.down(csiCount(params))
	case 'J': // Erase in Display
		switch string(params) {
		case "", "0":
			t.rows.eraseBelow()
		case "2", "3":
			return t.rows.eraseAll()
		}
	case 'P': // Delete character(s) at cursor
		t.line.deleteChars(csiCount(params))
	}
	return nil
}

// flushRuneBuf drains any incomplete UTF-8 prefix held in runeBuf when a
// control byte, escape sequence, or EOF arrives before it can complete.
func (t *terminal) flushRuneBuf() error {
	for t.runeLen > 0 {
		r, size := utf8.DecodeRune(t.runeBuf[:t.runeLen])
		t.runeLen = copy(t.runeBuf[:], t.runeBuf[size:t.runeLen])
		if t.spilled {
			if err := t.writeSpillRune(r); err != nil {
				return err
			}
			continue
		}
		if t.pendingCR {
			t.snapshotLine()
		}
		t.line.put(r)
		if t.line.col >= t.spillAt {
			if err := t.beginSpill(); err != nil {
				return err
			}
		}
	}
	return nil
}

// finish writes out every row still held in memory, including an
// unterminated last row, once the session has ended and no further redraw
// can occur.
func (t *terminal) finish() error {
	defer t.releaseScratch()
	if t.runeLen > 0 {
		if err := t.flushRuneBuf(); err != nil {
			return err
		}
	}
	if t.spilled {
		return t.finishSpill()
	}
	if err := t.rows.flush(); err != nil {
		return err
	}

	// Flush any unterminated line; apply the same prompt recovery as commitLine.
	raw := t.line.textInto(t.lineScratch[:0])
	t.lineScratch = raw
	out := t.prompts.finalLine(raw)
	if len(out) == 0 {
		return nil
	}
	if t.redactor != nil {
		out = t.redactor.redact(out)
	}
	return t.rows.write(pendingRow{text: out})
}
