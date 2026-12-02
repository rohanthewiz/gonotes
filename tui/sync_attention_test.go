package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"gonotes/models"

	tea "charm.land/bubbletea/v2"
)

// N-088: items sync parked as needing attention, in the terminal. The status
// only ever said how many there were (or named one), and dismissing them was
// API only. These tests pin the three things that change that: the banner
// says so even when no sync is due, the sync dialog opens a full list, and
// the list opens the note and dismisses one item or all of them.

// attentionFixture is a spoke in auto mode (so nothing is ever "due") with
// three parked items: a note that is here, a note that is not, and a
// category. The status carries only the first of them, as the real status
// carries only the first few, so a screen showing all three read the list.
func attentionFixture(t *testing.T) (*session, *fakeStore, models.Note) {
	t.Helper()
	fs := newFakeStore()
	user := fs.addUser("attention_tester", "test-password-123")
	note := fs.seedNote(user.GUID, "Groceries", "eggs")

	now := time.Now()
	status := &models.SyncClientStatus{Enabled: true, Mode: models.SyncModeAuto, LastSync: &now}
	fs.setSyncStatus(status)
	fs.setSyncAttention(
		models.SyncIssue{Direction: models.SyncIssuePush, EntityType: "note", EntityGUID: note.GUID,
			Title: note.Title, NoteID: note.ID, State: models.SyncIssueAttention,
			Reason: "the hub refused this item's full copy too: note not found for sync update", UpdatedAt: now.Add(-3 * time.Hour)},
		models.SyncIssue{Direction: models.SyncIssuePull, EntityType: "note", EntityGUID: "abcdef0123456789",
			State: models.SyncIssueAttention, Reason: "failed to apply body diff", UpdatedAt: now.Add(-time.Hour)},
		models.SyncIssue{Direction: models.SyncIssuePush, EntityType: "category", EntityGUID: "cat-guid-1",
			Title: "Work", State: models.SyncIssueAttention, Reason: "category not found", UpdatedAt: now},
	)
	status.Attention = status.Attention[:1]

	sess := &session{store: fs, cats: newCatsState(), user: user, width: 100, height: 40,
		sync: &syncState{status: status}}
	return sess, fs, note
}

// settleReview runs a command the way the program would, as far as the screen
// under test is concerned: the review screen's own replies are fed back into
// it (and whatever they return is run too), and every other message (push,
// pop, status, the root's syncStatusMsg) is returned for the test to check.
func settleReview(s screen, cmd tea.Cmd) (screen, []tea.Msg) {
	var others []tea.Msg
	queue := drainCmd(cmd)
	for i := 0; i < len(queue) && i < 100; i++ {
		switch m := queue[i].(type) {
		case syncAttentionMsg, syncDismissedMsg, attentionNoteMsg:
			next, c := s.Update(m)
			s = next
			queue = append(queue, drainCmd(c)...)
		default:
			others = append(others, m)
		}
	}
	return s, others
}

// openReview builds the review screen and lets its first load land.
func openReview(t *testing.T, sess *session) *syncAttentionScreen {
	t.Helper()
	s := newSyncAttentionScreen(sess)
	next, _ := settleReview(s, s.Init())
	return next.(*syncAttentionScreen)
}

// ---- The banner and the door -----------------------------------------------

// Nothing is ever due in auto mode, so before this an item sync gave up on
// was never mentioned at all there. The banner now names it, and the key
// that leads to the review, whenever something is parked.
func TestTheBannerNamesParkedItemsWhenNothingIsDue(t *testing.T) {
	sess, _, _ := attentionFixture(t)
	sess.sync.status.NeedsAttention = 3

	banner := sess.sync.banner()
	if !strings.Contains(banner, "3 items could not be synced") {
		t.Errorf("banner does not say what is parked: %q", banner)
	}
	if !strings.Contains(banner, keys.Sync.Help().Key+" to review") {
		t.Errorf("banner does not name the key that reviews it: %q", banner)
	}

	// When a sync is also due, the due banner wins (it names the parked
	// items in its summary already) and its key still says "sync".
	sess.sync.status.Due = true
	if got := sess.sync.banner(); !strings.Contains(got, "to sync") || !strings.Contains(got, "could not be synced") {
		t.Errorf("due banner with parked items = %q", got)
	}
}

