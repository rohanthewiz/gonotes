package models

import (
	"database/sql"

	"github.com/rohanthewiz/serr"
)

// sync_flag_backfill.go records, once, a sync change for every note that was
// already flagged when the follow-up flag started to sync (N-084).
//
// WHY
//
// Before FragmentIsFlagged existed a flag toggle recorded nothing, so a flag
// set on one device lives only there. Syncing toggles from now on does not
// move those: nothing would ever say "this note is flagged" until someone
// toggled it again. So each device, on its first open with the new column,
// says it once for each note it has flagged:
//
//	device A: n1 flagged          ─push─►  hub: n1, n2 flagged  ─pull─►  every
//	device B: n2 flagged          ─push─►                                 device
//	device C: (none)                                                      n1, n2
//
// Only "flagged" is sent, never "unflagged". Every device starts at
// unflagged, so unflagged is the state nobody has to announce, and the result
// is the union of everyone's flags. That is the chosen trade: a follow-up
// flag that quietly disappears is worse than one extra flag, which the user
// clears in one keystroke.
//
// WHEN
//
// Exactly when the note_fragments.is_flagged column is first added, which is
// what flagBackfillDue detects before the schema step runs. That makes the
// column its own once-only marker, with no extra table:
//
//	database                      note_fragments   is_flagged column   backfill
//	----------------------------  ---------------  ------------------  --------
//	created by this version       created          in the CREATE       no (no notes yet)
//	predates N-084 (incl. a       exists           added by ALTER      yes, once
//	restored older backup)
//	already migrated              exists           present             no
//
// The ALTER and the backfill are separate commits, so a crash between them
// (a window of one startup's schema step) loses the backfill for good. The
// cost is the pre-N-084 state for the notes involved: their flag stays
// device-local until toggled. That was judged too rare to buy a marker table
// for.
//
// A hub runs it too. Its own flags (set in its web UI, say) are real, and
// recording them is how its spokes learn them. A headless hub has never had
// a flag set, since none could arrive by sync, and records nothing.

// flagBackfillDue reports whether en is about to gain note_fragments'
// is_flagged column: the table exists but lacks it. It must be read before
// createNoteSchema, which adds the column.
func (en *dbEngine) flagBackfillDue() bool {
	return en.eng.Table("note_fragments") != nil && !en.hasColumn("note_fragments", "is_flagged")
}

// backfillFlagChanges records a flag-only update, claiming "flagged", for
// every live flagged note in en, all in one transaction. The change rows go
// in the note's own database (en), as every note change does, and carry the
// note's owner, which is how a hub decides whom to serve them to. Returns how
// many it recorded.
func backfillFlagChanges(en *dbEngine) (int, error) {
	type flagged struct {
		guid  string
		owner sql.NullString
	}
	// Read first, write after: the rows are collected before the transaction
	// so no cursor is open while it inserts.
	rows, err := en.Query(`SELECT guid, created_by FROM notes WHERE is_flagged = true AND deleted_at IS NULL`)
	if err != nil {
		return 0, serr.Wrap(err, "failed to read flagged notes for the flag backfill")
	}
	var notes []flagged
	for rows.Next() {
		var f flagged
		if err := rows.Scan(&f.guid, &f.owner); err != nil {
			rows.Close()
			return 0, serr.Wrap(err, "failed to scan a flagged note")
		}
		notes = append(notes, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, serr.Wrap(err, "failed to read flagged notes for the flag backfill")
	}
	if len(notes) == 0 {
		return 0, nil
	}

	err = en.Tx(func(tx *dbEngine) error {
		for _, n := range notes {
			fragmentID, err := insertNoteFragment(tx, NoteFragment{
				Bitmask:   FragmentIsFlagged,
				IsFlagged: sql.NullBool{Bool: true, Valid: true},
			})
			if err != nil {
				return serr.Wrap(err, "failed to record a flag backfill fragment", "note_guid", n.guid)
			}
			if err := insertNoteChange(tx, GenerateChangeGUID(), n.guid, OperationUpdate,
				sql.NullInt64{Int64: fragmentID, Valid: true}, n.owner.String); err != nil {
				return serr.Wrap(err, "failed to record a flag backfill change", "note_guid", n.guid)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(notes), nil
}
