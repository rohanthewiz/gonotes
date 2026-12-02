package models

import (
	"database/sql"
	"sort"
	"time"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/serr"
)

// ============================================================================
// Sync issues: what a spoke does with a change that did not land
//
// A push the hub partly refused, or a pulled change the spoke could not
// apply, used to be marked delivered regardless and never looked at again.
// Each such item now gets a row in sync_issues and moves through these states
// until it lands or a person is told:
//
//	                    refused, Retry           refused, Retry, attempts < max
//	push: change ───────────────────────► retry ──────┐ (left pending; sent
//	        │                               │  ◄──────┘  again next cycle)
//	        │ refused, permanent            │ attempts reach max
//	        ▼                               ▼
//	      resend ◄──────────────────────────┘   one full snapshot of the item,
//	        │ snapshot refused                  built from what is on disk
//	        │ permanently, or Retry too often   when it is sent
//	        ▼
//	    attention ──── shown in the sync status until the item syncs
//	                   cleanly again or someone dismisses it
//
//	pull: change fails ─► transient? ─yes─► retry: the page is not
//	                          │             acknowledged, so the hub serves
//	                          │ no / max    it again next cycle
//	                          ▼
//	           local edit to the item waiting to go out?
//	             no ─► apply the hub's full snapshot of the item
//	             yes, or that fails ─► attention
//
// Why a full snapshot is the repair. Every permanent refusal comes down to
// "the receiver does not hold what this change builds on": a body diff
// against a base it lacks, an update to a note it never got. Re-sending the
// change cannot fix that; sending the item as it now stands can, because
// operation 9 applies as create-or-update by what the receiver has on disk
// (applyIncomingNoteChange), with literal field values and no diff.
//
// Why rows are per item, not per change. The hub refuses every later change
// to an item once one is refused (hold_after_refusal), and a resend
// supersedes all of them, so the item is the unit both remedies work in.
//
// Why a resend is built when it is sent, not when it is queued. A snapshot
// frozen at refusal time goes stale if the cycle stops before sending it and
// the next cycle's pull changes the item; built at send time, it carries the
// item as it is, pulled edits included, and the hub ends up holding the same
// thing the spoke does.
// ============================================================================

// Directions and states of a sync_issues row.
const (
	SyncIssuePush = "push"
	SyncIssuePull = "pull"

	SyncIssueRetry     = "retry"     // sent (or pulled) again next cycle
	SyncIssueResend    = "resend"    // push only: a full snapshot is owed to the hub
	SyncIssueAttention = "attention" // automatic remedies are exhausted
)

// maxSyncAttempts is how many times a transiently refused change (or resend,
// or transiently failing pulled change) is tried before it is treated as
// permanent. Each attempt is one sync cycle. The cap is what makes "retry the
// transient ones" safe when a deterministic failure is misfiled as transient
// (see sync_refusal.go): it costs this many cycles, never an endless loop.
const maxSyncAttempts = 3

