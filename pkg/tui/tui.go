// Package tui provides a terminal user interface for interacting with dupers.
//
// © Ben Garrett https://github.com/bengarrett/dupers
//
//nolint:ireturn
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
	"github.com/bengarrett/dupers/pkg/config"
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

const (
	fnBucket = "1"
	fnDupe   = "2"
	fnSearch = "3"
	fnStats  = "4"
)

type screen int

const (
	tabBuckets screen = iota
	tabDupe
	tabSearch
	tabStats
)

func (s screen) String() string {
	switch s {
	case tabBuckets:
		return "F" + fnBucket + ": Buckets"
	case tabDupe:
		return "F" + fnDupe + ": Dupe"
	case tabSearch:
		return "F" + fnSearch + ": Search"
	case tabStats:
		return "F" + fnStats + ": Stats"
	default:
		return ""
	}
}

const (
	sep     = " • "
	cursor  = "▸"
	checked = "●"
	uncheck = "○"

	actionMS = 100

	backspace = "backspace"
	ctrlc     = "ctrl+c"
	down      = "down"
	enter     = "enter"
	esc       = "esc"
	left      = "left"
	pgdown    = "pgdown"
	pgup      = "pgup"
	quit      = "q"
	right     = "right"
	shiftTab  = "shift+tab"
	tab       = "tab"

	defaultWidth      = 80
	defaultHeight     = 24
	minRowWidth       = 20
	rowMargin         = 4
	numTabs           = 4
	listChromeRows    = 16 // rows reserved for tabs, header/search bar, detail bar, divider, and footer
	minListHeight     = 4
	fixedFooterLines  = 5
	searchCharLimit   = 256
	searchInputWidth  = 50
	searchPlaceholder = "  Type to search filenames or paths…" // leading spaces are intentional
	mimeSniffBytes    = 512
	minScanDisplay    = 50 * time.Millisecond

	colorAccent    = lipgloss.Color("63")  // purple/indigo accent for title, active tab, and header borders
	colorHighlight = lipgloss.Color("229") // pale yellow for active tab text and detail bar
	colorSelected  = lipgloss.Color("86")  // cyan/aqua for selected items and highlights
	colorTabText   = lipgloss.Color("245") // medium grey for inactive tab labels
	colorTabBorder = lipgloss.Color("238") // dark grey for inactive tab borders
	colorSubtle    = lipgloss.Color("241") // muted grey for secondary text and dividers
	colorInfo      = lipgloss.Color("250") // light grey for descriptions and info text
	colorBadgeFg   = lipgloss.Color("16")  // near-black text on badge backgrounds
	colorBadgeBg   = lipgloss.Color("214") // orange background for mode badges
	colorDBBadgeBg = lipgloss.Color("78")  // green background for database badges
	colorDir       = lipgloss.Color("75")  // sky blue for directory names
	colorError     = lipgloss.Color("196") // bright red for errors and warnings

	badgeDatabase    = "DATABASE"
	badgeBucketItems = "BUCKET ITEMS"
	badgeSearch      = "SEARCH"
	badgeStatistics  = "STATISTICS"
	badgeFilesystem  = "FILESYSTEM"
	badgeAddBucket   = "ADD BUCKET"
	badgeMoveBucket  = "MOVE BUCKET"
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
	opID     uint64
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
			title: lipgloss.NewStyle().Bold(true).Border(
				lipgloss.NormalBorder(), false, false, true, false).Padding(1, 1, 0, 0),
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
		title: lipgloss.NewStyle().Bold(true).Foreground(
			colorAccent).Border(lipgloss.NormalBorder(), false, false, true, false).BorderForeground(
			colorAccent).Padding(1, 1, 0, 0),
		activeTab: lipgloss.NewStyle().Bold(true).Foreground(
			colorHighlight).Border(activeBorder, true).BorderForeground(
			colorAccent).Padding(0, 1),
		tab: lipgloss.NewStyle().Foreground(
			colorTabText).Border(inactiveBorder, true).BorderForeground(
			colorTabBorder).BorderBottomForeground(colorAccent).Padding(0, 1),
		selected: lipgloss.NewStyle().Bold(true).Foreground(colorSelected),
		subtle:   lipgloss.NewStyle().Foreground(colorSubtle),
		info:     lipgloss.NewStyle().Foreground(colorInfo),
		detail:   lipgloss.NewStyle().Foreground(colorHighlight),
		badge: lipgloss.NewStyle().Bold(true).Foreground(
			colorBadgeFg).Background(colorBadgeBg).Padding(0, 1),
		dbBadge: lipgloss.NewStyle().Bold(true).Foreground(
			colorBadgeFg).Background(colorDBBadgeBg).Padding(0, 1),
		dir:      lipgloss.NewStyle().Foreground(colorDir),
		errStyle: lipgloss.NewStyle().Foreground(colorError),
	}
}

type bucketState struct {
	buckets         []bucketInfo
	totalItems      int
	bucketCursor    int
	bucketOffset    int
	selectedBuckets map[string]bool
	okDelete        bool
	okClean         bool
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
}

type moveState struct {
	okAdd       bool
	okMove      bool
	okDupeMove  bool
	moveSource  string
	moveTarget  string
	moveDir     string
	moveEntries []fsEntry
	moveCursor  int
	moveOffset  int
}

type searchState struct {
	input        textinput.Model
	filenameOnly bool
	exactCase    bool
	results      []searchResult
	resultCursor int
	resultOffset int
}

