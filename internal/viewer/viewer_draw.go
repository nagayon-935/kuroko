package viewer

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nagayon-935/kuroko/internal/textwidth"
	"github.com/nagayon-935/kuroko/internal/tui"
)

// Keep both panes usable on narrow terminals; wide terminals retain the
// original minimum timeline width. Mouse hit testing uses the same layout.
func paneWidths(width int) (left, right int) {
	if width < 3 {
		return 0, max(0, width-1)
	}
	left = width * 35 / 100
	if width >= 80 {
		left = max(left, 30)
	}
	left = max(1, min(left, width-2))
	return left, width - left - 1
}

func (v *Viewer) draw() {
	v.width, v.height = tui.Size()

	// Left pane: 35% of width, min 30 chars
	leftWidth, rightWidth := paneWidths(v.width)
	bodyHeight := v.bodyHeight()
	if v.revealHighlight {
		v.revealHighlight = false
		v.scrollToLine(v.highlight-1, bodyHeight)
	}
	v.timelineScroll = tui.FollowSelection(v.selected, v.timelineScroll, bodyHeight)

	// Middle border is highlighted while the output pane is active
	border := "|"
	if v.activePane == PaneOutput {
		border = tui.Yellow("|")
	}
	tui.WriteFrame(os.Stdout, v.width, v.height, v.headerText(), v.footerText(), func(r int) string {
		return v.timelineCell(r, leftWidth) + border + v.outputCell(r, rightWidth)
	})
}

// headerText names the file and marks the active pane.
func (v *Viewer) headerText() string {
	paneStr := " PANE: [Timeline]  Output"
	if v.activePane == PaneOutput {
		paneStr = " PANE:  Timeline  [Output]"
	}
	return fmt.Sprintf(" kuroko log viewer  [ File: %s ]%s", tui.Plain(filepath.Base(v.logPath)), paneStr)
}

// timelineCell renders body row r of the timeline (command list) pane,
// exactly width columns wide.
func (v *Viewer) timelineCell(r, width int) string {
	timelineRow := r + v.timelineScroll
	if timelineRow >= len(v.filteredIdx) {
		return strings.Repeat(" ", width)
	}
	cmdIdx := v.filteredIdx[timelineRow]
	cmd := v.allCmds[cmdIdx]

	ts := ""
	if t, err := time.Parse(time.RFC3339, cmd.Timestamp); err == nil {
		ts = t.Format("15:04:05")
	}

	var text string
	if cmd.WholeSession {
		text = "[Session] Entire session"
	} else {
		text = fmt.Sprintf("[%s] %d. %s", ts, cmdIdx, tui.Plain(cmd.Command))
	}
	return tui.FormatListRow(text, width, timelineRow == v.selected)
}

// outputCell renders body row r of the output pane, exactly width columns
// wide, highlighting the search query on matching lines.
func (v *Viewer) outputCell(r, width int) string {
	lineIdx := r + v.outputScroll
	if lineIdx >= len(v.currentOutputLines) {
		return strings.Repeat(" ", width)
	}
	prefix := clipLineBytes(v.currentOutputLines[lineIdx], width)
	text := textwidth.Fit(tui.Plain(strings.ReplaceAll(string(prefix), "\r", "")), width)

	if idx, ok := slices.BinarySearch(v.matchLines, lineIdx); ok {
		text = highlightQuery(text, v.outputQuery, idx == v.activeMatch)
	}
	if lineIdx == v.highlight-1 {
		text = tui.Mark(text)
	}
	return text
}

// clipLineBytes returns the shortest prefix of line (on a rune boundary once
// CRs are removed) whose display width strictly exceeds width, or all of line
// if its total display width is at most width. Stopping once width is exceeded
// avoids converting multi-megabyte lines to string while keeping output
// identical to textwidth.Fit(tui.Plain(strings.ReplaceAll(string(line), "\r", "")), width).
func clipLineBytes(line []byte, width int) []byte {
	if width <= 0 {
		return nil
	}
	cols := 0
	for i := 0; i < len(line); {
		b := line[i]
		if b == '\r' {
			i++
			continue
		}
		var r rune
		var next int
		if b < utf8.RuneSelf {
			r, next = rune(b), i+1
		} else {
			r, next = decodeRuneSkippingCR(line, i)
		}
		var w int
		if r >= 0x20 && r < 0x7f {
			w = 1
		} else if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			w = 1
		} else {
			w = textwidth.Rune(r)
		}
		cols += w
		i = next
		if cols > width {
			return line[:i]
		}
	}
	return line
}

// decodeRuneSkippingCR decodes the next UTF-8 rune starting at line[i]
// (known to be >= utf8.RuneSelf) as if '\r' bytes were removed first,
// returning the rune and the byte offset immediately after its bytes.
func decodeRuneSkippingCR(line []byte, i int) (rune, int) {
	end := min(i+utf8.UTFMax, len(line))
	if bytes.IndexByte(line[i:end], '\r') < 0 {
		r, size := utf8.DecodeRune(line[i:])
		return r, i + size
	}
	var buf [utf8.UTFMax]byte
	var ends [utf8.UTFMax]int
	n := 0
	for j := i; j < len(line) && n < utf8.UTFMax; j++ {
		if line[j] == '\r' {
			continue
		}
		buf[n] = line[j]
		ends[n] = j + 1
		n++
	}
	r, size := utf8.DecodeRune(buf[:n])
	return r, ends[size-1]
}

// footerText shows key hints for the active pane, the search prompt while
// typing, or a transient status message.
func (v *Viewer) footerText() string {
	if v.statusMessage != "" {
		return " " + tui.Plain(v.statusMessage)
	}
	if v.inSearch {
		if v.searchMode == SearchCommands {
			return fmt.Sprintf(" Search commands (Enter to confirm): %s_", tui.Plain(v.prompt))
		}
		return fmt.Sprintf(" Find in output (Enter to confirm): %s_", tui.Plain(v.prompt))
	}
	if v.activePane == PaneTimeline {
		return " [e]: Export  [Tab]: Pane  [j/k]: Move  [/]: Search Cmd  [f]: Find  [q]: Quit"
	}
	if len(v.matchLines) > 0 {
		return fmt.Sprintf(" [e]: Export  [Tab]: Pane  [j/k/PgUpDown]: Scroll  [n/N]: %d/%d  [f]: Find  [q]: Quit", v.activeMatch+1, len(v.matchLines))
	}
	return " [e]: Export  [Tab]: Pane  [j/k/PgUpDown]: Scroll  [f]: Find  [q]: Quit"
}
