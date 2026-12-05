// © Ben Garrett https://github.com/bengarrett/dupers

// Package tui provides an interactive terminal UI for browsing buckets and searching dupers.
package tui

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Defacto2/magicnumber"
	"github.com/bengarrett/dupers/pkg/database"
	"github.com/bengarrett/dupers/pkg/dupe"
	"github.com/carlmjohnson/versioninfo"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/dustin/go-humanize"
	"github.com/h2non/filetype"
	bolt "go.etcd.io/bbolt"
	bberr "go.etcd.io/bbolt/errors"
)

type tab int

const (
	tabBuckets tab = iota
	tabDupe
	tabSearch
	tabStats
)

type bucketInfo struct {
	name    string
	count   int
	missing bool
}

type itemEntry struct {
	bucket   string
	path     string
	shortSum string
	fullSum  string
}

type searchResult struct {
	path   string
	bucket string
}

type inspectMsg struct {
	path string
	info string
}

type cleanDoneMsg struct {
	err error
}

type backupDoneMsg struct {
	path    string
	written int64
	err     error
}

type updateDoneMsg struct {
	count    int
	archives bool
	err      error
}

type styles struct {
	title     lipgloss.Style
	activeTab lipgloss.Style
	tab       lipgloss.Style
	selected  lipgloss.Style
	subtle    lipgloss.Style
	info      lipgloss.Style
	detail    lipgloss.Style
	badge     lipgloss.Style
	dbBadge   lipgloss.Style
	dir       lipgloss.Style
	errStyle  lipgloss.Style
}

func makeStyles(mono bool) styles {
	activeBorder := lipgloss.RoundedBorder()
	activeBorder.Bottom = " "
	activeBorder.BottomLeft = "┘"
	activeBorder.BottomRight = "└"
	inactiveBorder := lipgloss.RoundedBorder()
	inactiveBorder.BottomLeft = "┴"
	inactiveBorder.BottomRight = "┴"

	if mono {
		return styles{
			title:     lipgloss.NewStyle().Bold(true).Border(lipgloss.NormalBorder(), false, false, true, false).Padding(1, 1, 0, 0),
			activeTab: lipgloss.NewStyle().Bold(true).Border(activeBorder, true).Padding(0, 1),
			tab:       lipgloss.NewStyle().Border(inactiveBorder, true).Padding(0, 1),
			selected:  lipgloss.NewStyle().Bold(true),
			subtle:    lipgloss.NewStyle(),
			info:      lipgloss.NewStyle(),
			detail:    lipgloss.NewStyle().Bold(true),
			badge:     lipgloss.NewStyle().Bold(true).Reverse(true),
			dbBadge:   lipgloss.NewStyle().Bold(true).Reverse(true),
			dir:       lipgloss.NewStyle().Bold(true),
			errStyle:  lipgloss.NewStyle().Bold(true),
		}
	}
	return styles{
		title:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("63")).Border(lipgloss.NormalBorder(), false, false, true, false).BorderForeground(lipgloss.Color("63")).Padding(1, 1, 0, 0),
		activeTab: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("229")).Border(activeBorder, true).BorderForeground(lipgloss.Color("63")).Padding(0, 1),
		tab:       lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Border(inactiveBorder, true).BorderForeground(lipgloss.Color("238")).BorderBottomForeground(lipgloss.Color("63")).Padding(0, 1),
		selected:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("86")),
		subtle:    lipgloss.NewStyle().Foreground(lipgloss.Color("241")),
		info:      lipgloss.NewStyle().Foreground(lipgloss.Color("250")),
		detail:    lipgloss.NewStyle().Foreground(lipgloss.Color("229")),
		badge:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(lipgloss.Color("214")).Padding(0, 1),
		dbBadge:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(lipgloss.Color("78")).Padding(0, 1),
		dir:       lipgloss.NewStyle().Foreground(lipgloss.Color("75")),
		errStyle:  lipgloss.NewStyle().Foreground(lipgloss.Color("196")),
	}
}

// Model holds the state for the dupers TUI.
type Model struct {
	db      *bolt.DB
	version string
	styles  styles

	activeTab tab
	width     int
	height    int
	errMsg    string
	warnMsg   string
	statusMsg string

	// Buckets tab state
	buckets         []bucketInfo
	totalItems      int
	bucketCursor    int
	bucketOffset    int
	selectedBuckets map[string]bool
	confirmDelete   bool
	confirmClean    bool
	addingBucket    bool
	movingBucket    bool
	confirmMove     bool
	moveSource      string
	moveTarget      string
	moveDir         string
	moveEntries     []fsEntry
	moveCursor      int
	moveOffset      int
	cleaning        bool
	backingUp       bool
	updating        bool
	updatingArchive bool
	updateCancel    context.CancelFunc
	viewingItems    bool
	activeBuckets   []string
	items           []itemEntry
	itemCursor      int
	itemOffset      int

	// Search tab state
	input        textinput.Model
	filenameOnly bool
	exactCase    bool
	results      []searchResult
	resultCursor int
	resultOffset int

	// Dupe tab state
	dupeDir           string
	dupeEntries       []fsEntry
	dupeBrowseCursor  int
	dupeBrowseOffset  int
	dupeScanning      bool
	dupeCancel        context.CancelFunc
	dupeScanned       int
	dupeMatches       []dupeMatch
	dupeCursor        int
	dupeOffset        int
	dupeSelected      map[string]bool
	dupeViewing       bool
	confirmDupeDelete bool

	// Async file inspection & progress state
	spinner     spinner.Model
	inspectPath string
	inspectInfo string
	inspecting  bool
	opStart     time.Time
	opProgress  *atomic.Int64
}

