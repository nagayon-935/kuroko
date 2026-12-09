package logstore

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"
)

// MetadataWindow bounds how many leading/trailing bytes are inspected for
// session header and footer metadata.
const MetadataWindow = 8192

// Open reads plain or gzip logs through the same interface.
func Open(path string) (io.ReadCloser, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular log file: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(path, ".gz") {
		return f, nil
	}
	gr, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("reading gzip: %w", err)
	}
	return &gzipLog{Reader: gr, file: f}, nil
}

type gzipLog struct {
	*gzip.Reader
	file *os.File
}

func (g *gzipLog) Close() error { return errors.Join(g.Reader.Close(), g.file.Close()) }

// headerComment returns the gzip header comment of the first member.
func (g *gzipLog) headerComment() string { return g.Header.Comment }

const (
	summaryCommentPrefix = "kuroko-summary ended="
	summaryCommentExit   = " exit="
	// maxSummaryComment bounds untrusted comment input; a valid comment is
	// well under 100 bytes.
	maxSummaryComment = 128
)

// parseSummaryComment parses the footer data stored in a gzip header comment:
//
//	kuroko-summary ended=<RFC3339Nano time> exit=<decimal exit code>
//
// The comment is untrusted input, so anything that deviates from the format
// yields ok=false and the caller falls back to reading the footer itself.
func parseSummaryComment(comment string) (ended time.Time, exit int, ok bool) {
	if len(comment) > maxSummaryComment {
		return time.Time{}, 0, false
	}
	rest, found := strings.CutPrefix(comment, summaryCommentPrefix)
	if !found {
		return time.Time{}, 0, false
	}
	endedStr, exitStr, found := strings.Cut(rest, summaryCommentExit)
	if !found {
		return time.Time{}, 0, false
	}
	ended, err := time.Parse(time.RFC3339Nano, endedStr)
	if err != nil {
		return time.Time{}, 0, false
	}
	exit, err = strconv.Atoi(exitStr)
	if err != nil || strconv.Itoa(exit) != exitStr {
		return time.Time{}, 0, false
	}
	return ended, exit, true
}

// Summary is read from the session header and footer, rather than from
// filesystem modification times, which change when logs are copied.
type Summary struct {
	Started   time.Time
	Ended     time.Time
	Command   string
	Target    string
	SessionID string
	Operator  string
	Case      string
	ExitCode  *int
}

func (s Summary) Duration() time.Duration {
	if s.Started.IsZero() || s.Ended.Before(s.Started) {
		return 0
	}
	return s.Ended.Sub(s.Started)
}

var (
	headerTitleBytes  = []byte(HeaderTitle)
	headerEndPrefix   = []byte("# ---")
	footerMarker      = []byte("\n# " + SeparatorRule + "\n# Ended   : ")
	footerEndedPrefix = []byte("# Ended   : ")
	footerExitPrefix  = []byte("# Exit    : ")
)

func parseHeader(data []byte) Summary {
	var s Summary
	firstLine, rest, _ := bytes.Cut(data, []byte{'\n'})
	if !bytes.Equal(bytes.TrimSpace(firstLine), headerTitleBytes) {
		return s
	}
	for len(rest) > 0 {
		var line []byte
		line, rest, _ = bytes.Cut(rest, []byte{'\n'})
		if len(line) == 0 || bytes.HasPrefix(line, headerEndPrefix) {
			break
		}
		key, value, ok := bytes.Cut(line, []byte{':'})
		if !ok {
			continue
		}
		valStr := string(bytes.TrimSpace(value))
		switch string(bytes.TrimSpace(key)) {
		case "# Started":
			s.Started, _ = time.Parse(time.RFC3339Nano, valStr)
		case "# Command":
			s.Command = valStr
		case "# Target":
			s.Target = valStr
		case "# Session":
			s.SessionID = valStr
		case "# Operator":
			s.Operator = valStr
		case "# Case":
			s.Case = valStr
		}
	}
	return s
}

// FooterOffset returns the start of a complete session footer, or len(data)
// for an unfinished/plain log. Body output that merely resembles metadata
// is not interpreted as a footer unless it terminates the log.
func FooterOffset(data []byte) int {
	off, _, _, _ := parseFooter(data)
	return off
}

func parseFooter(data []byte) (offset int, ended time.Time, exitCode int, ok bool) {
	i := bytes.LastIndex(data, footerMarker)
	if i < 0 {
		return len(data), time.Time{}, 0, false
	}
	_, rest, ok1 := bytes.Cut(bytes.TrimSpace(data[i:]), []byte{'\n'})
	endedLine, exitLine, ok2 := bytes.Cut(rest, []byte{'\n'})
	if !ok1 || !ok2 || bytes.IndexByte(exitLine, '\n') >= 0 {
		return len(data), time.Time{}, 0, false
	}
	endedBytes, ok := bytes.CutPrefix(endedLine, footerEndedPrefix)
	if !ok {
		return len(data), time.Time{}, 0, false
	}
	exitBytes, ok := bytes.CutPrefix(exitLine, footerExitPrefix)
	if !ok {
		return len(data), time.Time{}, 0, false
	}
	ended, err := time.Parse(time.RFC3339Nano, string(bytes.TrimSpace(endedBytes)))
	if err != nil {
		return len(data), time.Time{}, 0, false
	}
	exitCode, err = strconv.Atoi(string(bytes.TrimSpace(exitBytes)))
	if err != nil {
		return len(data), time.Time{}, 0, false
	}
	return i, ended, exitCode, true
}

