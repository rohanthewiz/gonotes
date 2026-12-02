package api_test

import (
	"net/http"
	"testing"
	"time"

	"gonotes/models"
)

// compactionCounts pulls data.compaction's before/after counts out of a
// sync-control response.
func compactionCounts(t *testing.T, resp map[string]interface{}) (before, after int) {
	t.Helper()
	data, _ := resp["data"].(map[string]interface{})
	c, _ := data["compaction"].(map[string]interface{})
	if c == nil {
		t.Fatalf("response has no data.compaction: %v", resp)
	}
	return int(c["changes_before"].(float64)), int(c["changes_after"].(float64))
}

// GET and POST /api/v1/sync/control/compact take ?note_guid= to scope the dry
// run and the compaction to one note (N-022). Other notes keep their pending
// changes, an unknown note is a 404, and without the parameter the endpoint
// still compacts the whole log.
func TestSyncControlCompactOneNote(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	ts := newTestServer(t)
	defer ts.cleanup()

	// A spoke: the compact endpoints need a sync client. Nothing here
	// contacts the hub, so its URL never has to answer.
	if _, err := models.NewSyncClient(&models.SyncConfig{
		Enabled: true, HubURL: "http://hub.invalid:8444", Username: "u", Password: "p",
		Interval: time.Minute, Mode: models.SyncModePrompt, PromptAfter: time.Hour,
	}); err != nil {
		t.Fatalf("NewSyncClient: %v", err)
	}
	t.Cleanup(models.ResetSyncClientForTest)

	// Two notes, three pending changes each (a create and two edits).
	for _, guid := range []string{"cn-target", "cn-other"} {
		id, _ := seedLockNote(t, ts, guid, guid)
		for _, title := range []string{"edit one", "edit two"} {
			if status, resp := ts.request("PUT", "/api/v1/notes/"+itoa(id), map[string]interface{}{
				"guid": guid, "title": title,
			}); status != http.StatusOK {
				t.Fatalf("editing %s returned %d: %v", guid, status, resp)
			}
		}
	}

	status, resp := ts.request("GET", "/api/v1/sync/control/compact?note_guid=cn-target", nil)
	if status != http.StatusOK {
		t.Fatalf("scoped preview returned %d: %v", status, resp)
	}
	if b, a := compactionCounts(t, resp); b != 3 || a != 1 {
		t.Errorf("scoped preview = %d → %d, want 3 → 1", b, a)
	}

	status, resp = ts.request("POST", "/api/v1/sync/control/compact?note_guid=cn-target", nil)
	if status != http.StatusOK {
		t.Fatalf("scoped compact returned %d: %v", status, resp)
	}
	if b, a := compactionCounts(t, resp); b != 3 || a != 1 {
		t.Errorf("scoped compact = %d → %d, want 3 → 1", b, a)
	}

	// The other note was left alone: the whole log is now its 3 plus the
	// target's 1.
	_, resp = ts.request("GET", "/api/v1/sync/control/compact", nil)
	if b, a := compactionCounts(t, resp); b != 4 || a != 2 {
		t.Errorf("whole-log preview after the scoped compact = %d → %d, want 4 → 2", b, a)
	}

	for _, method := range []string{"GET", "POST"} {
		if status, resp := ts.request(method, "/api/v1/sync/control/compact?note_guid=no-such-note", nil); status != http.StatusNotFound {
			t.Errorf("%s for an unknown note returned %d, want 404: %v", method, status, resp)
		}
	}

	// No parameter: the whole log, as before.
	status, resp = ts.request("POST", "/api/v1/sync/control/compact", nil)
	if status != http.StatusOK {
		t.Fatalf("whole-log compact returned %d: %v", status, resp)
	}
	if b, a := compactionCounts(t, resp); b != 4 || a != 2 {
		t.Errorf("whole-log compact = %d → %d, want 4 → 2", b, a)
	}
}

