package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"gonotes/models"

	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/rweb"
	"github.com/rohanthewiz/serr"
)

// ============================================================================
// Sync Control API Handlers
//
// These endpoints power the UI controls for sync: a status indicator,
// an enable/disable toggle, and a "Sync Now" button.
// All require authentication to prevent unauthorized state changes.
//
// Prompt mode (the default — see models/sync_config.go) is what the rest of
// this file exists for. Nothing syncs on its own, so the UI has to be able to
// ask, and these are the four things it needs to do that: read the clock
// (status, which now carries due/pending/mode), act on it (sync-now, which
// can compact on the way), defer it (snooze), and change it (mode).
// ============================================================================

// SyncControlStatus handles GET /api/v1/sync/control/status
// Returns the current state of the sync client for the UI status indicator.
// If sync is not configured (no sync client), returns a disabled state
// rather than an error so the UI can render gracefully.
func SyncControlStatus(ctx rweb.Context) error {
	userGUID := GetCurrentUserGUID(ctx)
	if userGUID == "" {
		return writeError(ctx, http.StatusUnauthorized, "authentication required")
	}

	client := models.GetSyncClient()
	if client == nil {
		// Sync not configured — return a minimal "disabled" status
		// so the UI can hide/disable sync controls
		return writeSuccess(ctx, http.StatusOK, models.SyncClientStatus{
			Enabled:   false,
			Connected: false,
		})
	}

	return writeSuccess(ctx, http.StatusOK, client.GetStatus())
}

// SyncControlToggle handles POST /api/v1/sync/control/toggle
// Enables or disables the sync client at runtime.
// Request body: {"enabled": true} or {"enabled": false}
func SyncControlToggle(ctx rweb.Context) error {
	userGUID := GetCurrentUserGUID(ctx)
	if userGUID == "" {
		return writeError(ctx, http.StatusUnauthorized, "authentication required")
	}

	client := models.GetSyncClient()
	if client == nil {
		return writeError(ctx, http.StatusServiceUnavailable, "sync is not configured")
	}

	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(ctx.Request().Body(), &req); err != nil {
		return writeError(ctx, http.StatusBadRequest, "invalid request body")
	}

	client.SetEnabled(req.Enabled)

	return writeSuccess(ctx, http.StatusOK, client.GetStatus())
}

// SyncControlNow handles POST /api/v1/sync/control/sync-now
// Triggers an immediate sync cycle. Returns 409 Conflict if a sync
// is already in progress to avoid queueing multiple cycles.
//
// Optional request body: {"compact": true} collapses the pending change log
// before the cycle runs. This is the "compact & sync" answer to a prompt —
// one round trip, one decision — and it is a body flag rather than a separate
// endpoint so the UI cannot end up having compacted and then failed to sync.
func SyncControlNow(ctx rweb.Context) error {
	userGUID := GetCurrentUserGUID(ctx)
	if userGUID == "" {
		return writeError(ctx, http.StatusUnauthorized, "authentication required")
	}

	client := models.GetSyncClient()
	if client == nil {
		return writeError(ctx, http.StatusServiceUnavailable, "sync is not configured")
	}

	// An absent or empty body is the ordinary "just sync" call, so a parse
	// failure here is not an error — it is the default.
	var req struct {
		Compact bool `json:"compact"`
	}
	if body := ctx.Request().Body(); len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	if req.Compact {
		res, err := client.Compact()
		if err != nil {
			// Report it, but still sync: the user asked for their changes to
			// go out, and compaction was how they wanted them packed, not
			// whether they wanted them sent.
			logger.LogErr(serr.Wrap(err, "compaction before sync failed"), "user_guid", userGUID)
		} else {
			logger.Info("Compacted before sync",
				"changes_before", res.ChangesBefore, "changes_after", res.ChangesAfter)
		}
	}

	if err := client.SyncNow(); err != nil {
		// Distinguish "already in progress" from other errors
		if err.Error() == "sync already in progress" || err.Error() == "sync is disabled" {
			return writeError(ctx, http.StatusConflict, err.Error())
		}
		return writeError(ctx, http.StatusInternalServerError, serr.Wrap(err, "sync failed").Error())
	}

	return writeSuccess(ctx, http.StatusOK, client.GetStatus())
}

