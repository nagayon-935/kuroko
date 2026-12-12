package logstore

import (
	"testing"
	"time"
)

func TestOrderKeyCompare(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	tests := []struct {
		name string
		a, b OrderKey
		want int
	}{
		{"started decides first", NewOrderKey(t0, t1, "z"), NewOrderKey(t1, t0, "a"), -1},
		{"identical timestamps fall to path", NewOrderKey(t0, t0, "a/x.log"), NewOrderKey(t0, t0, "b/x.log"), -1},
		{"modified breaks started tie", NewOrderKey(t0, t1, "z"), NewOrderKey(t0, t0, "a"), 1},
		{"missing header uses modified as started", NewOrderKey(time.Time{}, t1, "a"), NewOrderKey(t1, t1, "a"), 0},
		{"missing header older than headed", NewOrderKey(time.Time{}, t0, "a"), NewOrderKey(t1, t1, "a"), -1},
		{"nested path ties are lexical", NewOrderKey(t0, t0, "ssh/a/1.log"), NewOrderKey(t0, t0, "ssh/a/10.log"), -1},
		{"fully equal", NewOrderKey(t0, t0, "p"), NewOrderKey(t0, t0, "p"), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.a.Compare(tt.b)
			if (got < 0) != (tt.want < 0) || (got > 0) != (tt.want > 0) {
				t.Errorf("Compare = %d, want sign of %d", got, tt.want)
			}
			if rev := tt.b.Compare(tt.a); (rev < 0) != (tt.want > 0) || (rev > 0) != (tt.want < 0) {
				t.Errorf("reverse Compare = %d, not antisymmetric", rev)
			}
		})
	}
}

func TestNewOrderKeyFallsBackToModified(t *testing.T) {
	m := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	if k := NewOrderKey(time.Time{}, m, "p"); !k.Started.Equal(m) {
		t.Errorf("Started = %v, want %v", k.Started, m)
	}
}
