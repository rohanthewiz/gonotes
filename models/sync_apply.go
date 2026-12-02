package models

import (
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/serr"
)

// sync_apply.go applies changes received from a peer. Notes are routed to
// the database matching their privacy (a synced privacy flip moves the note
// between databases, mirroring UpdateNote); categories, being a public-only
// table, always land in the public database. There is no cache and no
// per-note encryption — the private database is encrypted as a whole.

// originChangeGUID is the identity of the change being applied, and every
// ApplySync* function takes one.
//
// It is what the local change row records as its OWN guid, rather than a fresh
// one, and that single decision is what makes a hub-and-two-spokes topology
// converge:
//
//	spoke A ──push(X)──► hub records X ──pull──► spoke A sees X, already has it
//	                          │                  (changeGUIDExists → skip)
//	                          └────pull────────► spoke B applies X, records X
//	                                             ──push(X)──► hub already has X
//
// With a fresh guid at each hop, none of those "already has it" checks fire:
// the hub hands every spoke back its own change under a new name, each side
// applies it and records another change, and the log grows without end. The
// idempotency check in ApplyIncomingSyncChange has always been written for
// this; it just never had a stable identity to check against.
//
// An empty originChangeGUID means "no incoming change to inherit from" and
// generates one, which is what a caller outside the sync path gets.

// ApplySyncNoteCreate inserts a note from sync data with an explicit
// authored_at (preserving the source authoring time). Records an
// OperationSync change so peers don't re-propagate it.
func ApplySyncNoteCreate(noteGUID, title string, fragment NoteFragment, authoredAt time.Time, userGUID, originChangeGUID string) (*Note, error) {
	description := fragment.Description
	body := fragment.Body
	tags := fragment.Tags
	isPrivate := false
	if fragment.IsPrivate.Valid {
		isPrivate = fragment.IsPrivate.Bool
	}
	// A create from a peer older than N-084 says nothing about the flag, and
	// a note nobody flagged is unflagged, so absent reads as false.
	isFlagged := fragment.Bitmask&FragmentIsFlagged != 0 && fragment.IsFlagged.Valid && fragment.IsFlagged.Bool

	// A create should never carry a diff — there is no base to apply it to.
	// Permanent: the same create fails the same way however often it is sent.
	if fragment.BodyIsDiff {
		return nil, permanentApplyErr(serr.New("cannot apply body diff for note creation — need full body snapshot"))
	}

	en := noteEngine(isPrivate)
	createdBy := sql.NullString{String: userGUID, Valid: userGUID != ""}

	// version starts at 1, stated rather than defaulted. Every INSERT into
	// notes names it explicitly for the same reason: on a database that
	// predates the column, the value comes from the ALTER's default, and a
	// note that arrived by sync with a NULL version would sit outside the
	// optimistic-concurrency guard entirely (0 means "unchecked").
	query := `
		INSERT INTO notes (id, guid, title, description, body, tags, is_private, is_flagged, created_by, updated_by,
		                   authored_at, synced_at, version)
		VALUES (nextval('notes_id_seq'), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP, 1)
		RETURNING ` + noteCols

	// The note, its filing and its relay row commit together (N-066): a
	// crash between them used to leave a note that this machine never
	// relayed. A failure anywhere fails the apply, which the pull retries.
	note := &Note{}
	err := en.Tx(func(tx *dbEngine) error {
		if err := scanNoteRow(tx.QueryRow(query,
			noteGUID, title, description, body, tags, isPrivate, isFlagged, createdBy, createdBy, authoredAt,
		), note); err != nil {
			return serr.Wrap(err, "failed to insert synced note")
		}
		return recordSyncNoteCreate(tx, note, fragment, userGUID, originChangeGUID)
	})
	if err != nil {
		return nil, err
	}
	return note, nil
}

