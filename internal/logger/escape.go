package logger

import "bytes"

// csiPrivPrefix introduces a DEC private-mode CSI sequence (e.g. \x1b[?1049h).
var csiPrivPrefix = []byte("\x1b[?")

// indexAltScreen returns the position and length of the earliest alternate-screen
// switch (\x1b[?1049h, \x1b[?1047h, \x1b[?47h for enter=true, or ...l for
// enter=false) in data, or (-1, 0) when none occurs.
//
// 1049 is the modern form (vim / less / htop); 47 and 1047 are the older
// private modes some full-screen apps still use.
func indexAltScreen(data []byte, enter bool) (idx, n int) {
	final := byte('l')
	if enter {
		final = 'h'
	}
	off := 0
	for {
		pos := bytes.Index(data[off:], csiPrivPrefix)
		if pos < 0 {
			return -1, 0
		}
		abs := off + pos
		rest := data[abs+len(csiPrivPrefix):]
		switch {
		case len(rest) >= 3 && rest[0] == '4' && rest[1] == '7' && rest[2] == final:
			return abs, len(csiPrivPrefix) + 3
		case len(rest) >= 5 && rest[0] == '1' && rest[1] == '0' && rest[2] == '4' && (rest[3] == '7' || rest[3] == '9') && rest[4] == final:
			return abs, len(csiPrivPrefix) + 5
		}
		off = abs + len(csiPrivPrefix)
	}
}

// normalizeLineEndingsInto collapses any run of \r immediately followed by \n
// into a single \n, and leaves bare \r (not followed by \n) untouched.
//
// The local PTY driver (ONLCR) prepends \r before every \n it outputs, so
// the remote's \r\n becomes \r\r\n.  Any number of consecutive \r before \n
// is therefore an artifact and should be reduced to just the \n so that
// the terminal sees a plain newline instead of a cursor-return + newline.
// Bare \r (overwrite/carriage-return without newline) is preserved so that
// the terminal can simulate readline's in-place line editing.
func normalizeLineEndingsInto(dst, p []byte) []byte {
	if cap(dst) < len(p) {
		dst = make([]byte, 0, len(p))
	}
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\r')
		if idx < 0 {
			return append(dst, p...)
		}
		dst = append(dst, p[:idx]...)
		j := idx + 1
		for j < len(p) && p[j] == '\r' {
			j++
		}
		if j < len(p) && p[j] == '\n' {
			// \r+\n → skip the \r run; next iteration starts at '\n'.
			p = p[j:]
			continue
		}
		// Bare \r (or run of bare \r) — preserve for readline overwrites.
		dst = append(dst, p[idx:j]...)
		p = p[j:]
	}
	return dst
}

// incompleteEscapePrefix returns the number of trailing bytes in data that
// look like the start of an incomplete CSI sequence.  Those bytes should be
// buffered and prepended to the next Write call, so that the alternate-screen
// switches (which are CSI sequences) are found even when a write splits them.
// Other sequences need no buffering: the terminal's escapeParser carries any
// sequence across writes by itself, and holding back an OSC tail here would
// only delay the text after it.
func incompleteEscapePrefix(data []byte) int {
	const maxScan = 32
	start := max(len(data)-maxScan, 0)
	for i := len(data) - 1; i >= start; i-- {
		if data[i] != 0x1b {
			continue
		}
		tail := data[i:]
		if len(tail) == 1 || (tail[1] == '[' && !isCompleteCSI(tail)) {
			return len(tail)
		}
		return 0
	}
	return 0
}

// isCompleteCSI reports whether seq (beginning with ESC [) has reached its
// final byte (0x40–0x7E) or been cancelled by CAN/SUB.
func isCompleteCSI(seq []byte) bool {
	if len(seq) < 2 || seq[0] != 0x1b || seq[1] != '[' {
		return false
	}
	for _, c := range seq[2:] {
		if (c >= '@' && c <= '~') || c == 0x18 || c == 0x1a {
			return true
		}
	}
	return false
}

const maxCSICount = 4096

// csiCount returns the repeat count N of a CSI sequence from its parameter
// bytes: the first run of digits, or 1 when there is none (or it is 0).
// Counts are capped at maxCSICount to prevent integer overflow and unbounded
// row allocations on crafted sequences.
func csiCount(params []byte) int {
	var val int
	var found bool
	for _, c := range params {
		if c >= '0' && c <= '9' {
			val = min(val*10+int(c-'0'), maxCSICount)
			found = true
		} else if found {
			break
		}
	}
	if found && val > 0 {
		return val
	}
	return 1
}

