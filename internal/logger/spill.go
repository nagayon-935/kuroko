package logger

import (
	"time"
	"unicode/utf8"

	"github.com/nagayon-935/kuroko/internal/logstore"
)

const (
	// maxRecycledScratchCap bounds the byte capacity of reusable per-row scratch
	// slices kept across rows. The threshold (256 KiB) is intentionally large:
	// the goal is to avoid pinning megabytes of heap after an outlier row, not
	// to trim and reallocate buffers on every moderately long row.
	maxRecycledScratchCap = 1 << 18

	// maxBufferedCols is the default display-column threshold at which a row
	// transitions from Buffered mode (lineBuffer) to Spilled mode (streaming
	// directly to rows.out in bounded chunks).
	maxBufferedCols = 64 << 10

	// streamChunkSize is the default flush threshold for the spill write buffer.
	streamChunkSize = 64 << 10
)

func (t *terminal) releaseScratch() {
	if cap(t.lineScratch) > maxRecycledScratchCap {
		t.lineScratch = nil
	}
}

func (t *terminal) colLimit() int {
	if t.maxCols > 0 {
		return t.maxCols
	}
	return maxBufferedCols
}

// setSpillLimit sets the spill threshold in display columns (0 means
// maxBufferedCols) and updates the precomputed spillAt limit checked on the
// hot path.
func (t *terminal) setSpillLimit(cols int) {
	t.maxCols = cols
	t.spillAt = t.colLimit()
}

func (t *terminal) chunkSize() int {
	if t.spillChunkSize > 0 {
		return t.spillChunkSize
	}
	return streamChunkSize
}

func (t *terminal) ensureStreamRedactor() *lineStreamRedactor {
	if t.streamRedactor == nil {
		t.streamRedactor = newLineStreamRedactor(t.redactor)
	}
	return t.streamRedactor
}

// feedSpilled processes bytes while the current row is in Spilled mode,
// returning the number of bytes consumed before either reaching the end of
// data or returning to Buffered mode (on LF, or on CR followed by a printable
// byte).
func (t *terminal) feedSpilled(data []byte) (int, error) {
	for i := 0; i < len(data); i++ {
		b := data[i]
		if t.esc.active() {
			t.esc.feed(b)
			continue
		}
		if b == 0x1b {
			if t.runeLen > 0 {
				if err := t.flushRuneBuf(); err != nil {
					return 0, err
				}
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
			}
			if err := t.finishSpill(); err != nil {
				return 0, err
			}
			return i + 1, nil
		case '\r':
			if t.runeLen > 0 {
				if err := t.flushRuneBuf(); err != nil {
					return 0, err
				}
			}
			t.pendingCR = true
		case '\b':
			if t.runeLen > 0 {
				if err := t.flushRuneBuf(); err != nil {
					return 0, err
				}
			}
		default:
			if b < 0x20 {
				if t.runeLen > 0 {
					if err := t.flushRuneBuf(); err != nil {
						return 0, err
					}
				}
				continue // discard other non-printable control bytes
			}
			if t.pendingCR {
				if err := t.finishSpill(); err != nil {
					return 0, err
				}
				return i, nil
			}
			if b < utf8.RuneSelf && t.runeLen == 0 {
				// Fast path: scan a contiguous run of printable ASCII while
				// spilled so multi-megabyte lines copy in bulk.
				start := i
				for i+1 < len(data) && data[i+1] >= 0x20 && data[i+1] < utf8.RuneSelf {
					i++
				}
				if err := t.writeSpillASCII(data[start : i+1]); err != nil {
					return 0, err
				}
				continue
			}
			t.runeBuf[t.runeLen] = b
			t.runeLen++
			for t.runeLen > 0 && utf8.FullRune(t.runeBuf[:t.runeLen]) {
				r, size := utf8.DecodeRune(t.runeBuf[:t.runeLen])
				t.runeLen = copy(t.runeBuf[:], t.runeBuf[size:t.runeLen])
				if err := t.writeSpillRune(r); err != nil {
					return 0, err
				}
			}
		}
	}
	return len(data), nil
}

