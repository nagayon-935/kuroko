package viewer

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"

	"github.com/nagayon-935/kuroko/internal/textwidth"
	"github.com/nagayon-935/kuroko/internal/tui"
)

func oldOutputCellText(line []byte, width int) string {
	return textwidth.Fit(tui.Plain(strings.ReplaceAll(string(line), "\r", "")), width)
}

func TestOutputCellEquivalence(t *testing.T) {
	widths := []int{0, 1, 2, 3, 4, 5, 10, 20, 80}

	cases := []struct {
		name string
		line []byte
	}{
		{"empty", nil},
		{"exact-width-ascii", []byte("0123456789")},
		{"overflow-by-one", []byte("0123456789a")},
		{"trailing-combining-at-width", []byte("0123456789\u0301")},
		{"combining-then-overflow", []byte("0123456789\u0301a")},
		{"wide-straddling-width", []byte("012345678あ")},
		{"all-wide", []byte("あいうえおかきくけこ")},
		{"trailing-cr", []byte("0123456789\r\r\r")},
		{"interleaved-cr", []byte("a\rb\rc\rd\re\rf\rg\rh\ri\rj\rk")},
		{"cr-inside-utf8-wide", []byte{0xe3, '\r', 0x81, 0x82, 0xe3, '\r', 0x81, 0x82, 'x'}},
		{"cr-inside-4byte-emoji", []byte{0xf0, 0x9f, 0x98, '\r', 0x80, 'a', 'b', 'c'}},
		{"nul-and-c0-controls", []byte("0123456789\x00\x01\x07\x1b\x7f")},
		{"c1-controls-and-cf-format", []byte("abc\u0085def\u202e\u200b\ufeffghi")},
		{"invalid-utf8", []byte("abc\xff\xfe\xe3def\x80ghi")},
		{"invalid-utf8-with-cr", []byte{'a', 0xe3, '\r', 'x', 0xff, '\r', 0x81}},
	}

	for _, tc := range cases {
		for _, w := range widths {
			v := &Viewer{currentOutputLines: [][]byte{tc.line}}
			got := v.outputCell(0, w)
			want := oldOutputCellText(tc.line, w)
			if got != want {
				t.Errorf("case %s width=%d:\n got %q\nwant %q", tc.name, w, got, want)
			}
		}
	}

	// Random lines mixing ASCII, CR, wide CJK/emoji, combining marks, controls,
	// Unicode format runes (Cf), and raw invalid UTF-8 bytes.
	rng := rand.New(rand.NewSource(42))
	tokens := [][]byte{
		[]byte("a"),
		[]byte("Z"),
		[]byte(" "),
		[]byte("\r"),
		[]byte("\x00"),
		[]byte("\x07"),
		[]byte("\x1b"),
		[]byte("\x7f"),
		[]byte("\u0085"), // C1 control
		[]byte("\u200b"), // Cf zero-width space
		[]byte("\u202e"), // Cf right-to-left override
		[]byte("\u0301"), // Mn combining acute accent
		[]byte("あ"),      // 2-col CJK
		[]byte("漢"),      // 2-col CJK
		[]byte("😀"),      // 2-col 4-byte emoji
		{0xe3},           // invalid UTF-8 lead byte
		{0x81},           // invalid UTF-8 continuation byte
		{0xff},           // invalid UTF-8 byte
	}

	var buf bytes.Buffer
	for iter := range 500 {
		buf.Reset()
		n := rng.Intn(60)
		for range n {
			buf.Write(tokens[rng.Intn(len(tokens))])
		}
		line := append([]byte(nil), buf.Bytes()...)
		for _, w := range widths {
			v := &Viewer{currentOutputLines: [][]byte{line}}
			got := v.outputCell(0, w)
			want := oldOutputCellText(line, w)
			if got != want {
				t.Fatalf("random iter=%d width=%d line=%q:\n got %q\nwant %q", iter, w, line, got, want)
			}
		}
	}
}

func TestOutputCellLongLineClipsBeforeStringConversion(t *testing.T) {
	longLine := bytes.Repeat([]byte("a"), 4<<20)
	v := &Viewer{currentOutputLines: [][]byte{longLine}}

	const width = 80
	got := v.outputCell(0, width)
	want := strings.Repeat("a", width-3) + "..."
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	allocs := testing.AllocsPerRun(50, func() {
		_ = v.outputCell(0, width)
	})
	if allocs > 10 {
		t.Errorf("unexpectedly high allocs for 4 MiB line: %v", allocs)
	}
	if prefix := clipLineBytes(longLine, width); len(prefix) != width+1 {
		t.Errorf("clipLineBytes len = %d, want %d", len(prefix), width+1)
	}
}