// recordSyncNoteCreate files a just-created synced note and records its relay
// row, in tx (the note's database transaction).
func recordSyncNoteCreate(tx *dbEngine, note *Note, fragment NoteFragment, userGUID, originChangeGUID string) error {
	noteGUID := note.GUID
	// File the note BEFORE recording the relay, so the relay can carry the
	// filing. A create once recorded only the plain fields here and left the
	// mappings to its caller, so a note filed at birth reached the hub filed
	// and every other peer unfiled.
	applyIncomingFiling(tx, note.ID, fragment)

	// Record OperationSync so it won't be pushed back to the originator.
	syncFragment := createFragmentFromInput(NoteInput{
		Title:       note.Title,
		Description: nullStringToPtr(note.Description),
		Body:        nullStringToPtr(note.Body),
		Tags:        nullStringToPtr(note.Tags),
		IsPrivate:   note.IsPrivate,
	}, FragmentTitle|FragmentDescription|FragmentBody|FragmentTags|FragmentIsPrivate)
	// The categories bit is claimed only when the incoming change claimed
	// it: a create that said nothing about filing must not relay "unfiled"
	// over a peer's own filing. The value is re-read from disk rather than
	// copied from the fragment, for the same reason the update path
	// snapshots — it is what this machine actually holds (a mapping whose
	// category has not arrived yet is skipped above, and so is absent here).
	if fragment.Bitmask&FragmentCategories != 0 {
		syncFragment.Bitmask |= FragmentCategories
		syncFragment.Categories = note.categoriesSnapshotForRelay(tx)
	}
	// The flag follows the same rule as the filing, for the same reason: a
	// create from an older peer said nothing about it, and relaying
	// "unflagged" on its behalf would clear a flag some other peer set.
	if fragment.Bitmask&FragmentIsFlagged != 0 {
		syncFragment.Bitmask |= FragmentIsFlagged
		syncFragment.IsFlagged = sql.NullBool{Bool: note.IsFlagged, Valid: true}
	}
	fragmentID, err := insertNoteFragment(tx, syncFragment)
	if err != nil {
		return serr.Wrap(err, "failed to record sync note create fragment", "note_guid", noteGUID)
	}
	if err := insertNoteChange(tx, relayChangeGUID(originChangeGUID), noteGUID, OperationSync,
		sql.NullInt64{Int64: fragmentID, Valid: true}, userGUID); err != nil {
		return serr.Wrap(err, "failed to record sync note create change", "note_guid", noteGUID)
	}
	return nil
}

