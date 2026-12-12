package session

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/nagayon-935/kuroko/internal/config"
)

type countingErrWriter struct {
	calls int
	err   error
}

func (c *countingErrWriter) Write(p []byte) (int, error) {
	c.calls++
	if c.err != nil {
		return 0, c.err
	}
	return len(p), nil
}

type shortWriter struct{ calls int }

func (s *shortWriter) Write(p []byte) (int, error) {
	s.calls++
	if len(p) == 0 {
		return 0, nil
	}
	return 1, nil // always short: never reports the full length written
}

func TestFailOpenWriterPassesThroughOnSuccess(t *testing.T) {
	var buf bytes.Buffer
	w := newFailOpenWriter(&buf)

	n, err := w.Write([]byte("hello"))
	if err != nil {
		t.Fatalf("Write() error = %v; want nil", err)
	}
	if n != 5 {
		t.Errorf("Write() n = %d; want 5", n)
	}
	if buf.String() != "hello" {
		t.Errorf("underlying data = %q; want %q", buf.String(), "hello")
	}
}

func TestFailOpenWriterSwallowsError(t *testing.T) {
	inner := &countingErrWriter{err: errors.New("disk full")}
	w := newFailOpenWriter(inner)

	n, err := w.Write([]byte("hello"))
	if err != nil {
		t.Fatalf("Write() error = %v; want nil (fail-open must swallow the error so io.MultiWriter keeps draining)", err)
	}
	if n != 5 {
		t.Errorf("Write() n = %d; want 5 (must report a full write to satisfy the io.Writer contract)", n)
	}
}

func TestFailOpenWriterStopsRetryingAfterFailure(t *testing.T) {
	inner := &countingErrWriter{err: errors.New("disk full")}
	w := newFailOpenWriter(inner)

	w.Write([]byte("a"))
	w.Write([]byte("b"))
	w.Write([]byte("c"))

	if inner.calls != 1 {
		t.Errorf("underlying Write called %d times; want 1 (should stop hammering a known-failed writer)", inner.calls)
	}
}

func TestFailOpenWriterTreatsShortWriteAsFailure(t *testing.T) {
	short := &shortWriter{}
	w := newFailOpenWriter(short)

	n, err := w.Write([]byte("hello"))
	if err != nil {
		t.Fatalf("Write() error = %v; want nil", err)
	}
	if n != 5 {
		t.Errorf("Write() n = %d; want 5", n)
	}
	if short.calls != 1 {
		t.Fatalf("underlying Write called %d times; want 1", short.calls)
	}

	w.Write([]byte("world"))
	if short.calls != 1 {
		t.Errorf("underlying Write called %d times after a short write; want 1 (a short write must be treated as failure)", short.calls)
	}
}

// failAfterNWriter succeeds until limit bytes have been written, then returns
// err on every subsequent write (or once a write would exceed limit).
type failAfterNWriter struct {
	limit   int
	written bytes.Buffer
	calls   int
	err     error
}

func (f *failAfterNWriter) Write(p []byte) (int, error) {
	f.calls++
	rem := f.limit - f.written.Len()
	if rem <= 0 {
		return 0, f.err
	}
	if len(p) > rem {
		f.written.Write(p[:rem])
		return rem, f.err
	}
	return f.written.Write(p)
}

// chunkedReader delivers data in fixed-size chunks so io.Copy issues multiple
// Write calls even for modest payloads.
type chunkedReader struct {
	data      []byte
	off       int
	chunkSize int
}

func (r *chunkedReader) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	n := min(len(p), r.chunkSize, len(r.data)-r.off)
	copy(p, r.data[r.off:r.off+n])
	r.off += n
	return n, nil
}