// New initializes a new TUI Model backed by db.
func New(db *bolt.DB, mono bool) (Model, error) {
	if db == nil {
		return Model{}, bberr.ErrDatabaseNotOpen
	}

	ti := textinput.New()
	ti.Placeholder = "Type to search filenames or paths..."
	ti.CharLimit = 256
	ti.Width = 50

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	startDir, err := os.Getwd()
	if err != nil {
		startDir, _ = os.UserHomeDir()
	}

	m := Model{
		db:              db,
		styles:          makeStyles(mono),
		activeTab:       tabBuckets,
		width:           80,
		height:          24,
		selectedBuckets: make(map[string]bool),
		dupeSelected:    make(map[string]bool),
		dupeDir:         startDir,
		input:           ti,
		spinner:         sp,
	}
	if err := m.loadBuckets(); err != nil {
		return Model{}, err
	}
	m.loadDupeDir(startDir)
	return m, nil
}

// Run launches the interactive TUI.
func Run(db *bolt.DB, mono bool, version string) error {
	m, err := New(db, mono)
	if err != nil {
		return err
	}
	m.version = version
	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err = p.Run()
	return err
}

func (m *Model) loadBuckets() error {
	names, err := database.All(m.db)
	if err != nil {
		return err
	}
	sort.Strings(names)
	m.buckets = make([]bucketInfo, 0, len(names))
	m.totalItems = 0
	for _, name := range names {
		n, err := database.Count(m.db, name)
		if err != nil {
			return err
		}
		info, statErr := os.Stat(name)
		missing := statErr != nil || !info.IsDir()
		m.buckets = append(m.buckets, bucketInfo{name: name, count: n, missing: missing})
		m.totalItems += n
	}
	return nil
}

