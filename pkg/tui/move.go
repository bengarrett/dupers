//nolint:ireturn
package tui

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bengarrett/dupers/pkg/database"
	"github.com/bengarrett/dupers/pkg/dupe"
	tea "github.com/charmbracelet/bubbletea"
)

func (m *Model) startAddBucket() {
	m.addingBucket = true
	m.errMsg = ""
	m.statusMsg = ""
	m.loadMoveDir(m.dupeDir)
}

func (m *Model) updateAddBucket(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if scrollList(key, &m.moveCursor, &m.moveOffset, len(m.moveEntries), m.listHeight()) {
		return m, nil
	}
	switch key {
	case ctrlc, "q":
		return m, tea.Quit
	case esc:
		m.addingBucket = false
	case left, backspace, "h":
		m.moveParentDir()
	case "~":
		if home, err := os.UserHomeDir(); err == nil {
			m.loadMoveDir(home)
		}
	case "/":
		m.loadMoveDir(string(filepath.Separator))
	case enter, right, "l":
		if len(m.moveEntries) > 0 {
			m.loadMoveDir(filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name))
		}
	case "a", "A":
		return m, m.startAddBucketScan(key == "A")
	}
	return m, nil
}

func (m *Model) startAddBucketScan(archives bool) tea.Cmd {
	target := m.moveDir
	if len(m.moveEntries) > 0 {
		target = filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name)
	}
	absTarget, err := database.Abs(target)
	if err != nil {
		m.errMsg = err.Error()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.updateCancel = cancel
	m.addingBucket = false
	m.updating = true
	m.updatingArchive = archives
	m.opStart = time.Now()
	m.opProgress = new(atomic.Int64)
	m.errMsg = ""
	m.statusMsg = ""
	db := m.db
	progress := m.opProgress
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		defer cancel()
		cfg := dupe.Config{Progress: progress, Quiet: true} //nolint:exhaustruct_v5
		var walkErr error
		if archives {
			walkErr = cfg.WalkArchiverContext(ctx, db, dupe.Bucket(absTarget))
		} else {
			walkErr = cfg.WalkDirContext(ctx, db, dupe.Bucket(absTarget))
		}
		return updateDoneMsg{count: 1, archives: archives, err: walkErr}
	})
}

func (m *Model) renderAddBucket(b *strings.Builder) {
	maxRow := m.maxRowWidth()
	b.WriteString(m.styles.badge.Render(badgeAddBucket))
	b.WriteString(" ")
	b.WriteString(m.styles.info.Render("Press "))
	b.WriteString(m.styles.selected.Render("(a)"))
	b.WriteString(m.styles.info.Render(" to add folder, or "))
	b.WriteString(m.styles.selected.Render("(A)"))
	b.WriteString(m.styles.info.Render(" to include archives."))
	b.WriteString("\n")
	const fsLabel = "Filesystem: "
	b.WriteString(m.styles.info.Render(fsLabel + truncate(m.moveDir, maxRow-len(fsLabel))))
	b.WriteString("\n\n")

	if len(m.moveEntries) == 0 {
		b.WriteString(m.styles.subtle.Render("  (no subdirectories - press a/A to add current directory)"))
		b.WriteString("\n")
	} else {
		m.renderMoveEntries(b, maxRow)
	}

	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	target := m.moveDir
	if len(m.moveEntries) > 0 {
		target = filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name)
	}
	const folderLabel = "Folder: "
	b.WriteString(m.styles.detail.Render(folderLabel + truncate(target, maxRow-len(folderLabel))))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(joinSep("home (~)", "root (/)", "cancel (esc)", "quit (q, ctrl+c)")))
}

func (m *Model) renderMoveEntries(b *strings.Builder, maxRow int) {
	end := min(m.moveOffset+m.listHeight(), len(m.moveEntries))
	const treePad = 7
	for i := m.moveOffset; i < end; i++ {
		branch := "├─"
		if i == len(m.moveEntries)-1 {
			branch = "└─"
		}
		label := truncate(m.moveEntries[i].name+"/", maxRow-treePad)
		if i == m.moveCursor {
			b.WriteString(m.styles.selected.Render(cursor))
			b.WriteString(" ")
			b.WriteString(m.styles.subtle.Render(branch))
			b.WriteString(" ")
			b.WriteString(m.styles.selected.Render(label))
			b.WriteString("\n")
		} else {
			b.WriteString("  ")
			b.WriteString(m.styles.subtle.Render(branch))
			b.WriteString(" ")
			b.WriteString(m.styles.dir.Render(label))
			b.WriteString("\n")
		}
	}
}

func (m *Model) startMoveBucket(src string) {
	m.moveSource = src
	m.moveTarget = ""
	m.movingBucket = true
	m.confirmMove = false
	m.errMsg = ""
	m.statusMsg = ""

	startDir := filepath.Dir(src)
	if info, err := os.Stat(startDir); err != nil || !info.IsDir() {
		startDir = m.dupeDir
	}
	m.loadMoveDir(startDir)
}

