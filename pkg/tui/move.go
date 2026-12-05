// © Ben Garrett https://github.com/bengarrett/dupers
package tui

import (
	"context"
	"fmt"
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

func (m Model) updateAddBucket(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "esc":
		m.addingBucket = false
		return m, nil
	case "up", "k":
		if m.moveCursor > 0 {
			m.moveCursor--
			if m.moveCursor < m.moveOffset {
				m.moveOffset = m.moveCursor
			}
		}
	case "down", "j":
		if m.moveCursor < len(m.moveEntries)-1 {
			m.moveCursor++
			if m.moveCursor >= m.moveOffset+m.listHeight() {
				m.moveOffset = m.moveCursor - m.listHeight() + 1
			}
		}
	case "pgup":
		m.moveCursor = max(0, m.moveCursor-m.listHeight())
		m.moveOffset = min(m.moveOffset, m.moveCursor)
	case "pgdown":
		if len(m.moveEntries) > 0 {
			m.moveCursor = min(len(m.moveEntries)-1, m.moveCursor+m.listHeight())
			if m.moveCursor >= m.moveOffset+m.listHeight() {
				m.moveOffset = m.moveCursor - m.listHeight() + 1
			}
		}
	case "left", "backspace", "h":
		parent := filepath.Dir(m.moveDir)
		if parent != m.moveDir {
			prevName := filepath.Base(m.moveDir)
			m.loadMoveDir(parent)
			for i, e := range m.moveEntries {
				if e.name == prevName {
					m.moveCursor = i
					if i >= m.listHeight() {
						m.moveOffset = i - m.listHeight()/2
					}
					break
				}
			}
		}
	case "~":
		if home, err := os.UserHomeDir(); err == nil {
			m.loadMoveDir(home)
		}
	case "/":
		m.loadMoveDir(string(filepath.Separator))
	case "enter", "right", "l":
		if len(m.moveEntries) > 0 {
			target := filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name)
			m.loadMoveDir(target)
		}
	case "a", "A":
		target := m.moveDir
		if len(m.moveEntries) > 0 {
			target = filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name)
		}
		absTarget, err := database.Abs(target)
		if err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		archives := msg.String() == "A"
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
		return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
			defer cancel()
			cfg := dupe.Config{Ctx: ctx, Progress: progress, Quiet: true}
			var err error
			if archives {
				err = cfg.WalkArchiver(db, dupe.Bucket(absTarget))
			} else {
				err = cfg.WalkDir(db, dupe.Bucket(absTarget))
			}
			return updateDoneMsg{count: 1, archives: archives, err: err}
		})
	}
	return m, nil
}

func (m Model) renderAddBucket(b *strings.Builder) {
	maxRow := max(20, m.width-4)
	b.WriteString(m.styles.badge.Render("ADD BUCKET") + " " +
		m.styles.info.Render("Press ") + m.styles.selected.Render("(a)") +
		m.styles.info.Render(" to add folder, or ") + m.styles.selected.Render("(A)") +
		m.styles.info.Render(" to include archives.") + "\n")
	b.WriteString(m.styles.info.Render("Filesystem: "+truncate(m.moveDir, maxRow-12)) + "\n\n")

	if len(m.moveEntries) == 0 {
		b.WriteString(m.styles.subtle.Render("  (no subdirectories - press a/A to add current directory)") + "\n")
	} else {
		end := min(m.moveOffset+m.listHeight(), len(m.moveEntries))
		for i := m.moveOffset; i < end; i++ {
			branch := "├─"
			if i == len(m.moveEntries)-1 {
				branch = "└─"
			}
			label := truncate(m.moveEntries[i].name+"/", maxRow-7)
			if i == m.moveCursor {
				b.WriteString(m.styles.selected.Render("▸") + " " + m.styles.subtle.Render(branch) + " " + m.styles.selected.Render(label) + "\n")
			} else {
				b.WriteString("  " + m.styles.subtle.Render(branch) + " " + m.styles.dir.Render(label) + "\n")
			}
		}
	}

	b.WriteString("\n" + m.divider() + "\n")
	target := m.moveDir
	if len(m.moveEntries) > 0 {
		target = filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name)
	}
	b.WriteString(m.styles.detail.Render("Folder: "+truncate(target, maxRow-8)) + "\n")
	b.WriteString(m.styles.subtle.Render("home (~) • root (/) • cancel (esc) • quit (q, ctrl+c)"))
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

