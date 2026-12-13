package launcher

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nagayon-935/kuroko/internal/tui"
)

type menuState struct {
	selected      int
	scroll        int
	previewScroll int
	ed            lineEditor
}

func (m *menuState) applySequence(seq string, filteredCount, pageStep int) {
	switch seq {
	case "A":
		m.selected = max(0, m.selected-1)
		m.previewScroll = 0
	case "B":
		m.selected = min(max(0, filteredCount-1), m.selected+1)
		m.previewScroll = 0
	case "5~":
		m.previewScroll = max(0, m.previewScroll-pageStep)
	case "6~":
		m.previewScroll += pageStep
	}
}

func (p *prompt) selectItem(title string, items []string, manual, back bool) (string, error) {
	var st menuState
	for {
		filtered := filterItems(items, st.ed.text())
		if st.selected >= len(filtered) {
			st.selected = max(0, len(filtered)-1)
		}
		width, height := tui.Size()
		if st.ed.ready() {
			st.scroll, st.previewScroll = p.drawMenu(title, filtered, st.selected, st.scroll, st.previewScroll, width, height, st.ed.text(), manual, back)
		}
		key, err := p.readKey()
		if err != nil {
			return "", err
		}
		if seq, edited, handled := st.ed.handleByte(key); handled {
			if seq != "" {
				st.applySequence(seq, len(filtered), max(1, height-5))
			} else if edited {
				st.selected, st.scroll, st.previewScroll = 0, 0, 0
			}
			continue
		}
		item, done, err := p.handleMenuKey(&st, title, filtered, key, manual, back)
		if done || err != nil {
			return item, err
		}
	}
}

func (p *prompt) handleMenuKey(st *menuState, title string, filtered []string, key byte, manual, back bool) (string, bool, error) {
	switch key {
	case tui.KeyCtrlB:
		if back {
			return "", true, errBack
		}
	case tui.KeyCtrlN:
		if !manual {
			return "", false, nil
		}
		p.clear()
		value, err := p.line(title + " (Ctrl+B: back, Ctrl+C: cancel): ")
		if errors.Is(err, errBack) {
			return "", false, nil
		}
		return value, true, err
	case tui.KeyCR, tui.KeyLF:
		if len(filtered) > 0 {
			return filtered[st.selected], true, nil
		}
	}
	return "", false, nil
}

func filterItems(items []string, query string) []string {
	var filtered []string
	lowerQuery := strings.ToLower(query)
	for _, item := range items {
		if fuzzyMatch(item, lowerQuery) {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func fuzzyMatch(item, lowerQuery string) bool {
	for _, q := range lowerQuery {
		found := false
		for len(item) > 0 {
			r, size := utf8.DecodeRuneInString(item)
			item = item[size:]
			if unicode.ToLower(r) == q {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
