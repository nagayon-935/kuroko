package hook

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	fn()
	os.Stderr = orig
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestWarnFailures(t *testing.T) {
	tests := []struct {
		name    string
		content *string
		want    string
	}{
		{name: "absent file stays silent"},
		{name: "empty file is removed silently", content: ptr("")},
		{name: "counts lines", content: ptr("t1 s1 1\nt2 s2 timeout\nt3 s3 canceled\n"), want: "3 post_session hook(s) failed since last run → ~/.kuroko/hooks.log"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), ".kuroko")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "hooks.failed")
			if tt.content != nil {
				if err := os.WriteFile(path, []byte(*tt.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			var err error
			out := captureStderr(t, func() { err = WarnFailures(dir) })

			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" && out != "" || !strings.Contains(out, tt.want) {
				t.Errorf("output = %q; want %q", out, tt.want)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("hooks.failed should be removed, stat error=%v", err)
			}
			if again := captureStderr(t, func() { err = WarnFailures(dir) }); err != nil || again != "" {
				t.Errorf("second call = %q, %v; want silence", again, err)
			}
		})
	}
}

func TestWarnFailuresMissingDirectory(t *testing.T) {
	if err := WarnFailures(filepath.Join(t.TempDir(), "absent")); err != nil {
		t.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }
