package notifier

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// SessionInfo describes the session a notification is about.
type SessionInfo struct {
	Args      []string // the wrapped command line
	Target    string   // destination as typed, without user@ (e.g. "edgeSW04"); "" when none
	Address   string   // resolved address (ssh_config HostName); "" when none
	User      string   // login user on the target; sent only with IncludeArgs
	Operator  string   // local user and short hostname
	SessionID string
	Case      string
}

// detail is one labelled value shown in a notification.
type detail struct{ name, value string }

// maxDetailRunes bounds each value so a pathological argument cannot bloat
// a notification.
const maxDetailRunes = 128

// details returns the labelled session values to send, in display order.
// Target, Address and Operator are always sent; the login user is part of
// the command line and follows IncludeArgs.
func (cfg Config) details(info SessionInfo) []detail {
	var out []detail
	add := func(name, value string) {
		if v := cleanDetail(value); v != "" {
			out = append(out, detail{name, v})
		}
	}
	add("Target", info.Target)
	add("Address", info.Address)
	if cfg.IncludeArgs {
		add("User", info.User)
	}
	add("Operator", info.Operator)
	add("Session", info.SessionID)
	add("Case", info.Case)
	return out
}

// cleanDetail makes a value safe to place inside a Discord or Slack inline
// code span: control characters are dropped, backticks (which would close
// the span) are replaced, and the length is bounded.
func cleanDetail(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r == utf8.RuneError || unicode.IsControl(r) {
			continue
		}
		if r == '`' {
			r = '\''
		}
		if n == maxDetailRunes {
			b.WriteRune('…')
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// discordFields renders details as inline embed fields.
func discordFields(ds []detail) []any {
	fields := make([]any, 0, len(ds))
	for _, d := range ds {
		fields = append(fields, map[string]any{"name": d.name, "value": "`" + d.value + "`", "inline": true})
	}
	return fields
}

// slackLine renders details as one line, e.g. "Target: `sw1` · Operator: `ryu`".
func slackLine(ds []detail) string {
	parts := make([]string, len(ds))
	for i, d := range ds {
		parts[i] = d.name + ": `" + d.value + "`"
	}
	return strings.Join(parts, " · ")
}
