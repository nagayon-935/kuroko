package tui

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/nagayon-935/kuroko/internal/textwidth"
)

const (
	// ChromeHeight is the number of terminal rows consumed by the header, the
	// blank spacer line, and the footer, leaving the remainder for the body.
	ChromeHeight = 3

	// Home moves the cursor to the top-left corner without clearing, so
	// frames are redrawn in place without flicker.
	Home = "\x1b[H"
	// ClearEOL erases from the cursor to the end of the line.
	ClearEOL = "\x1b[K"

	reset = "\x1b[0m"
)

// Plain replaces terminal control characters and Unicode format characters
// (such as bidirectional overrides) with spaces so untrusted config values,
// filenames, and log content cannot emit escape sequences or spoof layout.
func Plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
}

// Inverse renders s as black-on-white, the style used for header and
// footer bars and the selected row.
func Inverse(s string) string {
	return "\x1b[30;47m" + s + reset
}

// markStyle is bold on a blue background: a background (unlike reverse
// video) is overridden cleanly by nested highlights such as search matches.
const markStyle = "\x1b[1;37;44m"

// Mark renders s as a marked line. Style resets inside s (for example from
// search-match highlights) are followed by the mark style again, so the mark
// continues around nested highlights.
func Mark(s string) string {
	return markStyle + strings.ReplaceAll(s, reset, reset+markStyle) + reset
}

// Yellow renders s in yellow.
func Yellow(s string) string {
	return "\x1b[33m" + s + reset
}

// MoveToRow moves the cursor to column 1 of the given 1-based row.
func MoveToRow(row int) string {
	return fmt.Sprintf("\x1b[%d;1H", row)
}

// FollowSelection returns the scroll offset that keeps selected within the
// visible window [scroll, scroll+bodyHeight), moving it the minimum amount
// necessary, so lists auto-scroll to the current selection every frame.
func FollowSelection(selected, scroll, bodyHeight int) int {
	if bodyHeight <= 0 {
		return scroll
	}
	if selected < scroll {
		return selected
	}
	if selected >= scroll+bodyHeight {
		return selected - bodyHeight + 1
	}
	return scroll
}

// BodyHeight returns the number of body rows available in a terminal of height
// rows after reserving ChromeHeight rows for the header, spacer, and footer.
func BodyHeight(height int) int {
	return max(1, height-ChromeHeight)
}

// WriteFrame renders a full-screen frame (inverse header, blank spacer, body
// rows from row(r), and inverse footer at the bottom row) in a single write to w.
func WriteFrame(w io.Writer, width, height int, header, footer string, row func(r int) string) {
	var out bytes.Buffer
	out.WriteString(Home)
	out.WriteString(Inverse(textwidth.Fit(header, width)) + ClearEOL + "\r\n")
	out.WriteString(ClearEOL + "\r\n")
	body := BodyHeight(height)
	for r := 0; r < body; r++ {
		out.WriteString(row(r) + ClearEOL + "\r\n")
	}
	out.WriteString(MoveToRow(height))
	out.WriteString(Inverse(textwidth.Fit(footer, width)) + ClearEOL)
	_, _ = w.Write(out.Bytes())
}

// FormatListRow formats a list row with a "> " or "  " prefix fitted to width
// display columns, highlighting it in inverse video when selected.
func FormatListRow(text string, width int, selected bool) string {
	prefix := "  "
	if selected {
		prefix = "> "
	}
	line := textwidth.Fit(prefix+text, width)
	if selected {
		line = Inverse(line)
	}
	return line
}

// BodyClickIndex converts a 1-based mouse Y coordinate inside a framed view
// (with ChromeHeight header/spacer offset and bodyHeight visible body rows)
// into a list index, or -1 if outside.
func BodyClickIndex(mouseY, bodyHeight, scroll, count int) int {
	r := mouseY - ChromeHeight
	if r < 0 || r >= bodyHeight {
		return -1
	}
	return ClickRowToIndex(r, scroll, count)
}

// ClickRowToIndex converts a mouse click's on-screen row r (already
// adjusted for the header) into an index into the current, possibly
// scrolled, list. Returns -1 if the click landed outside the populated
// rows.
func ClickRowToIndex(r, scroll, count int) int {
	if r < 0 {
		return -1
	}
	idx := r + scroll
	if idx < 0 || idx >= count {
		return -1
	}
	return idx
}
