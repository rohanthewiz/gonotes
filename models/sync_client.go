package models

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/serr"
)

// ============================================================================
// Sync Client (Phase 4)
//
// The sync client runs as a background goroutine on spoke instances. It
// authenticates with the hub, pulls new changes (with conflict resolution),
// pushes local changes, and periodically verifies consistency via checksums.
//
// WHEN a cycle runs is decided by SyncConfig.Mode:
//
//	prompt (default)   the loop runs no cycles of its own. It keeps the clock
//	                   (Due / DueIn / PendingChanges) that a UI turns into a
//	                   question, and cycles happen when someone answers it —
//	                   SyncNow — or when the process is going away (SyncOnExit).
//	auto               the original timer: a cycle every Interval.
//
// Design decisions:
//   - Single goroutine + mutex: the polling timer and "Sync Now" button both
//     call runSyncCycle protected by syncMu. No channel complexity needed.
//   - stateMu guards the mutable bookkeeping (last sync, last error, backoff,
//     snooze). It has to: the loop writes it while an HTTP status poll or a
//     TUI keystroke reads it, and prompt mode makes those reads frequent
//     rather than incidental.
//   - Exponential backoff: consecutive failures increase wait time up to 5m,
//     reset on success. Prevents hammering a downed hub.
//   - Auth token is cached in memory and persisted to sync_state so the
//     client survives restarts without re-authenticating every time.
//   - Package-level singleton follows the existing var db / var cacheDB pattern.
// ============================================================================

// syncClientInstance is the package-level singleton for the sync client.
// Follows the same pattern as var db and var cacheDB in db.go.
var syncClientInstance *SyncClient

// SyncClient manages the background sync loop between a spoke and hub.
type SyncClient struct {
	config     *SyncConfig
	peerID     string
	authToken  string
	httpClient *http.Client
	syncMu     sync.Mutex  // Prevents concurrent sync cycles
	enabled    atomic.Bool // Runtime toggle for the "enable sync" checkbox
	cancelFunc context.CancelFunc
	inProgress atomic.Bool // True while a sync cycle is running

	// runCtx is the client's lifetime: Start creates it and Stop cancels it.
	// The background loop and SyncNow both run their cycles under it, so
	// Stop aborts a cycle in flight instead of leaving it to run on into
	// the databases closing (N-069). loopDone is closed when the loop
	// goroutine returns, which is what Stop waits for.
	runCtx   context.Context
	loopDone chan struct{}

	// mode is the runtime copy of SyncConfig.Mode, held separately so the UI
	// can flip between prompt and auto without a restart. atomic.Value rather
	// than a stateMu field because the loop reads it on every tick.
	mode atomic.Value // SyncMode

	// stateMu guards everything below it. See the note in the file header.
	stateMu   sync.Mutex
	lastSync  time.Time
	lastError error

	// pushRejected is what the hub refused in the most recent push, and
	// pushRejectedCount how many that was (the slice is capped, the count is
	// not). A cycle that pushed and was partly refused still counts as a
	// successful cycle, so lastError stays nil. What became of each refusal
	// (retried, resent in full, or parked) is in sync_issues, not here.
	pushRejected      []SyncPushRejection
	pushRejectedCount int

	// snoozeUntil suppresses the "sync is due" report until it passes. This is
	// what a UI's "not now" writes: due-ness is derived from lastSync, which a
	// dismissal must not touch (dismissing a prompt is not syncing), so the
	// deferral needs a home of its own.
	snoozeUntil time.Time

	// startedAt anchors due-ness for a spoke that has never synced. Without it
	// a first run is due the instant it starts, which is a prompt before the
	// user has typed anything — the least useful moment to ask.
	startedAt time.Time

	// exitDeclined records that a user has already been asked the exit
	// question and said no. Without it the two halves of "prompt or on exit"
	// contradict each other: the TUI's quit dialog IS the exit prompt, and
	// syncing anyway after someone chose "quit without syncing" would make
	// answering it pointless.
	exitDeclined bool

	// Exponential backoff state — consecutive failures increase wait time.
	// Cap at maxBackoff to avoid indefinitely long pauses. lastFailureAt is
	// when the latest failed cycle ended: the backoff is measured from it.
	consecutiveFailures int
	lastFailureAt       time.Time

	// contentDiffers is the last consistency check's finding that this
	// spoke and the hub hold the same items with different content (N-087).
	contentDiffers bool
}

// maxBackoff caps the exponential backoff to prevent excessively long waits
// between retries when the hub is down for an extended period. An hour: the
// backoff starts at the sync interval (5 minutes by default), and a cap at
// that same 5 minutes, as before, meant it never grew at all.
const maxBackoff = time.Hour

// ErrSyncInProgress is what a cycle reports when another holds the cycle
// lock. It used to be a silent success (nil), so SyncNow and SyncOnExit said
// "synced" over a cycle that was still running (N-069).
var ErrSyncInProgress = errors.New("sync already in progress")

// stopLoopWait bounds how long Stop waits for the background loop to notice
// its context is cancelled. Its cycle's requests carry that context, so this
// is normally milliseconds; the bound only matters if something ignores it.
const stopLoopWait = 10 * time.Second

// exitSyncTimeout bounds the final cycle at shutdown. Long enough for a real
// push over a slow link, short enough that quitting an app never feels hung
// when the hub is simply not there — the changes stay pending either way and
// go out on the next sync.
const exitSyncTimeout = 20 * time.Second

// SyncClientStatus exposes sync state to the UI without leaking internal details.
//
// The second half of the struct is what prompt mode needs a UI to be able to
// render without asking a second question: whether to show the prompt (Due),
// what to say in it (Pending), when it will next appear (DueInSeconds), and
// which of the two options to offer alongside "sync now" (CompactBeforePush
// tells the UI whether compaction is already automatic).
type SyncClientStatus struct {
	Enabled    bool       `json:"enabled"`
	Connected  bool       `json:"connected"` // True if last sync succeeded
	LastSync   *time.Time `json:"last_sync"` // nil if never synced
	InProgress bool       `json:"in_progress"`
	LastError  string     `json:"last_error,omitempty"`
	// ContentDiffers: the last check found the same items here and on the
	// hub with different content (N-087).
	ContentDiffers bool   `json:"content_differs,omitempty"`
	PeerID         string `json:"peer_id"`

	Mode              SyncMode   `json:"mode"`                    // "prompt" or "auto"
	Due               bool       `json:"due"`                     // prompt mode: it is time to ask
	DueInSeconds      int64      `json:"due_in_seconds"`          // seconds until Due (0 when due or in auto mode)
	PromptAfterSecs   int64      `json:"prompt_after_seconds"`    // the configured prompt interval
	Pending           int        `json:"pending_changes"`         // local changes not yet pushed
	SnoozedUntil      *time.Time `json:"snoozed_until,omitempty"` // nil when not snoozed
	CompactBeforePush bool       `json:"compact_before_push"`     // compaction runs automatically on push
	SyncOnExit        bool       `json:"sync_on_exit"`            // a final cycle runs at shutdown

	// PushRejected is how many changes the hub refused in the most recent
	// push, and PushRejections the first few of them with the hub's reasons.
	// Zero and empty after a clean push. A refusal is not by itself a
	// problem any more: most are retried or repaired by a full resend (see
	// sync_issues.go). The three counts below are what is still unresolved.
	PushRejected   int                 `json:"push_rejected"`
	PushRejections []SyncPushRejection `json:"push_rejections,omitempty"`

	// PushRetrying is how many items the hub refused for now, whose changes
	// stay queued and go again next sync. PullRetrying is how many items
	// have a change from the hub that failed to apply and will be pulled
	// again; while it is non-zero, LastError is that failure, not an
	// unreachable hub.
	PushRetrying int `json:"push_retrying"`
	PullRetrying int `json:"pull_retrying"`

	// NeedsAttention is how many items sync could not land or repair on its
	// own, and Attention the first few of them with titles and reasons. They
	// stay until the item syncs cleanly or the user dismisses them
	// (DismissAttention). The whole list is AttentionItems, read on demand
	// rather than carried here, since this status is polled every minute.
	NeedsAttention int         `json:"needs_attention"`
	Attention      []SyncIssue `json:"attention,omitempty"`
}

// Schema for sync_state lives in schema.go (public database only). Keyed
// by hub_url so a spoke could theoretically sync with multiple hubs
// (though the current design assumes one). In practice a spoke gathers a row
// per hub it has ever used, and only the most recently active one speaks for
// its identity; see currentHubState in sync_identity.go.

