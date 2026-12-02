package models

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// N-063: conflict detection counted local changes the hub already had, so
// every pulled edit to a note this spoke had ever edited went through
// last-writer-wins (where clock skew can discard the later edit) and into
// the conflict log, which kept the whole remote change, private note text
// included, in the unencrypted public database.

const n063Hub = "n063-hub"

// conflictRows returns the conflict log rows for an entity.
func conflictRows(t *testing.T, entityGUID string) []string {
	t.Helper()
	rows, err := pubDB.Query(`SELECT local_change, remote_change FROM sync_conflicts WHERE entity_guid = ?`, entityGUID)
	if err != nil {
		t.Fatalf("read conflict log: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var l, r string
		if err := rows.Scan(&l, &r); err != nil {
			t.Fatalf("scan conflict row: %v", err)
		}
		out = append(out, l, r)
	}
	return out
}

// remoteBodyEdit is a pulled edit to a note's body, authored at the given time.
func remoteBodyEdit(guid, noteGUID, body string, at time.Time) SyncChange {
	return SyncChange{GUID: guid, EntityType: "note", EntityGUID: noteGUID, Operation: OperationUpdate,
		AuthoredAt: at, CreatedAt: at,
		Fragment: &NoteFragmentOutput{Bitmask: FragmentBody, Body: &body}}
}

func TestAPulledEditToANoteAlreadyPushedIsNotAConflict(t *testing.T) {
	n065DB(t)
	sc := &SyncClient{config: &SyncConfig{}, peerID: n063Hub}
	note, err := CreateNote(NoteInput{GUID: "n063-sent", Title: "T", Body: strPtr("mine")}, "u")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	// The create went out in an earlier cycle.
	markAllSent(t, n063Hub)

	// The hub sends an edit whose clock reads earlier than this note's
	// authored_at (another machine's clock is behind). Under last-writer-wins
	// it would lose to an edit the hub has already applied.
	edit := remoteBodyEdit("n063-r1", note.GUID, "theirs, made later", note.AuthoredAt.Time.Add(-time.Hour))
	if err := sc.applyChangeWithConflictDetection(edit); err != nil {
		t.Fatalf("apply: %v", err)
	}
	got, _ := GetNoteByGUID(note.GUID)
	if got == nil || got.Body.String != "theirs, made later" {
		t.Errorf("body = %q, want the hub's edit applied", got.Body.String)
	}
	if rows := conflictRows(t, note.GUID); len(rows) != 0 {
		t.Errorf("an edit against already-pushed changes was logged as a conflict: %v", rows)
	}
}

// An edit not yet pushed is still a conflict, and the log keeps which
// fields each side touched but none of their text.
func TestAnUnsentEditIsStillAConflictAndTheLogKeepsNoText(t *testing.T) {
	n065DB(t)
	sc := &SyncClient{config: &SyncConfig{}, peerID: n063Hub}
	note, err := CreateNote(NoteInput{GUID: "n063-unsent", Title: "T", Body: strPtr("local secret")}, "u")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	edit := remoteBodyEdit("n063-r2", note.GUID, "remote secret", note.AuthoredAt.Time.Add(-time.Hour))
	if err := sc.applyChangeWithConflictDetection(edit); err != nil {
		t.Fatalf("apply: %v", err)
	}
	got, _ := GetNoteByGUID(note.GUID)
	if got.Body.String != "local secret" {
		t.Errorf("body = %q, want the later local edit to win", got.Body.String)
	}
	rows := conflictRows(t, note.GUID)
	if len(rows) != 2 {
		t.Fatalf("conflict log rows = %v, want one conflict", rows)
	}
	for _, r := range rows {
		if strings.Contains(r, "secret") {
			t.Errorf("conflict log kept note text: %s", r)
		}
	}
	if want := `"fragment_fields":{"bitmask":` + strconv.Itoa(int(FragmentBody)) + `}`; !strings.Contains(rows[1], want) {
		t.Errorf("remote side does not name the field it touched: %s", rows[1])
	}
}

// Rows written before the log stopped keeping text are reduced at open.
func TestScrubSyncConflictLogRemovesNoteText(t *testing.T) {
	n065DB(t)
	old := `{"guid":"g","entity_type":"note","entity_guid":"n","operation":2,` +
		`"fragment":{"bitmask":6,"description":"private words","body":"private body"},"authored_at":"2026-01-01T00:00:00Z"}`
	if _, err := pubDB.Exec(`INSERT INTO sync_conflicts (id, entity_type, entity_guid, local_change, remote_change, resolution, resolved_at)
		VALUES (nextval('sync_conflicts_id_seq'), 'note', 'n063-old', ?, ?, 'lww_remote', CURRENT_TIMESTAMP)`,
		`{"guid":"l","entity_type":"note","entity_guid":"n","operation":2}`, old); err != nil {
		t.Fatalf("insert old row: %v", err)
	}
	n, err := scrubSyncConflictLog()
	if err != nil || n != 1 {
		t.Fatalf("scrubSyncConflictLog = %d, %v; want 1 row", n, err)
	}
	rows := conflictRows(t, "n063-old")
	if strings.Contains(rows[1], "private") || !strings.Contains(rows[1], `"fragment_fields":{"bitmask":6}`) {
		t.Errorf("scrubbed row = %s", rows[1])
	}
	if !strings.Contains(rows[0], `"guid":"l"`) {
		t.Errorf("the local side lost its identity: %s", rows[0])
	}
	if n, _ := scrubSyncConflictLog(); n != 0 {
		t.Errorf("second pass rewrote %d rows, want 0", n)
	}
}