func (m *Model) loadItems(buckets ...string) {
	m.errMsg = ""
	var entries []itemEntry
	for _, bucket := range buckets {
		list, err := database.List(m.db, bucket)
		if err != nil {
			m.errMsg = err.Error()
			return
		}
		for p, sum := range list {
			entries = append(entries, itemEntry{
				bucket:   bucket,
				path:     string(p),
				shortSum: hex.EncodeToString(sum[:6]),
				fullSum:  hex.EncodeToString(sum[:]),
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].path < entries[j].path
	})
	m.activeBuckets = buckets
	m.items = entries
	m.itemCursor = 0
	m.itemOffset = 0
	m.viewingItems = true
}

func (m *Model) runSearch() {
	term := strings.TrimSpace(m.input.Value())
	m.results = nil
	m.resultCursor = 0
	m.resultOffset = 0
	m.errMsg = ""
	if term == "" {
		return
	}

	var (
		matches *database.Matches
		err     error
	)
	switch {
	case m.filenameOnly && m.exactCase:
		matches, err = database.CompareBase(m.db, term)
	case m.filenameOnly:
		matches, err = database.CompareBaseNoCase(m.db, term)
	case m.exactCase:
		matches, err = database.Compare(m.db, term)
	default:
		matches, err = database.CompareNoCase(m.db, term)
	}
	if err != nil {
		if err == database.ErrEmpty {
			return
		}
		m.errMsg = err.Error()
		return
	}
	if matches == nil {
		return
	}
	res := make([]searchResult, 0, len(*matches))
	for p, b := range *matches {
		res = append(res, searchResult{path: string(p), bucket: string(b)})
	}
	sort.Slice(res, func(i, j int) bool {
		return res[i].path < res[j].path
	})
	m.results = res
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd {
	return nil
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case dupeScanDoneMsg:
		if !m.dupeScanning {
			return m, nil
		}
		m.dupeScanning = false
		m.dupeCancel = nil
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				m.warnMsg = "Scan cancelled."
				return m, nil
			}
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.warnMsg = ""
		m.dupeMatches = msg.matches
		m.dupeScanned = msg.scanned
		m.dupeCursor = 0
		m.dupeOffset = 0
		m.dupeSelected = make(map[string]bool)
		fileWord := "files"
		if msg.scanned == 1 {
			fileWord = "file"
		}
		if len(msg.matches) > 0 {
			dupeWord := "duplicates"
			if len(msg.matches) == 1 {
				dupeWord = "duplicate"
			}
			m.dupeViewing = true
			m.statusMsg = fmt.Sprintf("Scanned %d %s: %d %s found.", msg.scanned, fileWord, len(msg.matches), dupeWord)
		} else {
			m.dupeViewing = false
			m.statusMsg = fmt.Sprintf("Scanned %d %s: no duplicates found.", msg.scanned, fileWord)
		}
		return m, m.triggerInspect()

	case updateDoneMsg:
		if !m.updating {
			return m, nil
		}
		m.updating = false
		m.updateCancel = nil
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				m.warnMsg = "Update cancelled."
			} else {
				m.errMsg = msg.err.Error()
			}
		} else {
			m.warnMsg = ""
			word := "buckets"
			if msg.count == 1 {
				word = "bucket"
			}
			suffix := ""
			if msg.archives {
				suffix = " (with archives)"
			}
			m.statusMsg = fmt.Sprintf("Updated %d %s%s.", msg.count, word, suffix)
		}
		m.selectedBuckets = make(map[string]bool)
		if err := m.loadBuckets(); err != nil {
			m.errMsg = err.Error()
		}
		return m, nil

	case backupDoneMsg:
		m.backingUp = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
		} else {
			size := uint64(max(0, msg.written))
			m.statusMsg = fmt.Sprintf("Backup saved: %s (%s)", msg.path, humanize.Bytes(size))
		}
		return m, nil

	case cleanDoneMsg:
		m.cleaning = false
		if msg.err != nil {
			m.errMsg = msg.err.Error()
		} else {
			m.statusMsg = "Database cleaned."
		}
		m.selectedBuckets = make(map[string]bool)
		if err := m.loadBuckets(); err != nil {
			m.errMsg = err.Error()
		}
		if m.bucketCursor >= len(m.buckets) {
			m.bucketCursor = max(0, len(m.buckets)-1)
		}
		if m.bucketOffset > m.bucketCursor {
			m.bucketOffset = m.bucketCursor
		}
		return m, nil

	case inspectMsg:
		if msg.path == m.inspectPath {
			m.inspectInfo = msg.info
			m.inspecting = false
		}
		return m, nil

	case spinner.TickMsg:
		if !m.inspecting && !m.cleaning && !m.backingUp && !m.dupeScanning && !m.updating {
			return m, nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if msg.Width > 12 {
			m.input.Width = msg.Width - 12
		}
		return m, nil

	case tea.KeyMsg:
		if m.cleaning || m.backingUp || m.dupeScanning || m.updating {
			switch msg.String() {
			case "ctrl+c":
				if m.dupeCancel != nil {
					m.dupeCancel()
				}
				if m.updateCancel != nil {
					m.updateCancel()
				}
				return m, tea.Quit
			case "esc":
				if m.dupeScanning && m.dupeCancel != nil {
					m.dupeCancel()
					m.dupeCancel = nil
					m.dupeScanning = false
					m.statusMsg = ""
					m.warnMsg = "Scan cancelled."
				} else if m.updating && m.updateCancel != nil {
					m.updateCancel()
					m.updateCancel = nil
					m.updating = false
					_ = m.loadBuckets()
					m.statusMsg = ""
					m.warnMsg = "Update cancelled."
				}
			}
			return m, nil
		}
		if m.confirmDelete {
			return m.updateConfirmDelete(msg)
		}
		if m.confirmClean {
			return m.updateConfirmClean(msg)
		}
		if m.confirmDupeDelete {
			return m.updateConfirmDupeDelete(msg)
		}
		if m.confirmMove {
			return m.updateConfirmMove(msg)
		}
		if m.movingBucket {
			return m.updateMove(msg)
		}
		if m.addingBucket {
			return m.updateAddBucket(msg)
		}
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "f1":
			m.activeTab = tabBuckets
			m.input.Blur()
			return m, m.triggerInspect()
		case "f2":
			m.activeTab = tabDupe
			m.input.Blur()
			return m, m.triggerInspect()
		case "f3":
			m.activeTab = tabSearch
			m.input.Focus()
			return m, tea.Batch(textinput.Blink, m.triggerInspect())
		case "f4":
			m.activeTab = tabStats
			m.input.Blur()
			return m, m.triggerInspect()
		case "shift+tab":
			switch m.activeTab {
			case tabBuckets:
				m.activeTab = tabStats
				m.input.Blur()
				return m, m.triggerInspect()
			case tabDupe:
				m.activeTab = tabBuckets
				m.input.Blur()
				return m, m.triggerInspect()
			case tabSearch:
				m.activeTab = tabDupe
				m.input.Blur()
				return m, m.triggerInspect()
			default:
				m.activeTab = tabSearch
				m.input.Focus()
				return m, tea.Batch(textinput.Blink, m.triggerInspect())
			}
		case "tab":
			switch m.activeTab {
			case tabBuckets:
				m.activeTab = tabDupe
				m.input.Blur()
				return m, m.triggerInspect()
			case tabDupe:
				m.activeTab = tabSearch
				m.input.Focus()
				return m, tea.Batch(textinput.Blink, m.triggerInspect())
			case tabSearch:
				m.activeTab = tabStats
				m.input.Blur()
				return m, m.triggerInspect()
			default:
				m.activeTab = tabBuckets
				m.input.Blur()
				return m, m.triggerInspect()
			}
		}

		var updated tea.Model
		var cmd tea.Cmd
		switch m.activeTab {
		case tabBuckets:
			updated, cmd = m.updateBuckets(msg)
		case tabSearch:
			updated, cmd = m.updateSearch(msg)
		case tabDupe:
			updated, cmd = m.updateDupe(msg)
		case tabStats:
			if msg.String() == "q" {
				return m, tea.Quit
			}
			return m, nil
		}
		um := updated.(Model)
		if ic := um.triggerInspect(); ic != nil {
			return um, tea.Batch(cmd, ic)
		}
		return um, cmd
	}
	return m, nil
}

func (m Model) currentSelectedPath() string {
	if m.confirmDelete || m.confirmClean || m.confirmDupeDelete {
		return ""
	}
	if m.activeTab == tabBuckets && m.viewingItems && len(m.items) > 0 {
		return m.items[m.itemCursor].path
	}
	if m.activeTab == tabSearch && len(m.results) > 0 {
		return m.results[m.resultCursor].path
	}
	if m.activeTab == tabDupe {
		if m.dupeViewing && len(m.dupeMatches) > 0 {
			return m.dupeMatches[m.dupeCursor].source
		}
		if !m.dupeViewing && len(m.dupeEntries) > 0 && !m.dupeEntries[m.dupeBrowseCursor].isDir {
			return filepath.Join(m.dupeDir, m.dupeEntries[m.dupeBrowseCursor].name)
		}
	}
	return ""
}

func (m *Model) triggerInspect() tea.Cmd {
	p := m.currentSelectedPath()
	if p == "" {
		m.inspectPath = ""
		m.inspectInfo = ""
		m.inspecting = false
		return nil
	}
	if p == m.inspectPath {
		return nil
	}
	m.inspectPath = p
	m.inspectInfo = ""
	m.inspecting = true
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		return inspectMsg{path: p, info: statSummary(p)}
	})
}