// NewSyncClient creates and configures a sync client.
// Loads or generates the peer ID from the sync_state table so it remains
// stable across restarts — this is critical for the hub's per-peer change
// tracking to work correctly.
func NewSyncClient(config *SyncConfig) (*SyncClient, error) {
	if err := config.Validate(); err != nil {
		return nil, serr.Wrap(err, "invalid sync config")
	}

	client := &SyncClient{
		config: config,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
	client.enabled.Store(config.Enabled)
	client.mode.Store(config.Mode)
	client.startedAt = time.Now()

	// Load or generate a stable peer ID from the database
	state, err := GetOrCreateSyncState(config.HubURL)
	if err != nil {
		return nil, serr.Wrap(err, "failed to initialize sync state")
	}
	client.peerID = state.PeerID

	// This is now the hub this spoke syncs with, so make its row the current
	// one for identity lookups (see currentHubState) before anything reads
	// them, including the adoption just below. A failure only means an older
	// hub's row may still look current until the first login or cycle stamps
	// this one, so it is logged, not fatal.
	if err := MarkCurrentHub(config.HubURL); err != nil {
		logger.LogErr(err, "failed to mark the configured hub as current")
	}

	// Restore cached auth token if available (avoids unnecessary login on restart)
	if state.AuthToken.Valid && state.AuthToken.String != "" {
		client.authToken = state.AuthToken.String
	}

	// Align the local account with this spoke's hub identity at startup rather
	// than waiting for a cycle. In prompt mode a cycle may not run for hours,
	// and the symptom being fixed — "my synced notes aren't there" — is
	// something the user is looking at right now.
	//
	// The cached-token branch is the upgrade path: a spoke that logged in
	// before sync_state learned to record this holds a week-long token and
	// would otherwise not call login() again until it expired.
	if state.HubUserGUID.Valid && state.HubUserGUID.String != "" {
		client.adoptHubIdentity(state.HubUserGUID.String, state.HubUsername.String)
	} else if client.authToken != "" {
		if guid, username := hubIdentityFromToken(client.authToken); guid != "" {
			client.adoptHubIdentity(guid, username)
		}
	}

	// Restore when this spoke last synced. In auto mode this only sharpened
	// the backoff; in prompt mode it is load-bearing — due-ness is measured
	// from it, and a client that forgot it on every restart would either never
	// prompt (a spoke restarted daily) or prompt on every launch.
	if state.LastSyncAt.Valid {
		client.lastSync = state.LastSyncAt.Time
	}

	syncClientInstance = client
	return client, nil
}

// Mode reports how cycles are currently triggered.
func (sc *SyncClient) Mode() SyncMode {
	if m, ok := sc.mode.Load().(SyncMode); ok && m != "" {
		return m
	}
	return SyncModePrompt
}

// SetMode switches between prompt and auto at runtime. Switching to auto does
// NOT run a cycle immediately — the loop picks it up on its next tick — so a
// user toggling the setting never triggers an upload as a side effect of
// changing a preference.
func (sc *SyncClient) SetMode(mode SyncMode) error {
	if mode != SyncModePrompt && mode != SyncModeAuto {
		return serr.New("invalid sync mode: " + string(mode))
	}
	sc.mode.Store(mode)
	// A mode change answers the question the snooze was deferring, so it
	// clears it: switching to auto makes it moot, and switching back to prompt
	// should ask rather than stay quiet on the strength of an old dismissal.
	sc.stateMu.Lock()
	sc.snoozeUntil = time.Time{}
	sc.stateMu.Unlock()

	logger.Info("Sync mode changed", "mode", string(mode))
	return nil
}

// GetSyncClient returns the package-level sync client instance.
// Returns nil if sync is not configured — callers must nil-check.
func GetSyncClient() *SyncClient {
	return syncClientInstance
}

// ResetSyncClientForTest forgets the package-level sync client. Tests only:
// NewSyncClient installs itself globally, and a client left behind would turn
// every later test's server into a spoke (the sync-control endpoints answer,
// and HubCompact refuses).
func ResetSyncClientForTest() {
	syncClientInstance = nil
}

// Start launches the background sync goroutine.
//
// In auto mode the first cycle runs immediately (passive sync on startup) and
// subsequent cycles run on the configured interval. In prompt mode the
// goroutine still runs — it is what notices a later switch to auto — but it
// syncs nothing until asked.
func (sc *SyncClient) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	sc.cancelFunc = cancel
	sc.runCtx = ctx
	sc.loopDone = make(chan struct{})

	go func() {
		defer close(sc.loopDone)
		sc.syncLoop(ctx)
	}()
	logger.Info("Sync client started",
		"hub_url", sc.config.HubURL,
		"peer_id", sc.peerID,
		"mode", string(sc.Mode()),
		"interval", sc.config.Interval.String(),
		"prompt_after", sc.config.PromptAfter.String(),
	)
}

// Stop shuts down the sync client: it cancels the client's context, which
// aborts any cycle the loop or SyncNow is running, and waits (up to
// stopLoopWait) for the loop goroutine to return. After it returns no cycle
// of the client's own is left touching the databases, so CloseDB can follow.
// SyncOnExit still works after Stop: it runs under its own context.
func (sc *SyncClient) Stop() {
	if sc.cancelFunc != nil {
		sc.cancelFunc()
	}
	if sc.loopDone != nil {
		select {
		case <-sc.loopDone:
		case <-time.After(stopLoopWait):
			logger.Warn("The sync loop did not stop in time; shutting down anyway")
		}
	}
	logger.Info("Sync client stopped")
}

// SyncNow triggers an immediate sync cycle (for the "Sync Now" button, and
// for the answer to a prompt-mode prompt).
// Returns an error if a sync is already in progress.
func (sc *SyncClient) SyncNow() error {
	if !sc.enabled.Load() {
		return serr.New("sync is disabled")
	}
	if sc.inProgress.Load() {
		return ErrSyncInProgress
	}

	// Run synchronously so the caller knows when it completes, under the
	// client's lifetime so that Stop can cut it short at shutdown.
	ctx := sc.runCtx
	if ctx == nil {
		ctx = context.Background() // a client that was never started (tests)
	}
	return sc.runSyncCycle(ctx)
}

// ============================================================================
// Prompt mode: the clock a UI reads
// ============================================================================

// LastSync reports when the last cycle succeeded — zero if this spoke has
// never synced with this hub.
func (sc *SyncClient) LastSync() time.Time {
	sc.stateMu.Lock()
	defer sc.stateMu.Unlock()
	return sc.lastSync
}

// failureCount reports the consecutive-failure count behind stateMu.
func (sc *SyncClient) failureCount() int {
	sc.stateMu.Lock()
	defer sc.stateMu.Unlock()
	return sc.consecutiveFailures
}

// dueSince is the moment due-ness is measured from: the last successful sync,
// or — for a spoke that has never managed one — when this process started.
// Anchoring an unsynced spoke to process start is what keeps a fresh install
// from opening with a prompt.
func (sc *SyncClient) dueSince() time.Time {
	sc.stateMu.Lock()
	defer sc.stateMu.Unlock()
	if sc.lastSync.IsZero() {
		return sc.startedAt
	}
	return sc.lastSync
}

// DueIn reports how long until a sync prompt is owed. Zero means it is owed
// now; a negative value never escapes (it is clamped to zero). In auto mode
// there is no prompt to be owed, so it always reports zero.
func (sc *SyncClient) DueIn() time.Duration {
	if !sc.enabled.Load() || sc.Mode() != SyncModePrompt {
		return 0
	}

	deadline := sc.dueSince().Add(sc.config.PromptAfter)

	// A snooze can only push the deadline out, never pull it in: "ask me
	// later" is a deferral, not a way to be asked sooner than the interval.
	sc.stateMu.Lock()
	snooze := sc.snoozeUntil
	sc.stateMu.Unlock()
	if snooze.After(deadline) {
		deadline = snooze
	}

	remaining := time.Until(deadline)
	if remaining < 0 {
		return 0
	}
	return remaining
}

// Due reports whether a UI should be asking. It is deliberately independent
// of whether anything is pending: a cycle also PULLS, and a spoke that has
// written nothing for two hours may still be two hours behind the hub. What
// is pending shapes the wording of the prompt, not whether it appears — see
// PendingChanges.
func (sc *SyncClient) Due() bool {
	if !sc.enabled.Load() || sc.Mode() != SyncModePrompt {
		return false
	}
	if sc.inProgress.Load() {
		return false // a cycle is already answering the question
	}
	return sc.DueIn() == 0
}

// Snooze defers the prompt by d. A non-positive d clears the snooze instead,
// which is how "ask me again now" is expressed.
func (sc *SyncClient) Snooze(d time.Duration) {
	sc.stateMu.Lock()
	defer sc.stateMu.Unlock()
	if d <= 0 {
		sc.snoozeUntil = time.Time{}
		return
	}
	sc.snoozeUntil = time.Now().Add(d)
}

// DeclineExitSync records that the user was asked at quit time and declined.
// Set by a UI that has already put the question in front of them — the exit
// path must not then do it silently. Cleared by an explicit sync, so a later
// change of mind in the same session is honored.
func (sc *SyncClient) DeclineExitSync() {
	sc.stateMu.Lock()
	defer sc.stateMu.Unlock()
	sc.exitDeclined = true
}

// SnoozeDuration is the deferral a UI gets when it does not name one: the
// same interval as the prompt itself, so "not now" means "ask me next time
// you would have asked".
func (sc *SyncClient) SnoozeDuration() time.Duration {
	return sc.config.PromptAfter
}

// PendingChanges counts the local changes waiting to be pushed. Errors are
// swallowed into 0 — this feeds a status line, and a count that cannot be
// read is not worth failing a status poll over. The error is returned too, so
// a caller that cares can log it.
//
// A full-snapshot resend the hub is owed counts as one pending change: it is
// not a row in the change log, but it is something the next push must send,
// and the exit sync decides whether to run from this count.
func (sc *SyncClient) PendingChanges() (int, error) {
	n, err := CountUnsentChangesForPeer(sc.peerID, "")
	if err != nil {
		return 0, serr.Wrap(err, "failed to count pending sync changes")
	}
	resends, err := ListSyncIssues(sc.peerID, SyncIssuePush, SyncIssueResend)
	if err != nil {
		return n, serr.Wrap(err, "failed to count queued resends")
	}
	return n + len(resends), nil
}

// Compact collapses the pending change log for this spoke's peer id. It is
// the explicit form of the same work GONOTES_SYNC_COMPACT does before every
// push, exposed so a UI can offer it as a choice at the moment the user is
// being asked to sync — which is exactly when a long unsynced log exists and
// the user is in a position to say what should happen to it.
func (sc *SyncClient) Compact() (*CompactionResult, error) {
	return CompactPendingChanges(sc.peerID, "")
}

// PreviewCompact is Compact without the writes: what compacting now would
// save (see PreviewCompaction).
func (sc *SyncClient) PreviewCompact() (*CompactionResult, error) {
	return PreviewCompaction(sc.peerID, "")
}

// CompactNote is Compact scoped to one note (see CompactNotePendingChanges).
// Unlike Compact it takes the caller's userGUID: it names a note, so the note
// must be the caller's, even on a spoke that several local accounts share.
func (sc *SyncClient) CompactNote(noteGUID, userGUID string) (*CompactionResult, error) {
	return CompactNotePendingChanges(sc.peerID, userGUID, noteGUID)
}

// PreviewCompactNote is CompactNote without the writes.
func (sc *SyncClient) PreviewCompactNote(noteGUID, userGUID string) (*CompactionResult, error) {
	return PreviewNoteCompaction(sc.peerID, userGUID, noteGUID)
}

