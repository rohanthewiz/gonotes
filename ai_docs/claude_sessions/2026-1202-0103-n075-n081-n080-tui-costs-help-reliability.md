# Session: N-075, N-081, N-080 — TUI costs, help, and reliability

**Session ID:** `1b907dfd-b957-45df-b6b8-26b72e8fe1b1`
**Date:** 2026-12-02
**Branch:** master
**Base commit:** `52f917d`, "Session doc: N-085, N-078, N-079; close all three"
**Code commits:** `f0726cf` (N-075), `5982bd8` (N-081), `2b3b059` (N-080)

## The ask

Sixth batch of `/work-next-list` (triage in
`2026-1201-2338-n064-n065-n063-sync-ownership`): the three low-value TUI
items, grouped because they share `browse.go`, `detail.go`, `keymap.go`.

## N-075: costs that grew with the library

- `detailScreen.changed` (set by a flag toggle and by `refresh`, which runs
  when a screen above pops with changes); Back/Quit now `pop(s.changed)`
  instead of always refreshing (a full reload with bodies).
- `noteItem.filterValue`, built once by `newNoteItem` / `noteFilterValue`:
  head unchanged, body half rune-truncated as before, `dataURIRe` images
  removed, lowercased. `containsAllFold` no longer lowercases the body.
  Both item construction sites (notes loaded, query result) use it;
  `applyLockBadges` copies the struct, so the cache survives.
- Preview pane: `previewHead(body, paneHeight)` (max(2×height, 20) lines or
  16 KB, cut on a newline) rendered under the cache key `…:head`, plus a dim
  "… (enter to read the whole note)" line.
- `markdown.go`: `mdRenderers` map by width (cap 4, reset on palette change
  or overflow) and `mdOutput` keyed by `mdOutputKey{id, width}`; the unused
  `mdCacheKey` type removed.
- Tests: `tui/costs_test.go`.

## N-081: every key listed

- `AdditionalFullHelpKeys` = `keys.browseFullHelp()` (all handled browse
  keys except Capture, which `captureHint` keeps unadvertised).
- Wide layout: `layout()` hides the list's help and sets `paneHeight` to the
  session height minus `footerView()`'s height; `footerView` renders a copy
  of the list's `help.Model` at full width against the list's
  ShortHelp/FullHelp; `View` appends it under the joined panes; a `?` toggle
  in the wide layout re-runs `layout()`. Preview uses `paneHeight`.
- Detail: `detailViewportKeys()` drops `f` (PageDown keeps space/pgdn) and
  `d` (HalfPageDown keeps ctrl+d); `keys.PageScroll` ("space/b page") added
  to `detailHelp` and to the handled-keys test (the viewport handles it).
- Wide-browse golden regenerated (footer now full width, reaching "D
  duplicate"). Test added in `costs_test.go`.

## N-080: reliability

- `httpStore.SyncNow` uses `requestHC(s.hcSlow, …)`.
- `maybeAskToSync` returns nil while the top screen is a `texter` taking text.
- `editorCommand(editor, file)` splits `$VISUAL/$EDITOR` with
  `strings.Fields` (empty → vim); on a non-zero exit the temp file is kept
  and named when its content differs from what was written, else removed.
- `leaseKeeper`: `beat` field (tests use 5 ms); `defer close(k.lost)`;
  renew errors that are neither `models.ErrLockNotHeld` nor a lock conflict
  (`lockedBy`) are retried on the next beat. `formScreen.save` refuses while
  `lockLost`.
- `tokenFilePath(baseURL)`: `GONOTES_TOKEN_FILE` as given; default server
  `.api_token`; others `.api_token-<8 hex of sha256(url)>`.
- Tests: `tui/reliability_test.go` (keeper retries and Stop unblocks
  `watch`, refusal reported, editor split, token file names, prompt held
  while typing).

## Verification

`gofmt -l .` clean, `go vet ./...`, `go test ./...` green after each item.
None of this was run in a real terminal; the Validate item N-090 covers the
TUI generally and these changes add little risk there beyond the footer.

## Next

Closed: N-075, N-081, N-080. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