// SyncIssue is one item whose last change in one direction did not land.
// Title and NoteID are filled in for display (withSyncIssueTitles) and are
// not stored: Title is the note's title or category's name, and NoteID the
// note's local id, the handle a UI opens it by. Both are empty when the item
// no longer exists here, and NoteID is always zero for a category.
//
// NoteID is carried as well as the GUID because the TUI's store can fetch a
// note only by id (Store.GetNoteByID; the API has no by-GUID read), and
// resolving it here costs nothing: the title lookup already loads the note.
type SyncIssue struct {
	Direction  string    `json:"direction"`
	EntityType string    `json:"entity_type"`
	EntityGUID string    `json:"entity_guid"`
	Title      string    `json:"title,omitempty"`
	NoteID     int64     `json:"note_id,omitempty"`
	State      string    `json:"state"`
	Attempts   int       `json:"attempts"`
	ChangeGUID string    `json:"change_guid,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// syncIssueKey names an item for in-memory maps: type and GUID, since the two
// GUID spaces are not formally disjoint.
func syncIssueKey(entityType, entityGUID string) string {
	return entityType + "/" + entityGUID
}

// ----------------------------------------------------------------------------
// Row access
// ----------------------------------------------------------------------------

const syncIssueCols = `direction, entity_type, entity_guid, state, attempts, change_guid, reason, created_at, updated_at`

func scanSyncIssue(row interface{ Scan(...any) error }, is *SyncIssue) error {
	var changeGUID, reason sql.NullString
	if err := row.Scan(&is.Direction, &is.EntityType, &is.EntityGUID, &is.State, &is.Attempts,
		&changeGUID, &reason, &is.CreatedAt, &is.UpdatedAt); err != nil {
		return err
	}
	is.ChangeGUID = changeGUID.String
	is.Reason = reason.String
	return nil
}

// getSyncIssue returns the row for one item in one direction, or nil.
func getSyncIssue(peerID, direction, entityType, entityGUID string) (*SyncIssue, error) {
	is := &SyncIssue{}
	err := scanSyncIssue(pubDB.QueryRow(`SELECT `+syncIssueCols+` FROM sync_issues
		WHERE peer_id = ? AND direction = ? AND entity_type = ? AND entity_guid = ?`,
		peerID, direction, entityType, entityGUID), is)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, serr.Wrap(err, "failed to read sync issue", "entity_guid", entityGUID)
	}
	return is, nil
}

// putSyncIssue writes is as the row for its item, replacing any row there.
// Read-then-write rather than an upsert because the SQL layer has none; the
// only writer is the sync cycle (one at a time, under syncMu), and a dismiss
// racing it at worst removes a row the cycle then writes back.
func putSyncIssue(peerID string, is SyncIssue) error {
	existing, err := getSyncIssue(peerID, is.Direction, is.EntityType, is.EntityGUID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if existing == nil {
		_, err = pubDB.Exec(`INSERT INTO sync_issues
			(peer_id, direction, entity_type, entity_guid, state, attempts, change_guid, reason, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			peerID, is.Direction, is.EntityType, is.EntityGUID, is.State, is.Attempts,
			is.ChangeGUID, is.Reason, now, now)
	} else {
		_, err = pubDB.Exec(`UPDATE sync_issues
			SET state = ?, attempts = ?, change_guid = ?, reason = ?, updated_at = ?
			WHERE peer_id = ? AND direction = ? AND entity_type = ? AND entity_guid = ?`,
			is.State, is.Attempts, is.ChangeGUID, is.Reason, now,
			peerID, is.Direction, is.EntityType, is.EntityGUID)
	}
	if err != nil {
		return serr.Wrap(err, "failed to record sync issue", "entity_guid", is.EntityGUID, "state", is.State)
	}
	return nil
}

// deleteSyncIssue removes an item's row in one direction: it has landed.
func deleteSyncIssue(peerID, direction, entityType, entityGUID string) error {
	if _, err := pubDB.Exec(`DELETE FROM sync_issues
		WHERE peer_id = ? AND direction = ? AND entity_type = ? AND entity_guid = ?`,
		peerID, direction, entityType, entityGUID); err != nil {
		return serr.Wrap(err, "failed to clear sync issue", "entity_guid", entityGUID)
	}
	return nil
}

// ListSyncIssues returns every row for a peer, oldest first. direction and
// state narrow it when non-empty. Titles are not filled in (see
// withSyncIssueTitles): most callers only count or iterate.
func ListSyncIssues(peerID, direction, state string) ([]SyncIssue, error) {
	q := `SELECT ` + syncIssueCols + ` FROM sync_issues WHERE peer_id = ?`
	args := []any{peerID}
	if direction != "" {
		q += ` AND direction = ?`
		args = append(args, direction)
	}
	if state != "" {
		q += ` AND state = ?`
		args = append(args, state)
	}
	q += ` ORDER BY created_at ASC`

	rows, err := pubDB.Query(q, args...)
	if err != nil {
		return nil, serr.Wrap(err, "failed to list sync issues")
	}
	defer rows.Close()

	var out []SyncIssue
	for rows.Next() {
		var is SyncIssue
		if err := scanSyncIssue(rows, &is); err != nil {
			return nil, serr.Wrap(err, "failed to scan sync issue")
		}
		out = append(out, is)
	}
	return out, rows.Err()
}

