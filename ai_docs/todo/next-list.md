# GoNotes — Next list

The one living list of open follow-ups for this project. Sessions edit it in
place rather than copying a "Next" section forward into each session doc, so an
item can only leave by a visible edit here. Session docs summarise their edits
as `Closed: N-… Raised: N-…`.

Seeded 2026-09-23 by `/next-list seed` from the 15 newest session docs
(`2026-0722-1558-migrate-duckdb-to-bytdb` … `2026-0909-1858-advanced-sql-search`),
with every item's premise re-checked against the code at `e0c2a39`.

## Conventions

- **IDs** (`N-001`…) are permanent and never reused, renumbered or recycled.
- **`raised`** is the session-doc stem (in `ai_docs/claude_sessions/`) where the
  item first appeared, even if that is older than any review window.
- **Age** is computed (count of session docs since `raised`), never stored.
- **Value** is the payoff, not the effort:
  - `high` — something is being worked around today, or a second independent
    consumer has arrived
  - `medium` — it blocks one named thing, or it is a visible defect nobody has
    to route around yet
  - `low` — a gap nobody has bumped into, or contingent on something that does
    not exist
- **Open** is what we intend to pick up next. **Roadmap** is wanted but
  deliberately later. **Non-goals** is what we are likely never to do, kept so
  it stays visibly declined.
- **Validate** sits directly below Open: items whose remaining work is purely
  testing (a hand check in a real terminal or app, a run on real data or
  hardware, or a test to write or repair), with no product change planned. A
  check that finds a defect raises it as a new Open item; an Open item whose
  fix has landed but is unchecked moves to Validate.
- Nothing leaves Open, Validate or Roadmap without a line in another section
  (Closed, Non-goals, or a move among Open, Validate and Roadmap). Deleting a
  line outright is the leak this file exists to prevent.
- Open, Validate and Roadmap stay in ID order. Edit an item's text in place
  when its premise changes; keep its ID and `raised`.

**Next ID:** N-095

## Open

Every item here comes from one review of the whole app (2026-11-18): four
area reads (sync, HTTP server, web front end, TUI) plus the data layer. Six
of its items (N-055 to N-058, N-060, N-061) were closed in the same session
and are under Closed. The rest are in suggested order: data safety first,
then performance, then usability.
Unless an item says "confirmed", its premise was established by reading the
code and has not been reproduced at runtime; re-check it when picking it up.

## Validate

Items whose remaining work is purely testing: hand checks in a real terminal
or app, runs on real data or hardware, and tests to write or repair. No
product change is planned unless a check finds a defect, which is then raised
as a new Open item. Added 2026-10-07 and seeded empty: N-030, the one item
first moved here, closed on 2026-10-11 before the section landed. Move items
here from Open by hand, keeping their ID and `raised`.

- **N-054** · raised `2026-1013-1525-ui-reorder-filter-bar-sync-panel` · value low
  Hand check of the UI reorder in a real browser: the filter row above the
  list (pills light up via CSS `:has()`), sort beside select-all, the ⚙
  Sync/Settings panel (Resolve opens the conflict list on top of it), and
  search-term marks in the preview. Verified only in headless Chrome over
  CDP, at 1400px and 700px, in both themes.

- **N-090** · raised `2026-1201-1941-n088-sync-attention-review` · value low
  Hand check of N-088's review lists. TUI, in a real terminal and in a cats
  pane: the "⚠ … — S to review" status line, the sync dialog's preview and
  `a`, the review screen (wrapped reason, scrolling, enter into the note and
  back, `d`, `D` and its confirm). Web, in a real browser in the light
  theme: the banner's Review and the Sync tab's list. Verified so far by
  unit tests, the HTTP store against a live spoke, and headless Chrome over
  CDP in the dark theme only.

- **N-091** · raised `2026-1201-2328-n067-unsaved-edit-guard` · value medium
  Hand check of N-067's unsaved-edit guard in real browsers (Chrome, Safari,
  Firefox): the "leave site?" prompt on close and reload with a dirty form
  (browsers differ on when they show it), the draft offered back after a
  reload and after a killed tab (offered once the 90s live stamp lapses),
  Monaco on and off, Summarize then Undo summary with the real `claude` CLI,
  and two tabs open at once (a draft open in the other tab is not offered).
  Verified so far only in headless Chrome over CDP, with the summarizer and
  clipboard stubbed in the page.

- **N-093** · raised `2026-1202-0032-n076-n073-n077-n068-web-list-render-session` · value low
  Hand check of N-068's sign-in-again prompts. Web, in real Chrome, Safari
  and Firefox: let a session expire with a form open (or set an expired
  token), then save: the "Signed out" dialog over the form, password
  managers filling it, Enter to submit, the save landing after. TUI over
  HTTP in a real terminal and in a cats pane, resumed from the cached
  token (no password typed this run): after expiry the "Session ended"
  prompt over the open form, the form intact behind it, esc and a later
  retry. Verified so far by headless Chrome over CDP with minted tokens and
  by model tests.

## Roadmap

Wanted, but deliberately not next. Parked, not declined. Seeded empty: no
session doc marked an item as deferred, so move items here from Open by hand.

- **N-002** · raised `2026-0722-1558-migrate-duckdb-to-bytdb` · value low
  Sequential fan-outs remain in low-frequency paths: `GetSyncStatus` counts,
  `computeSyncChecksum`, `changeGUIDExists` (`models/sync_protocol.go`). They
  could be parallelized, but none of them is hot.

- **N-003** · raised `2026-0722-1558-migrate-duckdb-to-bytdb` · value low
  The DuckDB→bytdb migration skips the sync change log. Revisit only if a
  migrated spoke must push its pre-existing notes to a hub without a full
  snapshot reconcile.

- **N-004** · raised `2026-0812-1306-monaco-editor-option` · value low
  Vendored Monaco (12MB, 96 files under `web/static/vendor/monaco/` since
  N-005 dropped the locales; 13MB/105 when raised) is committed to git. If repo size becomes a concern, gitignore it and run
  `scripts/vendor_monaco.sh` as a build step.

- **N-028** · raised `2026-0819-1410-web-batch-delete` · value low
  The web UI loads the whole library, with no limit and no "very large
  library" signal. If this ever matters, the answer is real server-side
  search and paging, not a silent cap.

