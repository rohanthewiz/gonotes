# Session: N-062, a resolved conflict's losing edit was still pushed

**Session ID:** `9e652016-85dd-4d14-8550-c9ee7381c29d`
**Date:** 2026-12-01
**Branch:** master
**Base commit:** `1edfa2a`, "Session doc: N-059 sync retry and resend; close N-059, raise N-088, N-089"
**Code commit:** `4e06435`, "Sync: a resolved conflict's local edits go out as the item now stands (N-062)"

## The ask

Work Next-list item N-062. When a pull resolved a conflict as remote-wins,
the spoke applied the remote change but left its own pending change in the
log, and the same cycle pushed it. The hub applies pushes with no
last-writer-wins guard, so the loser overwrote (or was fuzzy-patched onto)
the winner there, and the hub marked it delivered to the sender, which
never saw the result. The item offered two fixes: rewrite the note's pending
changes as one full snapshot of the resolved state (`compactNoteGroupAs`,
allowing a group of one), or drop the losers and add an `authored_at` guard
to hub apply. No test called `ResolveConflict`.

## What the code did

`applyChangeWithConflictDetection` (`models/sync_client.go`) asks
`DetectNoteConflict` / `DetectCategoryConflict` for the latest local
non-sync change, resolves with `ResolveConflict` (delete wins, then later
`authored_at`, a tie to the hub), logs to `sync_conflicts`, and then either
returns (local wins: the remote change is skipped) or applies the remote
change. Nothing touched the local side afterwards, so `pushChanges` sent the
recorded edits. A local note update records only the changed fields
(`computeChangeBitmask`) and the body as a diff against the previous body
when that is smaller.

Pulled changes from a hub are usually its relay rows (operation 9), which
are literal snapshots of the fields they carry, not diffs
(`noteRelayFragment`).

Divergences, worked through by field set (Lb = fields the unsent local
changes claim, Rb = fields the pulled change carries):

- **Remote wins, overlapping body.** Spoke: R's body. Hub: L's diff
  patched onto R's body, a merge neither side chose. The reported bug.
- **Remote wins, categories.** Category conflicts always go to the hub
  (the local `SyncChange` is built with no `AuthoredAt`), and category
  fragments are literal, so a local rename overwrote the hub's name on
  push. Same bug, not mentioned in the item.
- **Local wins, disjoint fields.** R skipped entirely, so R's fields
  outside Lb stayed old on the spoke while the hub had them. The same
  divergence reversed, also not in the item.
- **Local wins, overlapping body as a diff.** L's diff fuzzy-merged onto the
  hub's R body; the spoke kept L's body.
- **Hub delete wins.** The local update went out against a note the hub
  deleted: refused, then resent as a delete via N-059. Converges, noisily.

## Design

**Fix on the spoke, not the hub.** Only the spoke knows a conflict was
resolved; the hub sees an ordinary edit. An `authored_at` guard on hub apply
would add a new refusal class that runs into N-059's retry/resend machinery,
and isn't needed once the spoke sends the right thing.

