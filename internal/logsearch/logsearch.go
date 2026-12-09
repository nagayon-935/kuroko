// Package logsearch greps across all saved kuroko logs, plain and gzip.
package logsearch

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/nagayon-935/kuroko/internal/logstore"
)

// MaxLineBytes caps how much of a single line is examined. Longer lines are
// deliberately truncated to this length (the remainder is skipped, not
// matched); the line still counts as one line for numbering.
const MaxLineBytes = 1 << 20

// MaxMatchTextBytes caps Match.Text. Collect can hold thousands of matches
// and callers only show a one-row preview, so the stored text is cut here
// (at a rune boundary) instead of keeping up to MaxLineBytes per match.
const MaxMatchTextBytes = 1024

// scanBufSize sizes the reusable buffered reader shared across searched files.
const scanBufSize = 64 * 1024

// Options tunes Search.
type Options struct {
	// FilesOnly prints only the relative path of each log with a match.
	FilesOnly bool
	// Case, when non-empty, restricts the search to logs whose header Case
	// equals it exactly. Logs without a Case line never match.
	Case string
}

// Result summarises a Search.
type Result struct {
	// Matched is true if any log had a match.
	Matched bool
	// Skipped counts logs that could not be read and were skipped.
	Skipped int
	// Capped is set by Collect when more matches existed than its limit.
	Capped bool
}

// Search scans every log under dir for re and writes matches to out as
// <relative path>:<line>:<text>, in relative-path order. Logs that cannot be
// read are reported on warn and skipped. It reports whether anything matched and how many logs were skipped.
func Search(dir string, re *regexp.Regexp, opt Options, out, warn io.Writer) (Result, error) {
	br := bufio.NewReaderSize(nil, scanBufSize)
	return scanLogs(dir, opt.Case, warn, func(f logstore.LogFile) (bool, bool, error) {
		ok, err := searchFile(br, f, re, opt, out)
		return ok, false, err
	})
}

// Match is one matching line found by Collect.
type Match struct {
	// Path is the absolute path of the log.
	Path string
	// RelativePath is the path relative to the searched directory, as
	// Search prints it.
	RelativePath string
	// Line is the 1-based line number in the raw (decompressed) log.
	Line int
	// Text is the line as Search prints it (truncated to MaxLineBytes, with
	// the line terminator and one trailing CR removed), further cut to at
	// most MaxMatchTextBytes without splitting a UTF-8 rune.
	Text string
}

// Collect scans the logs exactly as Search does (same order, line numbering,
// truncation and metadata skipping) but returns the matches instead of
// printing them. A limit above zero stops the scan once more than limit
// matches exist: the first limit are returned and Result.Capped is set.
func Collect(dir string, re *regexp.Regexp, limit int, warn io.Writer) ([]Match, Result, error) {
	return CollectOpt(dir, re, limit, Options{}, warn)
}

// CollectOpt is Collect with Options; only Options.Case applies.
func CollectOpt(dir string, re *regexp.Regexp, limit int, opt Options, warn io.Writer) ([]Match, Result, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, Result{}, err
	}
	br := bufio.NewReaderSize(nil, scanBufSize)
	var matches []Match
	var capped bool
	res, err := scanLogs(absDir, opt.Case, warn, func(f logstore.LogFile) (bool, bool, error) {
		matched, err := scanFile(br, f.Path, re, func(n int, text []byte) (bool, error) {
			if limit > 0 && len(matches) >= limit {
				capped = true
				return true, nil
			}
			matches = append(matches, Match{Path: f.Path, RelativePath: f.RelativePath, Line: n, Text: truncateText(text)})
			return false, nil
		})
		return matched, capped, err
	})
	res.Capped = capped
	return matches, res, err
}

// truncateText returns a copy of text of at most MaxMatchTextBytes bytes,
// backing off to a rune boundary so a multi-byte rune is never split. The
// copy keeps the result from retaining the caller's buffer.
func truncateText(text []byte) string {
	if len(text) <= MaxMatchTextBytes {
		return string(text)
	}
	cut := MaxMatchTextBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return string(text[:cut])
}

