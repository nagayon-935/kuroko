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
	switch m.Button {
	case tui.MouseWheelUp:
		s.moveSelection(-1)
	case tui.MouseWheelDown:
		s.moveSelection(1)
	case tui.MouseLeft:
		if m.Release {
			return nil
		}
		if idx := tui.BodyClickIndex(m.Y, s.listScroll, len(s.filtered)); idx >= 0 {
			if idx == s.selected {
				return s.openSelected(t)
			}
			s.selected = idx
		}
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
	if nav, ok := tui.ParseNav(key); ok {
		s.selected = tui.StepIndex(s.selected, len(s.filtered), s.bodyHeight(), nav)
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
	if nav, ok := tui.ParseNav(key); ok {
		s.selected = tui.StepIndex(s.selected, len(s.filtered), s.bodyHeight(), nav)
	}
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
	t.Suspend()
	viewErr := Run(fullPath)
	if err := t.Resume(); err != nil {
		return err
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
