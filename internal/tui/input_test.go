package tui

import "testing"

func TestParseMouse(t *testing.T) {
	tests := []struct {
		name      string
		key       string
		want      Mouse
		wantMouse bool
	}{
		{"left click press", "\x1b[<0;12;5M", Mouse{Button: MouseLeft, X: 12, Y: 5}, true},
		{"left click release", "\x1b[<0;12;5m", Mouse{Button: MouseLeft, X: 12, Y: 5, Release: true}, true},
		{"wheel up", "\x1b[<64;1;1M", Mouse{Button: MouseWheelUp, X: 1, Y: 1}, true},
		{"wheel down release form", "\x1b[<65;40;20m", Mouse{Button: MouseWheelDown, X: 40, Y: 20, Release: true}, true},
		{"malformed report is swallowed as mouse input", "\x1b[<garbage", Mouse{Button: -1}, true},
		{"arrow key is not mouse input", "\x1b[A", Mouse{}, false},
		{"plain byte is not mouse input", "j", Mouse{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseMouse([]byte(tt.key))
			if ok != tt.wantMouse || got != tt.want {
				t.Errorf("ParseMouse(%q) = %+v, %v; want %+v, %v", tt.key, got, ok, tt.want, tt.wantMouse)
			}
		})
	}
}

func TestCSIKey(t *testing.T) {
	tests := []struct {
		name   string
		key    string
		want   byte
		wantOK bool
	}{
		{"up arrow", "\x1b[A", 'A', true},
		{"left arrow", "\x1b[D", 'D', true},
		{"page up is not a three-byte CSI key", "\x1b[5~", 0, false},
		{"plain byte", "k", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := CSIKey([]byte(tt.key))
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("CSIKey(%q) = %q, %v; want %q, %v", tt.key, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestTildeKey(t *testing.T) {
	tests := []struct {
		name   string
		key    string
		want   byte
		wantOK bool
	}{
		{"page up", "\x1b[5~", '5', true},
		{"page down", "\x1b[6~", '6', true},
		{"arrow key", "\x1b[B", 0, false},
		{"wrong terminator", "\x1b[5A", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := TildeKey([]byte(tt.key))
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("TildeKey(%q) = %q, %v; want %q, %v", tt.key, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestEditLine(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		key      []byte
		wantLine string
		want     EditResult
	}{
		{"printable byte appends", "ab", []byte("c"), "abc", EditChanged},
		{"utf8 rune appends", "接続", []byte("先"), "接続先", EditChanged},
		{"pasted text appends", "", []byte("10.70.72.248"), "10.70.72.248", EditChanged},
		{"ctrl+u clears non-empty line", "abc", []byte{KeyCtrlU}, "", EditChanged},
		{"ctrl+u on empty line is ignored", "", []byte{KeyCtrlU}, "", EditIgnored},
		{"delete removes last byte", "abc", []byte{KeyDelete}, "ab", EditChanged},
		{"backspace removes last byte", "abc", []byte{KeyBackspace}, "ab", EditChanged},
		{"backspace removes full UTF-8 rune", "あいう", []byte{KeyBackspace}, "あい", EditChanged},
		{"backspace on empty line is ignored", "", []byte{KeyDelete}, "", EditIgnored},
		{"carriage return submits", "abc", []byte{KeyCR}, "abc", EditSubmit},
		{"line feed submits", "abc", []byte{KeyLF}, "abc", EditSubmit},
		{"escape cancels", "abc", []byte{KeyEsc}, "abc", EditCancel},
		{"ctrl+c interrupts", "abc", []byte{KeyCtrlC}, "abc", EditInterrupt},
		{"other control byte is ignored", "abc", []byte{KeyTab}, "abc", EditIgnored},
		{"multi-byte sequence is ignored", "abc", []byte("\x1b[A"), "abc", EditIgnored},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotLine, got := EditLine(tt.line, tt.key)
			if gotLine != tt.wantLine || got != tt.want {
				t.Errorf("EditLine(%q, %q) = %q, %v; want %q, %v", tt.line, tt.key, gotLine, got, tt.wantLine, tt.want)
			}
		})
	}
}

func TestIsQuitKey(t *testing.T) {
	for _, key := range [][]byte{{'q'}, {KeyEsc}, {KeyCtrlC}} {
		if !IsQuitKey(key) {
			t.Errorf("IsQuitKey(%q) = false; want true", key)
		}
	}
	for _, key := range [][]byte{{}, {'j'}, {'Q'}, []byte("\x1b[A")} {
		if IsQuitKey(key) {
			t.Errorf("IsQuitKey(%q) = true; want false", key)
		}
	}
}

func TestParseNav(t *testing.T) {
	tests := []struct {
		name   string
		key    []byte
		want   Nav
		wantOK bool
	}{
		{"j", []byte("j"), NavDown, true},
		{"k", []byte("k"), NavUp, true},
		{"down arrow", []byte("\x1b[B"), NavDown, true},
		{"up arrow", []byte("\x1b[A"), NavUp, true},
		{"ctrl+d", []byte{KeyCtrlD}, NavPageDown, true},
		{"ctrl+u", []byte{KeyCtrlU}, NavPageUp, true},
		{"page down", []byte("\x1b[6~"), NavPageDown, true},
		{"page up", []byte("\x1b[5~"), NavPageUp, true},
		{"g", []byte("g"), NavTop, true},
		{"G", []byte("G"), NavBottom, true},
		{"home CSI", []byte("\x1b[H"), NavTop, true},
		{"home SS3", []byte("\x1bOH"), NavTop, true},
		{"home tilde", []byte("\x1b[1~"), NavTop, true},
		{"end CSI", []byte("\x1b[F"), NavBottom, true},
		{"end SS3", []byte("\x1bOF"), NavBottom, true},
		{"end tilde", []byte("\x1b[4~"), NavBottom, true},
		{"unknown", []byte("x"), 0, false},
		{"right arrow", []byte("\x1b[C"), 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseNav(tt.key)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("ParseNav(%q) = %v, %v; want %v, %v", tt.key, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestStepIndexAndClampIndex(t *testing.T) {
	if got := ClampIndex(5, 0); got != 0 {
		t.Errorf("ClampIndex(5, 0) = %d; want 0", got)
	}
	if got := ClampIndex(-2, 5); got != 0 {
		t.Errorf("ClampIndex(-2, 5) = %d; want 0", got)
	}
	if got := ClampIndex(10, 5); got != 4 {
		t.Errorf("ClampIndex(10, 5) = %d; want 4", got)
	}
	if got := StepIndex(0, 0, 10, NavDown); got != 0 {
		t.Errorf("StepIndex empty = %d; want 0", got)
	}
	if got := StepIndex(3, 25, 10, NavPageUp); got != 0 {
		t.Errorf("StepIndex page up clamp = %d; want 0", got)
	}
	if got := StepIndex(20, 25, 10, NavPageDown); got != 24 {
		t.Errorf("StepIndex page down clamp = %d; want 24", got)
	}
	if got := StepIndex(12, 25, 10, NavTop); got != 0 {
		t.Errorf("StepIndex top = %d; want 0", got)
	}
	if got := StepIndex(12, 25, 10, NavBottom); got != 24 {
		t.Errorf("StepIndex bottom = %d; want 24", got)
	}
}
