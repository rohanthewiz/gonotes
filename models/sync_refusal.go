package models

import (
	"errors"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/serr"
)

// ============================================================================
// Refusals: why a change did not land, and whether trying again can help
//
// A receiver that fails to apply a change has two very different failures to
// report, and the sender needs to treat them in opposite ways:
//
//	the change itself cannot land     a body diff against a base this machine
//	("permanent")                     does not have, an update to a note it has
//	                                  never seen, a fragment that does not
//	                                  decode, an operation it does not know.
//	                                  Sending the same change again fails the
//	                                  same way, forever.
//
//	this machine could not land it    a database write that failed. Nothing is
//	now ("transient")                 wrong with the change. It may well land
//	                                  next time.
//
// The apply path marks the first kind where it detects it (permanentApplyErr)
// and leaves everything else unmarked. Unmarked means transient, because what
// is left is storage errors. A deterministic storage error (a constraint the
// change keeps violating) is therefore misfiled as transient, which is why
// every retry on the spoke side is capped (maxSyncAttempts): misfiling costs a
// few wasted retries, never an endless loop.
//
// The marker survives serr wrapping. serr.Wrap keeps the innermost error and
// exposes it through Unwrap, so errors.As finds the marker however many
// layers sit above it, and err.Error() (which serr answers with the innermost
// message) still reads as the original reason.
// ============================================================================

// permanentApplyError marks a failure that is a property of the change, not of
// the moment it was applied.
type permanentApplyError struct{ err error }

func (e *permanentApplyError) Error() string { return e.err.Error() }
func (e *permanentApplyError) Unwrap() error { return e.err }

// permanentApplyErr marks err as one that applying the same change again
// would repeat. A nil err stays nil.
func permanentApplyErr(err error) error {
	if err == nil {
		return nil
	}
	return &permanentApplyError{err: err}
}

// IsPermanentApplyError reports whether an apply failure was marked as a
// property of the change (see permanentApplyErr). Anything else, including a
// nil error, is not.
func IsPermanentApplyError(err error) bool {
	var p *permanentApplyError
	return errors.As(err, &p)
}

// heldBackReason is the reason given for a change refused only because an
// earlier change to the same entity was refused in the same push.
const heldBackReason = "held back: an earlier change to the same item in this push was refused"

// ApplyPushedChanges applies one push request's changes on the hub and says
// which landed. It is the body of POST /api/v1/sync/push, kept here so it can
// be tested without HTTP.
//
// Every change is stamped with userGUID before it is applied, so a spoke
// cannot write as anyone but the account it authenticated as. A change that
// lands is marked delivered to the pushing peer, so its next pull does not
// hand it straight back.
//
// Each refusal says whether the spoke should retry (Retry: the hub could not
// apply it now) or not (the change cannot land as sent; see the file header).
//
// holdAfterRefusal is the spoke asking for per-entity ordering. Once one
// change to an entity is refused, every later change to that entity in the
// same request is refused too, with the first refusal's Retry:
//
//	push: A1  B1  A2  A3          A1 refused (transient)
//	      │   │   │   │
//	      ✗   ✓   ✗   ✗           A2, A3 held back, Retry as A1's
//
// Without that, A2 would land, and when A1 was retried on a later cycle it
// would land AFTER A2, putting the note back to an older state. And when A1
// is refused permanently, A2 is usually a body diff built on A1's result,
// which the hub does not have. The spoke repairs a permanently refused entity
// by sending one full snapshot of it, which supersedes A2 and A3 anyway.
//
// It is opt-in per request, like acknowledged pull delivery, because a spoke
// that predates it neither retries nor resends: it marks the whole batch
// delivered, so a held-back change would simply be lost where it used to be
// applied.
func ApplyPushedChanges(peerID, userGUID string, changes []SyncChange, holdAfterRefusal bool) SyncPushResponse {
	resp := SyncPushResponse{Accepted: []string{}, Rejected: []SyncPushRejection{}}

	// The first refusal per entity, keyed by type and GUID (a note and a
	// category can never share a GUID in practice, but nothing enforces it).
	refused := map[string]SyncPushRejection{}

	for _, change := range changes {
		// A spoke cannot claim to be a different user.
		change.User = userGUID
		key := change.EntityType + "/" + change.EntityGUID

		if first, held := refused[key]; held && holdAfterRefusal {
			resp.Rejected = append(resp.Rejected, SyncPushRejection{
				GUID: change.GUID, Reason: heldBackReason, Retry: first.Retry,
			})
			continue
		}

		err := pushOwnershipError(userGUID, change)
		if err == nil {
			err = ApplyIncomingSyncChange(change)
		}
		if err != nil {
			rej := SyncPushRejection{
				GUID:   change.GUID,
				Reason: err.Error(),
				Retry:  !IsPermanentApplyError(err),
			}
			logger.LogErr(serr.Wrap(err, "failed to apply incoming sync change"),
				"change_guid", change.GUID,
				"entity_type", change.EntityType,
				"entity_guid", change.EntityGUID,
				"retry", boolStr(rej.Retry),
			)
			refused[key] = rej
			resp.Rejected = append(resp.Rejected, rej)
			continue
		}

		resp.Accepted = append(resp.Accepted, change.GUID)

		// The pusher already has this change: it is theirs. The row just
		// recorded carries the GUID they sent, so it is findable by name.
		MarkChangeGUIDSyncedToPeer(change.GUID, peerID)
	}
	return resp
}

// pushOwnershipError refuses a pushed change to an item another account owns.
//
// Stamping change.User (above) stopped a spoke from creating items as
// someone else, but updates and deletes are applied by GUID, and the apply
// path never asked whose item the GUID named: on a hub with several accounts,
// one user who learned another's note GUID could rewrite or delete it
// (N-070). The refusal is permanent; no resend can make the item theirs.
// Items with no owner recorded (legacy rows) and a hub with no user scope
// (userGUID "") are not checked.
func pushOwnershipError(userGUID string, change SyncChange) error {
	if userGUID == "" {
		return nil
	}
	owner, err := entityOwner(change.EntityType, change.EntityGUID)
	if err != nil {
		return err // a lookup failure is transient, like any storage error
	}
	if owner != "" && owner != userGUID {
		return permanentApplyErr(serr.New("this item belongs to another account"))
	}
	return nil
}

// entityOwner returns the created_by of a note (either database, deleted
// included) or category by GUID, or "" when there is no such item or it has
// no owner.
func entityOwner(entityType, guid string) (string, error) {
	switch entityType {
	case "note":
		for _, en := range []*dbEngine{pubDB, privDB} {
			owner, err := ownerFromRowOrChanges(en, `SELECT created_by FROM notes WHERE guid = ?`, "", guid)
			if err != nil || owner != "" {
				return owner, err
			}
		}
	case "category":
		return ownerFromRowOrChanges(pubDB, `SELECT created_by FROM categories WHERE guid = ?`, "", guid)
	}
	return "", nil
}

// boolStr renders a bool for a log field (serr fields are strings).
func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
