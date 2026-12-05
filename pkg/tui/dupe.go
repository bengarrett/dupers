// © Ben Garrett https://github.com/bengarrett/dupers
package tui

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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

type fsEntry struct {
	name  string
	isDir bool
}

type dupeMatch struct {
	source string
	match  string
	sum    [32]byte
}

type dupeScanDoneMsg struct {
	matches []dupeMatch
	scanned int
	err     error
}

const (
	backspace = "backspace"
	ctrlc     = "ctrl+c"
	down      = "down"
	enter     = "enter"
	esc       = "esc"
	left      = "left"
	pgdown    = "pgdown"
	pgup      = "pgup"
	right     = "right"
)

// scanDupes compares target (file or directory) against stored hashes in buckets (or all buckets if empty).
func scanDupes(ctx context.Context, db *bolt.DB, target string, buckets []string, progress *atomic.Int64) ([]dupeMatch, int, error) {
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return nil, 0, err
	}
	info, err := os.Stat(absTarget)
	if err != nil {
		return nil, 0, err
	}

	if len(buckets) == 0 {
		buckets, err = database.All(db)
		if err != nil {
			return nil, 0, err
		}
	}

	compares := make(map[[32]byte]string)
	for _, b := range buckets {
		list, err := database.List(db, b)
		if err != nil {
			continue
		}
		for p, sum := range list {
			if _, exists := compares[sum]; !exists {
				compares[sum] = string(p)
			}
		}
	}

	var matches []dupeMatch
	scanned := 0
	checkFile := func(path string) {
		scanned++
		if progress != nil {
			progress.Add(1)
		}
		sum, err := parse.Read(path)
		if err != nil || sum == ([32]byte{}) {
			return
		}
		if matchPath, ok := compares[sum]; ok && matchPath != path {
			matches = append(matches, dupeMatch{
				source: path,
				match:  matchPath,
				sum:    sum,
			})
		}
	}

	if !info.IsDir() {
		checkFile(absTarget)
	} else {
		err = filepath.WalkDir(absTarget, func(path string, d fs.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				return nil
			}
			if path == absTarget {
				return nil
			}
			if skipErr := dupe.SkipFS(false, true, true, d); skipErr != nil {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			checkFile(path)
			return nil
		})
		if err != nil {
			return nil, scanned, err
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		return matches[i].source < matches[j].source
	})
	return matches, scanned, nil
}

func (m *Model) loadDupeDir(dir string) {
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

func (m *Model) startDupeScan(target string) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.dupeCancel = cancel
	m.dupeScanning = true
	m.opStart = time.Now()
	m.opProgress = new(atomic.Int64)
	m.errMsg = ""
	m.statusMsg = ""
	db := m.db
	buckets := m.selectedBucketNames()
	progress := m.opProgress
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		defer cancel()
		start := time.Now()
		matches, scanned, err := scanDupes(ctx, db, target, buckets, progress)
		if err == nil {
			const minDisplay = 50 * time.Millisecond
			if rem := minDisplay - time.Since(start); rem > 0 {
				select {
				case <-time.After(rem):
				case <-ctx.Done():
					err = ctx.Err()
				}
			}
		}
		return dupeScanDoneMsg{matches: matches, scanned: scanned, err: err}
	})
}

