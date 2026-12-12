package session

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/nagayon-935/kuroko/internal/config"
	"github.com/nagayon-935/kuroko/internal/logger"
)

func writeBanner(w io.Writer, args []string, cfg *config.Config) {
	writeBannerFor(w, args, logger.ResolveTarget(args), cfg)
}

func TestBannerPlain(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{
		Banner: config.BannerConfig{Enabled: true},
	}
	writeBanner(&buf, []string{"ssh", "admin@router-a"}, cfg)
	out := buf.String()
	// Hostname must appear without the username.
	if !strings.Contains(out, "router-a") {
		t.Errorf("expected hostname in banner, got:\n%s", out)
	}
	// Username must NOT appear.
	if strings.Contains(out, "admin") {
		t.Errorf("expected no username in banner, got:\n%s", out)
	}
	// No ANSI color codes for plain banner.
	if strings.Contains(out, "\x1b[") {
		t.Errorf("expected no color codes in plain banner, got:\n%s", out)
	}
}

func TestBannerProductionRule(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{
		Banner: config.BannerConfig{
			Enabled: true,
			Rules: []config.BannerRule{
				{Match: "prod", Label: "PRODUCTION", Color: "red"},
			},
		},
	}
	writeBanner(&buf, []string{"ssh", "admin@core-prod-01"}, cfg)
	out := buf.String()
	if !strings.Contains(out, "PRODUCTION") {
		t.Errorf("expected PRODUCTION label in banner, got:\n%s", out)
	}
	if !strings.Contains(out, "\x1b[") {
		t.Errorf("expected ANSI color codes for PRODUCTION banner, got:\n%s", out)
	}
	// Hostname without username.
	if !strings.Contains(out, "core-prod-01") {
		t.Errorf("expected hostname in colored banner, got:\n%s", out)
	}
	if strings.Contains(out, "admin") {
		t.Errorf("expected no username in colored banner, got:\n%s", out)
	}
}

func TestBannerDisabled(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{
		Banner: config.BannerConfig{Enabled: false},
	}
	writeBanner(&buf, []string{"ssh", "admin@router"}, cfg)
	if buf.Len() > 0 {
		t.Errorf("expected no output when banner disabled, got:\n%s", buf.String())
	}
}

func TestBannerRuleNoMatch(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{
		Banner: config.BannerConfig{
			Enabled: true,
			Rules: []config.BannerRule{
				{Match: "prod", Label: "PRODUCTION", Color: "red"},
			},
		},
	}
	writeBanner(&buf, []string{"ssh", "admin@lab-router"}, cfg)
	out := buf.String()
	if strings.Contains(out, "PRODUCTION") {
		t.Errorf("expected no PRODUCTION label for non-matching target, got:\n%s", out)
	}
	if strings.Contains(out, "\x1b[") {
		t.Errorf("expected no color codes for non-matching target, got:\n%s", out)
	}
}

func TestBannerScreen(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{
		Banner: config.BannerConfig{Enabled: true},
	}
	writeBanner(&buf, []string{"screen", "/dev/ttyUSB0", "115200"}, cfg)
	out := buf.String()
	if !strings.Contains(out, "ttyUSB0") {
		t.Errorf("expected device name in banner, got:\n%s", out)
	}
}

func TestBannerCommandNoTarget(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{
		Banner: config.BannerConfig{Enabled: true},
	}
	writeBanner(&buf, []string{"bash"}, cfg)
	out := buf.String()
	if !strings.Contains(out, "bash") {
		t.Errorf("expected command name in banner, got:\n%s", out)
	}
}

