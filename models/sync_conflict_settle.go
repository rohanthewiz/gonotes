package models

import (
	"errors"
	"time"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/serr"
)

// ============================================================================
// Settling a resolved conflict's unsent side
//
// A pull resolves a conflict between a pulled change and this spoke's own
// unsent edits to the same item, and the same cycle then pushes those edits.
// What is pushed has to describe the item as it was resolved here, or the
// two sides part ways. This is what happened when the edits went out as they
// were recorded:
//
//	                 spoke                              hub
//	before     L unsent: "base" → "mine"          R applied: "theirs"
//	pull R     R is newer, remote wins:
//	           body = "theirs"
//	push L     ─── L: a diff "base" → "mine" ───► patched onto "theirs":
//	                                              "theirs + mine", marked
//	                                              delivered to the spoke
//	after      "theirs"                           "theirs + mine"   diverged
//
// The hub applies a push as an edit, with no last-writer-wins check of its
// own, and a change that lands there is never handed back to the machine
// that sent it, so the spoke never learns what the hub made of it. The edit
// that lost on the spoke won on the hub, and on every other spoke after it.
//
// The repair is on the spoke, the only side that knows a conflict was
// resolved. Once it is, the item's unsent changes are rewritten as one change
// that carries the item as it now stands here: literal values, no diff, for
// the fields those changes claimed (compactNoteGroup, a group of one
// included). Whatever the hub applies then lands on exactly the spoke's copy.
//
// Which fields the rewrite claims, and why that is enough. Call Lb the fields
// the unsent changes touched and Rb the fields the pulled change carries.
//
//	remote wins   R is applied whole. Lb∩Rb now hold R's values here, as on
//	              the hub; Lb\Rb hold the local edit, which the hub lacks.
//	              The rewrite carries Lb: the hub's Lb∩Rb do not change, and
//	              its Lb\Rb take the local edit.
//
//	local wins    R's fields inside Lb are skipped (that is what losing
//	              means), but its fields outside Lb are applied: no local
//	              edit competes for them, and the hub already holds them. The
//	              rewrite carries Lb, the local values, over R's on the hub.
//
// Either way, after the pull every field outside Lb matches the hub, and the
// push makes Lb match too. Claiming every field would converge as well, but
// it would write this spoke's copy of fields it never edited over the hub's,
// losing anything the hub learned about them from a third machine since.
//
// Local-wins used to skip R outright. R's fields outside Lb then stayed old
// here while the hub kept the new values: the same divergence, reversed.
//
// Deletes. A delete that wins from the hub leaves nothing to edit, and the
// hub refuses an edit to a note it has deleted, so the unsent changes are
// marked delivered instead. A local delete that wins goes out as it is, and
// the hub deletes too.
//
// Categories. A category conflict is decided for the hub unless one side is
// a delete (the local side carries no authoring time to compare), so only
// the remote-wins half applies to them, through compactCategoryGroup.
//
// When a rewrite cannot be made, the item is queued for a full-snapshot
// resend instead (queuePushResend), which supersedes its unsent changes and
// sends the item as it stands when the push goes out. That claims every
// field, with the cost described above, but it converges, which sending the
// recorded changes would not.
// ============================================================================

// settleRemoteWin runs after a pulled change that won a conflict has been
// applied: it brings the item's unsent changes to peerID in line with the
// item as it now stands here.
//
// It reports no error. The pulled change is applied and recorded by now, so
// failing it would undo nothing; and a hub that marks pages as it serves
// them would never serve it again for a retry. A failure falls back to a
// full-snapshot resend of the item instead.
func settleRemoteWin(peerID string, remote SyncChange) {
	var err error
	switch remote.EntityType {
	case "note":
		err = settleNoteRemoteWin(peerID, remote)
	case "category":
		err = settleCategoryRemoteWin(peerID, remote)
	default:
		return
	}
	if err != nil {
		resendAfterUnsettledConflict(peerID, remote, err)
	}
}

