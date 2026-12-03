// Package launcher provides interactive connection setup for a bare kuroko invocation.
package launcher

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nagayon-935/kuroko/internal/sshconfig"
	"github.com/nagayon-935/kuroko/internal/tui"
	"golang.org/x/term"
)

var (
	errCancelled = errors.New("cancelled")
	errBack      = errors.New("back")
)

// Run returns command arguments ready for session.New, or nil on cancellation.
func Run() ([]string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return nil, fmt.Errorf("interactive selection requires a terminal; specify a command, e.g. kuroko ssh host")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	defer term.Restore(fd, state)
	fmt.Fprint(os.Stderr, "\x1b[?1049h\x1b[?25l")
	defer fmt.Fprint(os.Stderr, "\x1b[?25h\x1b[?1049l")
	args, err := choose(os.Stdin, os.Stderr, home, "/dev")
	if errors.Is(err, errCancelled) {
		return nil, nil
	}
	return args, err
}

func choose(in io.Reader, out io.Writer, home, devRoot string) ([]string, error) {
	p := prompt{in: in, out: out}
	devices, err := serialDevices(devRoot)
	if err != nil {
		return nil, err
	}
	methods := []string{"ssh"}
	kind := "ssh"
	if len(devices) > 0 {
		methods = append(methods, "screen")
		kind = ""
	}
	for {
		if kind == "" {
			p.clear()
			kind, err = p.selectItem("Connection", methods, false, false)
			if err != nil {
				return nil, err
			}
		}
		var args []string
		if kind == "ssh" {
			args, err = p.ssh(home)
		} else {
			args, err = p.screen(devices)
		}
		if errors.Is(err, errBack) {
			kind = ""
			continue
		}
		if err == nil {
			p.clear()
		}
		return args, err
	}
}

func (p *prompt) ssh(home string) ([]string, error) {
	hosts, previews, readErr := sshconfig.Entries(home)
	p.previews = previews
	if readErr != nil {
		p.notice = fmt.Sprintf("Could not read all SSH hosts: %v", readErr)
	}
	defer func() { p.previews, p.notice = nil, "" }()
	host, err := p.selectValidated(
		"SSH host",
		hosts,
		sshconfig.ValidHost,
		"Enter a host or user@host without spaces or a leading '-'.\r\n",
	)
	if err != nil {
		return nil, err
	}
	return []string{"ssh", host}, nil
}

func (p *prompt) screen(devices []string) ([]string, error) {
	for {
		device, err := p.selectValidated(
			"Serial device",
			devices,
			validDevice,
			"Enter an absolute path to an existing character device.\r\n",
		)
		if err != nil {
			return nil, err
		}
		p.clear()
		fmt.Fprintf(p.out, "Serial device: %s\r\n", tui.Plain(device))
		baud, err := p.promptBaudRate()
		if errors.Is(err, errBack) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return []string{"screen", device, baud}, nil
	}
}

func (p *prompt) selectValidated(title string, items []string, valid func(string) bool, invalidMsg string) (string, error) {
	for {
		p.clear()
		val, err := p.selectItem(title, items, true, true)
		if err != nil {
			return "", err
		}
		for !valid(val) {
			fmt.Fprint(p.out, invalidMsg)
			val, err = p.line(title + " (Ctrl+B: back, Ctrl+C: cancel): ")
			if err != nil {
				break
			}
		}
		if errors.Is(err, errBack) {
			continue
		}
		if err != nil {
			return "", err
		}
		return val, nil
	}
}

func (p *prompt) promptBaudRate() (string, error) {
	for {
		baud, err := p.line("Baud rate [115200] (Ctrl+B: back, Ctrl+C: cancel): ")
		if err != nil {
			return "", err
		}
		if baud == "" {
			baud = "115200"
		}
		n, err := strconv.ParseUint(baud, 10, 32)
		if err == nil && n > 0 {
			return strconv.FormatUint(n, 10), nil
		}
		fmt.Fprint(p.out, "Enter a positive numeric baud rate.\r\n")
	}
}