type dupeState struct {
	dupeDir          string
	dupeEntries      []fsEntry
	dupeBrowseCursor int
	dupeBrowseOffset int
	dupeScanning     bool
	dupeCancel       context.CancelFunc
	dupeScanned      int
	dupeMatches      []dupeMatch
	dupeCursor       int
	dupeOffset       int
	dupeSelected     map[string]bool
	dupeViewing      bool
	okDupeDelete     bool
}

type inspectState struct {
	spinner     spinner.Model
	inspectPath string
	inspectInfo string
	inspecting  bool
	opStart     time.Time
	opProgress  *atomic.Int64
	opID        uint64
}

// Model holds the state for the interactive dupers TUI, implementing
// Bubble Tea's tea.Model interface across the Buckets, Dupe, Search, and Stats tabs.
type Model struct {
	bucketState
	moveState
	searchState
	dupeState
	inspectState

	db          *bolt.DB
	version     string
	styles      styles
	display     screen
	width       int
	height      int
	settings    config.Settings
	statsCursor int
	errMsg      string
	warnMsg     string
	statusMsg   string
}

// New returns a new Model using the given bolt database.
// The mono argument turns off color styling for the text user interface.
func New(db *bolt.DB, mono bool) (*Model, error) {
	if db == nil {
		return nil, bberr.ErrDatabaseNotOpen
	}

	ti := textinput.New()
	ti.Placeholder = searchPlaceholder
	ti.CharLimit = searchCharLimit
	ti.Width = searchInputWidth

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	startDir, err := os.Getwd()
	if err != nil {
		startDir, _ = os.UserHomeDir()
	}

	//nolint:exhaustruct_v5
	m := &Model{
		db:              db,
		styles:          makeStyles(mono),
		display:         tabBuckets,
		width:           defaultWidth,
		height:          defaultHeight,
		settings:        config.Load(),
		statsCursor:     -1,
		selectedBuckets: make(map[string]bool),
		input:           ti,
		dupeSelected:    make(map[string]bool),
		dupeDir:         startDir,
		spinner:         sp,
	}
	if err := m.loadBuckets(); err != nil {
		return nil, err
	}
	m.readDupe(startDir)
	return m, nil
}

// Run starts the interactive terminal interface.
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

// Init is a requirement by the tea package.
func (m *Model) Init() tea.Cmd {
	return nil
}

