package models

import (
	"encoding/json"
	"testing"
	"time"
)

// N-084: the follow-up flag syncs. A toggle records a flag-only change
// (FragmentIsFlagged), every path that carries a note carries the flag, and
// on first open with the new column each database records its
// already-flagged notes once.

const n084User = "n084-user"

// n084Note creates a note through the ordinary path, which records its create.
func n084Note(t *testing.T, guid string, private bool) *Note {
	t.Helper()
	note, err := CreateNote(NoteInput{GUID: guid, Title: "T " + guid, Body: strPtr("body of " + guid), IsPrivate: private}, n084User)
	if err != nil {
		t.Fatalf("CreateNote %s: %v", guid, err)
	}
	return note
}

// n084Unsent returns this machine's unsent changes to peer for one note,
// each with its fragment as it would go on the wire.
func n084Unsent(t *testing.T, peer, noteGUID string) []SyncChange {
	t.Helper()
	changes, err := GetUnsentChangesForPeer(peer, "", 0)
	if err != nil {
		t.Fatalf("GetUnsentChangesForPeer: %v", err)
	}
	var out []SyncChange
	for i := range changes {
		if changes[i].NoteGUID == noteGUID {
			out = append(out, noteSyncChange(&changes[i]))
		}
	}
	return out
}

// n084Fragment reads a wire change's note fragment back the way a receiver
// does.
func n084Fragment(t *testing.T, ch SyncChange) NoteFragment {
	t.Helper()
	f, err := deserializeNoteFragment(ch.Fragment)
	if err != nil {
		t.Fatalf("deserializeNoteFragment: %v", err)
	}
	return f
}

// n084Wire sends changes through JSON, as the HTTP hop does: the receiver
// gets Fragment as a map, not the sender's struct.
func n084Wire(t *testing.T, changes []SyncChange) []SyncChange {
	t.Helper()
	b, err := json.Marshal(changes)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out []SyncChange
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return out
}

// A toggle records a change that claims the flag and nothing else, and moves
// neither of the note's times.
func TestAFlagToggleRecordsAFlagOnlyChange(t *testing.T) {
	n065DB(t)
	note := n084Note(t, "n084-toggle", false)

	flagged, err := ToggleNoteFlag(note.ID, n084User)
	if err != nil || flagged == nil {
		t.Fatalf("ToggleNoteFlag: %v, %v", flagged, err)
	}
	if !flagged.IsFlagged {
		t.Fatal("the note is not flagged after a toggle")
	}
	if flagged.Version != note.Version+1 {
		t.Errorf("version %d, want %d: an open editor must see the toggle", flagged.Version, note.Version+1)
	}
	if !flagged.UpdatedAt.Equal(note.UpdatedAt) || flagged.AuthoredAt.Valid != note.AuthoredAt.Valid ||
		!flagged.AuthoredAt.Time.Equal(note.AuthoredAt.Time) {
		t.Errorf("a toggle moved the note's times: updated %v → %v, authored %v → %v",
			note.UpdatedAt, flagged.UpdatedAt, note.AuthoredAt, flagged.AuthoredAt)
	}

	changes := n084Unsent(t, "hub", note.GUID)
	if len(changes) != 2 {
		t.Fatalf("%d changes recorded, want the create and the toggle", len(changes))
	}
	toggle := changes[1]
	if toggle.Operation != OperationUpdate || toggle.User != n084User {
		t.Errorf("toggle recorded as operation %d for %q, want an update for the owner", toggle.Operation, toggle.User)
	}
	f := n084Fragment(t, toggle)
	if f.Bitmask != FragmentIsFlagged || !f.IsFlagged.Valid || !f.IsFlagged.Bool {
		t.Errorf("toggle fragment = bitmask %#x, is_flagged %v; want the flag alone, set", f.Bitmask, f.IsFlagged)
	}

	// And back: the second toggle says "unflagged".
	if _, err := ToggleNoteFlag(note.ID, n084User); err != nil {
		t.Fatal(err)
	}
	changes = n084Unsent(t, "hub", note.GUID)
	if f := n084Fragment(t, changes[len(changes)-1]); !f.IsFlagged.Valid || f.IsFlagged.Bool {
		t.Errorf("the untoggle recorded is_flagged %v, want false", f.IsFlagged)
	}
}

