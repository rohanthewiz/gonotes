package models

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The desktop spoke's push (pushChanges), against a scripted hub. As with the
// pull tests, hub and spoke cannot share a process because the models package
// has one database, so the hub here only records what it was sent and answers
// from a script.

// scriptedPushHub accepts every pushed change except those whose entity GUID
// is in reject, and records each push batch. It can also answer the first
// push with 401, to drive the re-login path.
//
// A refused entity has every one of its changes in a request refused, which
// is what a real hub's hold_after_refusal does once the first is. retry
// makes an entity's refusals transient, and budget limits how many requests
// may refuse it (absent: every one), so a test can script "refused once,
// then accepted".
type scriptedPushHub struct {
	mu          sync.Mutex
	batches     [][]SyncChange // one entry per accepted POST /sync/push
	emptyBodies int            // pushes that arrived with no changes at all
	reject      map[string]string
	retry       map[string]bool
	budget      map[string]int
	holdFlags   []bool // hold_after_refusal of each push
	expireFirst bool   // answer the first push 401, as an expired token would get
	logins      int
	maxBatch    int // > 0: a push of more changes is answered 413, as a body cap would; < 0: every push is
	tooLarge    int // pushes answered 413
}

func (h *scriptedPushHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()

	switch r.URL.Path {
	case "/api/v1/auth/login":
		h.logins++
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
			"token": "fresh-token",
			"user":  map[string]string{"guid": "hub-user", "username": "me"},
		}})

	case "/api/v1/sync/push":
		raw, _ := io.ReadAll(r.Body)
		if h.expireFirst {
			h.expireFirst = false
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "token expired"})
			return
		}
		var req SyncPushRequest
		_ = json.Unmarshal(raw, &req)
		if (h.maxBatch > 0 && len(req.Changes) > h.maxBatch) || h.maxBatch < 0 {
			h.tooLarge++
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		if len(req.Changes) == 0 {
			h.emptyBodies++
		}
		h.batches = append(h.batches, req.Changes)
		h.holdFlags = append(h.holdFlags, req.HoldAfterRefusal)

		resp := SyncPushResponse{Accepted: []string{}, Rejected: []SyncPushRejection{}}
		spent := map[string]bool{} // entities whose budget this request has used
		for _, ch := range req.Changes {
			if reason, refused := h.reject[ch.EntityGUID]; refused {
				left, limited := h.budget[ch.EntityGUID]
				if !limited || left > 0 || spent[ch.EntityGUID] {
					if limited && !spent[ch.EntityGUID] {
						h.budget[ch.EntityGUID] = left - 1
						spent[ch.EntityGUID] = true
					}
					resp.Rejected = append(resp.Rejected, SyncPushRejection{
						GUID: ch.GUID, Reason: reason, Retry: h.retry[ch.EntityGUID]})
					continue
				}
			}
			resp.Accepted = append(resp.Accepted, ch.GUID)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": resp})

	default:
		http.NotFound(w, r)
	}
}

// pushTestClient points a spoke at a scripted push hub over a fresh local
// database holding n notes, each of which is one pending change.
func pushTestClient(t *testing.T, hub *scriptedPushHub, n int) *SyncClient {
	t.Helper()
	if err := InitTestDB(t.TempDir()); err != nil {
		t.Fatalf("init test db: %v", err)
	}
	t.Cleanup(func() { CloseDB() })
	for i := range n {
		body := "body"
		guid := fmt.Sprintf("push-note-%03d", i)
		if _, err := CreateNote(NoteInput{GUID: guid, Title: guid, Body: &body}, "push-user"); err != nil {
			t.Fatalf("CreateNote %d: %v", i, err)
		}
	}
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)
	return &SyncClient{
		config:     &SyncConfig{HubURL: srv.URL, Username: "me", Password: "pw"},
		peerID:     "desk-spoke",
		authToken:  "token",
		httpClient: srv.Client(),
	}
}

func pendingForHub(t *testing.T, sc *SyncClient) int {
	t.Helper()
	n, err := CountUnsentChangesForPeer(sc.peerID, "")
	if err != nil {
		t.Fatalf("CountUnsentChangesForPeer: %v", err)
	}
	return n
}

