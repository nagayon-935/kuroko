// Package hook runs post-session commands and records their results.
package hook

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Info describes the wrapped session, using the metadata written to its log.
type Info struct {
	LogPath, SessionID, Case, Operator string
	Command, Target, Mode              string
	ExitCode                           int
	LogIncomplete                      bool
	Duration                           time.Duration
}

func (i Info) env() []string {
	incomplete := "0"
	if i.LogIncomplete {
		incomplete = "1"
	}
	values := map[string]string{
		"KUROKO_LOG_PATH":       i.LogPath,
		"KUROKO_SESSION_ID":     i.SessionID,
		"KUROKO_CASE":           i.Case,
		"KUROKO_OPERATOR":       i.Operator,
		"KUROKO_COMMAND":        filepath.Base(i.Command),
		"KUROKO_TARGET":         i.Target,
		"KUROKO_EXIT_CODE":      strconv.Itoa(i.ExitCode),
		"KUROKO_LOG_INCOMPLETE": incomplete,
		"KUROKO_DURATION_SEC":   strconv.FormatInt(int64(i.Duration/time.Second), 10),
		"KUROKO_HOOK_MODE":      i.Mode,
	}
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if _, overridden := values[key]; !overridden && key != "KUROKO_WEBHOOK_URL" && !strings.HasPrefix(key, supervisorPrefix) {
			env = append(env, entry)
		}
	}
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	return env
}
