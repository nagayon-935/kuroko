package viewer

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/nagayon-935/kuroko/internal/tui"
)

func (s *LogSelector) loop() error {
	return tui.Run(s.draw, func(t *tui.Terminal, key []byte) (bool, error) {
		s.statusMessage = ""
		if m, ok := tui.ParseMouse(key); ok {
			return false, s.handleMouse(t, m)
		}
		if s.inSearch {
			return s.handleSearchKey(key), nil
		}
		if len(key) == 1 {
			return s.handleKey(t, key[0])
		}
		s.handleEscapeKey(key)
		return false, nil
	})
}

func (s *LogSelector) handleMouse(t *tui.Terminal, m tui.Mouse) error {
	next, open := tui.ListMouse(m, s.selected, s.bodyHeight(), s.listScroll, len(s.filtered))
	s.selected = next
	if open {
		return s.openSelected(t)
	}
	return nil
}

// handleSearchKey edits the filter prompt and reports whether the selector
// should quit.
func (s *LogSelector) handleSearchKey(key []byte) (quit bool) {
	query, res := tui.EditLine(s.searchQuery, key)
	switch res {
	case tui.EditSubmit:
		s.inSearch = false
	case tui.EditCancel:
		s.inSearch = false
		s.searchQuery = s.savedQuery
		s.updateFilter()
	case tui.EditInterrupt:
		return true
	case tui.EditChanged:
		s.searchQuery = query
		s.updateFilter()
	}
	return false
}

// handleKey applies a single-byte key in normal mode and reports whether
// the selector should quit.
func (s *LogSelector) handleKey(t *tui.Terminal, b byte) (quit bool, err error) {
	key := []byte{b}
	if tui.IsQuitKey(key) {
		return true, nil
	}
	if s.navigate(key) {
		return false, nil
	}
	switch b {
	case 's': // Toggle sort order
		s.toggleSort()
	case '/': // Filter mode
		s.savedQuery = s.searchQuery
		s.inSearch = true
		s.searchQuery = ""
		s.updateFilter()
	case tui.KeyCR, tui.KeyLF: // View log
		return false, s.openSelected(t)
	}
	return false, nil
}

// handleEscapeKey applies arrow, Home/End, and PageUp/PageDown keys.
func (s *LogSelector) handleEscapeKey(key []byte) {
	s.navigate(key)
}

// navigate moves the selection for a vertical navigation key and reports
// whether key was one.
func (s *LogSelector) navigate(key []byte) bool {
	next, ok := tui.ListNavigation(key, s.selected, len(s.filtered), s.bodyHeight())
	if ok {
		s.selected = next
	}
	return ok
}

// openSelected runs the log viewer for the selected entry, handing it the
// terminal and taking it back afterwards. Viewer and rescan failures are
// reported in the footer; only failing to reclaim the terminal is fatal.
func (s *LogSelector) openSelected(t *tui.Terminal) error {
	if s.selected < 0 || s.selected >= len(s.filtered) {
		return nil
	}
	fullPath := filepath.Join(s.logDir, s.filtered[s.selected].name)

	// The sub-viewer sets up raw mode itself.
	viewErr, resumeErr := t.RunNested(func() error { return Run(fullPath) })
	if resumeErr != nil {
		return resumeErr
	}

	var problems []string
	if viewErr != nil {
		problems = append(problems, fmt.Sprintf("viewer error: %v", viewErr))
	}
	// Re-scan in case logs changed
	if serr := s.scanLogs(); serr != nil {
		problems = append(problems, fmt.Sprintf("rescan error: %v", serr))
	}
	s.statusMessage = strings.Join(problems, "; ")
	s.updateFilter()
	return nil
}
