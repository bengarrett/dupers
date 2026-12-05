// © Ben Garrett https://github.com/bengarrett/dupers

// Package tui provides an interactive terminal UI for browsing buckets and searching dupers.
package tui

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/bengarrett/dupers/pkg/database"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	bolt "go.etcd.io/bbolt"
	bberr "go.etcd.io/bbolt/errors"
)

type tab int

const (
	tabBuckets tab = iota
	tabSearch
)

type bucketInfo struct {
	name  string
	count int
}

type itemEntry struct {
	path     string
	shortSum string
	fullSum  string
}

type searchResult struct {
	path   string
	bucket string
}

type styles struct {
	title     lipgloss.Style
	activeTab lipgloss.Style
	tab       lipgloss.Style
	selected  lipgloss.Style
	subtle    lipgloss.Style
	info      lipgloss.Style
	detail    lipgloss.Style
	errStyle  lipgloss.Style
}

func makeStyles(mono bool) styles {
	if mono {
		return styles{
			title:     lipgloss.NewStyle().Bold(true),
			activeTab: lipgloss.NewStyle().Bold(true).Underline(true),
			tab:       lipgloss.NewStyle(),
			selected:  lipgloss.NewStyle().Bold(true),
			subtle:    lipgloss.NewStyle(),
			info:      lipgloss.NewStyle(),
			detail:    lipgloss.NewStyle().Bold(true),
			errStyle:  lipgloss.NewStyle().Bold(true),
		}
	}
	return styles{
		title:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("63")),
		activeTab: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("229")).Background(lipgloss.Color("63")).Padding(0, 1),
		tab:       lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Padding(0, 1),
		selected:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("86")),
		subtle:    lipgloss.NewStyle().Foreground(lipgloss.Color("241")),
		info:      lipgloss.NewStyle().Foreground(lipgloss.Color("250")),
		detail:    lipgloss.NewStyle().Foreground(lipgloss.Color("229")),
		errStyle:  lipgloss.NewStyle().Foreground(lipgloss.Color("196")),
	}
}

// Model holds the state for the dupers TUI.
type Model struct {
	db     *bolt.DB
	styles styles

	activeTab tab
	width     int
	height    int
	errMsg    string

	// Buckets tab state
	buckets      []bucketInfo
	totalItems   int
	bucketCursor int
	bucketOffset int
	viewingItems bool
	activeBucket string
	items        []itemEntry
	itemCursor   int
	itemOffset   int

	// Search tab state
	input        textinput.Model
	filenameOnly bool
	exactCase    bool
	results      []searchResult
	resultCursor int
	resultOffset int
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

	m := Model{
		db:        db,
		styles:    makeStyles(mono),
		activeTab: tabBuckets,
		width:     80,
		height:    24,
		input:     ti,
	}
	if err := m.loadBuckets(); err != nil {
		return Model{}, err
	}
	return m, nil
}

// Run launches the interactive TUI.
func Run(db *bolt.DB, mono bool) error {
	m, err := New(db, mono)
	if err != nil {
		return err
	}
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
		m.buckets = append(m.buckets, bucketInfo{name: name, count: n})
		m.totalItems += n
	}
	return nil
}

func (m *Model) loadItems(bucket string) {
	list, err := database.List(m.db, bucket)
	if err != nil {
		m.errMsg = err.Error()
		return
	}
	m.errMsg = ""
	entries := make([]itemEntry, 0, len(list))
	for p, sum := range list {
		entries = append(entries, itemEntry{
			path:     string(p),
			shortSum: hex.EncodeToString(sum[:6]),
			fullSum:  hex.EncodeToString(sum[:]),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].path < entries[j].path
	})
	m.activeBucket = bucket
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
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if msg.Width > 12 {
			m.input.Width = msg.Width - 12
		}
		return m, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "tab":
			if m.activeTab == tabBuckets {
				m.activeTab = tabSearch
				m.input.Focus()
				return m, textinput.Blink
			}
			m.activeTab = tabBuckets
			m.input.Blur()
			return m, nil
		}

		if m.activeTab == tabBuckets {
			return m.updateBuckets(msg)
		}
		return m.updateSearch(msg)
	}
	return m, nil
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
	case "q", "esc":
		return m, tea.Quit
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
			m.loadItems(m.buckets[m.bucketCursor].name)
		}
	}
	return m, nil
}

func (m Model) updateSearch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		return m, tea.Quit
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

func (m Model) listHeight() int {
	// Reserve rows for header, description, detail bar, divider, and footer
	h := m.height - 11
	if h < 4 {
		return 4
	}
	return h
}

func truncate(s string, maxWidth int) string {
	if maxWidth <= 3 || len(s) <= maxWidth {
		return s
	}
	return "..." + s[len(s)-(maxWidth-3):]
}

func (m Model) divider() string {
	w := m.width
	if w <= 0 {
		w = 80
	}
	return m.styles.subtle.Render(strings.Repeat("-", w))
}

