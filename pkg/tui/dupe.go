//nolint:ireturn
package tui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bengarrett/dupers/pkg/database"
	"github.com/bengarrett/dupers/pkg/dupe"
	"github.com/bengarrett/dupers/pkg/dupe/parse"
	tea "github.com/charmbracelet/bubbletea"
	bolt "go.etcd.io/bbolt"
)

// fsEntry represents a single file or subdirectory shown in a filesystem browser.
type fsEntry struct {
	name  string
	isDir bool
}

// dupeMatch records a local file that shares its SHA-256 hash with an indexed file in the database.
type dupeMatch struct {
	source string
	match  string
	sum    [32]byte
}

// dupeComplete carries the results of a background duplicate scan back to the TUI update loop.
type dupeComplete struct {
	opID    uint64
	matches []dupeMatch
	scanned int
	err     error
}

// scanDupes compares target file or directory against stored hashes in buckets.
// When fast is false, target buckets are refreshed from disk before comparing.
// Returned are the matches, files scanned and error.
func scanDupes(
	ctx context.Context, db *bolt.DB, target string, buckets []string, fast bool, progress *atomic.Int64,
) ([]dupeMatch, int, error) {
	root, err := filepath.Abs(target)
	if err != nil {
		return nil, 0, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, 0, err
	}
	if !fast {
		if err := refreshBuckets(ctx, db, buckets, progress); err != nil {
			return nil, 0, err
		}
	}
	compares, err := hashes(db, buckets)
	if err != nil {
		return nil, 0, err
	}

	var matches []dupeMatch
	scanned := 0
	checkFile := func(name string) {
		scanned++
		if progress != nil {
			progress.Add(1)
		}
		sum, err := parse.Read(name)
		if err != nil || sum == ([32]byte{}) {
			return
		}
		if path, ok := compares[sum]; ok && !samePath(path, name) {
			matches = append(matches, dupeMatch{
				source: name,
				match:  path,
				sum:    sum,
			})
		}
	}

	if !info.IsDir() {
		checkFile(root)
		return matches, scanned, nil
	}
	if err := walkDupeDir(ctx, root, checkFile); err != nil {
		return nil, scanned, err
	}
	sort.Slice(matches, func(i, j int) bool {
		return matches[i].source < matches[j].source
	})
	return matches, scanned, nil
}

func refreshBuckets(ctx context.Context, db *bolt.DB, buckets []string, progress *atomic.Int64) error {
	if len(buckets) == 0 {
		var err error
		buckets, err = database.All(db)
		if err != nil {
			return err
		}
	}
	cfg := dupe.Config{ //nolint:exhaustruct_v5
		Progress: progress,
		Debug:    false,
		Quiet:    true,
		Yes:      false,
		Test:     false,
	}
	for _, b := range buckets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := cfg.WalkDirContext(ctx, db, dupe.Bucket(b)); err != nil {
			return err
		}
	}
	return nil
}

func hashes(db *bolt.DB, buckets []string) (map[[32]byte]string, error) {
	if len(buckets) == 0 {
		var err error
		buckets, err = database.All(db)
		if err != nil {
			return nil, err
		}
	}
	compares := make(map[[32]byte]string)
	for _, b := range buckets {
		list, err := database.List(db, b)
		if err != nil {
			return nil, err
		}
		for p, sum := range list {
			if _, exists := compares[sum]; !exists {
				compares[sum] = string(p)
			}
		}
	}
	return compares, nil
}

// samePath reports whether two paths refer to the same location.
// Windows paths are compared with EqualFold because bucket keys are lowercased while WalkDir preserves original casing.
func samePath(a, b string) bool {
	if runtime.GOOS == dupe.WinOS {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// rootDir returns the root directory of cur, preserving the Windows drive/volume letter when present.
func rootDir(cur string) string {
	if vol := filepath.VolumeName(cur); vol != "" {
		return vol + string(filepath.Separator)
	}
	return string(filepath.Separator)
}

func walkDupeDir(ctx context.Context, root string, checkFile func(string)) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrPermission) || errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if path == root {
			return nil
		}
		if dupe.SkipFS(false, true, true, d) != nil {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			checkFile(path)
		}
		return nil
	})
}

// readDupe reads the visible entries of the directory,
// sorting directories before files, and resetting the Dupe browser view.
func (m *Model) readDupe(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		m.errMsg = err.Error()
		return
	}
	m.errMsg = ""
	var list []fsEntry
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		list = append(list, fsEntry{name: e.Name(), isDir: e.IsDir()})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].isDir != list[j].isDir {
			return list[i].isDir
		}
		return strings.ToLower(list[i].name) < strings.ToLower(list[j].name)
	})
	m.dupeDir = dir
	m.dupeEntries = list
	m.dupeBrowseCursor = 0
	m.dupeBrowseOffset = 0
}