func (m Model) selectedBucketNames() []string {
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

func (m Model) updateDupe(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.dupeViewing {
		switch msg.String() {
		case "q":
			return m, tea.Quit
		case left, "h":
			m.dupeViewing = false
			return m, nil
		case esc:
			if len(m.dupeSelected) > 0 {
				m.dupeSelected = make(map[string]bool)
				m.statusMsg = ""
				return m, nil
			}
			m.dupeViewing = false
			return m, nil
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
				m.confirmDupeDelete = true
				m.errMsg = ""
				m.statusMsg = ""
			}
		case "up", "k":
			if m.dupeCursor > 0 {
				m.dupeCursor--
				if m.dupeCursor < m.dupeOffset {
					m.dupeOffset = m.dupeCursor
				}
			}
		case down, "j":
			if m.dupeCursor < len(m.dupeMatches)-1 {
				m.dupeCursor++
				if m.dupeCursor >= m.dupeOffset+m.listHeight() {
					m.dupeOffset = m.dupeCursor - m.listHeight() + 1
				}
			}
		case pgup:
			m.dupeCursor = max(0, m.dupeCursor-m.listHeight())
			m.dupeOffset = min(m.dupeOffset, m.dupeCursor)
		case pgdown:
			if len(m.dupeMatches) > 0 {
				m.dupeCursor = min(len(m.dupeMatches)-1, m.dupeCursor+m.listHeight())
				if m.dupeCursor >= m.dupeOffset+m.listHeight() {
					m.dupeOffset = m.dupeCursor - m.listHeight() + 1
				}
			}
		}
		return m, nil
	}

	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "up", "k":
		if m.dupeBrowseCursor > 0 {
			m.dupeBrowseCursor--
			if m.dupeBrowseCursor < m.dupeBrowseOffset {
				m.dupeBrowseOffset = m.dupeBrowseCursor
			}
		}
	case down, "j":
		if m.dupeBrowseCursor < len(m.dupeEntries)-1 {
			m.dupeBrowseCursor++
			if m.dupeBrowseCursor >= m.dupeBrowseOffset+m.listHeight() {
				m.dupeBrowseOffset = m.dupeBrowseCursor - m.listHeight() + 1
			}
		}
	case pgup:
		m.dupeBrowseCursor = max(0, m.dupeBrowseCursor-m.listHeight())
		m.dupeBrowseOffset = min(m.dupeBrowseOffset, m.dupeBrowseCursor)
	case pgdown:
		if len(m.dupeEntries) > 0 {
			m.dupeBrowseCursor = min(len(m.dupeEntries)-1, m.dupeBrowseCursor+m.listHeight())
			if m.dupeBrowseCursor >= m.dupeBrowseOffset+m.listHeight() {
				m.dupeBrowseOffset = m.dupeBrowseCursor - m.listHeight() + 1
			}
		}
	case left, backspace, "h":
		parent := filepath.Dir(m.dupeDir)
		if parent != m.dupeDir {
			prevName := filepath.Base(m.dupeDir)
			m.loadDupeDir(parent)
			for i, e := range m.dupeEntries {
				if e.name == prevName {
					m.dupeBrowseCursor = i
					if i >= m.listHeight() {
						m.dupeBrowseOffset = i - m.listHeight()/2
					}
					break
				}
			}
		}
	case "~":
		if home, err := os.UserHomeDir(); err == nil {
			m.loadDupeDir(home)
		}
	case "/":
		m.loadDupeDir(string(filepath.Separator))
	case enter, right, "l":
		if len(m.dupeEntries) > 0 {
			e := m.dupeEntries[m.dupeBrowseCursor]
			target := filepath.Join(m.dupeDir, e.name)
			if e.isDir {
				m.loadDupeDir(target)
			} else {
				return m, m.startDupeScan(target)
			}
		}
	case "d":
		target := m.dupeDir
		if len(m.dupeEntries) > 0 {
			target = filepath.Join(m.dupeDir, m.dupeEntries[m.dupeBrowseCursor].name)
		}
		return m, m.startDupeScan(target)
	}
	return m, nil
}