// SyncControlSnooze handles POST /api/v1/sync/control/snooze
// Defers the "sync is due" prompt without syncing.
//
// Request body (optional): {"duration": "30m"}. Omitted, the deferral is the
// configured prompt interval — "not now" meaning "ask me next time you would
// have asked". A zero or negative duration clears the snooze instead, which
// is how a UI un-dismisses a prompt it hid by mistake.
func SyncControlSnooze(ctx rweb.Context) error {
	userGUID := GetCurrentUserGUID(ctx)
	if userGUID == "" {
		return writeError(ctx, http.StatusUnauthorized, "authentication required")
	}

	client := models.GetSyncClient()
	if client == nil {
		return writeError(ctx, http.StatusServiceUnavailable, "sync is not configured")
	}

	var req struct {
		Duration string `json:"duration"`
	}
	if body := ctx.Request().Body(); len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	snooze := client.SnoozeDuration()
	if req.Duration != "" {
		parsed, err := time.ParseDuration(req.Duration)
		if err != nil {
			return writeError(ctx, http.StatusBadRequest,
				"invalid duration, expected a value like '30m' or '2h'")
		}
		snooze = parsed
	}

	client.Snooze(snooze)
	return writeSuccess(ctx, http.StatusOK, client.GetStatus())
}

// SyncControlAttention handles GET /api/v1/sync/control/attention
// Lists every item sync has parked as needing attention, oldest first:
//
//	{"items": [{"direction": "push", "entity_type": "note", "entity_guid": "...",
//	            "title": "...", "note_id": 12, "reason": "...", "updated_at": "..."}, ...]}
//
// The status carries only the first few (status.attention), because every
// open UI polls it every minute; this is the full list, read when someone
// opens it to deal with the items. note_id is present only for a note that
// exists here, and is what a UI opens it by. The list is wrapped in an object
// rather than sent bare so it can gain fields without breaking clients.
func SyncControlAttention(ctx rweb.Context) error {
	userGUID := GetCurrentUserGUID(ctx)
	if userGUID == "" {
		return writeError(ctx, http.StatusUnauthorized, "authentication required")
	}

	client := models.GetSyncClient()
	if client == nil {
		return writeError(ctx, http.StatusServiceUnavailable, "sync is not configured")
	}

	items, err := client.AttentionItems()
	if err != nil {
		logger.LogErr(serr.Wrap(err, "failed to list sync items needing attention"), "sync control error")
		return writeError(ctx, http.StatusInternalServerError, "failed to list items needing attention")
	}
	if items == nil {
		items = []models.SyncIssue{} // an empty list, not null, for the JS
	}
	return writeSuccess(ctx, http.StatusOK, map[string]any{"items": items})
}

// SyncControlUnsynced handles GET /api/v1/sync/control/unsynced: the GUIDs of
// notes with changes not yet delivered to the hub, as {"note_guids": [...]},
// for the list's "Unsynced" filter. 503 when this server does not sync.
func SyncControlUnsynced(ctx rweb.Context) error {
	userGUID := GetCurrentUserGUID(ctx)
	if userGUID == "" {
		return writeError(ctx, http.StatusUnauthorized, "authentication required")
	}
	client := models.GetSyncClient()
	if client == nil {
		return writeError(ctx, http.StatusServiceUnavailable, "sync is not configured")
	}
	guids, err := client.UnsyncedNoteGUIDs()
	if err != nil {
		logger.LogErr(serr.Wrap(err, "failed to list unsynced notes"), "sync control error")
		return writeError(ctx, http.StatusInternalServerError, "failed to list unsynced notes")
	}
	if guids == nil {
		guids = []string{}
	}
	return writeSuccess(ctx, http.StatusOK, map[string]any{"note_guids": guids})
}