// One cycle's push sends the whole backlog. It used to send the first 100 and
// report the cycle complete, leaving the rest for however many further syncs
// someone remembered to ask for.
func TestPushSendsTheWholeBacklogInBatches(t *testing.T) {
	const notes = 2*pushBatchSize + 37
	hub := &scriptedPushHub{}
	sc := pushTestClient(t, hub, notes)

	if got := pendingForHub(t, sc); got != notes {
		t.Fatalf("setup: %d changes pending, want %d", got, notes)
	}
	if err := sc.pushChanges(t.Context()); err != nil {
		t.Fatalf("pushChanges: %v", err)
	}

	var sizes []int
	seen := map[string]int{}
	for _, b := range hub.batches {
		sizes = append(sizes, len(b))
		for _, ch := range b {
			seen[ch.EntityGUID]++
		}
	}
	if len(sizes) != 3 || sizes[0] != pushBatchSize || sizes[1] != pushBatchSize || sizes[2] != 37 {
		t.Errorf("batch sizes = %v, want [%d %d 37]", sizes, pushBatchSize, pushBatchSize)
	}
	if len(seen) != notes {
		t.Errorf("hub received %d distinct notes, want all %d", len(seen), notes)
	}
	for guid, n := range seen {
		if n != 1 {
			t.Errorf("note %s was pushed %d times", guid, n)
		}
	}
	if got := pendingForHub(t, sc); got != 0 {
		t.Errorf("%d changes still pending after the push, want 0", got)
	}
	if st := sc.GetStatus(); st.PushRejected != 0 || len(st.PushRejections) != 0 {
		t.Errorf("a clean push reports %d rejections", st.PushRejected)
	}
}

// A change the hub refuses for good, and whose full resend it refuses too,
// ends up in the status as needing attention, with the hub's reason and the
// note's title, and stays there across later clean pushes until dismissed.
// Before N-059 such a change was marked delivered and the only trace was
// the latest push's rejection count.
func TestPushParksWhatTheHubRefusesEvenInFull(t *testing.T) {
	hub := &scriptedPushHub{reject: map[string]string{
		"push-note-001": "note not found for sync update",
		"push-note-003": "failed to apply body diff",
	}}
	sc := pushTestClient(t, hub, 5)

	if err := sc.pushChanges(t.Context()); err != nil {
		t.Fatalf("pushChanges: %v", err)
	}

	// The batch, then one request carrying both resends.
	if len(hub.batches) != 2 || len(hub.batches[1]) != 2 {
		t.Fatalf("hub saw %d requests, want the batch then one resend request of 2", len(hub.batches))
	}
	st := sc.GetStatus()
	if st.PushRejected != 4 {
		t.Errorf("status reports %d refusals, want 4 (two changes, two resends)", st.PushRejected)
	}
	if st.NeedsAttention != 2 || len(st.Attention) != 2 {
		t.Fatalf("status: %d need attention (%d listed), want 2", st.NeedsAttention, len(st.Attention))
	}
	got := map[string]SyncIssue{}
	for _, is := range st.Attention {
		got[is.EntityGUID] = is
	}
	if is := got["push-note-001"]; is.Title != "push-note-001" || !strings.Contains(is.Reason, "note not found for sync update") {
		t.Errorf("attention item for note 001 = %+v", is)
	}
	if is := got["push-note-003"]; !strings.Contains(is.Reason, "failed to apply body diff") {
		t.Errorf("attention item for note 003 = %+v", is)
	}
	if got := pendingForHub(t, sc); got != 0 {
		t.Errorf("%d changes pending after the push, want 0: a parked item is not retried", got)
	}

	// A later clean push sends nothing for the parked notes and leaves them
	// parked: the latest-push rejection count clears, the attention list
	// does not.
	before := len(hub.batches)
	body := "another"
	if _, err := CreateNote(NoteInput{GUID: "push-note-later", Title: "later", Body: &body}, "push-user"); err != nil {
		t.Fatal(err)
	}
	if err := sc.pushChanges(t.Context()); err != nil {
		t.Fatalf("second pushChanges: %v", err)
	}
	if len(hub.batches) != before+1 || len(hub.batches[before]) != 1 {
		t.Errorf("second push made %d requests, want one carrying only the new note", len(hub.batches)-before)
	}
	st = sc.GetStatus()
	if st.PushRejected != 0 {
		t.Errorf("status still reports %d refusals after a clean push", st.PushRejected)
	}
	if st.NeedsAttention != 2 {
		t.Errorf("a clean push cleared the attention list (%d left)", st.NeedsAttention)
	}

	// Dismissing one, then the rest.
	if n, err := sc.DismissAttention("note", "push-note-001"); err != nil || n != 1 {
		t.Fatalf("DismissAttention(one) = %d, %v", n, err)
	}
	if n, err := sc.DismissAttention("", ""); err != nil || n != 1 {
		t.Fatalf("DismissAttention(all) = %d, %v", n, err)
	}
	if st := sc.GetStatus(); st.NeedsAttention != 0 {
		t.Errorf("%d still need attention after dismissing all", st.NeedsAttention)
	}
}

