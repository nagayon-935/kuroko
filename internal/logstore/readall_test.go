package logstore

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func gzipMembers(t *testing.T, parts ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, p := range parts {
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write([]byte(p)); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func writeTempFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func withTrailer(data []byte, isize uint32) []byte {
	out := append([]byte(nil), data...)
	binary.LittleEndian.PutUint32(out[len(out)-4:], isize)
	return out
}

// variedLog returns n distinct lines so the gzip ratio stays well under the
// hint's maxDeflateRatio plausibility bound.
func variedLog(n int) string {
	var sb strings.Builder
	for i := range n {
		fmt.Fprintf(&sb, "%d: interface Gi0/%d changed state to %d\n", i*7919%1000003, i%48, i*31%97)
	}
	return sb.String()
}

func TestGzipSizeHintAcceptsOnlyPlausibleTrailers(t *testing.T) {
	body := variedLog(500)
	good := gzipMembers(t, body)
	tests := []struct {
		name string
		data []byte
		want int
	}{
		{"normal gzip", good, len(body)},
		{"zero trailer", withTrailer(good, 0), 0},
		{"trailer above max deflate ratio", withTrailer(good, uint32(maxDeflateRatio*len(good)+1)), 0},
		{"trailer above 1GiB", withTrailer(good, maxSizeHint+1), 0},
		{"shorter than 4 bytes", []byte{1, 2, 3}, 0},
		{"empty file", nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := openTemp(t, "x.log.gz", tt.data)
			if got := gzipSizeHint(f); got != tt.want {
				t.Errorf("gzipSizeHint = %d; want %d", got, tt.want)
			}
		})
	}
}

func openTemp(t *testing.T, name string, data []byte) *os.File {
	t.Helper()
	f, err := os.Open(writeTempFile(t, name, data))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestCapHintRejectsNonPositiveAndOversizedHints(t *testing.T) {
	tests := []struct {
		n    int64
		want int
	}{
		{-1, 0},
		{0, 0},
		{1, 1},
		{maxSizeHint, maxSizeHint},
		{maxSizeHint + 1, 0},
	}
	for _, tt := range tests {
		if got := capHint(tt.n); got != tt.want {
			t.Errorf("capHint(%d) = %d; want %d", tt.n, got, tt.want)
		}
	}
}

func TestSizeHintUsesTheOpenedFile(t *testing.T) {
	body := variedLog(500)
	tests := []struct {
		name     string
		filename string
		data     []byte
		want     int
	}{
		{"plain uses file size", "x.log", []byte(body), len(body)},
		{"empty plain has no hint", "x.log", nil, 0},
		{"gzip uses trailer", "x.log.gz", gzipMembers(t, body), len(body)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := Open(writeTempFile(t, tt.filename, tt.data))
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if got := sizeHint(r); got != tt.want {
				t.Errorf("sizeHint = %d; want %d", got, tt.want)
			}
		})
	}
	if got := sizeHint(strings.NewReader(body)); got != 0 {
		t.Errorf("sizeHint(non-file reader) = %d; want 0", got)
	}
}

func TestReadAllReturnsWholeLog(t *testing.T) {
	body := variedLog(500)
	tests := []struct {
		name     string
		filename string
		data     []byte
		want     string
		wantErr  bool
	}{
		{"plain", "x.log", []byte(body), body, false},
		{"empty plain", "x.log", nil, "", false},
		{"gzip hinted", "x.log.gz", gzipMembers(t, body), body, false},
		{"gzip multi-member", "x.log.gz", gzipMembers(t, "first\n", "second\n"), "first\nsecond\n", false},
		// A corrupted ISIZE is ignored as a hint but fails gzip's own check.
		{"gzip with corrupted trailer", "x.log.gz", withTrailer(gzipMembers(t, body), 0), "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ReadAll(writeTempFile(t, tt.filename, tt.data))
			if tt.wantErr {
				if err == nil {
					t.Errorf("ReadAll = %q, nil; want error", got)
				}
				return
			}
			if err != nil || string(got) != tt.want {
				t.Errorf("ReadAll = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestReadAllErrorsSayWhetherOpeningOrReadingFailed(t *testing.T) {
	dir := t.TempDir()
	corrupt := writeTempFile(t, "x.log.gz", withTrailer(gzipMembers(t, variedLog(50)), 0))
	tests := []struct {
		name       string
		path       string
		wantPrefix string
	}{
		{"missing file", filepath.Join(dir, "missing.log"), "opening log file: "},
		{"directory", dir, "opening log file: "},
		{"corrupt gzip body", corrupt, "reading log data: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ReadAll(tt.path)
			if err == nil || !strings.HasPrefix(err.Error(), tt.wantPrefix) {
				t.Errorf("ReadAll(%q) error = %v; want prefix %q", tt.path, err, tt.wantPrefix)
			}
		})
	}
}
