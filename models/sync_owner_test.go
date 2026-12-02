package models

import (
	"database/sql"
	"testing"
	"time"
)

// N-064: ownership lost in transit. Every read filters on created_by, so an
// item a peer creates under nobody (created_by NULL) is invisible to every
// user there. The hub recorded its relays, compacted snapshots and its own
// category edits with an empty change_user, and a spoke created items from
// change.User. Confirmed at runtime first (a hub and two spokes, each
// registered before its first pull): the hub's category and spoke 1's
// relayed category were both invisible on the spokes. These cover both
// halves of the fix and the repair of rows already created that way.

const ownerHubUser = "hub-user-guid"

// changeUser reads one change row's change_user ("" for NULL).
func changeUser(t *testing.T, en *dbEngine, table, guid string) string {
	t.Helper()
	var u sql.NullString
	if err := en.QueryRow(`SELECT change_user FROM `+table+` WHERE guid = ?`, guid).Scan(&u); err != nil {
		t.Fatalf("read %s %s: %v", table, guid, err)
	}
	return u.String
}

// The spoke applies every pulled change as the hub account it logged in as,
// whatever the change's own user says. Here every change arrives with none,
// the way the hub recorded relays: a category create, a relay (operation 9)
// for a note this spoke has never seen, and the hub's full copy of an item
// fetched to repair a change that would not apply.
func TestPulledChangesTakeTheHubAccountAsOwner(t *testing.T) {
	catName, title, body := "Work", "Relayed note", "body"
	now := time.Now().UTC()
	hub := &ackingPullHub{
		changes: []SyncChange{
			{GUID: "own-c1", EntityType: "category", EntityGUID: "own-cat", Operation: OperationCreate,
				CreatedAt: now, Fragment: &CategoryFragmentOutput{Bitmask: CatFragmentName, Name: &catName}},
			{GUID: "own-n1", EntityType: "note", EntityGUID: "own-note", Operation: OperationSync,
				AuthoredAt: now, CreatedAt: now,
				Fragment: &NoteFragmentOutput{Bitmask: FragmentTitle | FragmentBody, Title: &title, Body: &body}},
			// An update to a note this spoke lacks: refused as permanent, so
			// the spoke repairs it from the hub's copy (the snapshot below).
			n059Change("own-n2", "own-snap", OperationUpdate,
				&NoteFragmentOutput{Bitmask: FragmentBody, Body: strPtr("x")}),
		},
		snapshots: map[string]SyncChange{"own-snap": n059Change("own-snap-c", "own-snap", OperationCreate,
			&NoteFragmentOutput{Bitmask: FragmentTitle | FragmentBody, Title: strPtr("Snap"), Body: strPtr("b")})},
	}
	sc := ackingPullClient(t, hub)
	if _, err := GetOrCreateSyncState(sc.config.HubURL); err != nil {
		t.Fatalf("GetOrCreateSyncState: %v", err)
	}
	if err := RecordHubIdentity(sc.config.HubURL, ownerHubUser, "alice"); err != nil {
		t.Fatalf("RecordHubIdentity: %v", err)
	}

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("pullChanges: %v", err)
	}

	cats, err := ListCategories(0, 0, ownerHubUser)
	if err != nil {
		t.Fatalf("ListCategories: %v", err)
	}
	if len(cats) != 1 || cats[0].GUID != "own-cat" {
		t.Errorf("categories visible to the hub account = %+v, want the pulled one", cats)
	}
	for _, guid := range []string{"own-note", "own-snap"} {
		n, err := GetNoteByGUID(guid)
		if err != nil || n == nil {
			t.Fatalf("note %s not applied: %v", guid, err)
		}
		if n.CreatedBy.String != ownerHubUser {
			t.Errorf("note %s created_by = %q, want the hub account", guid, n.CreatedBy.String)
		}
	}
}