// Update handles the keyboard input, terminal resize events,
// spinner ticks, and completion messages.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case dupeComplete:
		return m.handleDupeScanDone(msg)
	case updateDoneMsg:
		return m.handleUpdateDone(msg)
	case backupDoneMsg:
		return m.handleBackupDone(msg)
	case cleanDoneMsg:
		return m.handleCleanDone(msg)
	case inspectMsg:
		if msg.path == m.inspectPath {
			m.inspectInfo = msg.info
			m.inspecting = false
		}
	case spinner.TickMsg:
		if m.inspecting || m.busy() {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		const inputPad = 12
		if msg.Width > inputPad {
			m.input.Width = msg.Width - inputPad
		}
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

// View renders the tabbed header, status line, active view,
// and a pinned footer, sized to the terminal.
func (m *Model) View() string {
	var b strings.Builder
	m.viewHeader(&b)
	m.viewStatus(&b)
	if m.viewBusy(&b) {
		return b.String()
	}
	if m.viewOverlay(&b) {
		return m.pinFooter(b.String())
	}
	switch m.display {
	case tabBuckets:
		m.viewBuckets(&b)
	case tabSearch:
		m.viewSearch(&b)
	case tabDupe:
		m.viewDupe(&b)
	case tabStats:
		m.viewStats(&b)
	}
	return m.pinFooter(b.String())
}

func (m *Model) tab(s screen) string {
	if s == m.display {
		return m.styles.activeTab.Render(s.String())
	}
	return m.styles.tab.Render(s.String())
}

func (m *Model) viewHeader(b *strings.Builder) {
	sides := []bool{false, false, true, false}
	pads := []int{1, 0, 0, 0}
	summaryText := fmt.Sprintf("  %d buckets, %d indexed files", len(m.buckets), m.totalItems)
	summaryStyle := m.styles.subtle.Border(
		lipgloss.NormalBorder(), sides...).BorderForeground(colorAccent).Padding(pads...)
	if len(m.buckets) == 0 && m.totalItems == 0 {
		summaryStyle = m.styles.errStyle.Border(
			lipgloss.NormalBorder(), sides...).BorderForeground(colorAccent).Padding(pads...)
	}
	summary := summaryStyle.Render(summaryText)
	tabs := lipgloss.JoinHorizontal(
		lipgloss.Bottom,
		m.styles.title.Render("dupers"),
		m.tab(tabBuckets),
		m.tab(tabDupe),
		m.tab(tabSearch),
		m.tab(tabStats),
	)
	headerRow := lipgloss.JoinHorizontal(lipgloss.Bottom, tabs, summary)
	// Drop the summary when the header would overflow the terminal width,
	// since wrapped header lines cause a double-header glitch in Windows Terminal.
	if m.width > 0 && lipgloss.Width(headerRow) > m.width {
		headerRow = tabs
	}
	if rem := m.width - lipgloss.Width(headerRow); rem > 0 {
		gap := lipgloss.NewStyle().Border(
			lipgloss.NormalBorder(), sides...).BorderForeground(
			colorAccent).Padding(pads...).Render(strings.Repeat(" ", rem))
		headerRow = lipgloss.JoinHorizontal(lipgloss.Bottom, headerRow, gap)
	}
	b.WriteString(headerRow)
	b.WriteString("\n")
}

func (m *Model) clearMessages() {
	m.errMsg = ""
	m.warnMsg = ""
	m.statusMsg = ""
}

func (m *Model) viewStatus(b *strings.Builder) {
	switch {
	case m.errMsg != "":
		b.WriteString(m.styles.errStyle.Render("Error: " + m.errMsg))
	case m.warnMsg != "":
		b.WriteString(m.styles.errStyle.Render(m.warnMsg))
	case m.statusMsg != "" && strings.Contains(m.statusMsg, "no duplicates found"):
		b.WriteString(m.styles.subtle.Render(m.statusMsg))
	case m.statusMsg != "":
		b.WriteString(m.styles.selected.Render(m.statusMsg))
	}
	b.WriteString("\n")
}

func (m *Model) viewBusy(b *strings.Builder) bool {
	switch {
	case m.cleaning:
		b.WriteString(m.styles.info.Render(m.spinner.View() +
			" Cleaning database (removing missing buckets and stale entries)..."))
		b.WriteString("\n")
		return true
	case m.backingUp:
		b.WriteString(m.styles.info.Render(m.spinner.View() + " Backing up database..."))
		b.WriteString("\n")
		return true
	case m.updating:
		label := " Updating bucket(s)..."
		if m.updatingArchive {
			label = " Updating bucket(s) with archive scan..."
		}
		b.WriteString(m.styles.info.Render(m.spinner.View() + label + m.progressSuffix()))
		b.WriteString("\n\n")
		b.WriteString(m.styles.subtle.Render(joinSep("cancel ("+esc+")", "quit ("+ctrlc+")")))
		return true
	case m.dupeScanning:
		b.WriteString(m.styles.info.Render(m.spinner.View() + " Scanning for duplicates..." + m.progressSuffix()))
		b.WriteString("\n\n")
		b.WriteString(m.styles.subtle.Render(joinSep("cancel ("+esc+")", "quit ("+ctrlc+")")))
		return true
	default:
		return false
	}
}

func (m *Model) viewOverlay(b *strings.Builder) bool {
	switch {
	case m.okDupeDelete:
		m.viewDupeDelete(b)
	case m.okDupeMove:
		m.viewDupeMove(b)
	case m.okDelete:
		m.viewDelete(b)
	case m.okClean:
		m.viewClean(b)
	case m.okMove:
		m.viewMove(b)
	case m.okAdd:
		m.viewAdd(b)
	default:
		return false
	}
	return true
}

func (m *Model) busy() bool {
	return m.cleaning || m.backingUp || m.dupeScanning || m.updating
}

func (m *Model) handleBackupDone(msg backupDoneMsg) (tea.Model, tea.Cmd) {
	m.backingUp = false
	if msg.err != nil {
		m.errMsg = msg.err.Error()
		return m, nil
	}
	size := uint64(max(0, msg.written))
	m.statusMsg = fmt.Sprintf("Backup saved: %s (%s)", msg.path, humanize.Bytes(size))
	return m, nil
}

func (m *Model) handleDupeScanDone(msg dupeComplete) (tea.Model, tea.Cmd) {
	if !m.dupeScanning || msg.opID != m.opID {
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
		m.statusMsg = fmt.Sprintf("Scanned %d %s: %d %s found.",
			msg.scanned, fileWord, len(msg.matches), dupeWord)
	} else {
		m.dupeViewing = false
		m.statusMsg = fmt.Sprintf("Scanned %d %s: no duplicates found.", msg.scanned, fileWord)
	}
	return m, m.inspectSelected()
}

func (m *Model) handleUpdateDone(msg updateDoneMsg) (tea.Model, tea.Cmd) {
	if !m.updating || msg.opID != m.opID {
		return m, nil
	}
	m.updating = false
	m.updateCancel = nil
	switch {
	case errors.Is(msg.err, context.Canceled):
		m.warnMsg = "Update cancelled."
	case msg.err != nil:
		m.errMsg = msg.err.Error()
	default:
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
}

func (m *Model) handleCleanDone(msg cleanDoneMsg) (tea.Model, tea.Cmd) {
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
}

func (m *Model) handleBusyKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case ctrlc:
		if m.dupeCancel != nil {
			m.dupeCancel()
		}
		if m.updateCancel != nil {
			m.updateCancel()
		}
		return m, tea.Quit
	case esc:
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

func (m *Model) switchTab(s screen) (tea.Model, tea.Cmd) {
	m.display = s
	if s == tabSearch {
		m.input.Focus()
		return m, tea.Batch(textinput.Blink, m.inspectSelected())
	}
	m.input.Blur()
	return m, m.inspectSelected()
}

func (m *Model) handleOverlayKey(msg tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	switch {
	case m.okDelete:
		um, cmd := m.doDelete(msg)
		return um, cmd, true
	case m.okClean:
		um, cmd := m.doClean(msg)
		return um, cmd, true
	case m.okDupeDelete:
		um, cmd := m.doDupeDelete(msg)
		return um, cmd, true
	case m.okDupeMove:
		um, cmd := m.doMove(msg)
		return um, cmd, true
	case m.okMove:
		um, cmd := m.doBucketMove(msg)
		return um, cmd, true
	case m.okAdd:
		um, cmd := m.doBucketAdd(msg)
		return um, cmd, true
	default:
		return m, nil, false
	}
}

func (m *Model) handleGlobalKey(key string) (tea.Model, tea.Cmd, bool) {
	switch key {
	case ctrlc:
		return m, tea.Quit, true
	case "f" + fnBucket:
		um, cmd := m.switchTab(tabBuckets)
		return um, cmd, true
	case "f" + fnDupe:
		um, cmd := m.switchTab(tabDupe)
		return um, cmd, true
	case "f" + fnSearch:
		um, cmd := m.switchTab(tabSearch)
		return um, cmd, true
	case "f" + fnStats:
		um, cmd := m.switchTab(tabStats)
		return um, cmd, true
	case tab:
		um, cmd := m.switchTab((m.display + 1) % numTabs)
		return um, cmd, true
	case shiftTab:
		um, cmd := m.switchTab((m.display + numTabs - 1) % numTabs)
		return um, cmd, true
	default:
		return m, nil, false
	}
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.busy() {
		return m.handleBusyKey(msg)
	}
	if um, cmd, ok := m.handleOverlayKey(msg); ok {
		return um, cmd
	}
	if um, cmd, ok := m.handleGlobalKey(msg.String()); ok {
		return um, cmd
	}

	var updated tea.Model
	var cmd tea.Cmd
	switch m.display {
	case tabBuckets:
		updated, cmd = m.updateBuckets(msg)
	case tabSearch:
		updated, cmd = m.updateSearch(msg)
	case tabDupe:
		updated, cmd = m.updateDupe(msg)
	case tabStats:
		return m.updateStats(msg)
	}
	if um, ok := updated.(*Model); ok {
		if ic := um.inspectSelected(); ic != nil {
			return um, tea.Batch(cmd, ic)
		}
		return um, cmd
	}
	return updated, cmd
}

func (m *Model) selectedPath() string {
	if m.okDelete || m.okClean || m.okDupeDelete {
		return ""
	}
	if m.display == tabBuckets && m.viewingItems && len(m.items) > 0 {
		return m.items[m.itemCursor].path
	}
	if m.display == tabSearch && len(m.results) > 0 {
		return m.results[m.resultCursor].path
	}
	if m.display == tabDupe {
		if m.dupeViewing && len(m.dupeMatches) > 0 {
			return m.dupeMatches[m.dupeCursor].source
		}
		if !m.dupeViewing && len(m.dupeEntries) > 0 && !m.dupeEntries[m.dupeBrowseCursor].isDir {
			return filepath.Join(m.dupeDir, m.dupeEntries[m.dupeBrowseCursor].name)
		}
	}
	return ""
}

func (m *Model) inspectSelected() tea.Cmd {
	p := m.selectedPath()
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

func (m *Model) diskLine() string {
	if m.inspecting {
		return "Disk: " + m.spinner.View() + " inspecting..."
	}
	if m.inspectInfo != "" {
		return "Disk: " + m.inspectInfo
	}
	return "Disk: -"
}

func (m *Model) updateBuckets(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.viewingItems {
		return m.updateBucketItems(key)
	}
	if scrollList(key, &m.bucketCursor, &m.bucketOffset, len(m.buckets), m.listHeight()) {
		return m, nil
	}
	return m.handleBucketKey(key)
}

func (m *Model) updateBucketItems(key string) (tea.Model, tea.Cmd) {
	switch key {
	case quit:
		return m, tea.Quit
	case esc, backspace, left, "h":
		m.viewingItems = false
	default:
		scrollList(key, &m.itemCursor, &m.itemOffset, len(m.items), m.listHeight())
	}
	return m, nil
}

func (m *Model) handleBucketKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case quit:
		return m, tea.Quit
	case esc:
		if len(m.selectedBuckets) > 0 {
			m.selectedBuckets = make(map[string]bool)
			m.statusMsg = ""
		}
		return m, nil
	case "b":
		return m, m.startBackup()
	case "a":
		m.bucketAdd()
		return m, nil
	}
	if len(m.buckets) == 0 {
		return m, nil
	}
	return m.handleBucketAction(key)
}

func (m *Model) handleBucketAction(key string) (tea.Model, tea.Cmd) {
	switch key {
	case " ":
		m.toggleBucket()
	case "d", "delete":
		m.okDelete = true
		m.clearMessages()
	case "c":
		m.okClean = true
		m.clearMessages()
	case "m":
		m.moveBucket(m.buckets[m.bucketCursor].name)
	case "u", "U":
		return m, m.startBucketUpdate(key == "U")
	case enter, right, "l":
		m.openSelectedBuckets()
	}
	return m, nil
}

func (m *Model) toggleBucket() {
	if len(m.buckets) == 0 {
		return
	}
	name := m.buckets[m.bucketCursor].name
	if m.selectedBuckets[name] {
		delete(m.selectedBuckets, name)
	} else {
		m.selectedBuckets[name] = true
	}
	m.statusMsg = ""
}

func (m *Model) openSelectedBuckets() {
	if len(m.buckets) == 0 {
		return
	}
	pending := m.targetBuckets()
	names := make([]string, 0, len(pending))
	for _, bk := range pending {
		names = append(names, bk.name)
	}
	m.loadItems(names...)
}

func (m *Model) startBackup() tea.Cmd {
	m.backingUp = true
	m.clearMessages()
	db := m.db
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		dest, written, err := database.BackupDB(db)
		return backupDoneMsg{path: dest, written: written, err: err}
	})
}

