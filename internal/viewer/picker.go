package viewer

import (
	"fmt"
	"os"
	"strings"

	"github.com/nagayon-935/kuroko/internal/logsearch"
	"github.com/nagayon-935/kuroko/internal/tui"
)

// matchPicker is a full-screen list of grep matches. Enter opens the viewer
// on the selected match and returns here when the viewer quits.
type matchPicker struct {
	matches  []logsearch.Match
	capped   bool
	selected int
	scroll   int
	width    int
	height   int
	// statusMessage is shown in the footer until the next key press.
	statusMessage string
}

// pickerAction is what the loop must do after a key was handled.
type pickerAction int

const (
	pickerNone pickerAction = iota
	pickerOpen
	pickerQuit
)

// RunPicker lets the user choose among matches and open them in the viewer.
// capped says the list was cut short, which the footer notes.
func RunPicker(matches []logsearch.Match, capped bool) error {
	if len(matches) == 0 {
		return nil
	}
	return (&matchPicker{matches: matches, capped: capped}).loop()
}

func (p *matchPicker) loop() error {
	return tui.Run(p.draw, func(t *tui.Terminal, key []byte) (bool, error) {
		p.statusMessage = ""
		switch p.handleInput(key) {
		case pickerQuit:
			return true, nil
		case pickerOpen:
			return false, p.openSelected(t)
		default:
			return false, nil
		}
	})
}

// handleInput applies a raw key read (single key, escape sequence or mouse
// report) to the picker state.
func (p *matchPicker) handleInput(key []byte) pickerAction {
	if m, ok := tui.ParseMouse(key); ok {
		return p.handleMouse(m)
	}
	if tui.IsQuitKey(key) {
		return pickerQuit
	}
	if next, ok := tui.ListNavigation(key, p.selected, len(p.matches), p.bodyHeight()); ok {
		p.selected = next
		return pickerNone
	}
	if len(key) == 1 && (key[0] == tui.KeyCR || key[0] == tui.KeyLF) {
		return pickerOpen
	}
	return pickerNone
}

func (p *matchPicker) handleMouse(m tui.Mouse) pickerAction {
	next, open := tui.ListMouse(m, p.selected, p.bodyHeight(), p.scroll, len(p.matches))
	p.selected = next
	if open {
		return pickerOpen
	}
	return pickerNone
}

func (p *matchPicker) bodyHeight() int {
	return tui.BodyHeight(p.height)
}

// openSelected hands the terminal to the viewer for the selected match and
// takes it back afterwards. A viewer failure is shown in the footer; only
// failing to reclaim the terminal is fatal.
func (p *matchPicker) openSelected(t *tui.Terminal) error {
	m := p.matches[p.selected]
	viewErr, resumeErr := t.RunNested(func() error { return RunAtLine(m.Path, m.Line) })
	if resumeErr != nil {
		return resumeErr
	}
	if viewErr != nil {
		p.statusMessage = fmt.Sprintf("viewer error: %v", viewErr)
	}
	return nil
}

func (p *matchPicker) draw() {
	p.width, p.height = tui.Size()
	p.scroll = tui.FollowSelection(p.selected, p.scroll, p.bodyHeight())
	header := fmt.Sprintf(" kuroko grep results  [ %d matches ]", len(p.matches))
	tui.WriteFrame(os.Stdout, p.width, p.height, header, p.footerText(), p.rowText)
}

// rowText renders body row r as "relpath:line:text", exactly p.width columns.
func (p *matchPicker) rowText(r int) string {
	row := r + p.scroll
	if row >= len(p.matches) {
		return strings.Repeat(" ", p.width)
	}
	m := p.matches[row]
	text := tui.Plain(fmt.Sprintf("%s:%d:%s", m.RelativePath, m.Line, m.Text))
	return tui.FormatListRow(text, p.width, row == p.selected)
}

func (p *matchPicker) footerText() string {
	if p.statusMessage != "" {
		return " " + tui.Plain(p.statusMessage)
	}
	note := ""
	if p.capped {
		note = fmt.Sprintf("  (showing the first %d matches only)", len(p.matches))
	}
	return fmt.Sprintf(" %d/%d  [j/k/Arrows/PgUp/PgDn/g/G]: Move  [Enter]: Open  [q]: Quit%s", p.selected+1, len(p.matches), note)
}
