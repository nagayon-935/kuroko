package viewer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nagayon-935/kuroko/internal/logstore"
)

// commandIdx returns only the command index of commandAt.
func commandIdx(v *Viewer, off int64) int {
	idx, _ := v.commandAt(off)
	return idx
}

// oracleCommandAt is a brute-force reference for commandAt built only on
// rangeBounds (which recomputes the footer on every call).
func oracleCommandAt(v *Viewer, off int64) int {
	for idx := 1; idx < len(v.allCmds); idx++ {
		if s, e, err := v.rangeBounds(idx); err == nil && s <= off && off < e {
			return idx
		}
	}
	for idx := len(v.allCmds) - 1; idx >= 1; idx-- {
		if s, e, err := v.rangeBounds(idx); err == nil && s < off && off == e {
			return idx
		}
	}
	return 0
}

func manyCommandsLog(n int, footer bool) string {
	var b strings.Builder
	b.WriteString("# kuroko session log\n# Started : x\n# Command : ssh host\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "# kuroko:cmd:2026-10-08T10:00:%02d+09:00\nRouter# show %d\nout %d\nmore %d\n", i%60, i, i, i)
	}
	if footer {
		b.WriteString(atLineFooter)
	}
	return b.String()
}

func lineStarts(data []byte) []int64 {
	offs := []int64{0}
	for i, c := range data {
		if c == '\n' {
			offs = append(offs, int64(i+1))
		}
	}
	return offs
}

func newTestViewer(t *testing.T, text string) *Viewer {
	t.Helper()
	v, err := newViewer(saveViewerLog(t, t.TempDir(), "a.log", text))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCommandAtMatchesOracle(t *testing.T) {
	samples := map[string]string{
		"standard":      atLineText(""),
		"crlf":          crlf(atLineText("")),
		"empty-at-foot": strings.Join(atLineLines, "\n") + "\n" + atLineFooter,
		"no-commands":   "alpha\nbeta\n",
		"footerless":    manyCommandsLog(20, false),
		"many-footer":   manyCommandsLog(20, true),
		"no-final-lf":   strings.TrimSuffix(manyCommandsLog(5, false), "\n"),
		"consecutive":   "h\n# kuroko:cmd:a\n# kuroko:cmd:b\nx\n" + atLineFooter,
		"footer-only":   atLineFooter,
		"empty":         "",
	}
	for name, text := range samples {
		t.Run(name, func(t *testing.T) {
			v := newTestViewer(t, text)
			for _, off := range append(lineStarts(v.logData), int64(len(v.logData))) {
				want := oracleCommandAt(v, off)
				got, start := v.commandAt(off)
				if got != want {
					t.Fatalf("commandAt(%d) = %d; want %d", off, got, want)
				}
				if wantStart, _, _ := v.rangeBounds(want); start != wantStart {
					t.Fatalf("commandAt(%d) start = %d; want %d", off, start, wantStart)
				}
			}
		})
	}
}

func TestCommandAtMalformedOffsets(t *testing.T) {
	data := []byte("0123456789\n0123456789\n" + atLineFooter)
	footer := int64(logstore.FooterOffset(data))
	tests := []struct {
		name string
		cmds []CommandMetadata
		off  int64
		want int
	}{
		{"offset beyond footer is skipped", []CommandMetadata{{WholeSession: true}, {Offset: 5}, {Offset: footer + 10}}, footer + 5, 0},
		{"first valid command still found", []CommandMetadata{{WholeSession: true}, {Offset: 5}, {Offset: footer + 10}}, 6, 1},
		{"decreasing offsets: first command invalid", []CommandMetadata{{WholeSession: true}, {Offset: 11}, {Offset: 3}}, 12, 2},
		{"decreasing offsets: later command covers earlier bytes", []CommandMetadata{{WholeSession: true}, {Offset: 11}, {Offset: 3}}, 4, 2},
		{"negative offset skipped", []CommandMetadata{{WholeSession: true}, {Offset: -4}}, 2, 0},
		{"end of last command", []CommandMetadata{{WholeSession: true}, {Offset: 0}}, footer, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := &Viewer{logData: data, allCmds: tt.cmds}
			if got := commandIdx(v, tt.off); got != tt.want {
				t.Fatalf("commandAt(%d) = %d; want %d", tt.off, got, tt.want)
			}
			if want := oracleCommandAt(v, tt.off); want != tt.want {
				t.Fatalf("oracle disagrees: %d vs %d", want, tt.want)
			}
		})
	}
}

func TestCommandAtFooterlessManyCommands(t *testing.T) {
	v := newTestViewer(t, manyCommandsLog(300, false))
	last := len(v.allCmds) - 1
	if got := commandIdx(v, int64(len(v.logData)-1)); got != last {
		t.Fatalf("last byte maps to %d; want %d", got, last)
	}
	if got := commandIdx(v, 0); got != 0 {
		t.Fatalf("header maps to %d; want 0", got)
	}
	if got := commandIdx(v, v.allCmds[150].Offset); got != 150 {
		t.Fatalf("command 150 start maps to %d", got)
	}
}

func TestRangeBoundsErrors(t *testing.T) {
	v := &Viewer{logData: []byte("abc\n"), allCmds: []CommandMetadata{{WholeSession: true}, {Offset: 99}}}
	if _, _, err := v.rangeBounds(5); err == nil || err.Error() != "invalid command selection" {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := v.rangeBounds(1); err == nil || err.Error() != "invalid command offsets" {
		t.Fatalf("err = %v", err)
	}
	if s, e, err := v.rangeBounds(0); err != nil || s != 0 || e != 4 {
		t.Fatalf("whole = %d %d %v", s, e, err)
	}
}

func BenchmarkLocateRawLine(b *testing.B) {
	text := manyCommandsLog(2000, true)
	path := filepath.Join(b.TempDir(), "a.log")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		b.Fatal(err)
	}
	v, err := newViewer(path)
	if err != nil {
		b.Fatal(err)
	}
	line := rawLineCount(v.logData) - 6
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := v.locateRawLine(line); err != nil {
			b.Fatal(err)
		}
	}
}
