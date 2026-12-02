package models

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/rohanthewiz/serr"
)

// RenameSubcategory renames one subcategory of a category everywhere it
// appears: in the category's definition and in the selection of every note
// filed under it. It returns the updated category and how many notes' links
// were rewritten.
//
// A subcategory has no row of its own. It is a string in two places: the
// category's `subcategories` JSON array (the palette the UIs offer) and each
// link's `subcategories` JSON array in note_categories (what that note is
// filed under). Renaming only the definition would orphan every note filed
// under the old name, so both are rewritten.
//
// Renaming onto a name the category already defines MERGES the two: the old
// name leaves the definition, and every note filed under it is filed under
// the existing one instead (once, even if it already had both).
//
// TRANSACTIONS AND ORDER. One transaction per database, since bytdb has none
// across the two (N-092):
//
//	privDB.Tx ─ private notes' links + one mapping change each ── commit 1
//	pubDB.Tx  ─ public notes' links  + one mapping change each ─┐
//	            the definition       + its category change     ─┴ commit 2
//
// Within a database the rewrite is all or nothing: a failure part-way used to
// leave some notes renamed, and any whose mapping change failed to record
// renamed here but never on sync peers. The definition lives in the public
// database, so it commits with the public links.
//
// The private commit goes first. A failure between the two leaves private
// notes filed under a name the definition doesn't list yet. The note form
// merges unknown selections back into the definition on its next save, so
// that state is visible and self-healing. The opposite order would leave
// private notes filed under a name no UI offers any more. The operation is
// also safe to re-run: links already rewritten have nothing to match, and the
// definition step is a plain replacement.
//
// Each transaction re-reads what it rewrites (the links, and the definition)
// under the database's writer lock, which bytdb holds from BEGIN to COMMIT.
// Rewriting from the selections read before the lock gate would put back an
// edit committed in between, such as a subcategory removed from a note.
//
// LOCKS. Before anything is written, every note the rename would touch is
// checked against the lock registry (AuthorizeBulkNoteWrite). If any note is
// open in an edit form, in any session including the caller's, the rename
// is refused with a *NotesLockedError and nothing changes. A form loaded its
// categories before the rename. When it saves, it writes that set back, so it
// would put the old name back on its note and re-add it to the definition. The
// check finishes before the first write, so a refusal leaves no note half
// renamed.
//
// Each rewritten link records one note mapping change, and the definition
// update records one category change, so both reach sync peers as ordinary
// edits. A soft-deleted note's link is rewritten too, so nothing is left
// filed under the old name, but it records no change and is not counted: its
// delete has already gone out, and a mapping change for a note peers have
// deleted would only fail there.
//
// The new name may not contain "/" or ",": those separate subcategories and
// categories in the single-line notation both UIs accept ("Work/backend,
// Personal"), so such a name could be stored but never typed back.
func RenameSubcategory(categoryID int64, from, to, userGUID string) (*Category, int, error) {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	switch {
	case from == "" || to == "":
		return nil, 0, serr.New("subcategory names cannot be empty")
	case from == to:
		return nil, 0, serr.New("the new name is the same as the old one")
	case strings.ContainsAny(to, "/,"):
		return nil, 0, serr.New(`a subcategory name cannot contain "/" or ","`)
	}

	cat, err := GetCategory(categoryID, userGUID)
	if err != nil {
		return nil, 0, err
	}
	defined := cat.SubcategoryList()
	if !slices.Contains(defined, from) {
		return nil, 0, serr.New("subcategory not found")
	}

	// Phase 1: find every note the rename would touch, in both databases,
	// without writing anything. The lock gate needs the complete list before
	// the first write. Checking one database and writing it before reading
	// the other would let a lease in the second refuse a rename that had
	// already half landed.
	var noteIDs []int64
	for _, en := range []*dbEngine{pubDB, privDB} {
		found, err := findSubcategoryLinks(en, categoryID, from)
		if err != nil {
			return nil, 0, err
		}
		for _, h := range found {
			noteIDs = append(noteIDs, h.noteID)
		}
	}

	// Phase 2: the lock gate (see LOCKS above).
	if err := AuthorizeBulkNoteWrite(noteIDs); err != nil {
		return nil, 0, err
	}

	// Phase 3: the writes, private then public (see TRANSACTIONS AND ORDER).
	privChanged := 0
	if err := privDB.Tx(func(tx *dbEngine) error {
		var err error
		privChanged, err = rewriteSubcategoryLinks(tx, categoryID, from, to)
		return err
	}); err != nil {
		return nil, 0, err
	}

	var updated *Category
	pubChanged := 0
	err = pubDB.Tx(func(tx *dbEngine) error {
		var err error
		if pubChanged, err = rewriteSubcategoryLinks(tx, categoryID, from, to); err != nil {
			return err
		}
		// The definition as it stands under the lock, not as read above, so
		// an edit to it in between (a subcategory added) is kept. The id was
		// checked against the owner above; a category deleted since then
		// fails the read and rolls back the public half.
		var current Category
		if err := scanCategory(tx.QueryRow(`SELECT `+categoryCols+` FROM categories WHERE id = ?`, categoryID), &current); err != nil {
			return serr.Wrap(err, "failed to re-read the category definition")
		}
		input := CategoryInput{Name: current.Name, Subcategories: renameInList(current.SubcategoryList(), from, to)}
		if current.Description.Valid {
			desc := current.Description.String
			input.Description = &desc
		}
		updated, err = updateCategoryOn(tx, current, input)
		return err
	})
	if err != nil {
		if privChanged > 0 {
			return nil, privChanged, serr.Wrap(err, "private notes were renamed, but public notes and the category definition were not")
		}
		return nil, 0, err
	}
	return updated, privChanged + pubChanged, nil
}

