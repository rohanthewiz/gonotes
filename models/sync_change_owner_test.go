package models

import (
	"database/sql"
	"testing"
)

// N-065: a hub served each user its changes by joining the change row to the
// entity row, which lost every change whose entity row was not beside it.
// It now filters on the change row's owner, older rows have their owner
// filled in at open, and a relay that would build an item from part of it is
// refused (and repaired from a full copy) instead.

func n065DB(t *testing.T) {
	t.Helper()
	if err := InitTestDB(t.TempDir()); err != nil {
		t.Fatalf("InitTestDB: %v", err)
	}
	t.Cleanup(func() { CloseDB() })
}

// A hard-deleted category has no row to join, and its delete was never
// served to the owner's other spokes.
func TestHubServesTheDeleteOfAHardDeletedCategory(t *testing.T) {
	n065DB(t)
	const u = "n065-user"
	cat, err := CreateCategory(CategoryInput{Name: "Gone"}, u)
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	if err := DeleteCategory(cat.ID, u); err != nil {
		t.Fatalf("DeleteCategory: %v", err)
	}

	changes, err := GetUnsentCategoryChangesForPeer("spoke-b", u, 0)
	if err != nil {
		t.Fatalf("GetUnsentCategoryChangesForPeer: %v", err)
	}
	var ops []int32
	for _, c := range changes {
		ops = append(ops, c.Operation)
	}
	if len(ops) != 2 || ops[1] != OperationDelete {
		t.Errorf("served operations %v, want the create and then the delete", ops)
	}
	if n, err := CountUnsentChangesForPeer("spoke-b", u); err != nil || n != 2 {
		t.Errorf("CountUnsentChangesForPeer = %d, %v; want 2", n, err)
	}
	// Another user is served none of it.
	if other, _ := GetUnsentCategoryChangesForPeer("spoke-b", "someone-else", 0); len(other) != 0 {
		t.Errorf("another user was served %d of this user's category changes", len(other))
	}
}

// A note that flipped privacy moved databases and left its earlier change
// rows behind; a new spoke was served only the flip.
func TestHubServesANotesChangesLeftBehindByAPrivacyFlip(t *testing.T) {
	n065DB(t)
	const u = "n065-user"
	note, err := CreateNote(NoteInput{GUID: "n065-flip", Title: "T", Body: strPtr("the body")}, u)
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := SetNotePrivacy(note.ID, true, u); err != nil {
		t.Fatalf("SetNotePrivacy: %v", err)
	}

	changes, err := GetUnsentChangesForPeer("spoke-b", u, 0)
	if err != nil {
		t.Fatalf("GetUnsentChangesForPeer: %v", err)
	}
	sawCreate := false
	for _, c := range changes {
		if c.NoteGUID == note.GUID && c.Operation == OperationCreate {
			sawCreate = true
		}
	}
	if !sawCreate {
		t.Errorf("the note's create (left in the public database) was not served; got %d changes", len(changes))
	}
}

