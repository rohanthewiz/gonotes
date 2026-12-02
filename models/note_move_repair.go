package models

import (
	"database/sql"
	"strconv"
	"time"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/serr"
)

// note_move_repair.go finishes privacy moves that a crash interrupted.
//
// A note lives in exactly one of the two databases, chosen by is_private,
// and its id is unique across both (the private database's sequences are
// offset). A privacy flip moves it, in two transactions because the two
// databases cannot share one (moveNoteBetweenEngines, ApplySyncNoteUpdate):
//
//	dst: insert note (version+1), copy links, change rows ── commit ─┐
//	                                         crash here ─────────────┤
//	src: delete links, delete note ────────────────────── commit ◄───┘
//
// A crash at the marked point leaves the note in both databases: reads that
// fan out across both could return either copy, and a later edit would
// change only one of them. Whichever copy has the higher version is the one
// the move wrote, so this keeps it and removes the other, along with that
// database's links for it. Change rows stay where they are, as they do after
// every flip.

// repairNotesInBothDatabases removes the stale copy of every note present in
// both databases, and reports how many it repaired.
func repairNotesInBothDatabases() (int, error) {
	pubIDs, err := noteIDSet(pubDB)
	if err != nil {
		return 0, err
	}
	privIDs, err := noteIDSet(privDB)
	if err != nil {
		return 0, err
	}

	repaired := 0
	for id := range pubIDs {
		if !privIDs[id] {
			continue
		}
		pubCopy, err := noteMoveState(pubDB, id)
		if err != nil {
			return repaired, err
		}
		privCopy, err := noteMoveState(privDB, id)
		if err != nil {
			return repaired, err
		}
		stale := pubDB
		if keepPublicCopy(pubCopy, privCopy) {
			stale = privDB
		}
		if err := removeNoteFromEngine(stale, id); err != nil {
			return repaired, serr.Wrap(err, "failed to remove the stale copy of a note found in both databases",
				"note_id", strconv.FormatInt(id, 10))
		}
		repaired++
		logger.Info("Finished an interrupted privacy move: removed the older copy of a note found in both databases",
			"note_id", id, "kept_private", stale == pubDB)
	}
	return repaired, nil
}

// noteMove is the part of a copy that decides which one a move wrote.
type noteMove struct {
	version   int64
	updatedAt time.Time
}

// keepPublicCopy decides between the two copies of a note: the higher
// version (the move always writes version+1), then the later updated_at, and
// on a full tie the private copy, since keeping a note that may be private
// in the unencrypted database is the worse mistake.
func keepPublicCopy(pub, priv noteMove) bool {
	if pub.version != priv.version {
		return pub.version > priv.version
	}
	return pub.updatedAt.After(priv.updatedAt)
}

// noteIDSet returns every note id in one database, deleted ones included (a
// soft-deleted note can be moved too).
func noteIDSet(en *dbEngine) (map[int64]bool, error) {
	rows, err := en.Query(`SELECT id FROM notes`)
	if err != nil {
		return nil, serr.Wrap(err, "failed to list note ids")
	}
	defer rows.Close()
	ids := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, serr.Wrap(err, "failed to scan a note id")
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// noteMoveState reads one copy's version and updated_at.
func noteMoveState(en *dbEngine, id int64) (noteMove, error) {
	var version sql.NullInt64
	var updated sql.NullTime
	if err := en.QueryRow(`SELECT version, updated_at FROM notes WHERE id = ?`, id).Scan(&version, &updated); err != nil {
		return noteMove{}, serr.Wrap(err, "failed to read a note copy", "note_id", strconv.FormatInt(id, 10))
	}
	return noteMove{version: version.Int64, updatedAt: updated.Time}, nil
}
