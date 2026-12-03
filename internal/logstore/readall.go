package logstore

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

// ReadAll returns the whole text of the plain or gzip log at path.
//
// The buffer is preallocated from a size hint taken from the already opened
// file (see sizeHint), avoiding the doubling growth (and the transient ~2x
// memory) of io.ReadAll. The hint is only an estimate: if the log grows while
// reading, the buffer simply grows; if it shrinks, the shorter data is
// returned.
func ReadAll(path string) ([]byte, error) {
	r, err := Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening log file: %w", err)
	}
	defer r.Close()
	data, err := readAllHinted(r, sizeHint(r))
	if err != nil {
		return nil, fmt.Errorf("reading log data: %w", err)
	}
	return data, nil
}

func readAllHinted(r io.Reader, hint int) ([]byte, error) {
	var buf bytes.Buffer
	if hint > 0 {
		buf.Grow(hint + bytes.MinRead)
	}
	if _, err := buf.ReadFrom(r); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// maxSizeHint caps the preallocation a hint can request, whether it comes
// from a (possibly crafted) gzip trailer or from a huge plain file.
const maxSizeHint = 1 << 30

// sizeHint estimates the text size of r as returned by Open: the file size
// for a plain log, or the gzip trailer for a compressed one. It inspects the
// same open file descriptor that is about to be read, so the hint cannot
// describe a different file swapped in at the path. It returns 0 when there
// is no usable estimate.
func sizeHint(r io.Reader) int {
	switch f := r.(type) {
	case *gzipLog:
		return gzipSizeHint(f.file)
	case *os.File:
		info, err := f.Stat()
		if err != nil {
			return 0
		}
		return capHint(info.Size())
	default:
		return 0
	}
}

// capHint returns n when it is a usable preallocation size, else 0.
func capHint(n int64) int {
	if n <= 0 || n > maxSizeHint {
		return 0
	}
	return int(n)
}

// maxDeflateRatio is deflate's theoretical maximum compression ratio (about
// 1032:1), so a larger ISIZE cannot belong to the file it was read from.
const maxDeflateRatio = 1032

// gzipSizeHint returns the decompressed size recorded in the trailing ISIZE
// field of gzip file f, or 0 when it is unavailable or implausible. ISIZE is
// the size mod 2^32 of the last member only, so it is just a hint: it must be
// positive, at most maxDeflateRatio times the compressed size and at most
// maxSizeHint. ReadAt leaves f's read offset untouched. Any error means
// "no hint".
func gzipSizeHint(f *os.File) int {
	info, err := f.Stat()
	if err != nil || info.Size() < 4 {
		return 0
	}
	var tail [4]byte
	if _, err := f.ReadAt(tail[:], info.Size()-4); err != nil {
		return 0
	}
	n := int64(binary.LittleEndian.Uint32(tail[:]))
	if n > maxDeflateRatio*info.Size() {
		return 0
	}
	return capHint(n)
}