func (m *Model) scanDupe(dir string) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.dupeCancel = cancel
	m.dupeScanning = true
	m.opStart = time.Now()
	m.opProgress = new(atomic.Int64)
	m.opID++
	opID := m.opID
	m.clearMessages()
	db := m.db
	buckets := m.checkedBuckets()
	fast := m.settings.FastDupe
	progress := m.opProgress
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		defer cancel()
		start := time.Now()
		matches, scanned, err := scanDupes(ctx, db, dir, buckets, fast, progress)
		if err == nil {
			if rem := minScanDisplay - time.Since(start); rem > 0 {
				select {
				case <-time.After(rem):
				case <-ctx.Done():
					err = ctx.Err()
				}
			}
		}
		return dupeComplete{opID: opID, matches: matches, scanned: scanned, err: err}
	})
}

func (m *Model) checkedBuckets() []string {
	if len(m.selectedBuckets) == 0 {
		return nil
	}
	names := make([]string, 0, len(m.selectedBuckets))
	for _, bk := range m.buckets {
		if m.selectedBuckets[bk.name] {
			names = append(names, bk.name)
		}
	}
	return names
}

func scrollList(key string, cursor, offset *int, total, height int) bool {
	switch key {
	case "up", "k":
		if *cursor > 0 {
			*cursor--
			if *cursor < *offset {
				*offset = *cursor
			}
		}
		return true
	case down, "j":
		if *cursor < total-1 {
			*cursor++
			if *cursor >= *offset+height {
				*offset = *cursor - height + 1
			}
		}
		return true
	case pgup:
		*cursor = max(0, *cursor-height)
		*offset = min(*offset, *cursor)
		return true
	case pgdown:
		if total > 0 {
			*cursor = min(total-1, *cursor+height)
			if *cursor >= *offset+height {
				*offset = *cursor - height + 1
			}
		}
		return true
	}
	return false
}

func (m *Model) updateDupe(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.dupeViewing {
		return m.updateDupeResults(msg)
	}
	return m.updateDupeBrowse(msg)
}

func (m *Model) updateDupeResults(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if scrollList(key, &m.dupeCursor, &m.dupeOffset, len(m.dupeMatches), m.listHeight()) {
		return m, nil
	}
	switch key {
	case quit:
		return m, tea.Quit
	case left, "h":
		m.dupeViewing = false
	case esc:
		if len(m.dupeSelected) > 0 {
			m.dupeSelected = make(map[string]bool)
			m.statusMsg = ""
			return m, nil
		}
		m.dupeViewing = false
	case " ":
		if len(m.dupeMatches) > 0 {
			p := m.dupeMatches[m.dupeCursor].source
			if m.dupeSelected[p] {
				delete(m.dupeSelected, p)
			} else {
				m.dupeSelected[p] = true
			}
			m.statusMsg = ""
		}
	case "a":
		for _, dm := range m.dupeMatches {
			m.dupeSelected[dm.source] = true
		}
		m.statusMsg = ""
	case "d", "delete":
		if len(m.dupeMatches) > 0 {
			m.okDupeDelete = true
			m.clearMessages()
		}
	}
	return m, nil
}

func (m *Model) updateDupeBrowse(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if scrollList(key, &m.dupeBrowseCursor, &m.dupeBrowseOffset, len(m.dupeEntries), m.listHeight()) {
		return m, nil
	}
	switch key {
	case quit:
		return m, tea.Quit
	case left, backspace, "h":
		m.dupeParent()
	case "~":
		if home, err := os.UserHomeDir(); err == nil {
			m.readDupe(home)
		}
	case "/":
		m.readDupe(rootDir(m.dupeDir))
	case enter, right, "l":
		if len(m.dupeEntries) > 0 {
			e := m.dupeEntries[m.dupeBrowseCursor]
			target := filepath.Join(m.dupeDir, e.name)
			if e.isDir {
				m.readDupe(target)
			} else {
				return m, m.scanDupe(target)
			}
		}
	case "d":
		target := m.dupeDir
		if len(m.dupeEntries) > 0 {
			target = filepath.Join(m.dupeDir, m.dupeEntries[m.dupeBrowseCursor].name)
		}
		return m, m.scanDupe(target)
	}
	return m, nil
}