// isStandardCSIParams reports whether params contains only standard CSI
// numeric parameter bytes (digits and ';'), excluding private-mode prefixes
// ('?', '>', '<', '=') and intermediate bytes (0x20–0x2F).
func isStandardCSIParams(params []byte) bool {
	for _, c := range params {
		if (c < '0' || c > '9') && c != ';' {
			return false
		}
	}
	return true
}

type escState uint8

const (
	escGround       escState = iota // not inside an escape sequence
	escStart                        // saw ESC
	escIntermediate                 // ESC followed by intermediate bytes, e.g. "ESC (" of ESC ( B
	escCSI                          // ESC [ … up to a final byte
	escString                       // OSC/DCS/SOS/PM/APC payload, up to BEL or ST
	escStringEsc                    // saw ESC inside a string: ST if '\' follows
)

const (
	maxCSILen    = 64  // longer CSI sequences are consumed but not applied
	maxStringLen = 256 // longer OSC/DCS payloads are consumed; only this prefix is kept
)

// escapeSeq is one complete escape sequence that may affect the log.
type escapeSeq struct {
	kind byte   // '[' for CSI, ']' for OSC, 'P'/'X'/'^'/'_' for DCS/SOS/PM/APC; 0 otherwise
	data []byte // CSI: the whole sequence from ESC; strings: the payload
}

// escapeParser consumes escape sequences from the PTY stream the way xterm
// does, so none of their bytes leak into the log as text:
//   - CSI: ESC [ parameters final, the final byte in 0x40–0x7E
//   - OSC, DCS, SOS, PM, APC: ESC ] / P / X / ^ / _ payload, ended by BEL or
//     ST (ESC \); an ESC followed by anything else aborts the string and
//     starts a new sequence, and CAN/SUB cancel it
//   - nF: ESC, intermediates (0x20–0x2F), final, e.g. ESC ( B from tput sgr0
//   - two-byte: ESC final, e.g. ESC M or ESC =
//
// A sequence may be split across any number of writes.
type escapeParser struct {
	state escState
	kind  byte
	buf   []byte
}

func (p *escapeParser) active() bool { return p.state != escGround }

// start begins a sequence; the caller has just seen ESC.
func (p *escapeParser) start() {
	p.state = escStart
	p.buf = p.buf[:0]
}

// feed consumes the next byte of the active sequence and reports whether
// the sequence ended with it. The returned data is only valid until the
// next call.
func (p *escapeParser) feed(b byte) (escapeSeq, bool) {
	switch p.state {
	case escStart:
		switch {
		case b == 0x1b:
			p.start()
		case b == 0x18 || b == 0x1a:
			p.state = escGround
			return escapeSeq{}, true
		case b == '[':
			p.state, p.kind = escCSI, b
			p.buf = append(p.buf[:0], 0x1b, b)
		case b == ']' || b == 'P' || b == 'X' || b == '^' || b == '_':
			p.state, p.kind = escString, b
			p.buf = p.buf[:0]
		case b >= 0x20 && b <= 0x2f:
			p.state = escIntermediate
		default:
			p.state = escGround
			return escapeSeq{}, true
		}
	case escIntermediate:
		if b < 0x20 || b > 0x2f {
			p.state = escGround
			return escapeSeq{}, true
		}
	case escCSI:
		switch {
		case b == 0x1b:
			p.start()
		case b == 0x18 || b == 0x1a:
			p.state = escGround
			return escapeSeq{}, true
		case b >= 0x40 && b <= 0x7e:
			p.state = escGround
			if len(p.buf) >= maxCSILen {
				return escapeSeq{}, true
			}
			p.buf = append(p.buf, b)
			return escapeSeq{kind: '[', data: p.buf}, true
		case b >= 0x20 && len(p.buf) < maxCSILen:
			p.buf = append(p.buf, b)
		}
	case escString:
		switch b {
		case 0x07:
			p.state = escGround
			return escapeSeq{kind: p.kind, data: p.buf}, true
		case 0x1b:
			p.state = escStringEsc
		case 0x18, 0x1a:
			p.state = escGround
			return escapeSeq{}, true
		default:
			if len(p.buf) < maxStringLen {
				p.buf = append(p.buf, b)
			}
		}
	case escStringEsc:
		if b == '\\' {
			p.state = escGround
			return escapeSeq{kind: p.kind, data: p.buf}, true
		}
		p.start()
		return p.feed(b)
	}
	return escapeSeq{}, false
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