// ApplySyncNoteUpdate updates a note from sync data, preserving the source
// authored_at. It resolves the incoming fragment (applying a body diff when
// present) against the current note, and — if the privacy bit flips — moves
// the note between the two databases.
func ApplySyncNoteUpdate(noteGUID string, fragment NoteFragment, authoredAt time.Time, originChangeGUID string) error {
	existing, err := GetNoteByGUID(noteGUID)
	if err != nil {
		return serr.Wrap(err, "failed to get existing note for sync update")
	}
	if existing == nil {
		// Permanent: this machine lacks the note the update builds on, and
		// resending the update cannot supply it. A full snapshot can (see
		// the spoke's resend in sync_issues.go).
		return permanentApplyErr(serr.New("note not found for sync update: " + noteGUID))
	}

	// fieldBits are the fields stored on the note row itself. Categories live
	// in link rows, so a change can be real — and must be relayed — while
	// naming none of these. Returning early on fieldBits alone (as this once
	// did) applied a refiling locally via the caller but never recorded it,
	// so a hub swallowed every categories-only edit instead of fanning it out.
	//
	// contentBits are the row fields that are authored content: a change that
	// claims any of them rewrites the row and takes the sender's authored_at.
	// The flag is a row field too, but not content (FragmentIsFlagged), so a
	// change that claims only the flag writes the flag and nothing else. Its
	// sender's authored_at is just the note's previous authoring time, and
	// writing it here could move this note's time backwards past an edit
	// that reached this machine from a third one.
	const contentBits = FragmentTitle | FragmentDescription | FragmentBody | FragmentTags | FragmentIsPrivate
	const fieldBits = contentBits | FragmentIsFlagged
	if fragment.Bitmask&(fieldBits|FragmentCategories) == 0 {
		return nil
	}

	// Resolve the target field values from existing + fragment.
	resolved := *existing
	if fragment.Bitmask&FragmentTitle != 0 && fragment.Title.Valid {
		resolved.Title = fragment.Title.String
	}
	if fragment.Bitmask&FragmentDescription != 0 {
		resolved.Description = fragment.Description
	}
	if fragment.Bitmask&FragmentBody != 0 {
		if fragment.BodyIsDiff && fragment.Body.Valid {
			currentBody := ""
			if existing.Body.Valid {
				currentBody = existing.Body.String
			}
			newBody, derr := applyBodyDiff(currentBody, fragment.Body.String)
			if derr != nil {
				// Permanent: the diff was cut against a body this machine
				// does not hold, and it will not patch any better next time.
				return permanentApplyErr(serr.Wrap(derr, "failed to apply body diff during sync update"))
			}
			resolved.Body = sql.NullString{String: newBody, Valid: true}
		} else {
			resolved.Body = fragment.Body
		}
	}
	if fragment.Bitmask&FragmentTags != 0 {
		resolved.Tags = fragment.Tags
	}
	if fragment.Bitmask&FragmentIsPrivate != 0 && fragment.IsPrivate.Valid {
		resolved.IsPrivate = fragment.IsPrivate.Bool
	}
	if fragment.Bitmask&FragmentIsFlagged != 0 && fragment.IsFlagged.Valid {
		resolved.IsFlagged = fragment.IsFlagged.Bool
	}

	src := noteEngine(existing.IsPrivate)
	dst := noteEngine(resolved.IsPrivate)
	now := time.Now().UTC()

	// Sync bumps the version but never GUARDS on it. That asymmetry is the
	// point: sync has already resolved this conflict by its own rules (see
	// sync_conflict.go) and its job is to land the result, not to ask again.
	// Bumping still matters — a local form that had the pre-sync note open must
	// be told its base moved, which is exactly what the counter is for.
	// relay records the incoming change in tx: the filing first, then the
	// relay row snapshotted from the RESOLVED state.
	//
	// File the note before the relay is recorded: noteRelayFragment re-reads
	// the links for the categories bit, and reading them before this point
	// relayed the PREVIOUS filing — "null" for a note being filed for the
	// first time, which peers apply as "unfile". After a privacy flip the
	// links have already moved to dst, which is where this writes.
	//
	// The relay is a snapshot rather than the incoming fragment because a
	// body diff is expressed against the SENDER's previous body: relaying it
	// verbatim to a third machine asks it to patch a base it may never have
	// had. A snapshot of what this note now says cannot fail that way. (Same
	// reasoning as the compactor — see sync_compact.go.)
	//
	// The relay carries the note's owner. A peer that does not have the note
	// yet creates it from this row (operation 9 lands as a create there),
	// taking created_by from change_user; an empty one filed it under
	// nobody, invisible to every user (N-064).
	relay := func(tx *dbEngine) error {
		applyIncomingFiling(tx, existing.ID, fragment)
		relayFragment := noteRelayFragment(tx, &resolved, fragment.Bitmask)
		fragmentID, err := insertNoteFragment(tx, relayFragment)
		if err != nil {
			return serr.Wrap(err, "failed to record sync update fragment", "note_guid", noteGUID)
		}
		if err := insertNoteChange(tx, relayChangeGUID(originChangeGUID), noteGUID, OperationSync,
			sql.NullInt64{Int64: fragmentID, Valid: true}, existing.CreatedBy.String); err != nil {
			return serr.Wrap(err, "failed to record sync update change", "note_guid", noteGUID)
		}
		return nil
	}

	// Each write and its relay row commit together (N-066).
	if src == dst {
		return dst.Tx(func(tx *dbEngine) error {
			// Three shapes, by what the change claims:
			//
			//	content (± flag)   the whole row, authored_at from the sender
			//	flag only          is_flagged alone, as a local toggle writes
			//	                   it: the version bumps (an open editor
			//	                   carries the flag through its save, see
			//	                   ToggleNoteFlag), the times stay
			//	neither            categories only: the row is untouched,
			//	                   version included
			//
			// Categories only leaves the version alone because a local
			// refiling does not bump it either (link rows sit outside the
			// optimistic-concurrency guard), and an apply must not make an
			// open editor report a conflict over a field it never edits.
			switch {
			case fragment.Bitmask&contentBits != 0:
				if _, err := tx.Exec(`
					UPDATE notes SET title = ?, description = ?, body = ?, tags = ?, is_private = ?, is_flagged = ?,
					    authored_at = ?, synced_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP,
					    version = version + 1
					WHERE guid = ? AND deleted_at IS NULL`,
					resolved.Title, resolved.Description, resolved.Body, resolved.Tags, resolved.IsPrivate,
					resolved.IsFlagged, authoredAt, noteGUID,
				); err != nil {
					return serr.Wrap(err, "failed to update note from sync")
				}
			case fragment.Bitmask&FragmentIsFlagged != 0:
				if _, err := tx.Exec(`
					UPDATE notes SET is_flagged = ?, synced_at = CURRENT_TIMESTAMP, version = version + 1
					WHERE guid = ? AND deleted_at IS NULL`,
					resolved.IsFlagged, noteGUID,
				); err != nil {
					return serr.Wrap(err, "failed to update note flag from sync")
				}
			}
			return relay(tx)
		})
	}

	// Privacy flip: move the note (and its links) to the other database,
	// preserving id/guid/created_at. As in moveNoteBetweenEngines, dst
	// commits first (note, links, filing, relay) and src's copy is removed
	// after, so a crash between leaves the note in both databases with the
	// newer copy in dst, which repairNotesInBothDatabases keeps.
	insertQuery := `
		INSERT INTO notes (id, guid, title, description, body, tags, is_private, is_flagged,
		                   created_by, updated_by, created_at, updated_at, authored_at, synced_at, deleted_at, version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP, ?, ?)`
	err = dst.Tx(func(tx *dbEngine) error {
		if _, err := tx.Exec(insertQuery,
			existing.ID, existing.GUID, resolved.Title, resolved.Description, resolved.Body, resolved.Tags,
			resolved.IsPrivate, resolved.IsFlagged, existing.CreatedBy, existing.UpdatedBy,
			existing.CreatedAt, now, authoredAt, existing.DeletedAt, existing.Version+1,
		); err != nil {
			return serr.Wrap(err, "failed to insert moved note during sync privacy flip")
		}
		if err := copyNoteCategories(src, tx, existing.ID); err != nil {
			return serr.Wrap(err, "failed to copy note category links during sync privacy flip")
		}
		return relay(tx)
	})
	if err != nil {
		return err
	}
	if err := removeNoteFromEngine(src, existing.ID); err != nil {
		return serr.Wrap(err, "failed to remove the note from its old database during sync privacy flip")
	}
	return nil
}