// withSyncIssueTitles fills in each issue's Title (and, for a note, NoteID)
// from what is on disk. A failed or empty lookup leaves them blank: a title
// is a courtesy for display, and an item that no longer exists here (never
// created, or deleted since) has none and cannot be opened.
func withSyncIssueTitles(issues []SyncIssue) []SyncIssue {
	for i := range issues {
		switch issues[i].EntityType {
		case "note":
			if n, err := GetNoteByGUID(issues[i].EntityGUID); err == nil && n != nil {
				issues[i].Title = n.Title
				issues[i].NoteID = n.ID
			}
		case "category":
			if c, err := GetCategoryByGUID(issues[i].EntityGUID); err == nil && c != nil {
				issues[i].Title = c.Name
			}
		}
	}
	return issues
}

// ListSyncAttention returns every item parked in the attention state for a
// peer, oldest first, with titles and note ids filled in for display. It is
// the full list behind the status's first few (SyncClientStatus.Attention):
// the status is polled every minute by every open UI, so it stays capped, and
// this is read only when someone opens the list to deal with it.
//
// An item parked in both directions appears twice, once per row, because the
// two rows say different things (what was refused going out, what failed
// coming in). Dismissing it clears both; see DismissSyncAttention.
func ListSyncAttention(peerID string) ([]SyncIssue, error) {
	issues, err := ListSyncIssues(peerID, "", SyncIssueAttention)
	if err != nil {
		return nil, err
	}
	return withSyncIssueTitles(issues), nil
}

// ParkSyncItemForTest parks an item for the installed sync client as if sync
// had given up on it. Tests only, like ResetSyncClientForTest: the packages
// that serve the attention list (web/api) test from outside models, and
// reaching this state for real takes a scripted hub refusing an item through
// every remedy, which models' own tests already cover. It does nothing when
// no sync client is installed.
func ParkSyncItemForTest(direction, entityType, entityGUID, reason string) {
	if sc := GetSyncClient(); sc != nil {
		setSyncAttention(sc.peerID, direction, entityType, entityGUID, "test-change", reason)
	}
}