// settleLocalWin runs when this spoke's change won a conflict over a pulled
// one. local carries the winning change's operation and the item's local
// authoring time; remote is the pulled change that lost.
//
// It returns an error only when applying the remote change's uncontested
// fields fails, which the pull handles as it does any change that will not
// apply. Only notes have anything to do here: a category wins locally only
// by being deleted, and a delete goes out as it is.
func settleLocalWin(peerID string, local, remote SyncChange) error {
	if remote.EntityType != "note" || local.Operation == OperationDelete {
		return nil
	}
	return settleNoteLocalWin(peerID, local, remote)
}

// ----------------------------------------------------------------------------
// Notes
// ----------------------------------------------------------------------------

func settleNoteRemoteWin(peerID string, remote SyncChange) error {
	grp, err := unsentNoteGroup(peerID, remote.EntityGUID)
	if err != nil {
		return err
	}
	if len(grp) == 0 {
		// Nothing of this spoke's is in flight for the note: the conflict
		// was found among changes it had already pushed.
		return nil
	}
	if remote.Operation == OperationDelete {
		for _, c := range grp {
			if err := MarkChangeSyncedToPeer(c.ID, peerID); err != nil {
				return serr.Wrap(err, "failed to retire an edit to a note the hub deleted",
					"change_guid", c.GUID)
			}
		}
		return nil
	}
	return rewriteUnsentNoteGroup(remote.EntityGUID, grp)
}

// settleNoteLocalWin rewrites the note's unsent changes as the note stands,
// then applies the losing change's fields that none of them claim.
//
// The rewrite goes first so that it captures the winning local values even if
// the apply then fails: the push still lands the winner on the hub as it is
// here, and the failed apply is parked like any pulled change that will not
// apply (repairPulledChange). The apply cannot disturb what the rewrite
// carries, since it touches only fields outside the rewrite's bitmask.
func settleNoteLocalWin(peerID string, local, remote SyncChange) error {
	grp, err := unsentNoteGroup(peerID, remote.EntityGUID)
	if err != nil {
		// Without the group, which fields the local edits claim is unknown,
		// so none of the remote change can be applied safely. A full
		// snapshot of the note as it stands is the local side winning on
		// every field, which converges too.
		resendAfterUnsettledConflict(peerID, remote, err)
		return nil
	}
	if len(grp) == 0 {
		// The conflict was found among changes already pushed, so nothing
		// local is in flight to win with. The remote change is skipped, as
		// it always was.
		return nil
	}

	// Read before the rewrite, which deletes the rows it is read from. The
	// rewrite claims this same union (unionNoteBitmask), so these are exactly
	// the fields the push will carry.
	claimed := unionNoteBitmask(grp, netNoteOperation(grp))

	if err := rewriteUnsentNoteGroup(remote.EntityGUID, grp); err != nil {
		resendAfterUnsettledConflict(peerID, remote, err)
	}

	// The note keeps the later of the two authoring times. Applying a change
	// writes its authored_at onto the note, and the losing change's is older:
	// writing it would make the next conflict over this note compare against
	// a time earlier than the edit that is actually there.
	authoredAt := local.AuthoredAt
	if remote.AuthoredAt.After(authoredAt) {
		authoredAt = remote.AuthoredAt
	}
	return applyUnclaimedNoteFields(peerID, remote, claimed, authoredAt)
}

// applyUnclaimedNoteFields applies the part of a losing note change that no
// local edit competes with: its fragment minus the claimed fields.
//
// It goes through ApplyIncomingSyncChange under the change's own GUID, so the
// relay row it records names the change, and a page the hub serves again is
// skipped as already applied rather than resolved a second time. That row is
// then marked delivered to the hub, which is where the change came from.
func applyUnclaimedNoteFields(peerID string, remote SyncChange, claimed int16, authoredAt time.Time) error {
	fragment, err := deserializeNoteFragment(remote.Fragment)
	if err != nil {
		return permanentApplyErr(serr.Wrap(err, "failed to read the fragment of a note change that lost a conflict"))
	}
	fragment.Bitmask &^= claimed
	if fragment.Bitmask == 0 {
		return nil // every field it carries lost to a local edit
	}

	part := remote
	part.Fragment = noteFragmentToOutput(&fragment)
	part.AuthoredAt = authoredAt
	if err := ApplyIncomingSyncChange(part); err != nil {
		return err
	}
	MarkChangeGUIDSyncedToPeer(remote.GUID, peerID)
	return nil
}