func TestDrainPTYContinuesLoggingWhenStdoutFails(t *testing.T) {
	cfg := &config.Config{LogDir: t.TempDir()}
	s, err := New(cfg, []string{"echo", "drain"})
	if err != nil {
		t.Fatalf("New(): %v", err)
	}

	var lines []string
	for i := 0; i < 64; i++ {
		lines = append(lines, "line-payload-0123456789abcdef")
	}
	payload := []byte(strings.Join(lines, "\n") + "\n")

	stdout := &failAfterNWriter{limit: 32, err: errors.New("broken stdout")}
	src := &chunkedReader{data: payload, chunkSize: 16}

	s.drainPTY(stdout, src)

	if err := s.log.Close(0); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	if src.off != len(payload) {
		t.Errorf("source consumed %d of %d bytes; want full drain", src.off, len(payload))
	}
	if stdout.calls != 3 {
		t.Errorf("stdout.Write called %d times; want 3 (2 succeeding chunks + 1 failing chunk, then silenced)", stdout.calls)
	}
	if s.logFailed.Load() {
		t.Errorf("logFailed = true; want false (stdout failure must not mark the log failed)")
	}
	data, err := os.ReadFile(s.log.Path)
	if err != nil {
		t.Fatalf("ReadFile(): %v", err)
	}
	if !bytes.Contains(data, payload) {
		t.Errorf("log missing full payload (got %d bytes total, payload %d bytes)", len(data), len(payload))
	}
}

func TestDrainPTYPreservesOrderAndTransparency(t *testing.T) {
	var order []string
	var stdoutBuf, logBuf bytes.Buffer
	stdout := &orderRecordingWriter{name: "stdout", order: &order, dst: &stdoutBuf}
	logW := &orderRecordingWriter{name: "log", order: &order, dst: &logBuf}

	s := &Session{}
	mw := io.MultiWriter(s.stdoutWriter(stdout), newFailOpenWriter(logW))
	src := &chunkedReader{data: []byte("hello world!"), chunkSize: 5}
	if _, err := io.Copy(mw, src); err != nil {
		t.Fatalf("io.Copy(): %v", err)
	}

	if stdoutBuf.String() != "hello world!" {
		t.Errorf("stdout = %q; want %q", stdoutBuf.String(), "hello world!")
	}
	if logBuf.String() != "hello world!" {
		t.Errorf("log = %q; want %q", logBuf.String(), "hello world!")
	}
	wantOrder := []string{"stdout", "log", "stdout", "log", "stdout", "log"}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Errorf("write order = %v; want %v", order, wantOrder)
	}
}

type orderRecordingWriter struct {
	name  string
	order *[]string
	dst   *bytes.Buffer
}

func (w *orderRecordingWriter) Write(p []byte) (int, error) {
	*w.order = append(*w.order, w.name)
	return w.dst.Write(p)
}

func TestDrainPTYChildExitsWhenStdoutFails(t *testing.T) {
	// Generate 256 KiB of output — far larger than the OS PTY buffer — so if
	// draining stops on a stdout write error, the child blocks forever.
	cmd := exec.Command("sh", "-c", `awk 'BEGIN{for(i=0;i<4096;i++) printf "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"}'`)
	ptmx, err := pty.Start(cmd)
	if err != nil {
		t.Skipf("no PTY available in this environment: %v", err)
	}
	defer ptmx.Close()

	cfg := &config.Config{LogDir: t.TempDir()}
	s, err := New(cfg, []string{"sh", "-c", "awk"})
	if err != nil {
		t.Fatalf("New(): %v", err)
	}

	stdout := &failAfterNWriter{limit: 64, err: errors.New("stdout EIO")}
	done := make(chan error, 1)
	go func() {
		s.drainPTY(stdout, ptmx)
		done <- cmd.Wait()
	}()

	select {
	case waitErr := <-done:
		if waitErr != nil {
			t.Fatalf("cmd.Wait() error = %v; want nil", waitErr)
		}
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		_ = ptmx.Close()
		t.Fatal("child hung because PTY stopped draining after stdout failed")
	}

	if err := s.log.Close(0); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	if s.logFailed.Load() {
		t.Errorf("logFailed = true; want false")
	}
	data, err := os.ReadFile(s.log.Path)
	if err != nil {
		t.Fatalf("ReadFile(): %v", err)
	}
	if got := bytes.Count(data, []byte(strings.Repeat("a", 64)+"\n")); got != 4096 {
		t.Errorf("logged %d of 4096 lines; want all 4096", got)
	}
}