func (m Model) updateMove(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "esc":
		m.movingBucket = false
		return m, nil
	case "up", "k":
		if m.moveCursor > 0 {
			m.moveCursor--
			if m.moveCursor < m.moveOffset {
				m.moveOffset = m.moveCursor
			}
		}
	case "down", "j":
		if m.moveCursor < len(m.moveEntries)-1 {
			m.moveCursor++
			if m.moveCursor >= m.moveOffset+m.listHeight() {
				m.moveOffset = m.moveCursor - m.listHeight() + 1
			}
		}
	case "pgup":
		m.moveCursor = max(0, m.moveCursor-m.listHeight())
		m.moveOffset = min(m.moveOffset, m.moveCursor)
	case "pgdown":
		if len(m.moveEntries) > 0 {
			m.moveCursor = min(len(m.moveEntries)-1, m.moveCursor+m.listHeight())
			if m.moveCursor >= m.moveOffset+m.listHeight() {
				m.moveOffset = m.moveCursor - m.listHeight() + 1
			}
		}
	case "left", "backspace", "h":
		parent := filepath.Dir(m.moveDir)
		if parent != m.moveDir {
			prevName := filepath.Base(m.moveDir)
			m.loadMoveDir(parent)
			for i, e := range m.moveEntries {
				if e.name == prevName {
					m.moveCursor = i
					if i >= m.listHeight() {
						m.moveOffset = i - m.listHeight()/2
					}
					break
				}
			}
		}
	case "~":
		if home, err := os.UserHomeDir(); err == nil {
			m.loadMoveDir(home)
		}
	case "/":
		m.loadMoveDir(string(filepath.Separator))
	case "enter", "right", "l":
		if len(m.moveEntries) > 0 {
			target := filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name)
			m.loadMoveDir(target)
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

func (m Model) updateConfirmMove(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "n", "N", "esc", "enter":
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
		m.statusMsg = fmt.Sprintf("Renamed bucket to %s", absTarget)
		return m, nil
	}
	return m, nil
}

func (m Model) renderMove(b *strings.Builder) {
	maxRow := max(20, m.width-4)
	b.WriteString(m.styles.badge.Render("MOVE BUCKET") + " " +
		m.styles.info.Render("Press ") + m.styles.selected.Render("(m)") +
		m.styles.info.Render(" to move bucket to the highlighted folder.") + "\n")
	b.WriteString(m.styles.subtle.Render("From:       "+truncate(m.moveSource, maxRow-12)) + "\n")
	b.WriteString(m.styles.info.Render("Filesystem: "+truncate(m.moveDir, maxRow-12)) + "\n\n")

	if len(m.moveEntries) == 0 {
		b.WriteString(m.styles.subtle.Render("  (no subdirectories - press m to use current directory)") + "\n")
	} else {
		end := min(m.moveOffset+m.listHeight(), len(m.moveEntries))
		for i := m.moveOffset; i < end; i++ {
			branch := "├─"
			if i == len(m.moveEntries)-1 {
				branch = "└─"
			}
			label := truncate(m.moveEntries[i].name+"/", maxRow-7)
			if i == m.moveCursor {
				b.WriteString(m.styles.selected.Render("▸") + " " + m.styles.subtle.Render(branch) + " " + m.styles.selected.Render(label) + "\n")
			} else {
				b.WriteString("  " + m.styles.subtle.Render(branch) + " " + m.styles.dir.Render(label) + "\n")
			}
		}
	}

	b.WriteString("\n" + m.divider() + "\n")
	target := m.moveDir
	if len(m.moveEntries) > 0 {
		target = filepath.Join(m.moveDir, m.moveEntries[m.moveCursor].name)
	}
	b.WriteString(m.styles.detail.Render("New: "+truncate(target, maxRow-5)) + "\n")
	b.WriteString(m.styles.subtle.Render("home (~) • root (/) • cancel (esc) • quit (q, ctrl+c)"))
}

func (m Model) renderConfirmMove(b *strings.Builder) {
	maxRow := max(20, m.width-4)
	b.WriteString(m.styles.info.Render("Confirm bucket rename") + "\n")
	b.WriteString(m.styles.subtle.Render("Renames the bucket in the database only. No files on disk will be moved.") + "\n\n")
	b.WriteString("  Old: " + m.styles.subtle.Render(truncate(m.moveSource, maxRow-7)) + "\n")
	b.WriteString("  New: " + m.styles.selected.Render(truncate(m.moveTarget, maxRow-7)) + "\n")
	b.WriteString("\n" + m.divider() + "\n")
	b.WriteString(m.styles.detail.Render("Rename this bucket in the database? [y/N]") + "\n")
	b.WriteString(m.styles.subtle.Render("confirm (y) • cancel (n, esc, enter)"))
}
