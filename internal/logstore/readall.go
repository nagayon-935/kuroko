package logstore

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"strings"
)

// ReadAll returns the whole text of the plain or gzip log at path.
//
// The buffer is preallocated from a size hint (see sizeHint), avoiding the
// doubling growth (and the transient ~2x memory) of io.ReadAll. The hint is
// only an estimate: if the log grows while reading, the buffer simply grows;
// if it shrinks, the shorter data is returned.
func ReadAll(path string) ([]byte, error) {
	r, err := Open(path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return readAllHinted(r, sizeHint(path))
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

// sizeHint estimates the decompressed size of the log at path: the file size
// for a plain log, or the gzip trailer for a compressed one (decided the same
// way as Open). It returns 0 when there is no usable estimate.
func sizeHint(path string) int {
	if strings.HasSuffix(path, ".gz") {
		return gzipSizeHint(path)
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 0 {
		return int(info.Size())
	}
	return 0
}

// maxDeflateRatio is deflate's theoretical maximum compression ratio (about
// 1032:1), so a larger ISIZE cannot belong to the file it was read from.
const maxDeflateRatio = 1032

// maxSizeHint caps the preallocation a (possibly crafted) trailer can request.
const maxSizeHint = 1 << 30

// gzipSizeHint returns the decompressed size recorded in the trailing ISIZE
// field of the gzip file at path, or 0 when it is unavailable or implausible.
// ISIZE is the size mod 2^32 of the last member only, so it is just a hint:
// it must be positive, at most maxDeflateRatio times the compressed size and
// at most maxSizeHint. Any error means "no hint".
func gzipSizeHint(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() < 4 {
		return 0
	}
	var tail [4]byte
	if _, err := f.ReadAt(tail[:], info.Size()-4); err != nil {
		return 0
	}
	n := int64(binary.LittleEndian.Uint32(tail[:]))
	if n <= 0 || n > maxDeflateRatio*info.Size() || n > maxSizeHint {
		return 0
	}
	return int(n)
}