func (m *Model) dupeParent() {
	parent := filepath.Dir(m.dupeDir)
	if parent == m.dupeDir {
		return
	}
	prevName := filepath.Base(m.dupeDir)
	m.readDupe(parent)
	const half = 2
	for i, e := range m.dupeEntries {
		if e.name == prevName {
			m.dupeBrowseCursor = i
			if i >= m.listHeight() {
				m.dupeBrowseOffset = i - m.listHeight()/half
			}
			break
		}
	}
}

func (m *Model) pendingDeletes() []dupeMatch {
	if len(m.dupeSelected) == 0 {
		if m.dupeCursor < 0 || m.dupeCursor >= len(m.dupeMatches) {
			return []dupeMatch{}
		}
		return []dupeMatch{m.dupeMatches[m.dupeCursor]}
	}
	pending := make([]dupeMatch, 0, len(m.dupeSelected))
	for _, dm := range m.dupeMatches {
		if m.dupeSelected[dm.source] {
			pending = append(pending, dm)
		}
	}
	return pending
}

func (m *Model) doDupeDelete(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case ctrlc:
		return m, tea.Quit
	case "n", "N", esc, enter:
		m.okDupeDelete = false
		return m, nil
	case "y", "Y":
		pending := m.pendingDeletes()
		removed := 0
		removedSet := make(map[string]bool)
		for _, dm := range pending {
			if err := os.Remove(dm.source); err != nil {
				m.errMsg = err.Error()
				break
			}
			delete(m.dupeSelected, dm.source)
			removedSet[dm.source] = true
			removed++
		}
		remaining := make([]dupeMatch, 0, len(m.dupeMatches))
		for _, dm := range m.dupeMatches {
			if !removedSet[dm.source] {
				remaining = append(remaining, dm)
			}
		}
		m.dupeMatches = remaining
		m.okDupeDelete = false
		if removed > 0 {
			m.readDupe(m.dupeDir)
		}
		if len(m.dupeMatches) == 0 {
			m.dupeViewing = false
		}
		if m.dupeCursor >= len(m.dupeMatches) {
			m.dupeCursor = max(0, len(m.dupeMatches)-1)
		}
		if m.dupeOffset > m.dupeCursor {
			m.dupeOffset = m.dupeCursor
		}
		if removed == 1 {
			m.statusMsg = "Deleted 1 duplicate file from disk."
		} else if removed > 1 {
			m.statusMsg = fmt.Sprintf("Deleted %d duplicate files from disk.", removed)
		}
		return m, m.inspectSelected()
	}
	return m, nil
}

func (m *Model) viewDupe(b *strings.Builder) {
	maxRow := m.maxRowWidth()
	scope := fmt.Sprintf("all %d buckets", len(m.buckets))
	if len(m.selectedBuckets) > 0 {
		scope = fmt.Sprintf("%d selected bucket(s)", len(m.selectedBuckets))
	}
	if m.dupeViewing {
		m.dupeResults(b, maxRow, scope)
		return
	}
	m.dupeBrowse(b, maxRow, scope)
}

func (m *Model) dupeResults(b *strings.Builder, maxRow int, scope string) {
	b.WriteString(m.styles.info.Render(
		fmt.Sprintf("Duplicate matches (%d found in %d scanned files, checked against %s).",
			len(m.dupeMatches), m.dupeScanned, scope)))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(
		"Press Space to select, a to select all, Esc to unselect/back, or d to delete files from disk."))
	b.WriteString("\n\n")

	const rowPad = 6
	end := min(m.dupeOffset+m.listHeight(), len(m.dupeMatches))
	for i := m.dupeOffset; i < end; i++ {
		dm := m.dupeMatches[i]
		dot := m.styles.subtle.Render(uncheck)
		if m.dupeSelected[dm.source] {
			dot = m.styles.detail.Render(checked)
		}
		label := truncate(dm.source, maxRow-rowPad)
		if i == m.dupeCursor {
			fmt.Fprintf(b, "%s %s %s\n",
				m.styles.selected.Render(cursor), dot, m.styles.selected.Render(label))
		} else {
			fmt.Fprintf(b, "  %s %s\n", dot, label)
		}
	}

	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")

	if len(m.dupeMatches) > 0 {
		const metaPad = 32
		const pathLabel = "Path: "
		cur := m.dupeMatches[m.dupeCursor]
		selInfo := ""
		if len(m.dupeSelected) > 0 {
			selInfo = fmt.Sprintf("  Selected: %d", len(m.dupeSelected))
		}
		fmt.Fprintf(b, "%s  %s\n",
			m.styles.selected.Render(fmt.Sprintf("Match %d/%d%s", m.dupeCursor+1, len(m.dupeMatches), selInfo)),
			m.styles.detail.Render("Duplicates: "+truncate(cur.match, maxRow-metaPad)))
		b.WriteString(m.styles.info.Render(m.diskLine()))
		b.WriteString("\n")
		b.WriteString(m.styles.detail.Render(pathLabel + truncate(cur.source, maxRow-len(pathLabel))))
		b.WriteString("\n")
	}
	b.WriteString(m.styles.subtle.Render(
		joinSep("unselect/back ("+esc+")", "search ("+tab+")", "quit ("+quit+", "+ctrlc+")")))
}

