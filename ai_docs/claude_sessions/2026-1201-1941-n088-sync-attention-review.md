# Session: N-088, reviewing the items sync could not land

**Session ID:** `56ccfbbc-9d6f-4805-bbec-cecdae245843`
**Date:** 2026-12-01
**Branch:** master
**Base commit:** `ad1619e`, "Session doc: N-062 conflict loser push; close N-062"
**Code commit:** `9677a56`, "Sync: list, open and dismiss parked items in the web panel and TUI (N-088)"

## The ask

Work Next-list item N-088, then run `/sess-wrap`. Items sync parks as needing
attention (N-059: a change refused even as a full resend, or a pulled change
that could not be applied or repaired) could not be seen in full or
dismissed from either UI. The status carried `needs_attention` and the first
20 as `attention`; `POST /api/v1/sync/control/attention/dismiss` cleared one
or all, but the web banner and the TUI only gave a count or one title, and
the web banner appeared only when a sync was due. Wanted: a list (web sync
panel, TUI sync dialog) with the reason, a way to open the note, and Dismiss.

## What the code did

- `addIssuesToStatus` (`models/sync_client.go`) counted attention rows and
  kept the first `maxRecordedRejections` (20) with titles from
  `withSyncIssueTitles`. No call returned the whole list.
- Web: `renderSpokeBanner` (`web/static/js/sync.js`) returned early unless
  `due`, so in auto mode, or for hours after a prompt-mode sync, a parked
  item was never mentioned. The ⚙ panel's Sync tab held only the
  browser-peer controls.
- TUI: `syncState.banner()` was empty unless due; the sync dialog had no
  door to anything; the `Store` seam had no attention calls, and could fetch
  a note only by id (`GetNoteByID`), while an issue carries only a GUID.

## What changed

- **Model.** `SyncIssue.NoteID` (display-only, `note_id`), filled with the
  title in `withSyncIssueTitles`, because the TUI's store opens notes by id
  and the title lookup already loads the note. `ListSyncAttention` /
  `SyncClient.AttentionItems` return every parked row, oldest first. An item
  parked both ways is two rows; dismissing clears both (unchanged).
  `ParkSyncItemForTest` mirrors `ResetSyncClientForTest` so `web/api` tests
  can park an item.
- **API.** `GET /api/v1/sync/control/attention` → `{"items": [...]}`,
  empty array not null, 503 without a sync client.
- **Web.** The banner has an attention-only form ("⚠ N items could not be
  synced.") with **Review**, shown whether or not a sync is due; when due,
  Review joins the existing buttons before Later (Later does not hide parked
  items; dismissing does). Review opens the panel's Sync tab, whose new
  `#sync-attention` block (`renderSyncAttention`, top of the tab, warning
  tint) lists each item: label, direction and age, reason (height-capped),
  **Open** for a note found in `state.notes` (closes the panel, selects the
  note), **Dismiss**; **Dismiss all** only with two or more, behind a native
  `confirm()` like the app's other yes/no questions. The list is read on tab
  show (`app.showSettingsTab` calls `app.refreshSyncAttention`), after each
  dismissal, and when a status poll finds the count changed with the tab
  open. Rows are built with DOM nodes and `textContent`. Asset versions:
  `app.css?v=21`, `app.js?v=21`, `sync.js?v=7`.
- **TUI.** `banner()` shows "⚠ … — S to review" when nothing is due and
  something is parked (`attentionPhrase`, shared with `syncProblems`). The
  sync dialog previews the first three (`attentionPreview`) and offers
  `a review`. New `tui/sync_attention.go`: the full list from
  `Store.SyncAttention`, two lines per item plus the highlighted item's
  reason (wrapped, clipped to four lines), scrolling with the cursor;
  `enter` fetches the note by `NoteID` and pushes the detail screen, `d`
  dismisses (no confirm: no data changes), `D` dismisses all after
  `confirmScreen`; each dismissal sends the returned status to the root so
  the banner updates at once, and an emptied list pops itself. New
  bindings `SyncReview` (a/A), `Dismiss` (d), `DismissAll` (D);
  `syncHelp(purpose, review)`; `syncAttentionHelp(openable)`.
- **Docs.** README: "Changes sync could not land" and both endpoints in the
  sync-control table. `ai_docs/ARCHITECTURE.md`: the list endpoint and
  where each UI shows it.

## Verification

- `go vet ./...`, `gofmt -l` clean; `go test ./...` passes.
- New tests: `models/sync_issues_test.go` (list past the cap of 20, titles
  and note ids, a note not here has neither, retry rows excluded, both
  directions dismissed); `web/api/sync_control_test.go` (503, empty array,
  shape, dismiss removes one); `tui/sync_attention_test.go` (banner when not
  due, dialog door only with parked items, full list with reasons, scroll
  window, enter opens the note, enter on a missing note says so and the
  footer drops it, dismiss one / last / all behind the confirm);
  `tui/keymap_test.go` pins the new keys and help sets.
- Mutations, each reverted: not filling `NoteID` fails the model and API
  tests; dropping the attention-only banner fails the TUI banner test.
- End to end: a spoke in prompt mode against a scripted Node hub that
  refused two notes and a category even in full. A real sync-now parked all
  three (`due` false). In headless Chrome over CDP with real mouse events:
  the banner read "⚠ 3 items could not be synced." with Review; Review
  opened the list (3 rows, Open on the notes only); Open closed the panel
  and previewed the note; Dismiss on one left 2 and the banner caught up;
  Dismiss all (confirm stubbed) hid list and banner; status 0; no console
  errors. The TUI's `httpStore.SyncAttention` / `DismissSyncAttention` and
  opening by `note_id` were run against the same live spoke.
- Not run in a real terminal or in a real browser's light theme (N-090).

## Not done, and worth knowing

- Categories have no Open in either UI; the TUI says where to look.
- The list shows every parked item on the spoke regardless of owner, as
  the status already did for the first 20. Spokes are single-user by design
  (`verifyConsistency` says so).
- A row in the web list is opened through `state.notes`; a note pulled in
  after the page loaded has no Open until the list of notes reloads.

## Next

Closed: N-088. Declined: None. Raised: N-090.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