// DismissSyncAttention removes rows in the attention state: every one when
// entityType and entityGUID are both empty, otherwise that item's (in either
// direction). It reports how many went. Only attention rows are touched; a
// retry or resend still in progress is not the user's to cancel this way.
func DismissSyncAttention(peerID, entityType, entityGUID string) (int, error) {
	q := `DELETE FROM sync_issues WHERE peer_id = ? AND state = ?`
	args := []any{peerID, SyncIssueAttention}
	if entityType != "" || entityGUID != "" {
		q += ` AND entity_type = ? AND entity_guid = ?`
		args = append(args, entityType, entityGUID)
	}
	res, err := pubDB.Exec(q, args...)
	if err != nil {
		return 0, serr.Wrap(err, "failed to dismiss sync issues")
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ----------------------------------------------------------------------------
// Transitions
// ----------------------------------------------------------------------------

// recordSyncRetry records one more transient failure of an item and returns
// how many in a row it has now had. A row in another state restarts the count:
// a retry run is consecutive by definition, and an item that was being resent
// or was parked and is now failing on a fresh change has a fresh problem.
func recordSyncRetry(peerID, direction, entityType, entityGUID, changeGUID, reason string) (int, error) {
	existing, err := getSyncIssue(peerID, direction, entityType, entityGUID)
	if err != nil {
		return 0, err
	}
	attempts := 1
	if existing != nil && existing.State == SyncIssueRetry {
		attempts = existing.Attempts + 1
	}
	return attempts, putSyncIssue(peerID, SyncIssue{
		Direction: direction, EntityType: entityType, EntityGUID: entityGUID,
		State: SyncIssueRetry, Attempts: attempts, ChangeGUID: changeGUID, Reason: reason,
	})
}

// setSyncAttention parks an item for a person, and logs it: this is the
// state no automatic step will move it out of.
func setSyncAttention(peerID, direction, entityType, entityGUID, changeGUID, reason string) {
	logger.LogErr(serr.New("a synced item needs attention: its change did not land and could not be repaired",
		"direction", direction, "entity_type", entityType, "entity_guid", entityGUID,
		"change_guid", changeGUID, "reason", reason))
	if err := putSyncIssue(peerID, SyncIssue{
		Direction: direction, EntityType: entityType, EntityGUID: entityGUID,
		State: SyncIssueAttention, ChangeGUID: changeGUID, Reason: reason,
	}); err != nil {
		logger.LogErr(err, "failed to record a sync item needing attention", "entity_guid", entityGUID)
	}
}

// queuePushResend records that the hub is owed a full snapshot of an item,
// then marks the item's other unsent changes delivered: the snapshot, built
// from what is on disk when it is sent, already contains them, and sending
// them first would only ask the hub to apply diffs to a base it lacks.
//
// The row is written before anything is marked. If the process dies between
// the two, the item's changes go out once more and the snapshot after them,
// which is redundant; the other order could mark them and lose the snapshot.
func queuePushResend(peerID, entityType, entityGUID, changeGUID, reason string) error {
	if err := putSyncIssue(peerID, SyncIssue{
		Direction: SyncIssuePush, EntityType: entityType, EntityGUID: entityGUID,
		State: SyncIssueResend, ChangeGUID: changeGUID, Reason: reason,
	}); err != nil {
		return err
	}
	return supersedeUnsentChanges(peerID, map[string]bool{syncIssueKey(entityType, entityGUID): true})
}

// supersedeUnsentChanges marks every unsent change to peerID for the named
// items as delivered, because a full snapshot of each is about to stand in
// for them. items is keyed by syncIssueKey.
//
// It reads the peer's whole unsent log, once for notes and once for
// categories, rather than querying per item: the unsent log is the pending
// tail, which is small, and this runs only when something was refused.
func supersedeUnsentChanges(peerID string, items map[string]bool) error {
	if len(items) == 0 {
		return nil
	}
	notes, err := GetUnsentChangesForPeer(peerID, "", 0)
	if err != nil {
		return serr.Wrap(err, "failed to load unsent note changes to supersede")
	}
	for _, c := range notes {
		if items[syncIssueKey("note", c.NoteGUID)] {
			if err := MarkChangeSyncedToPeer(c.ID, peerID); err != nil {
				logger.LogErr(err, "failed to mark a superseded note change", "change_guid", c.GUID)
			}
		}
	}
	cats, err := GetUnsentCategoryChangesForPeer(peerID, "", 0)
	if err != nil {
		return serr.Wrap(err, "failed to load unsent category changes to supersede")
	}
	for _, c := range cats {
		if items[syncIssueKey("category", c.CategoryGUID)] {
			if err := MarkCategoryChangeSyncedToPeer(c.ID, peerID); err != nil {
				logger.LogErr(err, "failed to mark a superseded category change", "change_guid", c.GUID)
			}
		}
	}
	return nil
}

// hasUnsentLocalChanges reports whether this spoke owes the hub anything for
// an item: an unsent change it made itself (operation 9 rows record changes it
// received, so they do not count), or a queued resend.
func hasUnsentLocalChanges(peerID, entityType, entityGUID string) (bool, error) {
	if is, err := getSyncIssue(peerID, SyncIssuePush, entityType, entityGUID); err != nil {
		return false, err
	} else if is != nil && is.State == SyncIssueResend {
		return true, nil
	}
	switch entityType {
	case "note":
		changes, err := GetUnsentChangesForPeer(peerID, "", 0)
		if err != nil {
			return false, serr.Wrap(err, "failed to load unsent note changes")
		}
		for _, c := range changes {
			if c.NoteGUID == entityGUID && c.Operation != OperationSync {
				return true, nil
			}
		}
	case "category":
		changes, err := GetUnsentCategoryChangesForPeer(peerID, "", 0)
		if err != nil {
			return false, serr.Wrap(err, "failed to load unsent category changes")
		}
		for _, c := range changes {
			if c.CategoryGUID == entityGUID && c.Operation != OperationSync {
				return true, nil
			}
		}
	}
	return false, nil
}

// queuedResendAsLocalChange describes a queued resend of the item a pulled
// change targets as the local side of a conflict, or returns nil when none is
// queued. The resend stands for the item as it is here, so its authoring time
// is the note's on disk (categories have none, and lose to the hub unless one
// side is a delete, as ResolveConflict already does for them), and an item no
// longer here is a delete, which is what the resend will send.
func queuedResendAsLocalChange(peerID string, remote SyncChange) (*SyncChange, error) {
	is, err := getSyncIssue(peerID, SyncIssuePush, remote.EntityType, remote.EntityGUID)
	if err != nil || is == nil || is.State != SyncIssueResend {
		return nil, err
	}
	// The GUID is what the caller compares the winner against, so it must
	// never be empty (or equal the remote's): fall back to a made-up one.
	guid := is.ChangeGUID
	if guid == "" || guid == remote.GUID {
		guid = "resend:" + remote.EntityGUID
	}
	local := &SyncChange{
		GUID: guid, EntityType: remote.EntityType, EntityGUID: remote.EntityGUID,
		Operation: OperationSync, CreatedAt: is.UpdatedAt,
	}
	switch remote.EntityType {
	case "note":
		note, err := GetNoteByGUID(remote.EntityGUID)
		if err != nil {
			return nil, err
		}
		if note == nil {
			local.Operation = OperationDelete
		} else if note.AuthoredAt.Valid {
			local.AuthoredAt = note.AuthoredAt.Time
		}
	case "category":
		cat, err := GetCategoryByGUID(remote.EntityGUID)
		if err != nil {
			return nil, err
		}
		if cat == nil {
			local.Operation = OperationDelete
		}
	}
	return local, nil
}

// ----------------------------------------------------------------------------
// Building a resend
// ----------------------------------------------------------------------------

// buildResendChange is the full snapshot that repairs an item on the hub: the
// item as it stands on disk now, under a fresh change GUID.
//
// A note or category that exists goes as operation 9 with every field, body
// as literal text. Operation 9 rather than a create, because a hub that
// already has the item ignores a create (applyIncomingNoteChange), and rather
// than an update, because a hub that lacks it cannot apply one. An item that
// no longer exists here goes as a delete, which a hub applies whether or not
// it has the item. The resend only ever says what this spoke holds.
func buildResendChange(entityType, entityGUID string) (SyncChange, error) {
	now := time.Now().UTC()
	ch := SyncChange{
		GUID:       GenerateChangeGUID(),
		EntityType: entityType,
		EntityGUID: entityGUID,
		Operation:  OperationSync,
		AuthoredAt: now,
		CreatedAt:  now,
	}

	switch entityType {
	case "note":
		note, err := GetNoteByGUID(entityGUID)
		if err != nil {
			return ch, serr.Wrap(err, "failed to read the note to resend")
		}
		if note == nil {
			ch.Operation = OperationDelete
			return ch, nil
		}
		fragment, err := noteSnapshotFragment(note, allNoteFragmentBits)
		if err != nil {
			return ch, err
		}
		ch.Fragment = noteFragmentToOutput(&fragment)
		// The hub writes this onto the note, and later conflict checks
		// compare it, so it must be the note's own authoring time.
		if note.AuthoredAt.Valid {
			ch.AuthoredAt = note.AuthoredAt.Time
		} else {
			ch.AuthoredAt = note.UpdatedAt
		}
		if note.CreatedBy.Valid {
			ch.User = note.CreatedBy.String
		}

	case "category":
		cat, err := GetCategoryByGUID(entityGUID)
		if err != nil {
			return ch, serr.Wrap(err, "failed to read the category to resend")
		}
		if cat == nil {
			ch.Operation = OperationDelete
			return ch, nil
		}
		fragment := categorySnapshotFragment(cat, allCategoryFragmentBits)
		ch.Fragment = categoryFragmentToOutput(&fragment)
		ch.AuthoredAt = cat.UpdatedAt

	default:
		return ch, serr.New("cannot resend an item of unknown type: " + entityType)
	}
	return ch, nil
}

// orderResends puts categories before notes, oldest first within each. A
// note snapshot carries its category mappings, and the hub can map a note
// only to a category it already has, the same rule the change stream follows
// (pullStreamLess).
func orderResends(issues []SyncIssue) {
	sort.SliceStable(issues, func(i, j int) bool {
		ci, cj := issues[i].EntityType == "category", issues[j].EntityType == "category"
		if ci != cj {
			return ci
		}
		return issues[i].CreatedAt.Before(issues[j].CreatedAt)
	})
}
