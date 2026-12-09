package sessionmeta

import (
	"regexp"
	"testing"
	"time"
)

func TestNewID(t *testing.T) {
	valid := regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)
	for _, tt := range []struct {
		ms     int64
		prefix string
	}{
		{0, "0000000000"},
		{1469918176755, "01ARYZ6SFK"},
		{1<<48 - 1, "7ZZZZZZZZZ"},
	} {
		start := time.UnixMilli(tt.ms)
		id := NewID(start)
		if !valid.MatchString(id) || id[:10] != tt.prefix {
			t.Errorf("NewID(%d) = %q, want ULID starting with %s", tt.ms, id, tt.prefix)
		}
		if id == NewID(start) {
			t.Errorf("duplicate ID at %d", tt.ms)
		}
	}
}