// The flag crosses from one machine to another and back, through JSON, and
// the receiver records a relay that claims it (which is what a hub serves on).
func TestAFlagReachesAnotherMachineAndComesBack(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()

	// Machine A: a note, then a flag.
	if err := InitTestDB(dirA); err != nil {
		t.Fatal(err)
	}
	note := n084Note(t, "n084-wire", false)
	if _, err := ToggleNoteFlag(note.ID, n084User); err != nil {
		t.Fatal(err)
	}
	fromA := n084Wire(t, n084Unsent(t, "hub", note.GUID))
	authoredOnA := note.AuthoredAt
	CloseDB()

	// Machine B: applies both, in order.
	if err := InitTestDB(dirB); err != nil {
		t.Fatal(err)
	}
	for _, ch := range fromA {
		if err := ApplyIncomingSyncChange(ch); err != nil {
			t.Fatalf("B applying %d: %v", ch.Operation, err)
		}
	}
	onB, err := GetNoteByGUID(note.GUID)
	if err != nil || onB == nil {
		t.Fatalf("B lacks the note: %v", err)
	}
	if !onB.IsFlagged {
		t.Fatal("the flag did not reach B")
	}
	if !onB.AuthoredAt.Valid || !authoredOnA.Valid || !onB.AuthoredAt.Time.Equal(authoredOnA.Time) {
		t.Errorf("B's authored_at %v, want A's %v: a flag-only apply must not move it", onB.AuthoredAt, authoredOnA)
	}
	relays := n084Unsent(t, "spoke-c", note.GUID)
	if len(relays) != 2 {
		t.Fatalf("B recorded %d relays, want 2", len(relays))
	}
	if f := n084Fragment(t, relays[1]); f.Bitmask != FragmentIsFlagged || !f.IsFlagged.Bool {
		t.Errorf("B's relay of the toggle = bitmask %#x, is_flagged %v; want the flag alone, set", f.Bitmask, f.IsFlagged)
	}

	// B clears it; A hears.
	if _, err := ToggleNoteFlag(onB.ID, n084User); err != nil {
		t.Fatal(err)
	}
	unflag := n084Unsent(t, "hub", note.GUID)
	fromB := n084Wire(t, unflag[len(unflag)-1:])
	CloseDB()

	if err := InitTestDB(dirA); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { CloseDB() })
	if err := ApplyIncomingSyncChange(fromB[0]); err != nil {
		t.Fatalf("A applying B's unflag: %v", err)
	}
	if back, _ := GetNoteByGUID(note.GUID); back == nil || back.IsFlagged {
		t.Errorf("A still flagged after B cleared the flag: %+v", back)
	}
}

