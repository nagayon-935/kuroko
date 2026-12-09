package sessionmeta

import (
	"strings"
	"testing"
)

func TestValidCase(t *testing.T) {
	for _, tt := range []struct {
		name, value string
		want        bool
	}{
		{"empty is unset", "", true},
		{"single character", "A", true},
		{"allowed characters", "AZaz09-_./:", true},
		{"maximum length", strings.Repeat("x", 64), true},
		{"too long", strings.Repeat("x", 65), false},
		{"forged header", "a\n# Session : forged", false},
		{"trailing newline", "a\n", false},
		{"carriage return", "a\rb", false},
		{"escape", "a\x1b", false},
		{"null", "\x00", false},
		{"tab", "a\tb", false},
		{"space", " a", false},
		{"comma", "a,b", false},
		{"unicode", "案件", false},
		{"invalid UTF-8", "\xff", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValidCase(tt.value); got != tt.want {
				t.Errorf("ValidCase(%q) = %t, want %t", tt.value, got, tt.want)
			}
		})
	}
}