func TestBannerIPLabel(t *testing.T) {
	// Hostname alias resolving to IP → line1: ホスト, line2: IPアドレス
	lines := buildLines("edgeSW03", "10.70.72.248")
	out := strings.Join(lines, "\n")
	if !strings.Contains(out, "IPアドレス") {
		t.Errorf("expected 'IPアドレス' label for resolved IP, got:\n%s", out)
	}
	if !strings.Contains(out, "ホスト") {
		t.Errorf("expected 'ホスト' label for hostname line, got:\n%s", out)
	}

	// IP direct → only IPアドレス line, no ホスト line.
	lines = buildLines("admin@10.70.72.248", "10.70.72.248")
	out = strings.Join(lines, "\n")
	if !strings.Contains(out, "IPアドレス") {
		t.Errorf("expected 'IPアドレス' label for IP direct, got:\n%s", out)
	}
	if strings.Contains(out, "ホスト") {
		t.Errorf("expected no 'ホスト' label for IP direct, got:\n%s", out)
	}
	if strings.Contains(out, "admin") {
		t.Errorf("expected no username for IP direct, got:\n%s", out)
	}

	// FQDN resolution → both lines labelled ホスト.
	lines = buildLines("gw-alias", "gateway.dc1.example.com")
	out = strings.Join(lines, "\n")
	if strings.Count(out, "ホスト") < 2 {
		t.Errorf("expected two 'ホスト' lines for FQDN resolution, got:\n%s", out)
	}

	// Resolved == typed → no second line.
	lines = buildLines("router-a", "router-a")
	if len(lines) != 1 {
		t.Errorf("expected 1 line when resolved==typed, got %d: %v", len(lines), lines)
	}
}

func TestIsIPAddress(t *testing.T) {
	ips := []string{"10.70.72.248", "192.168.1.1", "::1", "2001:db8::1"}
	for _, ip := range ips {
		if !isIPAddress(ip) {
			t.Errorf("isIPAddress(%q) = false, want true", ip)
		}
	}
	notIPs := []string{"router-a", "gateway.example.com", "", "hostname"}
	for _, s := range notIPs {
		if isIPAddress(s) {
			t.Errorf("isIPAddress(%q) = true, want false", s)
		}
	}
}

func TestBannerBorderAlignment(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{
		Banner: config.BannerConfig{Enabled: true},
	}
	writeBanner(&buf, []string{"ssh", "router-01"}, cfg)
	out := buf.String()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines in banner, got:\n%s", out)
	}
	// Top and bottom border should have same rune length (all ASCII box chars).
	top := []rune(lines[0])
	bot := []rune(lines[len(lines)-1])
	if len(top) != len(bot) {
		t.Errorf("banner top/bottom border length mismatch: %d vs %d\ntop: %s\nbot: %s",
			len(top), len(bot), lines[0], lines[len(lines)-1])
	}
}

func TestBannerSanitizesEscapeAndBidiChars(t *testing.T) {
	var buf bytes.Buffer
	cfg := &config.Config{
		Banner: config.BannerConfig{
			Enabled: true,
			Rules: []config.BannerRule{
				{Match: "prod", Label: "PROD\x1b]52;c;aGVsbG8=\x07\u202e", Color: "red"},
			},
		},
	}
	writeBanner(&buf, []string{"ssh", "admin@prod\x1b[2J\u202e-01"}, cfg)
	out := buf.String()
	if strings.Contains(out, "\x1b]52") || strings.Contains(out, "\x1b[2J") || strings.ContainsRune(out, '\u202e') {
		t.Errorf("banner did not strip terminal escape or bidi control characters: %q", out)
	}
}

func TestBannerEmptyMatchRuleSkipped(t *testing.T) {
	t.Run("falls through to plain banner", func(t *testing.T) {
		var buf bytes.Buffer
		cfg := &config.Config{
			Banner: config.BannerConfig{
				Enabled: true,
				Rules: []config.BannerRule{
					{Match: "", Label: "EMPTY", Color: "red"},
				},
			},
		}
		writeBanner(&buf, []string{"ssh", "admin@lab-router"}, cfg)
		out := buf.String()
		if strings.Contains(out, "EMPTY") {
			t.Errorf("empty Match rule should be skipped, got:\n%s", out)
		}
		if strings.Contains(out, "\x1b[") {
			t.Errorf("expected plain banner without ANSI color, got:\n%s", out)
		}
	})

	t.Run("falls through to next matching rule", func(t *testing.T) {
		var buf bytes.Buffer
		cfg := &config.Config{
			Banner: config.BannerConfig{
				Enabled: true,
				Rules: []config.BannerRule{
					{Match: "", Label: "EMPTY", Color: "red"},
					{Match: "stg", Label: "STAGING", Color: "yellow"},
				},
			},
		}
		writeBanner(&buf, []string{"ssh", "admin@stg-router"}, cfg)
		out := buf.String()
		if strings.Contains(out, "EMPTY") {
			t.Errorf("empty Match rule should be skipped, got:\n%s", out)
		}
		if !strings.Contains(out, "STAGING") {
			t.Errorf("expected next matching rule STAGING, got:\n%s", out)
		}
	})
}