// drainSpillRuneBuf writes any complete runes remaining in runeBuf immediately
// after a multi-byte sequence transitioned the row into Spilled mode.
func (t *terminal) drainSpillRuneBuf() error {
	for t.runeLen > 0 && utf8.FullRune(t.runeBuf[:t.runeLen]) {
		r, size := utf8.DecodeRune(t.runeBuf[:t.runeLen])
		t.runeLen = copy(t.runeBuf[:], t.runeBuf[size:t.runeLen])
		if err := t.writeSpillRune(r); err != nil {
			return err
		}
	}
	return nil
}

// beginSpill transitions the current row from Buffered mode to Spilled mode:
// earlier pending rows are flushed first, the buffered head of this row is
// classified for command metadata and written out, and the row buffers are
// reset so subsequent bytes stream directly in bounded chunks.
func (t *terminal) beginSpill() error {
	if err := t.rows.flush(); err != nil {
		return err
	}

	raw := t.line.textInto(t.lineScratch[:0])
	t.lineScratch = raw
	out, hasCommand := t.prompts.classify(raw)

	if hasCommand {
		meta := logstore.AppendCommandMeta(t.metaScratch[:0], time.Now())
		t.metaScratch = meta
		if _, err := t.rows.out.Write(meta); err != nil {
			t.releaseScratch()
			return err
		}
	}

	if t.redactor != nil {
		sr := t.ensureStreamRedactor()
		sr.beginRow()
		if len(out) > 0 {
			if err := sr.write(t.rows.out, out); err != nil {
				sr.resetForNewRow()
				t.releaseScratch()
				return err
			}
		}
	} else if len(out) > 0 {
		if _, err := t.rows.out.Write(out); err != nil {
			t.releaseScratch()
			return err
		}
	}

	t.line.reset()
	t.prompts.lineCommitted()
	t.releaseScratch()
	t.spilled = true
	return nil
}

func (t *terminal) ensureSpillBuf() {
	if t.spillBuf == nil {
		// Reserve UTFMax extra bytes so appending a multi-byte rune near the
		// chunk boundary never reallocates the backing array.
		t.spillBuf = make([]byte, 0, t.chunkSize()+utf8.UTFMax)
	}
}

func (t *terminal) writeSpillRune(r rune) error {
	t.ensureSpillBuf()
	t.spillBuf = utf8.AppendRune(t.spillBuf, r)
	if len(t.spillBuf) >= t.chunkSize() {
		return t.flushSpillBuf()
	}
	return nil
}

func (t *terminal) writeSpillASCII(p []byte) error {
	limit := t.chunkSize()
	for len(p) > 0 {
		t.ensureSpillBuf()
		space := limit - len(t.spillBuf)
		if space <= 0 {
			if err := t.flushSpillBuf(); err != nil {
				return err
			}
			space = limit
		}
		n := min(len(p), space)
		t.spillBuf = append(t.spillBuf, p[:n]...)
		p = p[n:]
		if len(t.spillBuf) >= limit {
			if err := t.flushSpillBuf(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *terminal) flushSpillBuf() error {
	if len(t.spillBuf) == 0 {
		return nil
	}
	var err error
	if t.redactor != nil {
		err = t.streamRedactor.write(t.rows.out, t.spillBuf)
	} else {
		_, err = t.rows.out.Write(t.spillBuf)
	}
	t.spillBuf = t.spillBuf[:0]
	return err
}

// finishSpill completes the current spilled row by flushing any remaining
// bytes, writing the terminating LF, clearing spill state, and releasing
// oversized buffers.
func (t *terminal) finishSpill() error {
	err := t.flushSpillBuf()
	if t.redactor != nil {
		if err == nil {
			err = t.streamRedactor.end(t.rows.out)
		} else {
			t.streamRedactor.resetForNewRow()
		}
	}
	if err == nil {
		_, err = t.rows.out.Write(newline)
	}
	t.pendingCR = false
	t.spilled = false
	t.spillBuf = nil
	t.releaseScratch()
	return err
}
