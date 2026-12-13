package viewer

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/logstore"
)

// parseCommands returns the commands recorded by "# kuroko:cmd:" metadata
// lines in data, each with the byte offset of its metadata line. Lines are
// scanned in place (LF-separated, including a final line without LF); only
// metadata lines are converted.
func parseCommands(data []byte) []CommandMetadata {
	var cmds []CommandMetadata
	for pos := 0; pos <= len(data); {
		line, rest, found := bytes.Cut(data[pos:], []byte{'\n'})
		if logstore.IsCommandMeta(line) {
			timestamp, command, inline := parseCommandMeta(line)
			if !inline && found {
				next, _, _ := bytes.Cut(rest, []byte{'\n'})
				command = commandFromLine(next)
			}
			cmds = append(cmds, CommandMetadata{Timestamp: timestamp, Command: command, Offset: int64(pos)})
		}
		if !found {
			break
		}
		pos += len(line) + 1
	}
	return cmds
}

// parseCommandMeta splits metadata line meta into its timestamp and, for the
// older "timestamp|command" format, its command (inline=true). The current
// format stores only the timestamp: the command is on the following line,
// for the caller to read with commandFromLine.
func parseCommandMeta(meta []byte) (timestamp, command string, inline bool) {
	payload := string(bytes.TrimSuffix(meta, []byte{'\r'})[len(logstore.CommandMetaPrefix):])
	if ts, cmd, ok := strings.Cut(payload, "|"); ok {
		return ts, cleanCommand(cmd), true
	}
	return payload, "", false
}

// commandFromLine extracts the command from the line logged after a metadata
// line (prompt + command), or the whole line when no prompt is recognised.
// The line is intentionally not CR-trimmed before prompt splitting.
func commandFromLine(line []byte) string {
	if _, cmd, _ := logger.SplitAnyPrompt(line); len(cmd) > 0 {
		return cleanCommand(string(cmd))
	}
	return cleanCommand(string(line))
}

func cleanCommand(command string) string {
	return strings.TrimSpace(strings.ReplaceAll(command, "\r", ""))
}

func (v *Viewer) commandRange(idx int) ([]byte, error) {
	start, end, err := v.rangeBounds(idx)
	if err != nil {
		return nil, err
	}
	return v.logData[start:end], nil
}

// rangeBounds returns the byte range of logData that command idx (0 = the
// entire session) covers: from its metadata line to the next command or the
// footer.
func (v *Viewer) rangeBounds(idx int) (start, end int64, err error) {
	return v.rangeBoundsAt(idx, int64(logstore.FooterOffset(v.logData)))
}

// rangeBoundsAt is rangeBounds with the footer offset of logData supplied by
// the caller, so a loop over many commands scans for the footer only once.
// The whole session (idx 0) ignores footer and starts at 0.
func (v *Viewer) rangeBoundsAt(idx int, footer int64) (start, end int64, err error) {
	if idx < 0 || idx >= len(v.allCmds) {
		return 0, 0, fmt.Errorf("invalid command selection")
	}
	cmd := v.allCmds[idx]
	start, end = cmd.Offset, int64(len(v.logData))
	if cmd.WholeSession {
		start = 0
	} else {
		end = footer
		if idx+1 < len(v.allCmds) && v.allCmds[idx+1].Offset < end {
			end = v.allCmds[idx+1].Offset
		}
	}
	if start < 0 || start > end || end > int64(len(v.logData)) {
		return 0, 0, fmt.Errorf("invalid command offsets")
	}
	return start, end, nil
}

// commandAt returns the command (index into allCmds) whose output range
// contains the line starting at off, together with that range's start, or
// (0, 0) (the entire session) if none does.
func (v *Viewer) commandAt(off int64) (idx int, start int64) {
	footer := int64(logstore.FooterOffset(v.logData))
	for i := 1; i < len(v.allCmds); i++ {
		if s, end, err := v.rangeBoundsAt(i, footer); err == nil && s <= off && off < end {
			return i, s
		}
	}
	// An empty line starting exactly at the footer's leading LF ends the last
	// command's text (that LF is excluded from its range, leaving a final
	// empty output line).
	for i := len(v.allCmds) - 1; i >= 1; i-- {
		if s, end, err := v.rangeBoundsAt(i, footer); err == nil && s < off && off == end {
			return i, s
		}
	}
	return 0, 0
}
