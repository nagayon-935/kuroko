package notifier

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/logstore"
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

// --- Discord ---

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

	// Attach the log file via multipart
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	pw, err := mw.CreateFormField("payload_json")
	if err != nil {
		return fmt.Errorf("creating payload_json field: %w", err)
	}
	if _, err := pw.Write(payloadJSON); err != nil {
		return fmt.Errorf("writing payload_json field: %w", err)
	}

	// The attachment is the decompressed text, so it drops a .gz suffix.
	fw, err := mw.CreateFormFile("files[0]", strings.TrimSuffix(filepath.Base(logPath), ".gz"))
	if err != nil {
		return fmt.Errorf("creating file field: %w", err)
	}
	if _, err := io.WriteString(fw, logContent); err != nil {
		return fmt.Errorf("writing file field: %w", err)
	}

	if err := mw.Close(); err != nil {
		return fmt.Errorf("closing multipart writer: %w", err)
	}

	req, err := http.NewRequest(http.MethodPost, d.WebhookURL, &buf)
	if err != nil {
		return withoutURL(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return doRequest(req)
}

func (d *discordNotifier) postEmbed(embed map[string]any) error {
	return postJSON(d.WebhookURL, map[string]any{"embeds": []any{embed}})
}

// --- Slack ---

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

// --- helpers ---

// maxAttachmentBytes keeps the Discord attachment below the webhook upload
// limit (10 MiB on most servers); longer logs keep their end.
const maxAttachmentBytes = 8 << 20

// slackExcerptBytes is how much of the end of the log a Slack message quotes.
const slackExcerptBytes = 2500

// readLogForSending returns the last max bytes of the text of the log at
// logPath, decompressing a .gz log, with credentials masked. The content
// leaves the machine, so it is masked even when redaction is off for the
// local log file.
//
// The log is streamed: it is masked from its first line, so a private key
// that begins before the kept tail is still recognised, but only the tail is
// held in memory however large the log is.
func readLogForSending(logPath string, max int) (string, error) {
	r, err := logstore.Open(logPath)
	if err != nil {
		return "", fmt.Errorf("reading log: %w", err)
	}
	defer r.Close()
	// One rune more than max, so truncate can tell the log was cut.
	tail := &tailBuffer{max: max + utf8.UTFMax}
	if err := logger.RedactTo(tail, r); err != nil {
		return "", fmt.Errorf("reading log: %w", err)
	}
	return truncate(string(tail.bytes()), max), nil
}

// tailBuffer is an io.Writer that keeps the last max bytes written to it.
type tailBuffer struct {
	max  int
	data []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	// Compact only once the buffer has doubled, so the copy is amortised.
	if len(t.data) > 2*t.max {
		t.data = append(t.data[:0], t.data[len(t.data)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) bytes() []byte {
	if len(t.data) > t.max {
		return t.data[len(t.data)-t.max:]
	}
	return t.data
}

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

// httpClient is used for all webhook requests. A bounded timeout prevents an
// unreachable or slow webhook from hanging session start/end indefinitely.
var httpClient = &http.Client{Timeout: 10 * time.Second}

// withoutURL drops the request URL from an HTTP client or URL parse error.
// A webhook URL carries its secret token, and these errors are printed to
// the terminal, where a screen share or a pasted transcript would leak it.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("webhook request failed: %w", urlErr.Err)
	}
	return err
}

func doRequest(req *http.Request) error {
	resp, err := httpClient.Do(req)
	if err != nil {
		return withoutURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned %d", resp.StatusCode)
	}
	return nil
}

func postJSON(webhookURL string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return withoutURL(err)
	}
	req.Header.Set("Content-Type", "application/json")
	return doRequest(req)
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

// truncate keeps the last max bytes of s, starting at a rune boundary.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	tail := s[len(s)-max:]
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return "...(truncated)...\n" + tail
}
