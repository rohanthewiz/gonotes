package tui

import (
	"database/sql"
	"strings"
	"testing"

	"gonotes/models"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

// N-075: TUI costs that grew with the library.

// Leaving a note that was only read does not reload the list; leaving one
// whose flag changed does.
func TestBackFromANoteReloadsTheListOnlyWhenItChanged(t *testing.T) {
	sess := &session{store: newFakeStore(), cats: newCatsState(), sync: &syncState{},
		user: &models.User{GUID: "u"}, width: 80, height: 20}
	d := newDetailScreen(sess, models.Note{ID: 1, Title: "read only"})
	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if p, ok := runCmd(cmd).(popMsg); !ok || p.refresh {
		t.Errorf("back from an unchanged note: %+v, want a pop without refresh", runCmd(cmd))
	}
	_, _ = d.Update(flagToggledMsg{note: &models.Note{ID: 1, Title: "read only", IsFlagged: true}})
	_, cmd = d.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if p, ok := runCmd(cmd).(popMsg); !ok || !p.refresh {
		t.Error("back after a flag toggle did not refresh the list")
	}
}

// The filter text is built once per item, with the body lowercased and
// embedded images removed; the filter still finds body words in any case.
func TestNoteFilterValueIsCachedLoweredAndImageFree(t *testing.T) {
	img := "data:image/png;base64," + strings.Repeat("QUFB", 500)
	n := models.Note{ID: 1, Title: "Title", Body: sql.NullString{String: "Has a ZEBRA ![x](" + img + ")", Valid: true}}
	item := newNoteItem(n, "")
	if item.filterValue == "" || item.FilterValue() != item.filterValue {
		t.Fatal("the filter value is not cached on the item")
	}
	_, body, _ := strings.Cut(item.FilterValue(), filterSep)
	if strings.Contains(body, "QUFB") || strings.Contains(body, "qufb") {
		t.Error("the embedded image is still in the filter text")
	}
	if !strings.Contains(body, "zebra") {
		t.Errorf("body half = %q, want it lowercased", body)
	}
	targets := []string{item.FilterValue()}
	if ranks := notesFilter("Zebra", targets); len(ranks) != 1 {
		t.Error("a body word no longer matches")
	}
	if ranks := notesFilter("qufbqufb", targets); len(ranks) != 0 {
		t.Error("a run of base64 still matches")
	}
}

func TestPreviewHeadCutsLongBodiesOnly(t *testing.T) {
	short := "one\ntwo\nthree"
	if head, cut := previewHead(short, 20); cut || head != short {
		t.Errorf("a short body was cut: %q", head)
	}
	long := strings.Repeat("line\n", 500)
	head, cut := previewHead(long, 20)
	if !cut || strings.Count(head, "\n") >= 60 || strings.Count(head, "\n") < 20 {
		t.Errorf("long body: cut=%v, %d lines kept", cut, strings.Count(head, "\n"))
	}
	huge := strings.Repeat("x", 100_000)
	if head, cut := previewHead(huge, 20); !cut || len(head) > 16<<10 {
		t.Errorf("a single huge line: cut=%v, %d bytes", cut, len(head))
	}
}

// Two widths in use (the preview's and the detail's) no longer evict each
// other's rendered output.
func TestMarkdownCacheHoldsSeveralWidths(t *testing.T) {
	mdOutput = map[mdOutputKey]string{}
	renderMarkdownCached("note:1", "# Hello", 60)
	renderMarkdownCached("note:1", "# Hello", 100)
	before := len(mdOutput)
	renderMarkdownCached("note:1", "# Hello", 60)
	if before != 2 || len(mdOutput) != 2 {
		t.Errorf("cache entries: %d then %d, want both widths kept", before, len(mdOutput))
	}
	if len(mdRenderers) < 2 {
		t.Errorf("%d renderers cached, want one per width", len(mdRenderers))
	}
}

// N-081: "?" lists the app's keys, and the detail view's f and d are its
// own (flag, delete), not the viewport's paging.
func TestFullHelpListsTheAppKeysAndDetailPagingIsUnambiguous(t *testing.T) {
	sess := &session{store: newFakeStore(), cats: newCatsState(), sync: &syncState{},
		user: &models.User{GUID: "u"}, width: 120, height: 30}
	b := newBrowseScreen(sess)
	var all []string
	for _, group := range b.list.FullHelp() {
		for _, k := range group {
			all = append(all, k.Help().Desc)
		}
	}
	joined := strings.Join(all, "|")
	for _, want := range []string{keys.New.Help().Desc, keys.Edit.Help().Desc, keys.Sync.Help().Desc, "reload"} {
		if !strings.Contains(joined, want) {
			t.Errorf("full help lacks %q: %s", want, joined)
		}
	}

	km := detailViewportKeys()
	for _, k := range []string{"f", "d"} {
		if key.Matches(tea.KeyPressMsg{Code: rune(k[0]), Text: k}, km.PageDown, km.HalfPageDown) {
			t.Errorf("the detail viewport still pages on %q", k)
		}
	}
	if !key.Matches(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, km.PageDown) {
		t.Error("space no longer pages down")
	}
}
