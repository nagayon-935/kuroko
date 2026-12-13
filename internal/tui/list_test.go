package tui

import "testing"

func TestListMouse(t *testing.T) {
	left := func(y int) Mouse { return Mouse{Button: MouseLeft, X: 1, Y: y} }
	const bodyH = 10
	tests := []struct {
		name                    string
		m                       Mouse
		selected, scroll, count int
		wantNext                int
		wantOpen                bool
	}{
		{"empty list click", left(ChromeHeight), 0, 0, 0, 0, false},
		{"empty list wheel up keeps selection", Mouse{Button: MouseWheelUp}, 4, 0, 0, 4, false},
		{"empty list wheel down keeps selection", Mouse{Button: MouseWheelDown}, 4, 0, 0, 4, false},
		{"wheel up", Mouse{Button: MouseWheelUp}, 3, 0, 10, 2, false},
		{"wheel down", Mouse{Button: MouseWheelDown}, 3, 0, 10, 4, false},
		{"wheel up at top", Mouse{Button: MouseWheelUp}, 0, 0, 10, 0, false},
		{"wheel down at bottom", Mouse{Button: MouseWheelDown}, 9, 0, 10, 9, false},
		{"click selects another row", left(ChromeHeight + 2), 0, 0, 10, 2, false},
		{"click on selected row opens", left(ChromeHeight + 2), 2, 0, 10, 2, true},
		{"scrolled click selects offset row", left(ChromeHeight + 1), 0, 5, 10, 6, false},
		{"scrolled click on selected opens", left(ChromeHeight + 1), 6, 5, 10, 6, true},
		{"release is ignored", Mouse{Button: MouseLeft, Y: ChromeHeight + 2, Release: true}, 0, 0, 10, 0, false},
		{"release on selected does not open", Mouse{Button: MouseLeft, Y: ChromeHeight, Release: true}, 0, 0, 10, 0, false},
		{"click above body", left(ChromeHeight - 1), 3, 0, 10, 3, false},
		{"click past last row", left(ChromeHeight + 10), 3, 0, 10, 3, false},
		{"click on footer bar with offscreen items is ignored", left(ChromeHeight + bodyH), 3, 0, 30, 3, false},
		{"click on footer bar does not open offscreen selected item", left(ChromeHeight + bodyH), bodyH, 0, 30, bodyH, false},
		{"other button", Mouse{Button: 2, Y: ChromeHeight}, 3, 0, 10, 3, false},
		{"malformed report", Mouse{Button: -1}, 3, 0, 10, 3, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next, open := ListMouse(tt.m, tt.selected, bodyH, tt.scroll, tt.count)
			if next != tt.wantNext || open != tt.wantOpen {
				t.Fatalf("ListMouse(%+v, sel=%d, bodyH=%d, scroll=%d, n=%d) = (%d, %v); want (%d, %v)",
					tt.m, tt.selected, bodyH, tt.scroll, tt.count, next, open, tt.wantNext, tt.wantOpen)
			}
		})
	}
}

func TestListNavigation(t *testing.T) {
	tests := []struct {
		name                  string
		key                   string
		selected, count, page int
		wantNext              int
		wantHandled           bool
	}{
		{"down", "j", 2, 10, 5, 3, true},
		{"up", "k", 2, 10, 5, 1, true},
		{"arrow down", "\x1b[B", 2, 10, 5, 3, true},
		{"arrow up", "\x1b[A", 2, 10, 5, 1, true},
		{"page down", "\x1b[6~", 2, 10, 5, 7, true},
		{"page up", "\x1b[5~", 7, 10, 5, 2, true},
		{"top", "g", 7, 10, 5, 0, true},
		{"bottom", "G", 2, 10, 5, 9, true},
		{"up at top clamps", "k", 0, 10, 5, 0, true},
		{"down at bottom clamps", "j", 9, 10, 5, 9, true},
		{"page down clamps", "\x1b[6~", 8, 10, 5, 9, true},
		{"empty list is handled and resets to 0", "j", 3, 0, 5, 0, true},
		{"quit key is not navigation", "q", 3, 10, 5, 3, false},
		{"enter is not navigation", "\r", 3, 10, 5, 3, false},
		{"unknown escape sequence", "\x1b[Z", 3, 10, 5, 3, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next, handled := ListNavigation([]byte(tt.key), tt.selected, tt.count, tt.page)
			if next != tt.wantNext || handled != tt.wantHandled {
				t.Fatalf("ListNavigation(%q, %d, %d, %d) = (%d, %v); want (%d, %v)",
					tt.key, tt.selected, tt.count, tt.page, next, handled, tt.wantNext, tt.wantHandled)
			}
		})
	}
}
