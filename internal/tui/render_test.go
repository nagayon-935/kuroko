package tui

import (
	"bytes"
	"strings"
	"testing"
)

func TestFollowSelection(t *testing.T) {
	tests := []struct {
		name       string
		selected   int
		scroll     int
		bodyHeight int
		want       int
	}{
		{"selection already visible: no change", 5, 0, 10, 0},
		{"selection above viewport: scrolls up to it", 2, 5, 10, 2},
		{"selection below viewport: scrolls down to reveal it", 15, 0, 10, 6},
		{"selection at exact bottom edge: scrolls by one", 10, 0, 10, 1},
		{"zero body height: scroll unchanged", 5, 3, 0, 3},
		{"negative body height: scroll unchanged", 5, 3, -1, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FollowSelection(tt.selected, tt.scroll, tt.bodyHeight)
			if got != tt.want {
				t.Errorf("FollowSelection(%d, %d, %d) = %d; want %d", tt.selected, tt.scroll, tt.bodyHeight, got, tt.want)
			}
		})
	}
}

func TestClickRowToIndex(t *testing.T) {
	tests := []struct {
		name   string
		r      int
		scroll int
		count  int
		want   int
	}{
		{"negative row: out of range", -1, 0, 10, -1},
		{"row within count, no scroll", 3, 0, 10, 3},
		{"row plus scroll within count", 3, 5, 10, 8},
		{"row plus scroll beyond count", 3, 8, 10, -1},
		{"row beyond count with zero scroll", 20, 0, 10, -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ClickRowToIndex(tt.r, tt.scroll, tt.count)
			if got != tt.want {
				t.Errorf("ClickRowToIndex(%d, %d, %d) = %d; want %d", tt.r, tt.scroll, tt.count, got, tt.want)
			}
		})
	}
}

func TestPlainNeutralizesControlAndFormatRunes(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"printable ascii and cjk unchanged", "host-01 接続先", "host-01 接続先"},
		{"ansi escape and tabs replaced", "a\x1b[2Jb\tc\r\nd\x7fe", "a [2Jb c  d e"},
		{"c1 control and bidi override replaced", "admin\u0085\u202ehost", "admin  host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Plain(tt.input); got != tt.want {
				t.Errorf("Plain(%q) = %q; want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestRenderHelpers(t *testing.T) {
	if got, want := Inverse("bar"), "\x1b[30;47mbar\x1b[0m"; got != want {
		t.Errorf("Inverse = %q; want %q", got, want)
	}
	if got, want := Yellow("|"), "\x1b[33m|\x1b[0m"; got != want {
		t.Errorf("Yellow = %q; want %q", got, want)
	}
	if got, want := MoveToRow(24), "\x1b[24;1H"; got != want {
		t.Errorf("MoveToRow = %q; want %q", got, want)
	}
}

func TestMarkKeepsTheMarkAroundNestedHighlights(t *testing.T) {
	got := Mark("ab\x1b[30;43mcd\x1b[0mef")

	want := "\x1b[1;37;44mab\x1b[30;43mcd\x1b[0m\x1b[1;37;44mef\x1b[0m"
	if got != want {
		t.Fatalf("Mark() = %q; want %q", got, want)
	}
}

func TestBodyHeightAndBodyClickIndex(t *testing.T) {
	if got := BodyHeight(24); got != 21 {
		t.Errorf("BodyHeight(24) = %d; want 21", got)
	}
	if got := BodyHeight(2); got != 1 {
		t.Errorf("BodyHeight(2) = %d; want 1", got)
	}
	if got := BodyClickIndex(2, 21, 0, 10); got != -1 {
		t.Errorf("BodyClickIndex(2) = %d; want -1 (header/spacer)", got)
	}
	if got := BodyClickIndex(3, 21, 5, 10); got != 5 {
		t.Errorf("BodyClickIndex(3, 21, 5, 10) = %d; want 5", got)
	}
	if got := BodyClickIndex(8, 21, 5, 10); got != -1 {
		t.Errorf("BodyClickIndex(8, 21, 5, 10) = %d; want -1 (past count)", got)
	}
	if got := BodyClickIndex(23, 21, 0, 30); got != 20 {
		t.Errorf("BodyClickIndex(23, 21, 0, 30) = %d; want 20 (last visible body row)", got)
	}
	if got := BodyClickIndex(24, 21, 0, 30); got != -1 {
		t.Errorf("BodyClickIndex(24, 21, 0, 30) = %d; want -1 (footer bar)", got)
	}
	if got := BodyClickIndex(24, 21, 5, 30); got != -1 {
		t.Errorf("BodyClickIndex(24, 21, 5, 30) = %d; want -1 (scrolled footer bar)", got)
	}
}

func TestFormatListRow(t *testing.T) {
	unselected := FormatListRow("item", 8, false)
	if unselected != "  item  " {
		t.Errorf("FormatListRow unselected = %q; want %q", unselected, "  item  ")
	}
	selected := FormatListRow("item", 8, true)
	if selected != Inverse("> item  ") {
		t.Errorf("FormatListRow selected = %q; want %q", selected, Inverse("> item  "))
	}
}

func TestWriteFrame(t *testing.T) {
	var buf bytes.Buffer
	WriteFrame(&buf, 10, 5, "HDR", "FTR", func(r int) string {
		if r == 0 {
			return "row0      "
		}
		return strings.Repeat(" ", 10)
	})
	got := buf.String()
	if !strings.HasPrefix(got, Home+Inverse("HDR       ")+ClearEOL+"\r\n"+ClearEOL+"\r\n") {
		t.Fatalf("WriteFrame header/spacer mismatch: %q", got)
	}
	if !strings.Contains(got, "row0      "+ClearEOL+"\r\n") {
		t.Fatalf("WriteFrame body mismatch: %q", got)
	}
	if !strings.HasSuffix(got, MoveToRow(5)+Inverse("FTR       ")+ClearEOL) {
		t.Fatalf("WriteFrame footer mismatch: %q", got)
	}
}
