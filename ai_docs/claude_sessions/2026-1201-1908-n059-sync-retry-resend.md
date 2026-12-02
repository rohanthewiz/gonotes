# Session: N-059, changes that did not land: retry, full resend, needs attention

**Session ID:** `ecce86d7-44e4-4d93-8045-83263e5a7291`
**Date:** 2026-12-01
**Branch:** master
**Base commit:** `e2c7f47`, "Session doc: whole-app review; raise N-055 to N-087, close six"

## The ask

Work Next-list item N-059. A sync cycle treated changes that did not land as
delivered. Push: `pushBatch` marked the whole batch delivered, refused
changes included, so a refused edit was never retried and later body diffs
built on text the hub lacked. N-060 had made refusals visible but left the
marking as a documented choice, because retrying everything forever would
loop on permanently refused changes. What remained: have the hub say whether
a refusal is transient or permanent, retry the transient ones, and give a
permanent one somewhere to go. Pull, the mirror problem: an apply error was
logged and the page still acknowledged, with `last_error` empty.

## Design

Three decisions shaped the rest.

**Who classifies.** The receiver's apply path marks the failures that are the
change's own fault, at the sites that detect them (`permanentApplyErr`,
`models/sync_refusal.go`): a body diff that will not patch, an update to a
note it never got, a body diff on a create, an undecodable fragment, an
unknown operation or entity type. Everything else is storage, and is
retryable. The marker survives serr wrapping: `serr.Wrap` keeps the innermost
error and `Unwrap` exposes it, so `errors.As` finds it, and `Error()` (which
serr answers with the innermost message) still reads as the reason. A
deterministic storage error (a unique-index violation) is therefore misfiled
as transient, which is why every retry is capped at `maxSyncAttempts` (3
cycles): misfiling costs retries, never a loop.

**What a permanent refusal becomes.** Every permanent refusal reduces to "the
receiver lacks what this change builds on", so resending the change cannot
help and sending the item as it now stands can. The repair is one full
snapshot, operation 9 (create-or-update by what the receiver has on disk;
a create is ignored by a hub that has the note, an update fails on one that
lacks it), with literal field values. It is built from disk **when it is
sent**, not when queued: a snapshot frozen at refusal time goes stale if the
cycle stops first and the next pull changes the item. Queueing a resend also
marks the item's other unsent changes delivered, since the snapshot contains
them. A refused resend parks the item ("attention"); a resend is never
resent because it was refused permanently.

**Ordering.** Leaving a transiently refused change pending while its
successors land would let it land after them on the retry and put the note
back. So the spoke sends `hold_after_refusal: true`, and the hub then refuses
every later change to an item in the same push once one is refused, with the
first refusal's `retry`. It is opt-in per request (like `delivery=ack` on
pull) because an older spoke marks the whole batch delivered, and held-back
changes would be lost where they used to land. The spoke's verdict is per
item, and a batch that leaves anything pending ends the push for the cycle:
reading on would return the same changes first.

State is per item and direction in a new spoke table, `sync_issues` (public
DB; `retry`, `resend`, `attention`), on disk because in prompt mode a process
may run one cycle per launch and an in-memory attempt count would never reach
its cap.

## Done

- **Protocol** (`models/sync_protocol.go`): `SyncPushRejection.Retry`
  (`retry`, omitempty, so an older hub's refusals read as permanent, the old
  treatment) and `SyncPushRequest.HoldAfterRefusal`.
- **Hub**: `models.ApplyPushedChanges` (`models/sync_refusal.go`) now holds
  the push loop that was in `web/api/sync.go` (user override, classification,
  hold-back, delivered-to-pusher marking), so it is testable without HTTP.
  Permanent markers added in `sync_protocol.go` and `sync_apply.go`.