// The dialog names the first few parked items and offers the review only
// while there are any; with none, "a" does nothing and is not advertised.
func TestTheSyncDialogOffersReviewOnlyWhenSomethingIsParked(t *testing.T) {
	sess, _, _ := attentionFixture(t)
	dialog := newSyncScreen(sess, syncAsked)

	view := stripANSI(dialog.View())
	for _, want := range []string{"Could not be synced", "“Groceries”", "your change did not reach the hub",
		"…and 2 more items", "a review"} {
		if !strings.Contains(view, want) {
			t.Errorf("sync dialog with parked items lacks %q:\n%s", want, view)
		}
	}
	_, cmd := press(t, dialog, runeKey('a'))
	if _, ok := pushedScreen(cmd).(*syncAttentionScreen); !ok {
		t.Fatalf("a pushed %T, want the review screen", pushedScreen(cmd))
	}

	sess.sync.status.NeedsAttention = 0
	sess.sync.status.Attention = nil
	if view := stripANSI(dialog.View()); strings.Contains(view, "review") || strings.Contains(view, "Could not be synced") {
		t.Errorf("sync dialog with nothing parked still mentions it:\n%s", view)
	}
	if _, cmd := press(t, dialog, runeKey('a')); pushedScreen(cmd) != nil {
		t.Errorf("a with nothing parked pushed %T", pushedScreen(cmd))
	}
}

// ---- The list --------------------------------------------------------------

// Every item is listed, not just the status's first few, each with which way
// it failed; the highlighted one shows its reason.
func TestTheReviewListShowsEveryItem(t *testing.T) {
	sess, _, _ := attentionFixture(t)
	s := openReview(t, sess)

	view := stripANSI(s.View())
	for _, want := range []string{
		"(3 items)",
		"“Groceries”", "your change did not reach the hub",
		"a note not on this machine (abcdef01…)", "a change from the hub was not saved here",
		"category “Work”",
		"Why: the hub refused this item's full copy too",
		"enter view", "d dismiss", "D dismiss all",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("review list lacks %q:\n%s", want, view)
		}
	}
}

// A list longer than the terminal scrolls with the cursor instead of being
// cut off, since a list cut short is the defect this screen exists to fix.
func TestALongReviewListScrollsWithTheCursor(t *testing.T) {
	sess, fs, _ := attentionFixture(t)
	sess.height = 30
	var items []models.SyncIssue
	for i := range 30 {
		items = append(items, models.SyncIssue{Direction: models.SyncIssuePush, EntityType: "note",
			EntityGUID: fmt.Sprintf("guid-%02d", i), Title: fmt.Sprintf("Parked %02d", i), Reason: "refused"})
	}
	fs.setSyncAttention(items...)
	s := openReview(t, sess)

	view := stripANSI(s.View())
	if !strings.Contains(view, "Parked 00") || strings.Contains(view, "Parked 29") {
		t.Fatalf("top of a long list shows the wrong window:\n%s", view)
	}
	if !strings.Contains(view, "1 of 30") {
		t.Errorf("a scrolled list does not say where the cursor is:\n%s", view)
	}
	// Up from the top wraps to the last item, which must then be on screen.
	press(t, s, tea.KeyPressMsg{Code: tea.KeyUp})
	view = stripANSI(s.View())
	if !strings.Contains(view, "Parked 29") || !strings.Contains(view, "30 of 30") {
		t.Errorf("after wrapping to the end, the last item is not in view:\n%s", view)
	}
}

// enter on a note that is here opens it, fetched fresh by its id.
func TestEnterOpensTheParkedNote(t *testing.T) {
	sess, _, note := attentionFixture(t)
	s := openReview(t, sess)

	_, cmd := press(t, s, tea.KeyPressMsg{Code: tea.KeyEnter})
	_, out := settleReview(s, cmd)
	var opened *detailScreen
	for _, m := range out {
		if p, ok := m.(pushMsg); ok {
			opened, _ = p.s.(*detailScreen)
		}
	}
	if opened == nil {
		t.Fatalf("enter on a parked note opened nothing (got %v)", out)
	}
	if opened.note.ID != note.ID || opened.note.Title != "Groceries" {
		t.Errorf("enter opened note %d %q, want %d %q", opened.note.ID, opened.note.Title, note.ID, note.Title)
	}
}