// View implements tea.Model.
func (m Model) View() string {
	var b strings.Builder

	bTab := m.styles.tab.Render("1: Buckets")
	sTab := m.styles.tab.Render("2: Search")
	if m.activeTab == tabBuckets {
		bTab = m.styles.activeTab.Render("1: Buckets")
	} else {
		sTab = m.styles.activeTab.Render("2: Search")
	}

	summary := m.styles.subtle.Render(fmt.Sprintf("%d buckets, %d indexed files", len(m.buckets), m.totalItems))
	b.WriteString(m.styles.title.Render("dupers") + "  " + bTab + " " + sTab + "  " + summary + "\n")
	b.WriteString(m.divider() + "\n")

	if m.errMsg != "" {
		b.WriteString(m.styles.errStyle.Render("Error: "+m.errMsg) + "\n")
	}

	if m.activeTab == tabBuckets {
		m.renderBuckets(&b)
	} else {
		m.renderSearch(&b)
	}

	return b.String()
}

func (m Model) renderBuckets(b *strings.Builder) {
	maxRow := max(20, m.width-4)

	if m.viewingItems {
		header := fmt.Sprintf("Bucket: %s (%d files)", truncate(m.activeBucket, maxRow-20), len(m.items))
		b.WriteString(m.styles.info.Render(header) + "\n")
		b.WriteString(m.styles.subtle.Render("SHA-256 prefix and relative path for each indexed file in this bucket.") + "\n\n")

		if len(m.items) == 0 {
			b.WriteString(m.styles.subtle.Render("  (empty bucket)") + "\n")
		} else {
			end := min(m.itemOffset+m.listHeight(), len(m.items))
			for i := m.itemOffset; i < end; i++ {
				it := m.items[i]
				rel := strings.TrimLeft(strings.TrimPrefix(it.path, m.activeBucket), `/\`)
				if rel == "" {
					rel = it.path
				}
				p := truncate(rel, maxRow-16)
				if i == m.itemCursor {
					b.WriteString("> " + m.styles.selected.Render(p) + "  " + m.styles.subtle.Render(it.shortSum) + "\n")
				} else {
					b.WriteString("  " + m.styles.subtle.Render(it.shortSum) + "  " + p + "\n")
				}
			}
		}

		b.WriteString("\n" + m.divider() + "\n")
		if len(m.items) > 0 {
			cur := m.items[m.itemCursor]
			b.WriteString(m.styles.subtle.Render(fmt.Sprintf("Item %d/%d  SHA-256: %s", m.itemCursor+1, len(m.items), cur.fullSum)) + "\n")
			b.WriteString(m.styles.detail.Render("Path: "+truncate(cur.path, maxRow-6)) + "\n")
		}
		b.WriteString(m.styles.subtle.Render("up/down/pgup/pgdn: scroll  left/esc: back to buckets  tab: search  q: quit"))
		return
	}

	b.WriteString(m.styles.info.Render("Indexed directories (buckets) stored in your dupers database.") + "\n")
	b.WriteString(m.styles.subtle.Render("Select a bucket and press Enter to browse its indexed files.") + "\n\n")

	if len(m.buckets) == 0 {
		b.WriteString(m.styles.subtle.Render("  No buckets in database. Run 'dupers up <dir>' to index a directory.") + "\n")
	} else {
		end := min(m.bucketOffset+m.listHeight(), len(m.buckets))
		for i := m.bucketOffset; i < end; i++ {
			bk := m.buckets[i]
			countTag := fmt.Sprintf("(%d files)", bk.count)
			name := truncate(bk.name, maxRow-len(countTag)-4)
			label := fmt.Sprintf("%s %s", name, countTag)
			if i == m.bucketCursor {
				b.WriteString("> " + m.styles.selected.Render(label) + "\n")
			} else {
				b.WriteString("  " + label + "\n")
			}
		}
	}

	b.WriteString("\n" + m.divider() + "\n")
	if len(m.buckets) > 0 {
		cur := m.buckets[m.bucketCursor]
		b.WriteString(m.styles.subtle.Render(fmt.Sprintf("Bucket %d/%d (%d files)", m.bucketCursor+1, len(m.buckets), cur.count)) + "\n")
		b.WriteString(m.styles.detail.Render("Path: "+truncate(cur.name, maxRow-6)) + "\n")
	}
	b.WriteString(m.styles.subtle.Render("up/down/pgup/pgdn: navigate  right/enter: view items  tab: search  q: quit"))
}

func (m Model) renderSearch(b *strings.Builder) {
	maxRow := max(20, m.width-4)

	b.WriteString(m.styles.info.Render("Live search across all indexed buckets (updates as you type).") + "\n")
	b.WriteString("Search: " + m.input.View() + "\n")
	mode := fmt.Sprintf("filename-only: %v (ctrl+n)  exact-case: %v (ctrl+e)  matches: %d",
		m.filenameOnly, m.exactCase, len(m.results))
	b.WriteString(m.styles.subtle.Render(mode) + "\n\n")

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
				b.WriteString("> " + m.styles.selected.Render(p) + "\n")
			} else {
				b.WriteString("  " + p + "\n")
			}
		}
	}

	b.WriteString("\n" + m.divider() + "\n")
	if len(m.results) > 0 {
		cur := m.results[m.resultCursor]
		b.WriteString(m.styles.subtle.Render(fmt.Sprintf("Match %d/%d  Bucket: %s", m.resultCursor+1, len(m.results), truncate(cur.bucket, maxRow-24))) + "\n")
		b.WriteString(m.styles.detail.Render("Path: "+truncate(cur.path, maxRow-6)) + "\n")
	}
	b.WriteString(m.styles.subtle.Render("type: search  up/down/pgup/pgdn: scroll  ctrl+n: filename  ctrl+e: exact  tab: buckets  esc: quit"))
}