// A permanent refusal is repaired in the same push: the note's changes are
// marked delivered and one full snapshot of it follows, operation 9 with
// literal text, which the hub accepts. Nothing is left over.
func TestPushResendsARefusedNoteInFull(t *testing.T) {
	hub := &scriptedPushHub{
		reject: map[string]string{"push-note-000": "failed to apply body diff during sync update"},
		budget: map[string]int{"push-note-000": 1},
	}
	sc := pushTestClient(t, hub, 2)
	newBody := "body, edited so the change carries a diff"
	if _, err := UpdateNote(mustNoteID(t, "push-note-000"), NoteInput{Title: "push-note-000", Body: &newBody}, "push-user"); err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}

	if err := sc.pushChanges(t.Context()); err != nil {
		t.Fatalf("pushChanges: %v", err)
	}
	if len(hub.batches) != 2 {
		t.Fatalf("hub saw %d requests, want the batch and the resend", len(hub.batches))
	}
	if !hub.holdFlags[0] {
		t.Error("the push did not ask the hub to hold back after a refusal")
	}
	resend := hub.batches[1]
	if len(resend) != 1 || resend[0].EntityGUID != "push-note-000" || resend[0].Operation != OperationSync {
		t.Fatalf("resend request = %+v, want one operation-9 change for the refused note", resend)
	}
	frag, err := deserializeNoteFragment(resend[0].Fragment)
	if err != nil {
		t.Fatalf("resend fragment: %v", err)
	}
	if frag.BodyIsDiff || frag.Body.String != newBody || frag.Bitmask != allNoteFragmentBits {
		t.Errorf("resend fragment = %+v, want every field with the current body as text", frag)
	}

	st := sc.GetStatus()
	if st.NeedsAttention != 0 || st.PushRetrying != 0 || st.Pending != 0 {
		t.Errorf("after a resend that landed: attention %d, retrying %d, pending %d; want 0, 0, 0",
			st.NeedsAttention, st.PushRetrying, st.Pending)
	}
	if issues, _ := ListSyncIssues(sc.peerID, "", ""); len(issues) != 0 {
		t.Errorf("sync issues left after the repair: %+v", issues)
	}
}

// A transient refusal leaves the change pending and the push stops there;
// the next push sends it again and, once it lands, nothing is left behind.
func TestPushRetriesATransientRefusal(t *testing.T) {
	hub := &scriptedPushHub{
		reject: map[string]string{"push-note-001": "failed to update note from sync"},
		retry:  map[string]bool{"push-note-001": true},
		budget: map[string]int{"push-note-001": 1},
	}
	sc := pushTestClient(t, hub, 3)

	if err := sc.pushChanges(t.Context()); err != nil {
		t.Fatalf("pushChanges: %v", err)
	}
	if got := pendingForHub(t, sc); got != 1 {
		t.Fatalf("%d changes pending after a transient refusal, want the refused one", got)
	}
	if st := sc.GetStatus(); st.PushRetrying != 1 || st.NeedsAttention != 0 {
		t.Errorf("status: retrying %d, attention %d; want 1, 0", st.PushRetrying, st.NeedsAttention)
	}
	if len(hub.batches) != 1 {
		t.Errorf("hub saw %d requests in the first push, want 1 (no resend for a transient refusal)", len(hub.batches))
	}

	if err := sc.pushChanges(t.Context()); err != nil {
		t.Fatalf("second pushChanges: %v", err)
	}
	if len(hub.batches) != 2 || len(hub.batches[1]) != 1 || hub.batches[1][0].EntityGUID != "push-note-001" {
		t.Fatalf("second push sent %+v, want only the retried change", hub.batches[1:])
	}
	if got := pendingForHub(t, sc); got != 0 {
		t.Errorf("%d changes pending after the retry landed", got)
	}
	if st := sc.GetStatus(); st.PushRetrying != 0 {
		t.Errorf("status still reports %d retrying after the retry landed", st.PushRetrying)
	}
}

