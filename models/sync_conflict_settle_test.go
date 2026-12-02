package models

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// N-062: a conflict's losing edit was still pushed. Each test runs the spoke's
// pull against a scripted hub that serves the conflicting change, takes what
// the spoke would push next, then reopens the database as the hub (holding
// the item with that change applied) and applies the push there. The item
// must come out the same on both sides.

const n062User = "n062-user"

// conflictBody is a note body long enough that a one-line edit is recorded
// as a body diff rather than as the whole body (computeBodyDiff keeps a diff
// only when it is the smaller), with line i replaced by edit when edit is set.
// A diff is the case that diverged: the hub patched it onto the winner.
func conflictBody(i int, edit string) string {
	lines := make([]string, 20)
	for n := range lines {
		lines[n] = fmt.Sprintf("line %02d of a note that two machines edit at once", n)
	}
	if edit != "" {
		lines[i] = edit
	}
	return strings.Join(lines, "\n") + "\n"
}

// markAllSent marks every unsent change delivered to the peer: a spoke that
// has pushed everything it had.
func markAllSent(t *testing.T, peerID string) {
	t.Helper()
	notes, err := GetUnsentChangesForPeer(peerID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range notes {
		if err := MarkChangeSyncedToPeer(c.ID, peerID); err != nil {
			t.Fatal(err)
		}
	}
	cats, err := GetUnsentCategoryChangesForPeer(peerID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cats {
		if err := MarkCategoryChangeSyncedToPeer(c.ID, peerID); err != nil {
			t.Fatal(err)
		}
	}
}

// nextPush is what the spoke's next push would send, through JSON as it
// would travel.
func nextPush(t *testing.T, sc *SyncClient) []SyncChange {
	t.Helper()
	resp, err := GetUnifiedChangesForPeer(sc.peerID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(resp.Changes)
	if err != nil {
		t.Fatal(err)
	}
	var out []SyncChange
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// reopenAsHub swaps the spoke's databases for empty ones that play the hub.
// The cleanup ackingPullClient registered closes whichever is open at the end.
func reopenAsHub(t *testing.T) {
	t.Helper()
	if err := CloseDB(); err != nil {
		t.Fatal(err)
	}
	if err := InitTestDB(t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

// hubApplies applies changes on the hub as received from a spoke and fails
// the test on any refusal.
func hubApplies(t *testing.T, changes []SyncChange) {
	t.Helper()
	resp := ApplyPushedChanges("n062-desk", n062User, changes, true)
	if len(resp.Rejected) > 0 {
		t.Fatalf("hub refused %+v", resp.Rejected)
	}
}

// pushedNoteFragment returns the one change in push, which must be a note
// change, and its fragment.
func pushedNoteFragment(t *testing.T, push []SyncChange) (SyncChange, NoteFragment) {
	t.Helper()
	if len(push) != 1 {
		t.Fatalf("the next push holds %d changes, want 1: %+v", len(push), push)
	}
	frag, err := deserializeNoteFragment(push[0].Fragment)
	if err != nil {
		t.Fatal(err)
	}
	return push[0], frag
}

// The remote change is newer and wins. The local edit it beat was a body diff,
// which the hub used to patch onto the winner, ending with a body neither
// side had chosen while the spoke kept the winner. Now the push carries the
// note as resolved here, for the fields the local edit claimed, and the hub
// ends where the spoke did.
func TestConflictRemoteWinPushesTheNoteAsResolved(t *testing.T) {
	base := conflictBody(0, "")
	mine := conflictBody(0, "line 00, as this spoke edited it")
	theirs := conflictBody(19, "line 19, as the hub has it")

	remote := SyncChange{GUID: "n062-r1", EntityType: "note", EntityGUID: "n062-a",
		Operation: OperationSync, AuthoredAt: time.Now().Add(time.Hour).UTC(), CreatedAt: time.Now().UTC(),
		Fragment: &NoteFragmentOutput{Bitmask: FragmentBody, Body: &theirs}}
	hub := &ackingPullHub{changes: []SyncChange{remote}}
	sc := ackingPullClient(t, hub)

	note, err := CreateNote(NoteInput{GUID: "n062-a", Title: "Shared", Body: &base}, n062User)
	if err != nil {
		t.Fatal(err)
	}
	markAllSent(t, sc.peerID)
	tags := "mine"
	if _, err := UpdateNote(note.ID, NoteInput{Title: "Shared", Body: &mine, Tags: &tags}, n062User); err != nil {
		t.Fatal(err)
	}
	if _, frag := pushedNoteFragment(t, nextPush(t, sc)); !frag.BodyIsDiff {
		t.Fatal("setup: the local edit was not recorded as a body diff")
	}

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("pullChanges: %v", err)
	}
	spoke, _ := GetNoteByGUID("n062-a")
	if spoke == nil || spoke.Body.String != theirs || spoke.Tags.String != "mine" {
		t.Fatalf("spoke after the pull = %+v; want the hub's body and the local tags", spoke)
	}

	push := nextPush(t, sc)
	change, frag := pushedNoteFragment(t, push)
	if change.Operation != OperationUpdate {
		t.Errorf("pushed operation %d, want an update", change.Operation)
	}
	if frag.BodyIsDiff || frag.Body.String != theirs {
		t.Errorf("pushed body (diff %v) is not the resolved body", frag.BodyIsDiff)
	}
	if frag.Bitmask != FragmentBody|FragmentTags {
		t.Errorf("pushed bitmask %#x, want only the fields the local edit claimed (%#x)",
			frag.Bitmask, FragmentBody|FragmentTags)
	}

	reopenAsHub(t)
	if _, err := CreateNote(NoteInput{GUID: "n062-a", Title: "Shared", Body: &base}, n062User); err != nil {
		t.Fatal(err)
	}
	if err := ApplyIncomingSyncChange(remote); err != nil {
		t.Fatal(err)
	}
	hubApplies(t, push)
	onHub, _ := GetNoteByGUID("n062-a")
	if onHub == nil || onHub.Body.String != spoke.Body.String || onHub.Tags.String != spoke.Tags.String {
		t.Errorf("hub and spoke differ after the push:\nhub   %q tags %q\nspoke %q tags %q",
			onHub.Body.String, onHub.Tags.String, spoke.Body.String, spoke.Tags.String)
	}
}

// The local edit is newer and wins. The remote change's field that the local
// edit did not touch (the title) is applied here anyway: it used to be
// skipped with the rest, so the spoke kept the old title while the hub had
// the new one. The contested field (the body) keeps the local value here and
// is pushed as text, not as a diff for the hub to merge into its own.
func TestConflictLocalWinTakesTheFieldsItDidNotContest(t *testing.T) {
	base := conflictBody(0, "")
	mine := conflictBody(0, "line 00, as this spoke edited it")
	theirs := conflictBody(19, "line 19, as the hub has it")
	theirTitle := "Renamed on another machine"

	remote := SyncChange{GUID: "n062-r2", EntityType: "note", EntityGUID: "n062-b",
		Operation: OperationSync, AuthoredAt: time.Now().Add(-time.Hour).UTC(), CreatedAt: time.Now().UTC(),
		Fragment: &NoteFragmentOutput{Bitmask: FragmentTitle | FragmentBody, Title: &theirTitle, Body: &theirs}}
	hub := &ackingPullHub{changes: []SyncChange{remote}}
	sc := ackingPullClient(t, hub)

	note, err := CreateNote(NoteInput{GUID: "n062-b", Title: "Shared", Body: &base}, n062User)
	if err != nil {
		t.Fatal(err)
	}
	markAllSent(t, sc.peerID)
	if _, err := UpdateNote(note.ID, NoteInput{Title: "Shared", Body: &mine}, n062User); err != nil {
		t.Fatal(err)
	}

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("pullChanges: %v", err)
	}
	spoke, _ := GetNoteByGUID("n062-b")
	if spoke == nil || spoke.Title != theirTitle || spoke.Body.String != mine {
		t.Fatalf("spoke after the pull = %+v; want the hub's title and the local body", spoke)
	}
	// The note keeps the local (later) authoring time, not the losing
	// change's: the next conflict over it must compare against the edit
	// that is actually there.
	if !spoke.AuthoredAt.Valid || spoke.AuthoredAt.Time.Before(remote.AuthoredAt.Add(30*time.Minute)) {
		t.Errorf("authored_at moved back to the losing change's: %v", spoke.AuthoredAt)
	}

	// One change: the rewritten local edit. The relay recorded for the
	// title is marked delivered to the hub, which sent it.
	push := nextPush(t, sc)
	_, frag := pushedNoteFragment(t, push)
	if frag.Bitmask != FragmentBody || frag.BodyIsDiff || frag.Body.String != mine {
		t.Errorf("pushed fragment = bitmask %#x, diff %v; want the local body as text", frag.Bitmask, frag.BodyIsDiff)
	}

	// Pulling the same change again (a page served twice) changes nothing.
	hub.cursor, hub.served = 0, 0
	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("second pullChanges: %v", err)
	}
	if again, _ := GetNoteByGUID("n062-b"); again.Body.String != mine || again.Title != theirTitle {
		t.Errorf("a second pull of the losing change altered the note: %+v", again)
	}

	reopenAsHub(t)
	if _, err := CreateNote(NoteInput{GUID: "n062-b", Title: "Shared", Body: &base}, n062User); err != nil {
		t.Fatal(err)
	}
	if err := ApplyIncomingSyncChange(remote); err != nil {
		t.Fatal(err)
	}
	hubApplies(t, push)
	onHub, _ := GetNoteByGUID("n062-b")
	if onHub == nil || onHub.Title != spoke.Title || onHub.Body.String != spoke.Body.String {
		t.Errorf("hub and spoke differ after the push:\nhub   %q / %q\nspoke %q / %q",
			onHub.Title, onHub.Body.String, spoke.Title, spoke.Body.String)
	}
}

// A delete from the hub wins over a local edit. The edit is retired rather
// than pushed: the hub would only refuse an edit to a note it has deleted.
func TestConflictRemoteDeleteRetiresTheLocalEdit(t *testing.T) {
	base := conflictBody(0, "")
	mine := conflictBody(0, "line 00, as this spoke edited it")

	remote := SyncChange{GUID: "n062-r3", EntityType: "note", EntityGUID: "n062-c",
		Operation: OperationDelete, AuthoredAt: time.Now().Add(-time.Hour).UTC(), CreatedAt: time.Now().UTC()}
	hub := &ackingPullHub{changes: []SyncChange{remote}}
	sc := ackingPullClient(t, hub)

	note, err := CreateNote(NoteInput{GUID: "n062-c", Title: "Shared", Body: &base}, n062User)
	if err != nil {
		t.Fatal(err)
	}
	markAllSent(t, sc.peerID)
	if _, err := UpdateNote(note.ID, NoteInput{Title: "Shared", Body: &mine}, n062User); err != nil {
		t.Fatal(err)
	}

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("pullChanges: %v", err)
	}
	if n, _ := GetNoteByGUID("n062-c"); n != nil {
		t.Errorf("the note survived the hub's delete: %+v", n)
	}
	if push := nextPush(t, sc); len(push) != 0 {
		t.Errorf("the next push holds %d changes, want none: %+v", len(push), push)
	}
}

// Categories have the same hole: the hub wins a category conflict, and the
// local rename it beat used to go out as recorded and land over the hub's.
func TestConflictRemoteWinOnACategoryPushesItAsResolved(t *testing.T) {
	hub := &ackingPullHub{}
	sc := ackingPullClient(t, hub)

	cat, err := CreateCategory(CategoryInput{Name: "Original"}, n062User)
	if err != nil {
		t.Fatal(err)
	}
	markAllSent(t, sc.peerID)
	desc := "described here"
	if _, err := UpdateCategory(cat.ID, CategoryInput{Name: "Renamed here", Description: &desc}, n062User); err != nil {
		t.Fatal(err)
	}

	hubName := "Renamed on the hub"
	remote := SyncChange{GUID: "n062-r4", EntityType: "category", EntityGUID: cat.GUID,
		Operation: OperationSync, AuthoredAt: time.Now().UTC(), CreatedAt: time.Now().UTC(),
		Fragment: &CategoryFragmentOutput{Bitmask: CatFragmentName, Name: &hubName}}
	hub.changes = []SyncChange{remote}

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("pullChanges: %v", err)
	}
	spoke, _ := GetCategoryByGUID(cat.GUID)
	if spoke == nil || spoke.Name != hubName || spoke.Description.String != desc {
		t.Fatalf("spoke after the pull = %+v; want the hub's name and the local description", spoke)
	}

	push := nextPush(t, sc)
	if len(push) != 1 {
		t.Fatalf("the next push holds %d changes, want 1: %+v", len(push), push)
	}
	frag, err := deserializeCategoryFragment(push[0].Fragment)
	if err != nil {
		t.Fatal(err)
	}
	if frag.Name.String != hubName || frag.Description.String != desc {
		t.Errorf("pushed category = %q / %q; want it as resolved here", frag.Name.String, frag.Description.String)
	}

	reopenAsHub(t)
	original := "Original"
	if err := ApplyIncomingSyncChange(SyncChange{GUID: "n062-c0", EntityType: "category", EntityGUID: cat.GUID,
		Operation: OperationCreate, Fragment: &CategoryFragmentOutput{Bitmask: allCategoryFragmentBits, Name: &original}}); err != nil {
		t.Fatal(err)
	}
	if err := ApplyIncomingSyncChange(remote); err != nil {
		t.Fatal(err)
	}
	hubApplies(t, push)
	onHub, _ := GetCategoryByGUID(cat.GUID)
	if onHub == nil || onHub.Name != spoke.Name || onHub.Description.String != spoke.Description.String {
		t.Errorf("hub and spoke differ after the push: hub %+v, spoke %+v", onHub, spoke)
	}
}

// The resolution rules themselves: a delete wins from either side, then the
// later authoring time, with a tie going to the hub.
func TestResolveConflictRules(t *testing.T) {
	now := time.Now().UTC()
	edit := func(guid string, at time.Time) SyncChange {
		return SyncChange{GUID: guid, Operation: OperationUpdate, AuthoredAt: at}
	}
	del := func(guid string, at time.Time) SyncChange {
		return SyncChange{GUID: guid, Operation: OperationDelete, AuthoredAt: at}
	}
	cases := []struct {
		name          string
		local, remote SyncChange
		winner, rule  string
	}{
		{"remote delete beats a later local edit", edit("l", now), del("r", now.Add(-time.Hour)), "r", "delete_wins_remote"},
		{"local delete beats a later remote edit", del("l", now.Add(-time.Hour)), edit("r", now), "l", "delete_wins_local"},
		{"both delete: the hub's", del("l", now), del("r", now), "r", "delete_wins_remote"},
		{"later local edit", edit("l", now), edit("r", now.Add(-time.Second)), "l", "lww_local"},
		{"later remote edit", edit("l", now.Add(-time.Second)), edit("r", now), "r", "lww_remote"},
		{"a tie goes to the hub", edit("l", now), edit("r", now), "r", "lww_remote"},
	}
	for _, c := range cases {
		winner, rule, err := ResolveConflict(c.local, c.remote)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if winner.GUID != c.winner || rule != c.rule {
			t.Errorf("%s: winner %s by %s, want %s by %s", c.name, winner.GUID, rule, c.winner, c.rule)
		}
	}
}
