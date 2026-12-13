package logger

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func newTestSpillTerm(maxCols, chunkSize int, redaction bool) (*terminal, *bytes.Buffer) {
	var out bytes.Buffer
	t := newTerminal(&out, redaction, false)
	t.setSpillLimit(maxCols)
	t.spillChunkSize = chunkSize
	return t, &out
}

func TestStep1ReleaseOversizedScratchBuffers(t *testing.T) {
	t.Run("lineBuffer reset releases oversized cells and reuses small", func(t *testing.T) {
		var lb lineBuffer
		for range 100 {
			lb.put('a')
		}
		lb.reset()
		if lb.cells == nil || cap(lb.cells) == 0 {
			t.Fatalf("small cells should be reused, got cap=%d", cap(lb.cells))
		}

		for range maxRecycledLineCells + 100 {
			lb.put('a')
		}
		if cap(lb.cells) <= maxRecycledLineCells {
			t.Fatalf("expected cap > %d, got %d", maxRecycledLineCells, cap(lb.cells))
		}
		lb.reset()
		if lb.cells != nil {
			t.Fatalf("oversized cells should be released to nil, got cap=%d", cap(lb.cells))
		}
	})

	t.Run("promptTracker lineCommitted releases oversized buffers", func(t *testing.T) {
		var p promptTracker
		big := bytes.Repeat([]byte{'x'}, maxRecycledScratchCap+64)
		p.savedLine = append(p.savedLine, big...)
		p.rebuildBuf = append(p.rebuildBuf, big...)
		p.markedPrompt = append(p.markedPrompt, big...)
		p.marked = true

		p.lineCommitted()
		if p.savedLine != nil || p.rebuildBuf != nil || p.markedPrompt != nil || p.marked {
			t.Fatalf("expected oversized promptTracker buffers released: saved=%d rebuild=%d marked=%d flag=%v",
				cap(p.savedLine), cap(p.rebuildBuf), cap(p.markedPrompt), p.marked)
		}

		small := []byte("user@host:~$ ")
		p.savedLine = append(p.savedLine, small...)
		p.rebuildBuf = append(p.rebuildBuf, small...)
		p.markedPrompt = append(p.markedPrompt, small...)
		p.marked = true

		p.lineCommitted()
		if cap(p.savedLine) == 0 || cap(p.rebuildBuf) == 0 || cap(p.markedPrompt) == 0 || p.marked {
			t.Fatalf("expected small promptTracker buffers reused: saved=%d rebuild=%d marked=%d flag=%v",
				cap(p.savedLine), cap(p.rebuildBuf), cap(p.markedPrompt), p.marked)
		}
	})

	t.Run("terminal commitLine and finish release oversized lineScratch", func(t *testing.T) {
		var out bytes.Buffer
		term := newTerminal(&out, true, false)
		// Raise spill threshold above longLine so this test exercises the
		// buffered commitLine and finish scratch release paths directly.
		term.setSpillLimit(maxRecycledScratchCap + 1024)

		longLine := bytes.Repeat([]byte{'z'}, maxRecycledScratchCap+512)
		if err := term.feed(append(append([]byte(nil), longLine...), '\n')); err != nil {
			t.Fatalf("feed() error: %v", err)
		}
		if term.lineScratch != nil {
			t.Fatalf("commitLine did not release oversized lineScratch: cap=%d", cap(term.lineScratch))
		}

		if err := term.feed(longLine); err != nil {
			t.Fatalf("feed() unterminated error: %v", err)
		}
		if err := term.finish(); err != nil {
			t.Fatalf("finish() error: %v", err)
		}
		if term.lineScratch != nil {
			t.Fatalf("finish did not release oversized lineScratch: cap=%d", cap(term.lineScratch))
		}
	})
}