// A refusal that says Retry forever is not retried forever. After
// maxSyncAttempts cycles it is resent in full, the resend gets the same
// allowance, and then the note is parked. The number of requests is bounded.
func TestPushGivesUpOnATransientRefusalThatNeverClears(t *testing.T) {
	hub := &scriptedPushHub{
		reject: map[string]string{"push-note-000": "failed to update note from sync"},
		retry:  map[string]bool{"push-note-000": true},
	}
	sc := pushTestClient(t, hub, 1)

	for cycle := 1; cycle <= 3*maxSyncAttempts; cycle++ {
		if err := sc.pushChanges(t.Context()); err != nil {
			t.Fatalf("pushChanges (cycle %d): %v", cycle, err)
		}
	}
	st := sc.GetStatus()
	if st.NeedsAttention != 1 || st.PushRetrying != 0 || st.Pending != 0 {
		t.Fatalf("after repeated transient refusals: attention %d, retrying %d, pending %d; want 1, 0, 0",
			st.NeedsAttention, st.PushRetrying, st.Pending)
	}
	// maxSyncAttempts sends of the change (the last one tips it into a
	// resend, sent in the same push), then maxSyncAttempts resends.
	if want := 2 * maxSyncAttempts; len(hub.batches) != want {
		t.Errorf("hub saw %d requests, want %d", len(hub.batches), want)
	}
}

// mustNoteID looks up a note's row id by GUID.
func mustNoteID(t *testing.T, guid string) int64 {
	t.Helper()
	n, err := GetNoteByGUID(guid)
	if err != nil || n == nil {
		t.Fatalf("GetNoteByGUID(%s): %v, %v", guid, n, err)
	}
	return n.ID
}

// When the token has expired, the push is retried after a re-login, and the
// retry must carry the changes. The request body is a reader the first attempt
// has already read to the end; replayed without rewinding it reached the hub
// empty, was answered "success" with nothing accepted, and the batch was then
// marked delivered.
func TestPushRetriedAfterReLoginStillCarriesTheChanges(t *testing.T) {
	hub := &scriptedPushHub{expireFirst: true}
	sc := pushTestClient(t, hub, 3)

	if err := sc.pushChanges(t.Context()); err != nil {
		t.Fatalf("pushChanges: %v", err)
	}
	if hub.logins != 1 {
		t.Errorf("spoke logged in %d times after the 401, want 1", hub.logins)
	}
	if hub.emptyBodies != 0 {
		t.Fatalf("the retried push reached the hub with no changes in it")
	}
	if len(hub.batches) != 1 || len(hub.batches[0]) != 3 {
		t.Fatalf("hub received batches %v, want one batch of 3", len(hub.batches))
	}
}

// N-070: a hub that caps request bodies answers an oversized push 413; the
// spoke halves its batch until pushes fit, and every change still goes out
// once, in order.
func TestPushHalvesItsBatchWhenTheHubSaysTooLarge(t *testing.T) {
	hub := &scriptedPushHub{maxBatch: 30}
	sc := pushTestClient(t, hub, 77)

	if err := sc.pushChanges(t.Context()); err != nil {
		t.Fatalf("pushChanges: %v", err)
	}
	if hub.tooLarge == 0 {
		t.Fatal("test setup: the hub never refused a batch")
	}
	seen := map[string]bool{}
	var order []string
	for _, b := range hub.batches {
		if len(b) > hub.maxBatch {
			t.Errorf("a batch of %d reached the hub", len(b))
		}
		for _, c := range b {
			if seen[c.GUID] {
				t.Errorf("change %s sent twice", c.GUID)
			}
			seen[c.GUID] = true
			order = append(order, c.EntityGUID)
		}
	}
	if len(seen) != 77 {
		t.Errorf("%d changes reached the hub, want 77", len(seen))
	}
	for i := 1; i < len(order); i++ {
		if order[i] < order[i-1] {
			t.Errorf("changes out of order at %d: %s after %s", i, order[i], order[i-1])
			break
		}
	}
	if n, _ := CountUnsentChangesForPeer(sc.peerID, ""); n != 0 {
		t.Errorf("%d changes left pending", n)
	}

}

// A single change bigger than the hub's cap ends the push with an error that
// names the setting to raise, and leaves the change pending.
func TestPushOfOneChangeTooLargeForTheHubSaysWhatToRaise(t *testing.T) {
	hub := &scriptedPushHub{maxBatch: -1} // every push is too large
	sc := pushTestClient(t, hub, 3)

	err := sc.pushChanges(t.Context())
	if err == nil || !strings.Contains(err.Error(), "GONOTES_MAX_BODY_MB") {
		t.Fatalf("pushChanges = %v, want an error naming GONOTES_MAX_BODY_MB", err)
	}
	if n, _ := CountUnsentChangesForPeer(sc.peerID, ""); n != 3 {
		t.Errorf("%d changes pending, want all 3", n)
	}
}
