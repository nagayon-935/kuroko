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

	"github.com/nagayon-935/kuroko/internal/serialdev"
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
	devices, err := serialdev.List(devRoot)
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