// SyncOnExit runs the final cycle during shutdown, if one is warranted.
//
// This is the half of "prompt or on exit" that needs nobody present: a
// headless server stopping, a TUI whose user has answered the quit dialog, an
// app being quit. It is best-effort and bounded — a shutdown must not hang on
// a hub that has gone away — and it reports whether a cycle actually ran so a
// caller can say so.
func (sc *SyncClient) SyncOnExit(ctx context.Context) (ran bool, err error) {
	if !sc.config.SyncOnExit || !sc.enabled.Load() {
		return false, nil
	}

	sc.stateMu.Lock()
	declined := sc.exitDeclined
	sc.stateMu.Unlock()
	if declined {
		return false, nil
	}

	// Nothing pending and nothing overdue means the exit cycle would be a
	// round trip to confirm what is already true. A pull is still worth
	// running when the spoke is past its prompt interval, which is why this
	// is not simply "pending == 0, skip".
	pending, countErr := sc.PendingChanges()
	if countErr != nil {
		logger.LogErr(countErr, "could not count pending changes for exit sync")
	}
	if pending == 0 && sc.Mode() == SyncModePrompt && sc.DueIn() > 0 {
		return false, nil
	}

	// Already told to stop waiting (a second interrupt): starting a cycle
	// only to have its first request cancelled says nothing useful.
	if err := ctx.Err(); err != nil {
		return false, serr.Wrap(err, "exit sync skipped: shutdown was interrupted")
	}

	ctx, cancel := context.WithTimeout(ctx, exitSyncTimeout)
	defer cancel()

	// Wait for a cycle already running (a "Sync now" from a request, or the
	// loop's) rather than skipping: skipping reported success over a cycle
	// that went on running while the databases closed (N-069). The wait
	// shares the exit sync's time budget, and a second interrupt, which the
	// caller turns into ctx being cancelled, ends it.
	if !sc.lockCycle(ctx) {
		return false, serr.New("a sync cycle was still running when the exit sync stopped waiting for it")
	}
	defer sc.syncMu.Unlock()

	logger.Info("Running final sync before exit", "pending_changes", pending)
	if err := sc.runSyncCycleLocked(ctx); err != nil {
		return true, serr.Wrap(err, "exit sync failed")
	}
	return true, nil
}

// lockCycle takes the cycle lock, waiting for a running cycle to finish, and
// reports false if ctx ends first. sync.Mutex has no timed Lock, so it polls
// TryLock; the wait is short and rare (only at exit), so the poll costs
// nothing that matters.
func (sc *SyncClient) lockCycle(ctx context.Context) bool {
	const poll = 50 * time.Millisecond
	for !sc.syncMu.TryLock() {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(poll):
		}
	}
	return true
}

// SetEnabled toggles sync on/off at runtime (for the UI checkbox).
func (sc *SyncClient) SetEnabled(enabled bool) {
	sc.enabled.Store(enabled)
	logger.Info("Sync client toggled", "enabled", enabled)
}

// IsEnabled returns whether sync is currently active.
func (sc *SyncClient) IsEnabled() bool {
	return sc.enabled.Load()
}

// GetStatus returns the current sync state for UI display.
//
// The snapshot is taken under stateMu in one go rather than field by field:
// a status that says "due in 0s" beside "last synced just now" is a lie
// assembled from two moments, and prompt mode puts this in front of a user
// deciding whether to act.
func (sc *SyncClient) GetStatus() *SyncClientStatus {
	sc.stateMu.Lock()
	lastSync := sc.lastSync
	lastErr := sc.lastError
	failures := sc.consecutiveFailures
	snooze := sc.snoozeUntil
	rejectedCount := sc.pushRejectedCount
	rejections := append([]SyncPushRejection(nil), sc.pushRejected...)
	contentDiffers := sc.contentDiffers
	sc.stateMu.Unlock()

	status := &SyncClientStatus{
		Enabled:    sc.enabled.Load(),
		Connected:  failures == 0 && !lastSync.IsZero(),
		InProgress: sc.inProgress.Load(),
		PeerID:     sc.peerID,

		Mode:              sc.Mode(),
		Due:               sc.Due(),
		DueInSeconds:      int64(sc.DueIn().Seconds()),
		PromptAfterSecs:   int64(sc.config.PromptAfter.Seconds()),
		CompactBeforePush: sc.config.CompactBeforePush,
		SyncOnExit:        sc.config.SyncOnExit,

		PushRejected:   rejectedCount,
		PushRejections: rejections,
		ContentDiffers: contentDiffers,
	}
	if !lastSync.IsZero() {
		status.LastSync = &lastSync
	}
	if lastErr != nil {
		status.LastError = lastErr.Error()
	}
	if snooze.After(time.Now()) {
		status.SnoozedUntil = &snooze
	}
	if pending, err := sc.PendingChanges(); err == nil {
		status.Pending = pending
	} else {
		logger.LogErr(err, "failed to count pending changes for sync status")
	}
	sc.addIssuesToStatus(status)
	return status
}

// addIssuesToStatus fills the unresolved-issue counts and the first few
// attention items. One read of sync_issues serves all of it; titles are
// looked up only for the attention items shown.
func (sc *SyncClient) addIssuesToStatus(status *SyncClientStatus) {
	issues, err := ListSyncIssues(sc.peerID, "", "")
	if err != nil {
		logger.LogErr(err, "failed to read sync issues for sync status")
		return
	}
	var attention []SyncIssue
	for _, is := range issues {
		switch {
		case is.State == SyncIssueAttention:
			status.NeedsAttention++
			if len(attention) < maxRecordedRejections {
				attention = append(attention, is)
			}
		case is.State == SyncIssueRetry && is.Direction == SyncIssuePush:
			status.PushRetrying++
		case is.State == SyncIssueRetry && is.Direction == SyncIssuePull:
			status.PullRetrying++
		}
	}
	status.Attention = withSyncIssueTitles(attention)
}

// AttentionItems returns every item parked in the attention state, oldest
// first, with titles and note ids for display (ListSyncAttention). This is
// what the web sync panel's and the TUI's review lists show.
func (sc *SyncClient) AttentionItems() ([]SyncIssue, error) {
	return ListSyncAttention(sc.peerID)
}

// DismissAttention clears items parked in the attention state: all of them
// when entityType and entityGUID are empty, otherwise that one item. It
// reports how many were cleared. Dismissing changes nothing on either side;
// it only stops the status from reporting the item.
func (sc *SyncClient) DismissAttention(entityType, entityGUID string) (int, error) {
	return DismissSyncAttention(sc.peerID, entityType, entityGUID)
}

// syncLoop is the background goroutine that runs sync cycles on a timer.
//
// The tick is a poll of the world rather than the schedule itself: it fires
// often enough to notice a runtime mode change or a lifted backoff, and each
// firing decides for itself whether a cycle is owed. That indirection is what
// lets prompt mode and auto mode share one goroutine — and what lets a user
// switch between them without a restart.
//
//	tick ──► enabled?  ──no──► wait
//	          │yes
//	          ▼
//	         mode==auto? ──no──► wait   (prompt mode syncs only when asked)
//	          │yes
//	          ▼
//	         interval elapsed and backoff clear? ──no──► wait
//	          │yes
//	          ▼
//	         runSyncCycle
func (sc *SyncClient) syncLoop(ctx context.Context) {
	// The startup cycle belongs to auto mode alone. In prompt mode it would be
	// the one thing the mode exists to prevent: a push nobody asked for, at
	// the moment of launch.
	if sc.enabled.Load() && sc.Mode() == SyncModeAuto {
		if err := sc.runSyncCycle(ctx); err != nil && !errors.Is(err, ErrSyncInProgress) {
			logger.LogErr(err, "initial sync cycle failed")
		}
	}

	ticker := time.NewTicker(sc.tickInterval())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !sc.enabled.Load() || sc.Mode() != SyncModeAuto {
				continue
			}

			// The tick can be finer than the configured interval, so elapsed
			// time — not "a tick happened" — is what makes a cycle due.
			//
			// After a failure, the wait is the backoff measured from that
			// failure (N-087). It was measured from the last SUCCESS, which a
			// down hub pushes ever further back, so the check always passed:
			// the backoff never delayed anything, and a hub that was down got
			// a cycle every tick while a healthy one got one per interval.
			if !sc.cycleDue(time.Now()) {
				continue
			}

			// A cycle already running (a "Sync now") is not a failure.
			if err := sc.runSyncCycle(ctx); err != nil && !errors.Is(err, ErrSyncInProgress) {
				logger.LogErr(err, "sync cycle failed",
					"consecutive_failures", sc.failureCount(),
				)
			}
		}
	}
}

// tickInterval is how often the loop wakes to re-decide. It tracks the
// configured interval but never coarser than a minute — otherwise a spoke
// configured with a 6h auto interval would take up to 6h to notice that the
// user just switched it to prompt mode — and never finer than 10s.
func (sc *SyncClient) tickInterval() time.Duration {
	t := sc.config.Interval
	if t > time.Minute {
		t = time.Minute
	}
	if t < 10*time.Second {
		t = 10 * time.Second
	}
	return t
}

// runSyncCycle executes one full sync cycle: health → auth → pull → push → verify.
// Protected by syncMu to prevent the timer and SyncNow from racing.
func (sc *SyncClient) runSyncCycle(ctx context.Context) error {
	if !sc.syncMu.TryLock() {
		return ErrSyncInProgress // another cycle is running; this one is not run
	}
	defer sc.syncMu.Unlock()
	return sc.runSyncCycleLocked(ctx)
}

// runSyncCycleLocked is the cycle itself; the caller holds syncMu.
func (sc *SyncClient) runSyncCycleLocked(ctx context.Context) error {
	sc.inProgress.Store(true)
	defer sc.inProgress.Store(false)

	// Step 1: Health check — verify hub is reachable before doing real work
	if err := sc.healthCheck(ctx); err != nil {
		sc.recordFailure(err)
		return serr.Wrap(err, "hub health check failed")
	}

	// Step 2: Authenticate (or reuse cached token)
	if err := sc.authenticate(ctx); err != nil {
		sc.recordFailure(err)
		return serr.Wrap(err, "authentication failed")
	}

	// Step 3: Pull changes from hub (with conflict resolution)
	if err := sc.pullChanges(ctx); err != nil {
		sc.recordFailure(err)
		return serr.Wrap(err, "pull changes failed")
	}

	// Step 4: Push local changes to hub
	if err := sc.pushChanges(ctx); err != nil {
		sc.recordFailure(err)
		return serr.Wrap(err, "push changes failed")
	}

	// Step 4b: pulled changes parked only because local edits were waiting
	// can be repaired now that the edits have gone out (advisory, logged).
	sc.retryPullsParkedForLocalEdits(ctx)

	// Step 5: Verify consistency (advisory — mismatch is logged, not fatal)
	if err := sc.verifyConsistency(ctx); err != nil {
		logger.LogErr(err, "consistency verification failed (advisory)")
	}

	// Success — reset backoff and record timestamps. Clearing the snooze here
	// matters in prompt mode: the deferral was of a question that has now been
	// answered, and leaving it set would suppress the NEXT prompt too.
	sc.stateMu.Lock()
	sc.consecutiveFailures = 0
	sc.lastError = nil
	sc.lastSync = time.Now()
	sc.snoozeUntil = time.Time{}
	sc.exitDeclined = false
	sc.stateMu.Unlock()

	if err := UpdateSyncTimestamps(sc.config.HubURL); err != nil {
		logger.LogErr(err, "failed to persist sync timestamps")
	}

	logger.Info("Sync cycle completed successfully", "peer_id", sc.peerID)
	return nil
}