// ReadHeader returns only the fields recorded in the log header (it never
// reads the footer), so it is cheap for plain and gzip logs alike.
func ReadHeader(path string) (Summary, error) {
	r, err := Open(path)
	if err != nil {
		return Summary{}, err
	}
	defer r.Close()
	head, err := io.ReadAll(io.LimitReader(r, MetadataWindow))
	if err != nil {
		return Summary{}, err
	}
	return parseHeader(head), nil
}

func ReadSummary(path string) (Summary, error) {
	r, err := Open(path)
	if err != nil {
		return Summary{}, err
	}
	defer r.Close()
	return readSummary(r)
}

// RotationMetadata identifies a session on the open file and reports whether it
// finished. Unmarked archives are kept without decompressing their contents.
func RotationMetadata(f *os.File) (identified, finished bool) {
	if strings.HasSuffix(f.Name(), ".gz") {
		gr, err := gzip.NewReader(f)
		if err != nil {
			return false, false
		}
		defer gr.Close()
		marked := strings.HasPrefix(gr.Comment, summaryCommentPrefix)
		return marked, marked
	}
	s, err := readSummary(f)
	return err == nil && (s.Command != "" || !s.Started.IsZero()), s.ExitCode != nil
}

func readSummary(r io.Reader) (Summary, error) {
	head, err := io.ReadAll(io.LimitReader(r, MetadataWindow))
	if err != nil {
		return Summary{}, err
	}
	s := parseHeader(head)
	if g, isGzip := r.(*gzipLog); isGzip {
		if ended, code, ok := parseSummaryComment(g.headerComment()); ok {
			s.Ended = ended
			s.ExitCode = &code
			return s, nil
		}
	}
	tail := head
	if f, ok := r.(*os.File); ok {
		if len(head) == MetadataWindow {
			info, err := f.Stat()
			if err != nil {
				return s, err
			}
			start := max(info.Size()-MetadataWindow, 0)
			if _, err := f.Seek(start, io.SeekStart); err != nil {
				return s, err
			}
			tail, err = io.ReadAll(io.LimitReader(f, MetadataWindow))
			if err != nil {
				return s, err
			}
		}
	} else {
		window := &tailWindow{data: append([]byte(nil), head...)}
		if _, err := io.Copy(window, r); err != nil {
			return s, err
		}
		tail = window.data
	}
	if _, ended, code, ok := parseFooter(tail); ok {
		s.Ended = ended
		s.ExitCode = &code
	}
	return s, nil
}

// AppendTail appends p to tail, maintaining at most the last MetadataWindow
// bytes of the stream without growing past MetadataWindow capacity on large writes.
func AppendTail(tail, p []byte) []byte {
	if len(p) >= MetadataWindow {
		if cap(tail) < MetadataWindow {
			tail = make([]byte, 0, MetadataWindow)
		}
		return append(tail[:0], p[len(p)-MetadataWindow:]...)
	}
	if excess := len(tail) + len(p) - MetadataWindow; excess > 0 {
		copy(tail, tail[excess:])
		tail = tail[:len(tail)-excess]
	}
	return append(tail, p...)
}

type tailWindow struct{ data []byte }

func (w *tailWindow) Write(p []byte) (int, error) {
	w.data = AppendTail(w.data, p)
	return len(p), nil
}

// LatestLogFile chooses by session start, falling back to mtime for logs
// without a kuroko header. Only the header is read, even for large gzip logs.
func LatestLogFile(dir string) (string, error) {
	entries, err := ListLogFiles(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("no saved logs in %s", dir)
	}
	if err != nil {
		return "", err
	}
	var latest string
	var latestTime time.Time
	var latestModified time.Time
	for _, entry := range entries {
		path := entry.Path
		info, err := entry.Info()
		if err != nil {
			continue
		}
		r, err := Open(path)
		if err != nil {
			continue
		}
		head, readErr := io.ReadAll(io.LimitReader(r, MetadataWindow))
		r.Close()
		if readErr != nil {
			continue
		}
		started := parseHeader(head).Started
		if started.IsZero() {
			started = info.ModTime()
		}
		modified := info.ModTime()
		if latest == "" || cmp.Or(started.Compare(latestTime), modified.Compare(latestModified), cmp.Compare(path, latest)) > 0 {
			latest, latestTime = path, started
			latestModified = modified
		}
	}
	if latest == "" {
		return "", fmt.Errorf("no readable saved logs in %s", dir)
	}
	return latest, nil
}

// ResolveViewFile accepts either one log path or the convenience --last flag.
func ResolveViewFile(args []string, logDir func() (string, error)) (string, error) {
	if len(args) != 1 {
		return "", fmt.Errorf("usage: kuroko view <logfile> | kuroko view --last")
	}
	if args[0] == "--last" {
		dir, err := logDir()
		if err != nil {
			return "", err
		}
		return LatestLogFile(dir)
	}
	if strings.HasPrefix(args[0], "-") {
		return "", fmt.Errorf("unknown view option %q (use --last or an explicit file path)", args[0])
	}
	return ResolveLogFile(args[0], logDir)
}