func (m Model) diskLine() string {
	if m.inspecting {
		return "Disk: " + m.spinner.View() + " inspecting..."
	}
	if m.inspectInfo != "" {
		return "Disk: " + m.inspectInfo
	}
	return "Disk: -"
}

func (m Model) updateBuckets(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.viewingItems {
		switch msg.String() {
		case "q":
			return m, tea.Quit
		case "esc", "backspace", "left", "h":
			m.viewingItems = false
		case "up", "k":
			if m.itemCursor > 0 {
				m.itemCursor--
				if m.itemCursor < m.itemOffset {
					m.itemOffset = m.itemCursor
				}
			}
		case "down", "j":
			if m.itemCursor < len(m.items)-1 {
				m.itemCursor++
				if m.itemCursor >= m.itemOffset+m.listHeight() {
					m.itemOffset = m.itemCursor - m.listHeight() + 1
				}
			}
		case "pgup":
			m.itemCursor = max(0, m.itemCursor-m.listHeight())
			m.itemOffset = min(m.itemOffset, m.itemCursor)
		case "pgdown":
			if len(m.items) > 0 {
				m.itemCursor = min(len(m.items)-1, m.itemCursor+m.listHeight())
				if m.itemCursor >= m.itemOffset+m.listHeight() {
					m.itemOffset = m.itemCursor - m.listHeight() + 1
				}
			}
		}
		return m, nil
	}

	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "esc":
		if len(m.selectedBuckets) > 0 {
			m.selectedBuckets = make(map[string]bool)
			m.statusMsg = ""
		}
	case " ":
		if len(m.buckets) > 0 {
			name := m.buckets[m.bucketCursor].name
			if m.selectedBuckets[name] {
				delete(m.selectedBuckets, name)
			} else {
				m.selectedBuckets[name] = true
			}
			m.statusMsg = ""
		}
	case "d", "delete":
		if len(m.buckets) > 0 {
			m.confirmDelete = true
			m.errMsg = ""
			m.statusMsg = ""
		}
	case "c":
		if len(m.buckets) > 0 {
			m.confirmClean = true
			m.errMsg = ""
			m.statusMsg = ""
		}
	case "b":
		m.backingUp = true
		m.errMsg = ""
		m.statusMsg = ""
		return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
			dest, written, err := database.Backup()
			return backupDoneMsg{path: dest, written: written, err: err}
		})
	case "a":
		m.startAddBucket()
	case "m":
		if len(m.buckets) > 0 {
			m.startMoveBucket(m.buckets[m.bucketCursor].name)
		}
	case "u", "U":
		if len(m.buckets) > 0 {
			archives := msg.String() == "U"
			pending := m.pendingDeleteBuckets()
			ctx, cancel := context.WithCancel(context.Background())
			m.updateCancel = cancel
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
				updated := 0
				for _, bk := range pending {
					if ctx.Err() != nil {
						return updateDoneMsg{count: updated, archives: archives, err: ctx.Err()}
					}
					var err error
					if archives {
						err = cfg.WalkArchiver(db, dupe.Bucket(bk.name))
					} else {
						err = cfg.WalkDir(db, dupe.Bucket(bk.name))
					}
					if err != nil {
						return updateDoneMsg{count: updated, archives: archives, err: err}
					}
					updated++
				}
				return updateDoneMsg{count: updated, archives: archives}
			})
		}
	case "up", "k":
		if m.bucketCursor > 0 {
			m.bucketCursor--
			if m.bucketCursor < m.bucketOffset {
				m.bucketOffset = m.bucketCursor
			}
		}
	case "down", "j":
		if m.bucketCursor < len(m.buckets)-1 {
			m.bucketCursor++
			if m.bucketCursor >= m.bucketOffset+m.listHeight() {
				m.bucketOffset = m.bucketCursor - m.listHeight() + 1
			}
		}
	case "pgup":
		m.bucketCursor = max(0, m.bucketCursor-m.listHeight())
		m.bucketOffset = min(m.bucketOffset, m.bucketCursor)
	case "pgdown":
		if len(m.buckets) > 0 {
			m.bucketCursor = min(len(m.buckets)-1, m.bucketCursor+m.listHeight())
			if m.bucketCursor >= m.bucketOffset+m.listHeight() {
				m.bucketOffset = m.bucketCursor - m.listHeight() + 1
			}
		}
	case "enter", "right", "l":
		if len(m.buckets) > 0 {
			pending := m.pendingDeleteBuckets()
			names := make([]string, 0, len(pending))
			for _, bk := range pending {
				names = append(names, bk.name)
			}
			m.loadItems(names...)
		}
	}
	return m, nil
}

func (m Model) pendingDeleteBuckets() []bucketInfo {
	if len(m.selectedBuckets) == 0 {
		if len(m.buckets) == 0 {
			return nil
		}
		return []bucketInfo{m.buckets[m.bucketCursor]}
	}
	pending := make([]bucketInfo, 0, len(m.selectedBuckets))
	for _, bk := range m.buckets {
		if m.selectedBuckets[bk.name] {
			pending = append(pending, bk)
		}
	}
	return pending
}