// healthCheck pings the hub's health endpoint to verify connectivity.
func (sc *SyncClient) healthCheck(ctx context.Context) error {
	url := sc.config.HubURL + "/api/v1/health"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return serr.Wrap(err, "failed to create health check request")
	}

	resp, err := sc.httpClient.Do(req)
	if err != nil {
		return serr.Wrap(err, "health check request failed")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return serr.New(fmt.Sprintf("health check returned status %d", resp.StatusCode))
	}
	return nil
}

// authenticate obtains a JWT from the hub. Reuses the cached token if it's
// still valid (determined by trying authenticated requests first and falling
// back to login on 401).
//
// If login fails and an invite token is configured, the client will
// auto-register on the hub first, then retry login. This enables hands-free
// spoke onboarding: set env vars and start — the first sync cycle handles
// registration automatically.
func (sc *SyncClient) authenticate(ctx context.Context) error {
	// If we have a cached token, try it first — tokens last 7 days,
	// so most of the time this saves a round trip
	if sc.authToken != "" {
		return nil // Will re-auth on 401 during pull/push
	}

	err := sc.login(ctx)
	if err == nil {
		return nil
	}

	// Login failed — if we have an invite token, try auto-registering
	if sc.config.InviteToken != "" {
		logger.Info("Login failed, attempting auto-registration with invite token")
		if regErr := sc.registerWithInviteToken(ctx); regErr != nil {
			return serr.Wrap(regErr, "auto-registration failed (original login error: "+err.Error()+")")
		}
		// Registration succeeded — now login with the new credentials
		return sc.login(ctx)
	}

	return err
}

// login posts credentials to the hub's auth endpoint and caches the JWT.
func (sc *SyncClient) login(ctx context.Context) error {
	url := sc.config.HubURL + "/api/v1/auth/login"

	body, err := json.Marshal(map[string]string{
		"username": sc.config.Username,
		"password": sc.config.Password,
	})
	if err != nil {
		return serr.Wrap(err, "failed to marshal login request")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return serr.Wrap(err, "failed to create login request")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := sc.httpClient.Do(req)
	if err != nil {
		return serr.Wrap(err, "login request failed")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return serr.New(fmt.Sprintf("login failed with status %d", resp.StatusCode))
	}

	// The login endpoint returns APIResponse { success, data: { user, token } }.
	// The user half was previously discarded; it carries the GUID this hub
	// stamps onto every change it sends us, which is the identity the local
	// account has to share to be able to see them.
	var apiResp struct {
		Success bool `json:"success"`
		Data    struct {
			Token string `json:"token"`
			User  struct {
				GUID     string `json:"guid"`
				Username string `json:"username"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return serr.Wrap(err, "failed to decode login response")
	}
	if !apiResp.Success || apiResp.Data.Token == "" {
		return serr.New("login response missing token")
	}

	sc.authToken = apiResp.Data.Token

	// Persist token for reuse across restarts
	if err := UpdateSyncAuthToken(sc.config.HubURL, sc.authToken); err != nil {
		logger.LogErr(err, "failed to persist auth token")
	}

	sc.adoptHubIdentity(apiResp.Data.User.GUID, apiResp.Data.User.Username)

	return nil
}

// adoptHubIdentity records the hub account this spoke authenticated as and
// aligns the matching local account with it.
//
// Failures here are logged, never returned: this is a repair that makes
// synced notes visible locally, and a spoke that cannot perform it should
// still sync. Refusing to log in because ownership could not be realigned
// would trade a display problem for a total outage.
func (sc *SyncClient) adoptHubIdentity(hubUserGUID, hubUsername string) {
	if hubUserGUID == "" {
		return
	}
	// Fall back to the configured sync username: a hub that answers without
	// echoing the username still told us the GUID, and the name we logged in
	// with is the same name.
	if hubUsername == "" {
		hubUsername = sc.config.Username
	}

	if err := RecordHubIdentity(sc.config.HubURL, hubUserGUID, hubUsername); err != nil {
		logger.LogErr(err, "failed to record hub user identity")
		return
	}
	if _, err := ReconcileHubUserGUID(hubUserGUID, hubUsername); err != nil {
		logger.LogErr(err, "failed to align the local user with its hub identity",
			"username", hubUsername)
	}
	// Repair rows an earlier pull created under nobody; see
	// AdoptOrphanedSyncedRows and pulledChangeOwner.
	if n, err := AdoptOrphanedSyncedRows(hubUserGUID); err != nil {
		logger.LogErr(err, "failed to give ownerless synced rows to the hub account")
	} else if n > 0 {
		logger.Info("Gave notes and categories that sync had created with no owner to the sync account",
			"rows", n, "username", hubUsername)
	}
}

// UnsyncedNoteGUIDs lists the notes this spoke still owes the hub something
// for: an edit of its own not yet delivered (relay rows, which record changes
// it received, do not count), or a push issue still being worked (a retry or
// a queued full resend). It backs the web list's "Unsynced" filter (N-076),
// which used to light up and filter nothing.
//
// Parked items (attention) are not included: sync has stopped trying them,
// and they are listed under the sync panel's "Could not be synced" instead.
func (sc *SyncClient) UnsyncedNoteGUIDs() ([]string, error) {
	changes, err := GetUnsentChangesForPeer(sc.peerID, "", 0)
	if err != nil {
		return nil, serr.Wrap(err, "failed to read unsent note changes")
	}
	seen := map[string]bool{}
	var out []string
	add := func(guid string) {
		if !seen[guid] {
			seen[guid] = true
			out = append(out, guid)
		}
	}
	for _, c := range changes {
		if c.Operation != OperationSync {
			add(c.NoteGUID)
		}
	}
	issues, err := ListSyncIssues(sc.peerID, SyncIssuePush, "")
	if err != nil {
		return nil, err
	}
	for _, is := range issues {
		if is.EntityType == "note" && is.State != SyncIssueAttention {
			add(is.EntityGUID)
		}
	}
	return out, nil
}

// pulledChangeOwner is the user every change pulled from the hub is applied
// as: the hub account this spoke logged in as, or "" when none is recorded
// (then the change's own user is kept).
//
// The hub serves a spoke only its own account's changes (the pull query
// filters on the authenticated user), so this is always the right owner. The
// change's user field is not: the hub records relays, compacted snapshots
// and its own category edits with no user, and a spoke that created an item
// from such a change filed it under nobody (N-064). This mirrors the hub's
// push handler, which stamps every pushed change with the authenticated user
// whatever the spoke put there (ApplyPushedChanges).
func (sc *SyncClient) pulledChangeOwner() string {
	guid, err := hubUserGUIDFor(sc.config.HubURL)
	if err != nil {
		logger.LogErr(err, "failed to read the hub account for pulled changes")
	}
	return guid
}

// registerWithInviteToken sends a registration request to the hub using the
// configured invite token. Called automatically when login fails and an invite
// token is available — enables zero-touch spoke onboarding.
func (sc *SyncClient) registerWithInviteToken(ctx context.Context) error {
	url := sc.config.HubURL + "/api/v1/auth/register"

	body, err := json.Marshal(map[string]string{
		"username":     sc.config.Username,
		"password":     sc.config.Password,
		"invite_token": sc.config.InviteToken,
	})
	if err != nil {
		return serr.Wrap(err, "failed to marshal registration request")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return serr.Wrap(err, "failed to create registration request")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := sc.httpClient.Do(req)
	if err != nil {
		return serr.Wrap(err, "registration request failed")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return serr.New(fmt.Sprintf("registration failed with status %d", resp.StatusCode))
	}

	logger.Info("Auto-registered on hub with invite token", "username", sc.config.Username)
	return nil
}

// doAuthenticatedRequest sends an HTTP request with the cached JWT.
// On 401, it re-authenticates once and retries. This handles token expiry
// transparently so callers don't need retry logic.
func (sc *SyncClient) doAuthenticatedRequest(ctx context.Context, method, url string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, serr.Wrap(err, "failed to create request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sc.authToken)

	resp, err := sc.httpClient.Do(req)
	if err != nil {
		return nil, serr.Wrap(err, "request failed")
	}

	// On 401, re-authenticate once and retry
	if resp.StatusCode == http.StatusUnauthorized {
		resp.Body.Close()

		if err := sc.login(ctx); err != nil {
			return nil, serr.Wrap(err, "re-authentication failed after 401")
		}

		// Rebuild request with new token. The first attempt read the body to
		// its end, so it is rewound first: without that the retry carried an
		// empty body, and a push retried after a token expiry reached the hub
		// as a request with no changes in it. Every caller passes a
		// bytes.Reader or nil; a non-seekable body cannot be replayed and is
		// refused rather than sent empty.
		if body != nil {
			seeker, ok := body.(io.Seeker)
			if !ok {
				return nil, serr.New("cannot retry a request whose body cannot be rewound")
			}
			if _, err := seeker.Seek(0, io.SeekStart); err != nil {
				return nil, serr.Wrap(err, "failed to rewind request body for retry")
			}
		}
		req, err = http.NewRequestWithContext(ctx, method, url, body)
		if err != nil {
			return nil, serr.Wrap(err, "failed to create retry request")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+sc.authToken)

		resp, err = sc.httpClient.Do(req)
		if err != nil {
			return nil, serr.Wrap(err, "retry request failed")
		}
	}

	return resp, nil
}

// pullChanges fetches unsynced changes from the hub and applies them locally.
// Pulls in batches (has_more pagination) until all changes are consumed.
// Each change is checked for conflicts before application.
//
// Pulls ask for acknowledged delivery (see sync_pull_ack.go): the hub holds
// each page until the next pull names its last change, so a page this process
// dies holding is served again instead of being lost. Each pull acknowledges
// the page before it, which means the last page needs one more pull, the
// closing pull, which normally comes back empty.
//
// The acknowledgement lives only in memory, unlike the mobile spoke's, which
// is stored with the page. A process that dies mid-cycle, before its closing
// pull, therefore re-pulls the last page it applied when it next syncs. That
// is safe here because ApplyIncomingSyncChange skips a change whose GUID it
// has recorded, and the cost is one page, once. The only trace is a second
// sync_conflicts row for a change in that page that lost to a local edit.
//
// Against a hub that predates acknowledged delivery the page comes back
// without Delivery set, already marked, and the loop ends on has_more as it
// always did.
//
// A change that fails to apply is settled by whether trying again can help
// (see sync_refusal.go and sync_issues.go):
//
//	transient, page held, under maxSyncAttempts
//	    stop here and fail the cycle. The page is not acknowledged, so the
//	    hub serves it again next cycle; the changes before this one were
//	    applied and are skipped by GUID when it comes back, and nothing after
//	    it is applied out of order in the meantime.
//	anything else
//	    the page is acknowledged as before, and the item is repaired from the
//	    hub's full copy of it, or parked for attention (repairPulledChange).
//
// A page marked on serve (an older hub) is never served again, so a transient
// failure on one is settled the second way at once: waiting for a retry that
// cannot come would only leave the item behind.
func (sc *SyncClient) pullChanges(ctx context.Context) error {
	var ackGUID, ackSum string // the page this cycle last applied; empty before the first

	// Items with an unresolved pull issue, so that one landing can clear it
	// without a lookup per applied change. A failed read only means a stale
	// issue lingers until the next cycle.
	pullIssues := map[string]bool{}
	owner := sc.pulledChangeOwner() // read once: the login before this pull recorded it
	if open, err := ListSyncIssues(sc.peerID, SyncIssuePull, ""); err != nil {
		logger.LogErr(err, "failed to read open pull issues")
	} else {
		for _, is := range open {
			pullIssues[syncIssueKey(is.EntityType, is.EntityGUID)] = true
		}
	}

	for {
		q := url.Values{
			"peer_id":  {sc.peerID},
			"limit":    {"100"},
			"delivery": {PullDeliveryAck},
		}
		if ackGUID != "" {
			q.Set("ack", ackGUID)
			q.Set("ack_sum", ackSum)
		}
		pullURL := sc.config.HubURL + "/api/v1/sync/pull?" + q.Encode()
		resp, err := sc.doAuthenticatedRequest(ctx, http.MethodGet, pullURL, nil)
		if err != nil {
			return serr.Wrap(err, "pull request failed")
		}

		var apiResp struct {
			Success bool             `json:"success"`
			Data    SyncPullResponse `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
			resp.Body.Close()
			return serr.Wrap(err, "failed to decode pull response")
		}
		resp.Body.Close()

		if !apiResp.Success {
			return serr.New("pull request returned success=false")
		}

		changes := apiResp.Data.Changes
		if len(changes) == 0 {
			break // drained; with a held page this was the closing pull
		}

		guids := make([]string, len(changes))
		for i, ch := range changes {
			guids[i] = ch.GUID
		}
		pageGUID, pageSum := changes[len(changes)-1].GUID, PullPageSum(guids)
		if pageGUID == ackGUID && pageSum == ackSum {
			// The page just acknowledged came back unchanged, so the hub did
			// not take the acknowledgement. A mismatch would have re-cut a
			// different page. Pulling again would loop on the same answer.
			return serr.New("hub served an acknowledged page again", "ack", ackGUID)
		}

		hasMore := apiResp.Data.HasMore
		held := apiResp.Data.Delivery == PullDeliveryAck

		// Apply each change with conflict detection
		for _, change := range changes {
			if owner != "" {
				change.User = owner
			}
			key := syncIssueKey(change.EntityType, change.EntityGUID)
			err := sc.applyChangeWithConflictDetection(change)
			if err == nil {
				if pullIssues[key] {
					// The item is taking changes from the hub again.
					if derr := deleteSyncIssue(sc.peerID, SyncIssuePull, change.EntityType, change.EntityGUID); derr != nil {
						logger.LogErr(derr, "failed to clear a resolved pull issue")
					}
					delete(pullIssues, key)
				}
				continue
			}

			logger.LogErr(err, "failed to apply pulled change",
				"change_guid", change.GUID,
				"entity_type", change.EntityType,
				"entity_guid", change.EntityGUID,
				"permanent", boolStr(IsPermanentApplyError(err)),
			)
			if !IsPermanentApplyError(err) && held {
				attempts, rerr := recordSyncRetry(sc.peerID, SyncIssuePull,
					change.EntityType, change.EntityGUID, change.GUID, err.Error())
				if rerr == nil && attempts < maxSyncAttempts {
					return serr.Wrap(err, "a change from the hub could not be applied; it will be pulled again next sync",
						"change_guid", change.GUID, "attempt", strconv.Itoa(attempts))
				}
				// Out of attempts, or they cannot be counted (and so not
				// capped): settled like a permanent failure, below.
			}
			if rerr := sc.repairPulledChange(ctx, change, err); rerr != nil {
				return rerr // the context ended mid-repair: leave the page unacknowledged
			}
			pullIssues[key] = true // repaired or parked; a later change may still clear it
		}

		logger.Info("Pulled changes from hub",
			"count", len(changes),
			"has_more", hasMore,
			"held_for_ack", held,
		)

		// Applied, so this is the page the next pull acknowledges. A change
		// that failed to apply above is acknowledged too only once it has
		// been settled for good (repaired or parked): re-pulling a change
		// that fails deterministically would only fail again.
		ackGUID, ackSum = pageGUID, pageSum

		// A page marked on serve (an older hub) needs no acknowledgement, so
		// has_more alone decides. A held page always needs one more pull.
		if !held && !hasMore {
			break
		}
	}

	return nil
}

// repairPulledChange settles a pulled change that will not apply by being
// pulled again: it brings the item level with the hub by applying the hub's
// full copy of it, or, when that is not safe or does not work, parks it for
// attention.
//
// It is not safe while this spoke owes the hub something for the item (an
// unsent edit of its own, or a queued resend). The hub's copy lacks that
// edit, so applying it would put this spoke's copy out of step with the
// change it is about to push, and which of the two should win is a person's
// call, not sync's.
//
// It returns an error only when the context ended before the item could be
// settled (the exit sync's timeout, say). Parking the item then would blame
// it for the clock, so the caller stops instead, leaving the page
// unacknowledged for the next cycle.
func (sc *SyncClient) repairPulledChange(ctx context.Context, change SyncChange, applyErr error) error {
	reason := applyErr.Error()

	owed, err := hasUnsentLocalChanges(sc.peerID, change.EntityType, change.EntityGUID)
	if err != nil {
		setSyncAttention(sc.peerID, SyncIssuePull, change.EntityType, change.EntityGUID, change.GUID,
			reason+"; could not check for local edits before repairing: "+err.Error())
		return nil
	}
	if owed {
		// Parked with a reason retryPullsParkedForLocalEdits recognises: once
		// the edits have gone out, the hub's copy holds them, and the repair
		// is safe again.
		setSyncAttention(sc.peerID, SyncIssuePull, change.EntityType, change.EntityGUID, change.GUID,
			reason+"; "+reasonLocalEditsWaiting)
		return nil
	}

	if err := sc.applyHubSnapshot(ctx, change.EntityType, change.EntityGUID); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return serr.Wrap(ctxErr, "pull stopped while repairing a change from the hub",
				"change_guid", change.GUID)
		}
		setSyncAttention(sc.peerID, SyncIssuePull, change.EntityType, change.EntityGUID, change.GUID,
			reason+"; the hub's full copy could not be applied either: "+err.Error())
		return nil
	}
	if err := deleteSyncIssue(sc.peerID, SyncIssuePull, change.EntityType, change.EntityGUID); err != nil {
		logger.LogErr(err, "failed to clear a pull issue after repairing it")
	}
	logger.Info("Repaired an item from the hub's full copy after a pulled change to it would not apply",
		"entity_type", change.EntityType, "entity_guid", change.EntityGUID, "change_guid", change.GUID)
	return nil
}