// Rows the hub records on its own now name the item's owner: its category
// edits, a note's refiling, and every relay of a pushed change, so a peer
// creating the item from any of them files it under the right account.
func TestChangeRowsRecordTheItemsOwner(t *testing.T) {
	if err := InitTestDB(t.TempDir()); err != nil {
		t.Fatalf("InitTestDB: %v", err)
	}
	t.Cleanup(func() { CloseDB() })
	const u = "owner-1"

	// Local category edits.
	cat, err := CreateCategory(CategoryInput{Name: "Local"}, u)
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	if _, err := UpdateCategory(cat.ID, CategoryInput{Name: "Local 2"}, u); err != nil {
		t.Fatalf("UpdateCategory: %v", err)
	}
	note, err := CreateNote(NoteInput{GUID: "owner-note", Title: "T"}, u)
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := SetNoteCategories(note.ID, []NoteCategoryAssignment{{CategoryID: cat.ID}}, u); err != nil {
		t.Fatalf("SetNoteCategories: %v", err)
	}
	if err := DeleteCategory(cat.ID, u); err != nil {
		t.Fatalf("DeleteCategory: %v", err)
	}
	rows, err := pubDB.Query(`SELECT guid, operation, change_user FROM category_changes WHERE category_guid = ?`, cat.GUID)
	if err != nil {
		t.Fatalf("query category changes: %v", err)
	}
	n := 0
	for rows.Next() {
		var g string
		var op int32
		var cu sql.NullString
		if err := rows.Scan(&g, &op, &cu); err != nil {
			t.Fatalf("scan: %v", err)
		}
		n++
		if cu.String != u {
			t.Errorf("category change op %d recorded user %q, want %q", op, cu.String, u)
		}
	}
	rows.Close()
	if n != 3 {
		t.Errorf("%d category change rows, want create, update and delete", n)
	}
	var mapUser sql.NullString
	if err := pubDB.QueryRow(`SELECT change_user FROM note_changes WHERE note_guid = ? AND operation = ? ORDER BY id DESC LIMIT 1`,
		note.GUID, OperationUpdate).Scan(&mapUser); err != nil {
		t.Fatalf("read refiling change: %v", err)
	}
	if mapUser.String != u {
		t.Errorf("refiling change recorded user %q, want %q", mapUser.String, u)
	}

	// Relays of pushed changes (the push handler stamps the creator; the
	// later relays used to drop it).
	name := "Relayed"
	if _, err := ApplySyncCategoryCreate("owner-rcat", name, CategoryFragment{Bitmask: CatFragmentName,
		Name: sql.NullString{String: name, Valid: true}}, u, "rc-create"); err != nil {
		t.Fatalf("ApplySyncCategoryCreate: %v", err)
	}
	if err := ApplySyncCategoryUpdate("owner-rcat", CategoryFragment{Bitmask: CatFragmentName,
		Name: sql.NullString{String: "Renamed", Valid: true}}, "rc-update"); err != nil {
		t.Fatalf("ApplySyncCategoryUpdate: %v", err)
	}
	if err := ApplySyncCategoryDelete("owner-rcat", "rc-delete"); err != nil {
		t.Fatalf("ApplySyncCategoryDelete: %v", err)
	}
	if err := ApplySyncNoteUpdate(note.GUID, NoteFragment{Bitmask: FragmentTitle,
		Title: sql.NullString{String: "T2", Valid: true}}, time.Now().UTC(), "rn-update"); err != nil {
		t.Fatalf("ApplySyncNoteUpdate: %v", err)
	}
	if err := ApplySyncNoteDelete(note.GUID, "rn-delete"); err != nil {
		t.Fatalf("ApplySyncNoteDelete: %v", err)
	}
	for _, g := range []string{"rc-create", "rc-update", "rc-delete"} {
		if got := changeUser(t, pubDB, "category_changes", g); got != u {
			t.Errorf("category relay %s recorded user %q, want %q", g, got, u)
		}
	}
	for _, g := range []string{"rn-update", "rn-delete"} {
		if got := changeUser(t, pubDB, "note_changes", g); got != u {
			t.Errorf("note relay %s recorded user %q, want %q", g, got, u)
		}
	}
}