func (m *Model) loadMoveDir(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		m.errMsg = err.Error()
		return
	}
	m.errMsg = ""
	var dirs []fsEntry
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dirs = append(dirs, fsEntry{name: e.Name(), isDir: true})
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].name) < strings.ToLower(dirs[j].name)
	})
	m.moveDir = dir
	m.moveEntries = dirs
	m.moveCursor = 0
	m.moveOffset = 0
}

func (m *Model) updateMove(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if scrollList(key, &m.moveCursor, &m.moveOffset, len(m.moveEntries), m.listHeight()) {
		return m, nil
	}
	switch key {
	case ctrlc, "q":
		return m, tea.Quit
	case esc:
		m.movingBucket = false
	case left, backspace, "h":
		m.moveParentDir()
	case "~":
		if home, err := os.UserHomeDir(); err == nil {
			m.loadMoveDir(home)
		}
	case "/":
		m.loadMoveDir(string(filepath.Separator))
	case enter, right, "l":
		if len(m.moveEntries) > 0 {
			m.loadMoveDir(filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name))
		}
	case "m":
		target := m.moveDir
		if len(m.moveEntries) > 0 {
			target = filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name)
		}
		m.moveTarget = target
		m.confirmMove = true
		m.errMsg = ""
	}
	return m, nil
}

func (m *Model) moveParentDir() {
	parent := filepath.Dir(m.moveDir)
	if parent == m.moveDir {
		return
	}
	prevName := filepath.Base(m.moveDir)
	m.loadMoveDir(parent)
	const half = 2
	for i, e := range m.moveEntries {
		if e.name == prevName {
			m.moveCursor = i
			if i >= m.listHeight() {
				m.moveOffset = i - m.listHeight()/half
			}
			break
		}
	}
}

func (m *Model) updateConfirmMove(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case ctrlc:
		return m, tea.Quit
	case "n", "N", esc, enter:
		m.confirmMove = false
		return m, nil
	case "y", "Y":
		absTarget, err := database.Abs(m.moveTarget)
		if err != nil {
			m.errMsg = err.Error()
			m.confirmMove = false
			return m, nil
		}
		if err := database.Rename(m.db, m.moveSource, absTarget); err != nil {
			m.errMsg = err.Error()
			m.confirmMove = false
			return m, nil
		}
		delete(m.selectedBuckets, m.moveSource)
		m.confirmMove = false
		m.movingBucket = false
		if err := m.loadBuckets(); err != nil {
			m.errMsg = err.Error()
		}
		m.statusMsg = "Renamed bucket to " + absTarget
		return m, nil
	}
	return m, nil
}

func (m *Model) renderMove(b *strings.Builder) {
	maxRow := m.maxRowWidth()
	b.WriteString(m.styles.badge.Render(badgeMoveBucket))
	b.WriteString(" ")
	b.WriteString(m.styles.info.Render("Press "))
	b.WriteString(m.styles.selected.Render("(m)"))
	b.WriteString(m.styles.info.Render(" to move bucket to the highlighted folder."))
	b.WriteString("\n")
	const fromLabel = "From:       "
	b.WriteString(m.styles.subtle.Render(fromLabel + truncate(m.moveSource, maxRow-len(fromLabel))))
	b.WriteString("\n")
	const fsLabel = "Filesystem: "
	b.WriteString(m.styles.info.Render(fsLabel + truncate(m.moveDir, maxRow-len(fsLabel))))
	b.WriteString("\n\n")

	if len(m.moveEntries) == 0 {
		b.WriteString(m.styles.subtle.Render("  (no subdirectories - press m to use current directory)"))
		b.WriteString("\n")
	} else {
		m.renderMoveEntries(b, maxRow)
	}

	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	target := m.moveDir
	if len(m.moveEntries) > 0 {
		target = filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name)
	}
	const newLabel = "New: "
	b.WriteString(m.styles.detail.Render(newLabel + truncate(target, maxRow-len(newLabel))))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(joinSep("home (~)", "root (/)", "cancel (esc)", "quit (q, ctrl+c)")))
}

func (m *Model) renderConfirmMove(b *strings.Builder) {
	maxRow := m.maxRowWidth()
	b.WriteString(m.styles.info.Render("Confirm bucket rename"))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render("Renames the bucket in the database only. No files on disk will be moved."))
	b.WriteString("\n\n")
	const oldLabel = "  Old: "
	b.WriteString(oldLabel)
	b.WriteString(m.styles.subtle.Render(truncate(m.moveSource, maxRow-len(oldLabel))))
	b.WriteString("\n  New: ")
	b.WriteString(m.styles.selected.Render(truncate(m.moveTarget, maxRow-len(oldLabel))))
	b.WriteString("\n\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	b.WriteString(m.styles.detail.Render("Rename this bucket in the database? [y/N]"))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(joinSep("confirm (y)", "cancel (n, esc, enter)")))
}
