package models

import (
	"database/sql"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/serr"
)

// sync_change_owner.go fills in the owner (change_user) on change rows that
// were recorded without one.
//
// WHY IT MATTERS
//
// A hub serves each user the changes they own, and it decides that from the
// change row's change_user (GetUnsentChangesForPeer,
// GetUnsentCategoryChangesForPeer, CountUnsentChangesForPeer). It used to
// decide it by joining the change row to the note or category row, which
// lost every change whose entity row was not beside it (N-065):
//
//	categories                 category_changes
//	  (row hard-deleted)         create  owner=?   ─┐ the join finds no
//	                             delete  owner=?   ─┘ category: never served
//
//	public DB                  private DB
//	  note_changes: create,      notes: the note (moved here by a flip)
//	  edits (note row gone)      note_changes: the flip
//	  → join fails: unserved     → served alone, a partial fragment
//
// Rows recorded since N-064 always name their owner. Rows from before that
// can be blank (the hub recorded relays, compacted snapshots and its own
// category edits that way), and filtering on change_user would hide them.
// This pass gives each such row its entity's owner.
//
// WHERE THE OWNER COMES FROM
//
//  1. The entity row, in whichever database holds it, soft-deleted included
//     (a note's change rows can sit in the other database after a flip).
//  2. Failing that, another change row for the same entity that names one:
//     a hard-deleted category has no row left, but a create pushed by a
//     spoke was stamped with its owner by the hub's push handler.
//
// A row with neither stays blank, which leaves it where the join left it:
// served to nobody under a user filter.
//
// It runs at every open, after the schema is built. Each pass touches only
// blank rows, so once a database is filled in it reads the blank set (empty,
// or the few unresolvable rows) and writes nothing. A failure is logged and
// the open goes on: an unfilled row is served as it was before this existed,
// which is no worse than not running.

// backfillChangeOwners fills change_user on blank note and category change
// rows from their entity's owner. Returns how many rows it filled.
func backfillChangeOwners() (int64, error) {
	var filled int64

	// Notes: change rows live in both databases, and the owner is looked up
	// across both, since a privacy flip parts a note from its earlier rows.
	for _, en := range []*dbEngine{pubDB, privDB} {
		guids, err := blankOwnerGUIDs(en, `SELECT DISTINCT note_guid FROM note_changes
			WHERE change_user IS NULL OR change_user = ''`)
		if err != nil {
			return filled, err
		}
		for _, g := range guids {
			owner, err := noteOwnerAnywhere(g)
			if err != nil {
				return filled, err
			}
			if owner == "" {
				continue
			}
			res, err := en.Exec(`UPDATE note_changes SET change_user = ?
				WHERE note_guid = ? AND (change_user IS NULL OR change_user = '')`, owner, g)
			if err != nil {
				return filled, serr.Wrap(err, "failed to fill note change owners", "note_guid", g)
			}
			n, _ := res.RowsAffected()
			filled += n
		}
	}

	// Categories: one table, in the public database.
	guids, err := blankOwnerGUIDs(pubDB, `SELECT DISTINCT category_guid FROM category_changes
		WHERE change_user IS NULL OR change_user = ''`)
	if err != nil {
		return filled, err
	}
	for _, g := range guids {
		owner, err := ownerFromRowOrChanges(pubDB,
			`SELECT created_by FROM categories WHERE guid = ?`,
			`SELECT change_user FROM category_changes WHERE category_guid = ? AND change_user IS NOT NULL AND change_user != '' LIMIT 1`,
			g)
		if err != nil {
			return filled, err
		}
		if owner == "" {
			continue
		}
		res, err := pubDB.Exec(`UPDATE category_changes SET change_user = ?
			WHERE category_guid = ? AND (change_user IS NULL OR change_user = '')`, owner, g)
		if err != nil {
			return filled, serr.Wrap(err, "failed to fill category change owners", "category_guid", g)
		}
		n, _ := res.RowsAffected()
		filled += n
	}

	if filled > 0 {
		logger.Info("Filled in the owner on change rows recorded without one", "rows", filled)
	}
	return filled, nil
}

// blankOwnerGUIDs runs a SELECT DISTINCT of entity GUIDs and collects them.
func blankOwnerGUIDs(en *dbEngine, query string) ([]string, error) {
	rows, err := en.Query(query)
	if err != nil {
		return nil, serr.Wrap(err, "failed to list change rows without an owner")
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err != nil {
			return nil, serr.Wrap(err, "failed to scan a change row's entity GUID")
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// noteOwnerAnywhere finds a note's owner from its row or its change rows, in
// either database.
func noteOwnerAnywhere(noteGUID string) (string, error) {
	for _, en := range []*dbEngine{pubDB, privDB} {
		owner, err := ownerFromRowOrChanges(en,
			`SELECT created_by FROM notes WHERE guid = ?`, "", noteGUID)
		if err != nil || owner != "" {
			return owner, err
		}
	}
	for _, en := range []*dbEngine{pubDB, privDB} {
		owner, err := ownerFromRowOrChanges(en, "",
			`SELECT change_user FROM note_changes WHERE note_guid = ? AND change_user IS NOT NULL AND change_user != '' LIMIT 1`,
			noteGUID)
		if err != nil || owner != "" {
			return owner, err
		}
	}
	return "", nil
}

// ownerFromRowOrChanges tries rowQuery, then changesQuery (either may be
// empty), each a single-column SELECT taking the entity GUID, and returns the
// first non-empty answer, or "" when neither has one.
func ownerFromRowOrChanges(en *dbEngine, rowQuery, changesQuery, guid string) (string, error) {
	for _, q := range []string{rowQuery, changesQuery} {
		if q == "" {
			continue
		}
		var owner sql.NullString
		err := en.QueryRow(q, guid).Scan(&owner)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return "", serr.Wrap(err, "failed to look up an owner", "guid", guid)
		}
		if owner.String != "" {
			return owner.String, nil
		}
	}
	return "", nil
}
