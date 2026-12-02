# Session: N-067, no more silently dropped edits in the web form

**Session ID:** `21d913f9-ddf8-42b7-b2db-cb93500fad94`
**Date:** 2026-12-01
**Branch:** master
**Base commit:** `8774ddc`, "Session doc: N-088 sync attention review; close N-088, raise N-090"
**Code commit:** `9827d80`, "Web: ask before dropping unsaved edits, keep local drafts, undo a summary (N-067)"

## The ask

Work Next-list item N-067, then `/sw`. The web edit form dropped unsaved
edits without asking: clicking any list row, Escape in any input (including
Escape to dismiss the Link to Note popup), `n` or `e` with focus outside an
input, a clipboard summary finishing while another note was open, and closing
or reloading the tab. No dirty tracking, no draft, no `beforeunload`. Wanted:
a dirty flag and one `confirmDiscard()` on every exit, a `beforeunload`
guard, a localStorage draft keyed by note GUID, and a one-step undo for
Summarize (which replaced the body with no way back).

## What the code did

- `selectNote`, `newNote`, `editNote` and `cancelEdit` (`web/static/js/app.js`)
  switched modes unconditionally; `showPreviewMode` was the common exit
  (lease release) and nothing compared the form to anything.
- The document keydown handler cancelled the edit on Escape from any INPUT
  or TEXTAREA while editing, so Escape in the search box, the query bar or
  the Link to Note popup (whose own handler removed the overlay and let the
  event bubble) also threw the edit away.
- `e` on the note already in the form ran `editNote` again, which re-read
  the note and refilled the form.
- `summarizeClipboard` called `newNote()` when the model answered, over
  whatever form was open; `summarizeBody` wrote its result into whatever form
  was open when it landed, even another note's.
- Category cards live in `cats_subcats.js` (`categoryEntries` Map) with no
  way to read or restore them from outside.

## What changed

- **Dirty is computed.** `snapshotForm()` captures title, description, body
  (the textarea, which Monaco mirrors), Private, `state.editTags` and the
  category cards (`_snapshotCategoryEntries`: sorted by key, subcategory
  selections sorted). `isFormDirty()` compares it to the baseline taken when
  the form opened. Chosen over an event-raised flag because about seven paths
  write the form and several fire no events; a comparison cannot miss a
  writer, and reverting by hand reads as clean again. `editNote` opens the
  form before categories load, so `rebaselineCategories()` folds them into
  the baseline when they arrive (only the categories, so typing meanwhile
  still counts).
- **Edit session.** `beginEditSession` / `endEditSession(outcome)` hold the
  baseline and a 2s draft tick. `'saved'` and `'discarded'` remove the
  draft; no outcome flushes it (kept if dirty), so an exit nobody guarded
  still loses nothing. Callers end the old session before refilling the
  form: ending flushes from the form, and doing it after the refill filed
  the next note's text under the previous note's GUID (caught in review).
- **`confirmDiscard()`** (native `confirm()`, like the lease takeover) at
  the top of `selectNote` (rows, Preview, sync panel Open, note links),
  `newNote` (now returns false when declined), `editNote` (switching),
  `cancelEdit` (Cancel and Escape; now returns a boolean) and `logout`.
  `editNote` on the note already open is a no-op that focuses the title.
  If a switch is turned away by another session's lease after the discard
  was agreed, the old form is closed (`leaveEdit`) rather than left editable
  with nothing tracking it.
- **Escape** cancels only from inside `#edit-form` and only if not
  `defaultPrevented`; the Link to Note popup's Escape stops propagation and
  returns focus to the body (or Monaco).
- **`beforeunload`** prompts when dirty, after flushing the draft.
- **Drafts** at `gonotes-draft:<user GUID>:<note GUID>`:
  `{v, guid, noteId, baseVersion, savedAt, form}`. Keyed by user because
  localStorage is per browser. Never written for private notes (encrypted
  server-side; a plaintext copy on disk would undo that). Quota failures
  keep the older draft and toast once. Flushed on pagehide and on
  visibilitychange→hidden. Drafts older than 30 days are pruned at load.
- **Live stamp** `gonotes-draft-live:<user>:<guid>`, touched every 15s by
  the editing tab and removed on pagehide, so page load skips a draft
  another open tab is still writing (90s TTL covers background throttling).
  Restoring a new-note draft in a second tab would put one GUID in two
  forms (`notes.guid` is UNIQUE). `pageGoing` stops the stamp being written
  again after pagehide: an unloading page still gets visibilitychange
  (hidden) after pagehide, and its flush re-stamped the draft, so the
  reloaded page skipped its own draft (found by the E2E run).