// reasonLocalEditsWaiting ends the reason of a pulled change parked because
// the item had local edits waiting to go out (repairPulledChange). It is how
// retryPullsParkedForLocalEdits tells those apart from items whose repair
// was tried and failed, which it leaves alone.
const reasonLocalEditsWaiting = "not repaired from the hub's copy because this item has local edits waiting to sync"

// retryPullsParkedForLocalEdits repairs pulled changes that were parked only
// because the item had local edits waiting, once those edits have gone out.
//
// Parking was right at the time: the hub's copy lacked the local edits, so
// applying it would have put this copy out of step with what was about to
// be pushed. After the push the hub's copy holds them, and applying it is
// the same repair repairPulledChange makes for an item with nothing owed.
// Without this the item stayed parked until a later hub change to it
// happened to apply, or someone dismissed it (N-089).
//
// It runs after a cycle's push. An item that still owes the hub something
// (a refused edit being retried, a queued resend) is skipped until it
// doesn't. A repair that fails re-parks the item with that reason, which no
// longer ends in reasonLocalEditsWaiting, so it is not tried every cycle.
func (sc *SyncClient) retryPullsParkedForLocalEdits(ctx context.Context) {
	parked, err := ListSyncIssues(sc.peerID, SyncIssuePull, SyncIssueAttention)
	if err != nil {
		logger.LogErr(err, "failed to read parked pull items")
		return
	}
	for _, is := range parked {
		if !strings.HasSuffix(is.Reason, reasonLocalEditsWaiting) || ctx.Err() != nil {
			continue
		}
		owed, err := hasUnsentLocalChanges(sc.peerID, is.EntityType, is.EntityGUID)
		if err != nil || owed {
			continue
		}
		if err := sc.applyHubSnapshot(ctx, is.EntityType, is.EntityGUID); err != nil {
			if ctx.Err() != nil {
				return // the clock ran out, not the item: leave it as it was
			}
			setSyncAttention(sc.peerID, SyncIssuePull, is.EntityType, is.EntityGUID, is.ChangeGUID,
				strings.TrimSuffix(is.Reason, reasonLocalEditsWaiting)+
					"the local edits have since synced, but the hub's full copy could not be applied: "+err.Error())
			continue
		}
		if err := deleteSyncIssue(sc.peerID, SyncIssuePull, is.EntityType, is.EntityGUID); err != nil {
			logger.LogErr(err, "failed to clear a repaired pull issue")
		}
		logger.Info("Repaired an item from the hub's full copy once its local edits had synced",
			"entity_type", is.EntityType, "entity_guid", is.EntityGUID)
	}
}