func (m *Model) startBucketUpdate(archives bool) tea.Cmd {
	pending := m.targetBuckets()
	ctx, cancel := context.WithCancel(context.Background())
	m.updateCancel = cancel
	m.updating = true
	m.updatingArchive = archives
	m.opStart = time.Now()
	m.opProgress = new(atomic.Int64)
	m.opID++
	opID := m.opID
	m.clearMessages()
	db := m.db
	progress := m.opProgress
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		defer cancel()
		return runBucketUpdates(ctx, db, pending, archives, progress, opID)
	})
}

func runBucketUpdates(
	ctx context.Context, db *bolt.DB, pending []bucketInfo, archives bool, progress *atomic.Int64, opID uint64,
) updateDoneMsg {
	cfg := dupe.Config{Progress: progress, Quiet: true} //nolint:exhaustruct_v5
	updated := 0
	for _, bk := range pending {
		if ctx.Err() != nil {
			return updateDoneMsg{opID: opID, count: updated, archives: archives, err: ctx.Err()}
		}
		var err error
		if archives {
			err = cfg.WalkArchiverContext(ctx, db, dupe.Bucket(bk.name))
		} else {
			err = cfg.WalkDirContext(ctx, db, dupe.Bucket(bk.name))
		}
		if err != nil {
			return updateDoneMsg{opID: opID, count: updated, archives: archives, err: err}
		}
		updated++
	}
	return updateDoneMsg{opID: opID, count: updated, archives: archives, err: nil}
}