**Rewrite the unsent group as the item now stands, for the fields it
claimed.** `compactNoteGroup` already does exactly this (snapshot from the
row on disk, union bitmask, body as literal text, carries peer markers,
keeps the last change's `created_at`). It has no group-size check of its
own; only the whole-log pass skips groups of one. So the rewrite is a direct
call, and a group of one is rewritten too, since its body may be a diff.

**Union of claimed fields, not a full snapshot** (a departure from the
item's wording). The invariant: after the pull, every field outside Lb
matches the hub, and the push carries Lb literally, so the push makes the
rest match. Claiming every field converges too, but writes the spoke's copy
of fields it never edited over the hub's, which loses any newer value the
hub got from a third machine between this pull and push.

**Local wins applies the remote's uncontested fields.** For the invariant
to hold when local wins, R's fields outside Lb have to land on the spoke.
`applyUnclaimedNoteFields` masks R's fragment to `Rb &^ Lb` and applies it
through `ApplyIncomingSyncChange` under R's own GUID. That records a relay
naming R, so a page served twice is skipped as already applied. The relay
is then marked delivered to the hub. The note keeps the later
`authored_at`: applying a change writes its `authored_at`, and the loser's
is older, which would skew the next conflict over the note.

**Order for local wins: rewrite, then apply.** The rewrite captures the
winning local values even if the apply fails (that failure is then parked
like any pulled change that will not apply, since local edits are owed).
The apply touches only fields outside the rewrite's bitmask, so it can't
disturb it. `claimed` is read before the rewrite deletes the rows it comes
from.

**Deletes.** A hub delete that wins marks the unsent group delivered, since
there is nothing left to edit. A local delete that wins is pushed as is.

**Failure fallback.** `settleRemoteWin` returns no error: the remote change
is already applied and recorded, and an older hub (marks pages on serve)
would never serve it again for a retry. Any failure (loading the group,
rewriting, marking) queues a full-snapshot resend (`queuePushResend`), which
supersedes the unsent changes and sends the item as it is at push time.
That claims every field, but converges.

**Spurious conflicts left as they were.** `DetectNoteConflict` still counts
changes already pushed (N-063). When the unsent group is empty, both paths
behave exactly as before: remote wins applies, local wins skips. That keeps
N-063 a separate, clean change. The new `unsentNoteGroup` /
`unsentCategoryGroup` helpers are what its fix would use.

## Changes

- `models/sync_conflict_settle.go` (new): header with the divergence
  diagram and the field-set argument; `settleRemoteWin`, `settleLocalWin`,
  note and category halves, `applyUnclaimedNoteFields`,
  `rewriteUnsentNoteGroup`, `unsentNoteGroup` (wraps `pendingNoteGroup`,
  mapping `ErrCompactNoteNotFound` to an empty group),
  `unsentCategoryGroup`, and the `resendAfterUnsettledConflict` fallback.
- `models/sync_client.go`: `applyChangeWithConflictDetection` calls
  `settleLocalWin` when local wins, and `settleRemoteWin` after a winning
  remote change is applied and marked.
- `models/sync_compact.go`: header now names the conflict rewrite as the
  one automatic caller.
- `models/sync_conflict.go`: `ResolveConflict` doc says it only decides,
  and points to the settle step.

## Tests

`models/sync_conflict_settle_test.go`. Each sync test runs the spoke's
`pullChanges` against `ackingPullHub` (from the N-059 tests), takes the
next push through JSON, then closes the databases and reopens empty ones as
the hub. There it creates the note, applies the same remote change and then
the captured push via `ApplyPushedChanges`, and requires hub and spoke to
match. Bodies are 20 lines so a one-line edit is recorded as a diff (the
setup checks it is).

- Remote wins: the spoke keeps the hub's body and the local tags; the push
  is one update, body literal, bitmask exactly body|tags.
- Local wins: the hub's title applies, the local body stays,
  `authored_at` is not moved back, the push is one change (body only,
  literal), and pulling the same page again changes nothing.
- Hub delete: the note is deleted and nothing is left to push.
- Category: the hub's name and the local description; the push carries
  both.
- `TestResolveConflictRules`: the six rule cases.

All four sync tests fail with the `sync_client.go` hook reverted, the first
showing the hub's merged body. Mutations, each reverted: skip the
uncontested fields; drop the `authored_at` override; rewrite with
`fullSnapshot`. Each fails at least one test. Full `go test ./...` passes.
Not run against a live hub and spoke pair.

## Not done, and worth knowing

- N-063 is unchanged: already-pushed changes still count as conflicts,
  still pass through last-writer-wins, and still write full bodies into
  `sync_conflicts`.
- Conflict detection still runs before the idempotency check, so a page
  served twice re-logs the conflict and (remote wins) rewrites the unsent
  group again. That's harmless: the second rewrite carries the same state.
- Rewriting is destructive to the item's local change history (as
  compaction always is). Nothing else reads `note_changes`, which was
  checked.

## Next

Closed: N-062. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: N-089. Full list: `ai_docs/todo/next-list.md`.
