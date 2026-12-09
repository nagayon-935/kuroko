package viewer

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nagayon-935/kuroko/internal/textwidth"
	"github.com/nagayon-935/kuroko/internal/tui"
)

func (s *LogSelector) draw() {
	s.width, s.height = tui.Size()
	s.listScroll = tui.FollowSelection(s.selected, s.listScroll, s.bodyHeight())
	header := fmt.Sprintf(" kuroko logs selector  [ Dir: %s ]", tui.Plain(s.logDir))
	tui.WriteFrame(os.Stdout, s.width, s.height, header, s.footerText(), s.rowText)
}

// rowText renders body row r of the log list, exactly s.width columns wide.
// The first row of an empty list explains why it is empty.
func (s *LogSelector) rowText(r int) string {
	listRow := r + s.listScroll
	if listRow >= len(s.filtered) {
		if r == 0 && len(s.filtered) == 0 {
			line := "No saved logs. Record a session with: kuroko <command>"
			if len(s.items) > 0 {
				line = "No matching logs. Press / then Enter to clear the filter."
			}
			return textwidth.Fit(line, s.width)
		}
		return strings.Repeat(" ", s.width)
	}

	item := s.filtered[listRow]
	ts := item.started().Format("2006-01-02 15:04:05")
	stamp := "[" + ts + "]"
	if item.summary.Case != "" {
		stamp += " [" + textwidth.Truncate(tui.Plain(item.summary.Case), s.width/3) + "]"
	}
	sizeStr := formatSize(item.size)
	name := tui.Plain(item.name)

	var text string
	switch {
	case item.summary.Command != "":
		duration := "--"
		if !item.summary.Started.IsZero() && !item.summary.Ended.IsZero() {
			duration = item.summary.Duration().Round(time.Second).String()
		}
		text = fmt.Sprintf("%s %-8s %-7s %s  (%s) %s", stamp, item.status(), duration, tui.Plain(item.summary.Target), sizeStr, name)
	case item.readError:
		text = fmt.Sprintf("%s unreadable (%s) %s", stamp, sizeStr, name)
	default:
		text = fmt.Sprintf("%s (%-8s) %s", stamp, sizeStr, name)
	}
	return tui.FormatListRow(text, s.width, listRow == s.selected)
}

// footerText shows key hints, the filter prompt while typing, or a
// transient status message.
func (s *LogSelector) footerText() string {
	if s.statusMessage != "" {
		return " " + tui.Plain(s.statusMessage)
	}
	if s.inSearch {
		return fmt.Sprintf(" Filter logs (Enter to confirm): %s_", tui.Plain(s.searchQuery))
	}
	sortLabel := "new→old"
	if !s.sortDesc {
		sortLabel = "old→new"
	}
	return fmt.Sprintf(" [j/k/Arrows]: Navigate  [Enter]: View  [s]: Sort: %s  [/]: Filter  [q]: Quit", sortLabel)
}
