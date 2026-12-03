package notifier

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/nagayon-935/kuroko/internal/logger"
)

// Notifier sends session events to external services.
type Notifier interface {
	// NotifyStart is called immediately when a session begins.
	NotifyStart(info SessionInfo) error
	// NotifyEnd is called after the session exits, with the completed log file.
	NotifyEnd(info SessionInfo, logPath string, exitCode int, duration time.Duration) error
}

type Config struct {
	Type        string
	WebhookURL  string
	IncludeLog  bool
	IncludeArgs bool
}

func New(cfg Config) Notifier {
	switch cfg.Type {
	case "discord":
		return &discordNotifier{cfg}
	case "slack":
		return &slackNotifier{cfg}
	default:
		return &noopNotifier{}
	}
}

// --- noop ---

type noopNotifier struct{}

func (n *noopNotifier) NotifyStart(SessionInfo) error                           { return nil }
func (n *noopNotifier) NotifyEnd(SessionInfo, string, int, time.Duration) error { return nil }

func (cfg Config) command(args []string) string {
	if len(args) == 0 {
		return ""
	}
	if cfg.IncludeArgs {
		return redactCommand(strings.Join(args, " "))
	}
	return redactCommand(filepath.Base(args[0]))
}

// redactCommand masks credentials in a command line before it is sent.
func redactCommand(command string) string {
	return string(logger.RedactText([]byte(command)))
}

func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh %dm %ds", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}