func (m *Model) targetBuckets() []bucketInfo {
	if len(m.selectedBuckets) == 0 {
		if m.bucketCursor < 0 || m.bucketCursor >= len(m.buckets) {
			return []bucketInfo{}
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

func (m *Model) doDelete(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case ctrlc:
		return m, tea.Quit
	case "n", "N", esc, enter:
		m.okDelete = false
		return m, nil
	case "y", "Y":
		pending := m.targetBuckets()
		removed := 0
		for _, bk := range pending {
			if err := database.Remove(m.db, bk.name); err != nil {
				m.errMsg = err.Error()
				break
			}
			delete(m.selectedBuckets, bk.name)
			removed++
		}
		m.okDelete = false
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

func (m *Model) doClean(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case ctrlc:
		return m, tea.Quit
	case "n", "N", esc, enter:
		m.okClean = false
		return m, nil
	case "y", "Y":
		m.okClean = false
		m.cleaning = true
		m.clearMessages()
		db := m.db
		return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
			return cleanDoneMsg{err: database.Clean(db, true, false)}
		})
	}
	return m, nil
}

func (m *Model) updateSearch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case esc:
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
	case "up", down, pgup, pgdown:
		scrollList(key, &m.resultCursor, &m.resultOffset, len(m.results), m.listHeight())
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
		missing := statErr != nil || info == nil || !info.IsDir()
		m.buckets = append(m.buckets, bucketInfo{name: name, count: n, missing: missing})
		m.totalItems += n
	}
	if m.bucketCursor >= len(m.buckets) {
		m.bucketCursor = max(0, len(m.buckets)-1)
	}
	if m.bucketOffset > m.bucketCursor {
		m.bucketOffset = m.bucketCursor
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
		if errors.Is(err, database.ErrEmpty) {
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

func detectMIME(path string) string {
	r, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return ""
	}
	defer func() { _ = r.Close() }()

	f, err := r.Open(filepath.Base(path))
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	buf := make([]byte, mimeSniffBytes)
	n, err := f.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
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
			return fmt.Sprintf("inside archive %s (%s)",
				filepath.Base(archPath), humanize.Bytes(size))
		}
		if os.IsNotExist(err) {
			return "missing on disk"
		}
		return err.Error()
	}
	size := uint64(max(0, info.Size()))
	summary := fmt.Sprintf("%s, modified %s",
		humanize.Bytes(size), info.ModTime().Format("02 Jan 2006 15:04"))
	if mime := detectMIME(path); mime != "" {
		summary += ", " + mime
	}
	return summary
}

func (m *Model) listHeight() int {
	return max(minListHeight, m.height-listChromeRows)
}

func trimPathPrefix(path, prefix string) string {
	if runtime.GOOS == dupe.WinOS && len(path) >= len(prefix) && strings.EqualFold(path[:len(prefix)], prefix) {
		return path[len(prefix):]
	}
	return strings.TrimPrefix(path, prefix)
}

func truncate(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	return "…" + string(r[len(r)-(maxWidth-1):])
}

func (m *Model) progressSuffix() string {
	var count int64
	if m.opProgress != nil {
		count = m.opProgress.Load()
	}
	word := "files"
	if count == 1 {
		word = "file"
	}
	elapsed := time.Since(m.opStart).Truncate(actionMS * time.Millisecond)
	return fmt.Sprintf(" %d %s scanned (%s)", count, word, elapsed)
}

func (m *Model) pinFooter(s string) string {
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

	// Keep the divider at a fixed row (fixedFooterLines from bottom) across all tabs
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
	if maxTop := m.height - bottomLines; maxTop > 0 && topLines > maxTop {
		tLines := strings.Split(top, "\n")
		top = strings.Join(tLines[:maxTop], "\n")
		return top + "\n" + bottom
	}
	pad := m.height - topLines - bottomLines
	if pad < 1 {
		return top + "\n" + bottom
	}
	return top + strings.Repeat("\n", pad) + bottom
}

func joinSep(parts ...string) string {
	return strings.Join(parts, sep)
}

func (m *Model) maxRowWidth() int {
	return max(minRowWidth, m.width-rowMargin)
}

func (m *Model) divider() string {
	w := m.width
	if w <= 0 {
		w = 80
	}
	return m.styles.subtle.Render(strings.Repeat("─", w))
}