// ApplySyncNoteDelete soft-deletes a note received via sync (idempotent).
func ApplySyncNoteDelete(noteGUID, originChangeGUID string) error {
	existing, err := GetNoteByGUID(noteGUID)
	if err != nil {
		return serr.Wrap(err, "failed to resolve note for sync delete")
	}
	if existing == nil {
		return nil // Already deleted or unknown — idempotent.
	}
	en := noteEngine(existing.IsPrivate)

	// The delete and its relay row commit together (N-066).
	return en.Tx(func(tx *dbEngine) error {
		result, err := tx.Exec(
			`UPDATE notes SET deleted_at = CURRENT_TIMESTAMP, synced_at = CURRENT_TIMESTAMP, version = version + 1 WHERE guid = ? AND deleted_at IS NULL`,
			noteGUID,
		)
		if err != nil {
			return serr.Wrap(err, "failed to soft-delete synced note")
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return nil
		}
		if err := insertNoteChange(tx, relayChangeGUID(originChangeGUID), noteGUID, OperationDelete,
			sql.NullInt64{}, existing.CreatedBy.String); err != nil {
			return serr.Wrap(err, "failed to record sync delete change", "note_guid", noteGUID)
		}
		return nil
	})
}

// ApplySyncCategoryCreate creates a category from sync data (public database).
func ApplySyncCategoryCreate(categoryGUID, name string, fragment CategoryFragment, userGUID, originChangeGUID string) (*Category, error) {
	description := fragment.Description
	subcategories := fragment.Subcategories

	createdBy := sql.NullString{}
	if userGUID != "" {
		createdBy = sql.NullString{String: userGUID, Valid: true}
	}

	query := `INSERT INTO categories (id, guid, name, description, subcategories, created_by)
		VALUES (nextval('categories_id_seq'), ?, ?, ?, ?, ?)
		RETURNING ` + categoryCols

	// The category and its relay row commit together (N-066).
	var category Category
	err := pubDB.Tx(func(tx *dbEngine) error {
		if err := scanCategory(tx.QueryRow(query, categoryGUID, name, description, subcategories, createdBy), &category); err != nil {
			return serr.Wrap(err, "failed to insert synced category")
		}
		// The relay claims every field, read back from the row just written,
		// rather than repeating the incoming fragment: a peer that receives
		// it creates the category from it, and a relay that claims only part
		// of a category is refused there as one (see
		// applyIncomingCategoryChange). The note create relay does the same.
		fragmentID, err := insertCategoryFragment(tx, categorySnapshotFragment(&category, allCategoryFragmentBits))
		if err != nil {
			return serr.Wrap(err, "failed to record sync category create fragment", "category_guid", categoryGUID)
		}
		// Owner on the relay for the same reason as the note relays: the
		// next peer creates the category from it.
		if err := insertCategoryChange(tx, relayChangeGUID(originChangeGUID), categoryGUID, OperationSync,
			sql.NullInt64{Int64: fragmentID, Valid: true}, userGUID); err != nil {
			return serr.Wrap(err, "failed to record sync category create change", "category_guid", categoryGUID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &category, nil
}

// ApplySyncCategoryUpdate updates a category from sync data (public database).
func ApplySyncCategoryUpdate(categoryGUID string, fragment CategoryFragment, originChangeGUID string) error {
	setClauses := []string{}
	args := []any{}

	if fragment.Bitmask&CatFragmentName != 0 && fragment.Name.Valid {
		setClauses = append(setClauses, "name = ?")
		args = append(args, fragment.Name.String)
	}
	if fragment.Bitmask&CatFragmentDescription != 0 {
		setClauses = append(setClauses, "description = ?")
		args = append(args, fragment.Description)
	}
	if fragment.Bitmask&CatFragmentSubcategories != 0 {
		setClauses = append(setClauses, "subcategories = ?")
		args = append(args, fragment.Subcategories)
	}
	if len(setClauses) == 0 {
		return nil
	}

	// The UPDATE below matches nothing for a category this machine does not
	// have, and used to report success anyway, recording a relay row for an
	// edit that landed nowhere. Like the note side, that is a refusal the
	// sender cannot fix by resending the same update (a full snapshot,
	// operation 9, creates the category instead). Checked by lookup rather
	// than RowsAffected, which an engine may report as rows changed rather
	// than rows matched.
	existing, err := GetCategoryByGUID(categoryGUID)
	if err != nil {
		return serr.Wrap(err, "failed to get existing category for sync update")
	} else if existing == nil {
		return permanentApplyErr(serr.New("category not found for sync update: " + categoryGUID))
	}

	setClauses = append(setClauses, "updated_at = CURRENT_TIMESTAMP")

	query := "UPDATE categories SET " + joinStrings(setClauses, ", ") + " WHERE guid = ?"
	args = append(args, categoryGUID)

	// The update and its relay row commit together (N-066).
	return pubDB.Tx(func(tx *dbEngine) error {
		if _, err := tx.Exec(query, args...); err != nil {
			return serr.Wrap(err, "failed to update category from sync")
		}
		fragmentID, err := insertCategoryFragment(tx, fragment)
		if err != nil {
			return serr.Wrap(err, "failed to record sync category update fragment", "category_guid", categoryGUID)
		}
		if err := insertCategoryChange(tx, relayChangeGUID(originChangeGUID), categoryGUID, OperationSync,
			sql.NullInt64{Int64: fragmentID, Valid: true}, existing.CreatedBy.String); err != nil {
			return serr.Wrap(err, "failed to record sync category update change", "category_guid", categoryGUID)
		}
		return nil
	})
}

// ApplySyncCategoryDelete deletes a category from sync (public database).
func ApplySyncCategoryDelete(categoryGUID, originChangeGUID string) error {
	// Read before deleting, so the relay can name the owner. A failed read
	// only costs the relay its owner; the delete itself still proceeds.
	owner := ""
	if existing, err := GetCategoryByGUID(categoryGUID); err != nil {
		logger.LogErr(err, "failed to read category owner before a sync delete", "category_guid", categoryGUID)
	} else if existing != nil {
		owner = existing.CreatedBy.String
	}

	// The delete and its relay row commit together (N-066).
	return pubDB.Tx(func(tx *dbEngine) error {
		if _, err := tx.Exec(`DELETE FROM categories WHERE guid = ?`, categoryGUID); err != nil {
			return serr.Wrap(err, "failed to delete synced category")
		}
		if err := insertCategoryChange(tx, relayChangeGUID(originChangeGUID), categoryGUID, OperationDelete,
			sql.NullInt64{}, owner); err != nil {
			return serr.Wrap(err, "failed to record sync category delete change", "category_guid", categoryGUID)
		}
		return nil
	})
}

// applyIncomingFiling lands an incoming fragment's category mappings, when it
// carries them. It runs inside ApplySyncNoteCreate/Update, between the note
// write and the relay record, in the same transaction (tx), because the relay
// snapshots the filing from disk; the ordering is the whole point:
//
//	note row ──► links (here) ──► relay row snapshots links ──► peers pull
//
// A failure is logged, not returned: the note's fields are what the change
// is mostly about, and the relay's snapshot then says what this machine
// really holds. (A failed statement does fail the transaction, though, since
// bytdb refuses to commit after one; a mapping that cannot be parsed or a
// category not here yet does not.)
func applyIncomingFiling(tx *dbEngine, noteID int64, fragment NoteFragment) {
	if fragment.Bitmask&FragmentCategories == 0 || !fragment.Categories.Valid {
		return
	}
	if err := applySyncNoteCategoryMappingOn(tx, noteID, fragment.Categories.String); err != nil {
		logger.LogErr(err, "failed to apply synced category mappings", "note_id", noteID)
	}
}

// ApplySyncNoteCategoryMapping replaces a note's entire category set from a
// sync snapshot (category GUIDs resolved to local ids). The link rows live
// in the note's database, and are replaced in one transaction.
func ApplySyncNoteCategoryMapping(noteGUID string, mappingsJSON string) error {
	note, err := GetNoteByGUID(noteGUID)
	if err != nil {
		return serr.Wrap(err, "failed to resolve note GUID for category mapping sync")
	}
	if note == nil {
		return serr.New("note not found for category mapping sync: " + noteGUID)
	}
	return noteEngine(note.IsPrivate).Tx(func(tx *dbEngine) error {
		return applySyncNoteCategoryMappingOn(tx, note.ID, mappingsJSON)
	})
}

// applySyncNoteCategoryMappingOn replaces the note's links through en (its
// database's open transaction).
func applySyncNoteCategoryMappingOn(en *dbEngine, noteID int64, mappingsJSON string) error {
	var mappings []NoteCategoryMappingSnapshot
	if err := json.Unmarshal([]byte(mappingsJSON), &mappings); err != nil {
		return serr.Wrap(err, "failed to parse category mapping snapshot")
	}

	// Replace all existing links for this note in its database.
	if _, err := en.Exec(`DELETE FROM note_categories WHERE note_id = ?`, noteID); err != nil {
		return serr.Wrap(err, "failed to clear existing note-category mappings")
	}

	insertQuery := `INSERT INTO note_categories (note_id, category_id, subcategories, created_at)
		VALUES (?, ?, ?, CURRENT_TIMESTAMP)`

	for _, mapping := range mappings {
		cat, err := GetCategoryByGUID(mapping.CategoryGUID)
		if err != nil || cat == nil {
			// Category not present locally yet — a later sync pass resolves it.
			logger.LogErr(serr.New("category not found locally during mapping sync"),
				"skipping mapping", "category_guid", mapping.CategoryGUID)
			continue
		}

		var subcatsJSON sql.NullString
		if len(mapping.SelectedSubcategories) > 0 {
			jsonBytes, err := json.Marshal(mapping.SelectedSubcategories)
			if err == nil {
				subcatsJSON = sql.NullString{String: string(jsonBytes), Valid: true}
			}
		}

		if _, err := en.Exec(insertQuery, noteID, cat.ID, subcatsJSON); err != nil {
			return serr.Wrap(err, "failed to insert synced note-category mapping",
				"note_id", strconv.FormatInt(noteID, 10), "category_guid", mapping.CategoryGUID)
		}
	}

	return nil
}

// --- Helper functions ---

// nullStringToPtr converts a sql.NullString to a *string.
func nullStringToPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	return &ns.String
}

// joinStrings joins a slice of strings with a separator.
func joinStrings(parts []string, sep string) string {
	if len(parts) == 0 {
		return ""
	}
	result := parts[0]
	for _, p := range parts[1:] {
		result += sep + p
	}
	return result
}

// getNoteByGUIDFromDisk returns the canonical note by GUID from whichever
// database holds it. Retained under its historical name for sync callers;
// with whole-database encryption there is no decrypt step, so it is simply
// a fan-out read.
func getNoteByGUIDFromDisk(guid string) (*Note, error) {
	return GetNoteByGUID(guid)
}

// relayChangeGUID returns the identity a locally recorded change should carry:
// the incoming change's, so the same edit keeps one name across every machine
// it reaches, or a fresh one when there is no incoming change to inherit from.
func relayChangeGUID(originChangeGUID string) string {
	if originChangeGUID != "" {
		return originChangeGUID
	}
	return GenerateChangeGUID()
}

// noteRelayFragment snapshots the fields a bitmask names from a note as it now
// stands, for the change row an apply records on the way through. Body is
// literal text with BodyIsDiff false — see the note at its call site.
//
// en is the transaction the relay is recorded in, so the categories bit reads
// the filing that transaction just wrote.
func noteRelayFragment(en *dbEngine, note *Note, bitmask int16) NoteFragment {
	fragment := NoteFragment{Bitmask: bitmask}
	if bitmask&FragmentTitle != 0 {
		fragment.Title = sql.NullString{String: note.Title, Valid: true}
	}
	if bitmask&FragmentDescription != 0 {
		fragment.Description = note.Description
	}
	if bitmask&FragmentBody != 0 {
		fragment.Body = note.Body
		fragment.BodyIsDiff = false
	}
	if bitmask&FragmentTags != 0 {
		fragment.Tags = note.Tags
	}
	if bitmask&FragmentIsPrivate != 0 {
		fragment.IsPrivate = sql.NullBool{Bool: note.IsPrivate, Valid: true}
	}
	if bitmask&FragmentCategories != 0 {
		fragment.Categories = note.categoriesSnapshotForRelay(en)
	}
	if bitmask&FragmentIsFlagged != 0 {
		fragment.IsFlagged = sql.NullBool{Bool: note.IsFlagged, Valid: true}
	}
	return fragment
}

// categoriesSnapshotForRelay re-reads the note's category links so a relayed
// fragment that claims the categories bit carries the current filing rather
// than the sender's view of it. A failure leaves the field absent, which the
// receiver reads as "this change says nothing about categories" — the safe
// reading, since the alternative is unfiling the note.
//
// en is the note's database or its open transaction (see
// noteCategoryMappingsJSONOn).
func (n *Note) categoriesSnapshotForRelay(en *dbEngine) sql.NullString {
	mappingsJSON, err := noteCategoryMappingsJSONOn(en, n.ID)
	if err != nil {
		logger.LogErr(err, "failed to snapshot categories for relayed change", "note_guid", n.GUID)
		return sql.NullString{}
	}
	return sql.NullString{String: mappingsJSON, Valid: true}
}
