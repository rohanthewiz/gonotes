package models

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sergi/go-diff/diffmatchpatch"
)

// N-059: changes that did not land. The hub's half (refusals that say
// whether to retry, and hold-back) runs against the real apply path; the
// spoke's pull half runs against a scripted hub, since hub and spoke cannot
// share one database in a test process.

// insertDeletedNoteRow puts a soft-deleted note row on disk with no change
// rows. GetNoteByGUID does not see it, but the notes.guid unique index does,
// so a create for the same GUID fails in storage, a failure the apply path
// does not mark permanent. Having no change rows keeps conflict detection
// out of the way on the pull side.
func insertDeletedNoteRow(t *testing.T, guid string) {
	t.Helper()
	if _, err := pubDB.Exec(`INSERT INTO notes (id, guid, title, created_by, deleted_at, version)
		VALUES (nextval('notes_id_seq'), ?, ?, ?, CURRENT_TIMESTAMP, 1)`, guid, "gone", "n059-user"); err != nil {
		t.Fatalf("insert deleted note row: %v", err)
	}
}

// unappliablePatch is a body diff cut against text no note in these tests
// holds, so applying it fails.
func unappliablePatch() string {
	dmp := diffmatchpatch.New()
	return dmp.PatchToText(dmp.PatchMake(
		"an entirely different paragraph about turnips and how they are grown",
		"an entirely different paragraph about radishes and how they are grown"))
}

func n059Change(guid, noteGUID string, op int32, frag *NoteFragmentOutput) SyncChange {
	now := time.Now().UTC()
	return SyncChange{GUID: guid, EntityType: "note", EntityGUID: noteGUID, Operation: op,
		AuthoredAt: now, CreatedAt: now, Fragment: frag}
}

func strPtr(s string) *string { return &s }

// ----------------------------------------------------------------------------
// Hub
// ----------------------------------------------------------------------------

// A refusal says whether to retry: a body diff that will not patch is the
// change's fault (Retry false), a storage failure is not (Retry true). With
// hold_after_refusal, a refused note's later changes in the same push are
// refused too, with the first refusal's verdict, and nothing else is held.
func TestHubRefusalsSayWhetherToRetryAndHoldBackTheRest(t *testing.T) {
	if err := InitTestDB(t.TempDir()); err != nil {
		t.Fatalf("InitTestDB: %v", err)
	}
	t.Cleanup(func() { CloseDB() })

	body := "the hub's copy of the note"
	if _, err := CreateNote(NoteInput{GUID: "hub-a", Title: "A", Body: &body}, "n059-user"); err != nil {
		t.Fatal(err)
	}
	insertDeletedNoteRow(t, "hub-dup")

	changes := []SyncChange{
		n059Change("c1", "hub-a", OperationUpdate,
			&NoteFragmentOutput{Bitmask: FragmentBody, Body: strPtr(unappliablePatch()), BodyIsDiff: true}),
		n059Change("c2", "hub-b", OperationCreate, &NoteFragmentOutput{Bitmask: FragmentTitle, Title: strPtr("B")}),
		n059Change("c3", "hub-a", OperationUpdate, &NoteFragmentOutput{Bitmask: FragmentTitle, Title: strPtr("A, renamed")}),
		n059Change("c4", "hub-dup", OperationCreate, &NoteFragmentOutput{Bitmask: FragmentTitle, Title: strPtr("Dup")}),
		n059Change("c5", "hub-dup", OperationUpdate, &NoteFragmentOutput{Bitmask: FragmentTitle, Title: strPtr("Dup 2")}),
	}
	resp := ApplyPushedChanges("n059-spoke", "n059-user", changes, true)

	if len(resp.Accepted) != 1 || resp.Accepted[0] != "c2" {
		t.Errorf("accepted %v, want only c2", resp.Accepted)
	}
	got := map[string]SyncPushRejection{}
	for _, r := range resp.Rejected {
		got[r.GUID] = r
	}
	want := map[string]struct {
		retry bool
		held  bool
	}{
		"c1": {retry: false}, // the diff will not patch
		"c3": {retry: false, held: true},
		"c4": {retry: true}, // the unique index refused the insert
		"c5": {retry: true, held: true},
	}
	for guid, w := range want {
		r, ok := got[guid]
		if !ok {
			t.Errorf("%s was not refused", guid)
			continue
		}
		if r.Retry != w.retry {
			t.Errorf("%s: Retry = %v, want %v (reason %q)", guid, r.Retry, w.retry, r.Reason)
		}
		if (r.Reason == heldBackReason) != w.held {
			t.Errorf("%s: reason %q, held back = %v", guid, r.Reason, w.held)
		}
	}
	if n, _ := GetNoteByGUID("hub-a"); n == nil || n.Title != "A" {
		t.Errorf("a held-back change landed: note is %+v", n)
	}

	// Without the flag (a spoke that predates it), nothing is held back.
	resp = ApplyPushedChanges("n059-spoke", "n059-user", []SyncChange{
		n059Change("c1b", "hub-a", OperationUpdate,
			&NoteFragmentOutput{Bitmask: FragmentBody, Body: strPtr(unappliablePatch()), BodyIsDiff: true}),
		n059Change("c3b", "hub-a", OperationUpdate, &NoteFragmentOutput{Bitmask: FragmentTitle, Title: strPtr("A, renamed")}),
	}, false)
	if len(resp.Accepted) != 1 || resp.Accepted[0] != "c3b" {
		t.Errorf("without hold-back accepted %v, want c3b", resp.Accepted)
	}
	if n, _ := GetNoteByGUID("hub-a"); n == nil || n.Title != "A, renamed" {
		t.Errorf("without hold-back the later change did not land: %+v", n)
	}
}