func (m Model) updateConfirmDelete(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "n", "N", "esc", "enter":
		m.confirmDelete = false
		return m, nil
	case "y", "Y":
		pending := m.pendingDeleteBuckets()
		removed := 0
		for _, bk := range pending {
			if err := database.Remove(m.db, bk.name); err != nil {
				m.errMsg = err.Error()
				break
			}
			delete(m.selectedBuckets, bk.name)
			removed++
		}
		m.confirmDelete = false
		if err := m.loadBuckets(); err != nil {
			m.errMsg = err.Error()
		}
		if m.bucketCursor >= len(m.buckets) {
			m.bucketCursor = max(0, len(m.buckets)-1)
		}
		if m.bucketOffset > m.bucketCursor {
			m.bucketOffset = m.bucketCursor
		}
		if removed == 1 {
			m.statusMsg = "Removed 1 bucket from the database."
		} else if removed > 1 {
			m.statusMsg = fmt.Sprintf("Removed %d buckets from the database.", removed)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) updateConfirmClean(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "n", "N", "esc", "enter":
		m.confirmClean = false
		return m, nil
	case "y", "Y":
		m.confirmClean = false
		m.cleaning = true
		m.errMsg = ""
		m.statusMsg = ""
		db := m.db
		return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
			return cleanDoneMsg{err: database.Clean(db, true, false)}
		})
	}
	return m, nil
}

func (m Model) updateSearch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		if m.input.Value() != "" {
			m.input.SetValue("")
			m.runSearch()
		}
		return m, nil
	case "ctrl+n":
		m.filenameOnly = !m.filenameOnly
		m.runSearch()
		return m, nil
	case "ctrl+e":
		m.exactCase = !m.exactCase
		m.runSearch()
		return m, nil
	case "up":
		if m.resultCursor > 0 {
			m.resultCursor--
			if m.resultCursor < m.resultOffset {
				m.resultOffset = m.resultCursor
			}
		}
		return m, nil
	case "down":
		if m.resultCursor < len(m.results)-1 {
			m.resultCursor++
			if m.resultCursor >= m.resultOffset+m.listHeight() {
				m.resultOffset = m.resultCursor - m.listHeight() + 1
			}
		}
		return m, nil
	case "pgup":
		m.resultCursor = max(0, m.resultCursor-m.listHeight())
		m.resultOffset = min(m.resultOffset, m.resultCursor)
		return m, nil
	case "pgdown":
		if len(m.results) > 0 {
			m.resultCursor = min(len(m.results)-1, m.resultCursor+m.listHeight())
			if m.resultCursor >= m.resultOffset+m.listHeight() {
				m.resultOffset = m.resultCursor - m.listHeight() + 1
			}
		}
		return m, nil
	}

	prev := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.input.Value() != prev {
		m.runSearch()
	}
	return m, cmd
}

func detectMIME(path string) string {
	f, err := os.Open(path) //nolint:gosec
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	buf := make([]byte, 512)
	n, err := f.Read(buf)
	if err != nil && err != io.EOF {
		return ""
	}
	if n == 0 {
		return "empty"
	}
	var parts []string
	if kind, err := filetype.Match(buf[:n]); err == nil && kind != filetype.Unknown {
		parts = append(parts, fmt.Sprintf("%s (%s)", kind.Extension, kind.MIME.Value))
	}
	if sig := magicnumber.Find(f); sig != magicnumber.Unknown && sig != magicnumber.ZeroByte {
		if title := sig.Title(); title != "" {
			parts = append(parts, title)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, " | ")
	}
	return http.DetectContentType(buf[:n])
}