// scanLogs runs scan over every log under dir in relative-path order. scan
// reports whether the log had a match and whether the whole search should
// stop. Unreadable logs are warned about and skipped; writeError aborts.
func scanLogs(dir, caseID string, warn io.Writer, scan func(logstore.LogFile) (matched, stop bool, err error)) (Result, error) {
	files, err := logstore.ListLogFiles(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return Result{}, nil // no log directory yet means no logs
	}
	if err != nil {
		return Result{}, err
	}
	slices.SortFunc(files, func(a, b logstore.LogFile) int { return cmp.Compare(a.RelativePath, b.RelativePath) })

	var res Result
	for _, f := range files {
		var ok, stop bool
		err := error(nil)
		if caseID != "" {
			var in bool
			in, err = hasCase(f.Path, caseID)
			if err == nil && !in {
				continue
			}
		}
		if err == nil {
			ok, stop, err = scan(f)
		}
		if ok {
			res.Matched = true
		}
		var we writeError
		if errors.As(err, &we) {
			return res, err
		}
		if err != nil {
			res.Skipped++
			if _, werr := fmt.Fprintf(warn, "warning: skipping %s: %v\n", f.RelativePath, err); werr != nil {
				return res, fmt.Errorf("writing warning: %w", werr)
			}
		}
		if stop {
			break
		}
	}
	return res, nil
}

// hasCase reports whether the log header at path records the given case ID.
func hasCase(path, caseID string) (bool, error) {
	s, err := logstore.ReadHeader(path)
	if err != nil {
		return false, err
	}
	return s.Case == caseID, nil
}

// writeError marks failures of the output writer, which must abort the search
// (unlike unreadable logs, which are skipped).
type writeError struct{ err error }

func (e writeError) Error() string { return "writing output: " + e.err.Error() }
func (e writeError) Unwrap() error { return e.err }

func searchFile(br *bufio.Reader, f logstore.LogFile, re *regexp.Regexp, opt Options, out io.Writer) (bool, error) {
	return scanFile(br, f.Path, re, func(n int, line []byte) (bool, error) {
		if opt.FilesOnly {
			if _, werr := fmt.Fprintln(out, f.RelativePath); werr != nil {
				return true, writeError{werr}
			}
			return true, nil
		}
		if _, werr := fmt.Fprintf(out, "%s:%d:%s\n", f.RelativePath, n, line); werr != nil {
			return true, writeError{werr}
		}
		return false, nil
	})
}

// scanFile calls visit for every non-metadata line of the log at path that
// matches re, with its 1-based number and text (valid for the duration of the
// visit call). visit returns true to stop scanning this log; an error from it
// ends the scan and is returned as is. It reports whether any line matched.
func scanFile(br *bufio.Reader, path string, re *regexp.Regexp, visit func(n int, line []byte) (done bool, err error)) (bool, error) {
	r, err := logstore.Open(path)
	if err != nil {
		return false, err
	}
	defer r.Close()

	br.Reset(r)
	var longBuf []byte
	matched := false
	for n := 1; ; n++ {
		var line []byte
		var err error
		line, longBuf, err = readLine(br, longBuf)
		if len(line) > 0 || err == nil {
			if !logstore.IsCommandMeta(line) && re.Match(line) {
				matched = true
				done, verr := visit(n, line)
				if verr != nil {
					return true, verr
				}
				if done {
					return true, nil
				}
			}
		}
		if err == io.EOF {
			return matched, nil
		}
		if err != nil {
			return matched, fmt.Errorf("reading: %w", err)
		}
	}
}

func trimEOL(b []byte) []byte {
	return bytes.TrimSuffix(bytes.TrimSuffix(b, []byte("\n")), []byte("\r"))
}

// readLine returns the next line without its newline (and without a trailing
// carriage return), truncated to MaxLineBytes. Lines that fit in br's buffer
// alias br directly (zero allocations); lines spanning multiple chunks use
// longBuf. It returns io.EOF together with any final unterminated line.
func readLine(br *bufio.Reader, longBuf []byte) ([]byte, []byte, error) {
	chunk, err := br.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		if len(chunk) > MaxLineBytes {
			chunk = chunk[:MaxLineBytes]
		}
		return trimEOL(chunk), longBuf, err
	}

	longBuf = append(longBuf[:0], chunk[:min(len(chunk), MaxLineBytes)]...)
	for {
		chunk, err = br.ReadSlice('\n')
		if room := MaxLineBytes - len(longBuf); room > 0 {
			longBuf = append(longBuf, chunk[:min(len(chunk), room)]...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return trimEOL(longBuf), longBuf, err
	}
}