// A category update for a category the receiver does not have is a refusal,
// not a silent success. It used to match no row, record a relay anyway, and
// be accepted, so the edit landed nowhere and nobody was told.
func TestHubRefusesAnUpdateToACategoryItDoesNotHave(t *testing.T) {
	if err := InitTestDB(t.TempDir()); err != nil {
		t.Fatalf("InitTestDB: %v", err)
	}
	t.Cleanup(func() { CloseDB() })

	update := SyncChange{GUID: "cat-u1", EntityType: "category", EntityGUID: "no-such-cat",
		Operation: OperationUpdate, Fragment: &CategoryFragmentOutput{Bitmask: CatFragmentName, Name: strPtr("Renamed")}}
	resp := ApplyPushedChanges("n059-spoke", "n059-user", []SyncChange{update}, true)
	if len(resp.Rejected) != 1 || resp.Rejected[0].Retry {
		t.Fatalf("response %+v, want one permanent refusal", resp)
	}
	if changeGUIDExists("cat-u1") {
		t.Error("a relay row was recorded for an update that landed nowhere")
	}

	// A full snapshot (what the spoke resends) creates it instead.
	resend := SyncChange{GUID: "cat-r1", EntityType: "category", EntityGUID: "no-such-cat",
		Operation: OperationSync, Fragment: &CategoryFragmentOutput{Bitmask: allCategoryFragmentBits, Name: strPtr("Renamed")}}
	if resp := ApplyPushedChanges("n059-spoke", "n059-user", []SyncChange{resend}, true); len(resp.Accepted) != 1 {
		t.Fatalf("resend response %+v, want it accepted", resp)
	}
	if c, _ := GetCategoryByGUID("no-such-cat"); c == nil || c.Name != "Renamed" {
		t.Errorf("category after the resend = %+v", c)
	}
}

// ----------------------------------------------------------------------------
// Spoke pull
// ----------------------------------------------------------------------------

// ackingPullHub serves a fixed change log the way a hub does with
// acknowledged delivery: a page is held until the next pull names its last
// change, and served again otherwise. markOnServe makes it an older hub that
// marks each page as it serves it. It also answers snapshot requests.
type ackingPullHub struct {
	mu          sync.Mutex
	changes     []SyncChange
	cursor      int // first change not yet acknowledged
	served      int // size of the page last served
	markOnServe bool

	snapshots        map[string]SyncChange // by entity GUID; absent answers 404
	snapshotRequests int
}

