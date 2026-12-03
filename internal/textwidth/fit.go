package textwidth

import (
	"strings"
	"unicode/utf8"
)

// truncate returns s truncated to at most width terminal columns along with
// the display width of the returned string, in a single pass over s.
func truncate(s string, width int) (out string, cols int) {
	if width <= 0 {
		return "", 0
	}
	budget := width
	if width > 3 {
		budget = width - 3
	}
	col := 0
	cutIdx := 0
	cutCols := 0
	for i := 0; i < len(s); {
		var r rune
		var size int
		if s[i] < utf8.RuneSelf {
			r, size = rune(s[i]), 1
		} else {
			r, size = utf8.DecodeRuneInString(s[i:])
		}
		w := Rune(r)
		if col+w > width {
			if width <= 3 {
				return s[:cutIdx], cutCols
			}
			return s[:cutIdx] + "...", cutCols + 3
		}
		col += w
		if col <= budget {
			cutIdx = i + size
			cutCols = col
		}
		i += size
	}
	return s, col
}

// Truncate truncates s to at most width terminal columns, appending "..."
// when truncated. Width is measured with String rather than rune count,
// since East Asian Wide/Fullwidth characters (e.g. Japanese hostnames or
// device output) occupy two columns each; truncating by rune count alone
// drifts a pane's right border out of alignment. Truncation always stops on
// a rune boundary, so the result is valid UTF-8.
func Truncate(s string, width int) string {
	out, _ := truncate(s, width)
	return out
}

// Fit truncates or right-pads s with spaces so its terminal display width
// matches width columns.
func Fit(s string, width int) string {
	out, cols := truncate(s, width)
	if cols < width {
		return out + strings.Repeat(" ", width-cols)
	}
	return out
}
