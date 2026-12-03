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
		renderColoredBanner(w, address, hostname, matchedRule.Label, color)
	} else {
		renderPlainBanner(w, address, hostname)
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
	hostInAddr := address
	if idx := strings.LastIndex(address, "@"); idx >= 0 {
		hostInAddr = address[idx+1:]
	}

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

func renderPlainBanner(w io.Writer, address, hostname string) {
	lines := buildLines(address, hostname)
	innerWidth := maxDisplayWidth(lines) + 2 // one space padding on each side
	border := strings.Repeat("─", innerWidth)

	fmt.Fprintf(w, "┌%s┐\n", border)
	for _, l := range lines {
		fmt.Fprintf(w, "│ %s │\n", textwidth.Fit(l, innerWidth-2))
	}
	fmt.Fprintf(w, "└%s┘\n", border)
}

func renderColoredBanner(w io.Writer, address, hostname, label, color string) {
	lines := append(buildLines(address, hostname), fmt.Sprintf("  [%s]", tui.Plain(label)))
	innerWidth := maxDisplayWidth(lines) + 2
	border := strings.Repeat("═", innerWidth)

	fmt.Fprintf(w, "%s%s╔%s╗%s\n", color, ansiBold, border, ansiReset)
	for _, l := range lines {
		fmt.Fprintf(w, "%s%s║ %s ║%s\n", color, ansiBold, textwidth.Fit(l, innerWidth-2), ansiReset)
	}
	fmt.Fprintf(w, "%s%s╚%s╝%s\n", color, ansiBold, border, ansiReset)
}