// enter on a row with nothing to open says why and fetches nothing, and the
// footer stops offering it there.
func TestEnterOnAnItemThatIsNotHereSaysSo(t *testing.T) {
	sess, _, _ := attentionFixture(t)
	s := openReview(t, sess)
	press(t, s, tea.KeyPressMsg{Code: tea.KeyDown}) // the note that is not here

	if view := stripANSI(s.View()); strings.Contains(view, "enter view") {
		t.Errorf("footer offers enter on a note that is not here:\n%s", view)
	}
	_, cmd := press(t, s, tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd != nil {
		t.Errorf("enter on a note that is not here ran a command (%v)", drainCmd(cmd))
	}
	if !strings.Contains(s.note, "not on this machine") {
		t.Errorf("enter on a note that is not here said %q", s.note)
	}
}

// ---- Dismissing ------------------------------------------------------------

// d dismisses the highlighted item by type and GUID, re-reads the list, and
// hands the new status to the root so the banner stops counting it at once.
func TestDismissClearsTheHighlightedItem(t *testing.T) {
	sess, fs, note := attentionFixture(t)
	s := openReview(t, sess)

	_, cmd := press(t, s, runeKey('d'))
	next, out := settleReview(s, cmd)
	s = next.(*syncAttentionScreen)

	if len(fs.dismissed) != 1 || fs.dismissed[0] != "note/"+note.GUID {
		t.Fatalf("dismissed %q, want only note/%s", fs.dismissed, note.GUID)
	}
	if len(s.items) != 2 || s.items[0].EntityGUID != "abcdef0123456789" {
		t.Errorf("after the dismissal the list is %+v; want the other two, next one highlighted", s.items)
	}
	var sawStatus, sawLine bool
	for _, m := range out {
		switch m := m.(type) {
		case syncStatusMsg:
			sawStatus = m.status != nil && m.status.NeedsAttention == 2
		case statusNote:
			sawLine = strings.Contains(m.text, "Dismissed “Groceries”")
		}
	}
	if !sawStatus {
		t.Errorf("no status with 2 parked items went to the root: %v", out)
	}
	if !sawLine {
		t.Errorf("no status line named what was dismissed: %v", out)
	}
}

// Dismissing the last item closes the list: an empty review is a dead end.
func TestDismissingTheLastItemClosesTheList(t *testing.T) {
	sess, fs, _ := attentionFixture(t)
	fs.setSyncAttention(models.SyncIssue{Direction: models.SyncIssuePush, EntityType: "note",
		EntityGUID: "only-one", Title: "Only one", Reason: "refused"})
	s := openReview(t, sess)

	_, cmd := press(t, s, runeKey('d'))
	_, out := settleReview(s, cmd)
	var popped bool
	for _, m := range out {
		if _, ok := m.(popMsg); ok {
			popped = true
		}
	}
	if !popped {
		t.Errorf("dismissing the last item left the empty list up: %v", out)
	}
}

// D asks first, and the yes clears every item with one call naming none.
func TestDismissAllAsksFirst(t *testing.T) {
	sess, fs, _ := attentionFixture(t)
	s := openReview(t, sess)

	_, cmd := press(t, s, runeKey('D'))
	confirm, ok := pushedScreen(cmd).(*confirmScreen)
	if !ok {
		t.Fatalf("D pushed %T, want a confirm", pushedScreen(cmd))
	}
	if len(fs.dismissed) != 0 {
		t.Fatalf("D dismissed before the confirm was answered: %q", fs.dismissed)
	}
	if !strings.Contains(confirm.prompt, "Dismiss all 3 items") {
		t.Errorf("confirm prompt = %q", confirm.prompt)
	}
	// The confirm runs onYes after popping itself; its reply lands on the
	// review screen, which is on top again by then.
	settleReview(s, confirm.onYes)
	if len(fs.dismissed) != 1 || fs.dismissed[0] != "" {
		t.Errorf("dismiss all sent %q, want one call naming no item", fs.dismissed)
	}
}
