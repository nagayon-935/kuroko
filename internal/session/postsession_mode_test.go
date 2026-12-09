package session

import (
	"syscall"
	"testing"
)

func TestPostSessionMode(t *testing.T) {
	const hup = 128 + int32(syscall.SIGHUP)
	tests := []struct {
		name   string
		mode   string
		signal int32
		want   string
	}{
		{"default stays sync", "", 0, "sync"},
		{"sync stays sync", "sync", 0, "sync"},
		{"sync on SIGINT stays sync", "sync", 128 + int32(syscall.SIGINT), "sync"},
		{"default switches on SIGHUP", "", hup, "async"},
		{"sync switches on SIGHUP", "sync", hup, "async"},
		{"async stays async", "async", 0, "async"},
		{"async on SIGHUP stays async", "async", hup, "async"},
		{"unknown mode passes through", "bogus", hup, "bogus"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := postSessionMode(tt.mode, tt.signal); got != tt.want {
				t.Errorf("postSessionMode(%q, %d) = %q; want %q", tt.mode, tt.signal, got, tt.want)
			}
		})
	}
}
