package models

import (
	"errors"
	"testing"
)

// N-066: multi-statement writes commit as one transaction per database.

func countRows(t *testing.T, en *dbEngine, query string, args ...any) int {
	t.Helper()
	var n int
	if err := en.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

// Tx commits what fn wrote, rolls all of it back when fn fails, refuses to
// commit after a statement failed even if fn swallowed the error, and runs a
// nested Tx in the outer transaction.
func TestTxCommitsOrRollsBackAsOne(t *testing.T) {
	n065DB(t)
	insert := func(en *dbEngine, guid string) error {
		_, err := en.Exec(`INSERT INTO note_changes (id, guid, note_guid, operation) VALUES (nextval('note_changes_id_seq'), ?, 'n', 2)`, guid)
		return err
	}
	count := func(guid string) int {
		return countRows(t, pubDB, `SELECT COUNT(*) FROM note_changes WHERE guid = ?`, guid)
	}

	if err := pubDB.Tx(func(tx *dbEngine) error {
		if err := insert(tx, "tx-a"); err != nil {
			return err
		}
		// Not visible outside the transaction until it commits.
		if count("tx-a") != 0 {
			t.Error("an uncommitted row was visible through the plain engine")
		}
		// A nested Tx joins this one.
		return tx.Tx(func(inner *dbEngine) error { return insert(inner, "tx-b") })
	}); err != nil {
		t.Fatalf("Tx: %v", err)
	}
	if count("tx-a") != 1 || count("tx-b") != 1 {
		t.Error("committed rows are missing")
	}

	boom := errors.New("boom")
	if err := pubDB.Tx(func(tx *dbEngine) error {
		if err := insert(tx, "tx-c"); err != nil {
			return err
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("Tx error = %v, want boom", err)
	}
	if count("tx-c") != 0 {
		t.Error("a rolled-back row was committed")
	}

	// A failed statement whose error fn ignores: tx-d must not commit.
	err := pubDB.Tx(func(tx *dbEngine) error {
		_ = insert(tx, "tx-d")
		_ = insert(tx, "tx-a") // duplicate guid: fails, session enters its failed state
		return nil
	})
	if err == nil {
		t.Fatal("Tx committed after a failed statement")
	}
	if count("tx-d") != 0 {
		t.Error("a row from a failed transaction was committed")
	}

	// Writing through the plain engine from inside its own transaction is
	// refused (bytdb's reentrancy guard), not a hang, and rolls back.
	err = pubDB.Tx(func(tx *dbEngine) error {
		if err := insert(tx, "tx-e"); err != nil {
			return err
		}
		return insert(pubDB, "tx-f")
	})
	if err == nil {
		t.Fatal("a write through the plain engine inside its transaction was allowed")
	}
	if count("tx-e") != 0 || count("tx-f") != 0 {
		t.Error("rows from a refused transaction were committed")
	}
}

// A privacy move interrupted after the destination committed leaves the note
// in both databases; the repair at open keeps the copy the move wrote.
func TestRepairNotesInBothDatabases(t *testing.T) {
	n065DB(t)
	note, err := CreateNote(NoteInput{GUID: "n066-move", Title: "Was public"}, "u")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	cat, err := CreateCategory(CategoryInput{Name: "C"}, "u")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	if err := AddCategoryToNote(note.ID, cat.ID, "u"); err != nil {
		t.Fatalf("AddCategoryToNote: %v", err)
	}

	// The move's first half, as moveNoteBetweenEngines writes it, without
	// the second: the note (version+1) and its links land in the private
	// database, and the public copy stays.
	input := NoteInput{GUID: note.GUID, Title: "Now private", IsPrivate: true}
	if err := privDB.Tx(func(tx *dbEngine) error {
		if _, err := tx.Exec(`INSERT INTO notes (id, guid, title, is_private, created_by, version)
			VALUES (?, ?, ?, ?, ?, ?)`, note.ID, note.GUID, input.Title, true, "u", note.Version+1); err != nil {
			return err
		}
		return copyNoteCategories(pubDB, tx, note.ID)
	}); err != nil {
		t.Fatalf("first half of the move: %v", err)
	}

	n, err := repairNotesInBothDatabases()
	if err != nil || n != 1 {
		t.Fatalf("repairNotesInBothDatabases = %d, %v; want 1", n, err)
	}
	if countRows(t, pubDB, `SELECT COUNT(*) FROM notes WHERE id = ?`, note.ID) != 0 ||
		countRows(t, pubDB, `SELECT COUNT(*) FROM note_categories WHERE note_id = ?`, note.ID) != 0 {
		t.Error("the stale public copy or its links survived")
	}
	got, _ := GetNoteByGUID(note.GUID)
	if got == nil || got.Title != "Now private" || !got.IsPrivate {
		t.Errorf("kept copy = %+v, want the private one the move wrote", got)
	}
	if links, _ := noteLinks(note.ID); len(links) != 1 {
		t.Errorf("kept copy has %d links, want 1", len(links))
	}
	if n, _ := repairNotesInBothDatabases(); n != 0 {
		t.Errorf("second pass repaired %d, want 0", n)
	}
}

// On a full tie the private copy is kept: leaving a possibly private note in
// the unencrypted database is the worse mistake.
func TestKeepPublicCopyPrefersVersionThenTimeThenPrivate(t *testing.T) {
	if !keepPublicCopy(noteMove{version: 3}, noteMove{version: 2}) {
		t.Error("higher public version not kept")
	}
	if keepPublicCopy(noteMove{version: 2}, noteMove{version: 3}) {
		t.Error("higher private version not kept")
	}
	if keepPublicCopy(noteMove{version: 2}, noteMove{version: 2}) {
		t.Error("a full tie kept the public copy")
	}
}
