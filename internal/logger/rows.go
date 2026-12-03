package logger

import "io"

// maxPendingRows bounds the in-memory window of committed-but-not-yet-flushed
// rows (see rowWindow). Ink-style CLIs (Claude Code, Codex, Google's
// Antigravity CLI, …) redraw a live region — a spinner, a bordered box, a
// streaming panel — by moving the cursor up N lines and reprinting, without
// ever entering the alternate screen (so vim/less-style suppression doesn't
// apply). A generous window comfortably covers any realistic live-redraw
// region while bounding memory for pathological input. It applies until the
// terminal height is known (see rowWindow.setLimit), and caps it after.
const maxPendingRows = 500

// pendingRow is one committed terminal row buffered in memory, not yet
// written to disk, so that a subsequent cursor-up + reprint can overwrite it
// in place instead of the redraw being permanently duplicated as new lines.
type pendingRow struct {
	meta []byte // optional "# kuroko:cmd:...\n" metadata line preceding text; nil if none
	text []byte // the row's rendered content, without trailing newline
}

// maxRecycledRowCap bounds the byte capacity of a row buffer kept for reuse,
// so a single unusually long line never pins large memory for the rest of a
// session.
const maxRecycledRowCap = 4096

// rowWindow holds the most recently committed rows in memory, where cursor
// movement can still rewrite them, and writes rows to out once they scroll
// out of reach.
//
// Rows held here are not yet in the log file, so a crash (SIGKILL, OOM, power
// loss) loses them. The window is therefore no larger than needed: cursor-up
// cannot move above the top of the screen, so once the terminal height is
// known only that many rows stay in memory.
type rowWindow struct {
	out    io.Writer
	limit  int // terminal height in rows; 0 until known
	rows   []pendingRow
	free   []pendingRow // recycled row buffers for zero-alloc steady state
	cursor int          // index into rows the next commit lands on; == len(rows) means "new row"
}

// capacity returns how many committed rows the window may hold.
func (w *rowWindow) capacity() int {
	if w.limit > 0 {
		return min(w.limit, maxPendingRows)
	}
	return maxPendingRows
}

// setLimit sizes the window to a terminal of the given height and writes out
// any rows that no longer fit. A row that has scrolled off the top of the
// screen can no longer be reached by cursor movement, so keeping it in
// memory would only put it at risk.
func (w *rowWindow) setLimit(rows int) error {
	if rows <= 0 {
		return nil
	}
	w.limit = rows
	return w.trim()
}

func (w *rowWindow) recycle(row pendingRow) {
	if cap(row.text) <= maxRecycledRowCap && len(w.free) < maxPendingRows {
		row.meta = row.meta[:0]
		row.text = row.text[:0]
		w.free = append(w.free, row)
	}
}

// trim writes out the oldest rows until the window is within capacity.
func (w *rowWindow) trim() error {
	capLimit := w.capacity()
	for len(w.rows) > capLimit {
		evicted := w.rows[0]
		if err := w.write(evicted); err != nil {
			return err
		}
		w.recycle(evicted)
		copy(w.rows, w.rows[1:])
		w.rows[len(w.rows)-1] = pendingRow{}
		w.rows = w.rows[:len(w.rows)-1]
		w.cursor = max(w.cursor-1, 0)
	}
	return nil
}

// commit places row at the current cursor position within the window: if
// the cursor was moved up via CSI A (cursor points at an already-buffered
// row), it overwrites that row in place — the redraw simply replaces the
// stale frame instead of duplicating it — otherwise it appends a new row.
// Rows that scroll off the top of the window (beyond its capacity) are
// written out in order, since a redraw can no longer reach them.
func (w *rowWindow) commit(row pendingRow) error {
	return w.commitBytes(row.meta, row.text)
}

// commitBytes copies meta and text into a pooled pendingRow at the cursor.
func (w *rowWindow) commitBytes(meta, text []byte) error {
	if w.cursor < len(w.rows) {
		dst := &w.rows[w.cursor]
		if len(meta) > 0 {
			dst.meta = append(dst.meta[:0], meta...)
		} else {
			dst.meta = dst.meta[:0]
		}
		dst.text = append(dst.text[:0], text...)
	} else {
		var row pendingRow
		if n := len(w.free); n > 0 {
			row = w.free[n-1]
			w.free[n-1] = pendingRow{}
			w.free = w.free[:n-1]
		}
		if len(meta) > 0 {
			row.meta = append(row.meta[:0], meta...)
		} else {
			row.meta = row.meta[:0]
		}
		row.text = append(row.text[:0], text...)
		w.rows = append(w.rows, row)
	}
	w.cursor++
	return w.trim()
}

// up moves the cursor up n rows (CSI A) so the next commit overwrites a
// previously committed, still-pending row (Ink-style redraw) instead of
// appending a duplicate line.
func (w *rowWindow) up(n int) { w.cursor = max(w.cursor-n, 0) }

// down moves the cursor down n rows (CSI B), at most to the row after the
// last pending one.
func (w *rowWindow) down(n int) { w.cursor = min(w.cursor+n, len(w.rows)) }

// eraseBelow drops the pending rows from the cursor down (CSI J / 0J),
// which a redraw is about to overwrite.
func (w *rowWindow) eraseBelow() {
	if w.cursor < len(w.rows) {
		for i := w.cursor; i < len(w.rows); i++ {
			w.recycle(w.rows[i])
			w.rows[i] = pendingRow{}
		}
		w.rows = w.rows[:w.cursor]
	}
}

// eraseAll handles a screen or scrollback clear (CSI 2J / 3J). The rows are
// gone from the screen, so no redraw can rewrite them any more: they are
// written out, not dropped. Dropping them would lose up to a screenful of
// the session every time the user runs clear or presses Ctrl+L.
func (w *rowWindow) eraseAll() error { return w.flush() }

// flushAbove writes out the rows above the cursor when the cursor sits on a
// new row (no redraw in progress). It runs when the prompt returns or a
// command line is committed: the previous command has finished, so its
// output is written to disk and an in-progress session can be exported up to
// that command. While the cursor is
// inside a redraw region nothing is written, so the region can still collapse.
func (w *rowWindow) flushAbove() error {
	if w.cursor != len(w.rows) {
		return nil
	}
	return w.flush()
}

// flush writes every remaining pending row in order, e.g. once the session
// ends and no further redraw can occur.
func (w *rowWindow) flush() error {
	for i, row := range w.rows {
		if err := w.write(row); err != nil {
			return err
		}
		w.recycle(row)
		w.rows[i] = pendingRow{}
	}
	w.rows = w.rows[:0]
	w.cursor = 0
	return nil
}

var newline = []byte{'\n'}

// write outputs one row (and its optional metadata line).
func (w *rowWindow) write(row pendingRow) error {
	if len(row.meta) > 0 {
		if _, err := w.out.Write(row.meta); err != nil {
			return err
		}
	}
	if _, err := w.out.Write(row.text); err != nil {
		return err
	}
	_, err := w.out.Write(newline)
	return err
}