- **N-094** · raised `2026-1202-0218-n092-rename-tx` · value low
  A pulled page commits twice per change (the apply, then the peer mark):
  measured 0.64s per 100-change page, about 6.4ms per change, for creates
  and updates alike, so a 10,000-change first sync spends about a minute
  here. Options, cheapest first: fold the mark into the apply's own
  transaction (halves it; the peer has to reach every `ApplySync*`), or one
  transaction per database per page (every read in conflict detection,
  apply and settle through it, since a later change in a page must see an
  earlier one, and the writer lock held across a repair's hub fetch).
  Marking the whole page at its end is not an option: unmarked rows read as
  unsent local edits and set off false conflicts within the page.

## Non-goals

- **N-035** · declined `2026-0817-1420-gonotes-note-locks` — Per-field leases.
  Leases are per note, so two people can't edit one note's body and tags at
  the same time. That is intended. If a finer grain were ever wanted, it
  would go in the version guard's fragment machinery (`FragmentBody` etc.).
- **N-036** · declined `2026-0909-1858-advanced-sql-search` — A `gonotes
  query "…"` CLI subcommand. It would have to open the databases directly, so
  it would only work with the server stopped. The TUI's HTTP fallback is the
  better route and already exists.
- **N-008** · declined `2026-0923-1203-next-list-batches` — Mouse support in the TUI agent picker and
  confirm dialog. `tui/mouse.go` already records this as deliberate: they are a
  few rows in a `lipgloss.Place`d box, so hit-testing means repeating the
  centering math, and a two-choice dialog doesn't earn that. Raised in
  `2026-0817-0015-tui-mouse-filter-and-store-identity`.
- **N-021** · declined `2026-1011-2315-n021-dup-flag-non-goal` — Changing whether a duplicate
  carries the follow-up flag by default. The duplicate dialog already offers
  it as a row (`dup-flagged` in `web/static/js/app.js`, and the TUI's
  dialog), so whoever wants the flag on the copy ticks it. The item was
  wait-and-see and named Non-goals as its likely end, and no session since
  has raised the default again. Raised in `2026-0818-1739-duplicate-note-dialog`.

## Closed

- **N-084** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0246-n084-flag-sync` — The follow-up flag did not sync. Decided
  (with the user): a new fragment bit, and a one-time backfill of flags
  already set. Done: `FragmentIsFlagged` = 0x02 with a nullable
  `note_fragments.is_flagged`. A toggle records a flag-only update in the
  write's transaction (`ToggleNoteFlag`, now version-guarded with retry).
  Creates, relays, compaction (`allNoteFragmentBits`), the hub's snapshot
  and resends all carry the flag; a synced privacy flip keeps it. Built to
  be harmless across versions: not in `wholeNoteFieldBits`; a bit with no
  value (an older hub's relay) is cleared in `noteFragmentFromOutput`; a
  flag-only apply writes only `is_flagged` and the version, not
  `authored_at`/`updated_at`; the content checksum leaves the flag out.
  The hub must be upgraded first, since an older hub drops flag-only changes.
  Backfill (`sync_flag_backfill.go`): the open that adds the column records
  one "flagged" change per live flagged note, in that database, under its
  owner. Devices end with the union of the flags. Known edge, shared with
  filing: a toggle does not move `authored_at`, so an unsent toggle that
  meets a hub snapshot claiming the flag at the same authoring time loses
  the tie. Tests: `models/sync_flag_n084_test.go` (toggle shape, two
  machines through JSON both ways, older-peer shapes, privacy flip,
  compaction and snapshot, backfill once and never again, conflict with an
  unsent toggle). Run for real: a new hub plus two spokes, one starting on
  the pre-change binary with a flag set, then upgraded. The backfill
  reached the other spoke, toggles went both ways, and a restart recorded
  nothing more. The phone side is gonotes_mobile N-005, done in the same
  session; its real-hub e2e passes against this hub.

- **N-092** · raised `2026-1201-2355-n089-n066-n069-sync-atomic-shutdown` · closed
  2026-12-02, `2026-1202-0218-n092-rename-tx` — What N-066 left non-atomic. The
  subcategory rename is done; the pull-page half is split out as N-094.
  Done, in `models/subcategory_rename.go`: private links and their mapping
  changes commit in one transaction, then public links, their changes and
  the definition (`updateCategoryOn`, split out of `UpdateCategory`) in a
  second. Private first, so a failure between leaves notes under a name the
  definition lacks (self-healing) and a re-run finishes. Each transaction
  re-reads links and definition under the writer lock. A soft-deleted
  note's link is rewritten with no change row and not counted. The
  non-blocking `recordNoteCategoryMappingChange` lost its last caller and
  is gone. Tests: `models/subcategory_rename_n092_test.go` (public-half
  failure with re-run, private-half failure, deleted note); all fail on the
  old code, where a private-side failure reported success with notes
  renamed and no change rows.

- **N-074** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0206-n074-unsent-antijoin` — Unsent-change queries were quadratic.
  Confirmed and measured: bytdb runs the uncorrelated `NOT IN (SELECT …)`
  once per statement but walks the materialised id list per outer row. On
  one database, with all but 10 rows marked, a count took 8ms at 1,000 rows,
  67ms at 4,000 and 1.0s at 16,000. Done: every unsent read is a LEFT JOIN
  anti-join on the sync-peers primary key, one point get per change (2ms,
  5ms, 19ms). The reads are `unsentNoteChanges` / `unsentCategoryChanges`,
  used by `GetUnsentChangesForPeer`, `GetUnsentCategoryChangesForPeer`,
  `CountUnsentChangesForPeer` and `GetPendingNote/CategoryChanges`. Not
  a high-water mark: marks are not contiguous (a refused push change is held
  unmarked behind newer marked ones; applied and compacted rows are marked
  out of order). Tests: `models/sync_unsent_n074_test.go` (a mark for another
  peer must not hide a change, across both databases and the owner filter;
  it fails if the peer test moves out of the ON clause) and
  `BenchmarkUnsentChangesForPeer`.

- **N-087** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0108-n082-n083-n087-web-keys-summarize-sync-backoff` — Small sync items. Done:
  - **Backoff** is measured from the last failed cycle (`lastFailureAt`,
    `cycleDue`) and starts at the sync interval, doubling per failure up
    to an hour (`maxBackoff` was 5 minutes, the default interval, so it
    never grew). A down hub is now probed less often than a healthy one,
    not every tick.
  - **Content checksum** (`models/sync_content_checksum.go`): every live
    note's title, description, body, tags, privacy and filing, and every
    category's name, description and subcategories, normalised (NULL =
    "", sorted subcategories), beside the GUID checksum in
    `/api/v1/sync/status`. The spoke compares it when the hub sends one
    (older hubs do not) and the GUIDs agree; a difference is logged and
    shown as `content_differs` in the client status.
  Tests: `models/sync_backoff_content_test.go`. Runtime check with a real
  hub and spoke: after a sync the two content checksums are identical (a
  private note, a filing, an empty description), nothing flagged.

- **N-083** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0108-n082-n083-n087-web-keys-summarize-sync-backoff` — Summarize failures and
  limits. Done:
  - **Readable failures:** `summarize.CLIError` is the root of the chain
    (a serr wrapper reports its root's text), saying the CLI's first line
    of stderr, else stdout, else "is it signed in?", or that the run took
    too long or was cancelled.
  - **At most two at once** per server (`acquireSummarySlot`); a third
    gets 429 with Retry-After.
  - **Cancel on leaving:** a request may carry `request_id`;
    `DELETE /api/v1/summarize/:id` cancels that run's context (rweb gives
    a handler no disconnect signal). summarize.js sends one, keepalive, on
    `pagehide` for each summary in flight.
  - **Model names** are checked (`ValidModel`: haiku, sonnet, opus or a
    `claude-…` id); anything else, a leading `-` included, is refused
    before the CLI runs.
  Tests: summarize package tests (each failure's message, model checks),
  `web/api/summarize_limits_test.go`; headless check that the request
  carries an id and `pagehide` cancels it.

- **N-082** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0108-n082-n083-n087-web-keys-summarize-sync-backoff` — Web keyboard and feedback
  gaps. Done, in `web/static/js/app.js` and `app.css`:
  - **List keyboard:** rows are focusable (`tabIndex`, role button);
    ArrowDown/Up from the list or the page move focus and show the note
    (`moveRowFocus`), Enter/Space open the focused row; a focus ring.
  - **Toasts** last by kind (success 3s, info 4s, warning and error 10s),
    hovering holds them, `{ persist: true }` keeps one until closed (the
    lease-taken warning), and long text wraps within the window.
  - **Ctrl/Cmd+S** saves from anywhere while the form is open, and a
    second press while a save is in flight is ignored.
  - **Links** to other sites in a rendered note get `target=_blank` and
    `rel=noopener noreferrer` (DOMPurify `afterSanitizeAttributes`); note
    links and in-page anchors are left alone.
  Headless Chrome over CDP (10 checks); the N-073, N-077 and N-068 checks
  re-run green.

- **N-080** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0103-n075-n081-n080-tui-costs-help-reliability` — Smaller TUI reliability items.
  Done:
  - **Sync now over HTTP** runs on the slow client (`hcSlow`), so a slow
    hub no longer reads as "Sync failed" while the cycle goes on.
  - **The sync-due dialog** does not open while the top screen is taking
    text (the `/` prompt); the next poll asks once it closes.
  - **`$EDITOR` with arguments** (`code -w`) is split into words
    (`editorCommand`); a non-zero editor exit keeps the temp file when it
    changed and names it, instead of deleting it unread.
  - **Lease keeper:** a renewal that cannot reach the server is retried on
    the next beat, and only a refusal (`ErrLockNotHeld` or a conflict) is
    reported as lost; `lost` is closed on every exit, so `watch` no longer
    leaks a goroutine per form; save is refused while the "saving is
    blocked" banner is up (ctrl+l retakes).
  - **Token cache per server:** `.api_token` for the default server
    (shared with gn-clip.sh), `.api_token-<hash>` for others,
    `GONOTES_TOKEN_FILE` as given.
  Tests: `tui/reliability_test.go`.

- **N-081** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0103-n075-n081-n080-tui-costs-help-reliability` — No TUI screen listed every key.
  Done:
  - **`?` on the list** shows the app's keys as well as the widget's
    (`AdditionalFullHelpKeys` = `keys.browseFullHelp()`: every handled key
    but the deliberately unadvertised Capture).
  - **Wide layout:** the list's own help is hidden and `footerView` draws
    the help (short or full, following `?`) at the full terminal width
    under both panes; the panes get `paneHeight`, and `?` re-lays out.
  - **Detail view:** the viewport no longer pages on `f` and `d`
    (`detailViewportKeys`; space/pgdn, b/pgup, ctrl+d/ctrl+u remain), so
    those keys only flag and delete, and the footer advertises paging
    (`keys.PageScroll`).
  Tests: a help/paging test in `tui/costs_test.go`, the handled-keys test
  updated, wide-browse golden regenerated (footer now full width).

- **N-075** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0103-n075-n081-n080-tui-costs-help-reliability` — TUI costs that grew with the
  library. Done:
  - **Back from a note** reloads the list only when the note changed there
    (a flag toggle) or above it (an edit, seen through `refresh`):
    `detailScreen.changed`, `pop(s.changed)`.
  - **`/` filter:** each row's `FilterValue` is built once
    (`newNoteItem`/`noteFilterValue`), with the body slice lowercased and
    embedded `data:` images removed, so a keystroke lowercases only the
    query (`containsAllFold`).
  - **Preview pane** renders only `previewHead` of the body (2× the pane
    height in lines, 16 KB at most, cut on a line) with a "… enter to read
    the whole note" line; the detail view renders it all.
  - **Markdown caches** hold several widths (renderers by width, output by
    id and width), so the preview and the detail view no longer evict each
    other.
  Tests: `tui/costs_test.go`.

- **N-079** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0050-n085-n078-n079-backups-tui-replies` — TUI, with a `/` filter applied, any
  reload landed on page 1 with pagination stuck at one page. **Confirmed
  by test first** (`tui/filter_reload_test.go`: 30 notes, filter "note",
  page 2, reload → 1 page instead of 10, selection back on the first
  note), from bubbles v2's `SetItems` paginating an emptied filtered set
  before the asynchronous `FilterMatchesMsg` refills it. Done, in
  `tui/browse.go`: a reload under an applied filter remembers the selected
  note; when the matches land the screen calls `SetSize` (the list's public
  way to paginate again) and selects that note by id
  (`selectNoteByID`). An unfiltered reload keeps the selection by id too,
  so a save or flag no longer moves the cursor.

- **N-078** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0050-n085-n078-n079-backups-tui-replies` — TUI async replies went to whichever
  screen was on top. Done:
  - **List loads** carry the browse screen's load generation
    (`reloadNotes` stamps it, `notesLoadedMsg.gen`) and the root routes
    them, and lock badges, to the browse screen wherever it is in the
    stack; an older generation than the newest asked is dropped.
  - **Summaries** carry the form that asked and the body it sent
    (`summarizeDoneMsg.form/source`): applied to that form only, and not
    at all if its body changed while waiting (the status says why).
  - **`R` reloads** the list (keys.Refresh; `Reload` was taken by the
    stale-write dialog).
  Tests: `tui/replies_test.go` (load under a form, out-of-order loads, the
  summary's target and a typed-over body, `R`); without the routing the
  first fails with an empty list. Narrow-browse golden regenerated (style
  codes for the cut footer entry only).

- **N-085** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0050-n085-n078-n079-backups-tui-replies` — Backup follow-ups. Done:
  - **A restored spoke did not converge; now it does.** Runtime check with
    a real hub and spoke (`scratchpad/n085/run.sh`): back up the spoke,
    edit one note and create another there, sync, restore by copying the
    files, sync: the spoke stays without both, for good (the hub had marked
    them delivered to that peer id). `gonotes restore` (new
    `restore_cmd.go`, `models/backup_restore.go`) gives the spoke a new peer
    id with its sent marks and sync issues moved over
    (`RenewSyncPeerIdentities`), so the hub serves the whole log again and
    the spoke applies what it lacks: same check, converged after one sync.
  - **`gonotes restore [latest|name|path]`:** verifies both files against
    the manifest, moves the live pair to `data/pre-restore-<stamp>/`, copies
    the set in (temp file, fsync, rename), opens it, and puts the old pair
    back if it will not open. Refuses while a server or another process
    holds the files.
  - **Status:** every attempt is recorded (`recordBackupOutcome`);
    `CurrentBackupStatus` and `GET /api/v1/admin/backups` report the last
    attempt, its error, and whether the backups share the data disk.
  - **Web ⚙ Settings:** a Backups section for admins (last backup, count,
    schedule, place, failure, same-disk warning) with **Back up now**; a
    toast at load when the last backup failed.
  - **TUI:** `Store.BackupStatus`, polled with the sync clock; a failure
    goes to the status line once per distinct failure (local mode reads its
    own record, HTTP mode the admin endpoint; non-admins see nothing).
  - README restore section rewritten; `gonotes backup list` points at the
    command.
  Tests: `models/backup_restore_test.go` (restore and peer renewal in a
  temp working directory, damaged and missing sets, status after a failed
  attempt), a TUI test, headless Chrome (6 checks).

- **N-068** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0032-n076-n073-n077-n068-web-list-render-session` — A session that expired mid-edit
  lost the edit. Done:
  - **Web** (`web/static/js/app.js`): an active tab (key or pointer input
    in the last hour) renews a token over a day old through
    `/auth/refresh` (`maybeRefreshToken`, every 10 minutes); a 401 from any
    request opens a "Signed out" password dialog over the page
    (`reauthenticate`, one for concurrent 401s) and the request is retried
    after signing in; "Go to the sign-in page" is the way out. `checkAuth`
    signs out only on a 401: a 5xx or network failure at load keeps the
    token and retries, saying the server is unreachable.
  - **TUI over HTTP** (`tui/store_http.go`, new `tui/reauth.go`): the store
    renews a token over a day old before a request (looked at hourly);
    a 401 it cannot recover silently (a resumed session holds no password)
    calls `onExpired`, which posts `sessionExpiredMsg`; the root pushes a
    masked password prompt over the current screen, once per burst, asks
    again with the reason on failure, and esc closes it until the next
    expiry. The 401 reason now says to sign in at the prompt, not restart.
  Tests: `tui/reauth_test.go` (refresh, unrecoverable expiry reported and
  recoverable one not, the prompt's lifecycle). Headless Chrome over CDP
  (11 checks, tokens minted with the scratch server's key): refresh of a
  day-old token, expiry mid-edit keeps the text and the save lands after
  signing in, a wrong password keeps the dialog, `/auth/me` blocked at load
  keeps the page. Hand checks: N-093.

- **N-077** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0032-n076-n073-n077-n068-web-list-render-session` — Rendered note content had more
  reach than it should. Done, in `web/static/js/app.js` and `cats_subcats.js`:
  - **Mermaid** `securityLevel: 'strict'` (was `loose`): label HTML is
    sanitized, clicks and `javascript:` links are off.
  - **DOMPurify** (`NOTE_SANITIZE_CONFIG`): `SANITIZE_NAMED_PROPS` prefixes
    note ids and names with `user-content-` (`id` is no longer added to the
    allowed attributes; nothing needed it); form controls forbidden, except
    task-list checkboxes, kept disabled by an `uponSanitizeElement` hook.
  - **Toasts** built from text nodes, never `innerHTML`.
  - **Escaping:** `escapeHtml` now escapes quotes too (it was safe only in
    text, not in the attribute values it is used in); new `jsArg` (JSON,
    then HTML-escaped) for values passed to inline handlers, used for the
    subcategory checkboxes, so "O'Brien" / "it's" now reach
    `toggleEntrySubcat`. Every other inline handler interpolates numbers.
  Headless Chrome over CDP (12 checks): a note's `id="edit-title"` does not
  shadow the form, form controls gone, task checkboxes disabled, a diagram
  label's `onerror` does not run, toast markup shows as text, the
  apostrophe subcategory ticks.

- **N-073** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0032-n076-n073-n077-n068-web-list-render-session` — Avoidable web client costs. Done,
  in `web/static/js/app.js` and `cats_subcats.js`:
  - **No reload after a write:** save, delete, duplicate, batch delete and
    batch privacy patch `state.notes` from their own responses
    (`upsertNote`, `patchNotes`, `removeNotes`). Only the category lists
    are re-read after a save (it can create a category). The stale-write
    path still reloads, to show the winning version.
  - **One filter pass per render:** `updateResultCount` uses the count
    `renderNoteList` just computed (same turn); unchanged rows are reused
    by signature (`rowSignature`), with the selection and checkbox set on
    reuse.
  - **Search** matches a cached lowercase text per note version
    (`noteSearchText`), with embedded `data:` images removed, so short
    terms no longer hit base64 and bodies are not lowercased per keystroke.
  - **Preview categories** come from `state.noteCategoryMap` once loaded;
    before that the fetch draws only if the same note is still selected.
  Headless Chrome over CDP (12 checks); the N-071, N-072 and N-086 checks
  re-run green. Found on the way and fixed in the scratch harness, not the
  app: a sign-in race that left ≈1 run in 3 on `/login`.

- **N-076** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0032-n076-n073-n077-n068-web-list-render-session` — The web list went stale under an
  advanced query, and the "Unsynced" chip filtered nothing. Done:
  - **`notesChanged()`** (app.js) runs after every reload and after a flag
    toggle (patched into the query's rows at once); it re-runs an active
    query through `_refreshAdvancedQuery` (advanced_search.js: debounced
    200 ms, not recorded in history, dropped if the query changed or was
    re-run meanwhile).
  - **Unsynced** now means "the hub has not received it":
    `GET /api/v1/sync/control/unsynced` (`SyncClient.UnsyncedNoteGUIDs`:
    unsent non-relay changes plus push retries and resends; parked items
    excluded, they have their own list). The chip loads the set when
    turned on and on every `notesChanged`, and when the status poll sees
    the pending count move. A server with no sync client hides the chip.
  Tests: `models/sync_unsynced_test.go`. Headless Chrome over CDP against a
  real hub and spoke (11 checks): flag in and out of an `is_flagged`
  query; all unsynced before a sync, none after, only the edited note
  after an edit; the chip hidden on a non-syncing server.

- **N-072** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0014-n070-n086-n071-n072-server-hardening-assets` — The page needed five CDN scripts
  to render a note, marked and mermaid unpinned; offline the pane kept the
  previous note; a stopped server toasted "Failed to fetch" every minute
  under a "Synced" status. Done:
  - **Vendored and pinned** by `scripts/vendor_libs.sh` into
    `web/static/vendor/` (3.6 MB, mostly mermaid) and linked through
    `static.URL`: marked 15.0.12 (what the unpinned URL actually served:
    jsdelivr's root `marked.min.js` stops at 15.x), DOMPurify 3.5.0 (was
    3.0.6, older than several bypass fixes; same API), highlight.js 11.9.0
    with the four languages and both themes, mermaid 11.17.2 (what `@11`
    served), deferred. The hljs theme swap reads both URLs from the link's
    data attributes.
  - **Fallback:** `renderNoteBodyHtml` shows the body as escaped text under
    a notice when marked or DOMPurify is missing or throws; never
    unsanitized HTML.
  - **Server unreachable:** `apiRequest` reports each request's contact
    (`noteServerContact`); two consecutive failures (no response, or
    502/503/504) set the status bar to "Server unreachable" with one toast,
    and the next success restores it and says so. The spoke status poll is
    quiet now, so nothing toasts every minute; a user action still does.
  Headless Chrome over CDP (13 checks, external hosts blocked): no request
  leaves the server, Go highlighting and a mermaid SVG render, the theme
  swap, the fallback (escaped, pane updated), unreachable and back across a
  real server stop and restart.

- **N-071** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0014-n070-n086-n071-n072-server-hardening-assets` — Static assets were versioned by
  hand and had drifted, served `max-age=3600` with no ETag, uncompressed.
  Done:
  - **One helper:** `static.URL(path)` (new package `gonotes/web/static`,
    which now owns the embed) links `/static/<path>?v=<first 10 hex of the
    file's sha256>`. Every page uses it (16 links; landing, login,
    register, setup). A content hash rather than the build commit, which
    the item suggested: unchanged files stay cached across releases, and a
    dirty development build cannot serve stale JS under the same commit.
  - **Serving** (`web/static.go`): a matching `?v` is `immutable` for a
    year; anything else (Monaco's bare vendor paths, a stale `?v`) is
    `no-cache` with an ETag and answers 304. Vendor files used to get a
    year's max-age on bare paths, which a re-vendor would have left stale.
  - **Gzip:** static text compressed once per file and cached;
    `GzipMiddleware` compresses dynamic text responses over 1 KB (the
    note list with bodies, pull pages, HTML).
  Tests: `web/static_test.go`. Headless Chrome over CDP (11 checks): every
  asset on all four pages carries a hash, app.js arrives compressed, all
  load, Monaco activates from the vendored copy, no console errors.

- **N-086** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0014-n070-n086-n071-n072-server-hardening-assets` — The exported spoke config took
  `hub_url` from the admin's `Host` header, so exporting while browsing as
  localhost pointed the spoke at itself. Done:
  - `POST /api/v1/admin/export-spoke-config` accepts `hub_url`
    (`normalizeHubURL`: http/https, a host, no path; else 400); without
    it the Host header is used as before, with `https` when the server
    serves TLS itself. A loopback result (`isLoopbackHubURL`) is exported
    with an `X-Hub-URL-Warning` header; `X-Hub-URL` names what went in.
  - ⚙ Settings gains "Hub address spokes will use", prefilled with the
    page's origin unless that is loopback (then empty, with a hint); the
    warning shows as a toast and keeps the panel open. `app.js?v=23`.
  Tests: `web/api/config_export_test.go`; headless Chrome over CDP (6
  checks, screenshot). Seen on the way: a long toast does not wrap (N-082).

- **N-070** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1202-0014-n070-n086-n071-n072-server-hardening-assets` — Server hardening for a hub
  reachable from a phone. Done, each with a test:
  - **Login throttle** (`web/api/login_limit.go`): failures only, per
    client address (20/15 min) and per address+username (5/15 min), 429
    with Retry-After; a success clears that name. **Timing**: an unknown
    name now costs a bcrypt comparison (`absentUserHash`), and "account is
    disabled" is reported only after the password checks out.
  - **Client address** (`api.ClientAddr`): the connection's, or the
    proxy's header with `GONOTES_TRUST_PROXY=true`.
    `RateLimitMiddleware` uses it (still not installed; login has its own).
  - **Body cap** 32 MB (`GONOTES_MAX_BODY_MB`, `web.ServerOptions`); a
    spoke whose push gets 413 halves its batch, and a single change over
    the cap names the setting.
  - **JWT secret**: unset now means a random key generated once into
    `data/jwt_secret` (0600, `O_EXCL`), with a warning, instead of a
    constant in the source. Sessions signed with the constant end once.
  - **`/sync/push` owner check** (`pushOwnershipError`): a change to an
    item another account owns is refused permanently.
  - **TLS**: `GONOTES_TLS_CERT` + `GONOTES_TLS_KEY` serve HTTPS; the README
    gains "Reaching a hub from outside your network" (Caddy example, proxy
    setting, TUI's `GONOTES_URL`).
  Tests: `web/api/login_limit_test.go`, `web/api/login_throttle_test.go`,
  `models/n070_test.go`, `web/server_options_test.go`, two push tests in
  `models/sync_client_push_test.go`. Runtime: HTTPS with a scratch
  certificate answers, plain HTTP does not, a 2 MB body under a 1 MB cap
  gets 413, the key file is 0600.

- **N-069** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1201-2355-n089-n066-n069-sync-atomic-shutdown` — Shutdown did not wait for work in
  flight. Done:
  - **Requests.** `web.DrainMiddleware` counts requests in flight;
    `web.Drain` (called once `web.Run` returns) refuses new ones with a
    503 (keep-alive connections; rweb has already closed the listener) and
    waits up to 15s for the rest.
  - **Sync.** A cycle that finds the lock held returns `ErrSyncInProgress`
    instead of nil, so `SyncNow` no longer reports success over another
    cycle. `SyncNow` runs under the client's context; `Stop` cancels it and
    waits for the loop to return, and now runs before the exit sync.
    `SyncOnExit` waits for the cycle lock within its 20s budget instead of
    skipping.
  - **Second interrupt.** `secondInterrupt` (main.go) cancels the drain
    and the exit sync, in the server and in the local TUI.
  Tests: `models/sync_shutdown_test.go`, `web/drain_test.go`. Runtime
  check against a slow fake hub: one interrupt during a "Sync now" waits
  for it, then runs the exit sync (7s); a second interrupt cuts both
  short (2s).

- **N-066** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-02, `2026-1201-2355-n089-n066-n069-sync-atomic-shutdown` — No write was atomic across its
  statements. Done:
  - **`dbEngine.Tx`** (`models/store.go`): statements run through a bytdb
    SQL `Session` between BEGIN and COMMIT; an error, a panic or a failed
    statement (even one fn ignored) rolls everything back; a nested `Tx`
    joins the open one. bytdb refuses a write through the plain engine
    from inside its own transaction as a deadlock, so a missed path fails
    loudly rather than hanging.
  - **Wrapped**, each with its change rows, which now fail the write
    instead of being logged: `CreateNote`, `UpdateNote`, `DeleteNote`,
    category create, update and delete, link edits (add, update, remove,
    `SetNoteCategories`), and every `ApplySync*` (row, filing, relay).
    Helpers that wrote through `pubDB` take an engine
    (`insertCategoryFragment`, `insertCategoryChange`, the `record*`
    functions), and relay snapshots read links through the transaction
    (`noteCategoryMappingsJSONOn`).
  - **Privacy moves** commit the destination (note version+1, links,
    change rows) before removing the source copy
    (`removeNoteFromEngine`); `repairNotesInBothDatabases` runs at open and
    keeps the higher-version copy (private on a full tie).
  - Not done: the peer mark after a pulled change stays its own commit (a
    crash between costs one redundant push the hub skips by GUID), and
    pages are not one transaction (N-092).
  Tests: `models/tx_test.go` (commit, rollback, swallowed failure, nested,
  the reentrancy refusal; the both-databases repair). The full suite and
  the N-064/N-065 hub-and-spokes runs pass with no deadlock or rollback
  in any log.

- **N-089** · raised `2026-1201-1908-n059-sync-retry-resend` · closed
  2026-12-01, `2026-1201-2355-n089-n066-n069-sync-atomic-shutdown` — Two gaps where N-059's repairs met conflict
  handling. Done, in `models/sync_client.go` and `models/sync_issues.go`:
  - **Parked for local edits, retried after the push.** `repairPulledChange`
    parks with a reason ending in `reasonLocalEditsWaiting`;
    `retryPullsParkedForLocalEdits` runs after each cycle's push and, for
    those items only, once nothing is owed for the item, applies the hub's
    full copy and clears the issue. A failed repair re-parks with its own
    reason, so it is not retried every cycle.
  - **A queued resend is a local change** in conflict detection
    (`queuedResendAsLocalChange`): authored_at from the note on disk, a
    delete if the item is gone. A local win skips the pulled change whole
    (the resend claims every field); a remote win is carried by the
    resend, which is built from disk when sent.
  Tests: `models/sync_n089_test.go`; the resend test fails without the
  check (the older remote edit wins, no conflict logged).

- **N-063** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-01, `2026-1201-2338-n064-n065-n063-sync-ownership` — Conflict detection counted local changes the
  hub already had, so every pulled edit to a note edited here at any time
  went through last-writer-wins (a behind clock could discard the later
  edit) and into the conflict log, which kept the whole remote change,
  private note text included, in the unencrypted public database. Done:
  - **Pending means unsent.** `GetPendingNoteChanges` and
    `GetPendingCategoryChanges` take the hub's peer id and skip changes
    already marked delivered to it; `DetectNoteConflict` /
    `DetectCategoryConflict` pass it.
  - **The log keeps field lists, not text.** `InsertSyncConflict` writes
    each side as `conflictLogEntry`: identity, operation, times, user and
    `fragment_fields` (the bitmask). `scrubSyncConflictLog` reduces older
    rows at every open (a `LIKE` on the old `"fragment":` key, so a clean
    database costs one empty query); an unparsable row is emptied to `{}`.
  Tests: `models/sync_conflict_pending_test.go`. Without the filter, a
  pulled edit against an already-pushed create loses to it and is logged.

- **N-065** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-01, `2026-1201-2338-n064-n065-n063-sync-ownership` — The hub's user-scoped pull joined each
  change row to its note or category row, so a hard-deleted category's
  delete never reached the user's other spokes, and a note that flipped
  privacy (moving databases, its earlier rows left behind) reached a new
  spoke as the flip alone. Done:
  - **Filter on the change row's owner** (`change_user`) in
    `GetUnsentChangesForPeer`, `GetUnsentCategoryChangesForPeer` and
    `CountUnsentChangesForPeer`, which N-064 made every new row carry.
  - **Backfill** at every open (`models/sync_change_owner.go`): a blank
    owner is taken from the entity row in either database, soft-deleted
    included, or from another change row for the same entity (a deleted
    category's pushed create). Rows with neither stay blank, served to
    nobody, as before.
  - **No item from part of it.** A relay (operation 9) for a note or
    category this machine lacks must claim every field (a note's five row
    fields, body not a diff); otherwise it is a permanent refusal, which a
    spoke repairs from the hub's full copy (N-059) and a hub answers with a
    full resend. Hubs have recorded whole relayed creates since `2b71acc`;
    a category create's relay is now a snapshot of the row as well.
  Tests: `models/sync_change_owner_test.go`; the two hub-side tests fail on
  the old join. Test fixtures that sent two-field relayed creates and
  snapshots, a shape no hub sends, now send whole ones. Runtime check (hub
  and three spokes): the delete reaches the second spoke, and a spoke that
  joins after the flip gets the note whole, private, with its body and tags.

- **N-064** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-01, `2026-1201-2338-n064-n065-n063-sync-ownership` — Ownership was lost in
  transit. **Confirmed at runtime** (a scratch hub and two spokes, each
  registered before its first pull): the hub's category reached spoke 1
  invisible, so the note filed under it showed no categories, and spoke 2
  saw neither that category nor spoke 1's relayed one. Done:
  - **The spoke stamps what it pulls.** Every pulled change, and the hub's
    full copy fetched for a repair, is applied as the hub account the spoke
    logged in as (`pulledChangeOwner`, `models/sync_client.go`), mirroring
    the hub's push handler. The hub only serves a spoke its own account's
    changes, so that is always the right owner.
  - **Rows name their owner.** The hub's own category create, update and
    delete rows, a note's refiling row, every relay recorded by
    `ApplySync*`, and compacted changes (`compactedChangeOwner`: the item's
    owner, else the latest change that names one) now carry it in
    `change_user`.
  - **Repair.** `AdoptOrphanedSyncedRows` gives ownerless notes and
    categories to the hub account at each login. Checked on an upgrade: an
    old hub and old spoke leave the category invisible; the new spoke binary
    on the same data shows it and logs one row adopted.
  Tests: `models/sync_owner_test.go` (pull stamping, including the
  snapshot repair; owner on every row kind; compaction; the repair). The
  first two fail without the fix. The runtime check passes after it.

- **N-067** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-01, `2026-1201-2328-n067-unsaved-edit-guard` — The web form dropped unsaved edits without asking
  (list rows, Escape in any input, `n`/`e`, a clipboard summary landing, tab
  close or reload). Done, in `web/static/js/app.js`:
  - **Dirty check** compares the form (fields, tags, category cards via
    `_snapshotCategoryEntries`) to its baseline instead of an event flag.
  - **`confirmDiscard()`** on every in-app exit (`selectNote`, `newNote`,
    `editNote`, `cancelEdit`, logout, the clipboard summary);
    **`beforeunload`** asks on close and reload.
  - **Draft** in localStorage at `gonotes-draft:<user>:<note GUID>`, every 2s
    and on pagehide; offered when the note is next edited or at load (with
    a live stamp so another open tab's draft is skipped). Never for private
    notes.
  - **Undo summary** button restores the pre-summary body (one level).
  - Also: Escape cancels only from the form's own fields; `e` on the note
    being edited no longer refills it; a late body summary is dropped.
  Checked in headless Chrome over CDP (50 checks); real browsers: N-091.

- **N-088** · raised `2026-1201-1908-n059-sync-retry-resend` · closed
  2026-12-01, `2026-1201-1941-n088-sync-attention-review` — Items sync parked
  as needing attention could only be counted (or one named) and dismissed
  through the API, and the web banner showed them only when a sync was due.
  Done:
  - **API.** `GET /api/v1/sync/control/attention` lists every parked item
    (`{"items": [...]}`; the status keeps its first 20), with title and a new
    display-only `note_id` (`SyncIssue.NoteID`, `SyncClient.AttentionItems`).
  - **Web.** The banner shows parked items whether or not a sync is due,
    with Review, which opens a "Could not be synced" list at the top of the
    ⚙ panel's Sync tab: direction, age, reason, Open (notes here), Dismiss,
    Dismiss all behind a confirm. Read on tab show, after a dismissal, and
    when a poll finds the count changed.
  - **TUI.** The status line says "⚠ … — S to review" when nothing is due;
    the sync dialog names the first three and `a` opens
    `tui/sync_attention.go` (enter opens the note, `d` dismisses, `D`
    dismisses all after a confirm, scrolls past the terminal's height).
  Checked end to end against a scripted hub in headless Chrome, and the
  HTTP store against the live spoke; not run in a real terminal (N-090).

- **N-062** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-01, `2026-1201-1922-n062-conflict-loser-push` — A conflict's losing edit was still pushed: after
  a pull resolved a conflict, the spoke's unsent edits went out as recorded,
  the hub (no last-writer-wins on apply) patched them onto the winner and
  never handed the result back, and the two sides diverged (confirmed by
  test). Done, in `models/sync_conflict_settle.go`:
  - **Rewrite after resolving.** The item's unsent changes become one
    change carrying it as it stands here, literal values, for the fields
    they claimed (`compactNoteGroup` / `compactCategoryGroup`, a group of
    one included). Not a full snapshot, as the item suggested: that would
    write fields this spoke never edited over the hub's newer values.
  - **Local wins** now applies the losing change's fields no local edit
    claims (they were skipped, a divergence the other way), keeping the
    later authored_at. **A hub delete** retires the unsent edits instead.
    **Categories** had the same hole (remote always wins there) and get the
    same rewrite. A rewrite that fails queues a full resend (N-059).
  - No hub-side `authored_at` guard: the spoke fix is enough for this.
  Tests: `models/sync_conflict_settle_test.go` (pull against a scripted
  hub, then the captured push applied on a database playing the hub, both
  sides compared: remote wins, local wins and a page served twice, hub
  delete, category; `ResolveConflict`'s rules). All four sync tests fail
  without the fix; mutations (skip the uncontested fields, losing
  authored_at, rewrite claiming every field) each fail one. Not run against
  a live hub and spoke pair.

- **N-059** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-12-01, `2026-1201-1908-n059-sync-retry-resend` — A sync cycle treated changes that did not land as
  delivered: push marked a refused change delivered, pull acknowledged a page
  whose changes failed to apply, with `last_error` empty. Done:
  - **The hub says whether to retry.** `SyncPushRejection.Retry`. The apply
    path marks failures that are the change's own fault
    (`permanentApplyErr`, `models/sync_refusal.go`: a diff that will not
    patch, an update to a missing note, an undecodable fragment, an unknown
    operation); everything else, i.e. storage errors, is retryable. With
    `hold_after_refusal` on the request (opt-in, so older spokes keep their
    behaviour) the hub refuses an item's later changes in the same push
    after one is refused, with the same `Retry`, which keeps a retried
    change from landing after its successors. The push loop moved into
    `models.ApplyPushedChanges`.
  - **The spoke settles each refused item** (`settlePushBatch`): `Retry`
    leaves its changes pending and ends the push for this cycle; anything
    else, or `maxSyncAttempts` (3) cycles of `Retry`, marks them delivered
    and queues a full-snapshot resend, operation 9 built from disk when it
    is sent (`buildResendChange`), which also supersedes the item's later
    unsent changes. A resend the hub refuses too parks the item.
  - **Somewhere to go.** `sync_issues` (public DB, per item and direction:
    `retry`, `resend`, `attention`; `models/sync_issues.go`). The status
    gains `push_retrying`, `pull_retrying`, `needs_attention` and
    `attention` (titles, reasons); pending counts queued resends; TUI and
    web summaries name what is unresolved instead of the raw refusal count
    (`sync.js?v=6`). `POST /api/v1/sync/control/attention/dismiss` clears
    parked items (no UI yet: N-088).
  - **Pull.** A transient apply failure stops the pull and fails the cycle
    (so `last_error` says why) without acknowledging the page, up to
    `maxSyncAttempts`; a permanent one is repaired from the hub's
    `/sync/snapshot` copy unless the item has local edits waiting, else
    parked. A page from an older hub (marked on serve) is settled at once.
  - Found on the way: `ApplySyncCategoryUpdate` reported success for a
    category the receiver did not have, recording a relay for an edit that
    landed nowhere; now a permanent refusal (a resend creates it).
  Tests: `models/sync_client_push_test.go` (resend in full, retry then land,
  give up after the cap with a bounded request count, park and dismiss),
  `models/sync_issues_test.go` (hub classification and hold-back, category
  update, pull not acknowledged then settled, repaired from the hub's copy,
  parked with local edits, older hub), `tui/sync_test.go`,
  `web/api/sync_control_test.go`. Mutations (pull acks on a transient
  failure, no resends, transient refusals marked, diff failure unmarked)
  each fail at least one. Not run against a live hub and spoke pair.

- **N-061** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-11-18, `2026-1118-1516-reliability-perf-usability-review` — TUI saves that half-succeeded did quiet
  damage. A save writes the note, then reconciles its categories, and the
  form treated a failure of the second step as a failure of the whole.
  - **Duplicates.** A new note was created, the category step failed, the
    form kept no id, and every retry created another note. On an existing
    note the retry named the pre-save version and was refused as stale
    against the user's own save. Done: `adoptSavedNote` (`tui/form.go`)
    makes the form an edit of the note that was written, with only the
    Categories field still counted as unsaved; the status says the note was
    saved and its categories were not.
  - **Stripped categories.** A failed category prefill left the field empty
    with no message, and the save replaced the note's links with that empty
    field. Done: the form tracks the prefill (`catsPrefillState`). While it
    is loading a save waits and says so; if it failed, the status says so
    and saves run in `categoriesAddOnly` mode (`tui/commands.go`), which
    keeps every stored link and adds or re-selects what is typed.
  - Also: the prefill reply carries its note id and a form ignores another
    note's; text typed before the reply arrives is kept after the stored
    set, not overwritten.
  `tui/form_partial_save_test.go`, six tests; with the two fixes disabled
  three fail, one of them with "categories after the save = []".

- **N-060** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-11-18, `2026-1118-1516-reliability-perf-usability-review` — Push sent one batch of 100 per cycle. Done:
  `pushChanges` loops until the unsent stream is empty (`pushBatchSize` 100,
  bounded by `maxPushBatches` and by a no-progress check that errors if a
  batch starts with the change the previous one started with). Each batch
  is `pushBatch`. Found and fixed on the way, since a longer loop makes it
  likelier: `doAuthenticatedRequest` retried after a 401 with the request
  body already read to its end, so a push retried after a token expiry
  reached the hub with no changes in it, was answered success, and the
  batch was then marked delivered; the body is now rewound first. Hub
  rejections are recorded on the client and reported (see N-059, which
  stays open for the retry policy). `models/sync_client_push_test.go`: 237
  notes go out as 100/100/37 with none repeated and none left pending;
  rejections reach `GetStatus` and clear after a clean push; the retried
  push carries its changes (fails with the rewind disabled). `sync.js?v=5`.

- **N-058** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-11-18, `2026-1118-1516-reliability-perf-usability-review` — At window widths of 1024px and below, the
  preview and edit pane was off-screen and nothing opened it. The stylesheet
  parks `.right-panel` past the right edge there and only `.right-panel.open`
  brings it back, and no code ever set `open`: in a half-screen window,
  selecting a note, New and Edit all appeared to do nothing. Confirmed by
  measuring in headless Chrome at 1000px and 700px (pane `left` equal to the
  viewport width). Done: `setRightPanelOpen` (`web/static/js/app.js`) opens
  the drawer from `selectNote` and `showEditMode` and closes it from
  `clearPreview` and from cancelling a never-saved note; a back arrow in the
  preview header (`btn-right-panel-close`, shown only at these widths)
  returns to the list; the drawer is `min(100%, max(60%, 560px))` wide.
  `app.css?v=20`. Re-measured at 1400, 1000 and 700px, 19 checks, plus a
  screenshot at 900px. This is the narrow half of N-054's hand check, which
  had covered the filter row and not the pane.

- **N-057** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-11-18, `2026-1118-1516-reliability-perf-usability-review` — `POST /api/v1/setup/apply` let anyone who
  could reach the port rewrite the server's `.env`. Its only guard was "sync
  is not enabled", which is true of every hub and standalone server. Three
  things were wrong and all are fixed (`web/api/config_import.go`):
  - **Who:** with no accounts (first run) it stays open, the case it exists
    for; once an account exists it requires an admin. `setup.js` now sends
    the signed-in token, so an admin can still apply from `/setup`.
  - **What:** values are refused if they contain a line break, which would
    have added an environment variable of the sender's choosing.
  - **How:** it overwrote the whole file, deleting anything else kept there,
    `GONOTES_ENCRYPTION_KEY` included (the private database would then not
    open at next start). It now merges through `setEnvFileValues`, one
    temp-file-plus-rename for all keys, and creates `config/cfg_files/` on a
    fresh data directory. Values containing `#` are quoted so the loader
    reads them back whole.
  Tests: `web/api/setup_apply_test.go` (unauthenticated and non-admin 403,
  multi-line 400, admin 200, first-run 200) and three in
  `config_env_test.go`, one of which round-trips values through the real
  loader. Left for N-086: `hub_url` taken from the `Host` header.

- **N-056** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-11-18, `2026-1118-1516-reliability-perf-usability-review` — The web save path could store an empty body
  and could not be guarded against stale writes in msgpack mode. Found by
  review, then traced further: the msgpack library's script URL
  (`unpkg …@latest/dist/msgpack.min.js`) has been a 404 since before the tag
  was added, so the encoded path **never ran in a browser** and both defects
  were latent. Had the URL been corrected, any save of a body past about
  100 KB would have erased it with a success toast (the encoder spread every
  byte as a call argument, threw, and the fallback sent a plain `body` that
  the server ignored under the msgpack header). Done:
  - Server: `MsgPackBodyRequest` accepts a plain `body` when `body_encoded`
    is empty and carries `expected_version`; `MsgPackBodyResponse` carries
    `version` (`models/msgpack.go`). `web/api/msgpack_body_test.go` fails on
    the old code with "stored body is 0 bytes".
  - Client: the encoder converts in 32 KB chunks; `USE_MSGPACK_ENCODING` is
    now `false` and the dead script tag is removed, since base64-of-msgpack
    is larger than the JSON string it replaced.
  - A live defect on the plain path, fixed alongside: flagging a note and
    then saving it from the same tab was refused as stale on every retry
    (the flag bumps the version, the tab kept the old one, and a stale 409
    never refreshed it). `toggleNoteFlag` now takes the version from the
    response, `editNote` re-reads the note once the lease is held, and a
    stale 409 asks: save over the other change (keeping its tags and flag,
    which the form cannot edit) or keep editing. `app.js?v=20`.
  Checked in headless Chrome against a scratch server, 18 checks: a 300 KB
  body saved through the form and read back intact, the form opening on
  text changed behind the tab's back, a mid-edit change producing 409 then
  200 after one prompt, and flag-then-save succeeding first time.

- **N-055** · raised `2026-1118-1516-reliability-perf-usability-review` · closed
  2026-11-18, `2026-1118-1516-reliability-perf-usability-review` — Nothing backed the notes up. Both databases
  were the only copy that did not follow every edit (sync relays mistakes
  faithfully). Done: `models/backup.go` takes a consistent online copy of
  both engines (`Engine.BackupTo`, no pause, private copy stays ciphertext)
  into `<dir>/data/backups/<UTC stamp>/` with a manifest, published by
  directory rename so a set is whole or absent. Unchanged data is not
  backed up again (content hash against the newest set), so rotation's
  slots hold distinct states. Default: every 24h, keep 7, timed from the
  newest set so short daily sessions still add up; `GONOTES_BACKUP_INTERVAL`
  (`off` disables), `GONOTES_BACKUP_KEEP`, `GONOTES_BACKUP_DIR`. Runs in the
  server and in the local-mode TUI. On demand: admin
  `POST /api/v1/admin/backup`, `GET /api/v1/admin/backups`, and
  `gonotes backup` / `gonotes backup list` (the first needs the server
  stopped and says so, naming the endpoint). Tests cover restore-by-opening,
  unchanged skip, rotation (which caught a same-second naming bug where a
  new set could be pruned by its own pass), stale staging sweep, the
  schedule, the encrypted copy, and the API's admin gate. Run end to end on
  a scratch server. Raised N-085.

- **N-053** · raised `2026-1013-1525-ui-reorder-filter-bar-sync-panel` · closed
  2026-10-13, `2026-1013-1922-n053-regex-placeholder` — Regex placeholder left
  behind by Clear/Reset. Done: one helper,
  `syncRegexControls` (`web/static/js/app.js`), sets both the button's
  `active` class and the search placeholder from `state.filters.regex`, and
  `toggleRegex`, `clearSearchBar` and `clearAllFilters` all call it instead of
  touching the controls themselves. `app.js?v=18`. Checked in headless Chrome
  against a scratch server: regex on, then Clear or Reset, gives back
  "Search by text or ID..." and an inactive button.

- **N-030** · raised `2026-0819-1410-web-batch-delete` · closed
  2026-10-11, `2026-1011-2314-n050-n051-n030-db-lock-stale-jwt` — Batch-delete fix vs. the user's real bug. Closed on the item's
  own condition: the symptom hasn't come back. None of the 21 session docs
  since 2026-08-19 reports deleted notes reappearing (searched for
  reappear/resurrect/undelete/came back; the only hits are unrelated). If
  deleted notes ever do come back, that is the sync path and gets a new item.

- **N-051** · raised `2026-1004-2039-n025-account-rename-merge` · closed
  2026-10-11, `2026-1011-2314-n050-n051-n030-db-lock-stale-jwt` — Stale JWT GUIDs. `JWTAuthMiddleware` now looks up the token's
  account on every authenticated request (`currentUserForToken` in
  `web/middleware.go`). A GUID no account holds, or a disabled account (the
  rule Login and Refresh already apply), is treated as unauthenticated, so
  `RequireAuth` answers 401: the web UI goes to `/login`, and the TUI's HTTP
  store re-logs in silently. Username and admin come from the record, not the
  claims. No cache: one indexed read in memory is cheap, and a cache would need
  invalidating from the in-server reconcile, which is the same gap again.
  Checked with `web/api/auth_stale_guid_test.go`: after a merge the old token
  gets 401 on GET and POST `/notes` (on the old middleware it got 200 and an
  empty list), signing in again works, and a rename keeps the session. Full
  suite green.

- **N-050** · raised `2026-1004-2039-n025-account-rename-merge` · closed
  2026-10-11, `2026-1011-2314-n050-n051-n030-db-lock-stale-jwt` — Two processes on one database. bytdb bumped v0.11.0 → v0.21.2
  (btypedb v0.7.0 → v0.9.0). Every open engine now holds a `<db>.lock` flock,
  and a second `InitDB` fails with `models.IsDBLocked`, worded for a person
  (`models.LockedMessage`). `main` prints it as a plain stderr line ahead of
  the structured log. `openDatabases` now closes the public engine when the
  private open fails, so a failed open leaves nothing locked. `runTui`'s
  server fallback now fires only on the lock: a corrupt WAL or a bad key is
  reported instead of being redirected to someone else's notes. `account`'s
  health probe stays as the friendlier message, since it names the server's
  URL, with the lock as the backstop. README, the gonotes skill, comments and
  `.gitignore` (`*.bytdb.lock`) updated. Checked with the full suite on the
  new bytdb, new `models/db_lock_test.go`, and a scratch server: `account
  list`, `export-md` and `tui --local` beside it are all refused, naming the
  holder PID. The `runTui` fallback itself wasn't driven end to end (that
  needs a second server on 8444, which here is the user's live one).

- **N-015** · raised `2026-0817-1420-gonotes-note-locks` · closed
  2026-10-05, no session doc — Mobile parity. The app is
  `github.com/rohanthewiz/gonotes_mobile`, not cats-mobile, which is the cats
  agent client and has no notes. It is now
  Go on grmob, on its `master` since 2026-10-05 (`ec71de1`). The Kotlin
  spoke is archived in that repo. Re-checked 2026-10-05:
  - **Locks and version guards: not applicable.** The app calls only the
    auth and `/sync/*` endpoints, never `/notes`. Sync apply sits outside the
    lock protocol by design, and the hub bumps `version` on apply, so a held
    form gets the stale-write 409 instead of a silent clobber.
  - **Sync affordance: done.** Hub setup, prompt/auto sync with a due banner
    and snooze, and sync-now. Background sync while the app is closed is
    gone with the Kotlin WorkManager job: grmob has no equivalent yet.
  - **Duplicate action: done**, with the same dialog as gonotes.
  - **Hub protocol: verified end to end.** The app's e2e test
    (`internal/spoke/e2e_test.go`) drives two phones and the REST API against
    a real hub built from this repo: push, pull, relay between phones,
    refiling relay, delete, checksum parity. That test found the hub's
    filing-relay gaps (N-052, fixed in `cf561e2`). The phone's workaround
    is removed (`7b00746`), so it needs a hub at or past `cf561e2`.
  - **Parity:** everything a user does on the web UI except server-only
    features (admin, invites, edit locks, hub compaction) and Mermaid
    rendering.

  Closed because every point above is resolved. The remaining mobile work
  (device checks, iOS run, background sync, share intents) is tracked in
  gonotes_mobile's own `ai_docs/todo/next-list.md`, not here.

- **N-052** · raised `gonotes_mobile:2026-1005-0132-grmob-rewrite-gonotes-parity`
  · closed 2026-10-05, no session doc (branch `roh/relay-categories`) — The
  hub dropped note filing from its relays, which affects desktop spokes as well
  as the phone. The mobile e2e test found three gaps:
  - A create's relay carried only the plain fields.
  - A categories-only update returned early in `ApplySyncNoteUpdate`, so it
    was never relayed. Desktop's own refiling is exactly this shape.
  - An update's relay snapshotted the links *before* the caller applied the
    new mapping, so it relayed the old filing (`null` for a first filing,
    which peers apply as "unfile").

  Done: both apply functions now land the mappings themselves
  (`applyIncomingFiling`), between the note write and the relay record. The
  create relay claims the categories bit when the incoming change did. A
  categories-only update leaves the note row and its version alone.
  `models/sync_relay_categories_test.go` covers each gap and fails on the old
  code. The mobile app's `filingEcho` workaround can now go.

- **N-005** · raised `2026-0812-1306-monaco-editor-option` · closed
  2026-10-04, `2026-1004-2338-n005-drop-monaco-locales` — Binary size from the vendored Monaco. **Locales dropped; the
  TypeScript language kept by the user's choice.** The 9 non-English
  `vs/nls.messages.*.js` bundles (1.8MB) never load: editor.main.js's
  `nls.messages-loader` fetches one only when `require.config` sets
  `'vs/nls': { availableLanguages }`, which `monaco_editor.js` never does.
  So removing them leaves the full `monaco.*` API intact, with no need to
  relax "full" mode. They are deleted from the vendor dir, and
  `scripts/vendor_monaco.sh` strips them on every re-vendor. The binary went
  from 48.8MB to 47.0MB. The headless-Chrome Monaco run passes with no
  locale request and no 404. `vs/language/typescript` (5.5MB) stays,
  because dropping it would remove `monaco.languages.typescript`, part of
  the full build that was asked for.

- **N-007** · raised `2026-0812-1306-monaco-editor-option` · closed
  2026-10-04, `2026-1004-2329-n007-monaco-e2e-paste-fix` — The Monaco editor was exercised end to end in headless Chrome
  over CDP, and that **found a bug: image paste inside Monaco had never
  worked.** Monaco's own paste controller registers a capture-phase paste
  listener on the container it's created in, before `setupImageHandlers`
  ran, so it cancelled the event and stopped immediate propagation, and the
  resize dialog never opened. Fixed by moving the app's paste, dragover and
  drop handlers to the container's parent (capture on an ancestor runs
  first), acting only on targets inside Monaco. Also: cache-buster to
  `monaco_editor.js?v=3`, and the toggle tooltip no longer claims a CDN
  load. Passing in the run:
  - activation from the vendored copy
  - typing mirrored into the textarea and saved
  - toggling mid-edit in both directions
  - image paste and drop through the dialog, undoable in one step
  - paste into the plain textarea unaffected
  - note switching without cross-note undo
  - the preference surviving a reload
  - no console errors
  The script stayed in the scratchpad, and the harness is now a saved
  memory (`cdp-browser-harness`).

- **N-022** · raised `2026-0818-1824-sync-prompt-mode-and-compaction` · closed
  2026-10-04, `2026-1004-2318-n022-compact-one-note` — Compaction was all-or-nothing per peer. Done backend only, by
  the user's choice (no web or TUI button, since pending rows are invisible
  to users). `models.CompactNotePendingChanges` / `PreviewNoteCompaction`
  (`models/sync_compact_note.go`) collapse one note's pending tail with the
  whole-log machinery (`groupNoteChanges`, `compactNoteGroup`) and leave
  every other note and category alone. Counts are that note's. Ownership is
  checked against the note row in either database, soft-deleted included,
  so a tail ending in a delete still compacts. Unknown and foreign notes get
  the same `ErrCompactNoteNotFound`. Exposed as `?note_guid=` on `GET` and
  `POST /api/v1/sync/control/compact` (404 for the error) via
  `SyncClient.CompactNote` / `PreviewCompactNote`. The decline rule moved
  into `noteGroupCompactable`, shared by both previews. New
  `models.ResetSyncClientForTest` lets API tests stand up a spoke.

- **N-023** · raised `2026-0818-1824-sync-prompt-mode-and-compaction` · closed
  2026-10-04, `2026-1004-2055-n023-push-carries-no-relays` — A spoke's push batch was thought to carry the relay
  (operation 9) rows it records while pulling. Measured, and it doesn't:
  `applyChangeWithConflictDetection` marks each pulled change as delivered
  to the hub (`MarkChangeGUIDSyncedToPeer`, added in `cff9559`, the same
  relay work whose follow-up raised this), so `GetUnifiedChangesForPeer`
  never returns them for the hub's peer. A relay reaches a push only if that
  best-effort mark fails or the process dies between apply and mark. That
  costs one entry, once: the hub skips it by GUID and accepts it, and the
  spoke then marks it. No filter added. The hub direction must keep
  returning relays, since they are what other spokes pull.
  `TestASpokesPushCarriesNoRelaysItPulled` drives a mixed pull (relayed
  create, update, privacy flip, delete, category create and rename) through
  the real apply path and checks the push batch. With the mark removed, it
  fails on all seven relays.

- **N-026** · raised `2026-0818-1934-spoke-user-guid-alignment` · closed
  2026-10-04, `2026-1004-2051-n026-current-hub-identity` — Spokes with more than one hub were untested, and testing them
  found a bug. A spoke keeps a `sync_state` row for every hub URL it has
  used. When the stale hub's URL sorted first, the old `LIMIT 1` lookup
  returned that hub's GUID, so a newly registered account (and
  `account rename`/`merge`) adopted a GUID no incoming note carries, until
  the next server start rewrote every row back. Done: `currentHubState`
  treats the most recently active row as the current hub, and
  `hubIdentityForUsername` consults only that row. An earlier hub never
  stands in, even before the new hub's first login. `NewSyncClient` stamps
  its hub current (`MarkCurrentHub`), and `RecordHubIdentity` stamps
  `updated_at`, so switching back to an old hub works too. No env var is
  read, because `gonotes account` may run without the server's settings.
  `RecordedHubIdentities` marks `Current`. `account list` advises only on
  the current hub, labels the others "earlier hub", and the dry-run preview
  follows the same rule. Tests cover both URL orders, a not-yet-logged-in
  new hub, switching back, startup and align, and the list output.

- **N-049** · raised `2026-1004-n016-bulk-lock-gate` · closed 2026-10-04,
  `2026-1004-2045-n049-category-link-lock-gate` —
  The per-note category writes skipped the lock gate, so a second session
  could refile a note another session's form held and that form's save would
  write its own set back over it. Done: all four link routes
  (`POST`/`PUT`/`DELETE /notes/:id/categories/:category_id` and the whole-set
  `PUT /notes/:id/categories`) call `authorizeNoteWrite`, and `localStore`'s
  five link writers call `AuthorizeNoteWrite`, as `UpdateNote` does. The
  premise was half right: the web form does send the token (`leaseHeaderFor`
  matches every `/notes/:id/...` path), but `httpStore`'s link writers did
  not, so gating alone would have refused the TUI's own save over HTTP. They
  now send `lockHeaders` and return the typed `*NoteLockedError` on a 409 with
  reason `locked`. Only that reason is converted: attach's other 409
  ("already added") stays a plain error. The fakeStore and the fake API gate
  the same way. The web batch bar already reports a 409 as a per-note
  failure, so a held note shows up in its summary.

- **N-025** · raised `2026-0818-1934-spoke-user-guid-alignment` · closed
  2026-10-04, `2026-1004-2039-n025-account-rename-merge` — A local account
  named differently from `GONOTES_SYNC_USERNAME` was diagnosed but couldn't
  be fixed in the app. Done as a CLI subcommand, `gonotes account list|rename|merge`
  (`account_cmd.go`, `models/account_admin.go`), not a web endpoint. The
  repair rewrites the identity of the account a web session is signed in
  as. `list` shows each account, what it owns, and the recorded hub
  identity, and prints the command that fixes a mismatch. `rename` handles
  the case where only the misnamed account exists. `merge` handles the case
  where the old advice was followed and both exist: it re-points every row
  and deletes the source last, so a crashed merge re-runs. Both then run
  `AlignLocalUserWithHub` so the hub GUID is adopted at once. Merge carries
  admin rights over and names any category names the two accounts share; it
  doesn't combine them. Along the way: the identity sweep missed
  `saved_queries` (added after it), so a reconcile left saved queries under
  the old GUID. The sweep and the new counters now share one inventory,
  `userGUIDRefs()`. Checked end to end with a real hub and two spokes. It
  raised N-050 (no cross-process DB lock) and N-051 (stale sessions after a
  GUID change).

- **N-016** · raised `2026-0817-1420-gonotes-note-locks` · closed 2026-10-04 —
  The category screens had no lock gate. The premise had already changed:
  subcategory rename (N-001, `f885eec`) is a bulk note operation that rewrites
  every filed note's link, and an open form's save would write the old name
  back. Done: `models.RenameSubcategory` finds every target in both databases,
  checks them with `AuthorizeBulkNoteWrite`, and only then writes. A lease
  held by any session, the caller's own included, blocks the rename, and a
  refusal changes nothing. The refusal is a `*NotesLockedError` that lists
  every blocking lease. Over HTTP it is a 409 with reason `notes_locked`, and
  `httpStore` turns it back into the same type. It is not a
  `NoteLockedError`, so the TUI shows a status line, not the one-note
  contention dialog. `InitTestDB` now empties the lock registry, because leases
  leaked by earlier tests were landing on reused note ids. Category rename and
  delete don't touch note links, so they need no gate.
- **N-048** · raised `2026-1003-1606-n034-saved-queries` · closed 2026-10-03, `2026-1003-2009-n048-tui-save-forget-queries` —
  The TUI query screen showed saved and recent queries but could not name one or forget a row. Done: `SaveQuery` / `DeleteSavedQuery` sit next to `RecordQuery` on the Store seam (local → `models`, HTTP → `POST`/`DELETE /api/v1/notes/query/saved`). A syntax refusal comes back as the positioned `QueryError` in both modes, and an already-gone row is not an error. On the query screen, `ctrl+s` (and ⌘S) opens the shared name prompt, prefilled when the text is already saved. `shift+delete` (or `ctrl+x`) forgets the highlighted ☆/↺ row and re-completes. A `✓` line acknowledges both, and the footer shows forget only on a stored row. Tested against the fake store, the HTTP wire and the real local store.
- **N-012** · raised `2026-0817-1046-tui-subcategory-support` · closed 2026-10-03, `2026-1003-1628-n012-subcategory-any-match` —
  Toggling several subcategories meant AND only, in both UIs. Done: an all/any switch, with AND still the default. `models.SubcategoryMatch` and `GetNotesByCategorySubcategoryMatch` (plus `GetNotesByCategoryAndAnySubcategory`), and the API takes `subcats_mode=any`. The TUI subcategory screen flips with `m`, and the heading and list title end in `(any)`. The web chips get a leading `all of` / `any of` button, and the query string shows `match:any`. Checked in headless Chrome against a scratch server.
- **N-034** · raised `2026-0909-1858-advanced-sql-search` · closed 2026-10-03, `2026-1003-1606-n034-saved-queries` —
  The query bar had no note-link completion, no saved queries, and kept history in `localStorage`. Done: `guid = ` completes notes by title (or GUID prefix, or a pasted link) and inserts the GUID. Saved queries and history live server-side in `saved_queries` (private DB, `models/saved_query.go`) behind `/api/v1/notes/query/saved` and `/query/history`. The completer leads an empty box with them, so web and TUI share them. The web bar saves (☆, ⌘S), forgets (`Shift+Delete`, ×) and uploads its old `localStorage` list once. Checked in Chrome against a scratch server.
- **N-009** · raised `2026-0817-0015-tui-mouse-filter-and-store-identity` · closed 2026-09-23, `2026-0923-1124-medium-next-items` —
  TUI `--local` / `--remote`. Done: `gonotes tui --local` skips the probe and fails rather than use a server; `--remote` fails rather than use local notes (`decideForcedStore`, `main.go`).
- **N-014** · raised `2026-0817-1420-gonotes-note-locks` · closed 2026-09-23, `2026-0923-1124-medium-next-items` —
  The web UI didn't take leases. Done: `app.js` "Note Leases" acquires in `editNote` (asking before taking over), renews every 30s and on tab focus, releases on preview/new note/`pagehide`. `apiRequest` sends the token for the leased note. Checked in Chrome against a scratch server.
- **N-020** · raised `2026-0818-1739-duplicate-note-dialog` · closed 2026-09-23, `2026-0923-1124-medium-next-items` —
  One request per category link. Done: `PUT /api/v1/notes/:id/categories` replaces the whole set (`models.SetNoteCategories`: validate first, diff, one sync change). The web save, web duplicate, TUI form sync and TUI duplicate all use it.
- **N-024** · raised `2026-0818-1859-sync-relay-convergence-and-followups` · closed 2026-09-23, `2026-0923-1124-medium-next-items` —
  The hub's change log was never compacted. Done: `models.CompactHubChangeLog` (`sync_hub_compact.go`) collapses quiet entities to full op-9 snapshots and tombstones the superseded GUIDs. Admin `POST /api/v1/admin/sync/compact` or `GONOTES_HUB_COMPACT_INTERVAL`.
- **N-027** · raised `2026-0819-1410-web-batch-delete` · closed 2026-09-23, `2026-0923-1124-medium-next-items` —
  Batch failures stacked one toast per note. Done: `apiRequest` takes `quiet: true`; the batch loops use it and summarise once.
- **N-029** · raised `2026-0819-1410-web-batch-delete` · closed 2026-09-23, `2026-0923-1124-medium-next-items` —
  The batch **Set Category** / **Toggle Privacy** buttons threw TypeErrors. Done: **Add Category** (keeps existing categories, comma-separated, creates unknown names) and **Toggle Privacy** (a mixed selection converges, via new `PUT /api/v1/notes/:id/privacy`).
- **N-006** · raised `2026-0812-1306-monaco-editor-option` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  `scripts/download_vendor.sh` was stale. Done: deleted. It wrote to a directory that no longer exists, msgpack loads from the CDN, and `vendor_monaco.sh` covers Monaco.
- **N-017** · raised `2026-0817-1420-gonotes-note-locks` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  `ReleaseNoteLocksForSession` had no HTTP door. Done: `DELETE /api/v1/note-locks?session_id=…` (user-scoped via `models.ReleaseNoteLocksForUserSession`, since a session id is not secret). The TUI HTTP store uses it on shutdown and falls back to per-note releases on an older server.
- **N-033** · raised `2026-0827-1640-bytdb-v0.11-bump-notnull-version` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  `gofmt -l` flagged files. Done: the whole tree is gofmt-clean. Two comments were reworded first so gofmt would not turn `''` into a typographic quote or indent a line into a code block.
- **N-044** · raised `2026-0923-1124-medium-next-items` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The spoke compactor placed a compacted category at its LAST timestamp. Done: `compactCategoryGroup` now uses the FIRST (a net delete keeps the last), matching the hub. `TestCompactKeepsARenamedCategoryAheadOfItsNotes` fails with the old placement.
- **N-042** · raised `2026-0923-1043-web-comma-categories-and-next-list-seed` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The web category `<datalist>` stopped suggesting after a comma. Done: `refreshCategorySuggestions` rebuilds the options on each keystroke with the typed prefix in front (`Work, Pe` → `Work, Personal`), and after a `/` it offers the category's subcategories. The option lists were checked in Chrome; whether the native popup shows them was not, because the popup never opened under automation.
- **N-043** · raised `2026-0923-1043-web-comma-categories-and-next-list-seed` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The web category input ignored `/` notation. Done: `parseCategorySpec` reads `Work/backend` as the TUI does. A defined subcategory matches case-insensitively and an unknown one is created. An existing category whose whole name contains `/` still matches literally. The batch dialog refuses `/` rather than drop it.
- **N-045** · raised `2026-0923-1124-medium-next-items` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The web batch bar couldn't remove a category. Done: a separate **Remove Category** action. Unknown names are refused, only linked pairs get a DELETE, and a 404 for an already-gone link counts as success. While building it, found and fixed a gap: `DELETE` and `PUT /api/v1/notes/:id/categories/:cid` never checked note ownership, so any signed-in user could unlink or rewrite categories on another user's note by id. `TestRemoveCategoryFromAnotherUsersNote` covers it.
- **N-018** · raised `2026-0818-1739-duplicate-note-dialog` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The web duplicate dialog had no keyboard navigation beyond Enter. Done: ↑/↓ move between the title and the checkbox rows, space toggles, Enter confirms from any row, and the focused row is outlined (`:focus-visible`). Checked in Chrome with real key presses.
- **N-031** · raised `2026-0821-1626-summarize-ui-web-tui` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  Web summaries were untagged. Done: the clipboard door tags the new note `summary`, as the TUI does (the body door doesn't, in either UI). Found while doing it: the web form sent `tags: null` on every save and `UpdateNote` writes every column, so **editing a note in the web UI erased its tags**. `state.editTags` now carries a note's tags through the edit. Checked in Chrome: a tagged note keeps `infra,api` after a web edit.
- **N-032** · raised `2026-0826-1559-summarize-progress-indication` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The icon-only summarize button was dimmed but not animated. Done: `busy()` sets `aria-busy` and `app.css` pulses the icon. The animation is off under `prefers-reduced-motion`.
- **N-046** · raised `2026-0923-1124-medium-next-items` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The web note list had no "being edited elsewhere" badge. Done: `refreshNoteLocks` polls `GET /note-locks` every 30s while the tab is visible (and on return) and re-renders only on a change. It skips this tab's own lease, and the tooltip names the holder. Checked in Chrome against a curl-held lease.
- **N-010** · raised `2026-0817-0015-tui-mouse-filter-and-store-identity` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The TUI never said *why* an HTTP request failed mid-session. In fact it did, but as Go's raw transport error (`Put "http://…": dial tcp …: connection refused`), and the one-line status bar truncated it before the cause. Done: `errReason` (`tui/errreason.go`) names refused, timed out, unknown host, dropped connection, 5xx and 401 in a few words, and `statusErr` uses it. Tested against real failures from the HTTP store.
- **N-011** · raised `2026-0817-1046-tui-subcategory-support` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  `ctrl+g` capture filed notes with no category. Its form always had an editable Categories field; what was missing was a default. Done: the field is preset to the list's category filter (`Work/backend`), and left empty when the list is unfiltered or a query is in force. A preset alone doesn't make the form dirty.
- **N-019** · raised `2026-0818-1739-duplicate-note-dialog` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The TUI duplicate dialog showed nothing while the copy was made. Done: `confirm` sequences pop → "Duplicating…" → the create, and the result's status replaces it.
- **N-001** · raised `2026-0710-1656-tui-implementation` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  Category and subcategory rename in the TUI. Done: `r` on both screens. A category rename is the whole-object update and refuses a name another category has (case-insensitive). A subcategory rename goes through the new `models.RenameSubcategory` (links first, then the definition, safe to re-run, merges onto an existing name) and `POST /api/v1/categories/:id/subcategories/rename`, so notes filed under the old name follow it. The web UI has no subcategory rename yet.
- **N-013** · raised `2026-0817-1046-tui-subcategory-support` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The TUI subcategory screen showed no note counts. Done: one `SubcategoryNoteCounts` read per screen (the bulk note-category mappings, counted client-side, not a query per row), reloaded after a rename. Rows show nothing until the counts load.
- **N-047** · raised `2026-0923-1203-next-list-batches` · closed 2026-09-23, `2026-0923-1203-next-list-batches` —
  The web category manager couldn't rename a subcategory. Done: click (or Enter on) a tag's name in the manager's edit form to rename it inline. A saved subcategory is renamed at once through the rename endpoint, so its notes are refiled, and the staged list follows. A staged-only one is renamed locally. Found and fixed at the same time: the manager's Save sent no description, so it erased the category's description. Checked in Chrome.

Closures before this file was seeded are recorded in the session docs
themselves. These were found already done while seeding:

- **N-037** · raised `2026-0817-1046-tui-subcategory-support` · closed 2026-09-23 —
  Tag a GoNotes release (cats-todo `b5ac0100…`). Done: `v0.2.0` exists
  (`e0c2a39`).
- **N-038** · raised `2026-0818-1824-sync-prompt-mode-and-compaction` · closed 2026-09-23 —
  The web sync banner didn't offer compact-only. Done in `2bdfb0c`: a
  "Compact only" button calls `app.spokeCompactChanges` (`web/static/js/sync.js`).
- **N-039** · raised `2026-0818-1824-sync-prompt-mode-and-compaction` · closed 2026-09-23 —
  The TUI polled every 60s even with no sync configured. Done in `2bdfb0c`:
  `syncIdlePollInterval` backs off to 15 minutes (`tui/sync.go`).
- **N-040** · raised `2026-0818-1824-sync-prompt-mode-and-compaction` · closed 2026-09-23 —
  Sync mode changes weren't persisted. Done in `2bdfb0c`:
  `POST /sync/control/mode` accepts `persist: true`.
- **N-041** · raised `2026-0818-1859-sync-relay-convergence-and-followups` · closed 2026-09-23 —
  A spoke's local user GUID didn't match the hub's, so synced notes were
  invisible to a locally registered user. Done in
  `2026-0818-1934-spoke-user-guid-alignment`.