// SyncControlDismissAttention handles POST /api/v1/sync/control/attention/dismiss
// Clears items sync has parked as needing attention (status.attention): the
// changes that did not land and could not be repaired automatically.
//
// Request body: {"entity_type": "note", "entity_guid": "..."} for one item,
// or {} for all of them. Naming only one of the two is a 400, so a client bug
// cannot turn "dismiss this one" into "dismiss everything".
//
// Dismissing changes no data on either side. It is the answer to "I have
// seen this and dealt with it (or decided not to)", and the status stops
// reporting the item. An item still being retried or resent is not affected.
// The response is the status after the dismissal.
func SyncControlDismissAttention(ctx rweb.Context) error {
	userGUID := GetCurrentUserGUID(ctx)
	if userGUID == "" {
		return writeError(ctx, http.StatusUnauthorized, "authentication required")
	}

	client := models.GetSyncClient()
	if client == nil {
		return writeError(ctx, http.StatusServiceUnavailable, "sync is not configured")
	}

	var req struct {
		EntityType string `json:"entity_type"`
		EntityGUID string `json:"entity_guid"`
	}
	if body := ctx.Request().Body(); len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return writeError(ctx, http.StatusBadRequest, "invalid JSON body")
		}
	}
	if (req.EntityType == "") != (req.EntityGUID == "") {
		return writeError(ctx, http.StatusBadRequest,
			"name an item with both entity_type and entity_guid, or neither to dismiss all")
	}

	n, err := client.DismissAttention(req.EntityType, req.EntityGUID)
	if err != nil {
		logger.LogErr(serr.Wrap(err, "failed to dismiss sync attention items"), "sync control error")
		return writeError(ctx, http.StatusInternalServerError, "failed to dismiss")
	}
	logger.Info("Dismissed sync items needing attention", "count", n,
		"entity_type", req.EntityType, "entity_guid", req.EntityGUID)
	return writeSuccess(ctx, http.StatusOK, client.GetStatus())
}

// SyncControlMode handles POST /api/v1/sync/control/mode
// Switches between prompt mode (nothing syncs unasked) and auto mode (a cycle
// every interval) at runtime.
//
// Request body: {"mode": "prompt"} or {"mode": "auto"}, optionally with
// {"persist": true} to write GONOTES_SYNC_MODE into config/cfg_files/.env so
// the choice survives a restart.
//
// Persisting is opt-in rather than automatic because the two are genuinely
// different requests: "sync in the background for the rest of this afternoon"
// is not "sync in the background from now on", and only one of them should
// edit a file holding the hub credentials. The response says which mode is now
// live, and whether it was written down.
func SyncControlMode(ctx rweb.Context) error {
	userGUID := GetCurrentUserGUID(ctx)
	if userGUID == "" {
		return writeError(ctx, http.StatusUnauthorized, "authentication required")
	}

	client := models.GetSyncClient()
	if client == nil {
		return writeError(ctx, http.StatusServiceUnavailable, "sync is not configured")
	}

	var req struct {
		Mode    string `json:"mode"`
		Persist bool   `json:"persist"`
	}
	if err := json.Unmarshal(ctx.Request().Body(), &req); err != nil {
		return writeError(ctx, http.StatusBadRequest, "invalid request body")
	}

	mode, err := models.ParseSyncMode(req.Mode)
	if err != nil {
		return writeError(ctx, http.StatusBadRequest, err.Error())
	}
	if req.Mode == "" {
		// ParseSyncMode treats empty as "the default", which is right when
		// reading configuration and wrong here: an empty field in a request
		// body is a caller that forgot to say, not one asking for prompt mode.
		return writeError(ctx, http.StatusBadRequest, "mode is required: 'prompt' or 'auto'")
	}
	if err := client.SetMode(mode); err != nil {
		return writeError(ctx, http.StatusBadRequest, err.Error())
	}

	persisted := false
	if req.Persist {
		if err := setEnvFileValue("GONOTES_SYNC_MODE", string(mode)); err != nil {
			// The live mode already changed, and saying so is more useful than
			// pretending the whole request failed — the caller needs to know
			// which half took.
			logger.LogErr(serr.Wrap(err, "failed to persist sync mode"), "user_guid", userGUID)
			return writeSuccess(ctx, http.StatusOK, map[string]any{
				"status":    client.GetStatus(),
				"persisted": false,
				"warning":   "mode changed for this session, but could not be written to the .env file",
			})
		}
		persisted = true
		logger.Info("Sync mode persisted to env file", "mode", string(mode))
	}

	return writeSuccess(ctx, http.StatusOK, map[string]any{
		"status":    client.GetStatus(),
		"persisted": persisted,
	})
}