// A relay claiming only part of an item does not create it: it is refused
// as permanent, which the spoke repairs from the hub's full copy. A whole one
// still creates it.
func TestAPartialRelayDoesNotCreateAnItem(t *testing.T) {
	n065DB(t)
	title := "Only a title"
	partial := SyncChange{GUID: "n065-p1", EntityType: "note", EntityGUID: "n065-partial",
		Operation: OperationSync, User: "u",
		Fragment: &NoteFragmentOutput{Bitmask: FragmentTitle | FragmentIsPrivate, Title: &title}}
	err := ApplyIncomingSyncChange(partial)
	if err == nil || !IsPermanentApplyError(err) {
		t.Fatalf("partial note relay: err = %v, want a permanent refusal", err)
	}
	if n, _ := GetNoteByGUID("n065-partial"); n != nil {
		t.Error("a partial relay created a note")
	}

	name := "Renamed"
	catPartial := SyncChange{GUID: "n065-p2", EntityType: "category", EntityGUID: "n065-cat",
		Operation: OperationSync, User: "u",
		Fragment: &CategoryFragmentOutput{Bitmask: CatFragmentName, Name: &name}}
	if err := ApplyIncomingSyncChange(catPartial); err == nil || !IsPermanentApplyError(err) {
		t.Fatalf("partial category relay: err = %v, want a permanent refusal", err)
	}

	whole := partial
	whole.GUID = "n065-w1"
	whole.Fragment = &NoteFragmentOutput{Bitmask: wholeNoteFieldBits, Title: &title}
	if err := ApplyIncomingSyncChange(whole); err != nil {
		t.Fatalf("whole note relay: %v", err)
	}
	if n, _ := GetNoteByGUID("n065-partial"); n == nil {
		t.Error("a whole relay did not create the note")
	}

	// A diff is never a whole note, whatever its bits say.
	diffed := partial
	diffed.GUID, diffed.EntityGUID = "n065-d1", "n065-diffed"
	diffed.Fragment = &NoteFragmentOutput{Bitmask: wholeNoteFieldBits, Title: &title, Body: strPtr("@@ -1 +1 @@"), BodyIsDiff: true}
	if err := ApplyIncomingSyncChange(diffed); err == nil || !IsPermanentApplyError(err) {
		t.Errorf("relay with a body diff: err = %v, want a permanent refusal", err)
	}
}

// Rows recorded without an owner get one from the entity row (wherever it
// lives) or, failing that, from another change row for the same entity.
func TestBackfillChangeOwners(t *testing.T) {
	n065DB(t)
	const u = "n065-owner"

	// A note whose earlier rows sit in the public database after a flip.
	note, err := CreateNote(NoteInput{GUID: "n065-bf-note", Title: "T"}, u)
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := SetNotePrivacy(note.ID, true, u); err != nil {
		t.Fatalf("SetNotePrivacy: %v", err)
	}
	// A hard-deleted category whose create row names its owner (a spoke's
	// push, stamped by the hub) and whose delete row does not.
	if err := insertCategoryChange(pubDB, "n065-bf-c1", "n065-bf-cat", OperationCreate, sql.NullInt64{}, u); err != nil {
		t.Fatal(err)
	}
	if err := insertCategoryChange(pubDB, "n065-bf-c2", "n065-bf-cat", OperationDelete, sql.NullInt64{}, ""); err != nil {
		t.Fatal(err)
	}
	// One nobody can resolve.
	if err := insertCategoryChange(pubDB, "n065-bf-c3", "n065-bf-lost", OperationDelete, sql.NullInt64{}, ""); err != nil {
		t.Fatal(err)
	}
	// Blank every note row's owner, as an older hub left them.
	for _, en := range []*dbEngine{pubDB, privDB} {
		if _, err := en.Exec(`UPDATE note_changes SET change_user = NULL WHERE note_guid = ?`, note.GUID); err != nil {
			t.Fatal(err)
		}
	}

	filled, err := backfillChangeOwners()
	if err != nil {
		t.Fatalf("backfillChangeOwners: %v", err)
	}
	if filled < 3 {
		t.Errorf("filled %d rows, want at least the note's two and the category delete", filled)
	}
	for _, en := range []*dbEngine{pubDB, privDB} {
		var blank int
		if err := en.QueryRow(`SELECT COUNT(*) FROM note_changes WHERE note_guid = ? AND (change_user IS NULL OR change_user != ?)`,
			note.GUID, u).Scan(&blank); err != nil {
			t.Fatal(err)
		}
		if blank != 0 {
			t.Errorf("%d note change rows still without the owner", blank)
		}
	}
	if got := changeUser(t, pubDB, "category_changes", "n065-bf-c2"); got != u {
		t.Errorf("deleted category's delete row owner = %q, want %q", got, u)
	}
	if got := changeUser(t, pubDB, "category_changes", "n065-bf-c3"); got != "" {
		t.Errorf("unresolvable row got owner %q", got)
	}
	if again, err := backfillChangeOwners(); err != nil || again != 0 {
		t.Errorf("second pass filled %d rows (%v), want 0", again, err)
	}
}