func (h *ackingPullHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	q := r.URL.Query()

	switch r.URL.Path {
	case "/api/v1/sync/pull":
		if ack := q.Get("ack"); ack != "" && h.served > 0 && h.changes[h.cursor+h.served-1].GUID == ack {
			h.cursor += h.served
			h.served = 0
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		end := min(h.cursor+limit, len(h.changes))
		resp := SyncPullResponse{Changes: h.changes[h.cursor:end], HasMore: end < len(h.changes)}
		if h.markOnServe {
			h.cursor, h.served = end, 0
		} else {
			h.served = end - h.cursor
			resp.Delivery = PullDeliveryAck
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": resp})

	case "/api/v1/sync/snapshot":
		h.snapshotRequests++
		snap, ok := h.snapshots[q.Get("entity_guid")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "entity not found"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": snap})

	default:
		http.NotFound(w, r)
	}
}

func ackingPullClient(t *testing.T, hub *ackingPullHub) *SyncClient {
	t.Helper()
	if err := InitTestDB(t.TempDir()); err != nil {
		t.Fatalf("InitTestDB: %v", err)
	}
	t.Cleanup(func() { CloseDB() })
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)
	return &SyncClient{
		config:     &SyncConfig{HubURL: srv.URL},
		peerID:     "n059-desk",
		authToken:  "token",
		httpClient: srv.Client(),
	}
}

// A pulled change that fails in storage is not acknowledged: the cycle fails
// with the error, the change after it is not applied out of order, and the
// hub serves the page again. After maxSyncAttempts the change is settled for
// good. Here the hub's full copy fails the same way, so the note is parked,
// and the rest of the page then goes in and is acknowledged.
func TestPullDoesNotAcknowledgeAPageWithATransientFailure(t *testing.T) {
	hub := &ackingPullHub{
		changes: []SyncChange{hubNote("pc-1", "pull-ok-1"), hubNote("pc-2", "pull-dup"), hubNote("pc-3", "pull-ok-2")},
		snapshots: map[string]SyncChange{"pull-dup": n059Change("snap-dup", "pull-dup", OperationCreate,
			&NoteFragmentOutput{Bitmask: FragmentTitle | FragmentBody, Title: strPtr("Dup"), Body: strPtr("b")})},
	}
	sc := ackingPullClient(t, hub)
	insertDeletedNoteRow(t, "pull-dup")

	for attempt := 1; attempt < maxSyncAttempts; attempt++ {
		err := sc.pullChanges(t.Context())
		if err == nil {
			t.Fatalf("attempt %d: pull reported success over a change it could not apply", attempt)
		}
		if hub.cursor != 0 {
			t.Fatalf("attempt %d: the page was acknowledged (cursor %d)", attempt, hub.cursor)
		}
		if n, _ := GetNoteByGUID("pull-ok-2"); n != nil {
			t.Fatalf("attempt %d: the change after the failure was applied ahead of it", attempt)
		}
		if st := sc.GetStatus(); st.PullRetrying != 1 {
			t.Errorf("attempt %d: status reports %d pull retries, want 1", attempt, st.PullRetrying)
		}
	}

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("final attempt: %v", err)
	}
	if hub.cursor != len(hub.changes) {
		t.Errorf("page not acknowledged after the failure was settled (cursor %d)", hub.cursor)
	}
	if n, _ := GetNoteByGUID("pull-ok-2"); n == nil {
		t.Error("the rest of the page was not applied once the failure was settled")
	}
	if hub.snapshotRequests != 1 {
		t.Errorf("hub was asked for %d snapshots, want 1", hub.snapshotRequests)
	}
	st := sc.GetStatus()
	if st.PullRetrying != 0 || st.NeedsAttention != 1 {
		t.Fatalf("status: pull retrying %d, attention %d; want 0, 1", st.PullRetrying, st.NeedsAttention)
	}
	if is := st.Attention[0]; is.Direction != SyncIssuePull || is.EntityGUID != "pull-dup" ||
		!strings.Contains(is.Reason, "the hub's full copy could not be applied either") {
		t.Errorf("attention item = %+v", is)
	}
}

// A pulled change that cannot apply (a diff against a body this spoke does
// not hold) is repaired from the hub's full copy of the note, the page is
// acknowledged, and nothing is left to push back.
func TestPullRepairsAChangeThatCannotApplyFromTheHubsCopy(t *testing.T) {
	hub := &ackingPullHub{
		changes: []SyncChange{
			hubNote("pr-1", "pull-fix"),
			n059Change("pr-2", "pull-fix", OperationUpdate,
				&NoteFragmentOutput{Bitmask: FragmentBody, Body: strPtr(unappliablePatch()), BodyIsDiff: true}),
			hubNote("pr-3", "pull-after"),
		},
		snapshots: map[string]SyncChange{"pull-fix": n059Change("snap-fix", "pull-fix", OperationCreate,
			&NoteFragmentOutput{Bitmask: FragmentTitle | FragmentBody, Title: strPtr("Fixed"), Body: strPtr("the hub's body")})},
	}
	sc := ackingPullClient(t, hub)

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("pullChanges: %v", err)
	}
	n, _ := GetNoteByGUID("pull-fix")
	if n == nil || n.Body.String != "the hub's body" || n.Title != "Fixed" {
		t.Fatalf("note after repair = %+v, want the hub's copy", n)
	}
	if hub.cursor != len(hub.changes) {
		t.Errorf("page not acknowledged (cursor %d)", hub.cursor)
	}
	if st := sc.GetStatus(); st.NeedsAttention != 0 || st.PullRetrying != 0 {
		t.Errorf("status after a repair: attention %d, retrying %d", st.NeedsAttention, st.PullRetrying)
	}
	unsent, err := GetUnifiedChangesForPeer(sc.peerID, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(unsent.Changes) != 0 {
		t.Errorf("the repair left %d changes to push back to the hub", len(unsent.Changes))
	}
}

// The hub's copy is not applied over an item with a local edit waiting to go
// out: that would put this spoke out of step with the edit it is about to
// push. The item is parked instead and the local copy left alone.
func TestPullParksAFailedChangeToAnItemWithLocalEdits(t *testing.T) {
	remote := n059Change("pm-1", "pull-mine", OperationUpdate,
		&NoteFragmentOutput{Bitmask: FragmentBody, Body: strPtr(unappliablePatch()), BodyIsDiff: true})
	remote.AuthoredAt = time.Now().Add(time.Hour).UTC() // newer, so it wins the conflict and is applied
	hub := &ackingPullHub{changes: []SyncChange{remote}}
	sc := ackingPullClient(t, hub)

	body := "mine"
	if _, err := CreateNote(NoteInput{GUID: "pull-mine", Title: "Mine", Body: &body}, "n059-user"); err != nil {
		t.Fatal(err)
	}

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("pullChanges: %v", err)
	}
	if hub.snapshotRequests != 0 {
		t.Error("the hub's copy was fetched for an item with local edits")
	}
	if n, _ := GetNoteByGUID("pull-mine"); n == nil || n.Body.String != "mine" {
		t.Errorf("the local copy changed: %+v", n)
	}
	st := sc.GetStatus()
	if st.NeedsAttention != 1 || !strings.Contains(st.Attention[0].Reason, "local edits waiting to sync") {
		t.Errorf("status: attention %d %+v", st.NeedsAttention, st.Attention)
	}
}

