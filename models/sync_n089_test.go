package models

import (
	"strings"
	"testing"
	"time"
)

// N-089: two gaps where N-059's repairs meet conflict handling.

// A pulled change parked because the item had local edits waiting is
// repaired from the hub's copy once those edits have gone out. An item
// parked for another reason is left alone.
func TestAPullParkedForLocalEditsIsRepairedOnceTheyAreSent(t *testing.T) {
	hub := &ackingPullHub{
		changes: []SyncChange{
			n059Change("n089-r1", "n089-note", OperationUpdate,
				&NoteFragmentOutput{Bitmask: FragmentBody, Body: strPtr(unappliablePatch()), BodyIsDiff: true}),
		},
		snapshots: map[string]SyncChange{
			"n089-note": n059Change("n089-snap", "n089-note", OperationCreate,
				&NoteFragmentOutput{Bitmask: wholeNoteFieldBits, Title: strPtr("T"), Body: strPtr("the hub's body, local edit included")}),
		},
	}
	sc := ackingPullClient(t, hub)
	if _, err := CreateNote(NoteInput{GUID: "n089-note", Title: "T", Body: strPtr("local edit")}, ""); err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	// Make the hub's diff win the conflict, so the failure is its apply.
	hub.changes[0].AuthoredAt = time.Now().UTC().Add(time.Hour)
	// An item parked for another reason, which must not be retried.
	setSyncAttention(sc.peerID, SyncIssuePull, "note", "n089-other", "x", "the hub's full copy could not be applied either: no")

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("pullChanges: %v", err)
	}
	is, _ := getSyncIssue(sc.peerID, SyncIssuePull, "note", "n089-note")
	if is == nil || !strings.HasSuffix(is.Reason, reasonLocalEditsWaiting) {
		t.Fatalf("issue after the pull = %+v, want parked for local edits", is)
	}
	if hub.snapshotRequests != 0 {
		t.Fatalf("the hub's copy was fetched while local edits were waiting")
	}

	// Still owed: nothing happens.
	sc.retryPullsParkedForLocalEdits(t.Context())
	if hub.snapshotRequests != 0 {
		t.Fatalf("retried while the local edit was still unsent")
	}

	// The push goes out.
	markAllSent(t, sc.peerID)
	sc.retryPullsParkedForLocalEdits(t.Context())
	if hub.snapshotRequests != 1 {
		t.Errorf("hub snapshot requests = %d, want 1 (the parked item only)", hub.snapshotRequests)
	}
	if is, _ := getSyncIssue(sc.peerID, SyncIssuePull, "note", "n089-note"); is != nil {
		t.Errorf("issue still there after the repair: %+v", is)
	}
	if n, _ := GetNoteByGUID("n089-note"); n == nil || n.Body.String != "the hub's body, local edit included" {
		t.Errorf("note not brought level with the hub's copy: %+v", n)
	}
	if is, _ := getSyncIssue(sc.peerID, SyncIssuePull, "note", "n089-other"); is == nil {
		t.Error("an item parked for another reason was cleared")
	}
}

// A queued resend counts as a local change in conflict detection: a pulled
// edit that is older than the note here loses to it, and a newer one wins.
func TestAQueuedResendIsALocalChangeInAConflict(t *testing.T) {
	n065DB(t)
	sc := &SyncClient{config: &SyncConfig{}, peerID: "n089-hub"}
	note, err := CreateNote(NoteInput{GUID: "n089-rs", Title: "T", Body: strPtr("local, refused")}, "u")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	// The edit was refused; a resend now stands for it, and its change rows
	// are marked as superseded.
	if err := queuePushResend(sc.peerID, "note", note.GUID, "refused-change", "refused"); err != nil {
		t.Fatalf("queuePushResend: %v", err)
	}
	if pending, _ := GetPendingNoteChanges(sc.peerID, note.GUID); len(pending) != 0 {
		t.Fatalf("test setup: %d unsent change rows left", len(pending))
	}

	older := remoteBodyEdit("n089-old", note.GUID, "older remote", note.AuthoredAt.Time.Add(-time.Hour))
	if err := sc.applyChangeWithConflictDetection(older); err != nil {
		t.Fatalf("apply older: %v", err)
	}
	if got, _ := GetNoteByGUID(note.GUID); got.Body.String != "local, refused" {
		t.Errorf("body = %q: an older remote edit beat the refused local one", got.Body.String)
	}
	if rows := conflictRows(t, note.GUID); len(rows) != 2 {
		t.Errorf("conflict log rows = %d, want one conflict", len(rows)/2)
	}

	newer := remoteBodyEdit("n089-new", note.GUID, "newer remote", note.AuthoredAt.Time.Add(time.Hour))
	if err := sc.applyChangeWithConflictDetection(newer); err != nil {
		t.Fatalf("apply newer: %v", err)
	}
	if got, _ := GetNoteByGUID(note.GUID); got.Body.String != "newer remote" {
		t.Errorf("body = %q, want the newer remote edit", got.Body.String)
	}
	// The resend is still owed and will carry the note as it now stands.
	if is, _ := getSyncIssue(sc.peerID, SyncIssuePush, "note", note.GUID); is == nil || is.State != SyncIssueResend {
		t.Errorf("resend no longer queued: %+v", is)
	}
}