// POST /api/v1/sync/control/attention/dismiss clears parked sync items (N-059)
// and answers with the status. Naming half an item is refused, so a client
// bug cannot widen "dismiss this one" into "dismiss everything".
func TestSyncControlDismissAttention(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	ts := newTestServer(t)
	defer ts.cleanup()

	path := "/api/v1/sync/control/attention/dismiss"
	if status, resp := ts.request("POST", path, map[string]interface{}{}); status != http.StatusServiceUnavailable {
		t.Errorf("without a sync client: %d, want 503: %v", status, resp)
	}

	if _, err := models.NewSyncClient(&models.SyncConfig{
		Enabled: true, HubURL: "http://hub.invalid:8444", Username: "u", Password: "p",
		Interval: time.Minute, Mode: models.SyncModePrompt, PromptAfter: time.Hour,
	}); err != nil {
		t.Fatalf("NewSyncClient: %v", err)
	}
	t.Cleanup(models.ResetSyncClientForTest)

	if status, resp := ts.request("POST", path, map[string]interface{}{"entity_type": "note"}); status != http.StatusBadRequest {
		t.Errorf("half-named item: %d, want 400: %v", status, resp)
	}
	status, resp := ts.request("POST", path, map[string]interface{}{"entity_type": "note", "entity_guid": "n-1"})
	if status != http.StatusOK {
		t.Fatalf("dismiss one: %d: %v", status, resp)
	}
	data, _ := resp["data"].(map[string]interface{})
	if n, ok := data["needs_attention"].(float64); !ok || n != 0 {
		t.Errorf("response is not the status with needs_attention 0: %v", resp)
	}
	if status, resp := ts.request("POST", path, nil); status != http.StatusOK {
		t.Errorf("dismiss all: %d: %v", status, resp)
	}
}

// GET /api/v1/sync/control/attention is the full parked list behind
// status.attention (N-088): every item, as an object's items array (empty,
// not null, when there are none), with the title and local note id a UI
// opens a note by, and nothing for a note that is not here.
func TestSyncControlAttentionList(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	ts := newTestServer(t)
	defer ts.cleanup()

	path := "/api/v1/sync/control/attention"
	if status, resp := ts.request("GET", path, nil); status != http.StatusServiceUnavailable {
		t.Errorf("without a sync client: %d, want 503: %v", status, resp)
	}

	if _, err := models.NewSyncClient(&models.SyncConfig{
		Enabled: true, HubURL: "http://hub.invalid:8444", Username: "u", Password: "p",
		Interval: time.Minute, Mode: models.SyncModePrompt, PromptAfter: time.Hour,
	}); err != nil {
		t.Fatalf("NewSyncClient: %v", err)
	}
	t.Cleanup(models.ResetSyncClientForTest)

	items := func() []interface{} {
		t.Helper()
		status, resp := ts.request("GET", path, nil)
		if status != http.StatusOK {
			t.Fatalf("list: %d: %v", status, resp)
		}
		data, _ := resp["data"].(map[string]interface{})
		list, ok := data["items"].([]interface{})
		if !ok {
			t.Fatalf("data.items is not an array: %v", resp)
		}
		return list
	}
	if got := items(); len(got) != 0 {
		t.Errorf("nothing parked, yet the list has %d items", len(got))
	}

	id, _ := seedLockNote(t, ts, "attn-here", "Groceries")
	models.ParkSyncItemForTest(models.SyncIssuePush, "note", "attn-here", "refused in full")
	models.ParkSyncItemForTest(models.SyncIssuePull, "note", "attn-gone", "would not apply")

	got := items()
	if len(got) != 2 {
		t.Fatalf("list has %d items, want 2: %v", len(got), got)
	}
	byGUID := map[string]map[string]interface{}{}
	for _, it := range got {
		m := it.(map[string]interface{})
		byGUID[m["entity_guid"].(string)] = m
	}
	here := byGUID["attn-here"]
	if here["title"] != "Groceries" || here["note_id"] != float64(id) || here["reason"] != "refused in full" ||
		here["direction"] != "push" {
		t.Errorf("parked note that is here = %v, want title, note_id %d, reason and direction", here, id)
	}
	if gone := byGUID["attn-gone"]; gone["title"] != nil || gone["note_id"] != nil {
		t.Errorf("parked note that is not here carries a title or id: %v", gone)
	}

	// Dismissing one takes it off the list.
	if status, resp := ts.request("POST", path+"/dismiss",
		map[string]interface{}{"entity_type": "note", "entity_guid": "attn-here"}); status != http.StatusOK {
		t.Fatalf("dismiss: %d: %v", status, resp)
	}
	if got := items(); len(got) != 1 {
		t.Errorf("after dismissing one, the list has %d items, want 1", len(got))
	}
}
