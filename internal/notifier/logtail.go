package notifier

import (
	"fmt"
	"unicode/utf8"

	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/logstore"
)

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