- **Offering drafts back.** `offerDraft` runs after `editNote` has loaded
  categories (a `holdDraft` flag stops the tick from deleting the waiting
  draft as "clean" first): identical to the form → removed silently;
  otherwise confirm (with a warning when the note's version moved since),
  OK applies (`applyDraft`, `_restoreCategoryEntries` re-resolves cards by
  id then name), Cancel removes. `offerDraftAtLoad` (end of `init`, only if
  `loadNotes` succeeded, which now returns a boolean) offers the newest
  non-live draft: an existing note goes through `editNoteWithDraft(id,
  'restore')`; a never-saved note reopens with its own GUID; a deleted
  note's draft reopens as a new note with a fresh GUID (the old one may
  have a sync tombstone). `draftMatchesNote` drops a draft already saved,
  comparing every field Save writes, tags and categories
  (`noteCategoryMap`) included; the first version skipped categories and
  dropped a categories-only draft as saved (found by the E2E run).
- **Summarize** (`summarize.js`): the clipboard door asks about a dirty
  form up front (after reading the clipboard, which some browsers allow
  only inside the click), closes it on OK, and makes no model call on
  Cancel; if a form was opened during the wait, `newNote()` asks again and
  a declined summary is dropped with a toast. The body door records the
  form's GUID (`app._editingGuid()`) and drops a result whose form is gone.
  It keeps `{guid, body, summary, title, description}` for **Undo summary**
  (new `#btn-summarize-undo` in `preview_panel.go`): restores the body read
  just before replacement, empties title/description only if they still hold
  what the summary filled in, asks first if the summary was edited, and is
  reset whenever a session begins or ends (`_resetSummaryUndo`).
- **Asset versions** bumped: `app.js?v=22`, `cats_subcats.js?v=6`,
  `note_links.js?v=3`, `summarize.js?v=3`. Static files are served
  `max-age=3600`; without the bump a browser could pair the new markup with
  the old JS, and the new `summarize.js` over the old `app.js` would drop
  every body summary.

## Verification

- `node --check` on the four scripts; `go vet ./web/...`; `go build`;
  `go test ./...` passes.
- End to end in headless Chrome over CDP against a real server (two Node
  scripts, scratchpad only; 50 checks, all passing, re-run after the last
  change): clean row click leaves silently; dirty row click asks, Cancel
  keeps the text; Escape in the Link to Note popup and in the search box
  leaves the edit alone and focus returns to the body; Escape in the title,
  `n`, and logout ask; `e` on the open note keeps the text; the draft and
  live stamp are written; a reload shows the `beforeunload` dialog, then the
  load-time offer restores the draft (dirty afterwards); Cancel + OK removes
  it; a waiting draft is offered on edit (and the version-moved warning
  shows for a stale one); declining removes it; save removes it and lands on
  the server; a categories-only draft survives a reload; a new-note draft
  comes back with its GUID and saves; a private form is dirty but never
  drafted; Summarize + Undo (summarizer stubbed via `app._internal`), undo
  after editing asks, a late summary does not land in another note; the
  clipboard door (clipboard stubbed) asks first and Cancel makes no model
  call; switching via a row's Edit button files nothing under the wrong
  GUID; a switch refused by another session's lease (`POST /notes/:id/lock`
  as "TUI pane") closes the discarded form; Monaco typing is dirty and
  drafted. No console errors beyond the expected lease-refusal log line.
- Not run in a real browser (N-091): real Chrome, Safari and Firefox differ
  on when they show the leave-page prompt.

## Not done, and worth knowing

- One draft is offered per page load. Drafts of existing notes not chosen
  are still offered when their note is next edited; a second never-saved
  note's draft waits for a later load.
- The draft does not store pending text typed into the category or
  new-subcategory inputs but not yet added; Save ignores that text too.
- Two tabs editing the same note (only possible after a lease takeover)
  share one draft key.
- A crash loses at most the last 2s of typing; close and reload lose
  nothing (pagehide flushes).
- Harness lessons saved to memory: disable the CDP cache (assets carry
  `?v=N` with `max-age=3600`) and close each script's tab, since a leftover
  tab keeps stamping its draft live.

## Next

Closed: N-067. Declined: None. Raised: N-091.
Deferred: None. Promoted: None. Moved: None.
Updated: N-068. Full list: `ai_docs/todo/next-list.md`.