func TestSpillBoundaries(t *testing.T) {
	t.Run("plain long row", func(t *testing.T) {
		term, out := newTestSpillTerm(64, 32, false)
		row := strings.Repeat("abcdefgh", 20) // 160 cols
		if err := term.feed([]byte(row + "\n")); err != nil {
			t.Fatalf("feed() error: %v", err)
		}
		if term.spilled {
			t.Fatal("expected spilled=false after LF")
		}
		if err := term.finish(); err != nil {
			t.Fatalf("finish() error: %v", err)
		}
		if got, want := out.String(), row+"\n"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("CRLF end with no blank line", func(t *testing.T) {
		term, out := newTestSpillTerm(64, 32, false)
		row := strings.Repeat("x", 150)
		// Split CRLF across writes, including an ESC sequence between \r and \n.
		if err := term.feed([]byte(row + "\r")); err != nil {
			t.Fatalf("feed 1 error: %v", err)
		}
		if !term.spilled || !term.pendingCR {
			t.Fatalf("expected spilled=true pendingCR=true, got spilled=%v pendingCR=%v", term.spilled, term.pendingCR)
		}
		if err := term.feed([]byte("\x1b[0m\x01\nnext\n")); err != nil {
			t.Fatalf("feed 2 error: %v", err)
		}
		if err := term.finish(); err != nil {
			t.Fatalf("finish() error: %v", err)
		}
		want := row + "\nnext\n"
		if got := out.String(); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("CR plus overwrite inside spilled row starts new row", func(t *testing.T) {
		term, out := newTestSpillTerm(64, 32, false)
		row := strings.Repeat("A", 100)
		if err := term.feed([]byte(row + "\roverwrite\n")); err != nil {
			t.Fatalf("feed() error: %v", err)
		}
		if err := term.finish(); err != nil {
			t.Fatalf("finish() error: %v", err)
		}
		want := row + "\noverwrite\n"
		if got := out.String(); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("multibyte rune straddling threshold and chunk boundary", func(t *testing.T) {
		// 63 ASCII columns + wide 'あ' (2 cols, 3 bytes) crosses maxCols=64,
		// followed by wide runes split across writes and across spillChunkSize=16.
		term, out := newTestSpillTerm(64, 16, false)
		head := strings.Repeat("a", 63) + "あ"
		tail := strings.Repeat("日本a語", 10)
		full := head + tail

		raw := []byte(full + "\n")
		// Feed in awkward 2-byte slices so multi-byte UTF-8 runes are split across
		// feed calls at both the spill threshold and every spillChunkSize boundary.
		for off := 0; off < len(raw); off += 2 {
			end := min(off+2, len(raw))
			if err := term.feed(raw[off:end]); err != nil {
				t.Fatalf("feed(%d:%d) error: %v", off, end, err)
			}
		}
		if err := term.finish(); err != nil {
			t.Fatalf("finish() error: %v", err)
		}
		got := out.String()
		if !utf8.ValidString(got) {
			t.Fatalf("output contains invalid UTF-8: %q", got)
		}
		if strings.ContainsRune(got, utf8.RuneError) {
			t.Fatalf("output contains U+FFFD: %q", got)
		}
		if got != full+"\n" {
			t.Fatalf("got %q, want %q", got, full+"\n")
		}
	})

	t.Run("backspace CSI K 2J A and OSC 133 while spilled are no-ops", func(t *testing.T) {
		term, out := newTestSpillTerm(64, 32, false)
		prefix := strings.Repeat("p", 70)
		controls := "\b\b\x1b[K\x1b[2K\x1b[2J\x1b[3J\x1b[5A\x1b[2B\x1b[3C\x1b[4D\x1b[2P\x1b[1@\x1b[1X\x1b]133;A\x07\x1b]133;B\x07"
		suffix := "tail"
		if err := term.feed([]byte(prefix + controls + suffix + "\n")); err != nil {
			t.Fatalf("feed() error: %v", err)
		}
		if err := term.finish(); err != nil {
			t.Fatalf("finish() error: %v", err)
		}
		got := out.String()
		want := prefix + suffix + "\n"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		for _, b := range []byte(got) {
			if b < 0x20 && b != '\n' {
				t.Fatalf("control byte 0x%02x leaked into output", b)
			}
		}
	})

	t.Run("session end while spilled appends LF", func(t *testing.T) {
		term, out := newTestSpillTerm(64, 32, false)
		row := strings.Repeat("e", 130)
		if err := term.feed([]byte(row)); err != nil {
			t.Fatalf("feed() error: %v", err)
		}
		if !term.spilled {
			t.Fatal("expected spilled=true before finish")
		}
		if err := term.finish(); err != nil {
			t.Fatalf("finish() error: %v", err)
		}
		if term.spilled {
			t.Fatal("expected spilled=false after finish")
		}
		if got, want := out.String(), row+"\n"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("pending rows plus command prompt row that spills", func(t *testing.T) {
		term, out := newTestSpillTerm(64, 32, false)
		if err := term.feed([]byte("earlier row 1\nearlier row 2\n")); err != nil {
			t.Fatalf("feed pending rows error: %v", err)
		}
		if len(term.rows.rows) != 2 {
			t.Fatalf("expected 2 pending rows before spill, got %d", len(term.rows.rows))
		}
		cmdRow := "user@host:~$ echo " + strings.Repeat("x", 100)
		if err := term.feed([]byte(cmdRow + "\n")); err != nil {
			t.Fatalf("feed command row error: %v", err)
		}
		if err := term.finish(); err != nil {
			t.Fatalf("finish() error: %v", err)
		}
		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		if len(lines) != 4 {
			t.Fatalf("got %d lines (%q), want 4", len(lines), lines)
		}
		if lines[0] != "earlier row 1" || lines[1] != "earlier row 2" {
			t.Fatalf("earlier rows out of order: %q", lines[:2])
		}
		if !strings.HasPrefix(lines[2], "# kuroko:cmd:") {
			t.Fatalf("line[2] = %q, want # kuroko:cmd: prefix", lines[2])
		}
		if lines[3] != cmdRow {
			t.Fatalf("line[3] = %q, want %q", lines[3], cmdRow)
		}
	})

	t.Run("redaction enabled spills and redacts in phase 2", func(t *testing.T) {
		term, out := newTestSpillTerm(64, 32, true)
		row := strings.Repeat("a", 80) + " Bearer supersecret1234567890"
		if err := term.feed([]byte(row)); err != nil {
			t.Fatalf("feed() error: %v", err)
		}
		if !term.spilled {
			t.Fatal("expected spilled=true when redaction is enabled in Phase 2")
		}
		if err := term.feed([]byte("\n")); err != nil {
			t.Fatalf("feed LF error: %v", err)
		}
		if err := term.finish(); err != nil {
			t.Fatalf("finish() error: %v", err)
		}
		got := out.String()
		if strings.Contains(got, "supersecret1234567890") {
			t.Fatalf("secret leaked in redacted output: %q", got)
		}
		if !strings.Contains(got, "Bearer [TOKEN_REDACTED]") {
			t.Fatalf("expected Bearer redaction, got %q", got)
		}
	})
}

func TestSpillProgressBarNeverSpills(t *testing.T) {
	term, out := newTestSpillTerm(64, 32, false)

	var last string
	written := 0
	for i := 0; written < 1<<20; i++ {
		last = fmt.Sprintf("progress %d%%", i)
		chunk := []byte("\r" + last)
		if err := term.feed(chunk); err != nil {
			t.Fatalf("feed() error at iter %d: %v", i, err)
		}
		if term.spilled {
			t.Fatalf("progress bar unexpectedly spilled at iter %d", i)
		}
		written += len(chunk)
	}
	if err := term.feed([]byte("\n")); err != nil {
		t.Fatalf("feed LF error: %v", err)
	}
	if err := term.finish(); err != nil {
		t.Fatalf("finish() error: %v", err)
	}
	if got, want := out.String(), last+"\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func heapInuseBytes() uint64 {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapInuse
}

func TestSpillMemoryBounded(t *testing.T) {
	const (
		totalBytes = 64 << 20
		chunkSize  = 32 << 10
		maxGrowth  = 8 << 20
	)
	chunk := bytes.Repeat([]byte{'a'}, chunkSize)

	l, err := New(t.TempDir(), []string{"bash"}, false)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	defer func() {
		if err := l.Close(0); err != nil {
			t.Errorf("Close() error: %v", err)
		}
	}()

	base := heapInuseBytes()

	for written := 0; written < totalBytes; written += chunkSize {
		if _, err := l.Write(chunk); err != nil {
			t.Fatalf("Write() error: %v", err)
		}
	}
	during := heapInuseBytes()

	// End the 64 MiB row and write a short row after it.
	if _, err := l.Write([]byte("\nshort row\n")); err != nil {
		t.Fatalf("Write() tail error: %v", err)
	}
	after := heapInuseBytes()

	duringGrowth := int64(during) - int64(base)
	afterGrowth := int64(after) - int64(base)
	t.Logf("64 MiB newline-free HeapInuse: base=%.2f MiB, during=%.2f MiB (growth=%+.2f MiB), after=%.2f MiB (growth=%+.2f MiB); caps: cells=%d scratch=%d spillBuf=%d saved=%d rebuild=%d marked=%d",
		float64(base)/(1<<20),
		float64(during)/(1<<20),
		float64(duringGrowth)/(1<<20),
		float64(after)/(1<<20),
		float64(afterGrowth)/(1<<20),
		cap(l.term.line.cells),
		cap(l.term.lineScratch),
		cap(l.term.spillBuf),
		cap(l.term.prompts.savedLine),
		cap(l.term.prompts.rebuildBuf),
		cap(l.term.prompts.markedPrompt),
	)

	if cap(l.term.line.cells) > maxRecycledLineCells {
		t.Errorf("line.cells cap = %d after short row, want <= %d", cap(l.term.line.cells), maxRecycledLineCells)
	}
	if cap(l.term.lineScratch) > maxRecycledScratchCap {
		t.Errorf("lineScratch cap = %d after short row, want <= %d", cap(l.term.lineScratch), maxRecycledScratchCap)
	}
	if cap(l.term.spillBuf) != 0 {
		t.Errorf("spillBuf cap = %d after short row, want 0", cap(l.term.spillBuf))
	}
	if cap(l.term.prompts.savedLine) > maxRecycledScratchCap {
		t.Errorf("savedLine cap = %d after short row, want <= %d", cap(l.term.prompts.savedLine), maxRecycledScratchCap)
	}
	if cap(l.term.prompts.rebuildBuf) > maxRecycledScratchCap {
		t.Errorf("rebuildBuf cap = %d after short row, want <= %d", cap(l.term.prompts.rebuildBuf), maxRecycledScratchCap)
	}
	if cap(l.term.prompts.markedPrompt) > maxRecycledScratchCap {
		t.Errorf("markedPrompt cap = %d after short row, want <= %d", cap(l.term.prompts.markedPrompt), maxRecycledScratchCap)
	}

	runtime.KeepAlive(l)

	if duringGrowth >= maxGrowth {
		t.Errorf("during-row HeapInuse growth = %.2f MiB, want < 8 MiB", float64(duringGrowth)/(1<<20))
	}
	if afterGrowth >= maxGrowth {
		t.Errorf("after-row HeapInuse growth = %.2f MiB, want < 8 MiB", float64(afterGrowth)/(1<<20))
	}
}