- **Spoke push** (`models/sync_client.go`): `pushBatch` → `postPush` +
  `settlePushBatch` (one verdict per refused item: retry leaves its changes
  pending, anything else marks them and `queuePushResend`), `pushResends`
  after the stream drains, `supersedeQueuedResends` at push start (an item
  owed a resend that gained edits sends them inside the snapshot, not as
  diffs). Open push issues are loaded once per push (`pushOutcome.open`) so
  an accepted change costs a map lookup. A transient refusal of an item
  already owed a resend goes to the resend.
- **Spoke pull**: a transient apply failure on a held page records a retry
  and returns an error before the page is acknowledged (the cycle fails with
  `last_error` set; nothing after the failed change is applied out of order).
  A permanent one, or a transient one past the cap or on a page an older hub
  marked on serve, goes to `repairPulledChange`: apply the hub's
  `/sync/snapshot` copy as operation 9 (its row marked delivered to the hub)
  unless the item has local edits waiting (`hasUnsentLocalChanges`), else
  park. If the context ends mid-repair the pull stops unacknowledged rather
  than blaming the item.
- **Status**: `push_retrying`, `pull_retrying`, `needs_attention`,
  `attention` (first 20, with titles). `PendingChanges` counts queued resends
  (the exit sync decides from it). `SyncClient.DismissAttention` and
  `POST /api/v1/sync/control/attention/dismiss` (one item or all; half an
  item is a 400).
- **Summaries**: TUI (`syncProblems`, `tui/sync.go`) and web (`spokeSummary`,
  `sync.js?v=6`) name what is unresolved: items to be sent again, changes to
  be pulled again, items that could not be synced (by title when there is
  one). A refusal that a resend repaired is not mentioned. The web no longer
  says "the hub is not responding" when the failure is a pulled change.
- **Found on the way**: `ApplySyncCategoryUpdate` ran its UPDATE against a
  category the receiver might not have, recorded a relay row and returned
  success. Now a permanent refusal, checked by lookup (not `RowsAffected`,
  which an engine may report as rows changed rather than matched).
- Docs: `ai_docs/ARCHITECTURE.md` (new "Changes That Do Not Land"),
  `ai_docs/SKILL.md` (push response `retry`, `hold_after_refusal`).

## Verification

- `go vet ./...`, `gofmt -l` clean; `go test ./...` passes.
- New tests. `models/sync_client_push_test.go`, against a scripted hub that
  can refuse an item for N requests with or without `retry`: a permanently
  refused note is resent as one operation-9 full snapshot with the current
  body as text and nothing is left over; a transient refusal stays pending,
  ends the push, and lands next push; a refusal that says retry forever ends
  parked after exactly 6 requests; refused-even-in-full items are parked
  with titles and reasons, survive a later clean push, and dismiss one then
  all. `models/sync_issues_test.go`: hub classification and hold-back over
  the real apply path (with and without the flag), the category update;
  pull against a scripted hub that honours acknowledgements: a storage
  failure (a soft-deleted row under the unique `notes.guid` index) leaves the
  page unacknowledged for two cycles then is settled and parked, a diff that
  will not patch is repaired from the hub's copy with nothing left to push
  back, an item with local edits is parked without fetching, and an older
  hub's page is settled at once. `tui/sync_test.go` and
  `web/api/sync_control_test.go` updated or added.
- Mutations, each reverted: pull acks a page despite a transient failure;
  no resends; transient refusals marked delivered; a body-diff failure left
  unmarked. Each fails at least one test.
- Not run against a live hub and spoke pair.

## Not done, and worth knowing

- The attention list has no UI beyond the summary; dismissing is API only
  (N-088).
- A pulled change parked because of local edits is not retried after those
  edits go out, and a queued resend is invisible to `DetectNoteConflict`
  (N-089). Both meet the conflict items N-062 and N-063.
- Push attention clears only when a resend or a delete of the item lands (a
  body diff can land on a different base, so an accepted diff proves
  nothing); pull issues clear when any later change to the item applies.

## Next

Closed: N-059. Declined: None. Raised: N-088, N-089.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