// A compacted change is recorded under the item's owner, not under the last
// change's user, which for a group ending in an old relay row was empty.
func TestCompactionRecordsTheItemsOwner(t *testing.T) {
	if err := InitTestDB(t.TempDir()); err != nil {
		t.Fatalf("InitTestDB: %v", err)
	}
	t.Cleanup(func() { CloseDB() })
	const u = "owner-2"

	cat, err := CreateCategory(CategoryInput{Name: "C"}, u)
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	// An ownerless update, as an older hub recorded its relays.
	if err := insertCategoryChange("old-relay", cat.GUID, OperationUpdate, sql.NullInt64{}, ""); err != nil {
		t.Fatalf("insertCategoryChange: %v", err)
	}
	if _, err := CompactPendingChanges("peer-x", ""); err != nil {
		t.Fatalf("CompactPendingChanges: %v", err)
	}
	changes, err := GetUnsentCategoryChangesForPeer("peer-x", "", 10)
	if err != nil {
		t.Fatalf("GetUnsentCategoryChangesForPeer: %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("%d changes after compaction, want 1", len(changes))
	}
	if changes[0].User.String != u {
		t.Errorf("compacted change user = %q, want the category's owner %q", changes[0].User.String, u)
	}

	// A net delete has no item to ask, so it takes the latest named user.
	get := func(users ...string) func(int) sql.NullString {
		return func(i int) sql.NullString { return sql.NullString{String: users[i], Valid: users[i] != ""} }
	}
	if got := compactedChangeOwner("", get("a", "b", ""), 3); got != "b" {
		t.Errorf("compactedChangeOwner fallback = %q, want b", got)
	}
	if got := compactedChangeOwner("o", get("a"), 1); got != "o" {
		t.Errorf("compactedChangeOwner with an owner = %q, want o", got)
	}
}

// Items an earlier pull created under nobody are given to the hub account
// when the spoke next learns it, and are then visible to it.
func TestAdoptOrphanedSyncedRows(t *testing.T) {
	if err := InitTestDB(t.TempDir()); err != nil {
		t.Fatalf("InitTestDB: %v", err)
	}
	t.Cleanup(func() { CloseDB() })

	name := "Orphan"
	if _, err := ApplySyncCategoryCreate("orph-cat", name, CategoryFragment{Bitmask: CatFragmentName,
		Name: sql.NullString{String: name, Valid: true}}, "", "orph-c"); err != nil {
		t.Fatalf("ApplySyncCategoryCreate: %v", err)
	}
	if _, err := ApplySyncNoteCreate("orph-note", "Orphan", NoteFragment{Bitmask: FragmentTitle},
		time.Now().UTC(), "", "orph-n"); err != nil {
		t.Fatalf("ApplySyncNoteCreate: %v", err)
	}
	if cats, _ := ListCategories(0, 0, ownerHubUser); len(cats) != 0 {
		t.Fatalf("an ownerless category is visible before the repair: %+v", cats)
	}

	n, err := AdoptOrphanedSyncedRows(ownerHubUser)
	if err != nil {
		t.Fatalf("AdoptOrphanedSyncedRows: %v", err)
	}
	if n != 2 {
		t.Errorf("adopted %d rows, want 2", n)
	}
	if cats, _ := ListCategories(0, 0, ownerHubUser); len(cats) != 1 {
		t.Errorf("categories visible after the repair = %d, want 1", len(cats))
	}
	if note, _ := GetNoteByGUID("orph-note"); note == nil || note.CreatedBy.String != ownerHubUser {
		t.Errorf("note after the repair = %+v", note)
	}
	if n, _ := AdoptOrphanedSyncedRows(ownerHubUser); n != 0 {
		t.Errorf("second run adopted %d rows, want 0", n)
	}
}