// applyHubSnapshot fetches the hub's full copy of an item
// (GET /api/v1/sync/snapshot) and applies it here.
//
// The hub answers with a create, which a machine that already has the item
// ignores, so it is applied as operation 9 (create-or-update by what is on
// disk) instead. The row that applying it records is marked delivered to the
// hub, which is where it came from.
func (sc *SyncClient) applyHubSnapshot(ctx context.Context, entityType, entityGUID string) error {
	q := url.Values{"entity_type": {entityType}, "entity_guid": {entityGUID}}
	resp, err := sc.doAuthenticatedRequest(ctx, http.MethodGet,
		sc.config.HubURL+"/api/v1/sync/snapshot?"+q.Encode(), nil)
	if err != nil {
		return serr.Wrap(err, "snapshot request failed")
	}
	defer resp.Body.Close()

	var apiResp struct {
		Success bool       `json:"success"`
		Data    SyncChange `json:"data"`
		Error   string     `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return serr.Wrap(err, "failed to decode snapshot response")
	}
	if !apiResp.Success {
		return serr.New("the hub has no copy of this item", "status", strconv.Itoa(resp.StatusCode), "error", apiResp.Error)
	}

	snap := apiResp.Data
	if snap.GUID == "" || snap.EntityGUID != entityGUID || snap.EntityType != entityType {
		return serr.New("the hub answered with a snapshot of a different item", "entity_guid", snap.EntityGUID)
	}
	snap.Operation = OperationSync
	if owner := sc.pulledChangeOwner(); owner != "" {
		snap.User = owner // the snapshot's owner on this spoke, as for a pulled change
	}
	if err := ApplyIncomingSyncChange(snap); err != nil {
		return err
	}
	MarkChangeGUIDSyncedToPeer(snap.GUID, sc.peerID)
	return nil
}

// applyChangeWithConflictDetection wraps ApplyIncomingSyncChange with
// Phase 3 conflict detection. If a conflict exists, it resolves it
// automatically and logs the result.
func (sc *SyncClient) applyChangeWithConflictDetection(change SyncChange) error {
	var hasConflict bool
	var localAsSyncChange SyncChange

	// Check for conflicts based on entity type
	switch change.EntityType {
	case "note":
		localChange, err := DetectNoteConflict(sc.peerID, change)
		if err != nil {
			return serr.Wrap(err, "conflict detection failed for note")
		}
		if localChange != nil {
			hasConflict = true
			// Build a SyncChange envelope from the local NoteChange for resolution.
			// We need the authored_at from disk to compare timestamps.
			localAsSyncChange = SyncChange{
				GUID:       localChange.GUID,
				EntityType: "note",
				EntityGUID: localChange.NoteGUID,
				Operation:  localChange.Operation,
				CreatedAt:  localChange.CreatedAt,
			}
			// Fetch authored_at from the note itself for LWW comparison.
			// getNoteAuthoredAt fans out across both databases.
			if at, err := getNoteAuthoredAt(localChange.NoteGUID); err == nil {
				localAsSyncChange.AuthoredAt = at
			}
		}

	case "category":
		localChange, err := DetectCategoryConflict(sc.peerID, change)
		if err != nil {
			return serr.Wrap(err, "conflict detection failed for category")
		}
		if localChange != nil {
			hasConflict = true
			localAsSyncChange = SyncChange{
				GUID:       localChange.GUID,
				EntityType: "category",
				EntityGUID: localChange.CategoryGUID,
				Operation:  localChange.Operation,
				CreatedAt:  localChange.CreatedAt,
			}
		}
	}

	// A queued resend is a local change too: the item's edits were refused,
	// superseded by a full snapshot that has not gone out yet, so no change
	// row is left for the lookups above to find. Without this, a pull that
	// came between the refusal and the resend (a cycle that stopped early)
	// applied the hub's edit with no comparison at all (N-089). The resend
	// claims every field, so a local win skips the pulled change whole (see
	// settleNoteLocalWin, which finds no unsent rows), and a remote win is
	// carried by the resend, which is built from disk when it is sent.
	if !hasConflict {
		local, err := queuedResendAsLocalChange(sc.peerID, change)
		if err != nil {
			return serr.Wrap(err, "conflict detection failed for a queued resend")
		}
		if local != nil {
			hasConflict = true
			localAsSyncChange = *local
		}
	}

	// If there's a conflict, resolve it before applying
	if hasConflict {
		winner, resolution, err := ResolveConflict(localAsSyncChange, change)
		if err != nil {
			return serr.Wrap(err, "conflict resolution failed")
		}

		// Log the conflict for audit trail
		InsertSyncConflict(change.EntityType, change.EntityGUID, localAsSyncChange, change, resolution)

		logger.Info("Sync conflict resolved",
			"entity_type", change.EntityType,
			"entity_guid", change.EntityGUID,
			"resolution", resolution,
		)

		// If local wins, the remote change is not applied over the local
		// edits. Its fields that no local edit claims still are, and the
		// local edits are rewritten as the item now stands, so the push lands
		// the winner on the hub exactly as it is here (sync_conflict_settle.go).
		if winner.GUID == localAsSyncChange.GUID {
			return settleLocalWin(sc.peerID, localAsSyncChange, change)
		}
		// Otherwise fall through to apply the remote change
	}

	// Apply the change (idempotent — duplicate GUIDs are no-ops)
	if err := ApplyIncomingSyncChange(change); err != nil {
		return err
	}

	// The hub already has this change — it is what we just pulled from it. The
	// row applying it recorded carries the same GUID, so marking it here keeps
	// the next push from sending the hub its own change back. Symmetric with
	// what the hub does for a spoke's push; see MarkChangeGUIDSyncedToPeer.
	//
	// The mark is its own commit, after the apply's transaction (N-066), and
	// deliberately so: a crash between the two only means the relay row is
	// pushed once more, and the hub skips a change GUID it already holds
	// (changeGUIDExists). Folding it into the apply would mean threading the
	// peer through every ApplySync* function for no change in outcome.
	MarkChangeGUIDSyncedToPeer(change.GUID, sc.peerID)

	// The remote change won and is applied, but the local edits it beat are
	// still queued for this cycle's push. Sent as recorded, they would land
	// on the hub over the winner, and the hub would never hand the result
	// back. They are rewritten as the item now stands instead.
	if hasConflict {
		settleRemoteWin(sc.peerID, change)
	}
	return nil
}

// pushChanges builds a batch of local unsent changes and sends them to the hub.
//
// When the spoke is configured to compact, that happens here rather than at
// the end of the previous cycle: the log to collapse is only fully known
// immediately before it is read, and doing it here means an "unsynced for six
// hours" log is compacted exactly once, on its way out.
func (sc *SyncClient) pushChanges(ctx context.Context) error {
	if sc.config.CompactBeforePush {
		if res, err := CompactPendingChanges(sc.peerID, ""); err != nil {
			// Compaction is an optimization; a failed one must not stop the
			// push it was meant to shrink.
			logger.LogErr(err, "failed to compact changes before push (pushing uncompacted)")
		} else if res.Removed() > 0 {
			logger.Info("Compacted change log before push",
				"changes_before", res.ChangesBefore, "changes_after", res.ChangesAfter)
		}
	}

	// An item waiting for a full-snapshot resend may have gained changes
	// since it was queued (the user kept editing it). The snapshot sent at
	// the end of this push contains them, so they are marked delivered
	// rather than sent as diffs against a base the hub does not have.
	if err := sc.supersedeQueuedResends(); err != nil {
		logger.LogErr(err, "failed to fold new changes into queued resends (sending them as they are)")
	}

	// The backlog goes out in batches until none is left. It used to be one
	// batch per cycle, so after an import or a long spell offline "Sync now"
	// (and the exit sync, which has nobody to press it again) moved 100
	// changes and reported the cycle complete with the rest still queued.
	//
	//	┌─▶ read up to pushBatchSize unsent changes ──(none)──▶ resends ──▶ done
	//	│        │
	//	│   POST to the hub
	//	│        │
	//	│   settle: mark what landed, and what the hub refused for good;
	//	│   leave transient refusals pending; queue a resend per refused item
	//	│        │
	//	└──(more)┴──(any left pending)──▶ done; they go next cycle
	//
	// Two bounds keep the loop honest. A batch that starts with the same
	// change as the one before it means marking did not take, and sending it
	// again would repeat forever, so that is an error. And maxPushBatches caps
	// one cycle's work; a backlog beyond it continues next cycle.
	//
	// A batch that leaves changes pending for a retry ends the loop. Reading
	// on would hand those same changes straight back (they are still the
	// oldest unsent), and an immediate retry of a storage failure on the hub
	// is unlikely to fare better than one a cycle later.
	out := pushOutcome{open: sc.openPushIssues()}
	previousFirst := ""
	batchSize := pushBatchSize // halved for this push when the hub says a batch is too large
	for batch := 0; batch < maxPushBatches; batch++ {
		if err := ctx.Err(); err != nil {
			return serr.Wrap(err, "push stopped before the backlog was sent", "pushed", strconv.Itoa(out.pushed))
		}

		// Use the same unified change stream that the hub uses for pulls,
		// but from our local perspective: changes not yet sent to the hub.
		// Empty userGUID: spoke is single-user, no per-user filtering needed locally
		response, err := GetUnifiedChangesForPeer(sc.peerID, "", batchSize)
		if err != nil {
			return serr.Wrap(err, "failed to get local changes for push")
		}
		if len(response.Changes) == 0 {
			break // Nothing (left) to push
		}
		if first := response.Changes[0].GUID; first == previousFirst {
			return serr.New("push is not advancing: the same change was read back after being sent",
				"change_guid", first)
		} else {
			previousFirst = first
		}

		if err := sc.pushBatch(ctx, response.Changes, &out); err != nil {
			// Too large for the hub's body cap: halve the batch and read
			// the same changes again (nothing in this batch was marked).
			// Batch boundaries are already where a push may stop, so a
			// smaller batch changes nothing about ordering or hold-back.
			if errors.Is(err, errPushTooLarge) && batchSize > 1 {
				batchSize /= 2
				previousFirst = "" // the same first change is expected again
				logger.Info("The hub refused a push as too large; sending smaller batches",
					"batch_size", batchSize)
				continue
			}
			if errors.Is(err, errPushTooLarge) {
				return serr.New("a single change is larger than the hub accepts; raise GONOTES_MAX_BODY_MB on the hub",
					"change_guid", response.Changes[0].GUID)
			}
			return err
		}
		if out.held > 0 || !response.HasMore {
			break
		}
	}

	// Resends go last: each is the item as it stands after everything above,
	// so nothing sent before it can make it stale. They wait for the next
	// cycle when this one left changes pending, which keeps an item's held
	// changes and its snapshot in order.
	if out.held == 0 {
		if err := sc.pushResends(ctx, &out); err != nil {
			return err
		}
	}

	sc.recordPushRejections(out.rejected)
	if out.pushed > 0 || out.resent > 0 {
		logger.Info("Pushed changes to hub",
			"sent", out.pushed, "resent_in_full", out.resent,
			"refused", len(out.rejected), "left_for_retry", out.held)
	}
	return nil
}

// pushOutcome accumulates what one push did, across its batches.
type pushOutcome struct {
	pushed   int                 // changes sent from the change log
	resent   int                 // full snapshots sent
	held     int                 // changes the hub refused that stay pending for a retry
	rejected []SyncPushRejection // every refusal, change-log and resend alike

	// open is each item with a push issue, by syncIssueKey, to its state.
	// Loaded once per push and kept current as items change state, so that
	// settling an accepted change (the common case) costs a map lookup
	// rather than a query.
	open map[string]string
}

// openPushIssues loads the state of every item with a push issue. A failed
// read is logged and treated as none: the cost is that an issue an accepted
// change would have resolved lingers until the next push.
func (sc *SyncClient) openPushIssues() map[string]string {
	open := map[string]string{}
	issues, err := ListSyncIssues(sc.peerID, SyncIssuePush, "")
	if err != nil {
		logger.LogErr(err, "failed to read open push issues")
		return open
	}
	for _, is := range issues {
		open[syncIssueKey(is.EntityType, is.EntityGUID)] = is.State
	}
	return open
}

// pushBatchSize is how many changes one push request carries, and
// maxPushBatches how many requests one cycle may make. Together they bound a
// cycle at 100,000 changes, far past any backlog a notes app builds, while
// still guaranteeing the loop in pushChanges ends.
const (
	pushBatchSize  = 100
	maxPushBatches = 1000
)

// pushBatch sends one batch of the change log to the hub and settles it.
func (sc *SyncClient) pushBatch(ctx context.Context, changes []SyncChange, out *pushOutcome) error {
	resp, err := sc.postPush(ctx, changes)
	if err != nil {
		return err
	}
	out.pushed += len(changes)
	out.rejected = append(out.rejected, resp.Rejected...)
	sc.settlePushBatch(changes, resp, out)
	return nil
}

// errPushTooLarge is a push the hub refused for its size (413: the hub caps
// request bodies; see web.ServerOptions). pushChanges answers it with
// smaller batches.
var errPushTooLarge = errors.New("the hub refused the push as too large")

// postPush sends changes to the hub and returns its verdict on each.
//
// It always asks for hold_after_refusal: this client retries what the hub
// says to retry and resends the rest in full, which is exactly the case the
// hub's hold-back is for (see ApplyPushedChanges).
func (sc *SyncClient) postPush(ctx context.Context, changes []SyncChange) (*SyncPushResponse, error) {
	body, err := json.Marshal(SyncPushRequest{
		PeerID:           sc.peerID,
		Changes:          changes,
		HoldAfterRefusal: true,
	})
	if err != nil {
		return nil, serr.Wrap(err, "failed to marshal push request")
	}

	url := sc.config.HubURL + "/api/v1/sync/push"
	resp, err := sc.doAuthenticatedRequest(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, serr.Wrap(err, "push request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusRequestEntityTooLarge {
		return nil, errPushTooLarge
	}

	var apiResp struct {
		Success bool             `json:"success"`
		Data    SyncPushResponse `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return nil, serr.Wrap(err, "failed to decode push response")
	}
	if !apiResp.Success {
		return nil, serr.New("push request returned success=false")
	}
	return &apiResp.Data, nil
}