// SyncControlCompact handles POST /api/v1/sync/control/compact
// Collapses the pending (unsynced) change log to one change per entity and
// reports what it did.
//
// Offered on its own, separate from sync-now's compact flag, because the two
// answer different questions: this one is "my change log has grown while I
// have been offline and I want it tidied", which is worth being able to do
// while the hub is unreachable — exactly when it accumulates.
//
// ?note_guid=<guid> scopes it to that one note: its pending changes collapse
// and nothing else is touched (models.CompactNotePendingChanges). The
// counts in "compaction" are then that note's. A note that does not exist or
// is not the caller's answers 404.
func SyncControlCompact(ctx rweb.Context) error {
	userGUID := GetCurrentUserGUID(ctx)
	if userGUID == "" {
		return writeError(ctx, http.StatusUnauthorized, "authentication required")
	}

	client := models.GetSyncClient()
	if client == nil {
		return writeError(ctx, http.StatusServiceUnavailable, "sync is not configured")
	}

	var res *models.CompactionResult
	var err error
	if noteGUID := ctx.Request().QueryParam("note_guid"); noteGUID != "" {
		res, err = client.CompactNote(noteGUID, userGUID)
		if errors.Is(err, models.ErrCompactNoteNotFound) {
			return writeError(ctx, http.StatusNotFound, "note not found")
		}
	} else {
		res, err = client.Compact()
	}
	if err != nil {
		logger.LogErr(serr.Wrap(err, "change log compaction failed"), "user_guid", userGUID)
		return writeError(ctx, http.StatusInternalServerError, "failed to compact changes")
	}

	return writeSuccess(ctx, http.StatusOK, map[string]any{
		"compaction": res,
		"status":     client.GetStatus(),
	})
}

// SyncControlCompactPreview handles GET /api/v1/sync/control/compact: what
// POST would do right now, with nothing written. The web banner reads it to
// say how far "Compact" would pack the pending log before the user picks it.
// It takes the same ?note_guid= scope as the POST, with the same 404.
func SyncControlCompactPreview(ctx rweb.Context) error {
	userGUID := GetCurrentUserGUID(ctx)
	if userGUID == "" {
		return writeError(ctx, http.StatusUnauthorized, "authentication required")
	}
	client := models.GetSyncClient()
	if client == nil {
		return writeError(ctx, http.StatusServiceUnavailable, "sync is not configured")
	}
	var res *models.CompactionResult
	var err error
	if noteGUID := ctx.Request().QueryParam("note_guid"); noteGUID != "" {
		res, err = client.PreviewCompactNote(noteGUID, userGUID)
		if errors.Is(err, models.ErrCompactNoteNotFound) {
			return writeError(ctx, http.StatusNotFound, "note not found")
		}
	} else {
		res, err = client.PreviewCompact()
	}
	if err != nil {
		logger.LogErr(serr.Wrap(err, "compaction preview failed"), "user_guid", userGUID)
		return writeError(ctx, http.StatusInternalServerError, "failed to preview compaction")
	}
	return writeSuccess(ctx, http.StatusOK, map[string]any{"compaction": res})
}

// HubCompactRequest is the optional body of POST /api/v1/admin/sync/compact.
// QuietHours defaults to models.DefaultHubCompactQuiet; 0 is allowed and
// means "every entity, however recent".
type HubCompactRequest struct {
	QuietHours *float64 `json:"quiet_hours,omitempty"`
}

// HubCompact handles POST /api/v1/admin/sync/compact
// Collapses the hub's change log (see models.CompactHubChangeLog).
//
// Admin only, because unlike the spoke's compact it is global: it rewrites
// the history every user's spokes read from. It is refused on a spoke (a
// server with a sync client). A spoke's log is its pending tail to one hub,
// and the spoke compactor above is the right tool for that. Hub compaction's
// operation-9 snapshots would drop out of the spoke's pending count, which
// skips operation 9.
func HubCompact(ctx rweb.Context) error {
	if !IsAdmin(ctx) {
		return writeError(ctx, http.StatusForbidden, "admin access required")
	}
	if models.GetSyncClient() != nil {
		return writeError(ctx, http.StatusConflict,
			"this server is a sync spoke; use /api/v1/sync/control/compact")
	}

	quiet := models.DefaultHubCompactQuiet
	if body := ctx.Request().Body(); len(body) > 0 {
		var req HubCompactRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return writeError(ctx, http.StatusBadRequest, "invalid JSON body")
		}
		if req.QuietHours != nil {
			if *req.QuietHours < 0 {
				return writeError(ctx, http.StatusBadRequest, "quiet_hours cannot be negative")
			}
			quiet = time.Duration(*req.QuietHours * float64(time.Hour))
		}
	}

	res, err := models.CompactHubChangeLog(quiet)
	if err != nil {
		logger.LogErr(serr.Wrap(err, "hub change log compaction failed"))
		return writeError(ctx, http.StatusInternalServerError, "failed to compact the hub change log")
	}
	return writeSuccess(ctx, http.StatusOK, map[string]any{
		"compaction":  res,
		"quiet_hours": quiet.Hours(),
	})
}