// rewriteUnsentNoteGroup replaces the note's unsent changes with one change
// carrying the note as it stands, for the fields they claimed. A group of one
// is rewritten too: its body may be a diff against a base the hub no longer
// holds as it was, and a literal snapshot cannot be misapplied that way.
func rewriteUnsentNoteGroup(noteGUID string, grp []NoteChange) error {
	rewritten, err := compactNoteGroup(noteGUID, grp)
	if err != nil {
		return serr.Wrap(err, "failed to rewrite a note's unsent changes after a sync conflict")
	}
	if !rewritten {
		// compactNoteGroup declines only when the note is missing while the
		// group does not end in a delete: the log and the data disagree.
		return serr.New("a note's unsent changes were not rewritten after a sync conflict: the note is not on disk",
			"note_guid", noteGUID)
	}
	return nil
}

// unsentNoteGroup returns the note's unsent changes to peerID, oldest first,
// without relay rows: the group compaction would build for it. A note with no
// row here has no group.
func unsentNoteGroup(peerID, noteGUID string) ([]NoteChange, error) {
	grp, err := pendingNoteGroup(peerID, "", noteGUID)
	if errors.Is(err, ErrCompactNoteNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, serr.Wrap(err, "failed to load a note's unsent changes after a sync conflict")
	}
	return grp, nil
}

// ----------------------------------------------------------------------------
// Categories
// ----------------------------------------------------------------------------

func settleCategoryRemoteWin(peerID string, remote SyncChange) error {
	grp, err := unsentCategoryGroup(peerID, remote.EntityGUID)
	if err != nil {
		return err
	}
	if len(grp) == 0 {
		return nil
	}
	if remote.Operation == OperationDelete {
		for _, c := range grp {
			if err := MarkCategoryChangeSyncedToPeer(c.ID, peerID); err != nil {
				return serr.Wrap(err, "failed to retire an edit to a category the hub deleted",
					"change_guid", c.GUID)
			}
		}
		return nil
	}
	rewritten, err := compactCategoryGroup(remote.EntityGUID, grp)
	if err != nil {
		return serr.Wrap(err, "failed to rewrite a category's unsent changes after a sync conflict")
	}
	if !rewritten {
		return serr.New("a category's unsent changes were not rewritten after a sync conflict: the category is not on disk",
			"category_guid", remote.EntityGUID)
	}
	return nil
}

// unsentCategoryGroup is unsentNoteGroup for a category. Categories live in
// the public database only, so there is no second database to merge or
// ownership row to check.
func unsentCategoryGroup(peerID, categoryGUID string) ([]CategoryChange, error) {
	changes, err := GetUnsentCategoryChangesForPeer(peerID, "", 0)
	if err != nil {
		return nil, serr.Wrap(err, "failed to load a category's unsent changes after a sync conflict")
	}
	mine := make([]CategoryChange, 0, 4)
	for _, c := range changes {
		if c.CategoryGUID == categoryGUID {
			mine = append(mine, c)
		}
	}
	_, groups := groupCategoryChanges(mine)
	return groups[categoryGUID], nil
}

// ----------------------------------------------------------------------------
// Fallback
// ----------------------------------------------------------------------------

// resendAfterUnsettledConflict queues a full-snapshot resend of an item whose
// unsent changes could not be brought in line with a resolved conflict.
// Sent as recorded, those changes would reopen the conflict on the hub; the
// resend supersedes them and carries the item as it stands at push time.
func resendAfterUnsettledConflict(peerID string, remote SyncChange, cause error) {
	logger.LogErr(cause, "could not settle a resolved sync conflict's local changes; queuing a full resend of the item",
		"entity_type", remote.EntityType, "entity_guid", remote.EntityGUID, "change_guid", remote.GUID)
	reason := "a sync conflict was resolved here and this item's local edits could not be rewritten to match: " +
		cause.Error()
	if err := queuePushResend(peerID, remote.EntityType, remote.EntityGUID, remote.GUID, reason); err != nil {
		logger.LogErr(err, "failed to queue a full resend after a sync conflict",
			"entity_type", remote.EntityType, "entity_guid", remote.EntityGUID)
	}
}
