package hook

import (
	"strings"
	"testing"
	"time"
)

func TestEnvironment(t *testing.T) {
	info := Info{
		LogPath: "/logs/s.log.gz", SessionID: "session-id", Case: "INC-1",
		Operator: "op@host", Command: "/usr/bin/ssh", Target: "edge01",
		ExitCode: 17, LogIncomplete: true, Duration: 3500 * time.Millisecond, Mode: "sync",
	}
	want := map[string]string{
		"KUROKO_LOG_PATH": "/logs/s.log.gz", "KUROKO_SESSION_ID": "session-id",
		"KUROKO_CASE": "INC-1", "KUROKO_OPERATOR": "op@host",
		"KUROKO_COMMAND": "ssh", "KUROKO_TARGET": "edge01", "KUROKO_EXIT_CODE": "17",
		"KUROKO_LOG_INCOMPLETE": "1", "KUROKO_DURATION_SEC": "3", "KUROKO_HOOK_MODE": "sync",
	}
	for key := range want {
		t.Setenv(key, "old")
	}
	t.Setenv("KUROKO_WEBHOOK_URL", "private")
	t.Setenv("HOOK_TOKEN", "value=with=equals")
	want["HOOK_TOKEN"] = "value=with=equals"
	got := make(map[string]string)
	for _, entry := range info.env() {
		key, value, _ := strings.Cut(entry, "=")
		if _, dup := got[key]; dup {
			t.Fatalf("duplicate key %s", key)
		}
		got[key] = value
	}
	if _, ok := got["KUROKO_WEBHOOK_URL"]; ok {
		t.Error("inherited webhook URL")
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %q, want %q", key, got[key], value)
		}
	}
}
