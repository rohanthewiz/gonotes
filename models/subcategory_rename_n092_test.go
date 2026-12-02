package models

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/rohanthewiz/serr"
)

// N-092: a subcategory rename commits one transaction per database, private
// first, with the public links and the definition together.
//
// Failures are injected by dropping a fragments table, so that recording a
// change row fails after the link writes before it have gone through. bytdb
// has no foreign keys on those tables, and reopening the databases recreates
// the table (ensureTable), which is how the re-run below gets a working
// schema back.

const n092User = "n092-user"

// n092Fixture is a category "Work" [api ops] with notes filed under "api":
// pubNotes public, privNotes private.
type n092Fixture struct {
	dir       string
	catID     int64
	pubNotes  []int64
	privNotes []int64
}

func newN092Fixture(t *testing.T, pub, priv int) *n092Fixture {
	t.Helper()
	f := &n092Fixture{dir: t.TempDir()}
	if err := InitTestDB(f.dir); err != nil {
		t.Fatalf("InitTestDB: %v", err)
	}
	t.Cleanup(func() { CloseDB() })

	cat, err := CreateCategory(CategoryInput{Name: "Work", Subcategories: []string{"api", "ops"}}, n092User)
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	f.catID = cat.ID
	mk := func(private bool, i int) int64 {
		t.Helper()
		guid := "n092-pub-" + strconv.Itoa(i)
		if private {
			guid = "n092-priv-" + strconv.Itoa(i)
		}
		n, err := CreateNote(NoteInput{GUID: guid, Title: guid, IsPrivate: private}, n092User)
		if err != nil {
			t.Fatalf("CreateNote: %v", err)
		}
		if err := AddCategoryToNoteWithSubcategories(n.ID, cat.ID, []string{"api"}, n092User); err != nil {
			t.Fatalf("link note %d: %v", i, err)
		}
		return n.ID
	}
	for i := range pub {
		f.pubNotes = append(f.pubNotes, mk(false, i))
	}
	for i := range priv {
		f.privNotes = append(f.privNotes, mk(true, i))
	}
	return f
}

// selection reads a note's link straight from the table, so a soft-deleted
// note's link can be read too.
func (f *n092Fixture) selection(t *testing.T, en *dbEngine, noteID int64) []string {
	t.Helper()
	var raw string
	if err := en.QueryRow(`SELECT subcategories FROM note_categories WHERE note_id = ? AND category_id = ?`,
		noteID, f.catID).Scan(&raw); err != nil {
		t.Fatalf("read link of note %d: %v", noteID, err)
	}
	var subs []string
	if err := json.Unmarshal([]byte(raw), &subs); err != nil {
		t.Fatalf("parse link of note %d: %v", noteID, err)
	}
	return subs
}

func (f *n092Fixture) definition(t *testing.T) []string {
	t.Helper()
	cat, err := GetCategory(f.catID, n092User)
	if err != nil {
		t.Fatalf("GetCategory: %v", err)
	}
	return cat.SubcategoryList()
}

func changeRows(t *testing.T, en *dbEngine) int {
	return countRows(t, en, `SELECT COUNT(*) FROM note_changes`)
}