// What an older peer sends: no flag bit on a create, and (from an older hub)
// the bit with no value. Neither may set, clear or relay a flag.
func TestAnOlderPeersChangesLeaveTheFlagAlone(t *testing.T) {
	n065DB(t)
	title, body := "old", "from an older peer"

	// A create with no flag bit lands unflagged and relays no flag claim.
	create := SyncChange{
		GUID: "n084-old-create", EntityType: "note", EntityGUID: "n084-old", Operation: OperationCreate,
		AuthoredAt: time.Now().UTC(), User: n084User,
		Fragment: &NoteFragmentOutput{Bitmask: wholeNoteFieldBits, Title: &title, Body: &body},
	}
	if err := ApplyIncomingSyncChange(create); err != nil {
		t.Fatal(err)
	}
	note, _ := GetNoteByGUID("n084-old")
	if note == nil || note.IsFlagged {
		t.Fatalf("an older peer's create landed as %+v, want unflagged", note)
	}
	relays := n084Unsent(t, "spoke-c", note.GUID)
	if f := n084Fragment(t, relays[0]); f.Bitmask&FragmentIsFlagged != 0 {
		t.Error("the relay of a create that said nothing about the flag claims it")
	}

	// Flag it here, then receive a title edit whose flag bit lost its value
	// on an older hub. The title lands; the flag stays; the relay does not
	// claim it.
	if _, err := ToggleNoteFlag(note.ID, n084User); err != nil {
		t.Fatal(err)
	}
	newTitle := "renamed"
	edit := SyncChange{
		GUID: "n084-old-edit", EntityType: "note", EntityGUID: note.GUID, Operation: OperationSync,
		AuthoredAt: time.Now().UTC(), User: n084User,
		Fragment: &NoteFragmentOutput{Bitmask: FragmentTitle | FragmentIsFlagged, Title: &newTitle},
	}
	if err := ApplyIncomingSyncChange(n084Wire(t, []SyncChange{edit})[0]); err != nil {
		t.Fatal(err)
	}
	after, _ := GetNoteByGUID(note.GUID)
	if after.Title != newTitle || !after.IsFlagged {
		t.Errorf("after a valueless flag bit: title %q flagged %v; want %q and still flagged", after.Title, after.IsFlagged, newTitle)
	}
	relays = n084Unsent(t, "spoke-c", note.GUID)
	if f := n084Fragment(t, relays[len(relays)-1]); f.Bitmask&FragmentIsFlagged != 0 {
		t.Errorf("relay claims the flag (bitmask %#x) on a change that carried no value", f.Bitmask)
	}

	// The bit alone, with no value, is a change about nothing: no write, no
	// relay.
	before := len(relays)
	bare := SyncChange{
		GUID: "n084-old-bare", EntityType: "note", EntityGUID: note.GUID, Operation: OperationSync,
		AuthoredAt: time.Now().UTC(), User: n084User,
		Fragment: &NoteFragmentOutput{Bitmask: FragmentIsFlagged},
	}
	if err := ApplyIncomingSyncChange(bare); err != nil {
		t.Fatal(err)
	}
	if got := len(n084Unsent(t, "spoke-c", note.GUID)); got != before {
		t.Errorf("a valueless flag bit recorded %d relay(s)", got-before)
	}
	if still, _ := GetNoteByGUID(note.GUID); !still.IsFlagged || still.Version != after.Version {
		t.Errorf("a valueless flag bit wrote the row: flagged %v, version %d → %d", still.IsFlagged, after.Version, still.Version)
	}
}

// A privacy flip from sync moves the note between databases; the flag goes
// with it, whether the change claims the flag or not.
func TestASyncedPrivacyFlipCarriesTheFlag(t *testing.T) {
	n065DB(t)
	kept := n084Note(t, "n084-flip-kept", false)
	if _, err := ToggleNoteFlag(kept.ID, n084User); err != nil {
		t.Fatal(err)
	}
	set := n084Note(t, "n084-flip-set", false)

	yes := true
	flip := func(guid string, flag *bool) {
		t.Helper()
		f := &NoteFragmentOutput{Bitmask: FragmentIsPrivate, IsPrivate: &yes}
		if flag != nil {
			f.Bitmask |= FragmentIsFlagged
			f.IsFlagged = flag
		}
		if err := ApplyIncomingSyncChange(SyncChange{
			GUID: "n084-flip-" + guid, EntityType: "note", EntityGUID: guid, Operation: OperationUpdate,
			AuthoredAt: time.Now().UTC(), User: n084User, Fragment: f,
		}); err != nil {
			t.Fatalf("flip %s: %v", guid, err)
		}
	}
	flip(kept.GUID, nil)
	flip(set.GUID, &yes)

	for _, guid := range []string{kept.GUID, set.GUID} {
		n, _ := GetNoteByGUID(guid)
		if n == nil || !n.IsPrivate || !n.IsFlagged {
			t.Errorf("%s after a synced privacy flip: %+v; want private and flagged", guid, n)
		}
	}
}

