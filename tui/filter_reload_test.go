package tui

import (
	"fmt"
	"testing"

	"gonotes/models"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
)

// N-079: with a "/" filter applied, a reload (back from a note, flag, delete,
// save) used to land on page 1 with pagination stuck at one page, leaving
// results past the first page unreachable. bubbles' SetItems, in a filtered
// state, empties the filtered set and recomputes pagination from it before
// the asynchronous FilterMatchesMsg refills it, and that message does not
// recompute pagination.

// feedBrowse sends msg to the browse screen and feeds every message its
// commands produce back in, the way the event loop would (one level of
// batches is enough for the list's filter commands).
func feedBrowse(t *testing.T, b *browseScreen, msg tea.Msg) {
	t.Helper()
	queue := []tea.Msg{msg}
	for i := 0; len(queue) > 0 && i < 50; i++ {
		next := queue[0]
		queue = queue[1:]
		_, cmd := b.Update(next)
		for _, out := range drainCmd(cmd) {
			switch out.(type) {
			case list.FilterMatchesMsg, notesLoadedMsg:
				queue = append(queue, out)
			}
		}
	}
}

func filteredBrowse(t *testing.T) *browseScreen {
	t.Helper()
	sess := &session{store: newFakeStore(), cats: newCatsState(), sync: &syncState{},
		user: &models.User{GUID: "u"}, width: 80, height: 16}
	b := newBrowseScreen(sess)
	b.layout()
	notes := make([]models.Note, 30)
	for i := range notes {
		notes[i] = models.Note{ID: int64(i + 1), Title: fmt.Sprintf("note %02d", i+1)}
	}
	b.loadGen = 1
	feedBrowse(t, b, notesLoadedMsg{gen: 1, notes: notes})
	if b.list.Paginator.TotalPages < 3 {
		t.Fatalf("test setup: %d pages, want several", b.list.Paginator.TotalPages)
	}

	// "/" then "note", enter: a filter that matches every note.
	feedBrowse(t, b, tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "note" {
		feedBrowse(t, b, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	feedBrowse(t, b, tea.KeyPressMsg{Code: tea.KeyEnter})
	if b.list.FilterState() != list.FilterApplied {
		t.Fatalf("test setup: filter state %v", b.list.FilterState())
	}
	return b
}

func TestAFilteredListKeepsItsPagesAndPlaceAcrossAReload(t *testing.T) {
	b := filteredBrowse(t)
	pages := b.list.Paginator.TotalPages
	if pages < 3 {
		t.Fatalf("filtered list has %d pages", pages)
	}
	// Move to the second page and note what is selected there.
	feedBrowse(t, b, tea.KeyPressMsg{Code: tea.KeyRight})
	want := b.selectedNote()
	if want == nil || b.list.Paginator.Page != 1 {
		t.Fatalf("test setup: page %d, selected %v", b.list.Paginator.Page, want)
	}

	// The reload that a save or a flag triggers.
	b.loadGen++
	notes := make([]models.Note, 30)
	for i := range notes {
		notes[i] = models.Note{ID: int64(i + 1), Title: fmt.Sprintf("note %02d", i+1)}
	}
	feedBrowse(t, b, notesLoadedMsg{gen: b.loadGen, notes: notes})

	if got := b.list.Paginator.TotalPages; got != pages {
		t.Errorf("after a reload the filtered list has %d pages, want %d", got, pages)
	}
	if got := b.selectedNote(); got == nil || got.ID != want.ID {
		t.Errorf("after a reload the selection is %v, want %q", got, want.Title)
	}
	if b.list.FilterState() != list.FilterApplied || b.list.FilterValue() != "note" {
		t.Errorf("the filter did not survive the reload: %v %q", b.list.FilterState(), b.list.FilterValue())
	}
}