func validDevice(device string) bool {
	if !strings.HasPrefix(device, "/") || !utf8.ValidString(device) {
		return false
	}
	if strings.ContainsFunc(device, func(r rune) bool { return unicode.IsControl(r) || !unicode.IsPrint(r) }) {
		return false
	}
	info, err := os.Stat(device)
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

type prompt struct {
	in       io.Reader
	out      io.Writer
	previews map[string]string
	notice   string
}

func (p *prompt) clear() {
	fmt.Fprint(p.out, "\x1b[2J\x1b[H")
}

// escState is the progress of escapeParser through a CSI/SS3 sequence.
type escState int

const (
	escIdle     escState = iota // not inside an escape sequence
	escAfterESC                 // ESC read; expecting '[' or 'O'
	escInSeq                    // collecting parameter bytes up to the final byte
)

// maxEscapeSeq bounds an unterminated sequence; longer input is dropped.
const maxEscapeSeq = 16

type escapeParser struct {
	state    escState
	sequence []byte
}

func (e *escapeParser) active() bool {
	return e.state != escIdle
}

func (e *escapeParser) start() {
	e.state = escAfterESC
	e.sequence = e.sequence[:0]
}

func (e *escapeParser) reset() {
	e.state = escIdle
	e.sequence = e.sequence[:0]
}

// step advances the CSI/SS3 escape state machine by one byte.
// When consumed is false, the byte after a bare ESC was not '[' or 'O' and
// should be handled as a normal key press.
func (e *escapeParser) step(key byte) (doneSeq string, consumed bool) {
	if e.state == escAfterESC {
		if key == '[' || key == 'O' {
			e.state = escInSeq
			return "", true
		}
		e.reset()
		return "", false
	}
	e.sequence = append(e.sequence, key)
	if key < '@' || key > '~' {
		if len(e.sequence) > maxEscapeSeq {
			e.reset()
		}
		return "", true
	}
	done := string(e.sequence)
	e.reset()
	return done, true
}

// lineEditor accumulates 1-byte UTF-8 input while filtering CSI/SS3 escape
// sequences, shared by the menu filter and the line prompt.
type lineEditor struct {
	buf []byte
	esc escapeParser
}

func (e *lineEditor) text() string {
	return string(e.buf)
}

func (e *lineEditor) ready() bool {
	return !e.esc.active() && utf8.Valid(e.buf)
}

func (e *lineEditor) handleByte(key byte) (seq string, edited, handled bool) {
	if e.esc.active() {
		doneSeq, consumed := e.esc.step(key)
		if consumed {
			return doneSeq, false, true
		}
	}
	switch key {
	case tui.KeyEsc:
		e.esc.start()
		return "", false, true
	case tui.KeyCtrlU:
		e.buf = nil
	case tui.KeyBackspace, tui.KeyDelete:
		if len(e.buf) > 0 {
			_, n := utf8.DecodeLastRune(e.buf)
			e.buf = e.buf[:len(e.buf)-n]
		}
	default:
		if key < 32 {
			return "", false, false
		}
		e.buf = append(e.buf, key)
	}
	return "", true, true
}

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
		key, err := p.readByte()
		if err != nil {
			return "", err
		}
		if key == tui.KeyCtrlC || key == tui.KeyCtrlD {
			return "", errCancelled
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

func (p *prompt) readByte() (byte, error) {
	var b [1]byte
	if _, err := io.ReadFull(p.in, b[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return 0, errCancelled
		}
		return 0, err
	}
	return b[0], nil
}

func (p *prompt) line(label string) (string, error) {
	var ed lineEditor
	for {
		if ed.ready() {
			fmt.Fprintf(p.out, "\r\x1b[2K%s%s", label, tui.Plain(ed.text()))
		}
		key, err := p.readByte()
		if err != nil {
			return "", err
		}
		if key == tui.KeyCtrlC || key == tui.KeyCtrlD {
			return "", errCancelled
		}
		if _, _, handled := ed.handleByte(key); handled {
			continue
		}
		switch key {
		case tui.KeyCtrlB:
			return "", errBack
		case tui.KeyCR, tui.KeyLF:
			fmt.Fprint(p.out, "\r\n")
			return strings.TrimSpace(ed.text()), nil
		}
	}
}