// Compaction and the hub's full copy both carry the flag.
func TestCompactionAndSnapshotsCarryTheFlag(t *testing.T) {
	n065DB(t)
	note := n084Note(t, "n084-compact", false)
	if _, err := ToggleNoteFlag(note.ID, n084User); err != nil {
		t.Fatal(err)
	}

	if _, err := CompactPendingChanges("hub", ""); err != nil {
		t.Fatalf("CompactPendingChanges: %v", err)
	}
	changes := n084Unsent(t, "hub", note.GUID)
	if len(changes) != 1 || changes[0].Operation != OperationCreate {
		t.Fatalf("after compaction: %d changes, want one create", len(changes))
	}
	if f := n084Fragment(t, changes[0]); f.Bitmask&FragmentIsFlagged == 0 || !f.IsFlagged.Bool {
		t.Errorf("compacted create = bitmask %#x, is_flagged %v; want the flag claimed, set", f.Bitmask, f.IsFlagged)
	}

	snap, err := GetEntitySnapshot("note", note.GUID, n084User)
	if err != nil || snap == nil {
		t.Fatalf("GetEntitySnapshot: %v", err)
	}
	if f := n084Fragment(t, *snap); f.Bitmask&FragmentIsFlagged == 0 || !f.IsFlagged.Bool {
		t.Errorf("snapshot = bitmask %#x, is_flagged %v; want the flag claimed, set", f.Bitmask, f.IsFlagged)
	}
	// A whole note it still is, by the rule an older peer applies.
	if !isWholeNoteFragment(n084Fragment(t, *snap)) {
		t.Error("a snapshot that carries the flag no longer counts as a whole note")
	}
}