// A failure in the public transaction, at its very end (the definition's
// change record), rolls back every public link and mapping change with the
// definition. The private half has committed and is reported. Re-running
// once the fault is gone finishes the rename.
func TestRenamePublicHalfCommitsWithTheDefinition(t *testing.T) {
	f := newN092Fixture(t, 2, 1)
	pubBefore, privBefore := changeRows(t, pubDB), changeRows(t, privDB)

	if _, err := pubDB.Exec(`DROP TABLE category_fragments`); err != nil {
		t.Fatalf("drop category_fragments: %v", err)
	}
	_, n, err := RenameSubcategory(f.catID, "api", "http", n092User)
	if err == nil {
		t.Fatal("rename succeeded with the definition's change record failing")
	}
	// The wrap's message is a serr field: it reaches the log, not Error().
	if msg := serr.StringFromErr(err); !strings.Contains(msg, "private notes were renamed") {
		t.Errorf("error %q does not say the private half landed", msg)
	}
	if n != 1 {
		t.Errorf("notes reported renamed = %d, want 1 (the private note)", n)
	}

	for _, id := range f.pubNotes {
		if got := f.selection(t, pubDB, id); !slices.Equal(got, []string{"api"}) {
			t.Errorf("public note %d = %v, want [api]: its link outlived the failed transaction", id, got)
		}
	}
	if got := changeRows(t, pubDB) - pubBefore; got != 0 {
		t.Errorf("public change rows added = %d, want 0", got)
	}
	if got := f.definition(t); !slices.Equal(got, []string{"api", "ops"}) {
		t.Errorf("definition = %v, want [api ops]", got)
	}
	if got := f.selection(t, privDB, f.privNotes[0]); !slices.Equal(got, []string{"http"}) {
		t.Errorf("private note = %v, want [http] (committed first)", got)
	}
	if got := changeRows(t, privDB) - privBefore; got != 1 {
		t.Errorf("private change rows added = %d, want 1", got)
	}

	// Reopen (recreating the table) and run it again: the public half lands,
	// and the private note, already renamed, has nothing left to match.
	CloseDB()
	if err := InitTestDB(f.dir); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	updated, n, err := RenameSubcategory(f.catID, "api", "http", n092User)
	if err != nil {
		t.Fatalf("re-run: %v", err)
	}
	if n != 2 {
		t.Errorf("re-run renamed %d notes, want 2 (the public ones)", n)
	}
	if got := updated.SubcategoryList(); !slices.Equal(got, []string{"http", "ops"}) {
		t.Errorf("definition after re-run = %v, want [http ops]", got)
	}
	if got := changeRows(t, pubDB) - pubBefore; got != 2 {
		t.Errorf("public change rows after re-run = %d, want 2", got)
	}
	if got := changeRows(t, privDB) - privBefore; got != 1 {
		t.Errorf("private change rows after re-run = %d, want still 1", got)
	}
}

// A failure in the private transaction, after a link has been rewritten,
// undoes that link, and nothing public is attempted: the rename leaves every
// note and the definition as they were.
func TestRenamePrivateFailureChangesNothing(t *testing.T) {
	f := newN092Fixture(t, 1, 2)
	pubBefore, privBefore := changeRows(t, pubDB), changeRows(t, privDB)

	// The first private note's link UPDATE goes through, then its change
	// row fails.
	if _, err := privDB.Exec(`DROP TABLE note_fragments`); err != nil {
		t.Fatalf("drop note_fragments: %v", err)
	}
	if _, n, err := RenameSubcategory(f.catID, "api", "http", n092User); err == nil || n != 0 {
		t.Fatalf("rename = %d notes, %v; want 0 and an error", n, err)
	}

	for _, id := range f.privNotes {
		if got := f.selection(t, privDB, id); !slices.Equal(got, []string{"api"}) {
			t.Errorf("private note %d = %v, want [api]: a rewritten link was not rolled back", id, got)
		}
	}
	if got := f.selection(t, pubDB, f.pubNotes[0]); !slices.Equal(got, []string{"api"}) {
		t.Errorf("public note = %v, want [api]", got)
	}
	if got := f.definition(t); !slices.Equal(got, []string{"api", "ops"}) {
		t.Errorf("definition = %v, want [api ops]", got)
	}
	if pub, priv := changeRows(t, pubDB)-pubBefore, changeRows(t, privDB)-privBefore; pub != 0 || priv != 0 {
		t.Errorf("change rows added: public %d, private %d; want none", pub, priv)
	}
}

// A soft-deleted note filed under the old name has its link rewritten but
// records no change and is not counted. Recording one fails (the note is
// gone), which inside the transaction would have undone the whole rename.
func TestRenameRewritesADeletedNotesLinkWithoutAChange(t *testing.T) {
	f := newN092Fixture(t, 2, 0)
	gone := f.pubNotes[1]
	if ok, err := DeleteNote(gone, n092User); err != nil || !ok {
		t.Fatalf("DeleteNote = %v, %v", ok, err)
	}
	before := changeRows(t, pubDB)

	_, n, err := RenameSubcategory(f.catID, "api", "http", n092User)
	if err != nil {
		t.Fatalf("rename with a deleted note filed under the old name: %v", err)
	}
	if n != 1 {
		t.Errorf("notes renamed = %d, want 1 (the live one)", n)
	}
	for _, id := range f.pubNotes {
		if got := f.selection(t, pubDB, id); !slices.Equal(got, []string{"http"}) {
			t.Errorf("note %d = %v, want [http]", id, got)
		}
	}
	if got := changeRows(t, pubDB) - before; got != 1 {
		t.Errorf("change rows added = %d, want 1 (none for the deleted note)", got)
	}
}