func (m *Model) viewBuckets(b *strings.Builder) {
	maxRow := m.maxRowWidth()

	if m.viewingItems {
		m.renderBucketItems(b, maxRow)
		return
	}

	b.WriteString(m.styles.dbBadge.Render(badgeDatabase))
	b.WriteString(" ")
	b.WriteString(m.styles.info.Render("Indexed directories (buckets) stored in your dupers database."))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(
		"Press Enter/Right to browse files, Space to select, Esc to unselect, or d to delete."))
	b.WriteString("\n\n")

	if len(m.buckets) == 0 {
		b.WriteString(m.styles.info.Render("  No buckets in database. Press "))
		b.WriteString(m.styles.selected.Render("(a)"))
		b.WriteString(m.styles.info.Render(" to add a directory."))
		b.WriteString("\n\n")
		b.WriteString(m.styles.subtle.Render("  A bucket is a directory whose file checksums are indexed,"))
		b.WriteString("\n")
		b.WriteString(m.styles.subtle.Render("  so you can run fast duplicate checks (F2) and searches (F3)."))
		b.WriteString("\n")
	} else {
		m.renderBucketRows(b, maxRow)
	}

	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	if len(m.buckets) > 0 {
		cur := m.buckets[m.bucketCursor]
		selInfo := ""
		if len(m.selectedBuckets) > 0 {
			selInfo = fmt.Sprintf("  Selected: %d", len(m.selectedBuckets))
		}
		b.WriteString(m.styles.subtle.Render(
			fmt.Sprintf("Bucket %d/%d (%d files)%s", m.bucketCursor+1, len(m.buckets), cur.count, selInfo)))
		if cur.missing {
			b.WriteString("  ")
			b.WriteString(m.styles.errStyle.Render("missing on disk"))
		}
		b.WriteString("\n")
		const label = "Path: "
		b.WriteString(m.styles.detail.Render(label + truncate(cur.name, maxRow-len(label))))
		b.WriteString("\n")
		b.WriteString(m.styles.info.Render("Bucket: " + joinSep("up (u)", "up+ (U)", "move (m)", "delete (d)")))
		b.WriteString("\n")
	}
	b.WriteString(m.styles.selected.Render("add new (a)"))
	b.WriteString(m.styles.subtle.Render(sep + joinSep(
		"clean (c)", "backup (b)", "dupe ("+tab+")", "quit ("+quit+", "+ctrlc+")")))
}

func (m *Model) renderBucketItems(b *strings.Builder, maxRow int) {
	const (
		headerPad = 20
		pathPad   = 6
	)
	single := len(m.activeBuckets) == 1
	header := fmt.Sprintf("%d Selected Buckets (%d files)", len(m.activeBuckets), len(m.items))
	subtitle := "SHA-256 prefix and full path for indexed files across the selected buckets."
	if single {
		header = fmt.Sprintf("Bucket: %s (%d files)", truncate(m.activeBuckets[0], maxRow-headerPad), len(m.items))
		subtitle = "SHA-256 prefix and relative path for each indexed file in this bucket."
	}
	b.WriteString(m.styles.dbBadge.Render(badgeBucketItems))
	b.WriteString(" ")
	b.WriteString(m.styles.info.Render(header))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(subtitle))
	b.WriteString("\n\n")

	if len(m.items) == 0 {
		b.WriteString(m.styles.subtle.Render("  (empty)"))
		b.WriteString("\n")
	} else {
		m.renderBucketItemRows(b, maxRow, single)
	}

	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	if len(m.items) > 0 {
		cur := m.items[m.itemCursor]
		b.WriteString(m.styles.subtle.Render(
			fmt.Sprintf("Item %d/%d  SHA-256: %s", m.itemCursor+1, len(m.items), cur.fullSum)))
		b.WriteString("\n")
		b.WriteString(m.styles.info.Render(m.diskLine()))
		b.WriteString("\n")
		b.WriteString(m.styles.detail.Render("Path: " + truncate(cur.path, maxRow-pathPad)))
		b.WriteString("\n")
	}
	b.WriteString(m.styles.subtle.Render(joinSep(
		"back ("+esc+")", "dupe ("+tab+")", "quit ("+quit+", "+ctrlc+")")))
}

