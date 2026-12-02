package models

import (
	"sort"
	"testing"
	"time"
)

// N-076: the web list's "Unsynced" filter lists notes the hub has not
// received: local edits not yet delivered and items still being retried or
// resent; not notes already pushed, not changes received from the hub, and
// not items sync has given up on (those are listed elsewhere).
func TestUnsyncedNoteGUIDs(t *testing.T) {
	n065DB(t)
	sc := &SyncClient{config: &SyncConfig{}, peerID: "n076-hub"}
	for _, g := range []string{"n076-sent", "n076-pending"} {
		if _, err := CreateNote(NoteInput{GUID: g, Title: g}, "u"); err != nil {
			t.Fatalf("CreateNote %s: %v", g, err)
		}
		if g == "n076-sent" {
			markAllSent(t, sc.peerID)
		}
	}
	// Received from the hub: a relay row only.
	if _, err := ApplySyncNoteCreate("n076-pulled", "Pulled", NoteFragment{Bitmask: wholeNoteFieldBits},
		time.Now().UTC(), "u", "n076-relay"); err != nil {
		t.Fatalf("ApplySyncNoteCreate: %v", err)
	}
	// Being retried, and given up on.
	if _, err := recordSyncRetry(sc.peerID, SyncIssuePush, "note", "n076-retrying", "c1", "busy"); err != nil {
		t.Fatal(err)
	}
	setSyncAttention(sc.peerID, SyncIssuePush, "note", "n076-parked", "c2", "refused")

	got, err := sc.UnsyncedNoteGUIDs()
	if err != nil {
		t.Fatalf("UnsyncedNoteGUIDs: %v", err)
	}
	sort.Strings(got)
	want := []string{"n076-pending", "n076-retrying"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("unsynced = %v, want %v", got, want)
	}
}