// settlePushBatch decides, for each change in a batch the hub answered,
// whether it is delivered, and what happens to each item the hub refused.
//
// First one verdict per refused item, then the marking:
//
//	accepted                              delivered
//	refused, item's verdict is "retry"    left pending; sent again next cycle
//	refused, item's verdict is "resend"   delivered; a full snapshot of the
//	                                      item follows (queuePushResend)
//
// An item's verdict is "retry" only when every refusal of it says Retry and
// it has not yet been refused maxSyncAttempts cycles running. Anything else,
// including a hub that predates the Retry field (so every refusal reads as
// permanent), is "resend". That is the old behavior (mark it delivered) plus
// a repair, and an item that cannot be repaired ends in the attention state
// rather than silently.
//
// The verdict is per item, not per change, because the hub's hold-back gives
// every later change to a refused item the same Retry as the first: they
// stand or fall together, and retrying some of an item's changes while
// marking others would reorder them.
func (sc *SyncClient) settlePushBatch(changes []SyncChange, resp *SyncPushResponse, out *pushOutcome) {
	refusals := make(map[string]SyncPushRejection, len(resp.Rejected))
	for _, r := range resp.Rejected {
		refusals[r.GUID] = r
	}

	type verdict struct {
		resend     bool
		entityType string
		entityGUID string
		changeGUID string // the item's first refused change
		reason     string
	}
	verdicts := map[string]*verdict{}
	var order []string // item keys in batch order, so logging and queueing are deterministic

	for _, ch := range changes {
		rej, refused := refusals[ch.GUID]
		if !refused {
			continue
		}
		key := syncIssueKey(ch.EntityType, ch.EntityGUID)
		if v, seen := verdicts[key]; seen {
			if !rej.Retry {
				v.resend = true // any permanent refusal settles the item
			}
			continue
		}

		v := &verdict{entityType: ch.EntityType, entityGUID: ch.EntityGUID, changeGUID: ch.GUID, reason: rej.Reason}
		verdicts[key] = v
		order = append(order, key)
		// A permanent refusal, or an item already owed a full resend (the
		// snapshot will carry this change too, so retrying it separately
		// would only send it twice and forget the resend).
		if !rej.Retry || out.open[key] == SyncIssueResend {
			v.resend = true
			continue
		}
		attempts, err := recordSyncRetry(sc.peerID, SyncIssuePush, ch.EntityType, ch.EntityGUID, ch.GUID, rej.Reason)
		if err != nil {
			// A retry that cannot be counted cannot be capped; resend instead.
			logger.LogErr(err, "failed to count a refused push for retry; resending the item in full")
			v.resend = true
		} else if attempts >= maxSyncAttempts {
			v.resend = true
			v.reason = rej.Reason + " (refused " + strconv.Itoa(attempts) + " times)"
		} else {
			out.open[key] = SyncIssueRetry
		}
	}

	var deliver []SyncChange
	for _, ch := range changes {
		v, itemRefused := verdicts[syncIssueKey(ch.EntityType, ch.EntityGUID)]
		_, refused := refusals[ch.GUID]
		switch {
		case !refused:
			deliver = append(deliver, ch)
			// An earlier cycle's issue with this item is resolved by this
			// change landing, unless the item was also refused just now.
			if !itemRefused {
				sc.settleLandedChange(ch, out.open)
			}
		case v.resend:
			deliver = append(deliver, ch)
		default:
			out.held++
		}
	}
	MarkSyncChangesForPeer(deliver, sc.peerID)

	for _, key := range order {
		v := verdicts[key]
		if !v.resend {
			logger.LogErr(serr.New("hub refused a pushed change for now; it stays queued and is sent again next sync",
				"entity_type", v.entityType, "entity_guid", v.entityGUID, "change_guid", v.changeGUID, "reason", v.reason))
			continue
		}
		logger.LogErr(serr.New("hub refused a pushed change; the item will be sent to it in full",
			"entity_type", v.entityType, "entity_guid", v.entityGUID, "change_guid", v.changeGUID, "reason", v.reason))
		if err := queuePushResend(sc.peerID, v.entityType, v.entityGUID, v.changeGUID, v.reason); err != nil {
			// The refused change is already marked delivered, so with no
			// resend queued nothing else will carry it. Say so.
			setSyncAttention(sc.peerID, SyncIssuePush, v.entityType, v.entityGUID, v.changeGUID,
				v.reason+"; a full resend could not be queued: "+err.Error())
			out.open[key] = SyncIssueAttention
			continue
		}
		out.open[key] = SyncIssueResend
	}
}

// settleLandedChange clears what a change landing on the hub resolves for its
// item. A pending retry is resolved by any change of the item landing (the
// hub is taking its changes again). A queued resend or a parked item is not:
// a body diff can land on a base that differs from this spoke's, so only the
// resend itself, or a delete, proves the two sides hold the same thing.
// open is the push's map of item states (see pushOutcome.open).
func (sc *SyncClient) settleLandedChange(ch SyncChange, open map[string]string) {
	key := syncIssueKey(ch.EntityType, ch.EntityGUID)
	state, has := open[key]
	if !has {
		return
	}
	if state == SyncIssueRetry || ch.Operation == OperationDelete {
		if err := deleteSyncIssue(sc.peerID, SyncIssuePush, ch.EntityType, ch.EntityGUID); err != nil {
			logger.LogErr(err, "failed to clear a resolved push issue")
			return
		}
		delete(open, key)
	}
}

// supersedeQueuedResends marks delivered every unsent change to an item that
// is waiting for a full-snapshot resend (see pushChanges).
func (sc *SyncClient) supersedeQueuedResends() error {
	queued, err := ListSyncIssues(sc.peerID, SyncIssuePush, SyncIssueResend)
	if err != nil || len(queued) == 0 {
		return err
	}
	items := make(map[string]bool, len(queued))
	for _, is := range queued {
		items[syncIssueKey(is.EntityType, is.EntityGUID)] = true
	}
	return supersedeUnsentChanges(sc.peerID, items)
}

