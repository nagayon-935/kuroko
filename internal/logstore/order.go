package logstore

import (
	"cmp"
	"time"
)

// OrderKey is the chronological sort key of a session log. Callers choose the
// Path representation (full path, relative name); it only breaks ties.
type OrderKey struct {
	Started  time.Time // session start; equals Modified when the log has no header
	Modified time.Time
	Path     string
}

// NewOrderKey builds a key, falling back to modified when started is zero.
func NewOrderKey(started, modified time.Time, path string) OrderKey {
	if started.IsZero() {
		started = modified
	}
	return OrderKey{Started: started, Modified: modified, Path: path}
}

// Compare orders by start time, then modification time, then path. It returns
// a negative number when a is older than b, zero when equal, positive otherwise.
func (a OrderKey) Compare(b OrderKey) int {
	return cmp.Or(
		a.Started.Compare(b.Started),
		a.Modified.Compare(b.Modified),
		cmp.Compare(a.Path, b.Path),
	)
}
