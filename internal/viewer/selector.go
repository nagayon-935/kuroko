package viewer

import (
	"cmp"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nagayon-935/kuroko/internal/logger"
	"github.com/nagayon-935/kuroko/internal/logstore"
	"github.com/nagayon-935/kuroko/internal/tui"
)

type selectorItem struct {
	name      string
	modTime   time.Time
	size      int64
	summary   logstore.Summary
	readError bool
}

type LogSelector struct {
	logDir      string
	caseFilter  string // when set, only logs whose header Case equals it are listed
	items       []selectorItem
	filtered    []selectorItem
	selected    int
	searchQuery string
	savedQuery  string // filter query saved when entering search mode
	inSearch    bool
	sortDesc    bool // true = newest first (default), false = oldest first
	width       int
	height      int
	listScroll  int
	// statusMessage is shown in the footer until the next key press. Errors
	// go here rather than to stderr, which the next frame would overwrite.
	statusMessage string
}

func RunSelector(logDir string) error {
	return RunSelectorCase(logDir, "")
}

// ErrNoCaseMatch is returned by RunSelectorCase when no log has the case ID.
var ErrNoCaseMatch = errors.New("no logs match the case")

// RunSelectorCase runs the selector listing only logs whose header Case equals
// caseID exactly. An empty caseID lists everything. When nothing matches it
// returns ErrNoCaseMatch without opening the terminal UI.
func RunSelectorCase(logDir, caseID string) error {
	s, err := newSelectorCase(logDir, caseID)
	if err != nil {
		return err
	}
	if caseID != "" && len(s.items) == 0 {
		return fmt.Errorf("%w %q", ErrNoCaseMatch, caseID)
	}
	return s.loop()
}

func newSelector(logDir string) (*LogSelector, error) {
	return newSelectorCase(logDir, "")
}

func newSelectorCase(logDir, caseID string) (*LogSelector, error) {
	s := &LogSelector{
		logDir:     logDir,
		caseFilter: caseID,
		sortDesc:   true, // newest first by default
	}
	if err := s.scanLogs(); err != nil {
		return nil, err
	}
	s.updateFilter()
	return s, nil
}

func (s *LogSelector) scanLogs() error {
	entries, err := logstore.ListLogFiles(s.logDir)
	if err != nil {
		return err
	}

	// Summaries are read by a bounded worker pool. Each result is written to
	// its own slot, so the item order matches the entry order exactly.
	slots := make([]*selectorItem, len(entries))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.NumCPU(), maxScanWorkers) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				slots[i] = scanEntry(entries[i])
			}
		}()
	}
	for i := range entries {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	var items []selectorItem
	for _, item := range slots {
		if item != nil && (s.caseFilter == "" || (!item.readError && item.summary.Case == s.caseFilter)) {
			items = append(items, *item)
		}
	}

	s.items = items
	s.applySortOrder(s.items)
	return nil
}

const maxScanWorkers = 8

// scanEntry builds the list item for one log, or nil when its file info is
// unavailable (such entries are skipped).
func scanEntry(entry logstore.LogFile) *selectorItem {
	info, err := entry.Info()
	if err != nil {
		return nil
	}
	summary, readErr := logstore.ReadSummary(entry.Path)
	if summary.Target == "" && summary.Command != "" {
		summary.Target = logger.TargetAddress(strings.Fields(summary.Command))
	}
	return &selectorItem{
		name:      entry.RelativePath,
		modTime:   info.ModTime(),
		size:      info.Size(),
		summary:   summary,
		readError: readErr != nil,
	}
}

func (s *LogSelector) applySortOrder(items []selectorItem) {
	slices.SortFunc(items, func(a, b selectorItem) int {
		c := cmp.Or(
			a.started().Compare(b.started()),
			a.modTime.Compare(b.modTime),
			cmp.Compare(a.name, b.name),
		)
		if s.sortDesc {
			return -c
		}
		return c
	})
}

func (s *LogSelector) toggleSort() {
	s.sortDesc = !s.sortDesc
	s.applySortOrder(s.items)
	s.updateFilter()
	s.selected = 0
}

func (s *LogSelector) updateFilter() {
	s.filtered = nil
	query := strings.ToLower(s.searchQuery)
	for _, item := range s.items {
		searchText := strings.Join([]string{
			item.name, item.summary.Target, item.summary.Command, item.status(), item.summary.Case, item.summary.Operator,
		}, " ")
		if query == "" || strings.Contains(strings.ToLower(searchText), query) {
			s.filtered = append(s.filtered, item)
		}
	}
	s.selected = tui.ClampIndex(s.selected, len(s.filtered))
}

func (s *LogSelector) moveSelection(delta int) {
	if len(s.filtered) == 0 {
		return
	}
	s.selected = tui.ClampIndex(s.selected+delta, len(s.filtered))
}

// bodyHeight returns the number of rows available for the log list,
// reserving tui.ChromeHeight rows for the header, spacer, and footer.
func (s *LogSelector) bodyHeight() int {
	return tui.BodyHeight(s.height)
}

func (item selectorItem) started() time.Time {
	if !item.summary.Started.IsZero() {
		return item.summary.Started
	}
	return item.modTime
}

func (item selectorItem) status() string {
	if item.readError {
		return "unreadable"
	}
	if item.summary.ExitCode == nil {
		if !item.summary.Started.IsZero() {
			return "open"
		}
		return "unknown"
	}
	if *item.summary.ExitCode == 0 {
		return "OK"
	}
	return fmt.Sprintf("exit %d", *item.summary.ExitCode)
}

func formatSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(size)/float64(div), "KMGTPE"[exp])
}
