package viewer

import (
	"bytes"
	"strings"

	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/logstore"
	"github.com/nagayon-935/kuroko/internal/tui"
)

type CommandMetadata struct {
	Timestamp    string
	Command      string
	Offset       int64
	WholeSession bool
}

type Pane int

const (
	PaneTimeline Pane = iota
	PaneOutput
)

type SearchMode int

const (
	SearchCommands SearchMode = iota
	SearchOutput
)

type Viewer struct {
	statusMessage string
	logPath       string
	// logData is the whole log. It must never be mutated after loadSession:
	// currentOutputLines are zero-copy sub-slices that alias it.
	logData            []byte
	allCmds            []CommandMetadata
	filteredIdx        []int // Indices into allCmds matching current search
	selected           int   // Index into filteredIdx
	cmdFilter          string
	outputQuery        string
	prompt             string
	savedQuery         string // query saved when entering search mode
	inSearch           bool
	searchMode         SearchMode
	matchLines         []int // Indices of command output lines matching outputQuery
	activeMatch        int   // Index into matchLines
	width              int
	height             int
	activePane         Pane
	outputScroll       int
	timelineScroll     int
	currentOutputLines [][]byte // sub-slices of logData (read-only)
	// highlight is the 1-based index into currentOutputLines of the line
	// RunAtLine pointed at (0 = none). It is cleared when the output changes.
	highlight int
	// revealHighlight asks the next draw to scroll the highlight into view,
	// because the terminal size is unknown until the first frame.
	revealHighlight bool
}

func Run(logPath string) error {
	v, err := newViewer(logPath)
	if err != nil {
		return err
	}
	return v.loop()
}

func newViewer(logPath string) (*Viewer, error) {
	v, err := loadSession(logPath)
	if err != nil {
		return nil, err
	}
	v.updateFilter()
	v.updateOutput()
	return v, nil
}

func loadSession(logPath string) (*Viewer, error) {
	// ReadAll's errors already say whether opening or reading failed.
	logData, err := logstore.ReadAll(logPath)
	if err != nil {
		return nil, err
	}

	v := &Viewer{
		logPath:     logPath,
		logData:     logData,
		activePane:  PaneTimeline,
		activeMatch: -1,
	}
	v.allCmds = append([]CommandMetadata{{Command: "Entire session", WholeSession: true}}, parseCommands(logData)...)
	return v, nil
}

// splitOutputLines splits data on LF and drops lines starting with the
// metadata prefix, returning sub-slices of data (no copy).
//
// It is equivalent to strings.Split(string(filtered), "\n") where filtered is
// writeFiltered's output: that function emits the retained lines joined by LF
// (the separator is written lazily before each retained line; an input that
// ends in LF yields a final empty retained line; a fragment longer than the
// bufio buffer is a continuation of the same line, and the prefix test is made
// on the first fragment, which always holds the whole 13-byte prefix). Splitting
// the join of k retained lines yields exactly those k lines, except k == 0
// where the empty output splits into a single empty line.
func splitOutputLines(data []byte) [][]byte {
	lines := make([][]byte, 0, bytes.Count(data, []byte{'\n'})+1)
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		if !logstore.IsCommandMeta(line) {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, data[:0])
	}
	return lines
}

func (v *Viewer) updateOutput() {
	v.currentOutputLines = nil
	v.matchLines = nil
	v.activeMatch = -1
	v.outputScroll = 0
	v.highlight = 0
	v.revealHighlight = false

	if len(v.filteredIdx) == 0 {
		return
	}

	if v.selected >= 0 && v.selected < len(v.filteredIdx) {
		if data, err := v.commandRange(v.filteredIdx[v.selected]); err == nil {
			v.currentOutputLines = splitOutputLines(data)
		}
	}

	v.updateMatches()
}

func (v *Viewer) updateMatches() {
	v.matchLines = nil
	if v.outputQuery == "" {
		return
	}
	query := strings.ToLower(v.outputQuery)
	asciiQuery := isASCII(v.outputQuery)
	for i, line := range v.currentOutputLines {
		if lineMatches(line, query, asciiQuery) {
			v.matchLines = append(v.matchLines, i)
		}
	}
	if len(v.matchLines) > 0 {
		v.activeMatch = 0
	} else {
		v.activeMatch = -1
	}
}

// bodyHeight returns the number of rows available for the timeline/output
// body, reserving tui.ChromeHeight rows for the header, spacer, and footer.
func (v *Viewer) bodyHeight() int {
	return tui.BodyHeight(v.height)
}

func (v *Viewer) scrollToLine(targetLine int, bodyHeight int) {
	if targetLine < 0 || targetLine >= len(v.currentOutputLines) {
		return
	}
	if targetLine < v.outputScroll || targetLine >= v.outputScroll+bodyHeight {
		v.outputScroll = targetLine - (bodyHeight / 2)
		if v.outputScroll < 0 {
			v.outputScroll = 0
		}
	}
}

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

func (v *Viewer) updateFilter() {
	v.filteredIdx = nil
	query := strings.ToLower(v.cmdFilter)
	for i, c := range v.allCmds {
		if query == "" || (!c.WholeSession && strings.Contains(strings.ToLower(c.Command), query)) {
			v.filteredIdx = append(v.filteredIdx, i)
		}
	}
	v.selected = tui.ClampIndex(v.selected, len(v.filteredIdx))
}

func (v *Viewer) moveTimeline(delta int) {
	next := v.selected + delta
	if next >= 0 && next < len(v.filteredIdx) {
		v.selected = next
		v.updateOutput()
	}
}

func (v *Viewer) scrollOutput(delta int) {
	bodyHeight := v.bodyHeight()
	v.outputScroll = max(0, min(v.outputScroll+delta, max(0, len(v.currentOutputLines)-bodyHeight)))
}

func (v *Viewer) onSearchQueryChanged() {
	if v.searchMode == SearchCommands {
		v.cmdFilter = v.prompt
		v.updateFilter()
		v.updateOutput()
	} else {
		v.outputQuery = v.prompt
		v.updateMatches()
		if len(v.matchLines) > 0 {
			v.scrollToLine(v.matchLines[v.activeMatch], v.bodyHeight())
		}
	}
}