func (m *Model) dupeBrowse(b *strings.Builder, maxRow int, scope string) {
	fmt.Fprintf(b, "%s %s%s%s\n",
		m.styles.badge.Render(badgeFilesystem),
		m.styles.info.Render("Press "),
		m.styles.selected.Render("(d)"),
		m.styles.info.Render(fmt.Sprintf(" to scan the highlighted file or folder against %s.", scope)))
	b.WriteString(m.styles.subtle.Render(
		"Press Left/Right and Up/Down to browse the file system, or d to run the dupe check.\n"))
	b.WriteString("\n ")
	const rootPad = 2
	b.WriteString(m.styles.dir.Render(truncate(m.dupeDir, maxRow-rootPad)))
	b.WriteString("\n")

	if len(m.dupeEntries) == 0 {
		b.WriteString(m.styles.subtle.Render("  (empty directory - press d to scan this directory)"))
		b.WriteString("\n")
	} else {
		m.viewDupes(b, maxRow)
	}

	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	if len(m.dupeEntries) > 0 {
		const targetLabel = "Target: "
		e := m.dupeEntries[m.dupeBrowseCursor]
		target := filepath.Join(m.dupeDir, e.name)
		if !e.isDir {
			b.WriteString(m.styles.info.Render(m.diskLine()))
			b.WriteString("\n")
		}
		b.WriteString(m.styles.detail.Render(targetLabel + truncate(target, maxRow-len(targetLabel))))
		b.WriteString("\n")
	}
	b.WriteString(m.styles.subtle.Render(
		joinSep("home (~)", "root (/)", "search ("+tab+")", "quit ("+quit+", "+ctrlc+")")))
}

func (m *Model) viewDupes(b *strings.Builder, maxRow int) {
	end := min(m.dupeBrowseOffset+m.listHeight(), len(m.dupeEntries))
	const treePad = 7
	for i := m.dupeBrowseOffset; i < end; i++ {
		e := m.dupeEntries[i]
		branch := "├─"
		if i == len(m.dupeEntries)-1 {
			branch = "└─"
		}
		name := e.name
		if e.isDir {
			name += "/"
		}
		label := truncate(name, maxRow-treePad)
		switch {
		case i == m.dupeBrowseCursor:
			fmt.Fprintf(b, "%s %s %s\n", m.styles.selected.Render(cursor),
				m.styles.subtle.Render(branch), m.styles.selected.Render(label))
		case e.isDir:
			fmt.Fprintf(b, "  %s %s\n", m.styles.subtle.Render(branch),
				m.styles.dir.Render(label))
		default:
			fmt.Fprintf(b, "  %s %s\n", m.styles.subtle.Render(branch), label)
		}
	}
}

func (m *Model) viewDupeDelete(b *strings.Builder) {
	maxRow := m.maxRowWidth()
	pending := m.pendingDeletes()

	b.WriteString(m.styles.errStyle.Render(
		fmt.Sprintf("WARNING: Permanently delete %d duplicate file(s) from disk?", len(pending))))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(
		"These files will be permanently removed from your filesystem."))
	b.WriteString("\n\n")

	const bulletPad = 4
	limit := min(len(pending), m.listHeight())
	for _, dm := range pending[:limit] {
		fmt.Fprintf(b, "  - %s\n", truncate(dm.source, maxRow-bulletPad))
	}
	if len(pending) > limit {
		b.WriteString(m.styles.subtle.Render(
			fmt.Sprintf("  ... and %d more file(s)\n", len(pending)-limit)))
	}

	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	b.WriteString(m.styles.detail.Render(
		"Permanently delete these files from disk? [y/N]"))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(
		"confirm (y)" + sep + " cancel (n, esc, enter)"))
}