// subcategoryLink is one note's link to the category being renamed, with the
// selection as it was read.
type subcategoryLink struct {
	noteID int64
	subs   []string
}

// findSubcategoryLinks returns one database's links of a category whose
// selection names `from`. It only reads, through en: the plain engine for the
// lock gate's list, or an open transaction for the rewrite.
//
// All the category's links are read and filtered in Go rather than matched
// with a LIKE on the JSON text: a substring match on "api" would also hit
// "rapid", and the Go side has to parse the array to rewrite it anyway. The
// read finishes before any write, so no cursor is open while writing.
func findSubcategoryLinks(en *dbEngine, categoryID int64, from string) ([]subcategoryLink, error) {
	rows, err := en.Query(`SELECT note_id, subcategories FROM note_categories
		WHERE category_id = ? AND subcategories IS NOT NULL`, categoryID)
	if err != nil {
		return nil, serr.Wrap(err, "failed to read note category links")
	}
	var hits []subcategoryLink
	for rows.Next() {
		var noteID int64
		var raw sql.NullString
		if err := rows.Scan(&noteID, &raw); err != nil {
			rows.Close()
			return nil, serr.Wrap(err, "failed to scan note category link")
		}
		var subs []string
		if raw.Valid && raw.String != "" {
			if err := json.Unmarshal([]byte(raw.String), &subs); err != nil {
				// A malformed selection is left alone rather than failing the
				// whole rename; it did not name `from` in any readable way.
				continue
			}
		}
		if slices.Contains(subs, from) {
			hits = append(hits, subcategoryLink{noteID: noteID, subs: subs})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, serr.Wrap(err, "failed to read note category links")
	}
	return hits, nil
}

// rewriteSubcategoryLinks renames `from` to `to` in every link of the category
// in tx's database, recording one mapping change per live note in the same
// transaction, and returns how many live notes changed.
//
// tx must be an open transaction (dbEngine.Tx): the links are read through it,
// so the rewrite starts from what is committed under the writer lock, and any
// error from here rolls back every link and change row this call wrote.
func rewriteSubcategoryLinks(tx *dbEngine, categoryID int64, from, to string) (int, error) {
	hits, err := findSubcategoryLinks(tx, categoryID, from)
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, h := range hits {
		noteID := strconv.FormatInt(h.noteID, 10)
		col, err := subcategoriesColumn(renameInList(h.subs, from, to))
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`UPDATE note_categories SET subcategories = ?
			WHERE note_id = ? AND category_id = ?`, col, h.noteID, categoryID); err != nil {
			return 0, serr.Wrap(err, "failed to rewrite note category link", "note_id", noteID)
		}

		// A soft-deleted note keeps its links but takes no change row (see
		// RenameSubcategory). recordNoteCategoryMappingChangeOn would fail on
		// it, and inside the transaction that would undo the whole rename.
		var live int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM notes WHERE id = ? AND deleted_at IS NULL`, h.noteID).Scan(&live); err != nil {
			return 0, serr.Wrap(err, "failed to check whether a renamed note is deleted", "note_id", noteID)
		}
		if live == 0 {
			continue
		}
		if err := recordNoteCategoryMappingChangeOn(tx, h.noteID); err != nil {
			return 0, serr.Wrap(err, "failed to record a renamed note's category change", "note_id", noteID)
		}
		changed++
	}
	return changed, nil
}

// renameInList replaces `from` with `to` in place, keeping the list's order.
// If `to` is already present, `from` is dropped instead, so the result never
// holds the same name twice.
func renameInList(list []string, from, to string) []string {
	hasTo := slices.Contains(list, to)
	out := make([]string, 0, len(list))
	for _, s := range list {
		switch {
		case s == from && hasTo:
			continue
		case s == from:
			out = append(out, to)
		default:
			out = append(out, s)
		}
	}
	return out
}
