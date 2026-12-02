package models

import (
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/rohanthewiz/serr"
)

// Note represents a note in the system. The model supports soft deletes
// (DeletedAt), sync tracking (SyncedAt / AuthoredAt), and an audit trail
// (CreatedBy / UpdatedBy).
//
// Storage split: a note lives in exactly one of the two databases,
// selected by IsPrivate — private notes in the encrypted database,
// non-private notes in the public one (see store.go / db.go). Note ids
// are globally unique across the two databases (the private database
// offsets its id sequence), so a note is addressable by id regardless of
// which database holds it.
//
// EncryptionIV is retained on the struct for API/transport compatibility
// but is no longer persisted: bytdb encrypts the whole private database at
// rest, replacing the previous per-note AES field. It is always empty.
type Note struct {
	ID           int64          `json:"id"`            // Primary key
	GUID         string         `json:"guid"`          // Unique identifier for external references/sync
	Title        string         `json:"title"`         // Note title, required
	Description  sql.NullString `json:"description"`   // Optional short description
	Body         sql.NullString `json:"body"`          // Main content of the note
	Tags         sql.NullString `json:"tags"`          // Comma-separated tags for categorization
	IsPrivate    bool           `json:"is_private"`    // Visibility flag; also selects which database holds the note
	IsFlagged    bool           `json:"is_flagged"`    // Flag for follow-up, defaults to false
	EncryptionIV sql.NullString `json:"encryption_iv"` // Deprecated: no longer persisted (whole-DB encryption)
	CreatedBy    sql.NullString `json:"created_by"`    // User who created the note
	UpdatedBy    sql.NullString `json:"updated_by"`    // User who last updated the note
	CreatedAt    time.Time      `json:"created_at"`    // Timestamp of creation
	UpdatedAt    time.Time      `json:"updated_at"`    // Timestamp of last update
	AuthoredAt   sql.NullTime   `json:"authored_at"`   // Last human authoring timestamp (for peer-to-peer sync)
	SyncedAt     sql.NullTime   `json:"synced_at"`     // Last sync timestamp for distributed scenarios
	DeletedAt    sql.NullTime   `json:"deleted_at"`    // Soft delete timestamp, null if not deleted

	// Version is the optimistic-concurrency counter, bumped by every write
	// that changes the note. An editor carries the version it loaded back into
	// its update (NoteInput.ExpectedVersion) so a write built on a stale read
	// is rejected rather than applied. See UpdateNote / ErrStaleWrite.
	Version int64 `json:"version"`
}

// noteCols is the canonical notes column list (encryption_iv dropped),
// shared by every notes SELECT so the projection and scanNoteRow stay in
// lockstep.
const noteCols = `id, guid, title, description, body, tags, is_private, is_flagged,
	created_by, updated_by, created_at, updated_at, authored_at, synced_at, deleted_at, version`

// scanner is satisfied by both *shimRow and *shimRows.
type scanner interface {
	Scan(dest ...any) error
}

// scanNoteRow reads one notes row (projected as noteCols) into n.
func scanNoteRow(s scanner, n *Note) error {
	return s.Scan(
		&n.ID, &n.GUID, &n.Title, &n.Description, &n.Body, &n.Tags,
		&n.IsPrivate, &n.IsFlagged, &n.CreatedBy, &n.UpdatedBy,
		&n.CreatedAt, &n.UpdatedAt, &n.AuthoredAt, &n.SyncedAt, &n.DeletedAt,
		&n.Version,
	)
}

// NoteInput represents the data required to create or update a note.
type NoteInput struct {
	GUID         string  `json:"guid"`
	Title        string  `json:"title"`
	Description  *string `json:"description,omitempty"`
	Body         *string `json:"body,omitempty"`
	Tags         *string `json:"tags,omitempty"`
	IsPrivate    bool    `json:"is_private"`
	IsFlagged    bool    `json:"is_flagged"`
	EncryptionIV *string `json:"encryption_iv,omitempty"` // Deprecated: ignored (whole-DB encryption)
	CreatedBy    *string `json:"created_by,omitempty"`
	UpdatedBy    *string `json:"updated_by,omitempty"`

	// ExpectedVersion is the note version the editor loaded. When non-zero,
	// UpdateNote refuses the write if the stored version has moved on —
	// somebody else saved in the meantime — and returns ErrStaleWrite.
	//
	// Zero means "do not check", and that is the default on purpose. Three
	// classes of writer legitimately have no version to name: the Markdown
	// importer and other bulk paths, sync apply (which resolves conflicts by
	// its own rules, not by refusing them), and any older client that predates
	// this field. Making the guard opt-in keeps those working unchanged while
	// every interactive editor — the TUI form, the web form — opts in.
	ExpectedVersion int64 `json:"expected_version,omitempty"`
}