// pushResends sends a full snapshot of every item the hub is owed one, built
// from what is on disk now (see buildResendChange), and settles each:
//
//	landed                                 the item's issue is resolved
//	refused, Retry, under maxSyncAttempts  stays queued for the next cycle
//	refused otherwise                      attention: a full snapshot of
//	                                       the item is what the hub refuses
//
// A resend is never resent because it was refused permanently: that is the
// loop the attention state exists to end.
func (sc *SyncClient) pushResends(ctx context.Context, out *pushOutcome) error {
	queued, err := ListSyncIssues(sc.peerID, SyncIssuePush, SyncIssueResend)
	if err != nil {
		return serr.Wrap(err, "failed to read the items queued for a full resend")
	}
	orderResends(queued)

	for start := 0; start < len(queued); start += pushBatchSize {
		if err := ctx.Err(); err != nil {
			return serr.Wrap(err, "push stopped before the queued resends were sent")
		}
		chunk := queued[start:min(start+pushBatchSize, len(queued))]

		changes := make([]SyncChange, 0, len(chunk))
		issueFor := make(map[string]SyncIssue, len(chunk)) // by resend change GUID
		for _, is := range chunk {
			ch, err := buildResendChange(is.EntityType, is.EntityGUID)
			if err != nil {
				setSyncAttention(sc.peerID, SyncIssuePush, is.EntityType, is.EntityGUID, is.ChangeGUID,
					is.Reason+"; a full snapshot to resend could not be built: "+err.Error())
				continue
			}
			changes = append(changes, ch)
			issueFor[ch.GUID] = is
		}
		if len(changes) == 0 {
			continue
		}

		resp, err := sc.postPush(ctx, changes)
		if err != nil {
			return serr.Wrap(err, "full-snapshot resend failed")
		}
		out.resent += len(changes)
		out.rejected = append(out.rejected, resp.Rejected...)

		refused := make(map[string]SyncPushRejection, len(resp.Rejected))
		for _, r := range resp.Rejected {
			refused[r.GUID] = r
		}
		for _, ch := range changes {
			is := issueFor[ch.GUID]
			rej, bad := refused[ch.GUID]
			switch {
			case !bad:
				if err := deleteSyncIssue(sc.peerID, SyncIssuePush, is.EntityType, is.EntityGUID); err != nil {
					logger.LogErr(err, "failed to clear a push issue after its resend landed")
				}
				logger.Info("Resent an item in full after the hub refused a change to it",
					"entity_type", is.EntityType, "entity_guid", is.EntityGUID, "refused_change", is.ChangeGUID)
			case rej.Retry && is.Attempts+1 < maxSyncAttempts:
				is.Attempts++
				is.Reason = rej.Reason
				if err := putSyncIssue(sc.peerID, is); err != nil {
					logger.LogErr(err, "failed to count a refused resend")
				}
			default:
				setSyncAttention(sc.peerID, SyncIssuePush, is.EntityType, is.EntityGUID, is.ChangeGUID,
					"the hub refused this item's full copy too: "+rej.Reason)
			}
		}
	}
	return nil
}

// maxRecordedRejections caps how many refusals the status keeps. The count is
// always exact; only the detail is capped.
const maxRecordedRejections = 20

// recordPushRejections stores what the hub refused in the latest push, for
// GetStatus. A push with no refusals clears it, so the status describes the
// most recent cycle rather than accumulating every refusal since start.
func (sc *SyncClient) recordPushRejections(rejected []SyncPushRejection) {
	sc.stateMu.Lock()
	defer sc.stateMu.Unlock()
	sc.pushRejectedCount = len(rejected)
	if len(rejected) > maxRecordedRejections {
		rejected = rejected[:maxRecordedRejections]
	}
	sc.pushRejected = append([]SyncPushRejection(nil), rejected...)
}

// verifyConsistency compares local and remote checksums to detect data divergence.
// This is advisory — a mismatch is logged as a warning but doesn't fail the cycle.
// Over time, continued syncing will converge the data sets.
func (sc *SyncClient) verifyConsistency(ctx context.Context) error {
	url := sc.config.HubURL + "/api/v1/sync/status"
	resp, err := sc.doAuthenticatedRequest(ctx, http.MethodGet, url, nil)
	if err != nil {
		return serr.Wrap(err, "status request failed")
	}
	defer resp.Body.Close()

	var apiResp struct {
		Success bool               `json:"success"`
		Data    SyncStatusResponse `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return serr.Wrap(err, "failed to decode status response")
	}

	// Empty userGUID: spoke is single-user, no per-user filtering needed
	localStatus, err := GetSyncStatus("")
	if err != nil {
		return serr.Wrap(err, "failed to get local sync status")
	}

	// Content, not just membership (N-087): the GUID checksum agrees whenever
	// both sides hold the same items, whatever those items say, so a body
	// that diverged went unseen. An older hub sends no content checksum, and
	// then there is nothing to compare.
	if apiResp.Data.ContentChecksum != "" && localStatus.Checksum == apiResp.Data.Checksum {
		differs := localStatus.ContentChecksum != apiResp.Data.ContentChecksum
		sc.stateMu.Lock()
		sc.contentDiffers = differs
		sc.stateMu.Unlock()
		if differs {
			logger.Warn("This spoke and the hub hold the same notes and categories with different content; "+
				"a later change to an affected item will bring them back in line",
				"local_content", localStatus.ContentChecksum, "hub_content", apiResp.Data.ContentChecksum)
		}
	}

	if localStatus.Checksum != apiResp.Data.Checksum {
		logger.Info("Checksum mismatch between local and hub (will converge over time)",
			"local_checksum", localStatus.Checksum,
			"hub_checksum", apiResp.Data.Checksum,
			"local_notes", localStatus.NoteCount,
			"hub_notes", apiResp.Data.NoteCount,
			"local_categories", localStatus.CategoryCount,
			"hub_categories", apiResp.Data.CategoryCount,
		)
	}

	return nil
}

// recordFailure updates backoff state after a failed sync cycle.
func (sc *SyncClient) recordFailure(err error) {
	sc.stateMu.Lock()
	defer sc.stateMu.Unlock()
	sc.consecutiveFailures++
	sc.lastError = err
	sc.lastFailureAt = time.Now()
}

// calculateBackoff returns how long auto mode waits after a failed cycle:
// the sync interval after the first failure, doubling with each further one,
// capped at maxBackoff (never below the interval). It used to start at 1s, so
// under the one-minute tick it could not delay anything either.
func (sc *SyncClient) calculateBackoff() time.Duration {
	failures := sc.failureCount()
	backoff := sc.config.Interval
	if backoff <= 0 {
		backoff = time.Minute
	}
	for i := 1; i < failures && backoff < maxBackoff; i++ {
		backoff *= 2
	}
	if backoff > maxBackoff && sc.config.Interval < maxBackoff {
		backoff = maxBackoff
	}
	return backoff
}

// cycleDue is auto mode's "run a cycle now?": the interval since the last
// success when the last cycle worked, the backoff since the last failure
// when it did not.
func (sc *SyncClient) cycleDue(now time.Time) bool {
	sc.stateMu.Lock()
	failures, failedAt := sc.consecutiveFailures, sc.lastFailureAt
	sc.stateMu.Unlock()
	if failures > 0 {
		return now.Sub(failedAt) >= sc.calculateBackoff()
	}
	return now.Sub(sc.LastSync()) >= sc.config.Interval
}

// ============================================================================
// Sync State Persistence
//
// These functions manage the sync_state table which stores per-hub peer
// identity and timestamps. The peer ID must be stable across restarts
// for the hub's per-peer change tracking to function correctly.
// ============================================================================

// SyncState represents a row in the sync_state table.
type SyncState struct {
	HubURL     string
	PeerID     string
	LastPushAt sql.NullTime
	LastPullAt sql.NullTime
	LastSyncAt sql.NullTime
	AuthToken  sql.NullString

	// HubUserGUID / HubUsername are who this spoke is on the hub. They are
	// what lets the spoke's local account carry the same GUID as its hub
	// account, without which pulled notes are owned by a user nobody here
	// can log in as. See sync_identity.go.
	HubUserGUID sql.NullString
	HubUsername sql.NullString

	CreatedAt time.Time
	UpdatedAt time.Time
}

// GetOrCreateSyncState loads the sync state for a hub URL, creating a new
// row with a fresh peer ID if none exists. The peer ID is a UUID that
// uniquely identifies this spoke to the hub.
func GetOrCreateSyncState(hubURL string) (*SyncState, error) {
	state := &SyncState{}
	err := pubDB.QueryRow(
		`SELECT hub_url, peer_id, last_push_at, last_pull_at, last_sync_at, auth_token,
		        hub_user_guid, hub_username, created_at, updated_at
		 FROM sync_state WHERE hub_url = ?`, hubURL,
	).Scan(&state.HubURL, &state.PeerID, &state.LastPushAt, &state.LastPullAt,
		&state.LastSyncAt, &state.AuthToken, &state.HubUserGUID, &state.HubUsername,
		&state.CreatedAt, &state.UpdatedAt)

	if err == sql.ErrNoRows {
		// First time syncing with this hub — generate a new peer ID
		state.HubURL = hubURL
		state.PeerID = uuid.New().String()
		state.CreatedAt = time.Now()
		state.UpdatedAt = time.Now()

		_, err = pubDB.Exec(
			`INSERT INTO sync_state (hub_url, peer_id, created_at, updated_at) VALUES (?, ?, ?, ?)`,
			state.HubURL, state.PeerID, state.CreatedAt, state.UpdatedAt,
		)
		if err != nil {
			return nil, serr.Wrap(err, "failed to insert sync state")
		}

		logger.Info("Created new sync state", "hub_url", hubURL, "peer_id", state.PeerID)
		return state, nil
	}

	if err != nil {
		return nil, serr.Wrap(err, "failed to query sync state")
	}

	return state, nil
}

// UpdateSyncTimestamps records when the last successful sync cycle completed.
func UpdateSyncTimestamps(hubURL string) error {
	now := time.Now()
	_, err := pubDB.Exec(
		`UPDATE sync_state SET last_sync_at = ?, last_pull_at = ?, last_push_at = ?, updated_at = ?
		 WHERE hub_url = ?`,
		now, now, now, now, hubURL,
	)
	if err != nil {
		return serr.Wrap(err, "failed to update sync timestamps")
	}
	return nil
}

// UpdateSyncAuthToken persists the JWT token for reuse across restarts.
func UpdateSyncAuthToken(hubURL, token string) error {
	_, err := pubDB.Exec(
		`UPDATE sync_state SET auth_token = ?, updated_at = ? WHERE hub_url = ?`,
		token, time.Now(), hubURL,
	)
	if err != nil {
		return serr.Wrap(err, "failed to update sync auth token")
	}
	return nil
}
