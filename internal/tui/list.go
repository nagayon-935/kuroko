package tui

// ListMouse applies a mouse event to a framed, scrollable list and returns
// the new selection. open is true when a press landed on the row that was
// already selected. Wheel events step the selection by one, clamped to the
// list; on an empty list they leave the selection untouched. Button releases
// and clicks outside the populated rows change nothing.
func ListMouse(m Mouse, selected, bodyHeight, scroll, count int) (next int, open bool) {
	switch m.Button {
	case MouseWheelUp:
		return wheelStep(selected, count, -1), false
	case MouseWheelDown:
		return wheelStep(selected, count, 1), false
	case MouseLeft:
		if m.Release {
			return selected, false
		}
		if idx := BodyClickIndex(m.Y, bodyHeight, scroll, count); idx >= 0 {
			if idx == selected {
				return selected, true
			}
			return idx, false
		}
	}
	return selected, false
}

func wheelStep(selected, count, delta int) int {
	if count <= 0 {
		return selected
	}
	return ClampIndex(selected+delta, count)
}

// ListNavigation applies a vertical navigation key (see ParseNav) to the
// selection of a list of count items with the given page size. handled is
// false when key is not a navigation key.
func ListNavigation(key []byte, selected, count, page int) (next int, handled bool) {
	nav, ok := ParseNav(key)
	if !ok {
		return selected, false
	}
	return StepIndex(selected, count, page, nav), true
}