func (m Model) pendingDupeDeletes() []dupeMatch {
	if len(m.dupeSelected) == 0 {
		if len(m.dupeMatches) == 0 {
			return nil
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

func (m Model) updateConfirmDupeDelete(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case ctrlc:
		return m, tea.Quit
	case "n", "N", esc, enter:
		m.confirmDupeDelete = false
		return m, nil
	case "y", "Y":
		pending := m.pendingDupeDeletes()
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
		m.confirmDupeDelete = false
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
		return m, m.triggerInspect()
	}
	return m, nil
}

func (m Model) renderDupe(b *strings.Builder) {
	maxRow := max(20, m.width-4)
	scope := fmt.Sprintf("all %d buckets", len(m.buckets))
	if len(m.selectedBuckets) > 0 {
		scope = fmt.Sprintf("%d selected bucket(s)", len(m.selectedBuckets))
	}

	if m.dupeViewing {
		b.WriteString(m.styles.info.Render(
			fmt.Sprintf("Duplicate matches (%d found in %d scanned files, checked against %s).",
				len(m.dupeMatches), m.dupeScanned, scope)))
		b.WriteString("\n")
		b.WriteString(m.styles.subtle.Render(
			"Press Space to select, a to select all, Esc to unselect/back, or d to delete files from disk."))
		b.WriteString("\n\n")

		end := min(m.dupeOffset+m.listHeight(), len(m.dupeMatches))
		for i := m.dupeOffset; i < end; i++ {
			dm := m.dupeMatches[i]
			dot := m.styles.subtle.Render("○")
			if m.dupeSelected[dm.source] {
				dot = m.styles.detail.Render("●")
			}
			label := truncate(dm.source, maxRow-6)
			if i == m.dupeCursor {
				b.WriteString(m.styles.selected.Render("▸") + " " + dot + " " + m.styles.selected.Render(label) + "\n")
			} else {
				b.WriteString("  " + dot + " " + label)
				b.WriteString("\n")
			}
		}

		b.WriteString("\n")
		b.WriteString(m.divider())
		b.WriteString("\n")
		if len(m.dupeMatches) > 0 {
			cur := m.dupeMatches[m.dupeCursor]
			selInfo := ""
			if len(m.dupeSelected) > 0 {
				selInfo = fmt.Sprintf("  Selected: %d", len(m.dupeSelected))
			}
			b.WriteString(m.styles.selected.Render(fmt.Sprintf("Match %d/%d%s", m.dupeCursor+1, len(m.dupeMatches), selInfo)) +
				"  " + m.styles.detail.Render("Duplicates: "+truncate(cur.match, maxRow-32)) + "\n")
			b.WriteString(m.styles.info.Render(m.diskLine()) + "\n")
			b.WriteString(m.styles.detail.Render("Path: "+truncate(cur.source, maxRow-6)) + "\n")
		}
		b.WriteString(m.styles.subtle.Render("unselect/back (esc) • search (tab) • quit (q, ctrl+c)"))
		return
	}

	b.WriteString(m.styles.badge.Render("FILESYSTEM") + " " +
		m.styles.info.Render("Press ") + m.styles.selected.Render("(d)") +
		m.styles.info.Render(fmt.Sprintf(" to scan the highlighted file or folder against %s.", scope)))
	b.WriteString("\n")
	b.WriteString(m.styles.info.Render("Directory: " + truncate(m.dupeDir, maxRow-11)))
	b.WriteString("\n\n")

	if len(m.dupeEntries) == 0 {
		b.WriteString(m.styles.subtle.Render("  (empty directory - press d to scan this directory)"))
		b.WriteString("\n")
	} else {
		end := min(m.dupeBrowseOffset+m.listHeight(), len(m.dupeEntries))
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
			label := truncate(name, maxRow-7)
			if i == m.dupeBrowseCursor {
				b.WriteString(m.styles.selected.Render("▸") +
					" " + m.styles.subtle.Render(branch) +
					" " + m.styles.selected.Render(label))
				b.WriteString("\n")
			} else if e.isDir {
				b.WriteString("  " + m.styles.subtle.Render(branch) + " " + m.styles.dir.Render(label) + "\n")
			} else {
				b.WriteString("  " + m.styles.subtle.Render(branch) + " " + label + "\n")
			}
		}
	}

	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	if len(m.dupeEntries) > 0 {
		e := m.dupeEntries[m.dupeBrowseCursor]
		target := filepath.Join(m.dupeDir, e.name)
		if !e.isDir {
			b.WriteString(m.styles.info.Render(m.diskLine()))
			b.WriteString("\n")
		}
		b.WriteString(m.styles.detail.Render("Target: " + truncate(target, maxRow-8)))
		b.WriteString("\n")
	}
	b.WriteString(m.styles.subtle.Render("home (~) • root (/) • search (tab) • quit (q, ctrl+c)"))
}

func (m Model) renderConfirmDupeDelete(b *strings.Builder) {
	const x = 20
	const pad = 4
	maxRow := max(x, m.width-pad)
	pending := m.pendingDupeDeletes()

	b.WriteString(m.styles.errStyle.Render(
		fmt.Sprintf("WARNING: Permanently delete %d duplicate file(s) from disk?", len(pending))))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(
		"These files will be permanently removed from your filesystem."))
	b.WriteString("\n\n")

	limit := min(len(pending), m.listHeight())
	for i := range limit {
		dm := pending[i]
		fmt.Fprintf(b, "  - %s\n", truncate(dm.source, maxRow-pad))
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
		"confirm (y) • cancel (n, esc, enter)"))
}