// An older hub marks each page as it serves it, so a page cannot be served
// again and a transient failure is settled at once rather than waited on.
func TestPullFromAnOlderHubSettlesATransientFailureAtOnce(t *testing.T) {
	hub := &ackingPullHub{markOnServe: true, changes: []SyncChange{hubNote("po-1", "pull-dup")}}
	sc := ackingPullClient(t, hub)
	insertDeletedNoteRow(t, "pull-dup")

	if err := sc.pullChanges(t.Context()); err != nil {
		t.Fatalf("pullChanges: %v", err)
	}
	st := sc.GetStatus()
	if st.PullRetrying != 0 || st.NeedsAttention != 1 {
		t.Errorf("status: pull retrying %d, attention %d; want 0, 1", st.PullRetrying, st.NeedsAttention)
	}
}

// ----------------------------------------------------------------------------
// The review list (N-088)
// ----------------------------------------------------------------------------

// AttentionItems is the whole parked list, past the status's cap, and only
// the parked rows: a retry still in progress is not the user's to review. A
// note that is here carries its title and local id (what a UI opens it by);
// one that is not carries neither. Dismissing an item parked in both
// directions clears both rows.
func TestAttentionItemsListsEveryParkedItemWithItsNote(t *testing.T) {
	if err := InitTestDB(t.TempDir()); err != nil {
		t.Fatalf("init test db: %v", err)
	}
	t.Cleanup(func() { CloseDB() })
	const peer = "review-spoke"
	sc := &SyncClient{peerID: peer}

	body := "eggs"
	note, err := CreateNote(NoteInput{GUID: "review-here", Title: "Groceries", Body: &body}, "n088-user")
	if err != nil {
		t.Fatal(err)
	}
	setSyncAttention(peer, SyncIssuePush, "note", "review-here", "c-push", "refused in full")
	setSyncAttention(peer, SyncIssuePull, "note", "review-here", "c-pull", "body diff would not apply")
	setSyncAttention(peer, SyncIssuePull, "note", "review-gone", "c-gone", "storage failure")
	extra := maxRecordedRejections + 2
	for i := range extra {
		setSyncAttention(peer, SyncIssuePush, "category", "review-cat-"+strconv.Itoa(i), "c", "refused")
	}
	if _, err := recordSyncRetry(peer, SyncIssuePush, "note", "review-retrying", "c-retry", "busy"); err != nil {
		t.Fatal(err)
	}

	items, err := sc.AttentionItems()
	if err != nil {
		t.Fatalf("AttentionItems: %v", err)
	}
	if want := 3 + extra; len(items) != want {
		t.Fatalf("AttentionItems returned %d, want every parked row (%d)", len(items), want)
	}
	st := &SyncClientStatus{}
	sc.addIssuesToStatus(st)
	if st.NeedsAttention != len(items) || len(st.Attention) != maxRecordedRejections {
		t.Errorf("status: %d parked, %d listed; want %d and the cap %d",
			st.NeedsAttention, len(st.Attention), len(items), maxRecordedRejections)
	}

	var here, gone int
	for _, is := range items {
		if is.State != SyncIssueAttention || is.EntityGUID == "review-retrying" {
			t.Errorf("a row that is not parked is listed: %+v", is)
		}
		switch is.EntityGUID {
		case "review-here":
			here++
			if is.Title != "Groceries" || is.NoteID != note.ID {
				t.Errorf("parked note here: title %q id %d, want %q %d", is.Title, is.NoteID, "Groceries", note.ID)
			}
		case "review-gone":
			gone++
			if is.Title != "" || is.NoteID != 0 {
				t.Errorf("parked note not here: title %q id %d, want neither", is.Title, is.NoteID)
			}
		default:
			if is.NoteID != 0 {
				t.Errorf("a category carries a note id: %+v", is)
			}
		}
	}
	if here != 2 || gone != 1 {
		t.Errorf("listed the note that is here %d times (want 2, once per direction) and the one that is not %d", here, gone)
	}

	if n, err := sc.DismissAttention("note", "review-here"); err != nil || n != 2 {
		t.Fatalf("DismissAttention(both directions) = %d, %v; want 2", n, err)
	}
	items, _ = sc.AttentionItems()
	for _, is := range items {
		if is.EntityGUID == "review-here" {
			t.Errorf("a dismissed item is still listed: %+v", is)
		}
	}
	if got, _ := getSyncIssue(peer, SyncIssuePush, "note", "review-retrying"); got == nil {
		t.Error("dismissing a parked item removed a retry still in progress")
	}
}
