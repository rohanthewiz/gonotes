# Session: N-082, N-083, N-087 — web keyboard and toasts, summarize limits, sync backoff and content check

**Session ID:** `1b907dfd-b957-45df-b6b8-26b72e8fe1b1`
**Date:** 2026-12-02
**Branch:** master
**Base commit:** `6b55ce3`, "Session doc: N-075, N-081, N-080; close all three"
**Code commits:** `d5d13e9` (N-082), `b24daa0` (N-083), `ab8b929` (N-087)

## The ask

Seventh and last batch of `/work-next-list` (triage in
`2026-1201-2338-n064-n065-n063-sync-ownership`). After it, Open holds only
items that need the user or are deliberately deferred (N-074, N-084, N-092).

## N-082: web keyboard and feedback

- Rows: `tabIndex = 0`, role button, aria-label; `rowKeydown` (Enter/Space
  on the row itself opens it); `moveRowFocus(dir, from)` focuses and selects
  the next/previous row, or the selected/first row from the page. The global
  handler takes ArrowUp/Down only when focus is on `document.body` or inside
  `#note-list` (the preview keeps its arrow scrolling). `.note-row:focus-visible`
  outline.
- Toasts: `TOAST_MS` by kind (success 3s, info 4s, warning/error 10s),
  hover pauses, `showToast(msg, type, {persist: true})` (used for the
  lease-taken warning), CSS max-width plus wrapping (the overflow seen with
  N-086).
- Ctrl/Cmd+S handled at the top of the keydown handler whenever
  `state.isEditing`; `saveNote` returns early while `#btn-save` is disabled
  (the stale-write retry re-enables it before recursing, so it still works).
- DOMPurify `afterSanitizeAttributes`: `http(s)://`, `//` and `mailto:`
  links get `target=_blank rel="noopener noreferrer"`.
- Headless 10 checks; N-073/N-077/N-068 scripts re-run green.

## N-083: summarize

- `summarize.CLIError{Err, Ctx, Stderr, Stdout}` returned by `runClaudeCLI`
  as the chain's root, so `serr`'s `Error()` (root text) is readable: first
  line of stderr, else stdout, else "said nothing; is it signed in?",
  deadline → "took too long", cancel → "cancelled".
- `ValidModel` (haiku/sonnet/opus or `^claude-[a-z0-9][a-z0-9.-]{0,63}$`),
  `ErrBadModel`; checked in `Summarize` and in the handler (400).
- Handler: `acquireSummarySlot` (cap `maxSummaries` = 2, 429 + Retry-After
  15), optional `request_id` registered with `registerSummary`;
  `DELETE /api/v1/summarize/:id` → `CancelSummarize` → `cancelSummary`.
- summarize.js: `request_id` per request, `inFlightIds`, `pagehide` sends a
  keepalive DELETE for each.
- Tests: summarize package (messages, model names, CLI never run for a bad
  model), `web/api/summarize_limits_test.go`, headless 2 checks (the first
  attempt matched the lease-release DELETE; the script filters by URL now).

## N-087: sync

- `lastFailureAt` set in `recordFailure`; `cycleDue(now)` = backoff since
  the last failure when failing, interval since the last success otherwise;
  `calculateBackoff` = interval × 2^(failures−1), capped at `maxBackoff`
  (now 1 h, was 5 min = the default interval, so it never grew).
- `computeContentChecksum` (`models/sync_content_checksum.go`): sorted lines
  `n <guid> <hash(title, desc, body, tags, private, filing)>` and
  `c <guid> <hash(name, desc, sorted subcats)>`, NULL = "", filing as
  sorted `catGUID:sorted,subs`. `SyncStatusResponse.ContentChecksum`
  (omitempty); `verifyConsistency` compares it when the hub sends it and
  the GUID checksums agree, logs a warning, sets `contentDiffers` →
  `SyncClientStatus.ContentDiffers`.
- Tests: `models/sync_backoff_content_test.go`; runtime check
  (`scratchpad/n087/run.sh`): identical content checksums on hub and spoke
  after a sync, no warning.

## Verification

`gofmt -l .` clean, `go vet ./...`, `go test ./...` green after each item.

## Next

Closed: N-082, N-083, N-087. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
