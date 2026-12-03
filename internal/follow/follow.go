// Package follow streams a kuroko session log to a writer like `tail -f`,
// stopping once the session footer shows the log is complete.
package follow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/nagayon-935/kuroko/internal/logstore"
)

// DefaultInterval is how often the file is polled for appended bytes.
const DefaultInterval = 200 * time.Millisecond

// Options tunes Follow.
type Options struct {
	// Interval is the polling interval; DefaultInterval when <= 0.
	Interval time.Duration
}

// Follow writes the log at path to w from the beginning, then keeps writing
// appended bytes until one of these end conditions, all with a nil error:
//   - the complete session footer has been seen (the footer is written in one
//     piece and ends with a newline, so a footer without its final newline is
//     still being written and is waited for);
//   - ctx is cancelled (also while catching up on a large log);
//   - the plain file disappeared (for example replaced by <name>.gz), the path
//     now names a different file, or the file was truncated. For the first two
//     the still-open file is drained one last time first.
//
// Gzip logs are always complete and are copied once.
func Follow(ctx context.Context, path string, w io.Writer, opt Options) error {
	interval := opt.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	if strings.HasSuffix(path, ".gz") {
		return copyAll(ctx, path, w)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening log: %w", err)
	}
	defer f.Close()

	d := &drainer{ctx: ctx, f: f, w: w, buf: make([]byte, 32*1024)}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		// Drain everything currently available before deciding anything.
		if err := d.drain(); err != nil || ctx.Err() != nil {
			return err
		}
		if d.footerComplete() {
			return nil
		}
		done, err := d.gone(path)
		if err != nil || done {
			return err
		}
		timer.Reset(interval)
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
	}
}

// drainer copies a file to w while remembering what it has read.
type drainer struct {
	ctx   context.Context
	f     *os.File
	w     io.Writer
	buf   []byte
	tail  []byte // last logstore.MetadataWindow bytes, for footer detection
	total int64  // bytes read so far
}

// drain copies bytes to EOF. It stops early, without error, when ctx is
// cancelled; callers check ctx.Err() afterwards.
func (d *drainer) drain() error {
	return streamChunks(d.ctx, d.f, d.w, d.buf, "reading log", "writing output", func(chunk []byte) {
		d.total += int64(len(chunk))
		d.tail = logstore.AppendTail(d.tail, chunk)
	})
}

// footerComplete reports whether the stream ends with a whole footer. The
// footer's last line is "# Exit    : <n>\n"; without the newline the exit
// code may still be missing digits.
func (d *drainer) footerComplete() bool {
	return logstore.FooterOffset(d.tail) < len(d.tail) && bytes.HasSuffix(d.tail, []byte("\n"))
}

// gone reports whether following should end because the file at path was
// removed, replaced or truncated, draining the open file once more where
// bytes may still be unread.
func (d *drainer) gone(path string) (bool, error) {
	fi, err := d.f.Stat()
	if err != nil {
		return false, fmt.Errorf("checking log: %w", err)
	}
	if fi.Size() < d.total {
		return true, nil // truncated: the offset points past the new end
	}
	pi, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist) || (err == nil && !os.SameFile(fi, pi)):
		return true, d.drain()
	case err != nil:
		return false, fmt.Errorf("checking log path: %w", err)
	}
	return false, nil
}

// copyAll streams a complete (gzip) log to w in chunks, stopping early and
// without error when ctx is cancelled. Unlike drainer it keeps no footer
// state, because a gzip log is only written once the session has ended.
func copyAll(ctx context.Context, path string, w io.Writer) error {
	r, err := logstore.Open(path)
	if err != nil {
		return fmt.Errorf("opening log: %w", err)
	}
	defer r.Close()
	return streamChunks(ctx, r, w, make([]byte, 32*1024), "copying log", "copying log", nil)
}

func streamChunks(ctx context.Context, r io.Reader, w io.Writer, buf []byte, readOp, writeOp string, onChunk func([]byte)) error {
	for ctx.Err() == nil {
		n, rerr := r.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			written, werr := w.Write(chunk)
			if werr != nil {
				return fmt.Errorf("%s: %w", writeOp, werr)
			}
			if written != n {
				return fmt.Errorf("%s: %w", writeOp, io.ErrShortWrite)
			}
			if onChunk != nil {
				onChunk(chunk)
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return fmt.Errorf("%s: %w", readOp, rerr)
		}
	}
	return nil
}
