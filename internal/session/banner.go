package session

import (
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/nagayon-935/kuroko/internal/config"
	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/textwidth"
	"github.com/nagayon-935/kuroko/internal/tui"
)

const ansiReset = "\x1b[0m"
const ansiBold = "\x1b[1m"

// writeBanner renders the session-start banner to w.
// It is a package-level function (not method) to keep it easily testable.
func writeBanner(w io.Writer, args []string, cfg *config.Config) {
	if !cfg.Banner.Enabled {
		return
	}
	writeBannerFor(w, args, logger.ResolveTarget(args), cfg)
}

// writeBannerFor renders the banner for an already resolved target, so the
// session resolves it once for the banner and the notifications.
func writeBannerFor(w io.Writer, args []string, target logger.Target, cfg *config.Config) {
	if !cfg.Banner.Enabled {
		return
	}

	address, hostname := target.Details()
	if address == "" && len(args) > 0 {
		address = args[0]
		hostname = args[0]
	}

	// Find the first matching rule against the full address (case-insensitive).
	var matchedRule *config.BannerRule
	lowerAddr := strings.ToLower(address)
	lowerHost := strings.ToLower(hostname)
	for i := range cfg.Banner.Rules {
		pat := strings.ToLower(cfg.Banner.Rules[i].Match)
		if pat == "" {
			continue
		}
		if strings.Contains(lowerAddr, pat) || strings.Contains(lowerHost, pat) {
			matchedRule = &cfg.Banner.Rules[i]
			break
		}
	}

	if matchedRule != nil {
		color := config.BannerColor(matchedRule.Color)
		if color == "" {
			color = config.BannerColor("yellow")
		}
		lines := append(buildLines(address, hostname), fmt.Sprintf("  [%s]", tui.Plain(matchedRule.Label)))
		renderBox(w, doubleBox, lines, color+ansiBold, ansiReset)
	} else {
		renderBox(w, singleBox, buildLines(address, hostname), "", "")
	}
}

func formatHostLine(host string) string {
	host = tui.Plain(host)
	if isIPAddress(host) {
		return fmt.Sprintf("  IPアドレス: %s", host)
	}
	return fmt.Sprintf("  ホスト    : %s", host)
}

// buildLines returns the content lines to show inside the banner box.
// Username (user@) is always stripped; only host/IP is displayed.
// Line 1: ホスト when connecting by name, IPアドレス when connecting by IP directly.
// Line 2: IPアドレス or ホスト when ssh -G resolved the alias to something different.
func buildLines(address, hostname string) []string {
	// Strip user@ from address for display — username is not shown in the banner.
	hostInAddr := logger.StripUser(address)

	lines := []string{formatHostLine(hostInAddr)}

	// Second line only when ssh -G resolved the alias to a different value.
	if hostname != "" && hostname != hostInAddr {
		lines = append(lines, formatHostLine(hostname))
	}
	return lines
}

// isIPAddress reports whether s is a valid IPv4 or IPv6 address.
func isIPAddress(s string) bool {
	return net.ParseIP(s) != nil
}

func maxDisplayWidth(lines []string) int {
	w := 0
	for _, l := range lines {
		if dw := textwidth.String(l); dw > w {
			w = dw
		}
	}
	return w
}

type boxChars struct {
	tl, tr, bl, br, h, v string
}

var (
	singleBox = boxChars{tl: "┌", tr: "┐", bl: "└", br: "┘", h: "─", v: "│"}
	doubleBox = boxChars{tl: "╔", tr: "╗", bl: "╚", br: "╝", h: "═", v: "║"}
)

func renderBox(w io.Writer, box boxChars, lines []string, prefix, suffix string) {
	innerWidth := maxDisplayWidth(lines) + 2 // one space padding on each side
	border := strings.Repeat(box.h, innerWidth)

	fmt.Fprintf(w, "%s%s%s%s%s\n", prefix, box.tl, border, box.tr, suffix)
	for _, l := range lines {
		fmt.Fprintf(w, "%s%s %s %s%s\n", prefix, box.v, textwidth.Fit(l, innerWidth-2), box.v, suffix)
	}
	fmt.Fprintf(w, "%s%s%s%s%s\n", prefix, box.bl, border, box.br, suffix)
}