func findArchiveParent(path string) (string, os.FileInfo, bool) {
	dir := filepath.Dir(path)
	for dir != "" && dir != "." && dir != string(filepath.Separator) {
		if info, err := os.Stat(dir); err == nil && !info.IsDir() {
			return dir, info, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", nil, false
}

func statSummary(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		if archPath, archInfo, ok := findArchiveParent(path); ok {
			size := uint64(max(0, archInfo.Size()))
			return fmt.Sprintf("inside archive %s (%s)", filepath.Base(archPath), humanize.Bytes(size))
		}
		if os.IsNotExist(err) {
			return "missing on disk"
		}
		return err.Error()
	}
	size := uint64(max(0, info.Size()))
	summary := fmt.Sprintf("%s, modified %s", humanize.Bytes(size), info.ModTime().Format("02 Jan 2006 15:04"))
	if mime := detectMIME(path); mime != "" {
		summary += ", " + mime
	}
	return summary
}

func (m Model) listHeight() int {
	// Reserve rows for bordered tabs, description/search bar, detail bar, divider, and footer
	h := m.height - 16
	if h < 4 {
		return 4
	}
	return h
}

func truncate(s string, maxWidth int) string {
	r := []rune(s)
	if maxWidth <= 1 || len(r) <= maxWidth {
		return s
	}
	return "…" + string(r[len(r)-(maxWidth-1):])
}

func (m Model) progressSuffix() string {
	var count int64
	if m.opProgress != nil {
		count = m.opProgress.Load()
	}
	word := "files"
	if count == 1 {
		word = "file"
	}
	elapsed := time.Since(m.opStart).Truncate(100 * time.Millisecond)
	return fmt.Sprintf(" %d %s scanned (%s)", count, word, elapsed)
}

func (m Model) pinFooter(s string) string {
	if m.height <= 0 {
		return s
	}
	sep := "\n" + m.divider() + "\n"
	idx := strings.LastIndex(s, sep)
	if idx == -1 {
		return s
	}
	top := s[:idx]
	bottom := s[idx+1:]

	// Keep the divider at a fixed row (5 lines from bottom) across all tabs
	const fixedFooterLines = 5
	bLines := strings.Split(bottom, "\n")
	if len(bLines) < fixedFooterLines {
		// Insert blank lines right before the last line (keybindings) so both
		// the divider and the keybindings stay at fixed rows.
		extra := fixedFooterLines - len(bLines)
		last := bLines[len(bLines)-1]
		bLines = bLines[:len(bLines)-1]
		for range extra {
			bLines = append(bLines, "")
		}
		bLines = append(bLines, last)
		bottom = strings.Join(bLines, "\n")
	}

	topLines := strings.Count(top, "\n") + 1
	bottomLines := strings.Count(bottom, "\n") + 1
	pad := m.height - topLines - bottomLines
	if pad < 1 {
		return top + "\n" + bottom
	}
	return top + strings.Repeat("\n", pad) + bottom
}

func (m Model) divider() string {
	w := m.width
	if w <= 0 {
		w = 80
	}
	return m.styles.subtle.Render(strings.Repeat("─", w))
}

// View implements tea.Model.
func (m Model) View() string {
	var b strings.Builder

	bTab := m.styles.tab.Render("F1: Buckets")
	dTab := m.styles.tab.Render("F2: Dupe")
	sTab := m.styles.tab.Render("F3: Search")
	stTab := m.styles.tab.Render("F4: Stats")
	switch m.activeTab {
	case tabBuckets:
		bTab = m.styles.activeTab.Render("F1: Buckets")
	case tabDupe:
		dTab = m.styles.activeTab.Render("F2: Dupe")
	case tabSearch:
		sTab = m.styles.activeTab.Render("F3: Search")
	case tabStats:
		stTab = m.styles.activeTab.Render("F4: Stats")
	}

	summaryText := fmt.Sprintf("  %d buckets, %d indexed files", len(m.buckets), m.totalItems)
	summaryStyle := m.styles.subtle.Border(lipgloss.NormalBorder(), false, false, true, false).BorderForeground(lipgloss.Color("63")).Padding(1, 0, 0, 0)
	if len(m.buckets) == 0 && m.totalItems == 0 {
		summaryStyle = m.styles.errStyle.Border(lipgloss.NormalBorder(), false, false, true, false).BorderForeground(lipgloss.Color("63")).Padding(1, 0, 0, 0)
	}
	summary := summaryStyle.Render(summaryText)
	headerRow := lipgloss.JoinHorizontal(lipgloss.Bottom, m.styles.title.Render("dupers"), bTab, dTab, sTab, stTab, summary)
	if rem := m.width - lipgloss.Width(headerRow); rem > 0 {
		gap := lipgloss.NewStyle().Border(lipgloss.NormalBorder(), false, false, true, false).BorderForeground(lipgloss.Color("63")).Padding(1, 0, 0, 0).Render(strings.Repeat(" ", rem))
		headerRow = lipgloss.JoinHorizontal(lipgloss.Bottom, headerRow, gap)
	}
	b.WriteString(headerRow + "\n")

	if m.errMsg != "" {
		b.WriteString(m.styles.errStyle.Render("Error: "+m.errMsg) + "\n")
	} else if m.warnMsg != "" {
		b.WriteString(m.styles.errStyle.Render(m.warnMsg) + "\n")
	} else if m.statusMsg != "" {
		if strings.Contains(m.statusMsg, "no duplicates found") {
			b.WriteString(m.styles.subtle.Render(m.statusMsg) + "\n")
		} else {
			b.WriteString(m.styles.selected.Render(m.statusMsg) + "\n")
		}
	} else {
		b.WriteString("\n")
	}

	if m.cleaning {
		b.WriteString(m.styles.info.Render(m.spinner.View()+" Cleaning database (removing missing buckets and stale entries)...") + "\n")
		return b.String()
	}
	if m.backingUp {
		b.WriteString(m.styles.info.Render(m.spinner.View()+" Backing up database...") + "\n")
		return b.String()
	}
	if m.updating {
		label := " Updating bucket(s)..."
		if m.updatingArchive {
			label = " Updating bucket(s) with archive scan..."
		}
		b.WriteString(m.styles.info.Render(m.spinner.View()+label+m.progressSuffix()) + "\n\n")
		b.WriteString(m.styles.subtle.Render("cancel (esc) • quit (ctrl+c)"))
		return b.String()
	}
	if m.dupeScanning {
		b.WriteString(m.styles.info.Render(m.spinner.View()+" Scanning for duplicates..."+m.progressSuffix()) + "\n\n")
		b.WriteString(m.styles.subtle.Render("cancel (esc) • quit (ctrl+c)"))
		return b.String()
	}
	if m.confirmDelete {
		m.renderConfirmDelete(&b)
		return m.pinFooter(b.String())
	}
	if m.confirmClean {
		m.renderConfirmClean(&b)
		return m.pinFooter(b.String())
	}
	if m.confirmDupeDelete {
		m.renderConfirmDupeDelete(&b)
		return m.pinFooter(b.String())
	}
	if m.confirmMove {
		m.renderConfirmMove(&b)
		return m.pinFooter(b.String())
	}
	if m.movingBucket {
		m.renderMove(&b)
		return m.pinFooter(b.String())
	}
	if m.addingBucket {
		m.renderAddBucket(&b)
		return m.pinFooter(b.String())
	}

	switch m.activeTab {
	case tabBuckets:
		m.renderBuckets(&b)
	case tabSearch:
		m.renderSearch(&b)
	case tabDupe:
		m.renderDupe(&b)
	case tabStats:
		m.renderStats(&b)
	}

	return m.pinFooter(b.String())
}

func (m Model) renderBuckets(b *strings.Builder) {
	maxRow := max(20, m.width-4)

	if m.viewingItems {
		single := len(m.activeBuckets) == 1
		var header, subtitle string
		if single {
			header = fmt.Sprintf("Bucket: %s (%d files)", truncate(m.activeBuckets[0], maxRow-20), len(m.items))
			subtitle = "SHA-256 prefix and relative path for each indexed file in this bucket."
		} else {
			header = fmt.Sprintf("%d Selected Buckets (%d files)", len(m.activeBuckets), len(m.items))
			subtitle = "SHA-256 prefix and full path for indexed files across the selected buckets."
		}
		b.WriteString(m.styles.dbBadge.Render("BUCKET ITEMS") + " " + m.styles.info.Render(header) + "\n")
		b.WriteString(m.styles.subtle.Render(subtitle) + "\n\n")

		if len(m.items) == 0 {
			b.WriteString(m.styles.subtle.Render("  (empty)") + "\n")
		} else {
			end := min(m.itemOffset+m.listHeight(), len(m.items))
			for i := m.itemOffset; i < end; i++ {
				it := m.items[i]
				display := it.path
				if single {
					if rel := strings.TrimLeft(strings.TrimPrefix(it.path, it.bucket), `/\`); rel != "" {
						display = rel
					}
				}
				p := truncate(display, maxRow-16)
				if i == m.itemCursor {
					b.WriteString(m.styles.selected.Render("▸") + " " + m.styles.selected.Render(p) + "  " + m.styles.subtle.Render(it.shortSum) + "\n")
				} else {
					b.WriteString("  " + m.styles.subtle.Render(it.shortSum) + "  " + p + "\n")
				}
			}
		}

		b.WriteString("\n" + m.divider() + "\n")
		if len(m.items) > 0 {
			cur := m.items[m.itemCursor]
			b.WriteString(m.styles.subtle.Render(fmt.Sprintf("Item %d/%d  SHA-256: %s", m.itemCursor+1, len(m.items), cur.fullSum)) + "\n")
			b.WriteString(m.styles.info.Render(m.diskLine()) + "\n")
			b.WriteString(m.styles.detail.Render("Path: "+truncate(cur.path, maxRow-6)) + "\n")
		}
		b.WriteString(m.styles.subtle.Render("back (esc) • dupe (tab) • quit (q, ctrl+c)"))
		return
	}

	b.WriteString(m.styles.dbBadge.Render("DATABASE") + " " + m.styles.info.Render("Indexed directories (buckets) stored in your dupers database.") + "\n")
	b.WriteString(m.styles.subtle.Render("Press Enter/Right to browse files, Space to select, Esc to unselect, or d to delete.") + "\n\n")

	if len(m.buckets) == 0 {
		b.WriteString(m.styles.info.Render("  No buckets in database. Press ") + m.styles.selected.Render("(a)") + m.styles.info.Render(" to add a directory.") + "\n\n")
		b.WriteString(m.styles.subtle.Render("  A bucket is a directory whose file checksums are indexed,") + "\n")
		b.WriteString(m.styles.subtle.Render("  so you can run fast duplicate checks (F2) and searches (F3).") + "\n")
	} else {
		end := min(m.bucketOffset+m.listHeight(), len(m.buckets))
		for i := m.bucketOffset; i < end; i++ {
			bk := m.buckets[i]
			dot := m.styles.subtle.Render("○")
			if m.selectedBuckets[bk.name] {
				dot = m.styles.detail.Render("●")
			}
			countTag := fmt.Sprintf("(%d files)", bk.count)
			missLen := 0
			if bk.missing {
				missLen = len(" [missing]")
			}
			name := truncate(bk.name, maxRow-len(countTag)-missLen-6)
			label := fmt.Sprintf("%s %s", name, countTag)
			if i == m.bucketCursor {
				line := m.styles.selected.Render("▸") + " " + dot + " " + m.styles.selected.Render(label)
				if bk.missing {
					line += " " + m.styles.errStyle.Render("[missing]")
				}
				b.WriteString(line + "\n")
			} else {
				line := "  " + dot + " " + label
				if bk.missing {
					line += " " + m.styles.errStyle.Render("[missing]")
				}
				b.WriteString(line + "\n")
			}
		}
	}

	b.WriteString("\n" + m.divider() + "\n")
	if len(m.buckets) > 0 {
		cur := m.buckets[m.bucketCursor]
		selInfo := ""
		if len(m.selectedBuckets) > 0 {
			selInfo = fmt.Sprintf("  Selected: %d", len(m.selectedBuckets))
		}
		status := ""
		if cur.missing {
			status = "  " + m.styles.errStyle.Render("missing on disk")
		}
		b.WriteString(m.styles.subtle.Render(fmt.Sprintf("Bucket %d/%d (%d files)%s", m.bucketCursor+1, len(m.buckets), cur.count, selInfo)) + status + "\n")
		b.WriteString(m.styles.detail.Render("Path: "+truncate(cur.name, maxRow-6)) + "\n")
		b.WriteString(m.styles.info.Render("Bucket: up (u) • up+ (U) • move (m) • delete (d)") + "\n")
	}
	b.WriteString(m.styles.selected.Render("add new (a)") + m.styles.subtle.Render(" • clean (c) • backup (b) • dupe (tab) • quit (q, ctrl+c)"))
}

func (m Model) renderConfirmClean(b *strings.Builder) {
	missingCount := 0
	for _, bk := range m.buckets {
		if bk.missing {
			missingCount++
		}
	}
	b.WriteString(m.styles.errStyle.Render("Confirm database clean") + "\n")
	b.WriteString(m.styles.subtle.Render("This removes missing buckets and stale file entries from the database. No files on disk will be deleted.") + "\n\n")
	b.WriteString(fmt.Sprintf("  Total buckets:   %d\n", len(m.buckets)))
	b.WriteString(fmt.Sprintf("  Missing buckets: %d\n", missingCount))
	b.WriteString("\n" + m.divider() + "\n")
	b.WriteString(m.styles.detail.Render("Clean the database now? [y/N]") + "\n")
	b.WriteString(m.styles.subtle.Render("confirm (y) • cancel (n, esc, enter)"))
}

func (m Model) renderConfirmDelete(b *strings.Builder) {
	maxRow := max(20, m.width-4)
	pending := m.pendingDeleteBuckets()
	totalFiles := 0
	for _, bk := range pending {
		totalFiles += bk.count
	}

	b.WriteString(m.styles.errStyle.Render(fmt.Sprintf("Confirm deletion of %d bucket(s) (%d indexed files)", len(pending), totalFiles)) + "\n")
	b.WriteString(m.styles.subtle.Render("This removes the buckets from the dupers database only. No files on disk will be deleted.") + "\n\n")

	limit := min(len(pending), m.listHeight())
	for i := range limit {
		bk := pending[i]
		countTag := fmt.Sprintf("(%d files)", bk.count)
		name := truncate(bk.name, maxRow-len(countTag)-4)
		b.WriteString(fmt.Sprintf("  - %s %s\n", name, m.styles.subtle.Render(countTag)))
	}
	if len(pending) > limit {
		b.WriteString(m.styles.subtle.Render(fmt.Sprintf("  ... and %d more bucket(s)\n", len(pending)-limit)))
	}

	b.WriteString("\n" + m.divider() + "\n")
	b.WriteString(m.styles.detail.Render("Remove these buckets from the database? [y/N]") + "\n")
	b.WriteString(m.styles.subtle.Render("confirm (y) • cancel (n, esc, enter)"))
}

func (m Model) renderSearch(b *strings.Builder) {
	maxRow := max(20, m.width-4)

	mode := fmt.Sprintf("filename-only: %v • exact-case: %v • matches: %d",
		m.filenameOnly, m.exactCase, len(m.results))
	b.WriteString(m.styles.dbBadge.Render("SEARCH") + " " + m.styles.subtle.Render(mode) + "\n")
	b.WriteString("Search: " + m.input.View() + "\n\n")

	if strings.TrimSpace(m.input.Value()) == "" {
		b.WriteString(m.styles.subtle.Render("  Start typing a filename or path fragment to search.") + "\n")
	} else if len(m.results) == 0 {
		b.WriteString(m.styles.subtle.Render("  No matching files found.") + "\n")
	} else {
		end := min(m.resultOffset+m.listHeight(), len(m.results))
		for i := m.resultOffset; i < end; i++ {
			r := m.results[i]
			p := truncate(r.path, maxRow)
			if i == m.resultCursor {
				b.WriteString(m.styles.selected.Render("▸") + " " + m.styles.selected.Render(p) + "\n")
			} else {
				b.WriteString("  " + p + "\n")
			}
		}
	}

	b.WriteString("\n" + m.divider() + "\n")
	if len(m.results) > 0 {
		cur := m.results[m.resultCursor]
		b.WriteString(m.styles.subtle.Render(fmt.Sprintf("Match %d/%d  Bucket: %s", m.resultCursor+1, len(m.results), truncate(cur.bucket, maxRow-24))) + "\n")
		b.WriteString(m.styles.info.Render(m.diskLine()) + "\n")
		b.WriteString(m.styles.detail.Render("Path: "+truncate(cur.path, maxRow-6)) + "\n")
	}
	b.WriteString(m.styles.subtle.Render("clear (esc) • filename (ctrl+n) • exact (ctrl+e) • stats (tab) • quit (ctrl+c)"))
}

func (m Model) renderStats(b *strings.Builder) {
	maxRow := max(20, m.width-4)
	b.WriteString(m.styles.dbBadge.Render("STATISTICS") + " " + m.styles.info.Render("Database and application information.") + "\n\n")

	dbPath := m.db.Path()
	missingCount := 0
	for _, bk := range m.buckets {
		if bk.missing {
			missingCount++
		}
	}

	b.WriteString(m.styles.title.Render("Database") + "\n")
	b.WriteString(fmt.Sprintf("  Location:  %s\n", truncate(dbPath, maxRow-13)))
	if info, err := os.Stat(dbPath); err == nil {
		size := uint64(max(0, info.Size()))
		b.WriteString(fmt.Sprintf("  File size: %s (%v)\n", humanize.Bytes(size), info.Mode()))
		b.WriteString(fmt.Sprintf("  Modified:  %s\n", info.ModTime().Local().Format("02 Jan 2006 15:04:05")))
	}
	b.WriteString(fmt.Sprintf("  Buckets:   %d (%d missing on disk)\n", len(m.buckets), missingCount))
	b.WriteString(fmt.Sprintf("  Files:     %d indexed\n\n", m.totalItems))

	ver := m.version
	if ver == "" {
		ver = "0.0.0"
	}
	build := versioninfo.Short()
	if build == "" {
		build = "n/a"
	}
	exe, _ := os.Executable()

	b.WriteString(m.styles.title.Render("Application") + "\n")
	b.WriteString(fmt.Sprintf("  Version:   dupers v%s\n", ver))
	b.WriteString(fmt.Sprintf("  Build:     %s\n", build))
	b.WriteString(fmt.Sprintf("  Platform:  %s/%s\n", runtime.GOOS, runtime.GOARCH))
	b.WriteString(fmt.Sprintf("  Go:        %s\n", strings.Replace(runtime.Version(), "go", "v", 1)))
	b.WriteString(fmt.Sprintf("  Path:      %s\n", truncate(exe, maxRow-13)))

	b.WriteString("\n" + m.divider() + "\n")
	b.WriteString(m.styles.subtle.Render("buckets (tab) • quit (q, ctrl+c)"))
}
