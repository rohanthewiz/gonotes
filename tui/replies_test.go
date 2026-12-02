package tui

import (
	"testing"

	"gonotes/models"
	"gonotes/summarize"

	tea "charm.land/bubbletea/v2"
)

// N-078: async replies reach the screen that asked, not whatever is on top.

func browseApp(t *testing.T) (appModel, *browseScreen) {
	t.Helper()
	m := newAppModel(newFakeStore())
	m.sess.sync.polling = true // no tick to sleep through
	next, _ := m.Update(loggedInMsg{user: &models.User{GUID: "u", Username: "me"}})
	m = next.(appModel)
	b, ok := m.stack[0].(*browseScreen)
	if !ok {
		t.Fatalf("stack[0] is %T", m.stack[0])
	}
	return m, b
}

func titles(b *browseScreen) []string {
	var out []string
	for _, it := range b.list.Items() {
		if ni, ok := it.(noteItem); ok {
			out = append(out, ni.note.Title)
		}
	}
	return out
}

func TestAListLoadReachesBrowseUnderAForm(t *testing.T) {
	m, b := browseApp(t)
	gen := b.loadGen + 1
	b.loadGen = gen
	// A form opens on top while the load is in flight.
	next, _ := m.Update(pushMsg{s: newFormScreen(m.sess, nil)})
	m = next.(appModel)

	next, cmd := m.Update(notesLoadedMsg{gen: gen, notes: []models.Note{{ID: 1, Title: "arrived late"}}})
	m = next.(appModel)
	drainCmd(cmd)
	if got := titles(b); len(got) != 1 || got[0] != "arrived late" {
		t.Errorf("browse list = %v, want the load applied under the form", got)
	}
}

func TestAnOlderListLoadDoesNotOverwriteANewerOne(t *testing.T) {
	m, b := browseApp(t)
	b.loadGen = 7
	next, cmd := m.Update(notesLoadedMsg{gen: 7, notes: []models.Note{{ID: 2, Title: "newest"}}})
	m = next.(appModel)
	drainCmd(cmd)
	next, cmd = m.Update(notesLoadedMsg{gen: 6, notes: []models.Note{{ID: 3, Title: "older"}}})
	m = next.(appModel)
	drainCmd(cmd)
	if got := titles(b); len(got) != 1 || got[0] != "newest" {
		t.Errorf("browse list = %v, want the newest load kept", got)
	}
	_ = m
}

func TestASummaryGoesOnlyToTheFormThatAsked(t *testing.T) {
	m, _ := browseApp(t)
	asker := newFormScreen(m.sess, nil)
	asker.body.SetValue("long text to summarize")
	other := newFormScreen(m.sess, nil)
	other.body.SetValue("another note")
	next, _ := m.Update(pushMsg{s: asker})
	m = next.(appModel)
	next, _ = m.Update(pushMsg{s: other}) // another form on top now
	m = next.(appModel)

	res := &summarize.Result{Title: "T", Body: "the summary"}
	next, _ = m.Update(summarizeDoneMsg{target: summarizeIntoForm, form: asker, source: "long text to summarize", res: res})
	m = next.(appModel)
	if other.body.Value() != "another note" {
		t.Error("the summary landed in a form that did not ask for it")
	}
	if asker.body.Value() != "the summary" {
		t.Errorf("the asking form's body = %q", asker.body.Value())
	}

	// Typed into while waiting: not replaced.
	asker.body.SetValue("edited while waiting")
	next, cmd := m.Update(summarizeDoneMsg{target: summarizeIntoForm, form: asker, source: "the summary", res: res})
	m = next.(appModel)
	if asker.body.Value() != "edited while waiting" {
		t.Error("a summary replaced text typed while it was being written")
	}
	if note, ok := runCmd(cmd).(statusNote); !ok || note.text == "" {
		t.Error("the discarded summary was not explained")
	}
	_ = m
}

func TestRefreshKeyReloadsTheList(t *testing.T) {
	m, b := browseApp(t)
	before := b.loadGen
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'R', Text: "R"})
	m = next.(appModel)
	if cmd == nil || b.loadGen != before+1 {
		t.Errorf("R did not ask for the list again (gen %d → %d)", before, b.loadGen)
	}
	_ = m
}
