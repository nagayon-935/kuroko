package viewer

import "github.com/nagayon-935/kuroko/internal/tui"

func (v *Viewer) loop() error {
	return tui.Run(v.draw, func(_ *tui.Terminal, key []byte) (bool, error) {
		v.statusMessage = ""
		if m, ok := tui.ParseMouse(key); ok {
			v.handleMouse(m)
			return false, nil
		}
		if v.inSearch {
			return v.handleSearchKey(key), nil
		}
		if len(key) == 1 {
			return v.handleKey(key[0]), nil
		}
		v.handleEscapeKey(key)
		return false, nil
	})
}

func (v *Viewer) handleMouse(m tui.Mouse) {
	leftWidth, _ := paneWidths(v.width)
	inTimeline := m.X <= leftWidth
	inOutput := m.X > leftWidth+1

	switch m.Button {
	case tui.MouseWheelUp:
		if inTimeline {
			v.moveTimeline(-1)
		} else if inOutput {
			v.scrollOutput(-3)
		}
	case tui.MouseWheelDown:
		if inTimeline {
			v.moveTimeline(1)
		} else if inOutput {
			v.scrollOutput(3)
		}
	case tui.MouseLeft:
		if m.Release {
			return
		}
		if inTimeline {
			v.activePane = PaneTimeline
			if idx := tui.BodyClickIndex(m.Y, v.bodyHeight(), v.timelineScroll, len(v.filteredIdx)); idx >= 0 {
				v.selected = idx
				v.updateOutput()
			}
		} else if inOutput {
			v.activePane = PaneOutput
		}
	}
}

// handleSearchKey edits the search prompt and reports whether the viewer
// should quit.
func (v *Viewer) handleSearchKey(key []byte) (quit bool) {
	query, res := tui.EditLine(v.prompt, key)
	switch res {
	case tui.EditSubmit:
		v.inSearch = false
		if v.searchMode == SearchOutput {
			v.outputQuery = v.prompt
			v.updateMatches()
			if len(v.matchLines) > 0 {
				v.scrollToLine(v.matchLines[v.activeMatch], v.bodyHeight())
			}
		}
	case tui.EditCancel:
		v.inSearch = false
		if v.searchMode == SearchCommands {
			v.cmdFilter = v.savedQuery
			v.updateFilter()
			v.updateOutput()
		} else {
			v.outputQuery = v.savedQuery
			v.updateMatches()
		}
	case tui.EditInterrupt:
		return true
	case tui.EditChanged:
		v.prompt = query
		v.onSearchQueryChanged()
	}
	return false
}

// handleKey applies a single-byte key in normal mode and reports whether
// the viewer should quit.
func (v *Viewer) handleKey(b byte) (quit bool) {
	key := []byte{b}
	if tui.IsQuitKey(key) {
		return true
	}
	if nav, ok := tui.ParseNav(key); ok {
		v.applyNav(nav)
		return false
	}
	switch b {
	case 'e': // Export the selected command or entire session
		v.exportSelection()
	case tui.KeyTab:
		if v.activePane == PaneTimeline {
			v.activePane = PaneOutput
		} else {
			v.activePane = PaneTimeline
		}
	case 'h':
		v.activePane = PaneTimeline
	case 'l':
		v.activePane = PaneOutput
	case '/': // Search Commands mode
		v.startSearch(SearchCommands)
	case 'f': // Search Output mode
		v.startSearch(SearchOutput)
	case 'n': // Next output search match
		v.stepMatch(1)
	case 'N': // Previous output search match
		v.stepMatch(-1)
	}
	return false
}

// handleEscapeKey applies arrow keys (Esc [ A..D), Home/End, and PageUp/PageDown.
func (v *Viewer) handleEscapeKey(key []byte) {
	if nav, ok := tui.ParseNav(key); ok {
		v.applyNav(nav)
		return
	}
	if c, ok := tui.CSIKey(key); ok {
		switch c {
		case 'C': // Right arrow
			v.activePane = PaneOutput
		case 'D': // Left arrow
			v.activePane = PaneTimeline
		}
	}
}

func (v *Viewer) applyNav(nav tui.Nav) {
	if v.activePane == PaneOutput {
		bodyHeight := v.bodyHeight()
		maxScroll := max(0, len(v.currentOutputLines)-bodyHeight)
		switch nav {
		case tui.NavUp:
			v.scrollOutput(-3)
		case tui.NavDown:
			v.scrollOutput(3)
		default:
			v.outputScroll = tui.StepIndex(v.outputScroll, maxScroll+1, bodyHeight, nav)
		}
		return
	}
	if len(v.filteredIdx) == 0 {
		return
	}
	next := tui.StepIndex(v.selected, len(v.filteredIdx), v.bodyHeight(), nav)
	if next != v.selected {
		v.selected = next
		v.updateOutput()
	}
}

func (v *Viewer) startSearch(mode SearchMode) {
	if mode == SearchCommands {
		v.savedQuery = v.cmdFilter
		v.cmdFilter = ""
	} else {
		v.savedQuery = v.outputQuery
	}
	v.inSearch = true
	v.searchMode = mode
	v.prompt = ""
	if mode == SearchCommands {
		v.updateFilter()
		v.updateOutput()
	}
}

// stepMatch moves to the next (dir=+1) or previous (dir=-1) output search
// match, wrapping around.
func (v *Viewer) stepMatch(dir int) {
	if len(v.matchLines) == 0 || v.activeMatch == -1 {
		return
	}
	n := len(v.matchLines)
	v.activeMatch = (v.activeMatch + dir + n) % n
	v.scrollToLine(v.matchLines[v.activeMatch], v.bodyHeight())
}