// A database from before N-084 records its flagged notes once, at the open
// that adds the column, and never again.
func TestFlagsSetBeforeTheySyncedAreRecordedOnce(t *testing.T) {
	dir := t.TempDir()
	if err := InitTestDB(dir); err != nil {
		t.Fatal(err)
	}
	pubFlagged := n084Note(t, "n084-bf-pub", false)
	privFlagged := n084Note(t, "n084-bf-priv", true)
	plain := n084Note(t, "n084-bf-plain", false)
	gone := n084Note(t, "n084-bf-gone", false)

	// How an older version left things: flags set with no change recorded,
	// and every recorded change already delivered.
	for _, n := range []*Note{pubFlagged, privFlagged, gone} {
		if _, err := noteEngine(n.IsPrivate).Exec(`UPDATE notes SET is_flagged = true WHERE id = ?`, n.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := DeleteNote(gone.ID, n084User); err != nil {
		t.Fatal(err)
	}
	changes, err := GetUnsentChangesForPeer("hub", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if err := MarkChangeSyncedToPeer(c.ID, "hub"); err != nil {
			t.Fatal(err)
		}
	}
	for _, en := range []*dbEngine{pubDB, privDB} {
		if _, err := en.Exec(`ALTER TABLE note_fragments DROP COLUMN is_flagged`); err != nil {
			t.Fatalf("dropping the column to simulate an older database: %v", err)
		}
	}
	CloseDB()

	// The open that adds the column records the two live flagged notes.
	if err := InitTestDB(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { CloseDB() })
	got := map[string]bool{}
	all, err := GetUnsentChangesForPeer("hub", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range all {
		ch := noteSyncChange(&all[i])
		f := n084Fragment(t, ch)
		if ch.Operation != OperationUpdate || f.Bitmask != FragmentIsFlagged || !f.IsFlagged.Bool || ch.User != n084User {
			t.Errorf("backfill change for %s: op %d bitmask %#x flagged %v user %q",
				ch.EntityGUID, ch.Operation, f.Bitmask, f.IsFlagged, ch.User)
		}
		got[ch.EntityGUID] = true
	}
	if len(got) != 2 || !got[pubFlagged.GUID] || !got[privFlagged.GUID] {
		t.Errorf("backfill recorded %v; want exactly %s and %s (not %s, unflagged, or %s, deleted)",
			got, pubFlagged.GUID, privFlagged.GUID, plain.GUID, gone.GUID)
	}

	// The next open has the column already and records nothing more.
	CloseDB()
	if err := InitTestDB(dir); err != nil {
		t.Fatal(err)
	}
	again, err := GetUnsentChangesForPeer("hub", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != len(all) {
		t.Errorf("a second open recorded %d more change(s)", len(again)-len(all))
	}
}

// A fresh database has the column from its CREATE and runs no backfill.
func TestAFreshDatabaseNeedsNoFlagBackfill(t *testing.T) {
	n065DB(t)
	for _, en := range []*dbEngine{pubDB, privDB} {
		if en.flagBackfillDue() {
			t.Error("a database built by this version reports the flag backfill due")
		}
		if !en.hasColumn("note_fragments", "is_flagged") {
			t.Error("note_fragments lacks is_flagged")
		}
	}
}

// A flag toggle not yet pushed meets an edit pulled from another machine.
// The two claim different fields, so whichever side the authoring times
// favour, both survive: the spoke ends with the remote body and its own flag,
// and the push that follows carries only the flag, which brings the hub to
// the same note. (The toggle does not move authored_at, so here the remote
// edit is newer and wins; the settle step still keeps the flag.)
func TestAnUnsentFlagSurvivesAPulledEdit(t *testing.T) {
	base := conflictBody(0, "")
	theirs := conflictBody(19, "line 19, as another machine left it")

	remote := SyncChange{GUID: "n084-r1", EntityType: "note", EntityGUID: "n084-conflict",
		Operation: OperationSync, AuthoredAt: time.Now().Add(time.Hour).UTC(), CreatedAt: time.Now().UTC(),
		Fragment: &NoteFragmentOutput{Bitmask: FragmentBody, Body: &theirs}}
	hub := &ackingPullHub{changes: []SyncChange{remote}}
	sc := ackingPullClient(t, hub)

	note, err := CreateNote(NoteInput{GUID: "n084-conflict", Title: "Shared", Body: &base}, n062User)
	if err != nil {
		t.Fatal(err)
	}
	markAllSent(t, sc.peerID)
	if _, err := ToggleNoteFlag(note.ID, n062User); err != nil {
		t.Fatal(err)
	}

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("pullChanges: %v", err)
	}
	spoke, _ := GetNoteByGUID(note.GUID)
	if spoke == nil || spoke.Body.String != theirs || !spoke.IsFlagged {
		t.Fatalf("spoke after the pull = %+v; want the pulled body and its own flag", spoke)
	}

	push := nextPush(t, sc)
	_, frag := pushedNoteFragment(t, push)
	if frag.Bitmask != FragmentIsFlagged || !frag.IsFlagged.Valid || !frag.IsFlagged.Bool {
		t.Errorf("pushed bitmask %#x, is_flagged %v; want the flag alone, set", frag.Bitmask, frag.IsFlagged)
	}

	reopenAsHub(t)
	if _, err := CreateNote(NoteInput{GUID: note.GUID, Title: "Shared", Body: &base}, n062User); err != nil {
		t.Fatal(err)
	}
	if err := ApplyIncomingSyncChange(remote); err != nil {
		t.Fatal(err)
	}
	hubApplies(t, push)
	onHub, _ := GetNoteByGUID(note.GUID)
	if onHub == nil || onHub.Body.String != theirs || !onHub.IsFlagged {
		t.Errorf("hub after the push = %+v; want the pulled body and the spoke's flag", onHub)
	}
}
