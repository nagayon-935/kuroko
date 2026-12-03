package notifier

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

type slackNotifier struct{ Config }

func (s *slackNotifier) NotifyStart(info SessionInfo) error {
	text := fmt.Sprintf("🔌 *kuroko* session started: `%s`", s.command(info.Args))
	if line := slackLine(s.details(info)); line != "" {
		text += "\n" + line
	}
	return postJSON(s.WebhookURL, map[string]string{"text": text})
}

func (s *slackNotifier) NotifyEnd(info SessionInfo, logPath string, exitCode int, duration time.Duration) error {
	icon := "✅"
	if exitCode != 0 {
		icon = "❌"
	}
	text := fmt.Sprintf("%s *kuroko* `%s` ended (exit %d, %s) — %s",
		icon, s.command(info.Args), exitCode, formatDuration(duration), filepath.Base(logPath))
	if line := slackLine(s.details(info)); line != "" {
		text += "\n" + line
	}
	if s.IncludeLog {
		logContent, err := readLogForSending(logPath, slackExcerptBytes)
		if err != nil {
			return err
		}
		// Keep literal backticks in the log from closing the code block early.
		excerpt := strings.ReplaceAll(logContent, "```", "``\u200b`")
		text += "\n```" + excerpt + "```"
	}
	return postJSON(s.WebhookURL, map[string]string{"text": text})
}
