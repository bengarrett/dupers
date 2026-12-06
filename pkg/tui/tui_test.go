// © Ben Garrett https://github.com/bengarrett/dupers
package tui_test

import (
	"os"
	"strings"
	"testing"

	"github.com/bengarrett/dupers/internal/mock"
	"github.com/bengarrett/dupers/pkg/config"
	"github.com/bengarrett/dupers/pkg/database"
	"github.com/bengarrett/dupers/pkg/tui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/nalgeon/be"
)

func TestNew(t *testing.T) {
	_, err := tui.New(nil, false)
	be.Err(t, err)

	db, _ := mock.Database(t)
	defer db.Close()

	m, err := tui.New(db, true)
	be.Err(t, err, nil)
	view := m.View()
	be.True(t, strings.Contains(view, "Buckets"))
	be.True(t, strings.Contains(view, "bucket1"))
}

func TestBucketNavigation(t *testing.T) {
	db, _ := mock.Database(t)
	defer db.Close()

	m, err := tui.New(db, true)
	be.Err(t, err, nil)

	// Open first bucket
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	view := updated.View()
	be.True(t, strings.Contains(view, "0vlLaUEvzAWP"))

	// Return to bucket list
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyEsc})
	view = updated.View()
	be.True(t, strings.Contains(view, "clean (c)"))
}

func TestLiveSearch(t *testing.T) {
	db, _ := mock.Database(t)
	defer db.Close()

	m, err := tui.New(db, true)
	be.Err(t, err, nil)

	// Tab twice to reach 3: Search
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyTab})
	for _, r := range "0vlLaUEvzAWP" {
		updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	view := updated.View()
	be.True(t, strings.Contains(view, "matches: 1"))
	be.True(t, strings.Contains(view, "0vlLaUEvzAWP"))
}

func TestDeleteBuckets(t *testing.T) {
	db, _ := mock.Database(t)
	defer db.Close()

	m, err := tui.New(db, true)
	be.Err(t, err, nil)

	// Select first bucket with Space, move down, select second bucket with Space
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeySpace})
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyDown})
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeySpace})
	be.True(t, strings.Contains(updated.View(), "Selected: 2"))

	// Open confirmation dialog with 'd'
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	view := updated.View()
	be.True(t, strings.Contains(view, "Confirm deletion of 2 bucket(s)"))
	be.True(t, strings.Contains(view, "bucket1"))
	be.True(t, strings.Contains(view, "bucket2"))

	// Cancel with 'n'
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	be.True(t, strings.Contains(updated.View(), "Selected: 2"))

	// Open confirmation again and confirm with 'y'
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	view = updated.View()
	be.True(t, strings.Contains(view, "Removed 2 buckets from the database."))
	be.True(t, strings.Contains(view, "No buckets in database."))
}

func TestDupeTab(t *testing.T) {
	db, _ := mock.Database(t)
	defer db.Close()

	// Create a temp dir with a copy of mock item 0
	tmp := t.TempDir()
	srcData, err := os.ReadFile(mock.Item(t, 0))
	be.Err(t, err, nil)
	root, err := os.OpenRoot(tmp)
	be.Err(t, err, nil)
	defer root.Close()
	be.Err(t, root.WriteFile("copy.txt", srcData, mock.PrivateFile), nil)

	t.Chdir(tmp)
	m, err := tui.New(db, true)
	be.Err(t, err, nil)

	// Tab once to reach 2: Dupe
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	be.True(t, strings.Contains(updated.View(), "copy.txt"))

	// Press 'd' to scan highlighted copy.txt
	updated, cmd := updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	be.True(t, cmd != nil)

	// Execute the batch cmd to deliver dupeScanDoneMsg
	if batch, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range batch {
			if c != nil {
				if msg := c(); msg != nil {
					updated, _ = updated.Update(msg)
				}
			}
		}
	}
	be.True(t, strings.Contains(updated.View(), "copy.txt"))

	// Select with Space, open delete confirm with 'd', confirm with 'y'
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeySpace})
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	be.True(t, strings.Contains(updated.View(), "Permanently delete 1 duplicate file(s)"))

	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	be.True(t, strings.Contains(updated.View(), "Deleted 1 duplicate file from disk."))
	_, statErr := root.Stat("copy.txt")
	be.True(t, os.IsNotExist(statErr))
}

func TestStatsConfigToggle(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	db, _ := mock.Database(t)
	defer db.Close()

	m, err := tui.New(db, true)
	be.Err(t, err, nil)

	// Switch to F4: Stats
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyF4})
	be.True(t, strings.Contains(updated.View(), "Configuration"))
	be.Equal(t, config.Load().DefaultTUI, false)
	be.Equal(t, config.Load().FastDupe, true)

	// Space does nothing while Configuration is not highlighted
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeySpace})
	be.Equal(t, config.Load().DefaultTUI, false)

	// Highlight first option with Down, then toggle default TUI on with Space
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyDown})
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeySpace})
	be.Equal(t, config.Load().DefaultTUI, true)
	be.True(t, strings.Contains(updated.View(), "launch the TUI by default"))

	// Move to second option with Down, toggle fast dupe off with Enter
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyDown})
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyEnter})
	be.Equal(t, config.Load().FastDupe, false)
	be.True(t, strings.Contains(updated.View(), "refresh buckets before comparing"))
}

func TestBucketCursorClamp(t *testing.T) {
	db, _ := mock.Database(t)
	defer db.Close()

	m, err := tui.New(db, true)
	be.Err(t, err, nil)

	// Move cursor to the second bucket (index 1).
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})

	// Remove the second bucket from the DB, then trigger an update that reloads buckets.
	all, err := database.All(db)
	be.Err(t, err, nil)
	be.True(t, len(all) == 2)
	be.Err(t, database.Remove(db, all[1]), nil)

	// Start update ('u') and immediately cancel ('esc'), which calls loadBuckets() without clamping.
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	updated, _ = updated.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// Rendering should not panic with an out-of-range bucketCursor.
	be.True(t, updated.View() != "")
}
