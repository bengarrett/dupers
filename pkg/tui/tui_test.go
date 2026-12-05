// © Ben Garrett https://github.com/bengarrett/dupers
package tui_test

import (
	"strings"
	"testing"

	"github.com/bengarrett/dupers/internal/mock"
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
	be.True(t, strings.Contains(view, "enter: view items"))
}

func TestLiveSearch(t *testing.T) {
	db, _ := mock.Database(t)
	defer db.Close()

	m, err := tui.New(db, true)
	be.Err(t, err, nil)

	// Switch to Search tab
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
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