// NoteOutput provides a JSON-friendly representation of a Note.
type NoteOutput struct {
	ID           int64   `json:"id"`
	GUID         string  `json:"guid"`
	Title        string  `json:"title"`
	Description  *string `json:"description,omitempty"`
	Body         *string `json:"body,omitempty"`
	Tags         *string `json:"tags,omitempty"`
	IsPrivate    bool    `json:"is_private"`
	IsFlagged    bool    `json:"is_flagged"`
	EncryptionIV *string `json:"encryption_iv,omitempty"`
	CreatedBy    *string `json:"created_by,omitempty"`
	UpdatedBy    *string `json:"updated_by,omitempty"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
	AuthoredAt   *string `json:"authored_at,omitempty"`
	SyncedAt     *string `json:"synced_at,omitempty"`
	DeletedAt    *string `json:"deleted_at,omitempty"`
	Version      int64   `json:"version"`
}

// ToOutput converts a Note to NoteOutput for JSON serialization.
func (n *Note) ToOutput() NoteOutput {
	out := NoteOutput{
		ID:        n.ID,
		GUID:      n.GUID,
		Title:     n.Title,
		IsPrivate: n.IsPrivate,
		IsFlagged: n.IsFlagged,
		CreatedAt: n.CreatedAt.Format(time.RFC3339),
		UpdatedAt: n.UpdatedAt.Format(time.RFC3339),
		Version:   n.Version,
	}

	if n.Description.Valid {
		out.Description = &n.Description.String
	}
	if n.Body.Valid {
		out.Body = &n.Body.String
	}
	if n.Tags.Valid {
		out.Tags = &n.Tags.String
	}
	if n.EncryptionIV.Valid {
		out.EncryptionIV = &n.EncryptionIV.String
	}
	if n.CreatedBy.Valid {
		out.CreatedBy = &n.CreatedBy.String
	}
	if n.UpdatedBy.Valid {
		out.UpdatedBy = &n.UpdatedBy.String
	}
	if n.AuthoredAt.Valid {
		s := n.AuthoredAt.Time.Format(time.RFC3339)
		out.AuthoredAt = &s
	}
	if n.SyncedAt.Valid {
		s := n.SyncedAt.Time.Format(time.RFC3339)
		out.SyncedAt = &s
	}
	if n.DeletedAt.Valid {
		s := n.DeletedAt.Time.Format(time.RFC3339)
		out.DeletedAt = &s
	}

	return out
}

// CreateNote inserts a new note into the database selected by its
// privacy: private notes go to the encrypted database, others to the
// public one. The id is drawn from that database's notes_id_seq (offset
// in the private database so ids are globally unique). No app-level
// encryption is applied — the private database is encrypted at rest as a
// whole.
func CreateNote(input NoteInput, userGUID string) (*Note, error) {
	en := noteEngine(input.IsPrivate)

	createdBy := sql.NullString{String: userGUID, Valid: userGUID != ""}
	updatedBy := sql.NullString{String: userGUID, Valid: userGUID != ""}

	// id is drawn via nextval() in the INSERT — bytdb rejects DEFAULT
	// nextval(...). authored_at/created_at/updated_at take their column
	// defaults (CURRENT_TIMESTAMP).
	// version starts at 1 explicitly rather than leaning on the column
	// DEFAULT, so a note's counter is set by the same statement that creates
	// it and does not depend on which schema generation the database was
	// built under.
	query := `
		INSERT INTO notes (id, guid, title, description, body, tags, is_private, is_flagged, created_by, updated_by, version)
		VALUES (nextval('notes_id_seq'), ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		RETURNING ` + noteCols

	// The note and its change record commit together (N-066). They were
	// separate statements with the second one's failure only logged, so a
	// crash or error between them left a note that never synced. Now a
	// failure to record the change fails the create, and nothing is saved.
	// The change-tracking rows live in the same database as the note, so
	// private-note history stays in the encrypted database.
	note := &Note{}
	err := en.Tx(func(tx *dbEngine) error {
		if err := scanNoteRow(tx.QueryRow(query,
			input.GUID,
			input.Title,
			toNullString(input.Description),
			toNullString(input.Body),
			toNullString(input.Tags),
			input.IsPrivate,
			input.IsFlagged,
			createdBy,
			updatedBy,
		), note); err != nil {
			return err
		}
		// The flag is claimed always, not only when set: a create is the
		// whole note, and "not flagged" is part of it (N-084).
		fragment := createFragmentFromInput(input,
			FragmentTitle|FragmentDescription|FragmentBody|FragmentTags|FragmentIsPrivate|FragmentIsFlagged)
		fragmentID, err := insertNoteFragment(tx, fragment)
		if err != nil {
			return serr.Wrap(err, "failed to record note fragment", "note_guid", input.GUID)
		}
		if err := insertNoteChange(tx, GenerateChangeGUID(), input.GUID, OperationCreate,
			sql.NullInt64{Int64: fragmentID, Valid: true}, userGUID); err != nil {
			return serr.Wrap(err, "failed to record note change", "note_guid", input.GUID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return note, nil
}

// CreateNoteWithTimestamps inserts a note preserving caller-supplied
// timestamps (bulk-import path). Skips sync change recording (an import is
// a snapshot replay, not a fresh authoring event).
func CreateNoteWithTimestamps(input NoteInput, userGUID string,
	createdAt, updatedAt, authoredAt time.Time) (*Note, error) {
	en := noteEngine(input.IsPrivate)

	createdBy := sql.NullString{String: userGUID, Valid: userGUID != ""}
	updatedBy := sql.NullString{String: userGUID, Valid: userGUID != ""}

	query := `
		INSERT INTO notes (id, guid, title, description, body, tags, is_private, is_flagged,
		                   created_by, updated_by, created_at, updated_at, authored_at, version)
		VALUES (nextval('notes_id_seq'), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		RETURNING ` + noteCols

	note := &Note{}
	err := scanNoteRow(en.QueryRow(query,
		input.GUID,
		input.Title,
		toNullString(input.Description),
		toNullString(input.Body),
		toNullString(input.Tags),
		input.IsPrivate,
		input.IsFlagged,
		createdBy,
		updatedBy,
		createdAt,
		updatedAt,
		authoredAt,
	), note)
	if err != nil {
		return nil, err
	}
	return note, nil
}

// GetNoteByID retrieves a single note by primary key, owned by userGUID.
// The read fans out to both databases concurrently (divide and conquer);
// since ids are globally unique, at most one database holds the row.
// Returns nil, nil if the note doesn't exist or isn't owned by the user.
func GetNoteByID(id int64, userGUID string) (*Note, error) {
	query := `SELECT ` + noteCols + `
		FROM notes
		WHERE id = ? AND created_by = ? AND deleted_at IS NULL`

	note, err := firstFromBothNotes(func(en *dbEngine) (*Note, error) {
		n := &Note{}
		if e := scanNoteRow(en.QueryRow(query, id, userGUID), n); e != nil {
			return nil, e // sql.ErrNoRows when this engine lacks the row
		}
		return n, nil
	})
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return note, err
}

// GetNoteByGUID retrieves a single note by GUID from whichever database
// holds it (fan-out). Used by external references and sync.
func GetNoteByGUID(guid string) (*Note, error) {
	query := `SELECT ` + noteCols + `
		FROM notes
		WHERE guid = ? AND deleted_at IS NULL`

	note, err := firstFromBothNotes(func(en *dbEngine) (*Note, error) {
		n := &Note{}
		if e := scanNoteRow(en.QueryRow(query, guid), n); e != nil {
			return nil, e
		}
		return n, nil
	})
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return note, err
}

// ListNotes retrieves all non-deleted notes owned by a user, newest
// first, with pagination. Because a user's notes are spread across both
// databases, the two are queried concurrently, merged, globally sorted by
// created_at descending, and only then sliced to the requested page —
// pushing LIMIT to each engine independently could not produce a correct
// global page. limit=0 returns everything.
func ListNotes(userGUID string, limit, offset int) ([]Note, error) {
	query := `SELECT ` + noteCols + `
		FROM notes
		WHERE created_by = ? AND deleted_at IS NULL`

	notes, err := queryBothNotes(func(en *dbEngine) ([]Note, error) {
		return queryNotes(en, query, userGUID)
	})
	if err != nil {
		return nil, err
	}

	sort.SliceStable(notes, func(i, j int) bool {
		return notes[i].CreatedAt.After(notes[j].CreatedAt)
	})

	return paginate(notes, limit, offset), nil
}

// queryNotes runs a notes SELECT on one engine and collects the rows.
func queryNotes(en *dbEngine, query string, args ...any) ([]Note, error) {
	rows, err := en.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var notes []Note
	for rows.Next() {
		var note Note
		if err := scanNoteRow(rows, &note); err != nil {
			return nil, err
		}
		notes = append(notes, note)
	}
	return notes, rows.Err()
}

// paginate applies an in-memory limit/offset to an already-sorted slice.
func paginate(notes []Note, limit, offset int) []Note {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(notes) {
		return nil
	}
	notes = notes[offset:]
	if limit > 0 && limit < len(notes) {
		notes = notes[:limit]
	}
	return notes
}

// ErrStaleWrite reports that an update was built on a note that has since
// changed: the caller named an ExpectedVersion and the stored version had
// already moved past it.
//
// It is a distinct error rather than a nil return because the two mean
// opposite things to a UI. A nil note is "there is nothing here to edit" and
// ends in a message. A stale write is "your text is still good, but so is
// somebody else's" — the one case where the right answer is to keep the
// user's work on screen and let them choose. Callers reach the loser's copy
// through StaleWriteError.Current.
var ErrStaleWrite = serr.New("note changed since it was loaded")

// StaleWriteError carries the note as it now stands, so a caller that lost a
// race can show what it lost to without a second round trip. Errors.Is
// against ErrStaleWrite identifies it; the API layer turns it into a 409.
type StaleWriteError struct {
	// Current is the stored note at the moment the write was refused.
	Current *Note
	// ExpectedVersion is the version the writer thought it was updating.
	ExpectedVersion int64
}

func (e *StaleWriteError) Error() string {
	var have int64
	if e.Current != nil {
		have = e.Current.Version
	}
	return "note changed since it was loaded (expected version " +
		strconv.FormatInt(e.ExpectedVersion, 10) + ", stored version " +
		strconv.FormatInt(have, 10) + ")"
}

// Unwrap makes errors.Is(err, ErrStaleWrite) true for this type, so callers
// can test the class without type-asserting when they do not need the note.
func (e *StaleWriteError) Unwrap() error { return ErrStaleWrite }

// UpdateNote modifies an existing note owned by userGUID. When the note's
// privacy flips it must move between the two databases (the note keeps its
// id); otherwise it is updated in place. Returns the updated note, or nil
// if not found.
//
// Concurrency: when input.ExpectedVersion is non-zero the write is guarded —
// it applies only if the stored version still matches, and otherwise returns
// a *StaleWriteError without touching the row. This is the layer that makes a
// lost update impossible rather than merely unlikely: the note lock (lock.go)
// keeps two editors from starting on the same note, but a lock can expire, be
// stolen, or never be taken by a client that does not speak the protocol, and
// none of those may be allowed to end in one person's text vanishing.
//
//	lock (lock.go) ── keeps the second editor from starting  ── advisory-ish, TTL'd
//	version guard  ── keeps the second WRITE from landing    ── absolute
func UpdateNote(id int64, input NoteInput, userGUID string) (*Note, error) {
	existing, err := GetNoteByID(id, userGUID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, nil // Not found or not owned by user
	}

	// The version check happens here, before any write, and is repeated inside
	// the in-place UPDATE's WHERE clause. Checking twice is not redundant: this
	// one produces the good error (it still has `existing` to hand back), and
	// the one in the WHERE closes the window between this read and that write.
	if input.ExpectedVersion != 0 && existing.Version != input.ExpectedVersion {
		return nil, &StaleWriteError{Current: existing, ExpectedVersion: input.ExpectedVersion}
	}

	srcEngine := noteEngine(existing.IsPrivate)
	dstEngine := noteEngine(input.IsPrivate)
	updatedBy := sql.NullString{String: userGUID, Valid: userGUID != ""}

	// Compute the sync change first (uses the pre-update state), then apply
	// the write. The change-tracking rows land in the destination engine so
	// history follows the note across a privacy move.
	bitmask := computeChangeBitmask(existing, input)

	if srcEngine == dstEngine {
		// version = version + 1 on every in-place update, and the guard rides in
		// the WHERE clause. Building the version predicate into the statement
		// rather than trusting the check above is what makes this atomic: bytdb
		// serializes writers per engine, so a concurrent update either lands
		// before this one (and this WHERE finds nothing) or after (and its own
		// WHERE finds nothing). There is no interleaving in which both apply.
		versionPred := ""
		args := []any{
			input.Title,
			toNullString(input.Description),
			toNullString(input.Body),
			toNullString(input.Tags),
			input.IsPrivate,
			input.IsFlagged,
			updatedBy,
			id,
			userGUID,
		}
		if input.ExpectedVersion != 0 {
			versionPred = " AND version = ?"
			args = append(args, input.ExpectedVersion)
		}

		updateQuery := `
			UPDATE notes
			SET title = ?, description = ?, body = ?, tags = ?, is_private = ?, is_flagged = ?,
			    updated_by = ?, updated_at = CURRENT_TIMESTAMP, authored_at = CURRENT_TIMESTAMP,
			    version = version + 1
			WHERE id = ? AND created_by = ? AND deleted_at IS NULL` + versionPred

		// The UPDATE and its change record commit together (N-066).
		var updated int64
		err := dstEngine.Tx(func(tx *dbEngine) error {
			result, err := tx.Exec(updateQuery, args...)
			if err != nil {
				return err
			}
			if updated, _ = result.RowsAffected(); updated == 0 {
				return nil // nothing written; the caller reports why below
			}
			return recordNoteUpdateChange(tx, existing, input, bitmask, userGUID)
		})
		if err != nil {
			return nil, err
		}
		if updated == 0 {
			// Zero rows with a guard in play means the race was lost in the
			// window between the read above and this write — rare, but the whole
			// reason the predicate is here. Re-read to report what won; if the
			// note is simply gone, fall back to the not-found answer.
			if input.ExpectedVersion != 0 {
				current, rerr := GetNoteByID(id, userGUID)
				if rerr == nil && current != nil {
					return nil, &StaleWriteError{Current: current, ExpectedVersion: input.ExpectedVersion}
				}
			}
			return nil, nil
		}
	} else {
		// Privacy flip: move the note (and its category links) to the other
		// database, preserving id/guid/created_at, then delete the original.
		// The change record goes into the destination's transaction, so the
		// copy that lands there carries its history entry with it.
		record := func(tx *dbEngine) error {
			return recordNoteUpdateChange(tx, existing, input, bitmask, userGUID)
		}
		if err := moveNoteBetweenEngines(srcEngine, dstEngine, existing, input, updatedBy, record); err != nil {
			return nil, serr.Wrap(err, "failed to move note between databases on privacy change")
		}
	}

	return GetNoteByID(id, userGUID)
}

// recordNoteUpdateChange records an update's delta fragment and change row in
// tx, the note's (destination) database. A zero bitmask records nothing.
func recordNoteUpdateChange(tx *dbEngine, existing *Note, input NoteInput, bitmask int16, userGUID string) error {
	if bitmask == 0 {
		return nil
	}
	fragment := createDeltaFragment(existing, input, bitmask)
	fragmentID, err := insertNoteFragment(tx, fragment)
	if err != nil {
		return serr.Wrap(err, "failed to record update fragment", "note_id", strconv.FormatInt(existing.ID, 10))
	}
	if err := insertNoteChange(tx, GenerateChangeGUID(), existing.GUID, OperationUpdate,
		sql.NullInt64{Int64: fragmentID, Valid: true}, userGUID); err != nil {
		return serr.Wrap(err, "failed to record update change", "note_id", strconv.FormatInt(existing.ID, 10))
	}
	return nil
}

// moveNoteBetweenEngines relocates a note from src to dst when its privacy
// changes. The id, guid, created_by, and created_at are preserved so
// external references and ordering survive the move; updated_at/authored_at
// advance to now, and is_private takes the new value. note_categories rows
// follow the note. record, when non-nil, writes the move's change rows into
// dst's transaction.
//
// The two databases cannot share a transaction, so the move is two, in an
// order that makes a crash between them recoverable:
//
//	dst tx: insert note (version+1), copy links, change rows ── commit
//	src tx: delete links, delete note                        ── commit
//
// After the first commit the note exists in both databases, and the dst
// copy has the higher version. repairNotesInBothDatabases, run at open,
// finishes such a move by keeping the higher version. Deleting from src
// first would instead risk a crash that leaves the note in neither.
func moveNoteBetweenEngines(src, dst *dbEngine, existing *Note, input NoteInput, updatedBy sql.NullString,
	record func(tx *dbEngine) error) error {
	now := time.Now().UTC()

	// The version follows the note across the move and advances by one, exactly
	// as an in-place update would. A privacy flip is an edit like any other, and
	// an editor holding the pre-flip version must not be able to save over it
	// just because the row changed which file it lives in.
	insertQuery := `
		INSERT INTO notes (id, guid, title, description, body, tags, is_private, is_flagged,
		                   created_by, updated_by, created_at, updated_at, authored_at, synced_at, deleted_at, version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

	err := dst.Tx(func(tx *dbEngine) error {
		if _, err := tx.Exec(insertQuery,
			existing.ID,
			existing.GUID,
			input.Title,
			toNullString(input.Description),
			toNullString(input.Body),
			toNullString(input.Tags),
			input.IsPrivate,
			input.IsFlagged,
			existing.CreatedBy,
			updatedBy,
			existing.CreatedAt,
			now,
			now,
			existing.SyncedAt,
			existing.DeletedAt,
			existing.Version+1,
		); err != nil {
			return serr.Wrap(err, "failed to insert note into destination database")
		}
		// Links are copied inside the transaction now: a failure here fails
		// the move rather than (as before) leaving the note unfiled in its
		// new database with a log line.
		if err := copyNoteCategories(src, tx, existing.ID); err != nil {
			return serr.Wrap(err, "failed to copy note category links")
		}
		if record != nil {
			return record(tx)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return removeNoteFromEngine(src, existing.ID)
}

// removeNoteFromEngine deletes a note row and its category links from one
// database, in one transaction: the second half of a privacy move, and what
// repairNotesInBothDatabases runs on the stale copy.
func removeNoteFromEngine(en *dbEngine, noteID int64) error {
	return en.Tx(func(tx *dbEngine) error {
		if _, err := tx.Exec(`DELETE FROM note_categories WHERE note_id = ?`, noteID); err != nil {
			return serr.Wrap(err, "failed to delete note category links from the source database")
		}
		if _, err := tx.Exec(`DELETE FROM notes WHERE id = ?`, noteID); err != nil {
			return serr.Wrap(err, "failed to delete note from source database after move")
		}
		return nil
	})
}

// copyNoteCategories copies a note's note_categories rows from src to dst
// (normally dst's open transaction). The source rows are removed afterwards
// by removeNoteFromEngine, once the destination has committed. Used by the
// privacy-flip move.
func copyNoteCategories(src, dst *dbEngine, noteID int64) error {
	rows, err := src.Query(`SELECT note_id, category_id, subcategories, created_at FROM note_categories WHERE note_id = ?`, noteID)
	if err != nil {
		return err
	}
	defer rows.Close()

	type link struct {
		noteID        int64
		categoryID    int64
		subcategories sql.NullString
		createdAt     time.Time
	}
	var links []link
	for rows.Next() {
		var l link
		if err := rows.Scan(&l.noteID, &l.categoryID, &l.subcategories, &l.createdAt); err != nil {
			return err
		}
		links = append(links, l)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, l := range links {
		if _, err := dst.Exec(
			`INSERT INTO note_categories (note_id, category_id, subcategories, created_at) VALUES (?, ?, ?, ?)`,
			l.noteID, l.categoryID, l.subcategories, l.createdAt,
		); err != nil {
			return err
		}
	}
	return nil
}

// DeleteNote soft-deletes a note (sets deleted_at) in whichever database
// holds it, verifying ownership. Returns true if a note was deleted.
func DeleteNote(id int64, userGUID string) (bool, error) {
	// Locate the note (and its engine) by ownership.
	existing, err := GetNoteByID(id, userGUID)
	if err != nil {
		return false, err
	}
	if existing == nil {
		return false, nil
	}
	en := noteEngine(existing.IsPrivate)

	// The version advances on delete too. A soft delete is a change to the note
	// like any other, and an editor that has the note open must not be able to
	// resurrect it by saving a version that predates the deletion.
	// The delete and its change record commit together (N-066).
	deleted := false
	err = en.Tx(func(tx *dbEngine) error {
		result, err := tx.Exec(`
			UPDATE notes SET deleted_at = CURRENT_TIMESTAMP, version = version + 1
			WHERE id = ? AND created_by = ? AND deleted_at IS NULL`, id, userGUID)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return nil
		}
		deleted = true
		// Delete has no fragment.
		if err := insertNoteChange(tx, GenerateChangeGUID(), existing.GUID, OperationDelete, sql.NullInt64{}, userGUID); err != nil {
			return serr.Wrap(err, "failed to record delete change", "note_id", strconv.FormatInt(id, 10))
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return deleted, nil
}

// HardDeleteNote permanently removes a note. Since a note lives in only
// one database, the DELETE is issued to both — the database without the
// row simply affects zero rows. Primarily for tests and admin cleanup.
func HardDeleteNote(id int64) (bool, error) {
	var affected int64
	for _, en := range []*dbEngine{pubDB, privDB} {
		result, err := en.Exec(`DELETE FROM notes WHERE id = ?`, id)
		if err != nil {
			return affected > 0, err
		}
		if n, _ := result.RowsAffected(); n > 0 {
			affected += n
		}
	}
	return affected > 0, nil
}

// SearchNotesByTitle finds non-deleted notes owned by a user whose title
// contains query (case-insensitive), across both databases, most recently
// updated first, capped at limit. Used by the note-linking autocomplete.
func SearchNotesByTitle(query string, userGUID string, limit int) ([]Note, error) {
	if limit <= 0 {
		limit = 20
	}

	sqlQuery := `SELECT ` + noteCols + `
		FROM notes
		WHERE created_by = ? AND deleted_at IS NULL
		  AND LOWER(title) LIKE '%' || LOWER(?) || '%'
		ORDER BY updated_at DESC`

	notes, err := queryBothNotes(func(en *dbEngine) ([]Note, error) {
		return queryNotes(en, sqlQuery, userGUID, query)
	})
	if err != nil {
		return nil, err
	}

	sort.SliceStable(notes, func(i, j int) bool {
		return notes[i].UpdatedAt.After(notes[j].UpdatedAt)
	})
	return paginate(notes, limit, 0), nil
}

// ToggleNoteFlag flips is_flagged on a note in whichever database holds
// it. Returns the updated note or nil if not found.
//
// The toggle is recorded as a sync change claiming only FragmentIsFlagged
// (N-084), so the other devices see it. It moves neither updated_at nor
// authored_at: a flag is not an edit to the note's text, and authored_at is
// the last-writer-wins key a toggle must not win a content conflict with
// (see FragmentIsFlagged).
func ToggleNoteFlag(id int64, userGUID string) (*Note, error) {
	// The new value is written explicitly rather than as NOT is_flagged, so
	// the row and the change recorded beside it cannot disagree. That makes
	// it a read-then-write, guarded by the version read with the note: if
	// another write lands between the two, the UPDATE finds no row and the
	// toggle starts over from a fresh read. Retrying is safe for the same
	// reason as in SetNotePrivacy: each attempt computes the flip from the
	// newest stored note. (Before N-084 the flip was computed in SQL, which
	// needed no guard because nothing else had to agree with it.)
	const attempts = 3
	for range attempts {
		existing, err := GetNoteByID(id, userGUID)
		if err != nil {
			return nil, err
		}
		if existing == nil {
			return nil, nil
		}
		en := noteEngine(existing.IsPrivate)

		// Flagging bumps the version, which means an open edit form goes stale
		// when someone flags the note underneath it. That is the correct trade
		// and not an oversight: the form carries is_flagged through its save
		// unchanged (it has no flag control of its own), so a save that
		// ignored the flag change would silently revert it. Better to stop and
		// let the editor merge.
		flagged := !existing.IsFlagged
		var updated int64
		err = en.Tx(func(tx *dbEngine) error {
			result, err := tx.Exec(`
				UPDATE notes SET is_flagged = ?, version = version + 1
				WHERE id = ? AND created_by = ? AND deleted_at IS NULL AND version = ?`,
				flagged, id, userGUID, existing.Version)
			if err != nil {
				return err
			}
			if updated, _ = result.RowsAffected(); updated == 0 {
				return nil // raced; nothing written, so nothing to record
			}
			// The change row commits with the write (N-066), in the note's own
			// database.
			fragmentID, err := insertNoteFragment(tx, NoteFragment{
				Bitmask:   FragmentIsFlagged,
				IsFlagged: sql.NullBool{Bool: flagged, Valid: true},
			})
			if err != nil {
				return serr.Wrap(err, "failed to record flag fragment", "note_guid", existing.GUID)
			}
			if err := insertNoteChange(tx, GenerateChangeGUID(), existing.GUID, OperationUpdate,
				sql.NullInt64{Int64: fragmentID, Valid: true}, userGUID); err != nil {
				return serr.Wrap(err, "failed to record flag change", "note_guid", existing.GUID)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if updated != 0 {
			return GetNoteByID(id, userGUID)
		}
	}
	return nil, serr.New("the note kept changing while its flag was being toggled; try again",
		"note_id", strconv.FormatInt(id, 10))
}

// SetNotePrivacy moves a note to the given privacy and leaves every other
// field as stored. It returns (nil, nil) when the note is not found or not
// owned by userGUID. A note already at the requested privacy is returned
// untouched: no version bump, no sync change.
//
// The web batch bar uses it. UpdateNote alone cannot do the job, because it
// rewrites every field from its input, and the web list does not hold a
// faithful copy of each note to send back (bodies may arrive msgpack-encoded,
// and a note can change after the list loaded). The complete input is built
// here, from a fresh read, instead.
//
// That read-then-write pair is guarded by the note's version. If an edit lands
// between the two, UpdateNote refuses with ErrStaleWrite. The note is then
// re-read and the move retried a few times, since the caller asked only about
// privacy and has no stale state to reconcile. Retrying is always safe: each
// attempt rebuilds its input from the newest stored note, so it never writes
// back an older body.
func SetNotePrivacy(id int64, isPrivate bool, userGUID string) (*Note, error) {
	const attempts = 3
	var lastErr error
	for range attempts {
		existing, err := GetNoteByID(id, userGUID)
		if err != nil {
			return nil, err
		}
		if existing == nil {
			return nil, nil
		}
		if existing.IsPrivate == isPrivate {
			return existing, nil
		}

		input := NoteInput{
			GUID:            existing.GUID,
			Title:           existing.Title,
			Description:     fromNullString(existing.Description),
			Body:            fromNullString(existing.Body),
			Tags:            fromNullString(existing.Tags),
			IsPrivate:       isPrivate,
			IsFlagged:       existing.IsFlagged,
			ExpectedVersion: existing.Version,
		}
		note, err := UpdateNote(id, input, userGUID)
		if err == nil {
			return note, nil
		}
		if !errors.Is(err, ErrStaleWrite) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

// fromNullString is toNullString's inverse: NULL becomes a nil pointer, so a
// note rebuilt into a NoteInput keeps "no description" distinct from "".
func fromNullString(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

// toNullString converts a *string to sql.NullString for database
// operations. A nil pointer becomes an invalid (NULL) value.
func toNullString(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{Valid: false}
	}
	return sql.NullString{String: *s, Valid: true}
}