func (m *Model) renderBucketItemRows(b *strings.Builder, maxRow int, single bool) {
	const sumPad = 16
	end := min(m.itemOffset+m.listHeight(), len(m.items))
	for i := m.itemOffset; i < end; i++ {
		it := m.items[i]
		display := it.path
		if single {
			if rel := strings.TrimLeft(trimPathPrefix(it.path, it.bucket), `/\`); rel != "" {
				display = rel
			}
		}
		p := truncate(display, maxRow-sumPad)
		if i == m.itemCursor {
			// the swapped values for the active item is an intentional design choice
			fmt.Fprintf(b, "%s %s  %s\n",
				m.styles.selected.Render(cursor), m.styles.selected.Render(p), m.styles.subtle.Render(it.shortSum))
			continue
		}
		fmt.Fprintf(b, "  %s  %s\n", m.styles.subtle.Render(it.shortSum), p)
	}
}

func (m *Model) renderBucketRows(b *strings.Builder, maxRow int) {
	const namePad = 6
	end := min(m.bucketOffset+m.listHeight(), len(m.buckets))
	for i := m.bucketOffset; i < end; i++ {
		bk := m.buckets[i]
		dot := m.styles.subtle.Render(uncheck)
		if m.selectedBuckets[bk.name] {
			dot = m.styles.detail.Render(checked)
		}
		countTag := fmt.Sprintf("(%d files)", bk.count)
		missLen := 0
		if bk.missing {
			missLen = len(" [missing]")
		}
		name := truncate(bk.name, maxRow-len(countTag)-missLen-namePad)
		label := fmt.Sprintf("%s %s", name, countTag)
		if i == m.bucketCursor {
			fmt.Fprintf(b, "%s %s %s", m.styles.selected.Render(cursor), dot, m.styles.selected.Render(label))
		} else {
			fmt.Fprintf(b, "  %s %s", dot, label)
		}
		if bk.missing {
			b.WriteString(" ")
			b.WriteString(m.styles.errStyle.Render("[missing]"))
		}
		b.WriteString("\n")
	}
}

func (m *Model) viewClean(b *strings.Builder) {
	missingCount := 0
	for _, bk := range m.buckets {
		if bk.missing {
			missingCount++
		}
	}
	b.WriteString(m.styles.errStyle.Render("Confirm database clean"))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(
		"This removes missing buckets and stale file entries from the database. No files on disk will be deleted."))
	b.WriteString("\n\n")
	fmt.Fprintf(b, "  Total buckets:   %d\n", len(m.buckets))
	fmt.Fprintf(b, "  Missing buckets: %d\n", missingCount)
	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	b.WriteString(m.styles.detail.Render("Clean the database now? [y/N]"))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(joinSep("confirm (y)", "cancel (n, esc, "+enter+")")))
}

func (m *Model) viewDelete(b *strings.Builder) {
	maxRow := m.maxRowWidth()
	pending := m.targetBuckets()
	totalFiles := 0
	for _, bk := range pending {
		totalFiles += bk.count
	}

	b.WriteString(m.styles.errStyle.Render(
		fmt.Sprintf("Confirm deletion of %d bucket(s) (%d indexed files)", len(pending), totalFiles)))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(
		"This removes the buckets from the dupers database only. No files on disk will be deleted."))
	b.WriteString("\n\n")

	limit := min(len(pending), m.listHeight())
	const bulletPad = 4
	for i := range limit {
		bk := pending[i]
		countTag := fmt.Sprintf("(%d files)", bk.count)
		name := truncate(bk.name, maxRow-len(countTag)-bulletPad)
		fmt.Fprintf(b, "  - %s %s\n", name, m.styles.subtle.Render(countTag))
	}
	if len(pending) > limit {
		b.WriteString(m.styles.subtle.Render(fmt.Sprintf("  ... and %d more bucket(s)\n", len(pending)-limit)))
	}

	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	b.WriteString(m.styles.detail.Render("Remove these buckets from the database? [y/N]"))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(joinSep("confirm (y)", "cancel (n, esc, "+enter+")")))
}

func (m *Model) viewSearch(b *strings.Builder) { //nolint:funlen
	maxRow := m.maxRowWidth()

	active := m.styles.info.Bold(true)
	renderToggle := func(label string, on bool) string {
		if on {
			return active.Render(label)
		}
		return m.styles.subtle.Render(label)
	}
	b.WriteString(m.styles.dbBadge.Render(badgeSearch))
	b.WriteString(" ")
	b.WriteString(m.styles.info.Render("Start typing a filename or path fragment to search."))
	b.WriteString("\n")
	b.WriteString(joinSep(
		renderToggle(fmt.Sprintf("filename-only: %v", m.filenameOnly), m.filenameOnly),
		renderToggle(fmt.Sprintf("exact-case: %v", m.exactCase), m.exactCase),
		renderToggle(fmt.Sprintf("matches: %d", len(m.results)), len(m.results) > 0),
	))
	b.WriteString("\n\nSearch: ")
	b.WriteString(m.input.View())
	b.WriteString("\n")

	switch {
	case strings.TrimSpace(m.input.Value()) == "":
		b.WriteString("\n")
	case len(m.results) == 0:
		b.WriteString(m.styles.subtle.Render("  No matching files found."))
		b.WriteString("\n")
	default:
		end := min(m.resultOffset+m.listHeight(), len(m.results))
		for i := m.resultOffset; i < end; i++ {
			r := m.results[i]
			p := truncate(r.path, maxRow)
			if i == m.resultCursor {
				fmt.Fprintf(b, "%s %s\n", m.styles.selected.Render(cursor), m.styles.selected.Render(p))
			} else {
				fmt.Fprintf(b, "  %s\n", p)
			}
		}
	}

	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	if len(m.results) > 0 {
		cur := m.results[m.resultCursor]
		const pathLabel = "Path: "
		const metaPad = 24
		b.WriteString(m.styles.subtle.Render(
			fmt.Sprintf("Match %d/%d  Bucket: %s", m.resultCursor+1, len(m.results), truncate(cur.bucket, maxRow-metaPad))))
		b.WriteString("\n")
		b.WriteString(m.styles.info.Render(m.diskLine()))
		b.WriteString("\n")
		b.WriteString(m.styles.detail.Render(pathLabel + truncate(cur.path, maxRow-len(pathLabel))))
		b.WriteString("\n")
	}
	b.WriteString(m.styles.subtle.Render(
		joinSep("clear ("+esc+")", "filename (ctrl+n)", "exact (ctrl+e)", "stats ("+tab+")", "quit ("+ctrlc+")")))
}

func (m *Model) updateStats(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	const numOptions = 2
	switch msg.String() {
	case quit:
		return m, tea.Quit
	case esc:
		m.statsCursor = -1
	case "up", "k":
		if m.statsCursor <= 0 {
			m.statsCursor = numOptions - 1
		} else {
			m.statsCursor--
		}
	case "down", "j":
		if m.statsCursor < 0 || m.statsCursor >= numOptions-1 {
			m.statsCursor = 0
		} else {
			m.statsCursor++
		}
	case " ", enter:
		m.toggleStatsOption()
	}
	return m, nil
}

func (m *Model) toggleStatsOption() {
	if m.statsCursor < 0 {
		return
	}
	next := m.settings
	var status string
	switch m.statsCursor {
	case 0:
		next.DefaultTUI = !next.DefaultTUI
		if next.DefaultTUI {
			status = "Saved: dupers will launch the TUI by default."
		} else {
			status = "Saved: dupers will show help by default."
		}
	case 1:
		next.FastDupe = !next.FastDupe
		if next.FastDupe {
			status = "Saved: dupe scans will use -fast lookup by default."
		} else {
			status = "Saved: dupe scans will refresh buckets before comparing."
		}
	default:
		return
	}
	if err := config.Save(next); err != nil {
		m.errMsg = err.Error()
		m.statusMsg = ""
		return
	}
	m.settings = next
	m.clearMessages()
	m.statusMsg = status
}

func (m *Model) viewStats(b *strings.Builder) { //nolint:funlen
	maxRow := m.maxRowWidth()
	b.WriteString(m.styles.dbBadge.Render(badgeStatistics))
	b.WriteString(" ")
	b.WriteString(m.styles.info.Render("Database and application information."))
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render("Press Up/Down to select a configuration, and Space to change."))
	b.WriteString("\n")

	dbPath := m.db.Path()
	missingCount := 0
	for _, bk := range m.buckets {
		if bk.missing {
			missingCount++
		}
	}

	const compactStatsHeight = 28
	compact := m.height > 0 && m.height < compactStatsHeight

	b.WriteString(m.styles.title.Render("Configuration"))
	b.WriteString("\n")
	m.viewConfigRow(b, 0, m.settings.DefaultTUI,
		"Launch TUI by default when running dupers with no arguments")
	m.viewConfigRow(b, 1, m.settings.FastDupe,
		"Use -fast lookup by default for dupe scans")
	if !compact {
		b.WriteString("\n")
	}

	b.WriteString(m.styles.title.Render("Database"))
	b.WriteString("\n")
	const label = "  Location:  "
	fmt.Fprintf(b, "%s%s\n", label, truncate(dbPath, maxRow-len(label)))
	if info, err := os.Stat(dbPath); err == nil {
		size := uint64(max(0, info.Size()))
		if compact {
			fmt.Fprintf(b, "  Size:      %s  Modified: %s\n",
				humanize.Bytes(size),
				info.ModTime().Local().Format("02 Jan 2006 15:04")) //nolint:gosmopolitan
		} else {
			fmt.Fprintf(b, "  File size: %s (%v)\n", humanize.Bytes(size), info.Mode())
			fmt.Fprintf(b, "  Modified:  %s\n",
				info.ModTime().Local().Format("02 Jan 2006 15:04:05")) //nolint:gosmopolitan
		}
	}
	if compact {
		fmt.Fprintf(b, "  Buckets:   %d (%d missing)  Files: %d indexed\n",
			len(m.buckets), missingCount, m.totalItems)
	} else {
		fmt.Fprintf(b, "  Buckets:   %d (%d missing on disk)\n", len(m.buckets), missingCount)
		fmt.Fprintf(b, "  Files:     %d indexed\n\n", m.totalItems)
	}

	ver := m.version
	if ver == "" {
		ver = "0.0.0"
	}
	build := versioninfo.Short()
	if build == "" {
		build = "n/a"
	}
	exe, _ := os.Executable()
	goVer := strings.Replace(runtime.Version(), "go", "v", 1)

	b.WriteString(m.styles.title.Render("Application"))
	b.WriteString("\n")
	if compact {
		fmt.Fprintf(b, "  Version:   dupers v%s (%s/%s, %s, %s)\n",
			ver, runtime.GOOS, runtime.GOARCH, goVer, build)
	} else {
		fmt.Fprintf(b, "  Version:   dupers v%s\n", ver)
		fmt.Fprintf(b, "  Build:     %s\n", build)
		fmt.Fprintf(b, "  Platform:  %s/%s\n", runtime.GOOS, runtime.GOARCH)
		fmt.Fprintf(b, "  Go:        %s\n", goVer)
	}
	const pathLabel = "  Path:      "
	fmt.Fprintf(b, "%s%s\n", pathLabel, truncate(exe, maxRow-len(pathLabel)))
	b.WriteString("\n")
	b.WriteString(m.divider())
	b.WriteString("\n")
	b.WriteString(m.styles.subtle.Render(
		joinSep("toggle (space)", "buckets ("+tab+")", "quit ("+quit+", "+ctrlc+")")))
}

func (m *Model) viewConfigRow(b *strings.Builder, idx int, enabled bool, label string) {
	dot := m.styles.subtle.Render(uncheck)
	if enabled {
		dot = m.styles.detail.Render(checked)
	}
	if m.statsCursor == idx {
		fmt.Fprintf(b, "%s %s %s\n",
			m.styles.selected.Render(cursor),
			dot,
			m.styles.selected.Render(label))
		return
	}
	fmt.Fprintf(b, "  %s %s\n", dot, m.styles.info.Render(label))
}
