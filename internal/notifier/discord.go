package notifier

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type discordNotifier struct{ Config }

func (d *discordNotifier) NotifyStart(info SessionInfo) error {
	fields := []any{
		map[string]any{"name": "Command", "value": fmt.Sprintf("`%s`", d.command(info.Args)), "inline": false},
	}
	fields = append(fields, discordFields(d.details(info))...)
	embed := map[string]any{
		"title":       "kuroko — session started",
		"color":       0x3498db, // blue
		"description": "🔌 Connected",
		"fields":      fields,
		"timestamp":   time.Now().UTC().Format(time.RFC3339),
	}
	return d.postEmbed(embed)
}

func (d *discordNotifier) NotifyEnd(info SessionInfo, logPath string, exitCode int, duration time.Duration) error {
	color := 0x2ecc71 // green = success
	status := "✅ Success (exit 0)"
	if exitCode != 0 {
		color = 0xe74c3c // red = failure
		status = fmt.Sprintf("❌ Failed (exit %d)", exitCode)
	}

	embed := map[string]any{
		"title":       "kuroko — session ended",
		"color":       color,
		"description": status,
		"fields": slices.Concat(
			[]any{
				map[string]any{"name": "Command", "value": fmt.Sprintf("`%s`", d.command(info.Args)), "inline": true},
				map[string]any{"name": "Duration", "value": formatDuration(duration), "inline": true},
			},
			discordFields(d.details(info)),
			[]any{map[string]any{"name": "Log file", "value": filepath.Base(logPath), "inline": false}},
		),
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}

	if !d.IncludeLog {
		return d.postEmbed(embed)
	}
	logContent, err := readLogForSending(logPath, maxAttachmentBytes)
	if err != nil {
		return err
	}

	payloadJSON, err := json.Marshal(map[string]any{"embeds": []any{embed}})
	if err != nil {
		return err
	}
	// The attachment is the decompressed text, so it drops a .gz suffix.
	filename := strings.TrimSuffix(filepath.Base(logPath), ".gz")
	return postMultipart(d.WebhookURL, payloadJSON, filename, logContent)
}

func (d *discordNotifier) postEmbed(embed map[string]any) error {
	return postJSON(d.WebhookURL, map[string]any{"embeds": []any{embed}})
}
