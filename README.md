# GoNotes Web

A modern, web-based note-taking platform built with Go, featuring server-side rendering and embedded assets.

## Project Status
This is **alpha** not ready for use!

---

## Install as a Native macOS App

`mac-install.sh` builds GoNotes and installs it as a native macOS app
(`~/Applications/GoNotes.app`) — a small Swift/WebKit window that runs the
bundled server and shows the UI in its own window instead of a browser.

### Quick install

```bash
curl -fsSL https://raw.githubusercontent.com/rohanthewiz/gonotes/master/mac-install.sh | bash
```

Or from a checkout of this repo:

```bash
./mac-install.sh
```

Re-run any time to update to the latest `master`.

### What it does

- Ensures Go ≥ 1.26.1 is available (uses system Go, or auto-installs a private copy under `~/.local/go`). The main binary is now pure Go (bytdb-backed) and needs no C compiler; only the optional DuckDB→bytdb migration tool under `scripts/migrate` is cgo.
- Clones/updates the source into `~/.gonotes-src` and builds the `gonotes` binary.
- Generates an app icon and assembles `GoNotes.app`, wiring up Cmd+Q and the standard edit shortcuts.

On first launch, register an account in the app window — the first user you register becomes **admin**. The app stores its data in `~/.gonotes/data` (the same location the `gonotes` CLI uses by default), so the app and command line share one database. Logs go to `~/Library/Logs/GoNotes/gonotes.log`.

### Requirements

- macOS 11+ (Apple Silicon or Intel)
- Xcode Command Line Tools (`xcode-select --install`) — provides `git`, `swiftc`, and the C compiler

### Configuration

Override defaults with environment variables, e.g. `GN_PORT=9000 ./mac-install.sh`:

| Variable | Default | Description |
|----------|---------|-------------|
| `GN_BRANCH` | `master` | Branch to install |
| `GN_DIR` | `~/.gonotes-src` | Source checkout directory |
| `GN_GO_VERSION` | `1.24.4` | Go version to fetch if no suitable one is found |
| `GN_APP_DIR` | `~/Applications` | Where `GoNotes.app` is installed |
| `GN_APP_NAME` | `GoNotes` | App (and window) name |
| `GN_PORT` | `8444` | Port the app's server listens on |

> **Note:** the databases are single-writer. Don't run the app and a terminal `gonotes` at the same time — they share `~/.gonotes/data/notes_public.bytdb` and `notes_private.bytdb`, and the second to start won't be able to open them. That is enforced: while a process has the databases open it holds an OS lock on a `.lock` file beside each one (`notes_public.bytdb.lock`, `notes_private.bytdb.lock`), and a second process is refused with "these notes are already open in another GoNotes process". The lock is released when the process exits, even after a crash, so a leftover `.lock` file is harmless; don't delete it while GoNotes is running.

## Storage

GoNotes stores data in two [bytdb](https://github.com/rohanthewiz/bytdb) databases under `~/.gonotes/data`, split by privacy:

- `notes_public.bytdb` — non-private notes and their category links, plus the shared/system tables (the categories catalog, users, invite tokens, sync state, sync conflicts). Plaintext on disk.
- `notes_private.bytdb` — private notes and their category links and sync change-tracking. When `GONOTES_ENCRYPTION_KEY` (32 bytes) is set, this file is AES-256-GCM encrypted at rest; rows stay plaintext in RAM so queries pay no crypto cost. Reopening it later requires the same key.

bytdb keeps all rows in memory (the on-disk write-ahead log is only for durability), so there is no separate read cache. Reads that span a user's whole note set — listing, search, sync — fan out to both databases on separate goroutines and merge (divide and conquer). Note ids are globally unique across the two databases (the private one offsets its id sequence), so a note stays addressable by id no matter which database holds it, and toggling a note's privacy moves it between the two files while preserving its id.

### Backups

A running GoNotes backs its two databases up by itself: once a day, keeping the newest seven, in `~/.gonotes/data/backups/`. Each backup is a directory named by its UTC time holding a copy of both database files and a `manifest.json` (sizes and SHA-256 of each).

Sync is not a backup. A hub relays a mistaken edit or delete to every spoke as faithfully as a good one; a backup is the copy that does not follow along.

- **Who takes them:** whichever process has the databases open: the server (or the macOS app), or `gonotes tui` in local mode. The copy is taken while the notes stay in use; nothing pauses.
- **When:** timed from the newest existing backup, not from process start, so a laptop that runs GoNotes a few hours a day still gets one per interval.
- **Unchanged notes are not backed up again.** If nothing changed since the newest backup, no new one is kept, so the seven slots hold seven different states rather than seven copies of an idle week.
- **Encryption:** the private database's copy is encrypted exactly as the live file is. With `GONOTES_ENCRYPTION_KEY` set, restoring it needs the same key; without a key, the copy is plaintext like the original.
- **Same disk by default.** That protects against a bad edit, a bad migration or a corrupted file, not against losing the disk. Point `GONOTES_BACKUP_DIR` at another disk or a synced folder for that.

| Variable | Default | Description |
|----------|---------|-------------|
| `GONOTES_BACKUP_INTERVAL` | `24h` | How often to back up (a Go duration). `off` or `0` disables the schedule; on-demand backups still work |
| `GONOTES_BACKUP_KEEP` | `7` | How many backups to keep |
| `GONOTES_BACKUP_DIR` | `<dir>/data/backups` | Where they go. A relative path is relative to the working directory (`~/.gonotes`) |

On demand:

```bash
gonotes backup list                 # what exists, newest first; works while the server runs
gonotes backup                      # take one now; needs the server stopped (it holds the files)
gonotes backup -o /Volumes/usb/gn   # somewhere else, this once

# with the server running, ask it (admin token):
curl -s -X POST -H "Authorization: Bearer $TOKEN" http://localhost:8444/api/v1/admin/backup
curl -s      -H "Authorization: Bearer $TOKEN" http://localhost:8444/api/v1/admin/backups
```

**Restoring**, with GoNotes stopped:

```bash
gonotes restore                     # the newest backup
gonotes restore 20261118T203000Z    # a named one (see `gonotes backup list`)
gonotes restore /Volumes/usb/gn/20261118T203000Z   # a set anywhere
```

It checks both files against the set's manifest, moves the current databases to `data/pre-restore-<time>/` (kept, never deleted, so a wrong restore is undone by moving them back), copies the set in, and opens it to prove it works; if it will not open (an encrypted private copy needs the same `GONOTES_ENCRYPTION_KEY`), the previous databases are put back. Both files come from the same backup: they are one snapshot. Edits made after the backup are not in it.

Restoring a sync **spoke** needs one more step, which `gonotes restore` takes: the hub remembers what it has delivered to each spoke, so a spoke restored as-is would never be sent the changes made since its backup, including its own (checked: they stay missing). The restore gives the spoke a new sync identity, keeping its record of what it had already sent, so its next sync fetches everything again and it catches up with the hub. Restoring a hub or a standalone install has no second party to line up with.

Admins see the newest backup, the schedule and any failure in the web UI's ⚙ panel (Settings tab, with a **Back up now** button), are told once at load if the last backup failed, and the TUI says so in its status line.

Migrating from a pre-existing DuckDB database? See [scripts/migrate](scripts/migrate) — a standalone tool that reads the legacy `data/notes.ddb`, decrypts any legacy per-note ciphertext, and writes the two bytdb files.

---

## Architecture: Hub-Spoke Sync

GoNotes supports syncing notes and categories between machines using a **hub-spoke model**. The hub is multi-user (each user's data is fully isolated), while spokes are single-user instances that sync with the hub in the background.

### How It Works

- A sync cycle authenticates with the hub, pulls new changes, resolves conflicts, pushes local changes, and verifies consistency via checksums.
- **Cycles do not run on their own by default.** The spoke asks — after two hours unsynced (configurable), and on the way out — and syncs when told. `GONOTES_SYNC_MODE=auto` restores the background timer. See [When does a sync actually happen?](#when-does-a-sync-actually-happen).
- Conflict resolution is automatic: **delete-wins** (deletes take priority), then **last-writer-wins** on `authored_at` timestamp. All conflicts are logged to a `sync_conflicts` table for auditing.
- Changes are tracked at the field level using bitmask-driven delta fragments, with body diffs for efficient storage of large note edits.
- The **follow-up flag syncs** too. Toggling it is not an edit, so it does not change a note's authoring time. **Upgrade the hub before its spokes**: a hub from before flag sync drops flag changes. The first start after the upgrade announces, once, every note each machine had already flagged, so every device ends up with all of those flags.
- All sync data is **user-scoped** on the hub — each spoke only sees its own user's notes and categories.

### Hub Setup

1. Set the JWT secret (minimum 32 characters) and start the server:
   ```bash
   export GONOTES_JWT_SECRET="your-secret-at-least-32-chars-long"
   ./gonotes
   ```

2. **Register the first user** — this user automatically becomes **admin**:
   ```bash
   curl -X POST http://localhost:8080/api/v1/auth/register \
     -H "Content-Type: application/json" \
     -d '{"username": "admin", "password": "MySecurePass123!"}'
   ```

3. Verify the hub is reachable:
   ```bash
   curl http://<hub-ip>:8080/api/v1/health
   # {"success":true,"data":{"status":"ok"}}
   ```

### Reaching a hub from outside your network

GoNotes speaks plain HTTP unless told otherwise. Before a phone or laptop
reaches the hub over the internet, give it TLS one of two ways:

- **Directly:** set `GONOTES_TLS_CERT` and `GONOTES_TLS_KEY` to a certificate
  and key (PEM files, e.g. from Let's Encrypt) and the server serves HTTPS on
  its usual port. Spokes then use `https://…` as `GONOTES_SYNC_HUB_URL`, and
  the TUI on the same machine needs `GONOTES_URL=https://<host>:8444` (it
  probes plain HTTP by default). A self-signed certificate will not be
  trusted by spokes or the TUI.
- **Behind a reverse proxy** that terminates TLS, such as Caddy:
  ```
  notes.example.com {
      reverse_proxy localhost:8444
  }
  ```
  Set `GONOTES_TRUST_PROXY=true` on the hub so that per-client limits use
  the address the proxy reports (`X-Forwarded-For`). Leave it unset without
  a proxy: anyone can send that header, and the limits would key on
  whatever the client chose.

Also on by default:

- **Sign-in throttling.** Failed logins are limited per client address
  (20 per 15 minutes) and per address and username (5 per 15 minutes);
  past that, `/api/v1/auth/login` answers `429` with `Retry-After`. A
  correct password is never slowed, and one client failing cannot lock the
  account's owner out from elsewhere.
- **A request body cap** of 32 MB (`GONOTES_MAX_BODY_MB`), applied before
  authentication. A spoke whose push is refused as too large sends smaller
  batches.
- **A generated signing key.** Without `GONOTES_JWT_SECRET` the server
  generates a random key on first start and keeps it in `data/jwt_secret`
  (mode 0600), logging a warning. Set the variable to choose it yourself.
- **Ownership on push.** On a hub with several accounts, a push that
  updates or deletes another account's note or category is refused.

### Adding Spoke Users

New users can only register with an **invite token** created by the admin. There are two ways to set up a spoke:

#### Option A: Config Export/Import (Recommended)

1. On the hub, log in as admin and open **Settings** from the user menu.
2. Enter your password and click **Export Spoke Config** — this downloads a JSON file containing the hub URL, credentials (base64-encoded), JWT secret, and a fresh invite token.
3. On the new spoke machine, start GoNotes and visit `/setup` in the browser.
4. Upload the exported JSON file, review the preview, and click **Apply Configuration**.
5. Restart the spoke — sync will activate automatically.

#### Option B: Manual Configuration

1. On the hub, create an invite token (as admin):
   ```bash
   curl -X POST http://<hub-ip>:8080/api/v1/admin/invites \
     -H "Authorization: Bearer <admin-jwt>" \
     -H "Content-Type: application/json"
   ```

2. On the spoke, set environment variables (or create `config/cfg_files/.env`):
   ```bash
   export GONOTES_JWT_SECRET="your-spoke-jwt-secret-32-chars"
   export GONOTES_SYNC_ENABLED=true
   export GONOTES_SYNC_HUB_URL=http://<hub-ip>:8080
   export GONOTES_SYNC_USERNAME=myuser
   export GONOTES_SYNC_PASSWORD_B64=$(echo -n 'MySecurePass123!' | base64)
   export GONOTES_SYNC_INVITE_TOKEN=<token-from-admin>

   # How syncing is triggered. "prompt" (the default) syncs only when asked;
   # "auto" restores the old background timer, which is what GONOTES_SYNC_INTERVAL
   # then governs.
   export GONOTES_SYNC_MODE=prompt
   export GONOTES_SYNC_PROMPT_AFTER=2h
   ```

3. Start the spoke:
   ```bash
   ./gonotes
   ```
   On first run, it will auto-register on the hub using the invite token, then begin syncing. The invite token is consumed on first use and can be removed afterward.

4. Confirm sync is running — look for this log line:
   ```
   Sync client initialized  mode=prompt ...
   ```
   In prompt mode there is no "Sync cycle completed successfully" until something
   asks for one; set `GONOTES_SYNC_MODE=auto` if you want the old behavior of a
   cycle every interval.

5. Register locally on the spoke (web `/register` or the TUI) **using the same
   username as `GONOTES_SYNC_USERNAME`**. The spoke needs a local account to log
   into; the name is what ties it to the hub account.

#### One account, one GUID

Notes are owned by a user GUID, and that ownership travels with every synced
change. A spoke's local account therefore has to carry the *same* GUID as its
hub account — otherwise sync succeeds and the pulled notes belong to a user
nobody on the spoke can log in as, which looks like "sync ran and nothing
appeared".

The spoke handles this itself. It learns the hub's user GUID at login (or from
its cached hub token on restart) and records it, then:

- a local account registered **afterward** is created holding that GUID; and
- a local account that **already exists** under the sync username adopts it,
  re-pointing its notes, categories, and change log onto the hub's GUID. This is
  the repair path for spokes set up before this behavior existed — it happens
  once, on the next login or restart, and is logged as `Local user adopted its
  hub identity`.

The one case the spoke will not resolve on its own is a local account registered
under a *different* name from `GONOTES_SYNC_USERNAME`: two names are two
accounts as far as the spoke can tell, so it refuses to merge them and logs that
no local account matches the sync username. You can say what it won't guess,
with the `account` command (stop the server first; the command checks):

```bash
./gonotes account list   -d ~/.gonotes                          # accounts, what each owns, the hub identity, and a suggested fix
./gonotes account rename -d ~/.gonotes --from bob --to rob      # only "bob" exists: rename it to the sync username
./gonotes account merge  -d ~/.gonotes --from bob --into rob    # both exist (e.g. "rob" was registered later): fold bob into rob
```

Both take `--dry-run`. After either, the account under the sync username adopts
the hub GUID on the spot, so pulled notes appear on the next start. A rename
keeps the password; a merge keeps the surviving account's password and carries
admin rights over. Categories are not combined — if both accounts had one of
the same name, the merged account lists it twice (the command names them).
Sign in again afterwards on any open browser or TUI session.

### When does a sync actually happen?

Since prompt mode became the default, **nothing syncs on its own**. A cycle runs
when one of these happens:

| Trigger | Where |
|---|---|
| The prompt is answered | The web UI's "Sync is due" banner, or the TUI's sync dialog |
| `S` in the TUI, or **Sync now** in the web UI | Any time — the clock does not have to say it is due |
| `POST /api/v1/sync/control/sync-now` | Scripts, cron, another agent |
| Exit | Server shutdown (SIGINT/SIGTERM), the TUI quitting, the web tab closing |

The prompt appears once `GONOTES_SYNC_PROMPT_AFTER` (default 2h) has passed
since the last successful cycle. Deferring it ("Later" / `esc`) pushes it out by
the same interval without syncing; it says nothing about what the exit cycle
will do.

**Why the default flipped.** Background sync is a write to another machine that
the user did not initiate and cannot see. On a laptop that sleeps, roams
networks and holds private notes, "when did this last leave here" is better as a
decision than as a timer. `GONOTES_SYNC_MODE=auto` is one line away for the
setups — a hub-adjacent spoke, a headless box nobody watches — where the timer
was the right answer all along.

### Changes sync could not land

Sync retries a change the hub refuses for now, and repairs one it refuses
outright by resending the whole note. When even that is refused (or a change
pulled from the hub cannot be saved and cannot be repaired), sync **parks** the
item and stops trying. Parked items are shown wherever sync is:

| Where | What |
|---|---|
| Web UI | A banner, "⚠ N items could not be synced", with **Review**. It shows whether or not a sync is due, auto mode included. Review opens the Sync tab of the ⚙ panel: each item with which way it failed, when, and why, an **Open** button for a note that is on this machine, and **Dismiss** (or **Dismiss all**) |
| TUI | The status line says so (`S to review`); the sync dialog names the first few, and `a` there opens the full list: `enter` opens the note, `d` dismisses, `D` dismisses all (after a confirm) |

Dismissing changes no note on either side; it only stops sync reporting the
item, which is otherwise reported until the item syncs cleanly. The details are
in the server log too.

### Compacting the change log

Every edit appends a change row with a fragment describing what moved. Between
two-hourly syncs that adds up: an afternoon on one note is thirty rows, each
carrying a body diff against the one before it, all of which the hub will replay
to reach a state your machine already has.

**Compaction** collapses the pending (unsynced) tail of that log to one change
per note or category:

```
note A: create ─ update ─ update ─ update  ──►  create (a snapshot of A now)
note B: update ─ update ─ delete           ──►  delete
note C: update                             ──►  untouched
```

The replacement is built from the entity's *current state*, so a chain of body
diffs becomes plain final text and the result cannot drift from what is on disk.
Its field bitmask is the union of the ones it replaces, so a field nobody
touched stays absent and the hub keeps its own value. Changes already sent to
the hub are never touched.

It is offered wherever the prompt is — **Compact & sync** in the banner, `c` in
the TUI dialog, `p` to compact without syncing (useful precisely when the hub is
unreachable, which is when the log grows) — and can be made automatic with
`GONOTES_SYNC_COMPACT=true`, which compacts before every push.

Compaction **discards local change history** for the changes it replaces. That
history exists to be pushed, and these have not been; but it is why nothing
compacts unless you ask or opt in.

#### Compacting the hub

A hub keeps every change any spoke has pushed, as an operation-9 relay the
other spokes pull, and the spoke compactor skips relays. Without anything
else, a long-lived hub's log only grows. The hub has its own compactor for
that. For every note or category **unchanged for the quiet period** (default
24 hours), it collapses the entity's whole history into one full snapshot:

```
note A: create ─ relay ─ relay ─ update  ──►  relay (full snapshot of A)
note B: relay ─ delete                   ──►  delete
```

A spoke that already had the history is marked as holding the snapshot and
never sees it. A spoke that is behind, or brand new, receives the one snapshot
instead of the tail. The GUIDs of the replaced changes are kept in
`compacted_change_guids`, so a spoke that re-pushes one of them after a lost
response is still recognised as a repeat and not applied twice.

It runs when an admin asks, or on a schedule if the hub opts in:

```bash
curl -X POST http://<hub>/api/v1/admin/sync/compact \
  -H "Authorization: Bearer $ADMIN_TOKEN" -d '{"quiet_hours": 24}'

GONOTES_HUB_COMPACT_INTERVAL=24h   # in the hub's .env
```

Both are refused on a spoke, which has `/sync/control/compact` for its own log.

### Sync Control API

The spoke exposes six endpoints for UI integration (all require authentication):

| Method | Endpoint | Description |
|--------|----------|-------------|
| `GET`  | `/api/v1/sync/control/status`   | Sync state: enabled, connected, last sync, errors, plus `mode`, `due`, `due_in_seconds`, `pending_changes`, `snoozed_until` |
| `POST` | `/api/v1/sync/control/toggle`   | Enable/disable sync at runtime. Body: `{"enabled": true}` |
| `POST` | `/api/v1/sync/control/sync-now`  | Trigger an immediate cycle. Body (optional): `{"compact": true}` to collapse the change log first. Returns 409 if already in progress |
| `POST` | `/api/v1/sync/control/snooze`   | Defer the "sync is due" prompt without syncing. Body (optional): `{"duration": "30m"}`, default is the prompt interval |
| `POST` | `/api/v1/sync/control/mode`     | Switch trigger at runtime. Body: `{"mode": "prompt"\|"auto", "persist": false}`. With `persist`, `GONOTES_SYNC_MODE` is written into `config/cfg_files/.env` so the choice survives a restart; without it the change lasts for this run. Returns `{status, persisted}` |
| `POST` | `/api/v1/sync/control/compact`  | Collapse the pending change log without syncing. Returns the compaction counts |
| `GET`  | `/api/v1/sync/control/compact`  | Dry run of the above: the same counts, nothing written. The web banner shows it in the compact buttons' tooltips |
| `POST`/`GET` | `/api/v1/sync/control/compact?note_guid=<guid>` | The same, for one note only: its pending changes collapse, everything else is left alone, and the counts are that note's. 404 for a note that doesn't exist or isn't yours |
| `GET`  | `/api/v1/sync/control/attention` | Every item sync parked (see [Changes sync could not land](#changes-sync-could-not-land)), oldest first: `{"items": [{direction, entity_type, entity_guid, title, note_id, reason, updated_at, …}]}`. `title` and `note_id` are present only for an item on this machine. The status carries just the first 20 (`attention`) and the count (`needs_attention`) |
| `POST` | `/api/v1/sync/control/attention/dismiss` | Clear one parked item, both directions of it: `{"entity_type": "note", "entity_guid": "…"}`, or `{}` for all. Naming only one of the two is a 400. Returns the status |

### Environment Variables Reference

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `GONOTES_JWT_SECRET` | No | generated | JWT signing secret (min 32 chars). Unset: a random key is generated and kept in `data/jwt_secret` |
| `GONOTES_TLS_CERT` / `GONOTES_TLS_KEY` | No | — | Both set: serve HTTPS with this certificate and key. See [Reaching a hub from outside your network](#reaching-a-hub-from-outside-your-network) |
| `GONOTES_TRUST_PROXY` | No | `false` | Behind a reverse proxy: take the client address from `X-Forwarded-For` / `X-Real-IP` for per-client limits |
| `GONOTES_MAX_BODY_MB` | No | `32` | Largest request body accepted, in megabytes |
| `GONOTES_SYNC_ENABLED` | No | `false` | Enable the sync client on this instance |
| `GONOTES_SYNC_HUB_URL` | When sync enabled | — | Base URL of the hub instance |
| `GONOTES_SYNC_USERNAME` | When sync enabled | — | Username for hub authentication |
| `GONOTES_SYNC_PASSWORD_B64` | When sync enabled | — | Base64-encoded password (`echo -n 'pass' \| base64`) |
| `GONOTES_SYNC_PASSWORD` | — | — | Legacy plaintext password (fallback if `_B64` not set) |
| `GONOTES_SYNC_MODE` | No | `prompt` | `prompt` syncs only when asked (and at exit); `auto` runs a cycle every interval |
| `GONOTES_SYNC_PROMPT_AFTER` | No | `2h` | How long a spoke may go unsynced before the prompt appears (minimum 1m). Prompt mode only |
| `GONOTES_SYNC_INTERVAL` | No | `5m` | Polling interval between sync cycles (minimum 10s). **Auto mode only** |
| `GONOTES_SYNC_ON_EXIT` | No | `true` | Run one final cycle at shutdown — the sync nobody has to ask for |
| `GONOTES_SYNC_COMPACT` | No | `false` | Collapse the pending change log before every push (see [Compacting](#compacting-the-change-log)) |
| `GONOTES_SYNC_INVITE_TOKEN` | No | — | One-time invite token for auto-registration on the hub |
| `GONOTES_HUB_COMPACT_INTERVAL` | No | — | **Hub only.** Compact the hub's change log this often (a Go duration, e.g. `24h`); see [Compacting the hub](#compacting-the-hub) |
| `GONOTES_BACKUP_INTERVAL` | No | `24h` | How often a running GoNotes backs up its databases; `off` disables. See [Backups](#backups) |
| `GONOTES_BACKUP_KEEP` | No | `7` | How many backups to keep |
| `GONOTES_BACKUP_DIR` | No | `<dir>/data/backups` | Where backups are written |

---

## Advanced Search (SQL over every note attribute)

The search box finds text. The advanced search asks questions:

```sql
category = 'airflow' AND subcategory = 'conversion'
```

Every note attribute is queryable — the columns, the tags, the categories and
subcategories a note is filed under — and the query bar completes field names,
operators and **your own** category, subcategory, tag and title values as you
type. It is available in the web UI (`{ }` in the toolbar, or ⌘⇧F / Ctrl+Shift+F),
in the TUI (`:` on the note list), and over the API.

### The language

It is the `WHERE` clause of SQL, narrowed to what a note store can answer:

```sql
title CONTAINS 'deploy' AND is_flagged
tags IN ('capture', 'summary') AND updated_at > -7d
is_private = true AND synced_at IS NULL
body MATCHES '(?i)panic|fatal' ORDER BY updated_at DESC LIMIT 20
'conversion' AND NOT category = 'archive'
created_at BETWEEN '2026-01-01' AND '2026-06-30'
description IS EMPTY AND body IS NOT EMPTY
```

A leading `WHERE` is optional, and a pasted `SELECT * FROM notes WHERE …` is
accepted and trimmed. `ORDER BY <field> [ASC|DESC]` and `LIMIT n [OFFSET m]`
work as you would expect.

### Queryable attributes

| Field | Type | Aliases | Notes |
|---|---|---|---|
| `id` | number | | The numeric primary key. A bare number is shorthand for `id = n`. |
| `guid` | string | | Stable external identifier. |
| `title` | string | | |
| `description` | string, nullable | `desc` | |
| `body` | string, nullable | `content` | The note's Markdown. |
| `tags` | string, **multi** | `tag` | The comma-separated column, compared one tag at a time. |
| `is_private` | bool | `private` | True for notes in the encrypted database. |
| `is_flagged` | bool | `flagged`, `flag` | The follow-up flag. |
| `category` | string, **multi** | `categories`, `cat` | Names of the categories the note is filed under. |
| `subcategory` | string, **multi** | `subcategories`, `subcat`, `sub` | Subcategories selected on this note's links. |
| `category_id` | number, **multi** | `cat_id` | |
| `created_at` | time | `created` | |
| `updated_at` | time | `updated`, `modified` | Any write, including sync. |
| `authored_at` | time, nullable | `authored` | Last human edit — what sync resolves conflicts on. |
| `synced_at` | time, nullable | `synced` | `IS NULL` means never synced. |
| `deleted_at` | time, nullable | `deleted` | Naming this field is what opts a query into seeing deleted notes. |
| `version` | number | | The optimistic-concurrency counter. |
| `created_by` | string | `creator`, `owner` | A user GUID; `me` resolves to yours. |
| `updated_by` | string, nullable | `editor` | |
| `text` | string, **multi** | `any` | Pseudo-field spanning title, description, body, tags, categories and subcategories. |

**Operators:** `=` `!=` `<` `<=` `>` `>=` `CONTAINS` `LIKE` `NOT LIKE` `MATCHES`
(`~`, `!~`) `IN` `NOT IN` `BETWEEN` `IS [NOT] NULL` `IS [NOT] EMPTY`, joined with
`AND` / `OR` / `NOT` and grouped with parentheses.

**Time literals:** `now`, `today`, `yesterday`, `tomorrow`, an offset like `-7d`
/ `-24h` / `-6mo` (units `s min h d w mo y`), or a quoted date — `'2026-03-04'`,
`'2026-03'`, `'2026-03-04 09:30'`.

### Where it deliberately differs from SQL

These are the answers to "why did that match?", and the query bar's `?` panel
lists them too:

- **String comparison ignores case.** `category = 'Airflow'` matches `airflow`.
  `MATCHES` is the exception — a regular expression carries its own flags, so
  use `'(?i)…'` when you want it case-insensitive.
- **A bare quoted string is a free-text term** across title, description, body,
  tags, categories and subcategories. So `'conversion' AND category = 'airflow'`
  is a valid query, and the fast thing stays one word long.
- **On a multi-valued field, an operator asks whether ANY value matches and its
  negation asks whether NONE does.** `category != 'archive'` therefore means
  "not filed under archive" rather than SQL's "has some category that is not
  archive", which is true of almost every note.
- **A missing value is absence, not SQL's unknown.** `description != 'x'` is
  true for a note with no description, and every note is accounted for by
  exactly one of a predicate and its negation. Ask about absence itself with
  `IS NULL`.
- **A date literal covers the precision it was written at.**
  `created_at = '2026-03-04'` matches the whole day; `'2026-03'` the whole
  month. Ordering comparisons use the window's edges, so `>= '2026-03-04'`
  includes that day and `> '2026-03-04'` starts the day after.
- **Soft-deleted notes are excluded** unless the query mentions `deleted_at`.

### Autocomplete

The completions come from the server, because half of what is worth suggesting
is your data. Type `category = ` and the list is your categories; `tags = ` and
it is your tags, most-used first; `title = ` and it is your note titles;
`guid = ` and it is your notes **by title** — the same lookup as the note-link
picker, inserting the GUID a `[[note:…]]` link stores (a GUID prefix, or a whole
link pasted between the quotes, matches too). In the web UI: `Tab` accepts,
`↑`/`↓` move, `Enter` runs, `Esc` closes, `Ctrl+Space` asks again. In the TUI:
the same, with `ctrl+t` for the full field list.

A malformed query is never silently ignored. The web UI selects the offending
run in the input; the TUI underlines it:

```
> catgory = 'x'
  ^^^^^^^
unknown field "catgory" — did you mean category?
```

### Saved queries and history

An empty box leads with your **saved** queries (☆), then your **recent** ones
(↺), then the worked examples. Typing the start of a saved query's name offers
it too. Picking one replaces the line and runs it.

- **Save:** ☆ in the web bar (or ⌘S / Ctrl+S in the input), give it a name,
  Enter. In the TUI, `ctrl+s` (or ⌘S) asks for the name. Saving under an
  existing name (case ignored) replaces that query, and re-saving a saved
  query's text opens the prompt on its name. A query that does not parse is
  refused with the usual underlined error.
- **Forget:** `Shift+Delete` on a highlighted saved or recent row, or its ×.
  The TUI takes `shift+delete` too, or `ctrl+x` where the terminal can't tell
  it from a plain delete.
- Both lists live on the server, per user, in the **private** database (query
  text quotes note content, so it gets encryption when that is configured).
  Every browser and the TUI see the same lists. A deliberate run is recorded;
  the TUI re-running an active query on refresh is not. History keeps the last
  25 runs. A browser holding the old `localStorage` history uploads it once on
  the first open of the bar, then drops its copy.
- Saved queries are not synced between a spoke and its hub. They belong to the
  server you query against.

### API

```bash
# Run a query
curl -s -G http://localhost:8444/api/v1/notes/query \
  --data-urlencode "q=category = 'airflow' AND subcategory = 'conversion'" \
  -H "Authorization: Bearer $TOKEN" | jq '.data | {matched, scanned, normalized}'

# What can be typed at a cursor position
curl -s -G http://localhost:8444/api/v1/notes/query/complete \
  --data-urlencode "q=subcategory = " -H "Authorization: Bearer $TOKEN"

# The field catalog, operators, examples and the semantics above, as data
curl -s http://localhost:8444/api/v1/notes/query/schema -H "Authorization: Bearer $TOKEN"

# Saved queries and history: list, save (upsert by name), forget, record a run
curl -s http://localhost:8444/api/v1/notes/query/saved -H "Authorization: Bearer $TOKEN"
curl -s -X POST http://localhost:8444/api/v1/notes/query/saved -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"airflow","query":"category = '\''airflow'\''"}'
curl -s -X DELETE http://localhost:8444/api/v1/notes/query/saved/42 -H "Authorization: Bearer $TOKEN"
curl -s -X POST http://localhost:8444/api/v1/notes/query/history -H "Authorization: Bearer $TOKEN" \
  -d '{"query":"is_flagged"}'
```

`/notes/query` also takes `limit`, `offset`, `sort`, `dir` and
`include_deleted`; those override anything the query text says, so a caller's
paging cannot be undone by a `LIMIT` somebody left in the box. The response
carries `matched` (before paging), `scanned`, `normalized` (the query as the
parser understood it) and `fields` (the canonical names it touched). A syntax
error answers `400` with `{"success":false,"error":…,"data":{"position","length","hint"}}`.

Queries are evaluated in Go rather than pushed into SQL, because a user's notes
live in **two** databases and a category link in one references the catalog in
the other — no single statement spans that. See the comment at the top of
`models/query.go`.

---

## Terminal UI

Browse and edit notes right in the terminal — no web server needed:

```bash
./gonotes tui                 # uses ~/.gonotes (same data as the web app)
./gonotes tui -d /path/to/dir # or point at another working directory
```

The TUI decides for itself whether to open the notes directly or go through a
running server (see the `gonotes` skill for the rule). Scripts and tests that
must not land on the wrong one can order it instead:

```bash
./gonotes tui --local -d /tmp/scratch   # these files, never a server; fails if a server holds them
./gonotes tui --remote                  # the server at $GONOTES_URL; fails rather than use local notes
```

On first run (empty database) the TUI walks you through creating an account; afterwards it signs you in with just your password (the username is prefilled when there's a single user).

### Categories and subcategories

A note can sit in several categories, and each category can carry subcategories — `Work` with `backend`, `api`, `ops`. The TUI writes both from one field and reads both back in the same notation, so there is no separate setup step and nothing that only the web UI can do.

**Entering them.** On the note form (`n` for a new note, `e` to edit one), the Categories field is comma-separated and a `/` adds subcategories:

```
Title       Rate limiter design
Description
Tags        infra,api
Categories  Work/backend, Personal
Private     [ ]
```

That files the note under Work's `backend` subcategory and under Personal plainly. `Work/backend/api` selects two subcategories of Work at once; `Work/backend, Work/api` means exactly the same thing (the second form is what a Markdown export writes). `ctrl+s` saves — and anything that does not exist yet is created right there, categories and subcategories alike. It is the same notation as the Markdown frontmatter and `gn-clip.sh -c "Work/backend"`.

The web note form's category box takes the same text: `Work/backend, Personal` adds a Work card with `backend` ticked and a Personal card. Its suggestions follow the name after the last comma, and after a `/` they offer that category's subcategories. One difference remains for older data: if a category already exists whose name contains a `/` (the web form used to allow that), typing its whole name picks it rather than splitting it.

**In bulk (web).** Tick notes in the list and use **Add Category** or **Remove Category** in the batch bar. Both take comma-separated plain names. Add creates unknown names and keeps each note's other categories. Remove refuses a name no category has, and leaves notes that lack it alone. Neither sets subcategories: `Work/backend` is refused there instead of being half-applied.

**Seeing them.** The note view (`enter` on a row) names the filing in its header:

```
On-call runbook
updated 2026-08-17 10:07  •  #infra,api  •  in Reading, Work/ops
```

The form prefills the field with precisely what is stored, so opening a note and saving it unchanged leaves its filing alone.

**Browsing by them.** `c` from the notes list opens the categories screen, where every row shows what that category offers:

```
│ Work
│ ▸ backend, api, ops

  Reading
  created 2026-08-17
```

- `enter` filters the note list to the whole category.
- `s` drills into that category's subcategories. `space` toggles rows into the filter and `enter` applies it; the heading shows what is about to be applied (`filter: Work/backend/api`). Toggling more than one narrows to the notes carrying **all** of them — the same rule as the web UI's chips. `m` switches that to **any** of them and back; the heading then ends in `(any)`, and so does the list title once it is applied (`GoNotes — Work/backend/api (any)`). The web UI's chips have the same switch, an `all`/`any` button ahead of them, and the API takes it as `subcats_mode=any` on `/api/v1/notes?cat=…&subcats[]=…`. With nothing toggled, `enter` filters by the highlighted row alone.

```
notes list ──"c"──► categories ──"s"──► subcategories
     ▲                   │                     │
     └───── enter ◄───────┴────── enter ◄───────┘
        (filter applied; esc peels it back off)
```

The active filter appears in the list title — `GoNotes — Work/backend` — and `esc` backs out one layer at a time: the search first, then the subcategory, then the category. Once there is nothing left to back out of, `esc` quits, the same as `q`. A note form with unsaved edits is never one of those layers — `esc` there stops and offers to save first.

**Editing the list a category offers.** On the subcategories screen, `n` adds a name and `d` removes one. That list is a palette rather than an assignment: removing a name does not refile anything, so notes already filed under it keep it until they are next edited. Renaming is different: `r` renames a subcategory everywhere, so every note filed under `api` is refiled under the new name (renaming onto an existing name merges the two). Each row shows how many notes are filed under it. `r` on the categories screen renames a category; notes follow it, and a name another category already has is refused.

### Editing the same note from two places

Run GoNotes in two cats panes, or in a pane and a browser tab, and both are talking to the same notes through the same server. Without something in the way, both could open note 42, both could type for ten minutes, and the second save would overwrite the first silently. Two mechanisms prevent that.

**A note is claimed while it is being edited.** Pressing `e` takes a short lease on the note before the form opens. If another session already has it, you get a dialog instead of a form:

```
Note is being edited elsewhere

On-call runbook
held by pane w1:p3 on studio.local  •  for 2m

r/enter open read-only   t take over   g go to their pane   esc back
```

- **`r`** opens the note read-only — the whole thing, just not editable.
- **`t`** takes it over, after a confirmation. The other session keeps whatever it has typed but can no longer save; it finds out within 30 seconds, while its user is presumably still typing, not when they press `ctrl+s`.
- **`g`** focuses the pane that has it open (inside cats, when the holder reported one).

A list row being edited elsewhere carries a `✎` badge, so it is usually visible before you press anything.

The lease is renewed in the background for as long as the form is open — including while you are away in `$EDITOR` — and released the moment you save, cancel, or quit. If GoNotes dies without releasing it, the lease expires on its own after 90 seconds; a note can never be locked permanently by a process that no longer exists.

Leases live in the running server's memory, so they cover exactly what they should: the sessions talking to it right now. They do not survive a server restart, and they are not a permission system — ownership already is one.

**A save built on a stale copy is refused.** Every note carries a version that advances on each change, and an edit form saves against the version it opened. If the note moved in the meantime — the lease expired, somebody took it over, a sync landed, or another client wrote without asking for a lease at all — the save stops and asks:

```
This note changed while you were editing

On-call runbook
saved by another session 4m ago

Your text is still in the form either way you go.

l load theirs (drops your edits)   o overwrite theirs   esc decide later
```

Nothing is lost while that dialog is up: your text stays in the form, and `esc` leaves it there.

The web UI takes part too. **Edit** takes the lease before the form opens and renews it while the tab stays in edit mode. Saving, cancelling, picking another note or closing the tab releases it. If a TUI (or another tab) holds the note, the browser asks whether to take it over. The note list shows the same `✎` badge on notes another session is editing (its tooltip names the holder), refreshed every 30 seconds while the tab is visible.

The same rules apply to anything else writing through the API — the server, not the client, is what enforces them. `X-GoNotes-Lock: <token>` carries a lease on a write; `expected_version` in the body opts a write into the version check. A write that names neither still works, which is what keeps `gn-clip.sh`, the Markdown importer, and sync running unchanged.

### Notes sent from other programs

Inside cats, another program can hand the TUI a finished note by pasting it into
the GoNotes pane. cats-todo does this for prompts marked ℹ Info ("Send to
notes"), and finds the pane by its `notes_mgr` plugin type, not by name. The
paste is an envelope: a `<!-- cats-note v1 -->` first line, optional YAML
frontmatter (`title`, `description`, `tags`, `categories`), then the markdown
body. GoNotes catches it before any screen does and opens it as a new,
**unsaved** note form over whatever you were doing (`ctrl+s` saves it, `esc`
returns to where you were). A note that arrives before login opens once you log
in. Any other paste goes to the focused field as before. The full contract is
at the top of `tui/intake.go`.

### Keys

| Screen | Key | Action |
|---|---|---|
| Notes list | `/` | Fuzzy search across title, tags, description, and body |
| | `enter` | View note (markdown rendered) |
| | `n` / `e` | New / edit note |
| | `f` | Toggle the follow-up flag |
| | `d` | Delete (with confirmation) |
| | `c` | Category picker — filter the list by category |
| | `:` | Advanced query — SQL over every attribute, with autocomplete (see [Advanced Search](#advanced-search-sql-over-every-note-attribute)) |
| | `D` | Duplicate the selected note |
| | `S` | Sync with the hub (only on a spoke that has one configured) |
| | `esc` | Clear search, then the query, then subcategory filter, then category filter — then quit |
| | `q` | Quit — asks first when changes have not reached the hub |
| Sync | `s` | Sync now |
| | `c` | Compact the pending change log, then sync |
| | `p` | Compact only — no sync (the hub may be what is unreachable) |
| | `q` | On the quit dialog: leave without syncing |
| | `esc` | Later — defers the prompt, or keeps you in the app |
| Note view | `↑/↓` | Scroll |
| | `e` / `f` / `d` | Edit / flag / delete |
| Note form | `tab` | Next field |
| | `ctrl+e` | Edit the body in `$VISUAL`/`$EDITOR` |
| | `ctrl+s` | Save |
| | `ctrl+l` | Retake the lock, after it was lost or taken |
| | `esc` | Cancel — with unsaved changes, asks first: `s` save & exit, `d` discard, `esc` keep editing |
| Locked note | `r` | Open read-only |
| | `t` | Take it over (asks first) |
| | `g` | Go to the pane that has it open (inside cats) |
| | `esc` | Back |
| Changed underneath | `l` | Load their version (drops your edits) |
| | `o` | Overwrite their version |
| | `esc` | Decide later — your text stays in the form |
| Query (`:`) | `tab` | Accept the highlighted completion |
| | `↑/↓` | Move through the completions |
| | `enter` | Run the query (or accept a completion you moved to) |
| | `ctrl+t` | Show every queryable attribute |
| | `ctrl+n` | Ask for completions again |
| | `ctrl+s` | Save the query under a name |
| | `shift+delete` / `ctrl+x` | Forget the highlighted saved (☆) or recent (↺) query |
| | `esc` | Dismiss the completions, then the field list, then the screen |
| Categories | `enter` | Filter notes by the selected category |
| | `s` | Open that category's subcategories |
| | `n` / `r` / `d` | New / rename / delete category |
| Subcategories | `enter` | Filter notes by the selected subcategories |
| | `space` | Toggle a subcategory into the filter (several = notes carrying all of them) |
| | `n` / `r` / `d` | Add / rename / remove a subcategory of this category (rename refiles its notes) |

Notes:
- The bottom line says `⟲ 12 changes not synced, last synced 3 hours ago — S to sync` once a sync is due, and keeps saying it until you sync or defer. See [When does a sync actually happen?](#when-does-a-sync-actually-happen).
- Category and subcategory entry is covered above, under [Categories and subcategories](#categories-and-subcategories).
- Editing the same note from two sessions is covered above, under [Editing the same note from two places](#editing-the-same-note-from-two-places).
- The TUI shares the databases with the web server. Avoid running both against the same directory at the same time (bytdb allows a single writer process per database).
- With `GONOTES_ENCRYPTION_KEY` set (env or `config/cfg_files/.env`), private notes are encrypted at rest, same as the web app.

---

## Markdown Export / Import (Obsidian-compatible)

GoNotes can export your notes to a folder of Markdown files with YAML frontmatter — openable directly as an Obsidian vault — and import Markdown files (edited exports or plain `.md` files) back in.

### Export

```bash
./gonotes export-md --out ~/notes-vault --user <username>
```

| Flag | Aliases | Required | Description |
|------|---------|----------|-------------|
| `--out` | `-o` | Yes | Directory to write Markdown files into |
| `--user` | `-u` | Yes | Username whose notes to export |
| `--skip-private` | | No | Exclude private notes from the export |

- One file per note: `<Category>/<Title>.md` (uncategorized notes go in the vault root). All categories/subcategories, tags, and timestamps are carried in the frontmatter.
- **Private notes are exported decrypted by default** — exporting is the deliberate act that takes them out of encrypted storage. They keep `private: true` in frontmatter so a re-import restores privacy (and encryption). Use `--skip-private` to leave them out entirely.

Exported file format:

```markdown
---
guid: 0197f3c8-…            # stable identity — do not edit
title: 'Groceries: weekly'
tags:
    - errand
    - home
categories:
    - Household/weekly       # Name or Name/Subcategory
created: "2026-07-08T13:11:33Z"
updated: "2026-07-08T13:11:33Z"
---

Note body, with [[Wiki Links]] intact.
```

### Import

```bash
./gonotes import-md --in ~/notes-vault --user <username>
```

| Flag | Aliases | Required | Description |
|------|---------|----------|-------------|
| `--in` | `-i` | Yes | Directory to import from (`.md` files, searched recursively; hidden dirs like `.obsidian` are skipped) |
| `--user` | `-u` | Yes | Username to import notes under (must already exist) |

The `guid` frontmatter field anchors identity, so the whole flow is **idempotent** — export, edit in Obsidian, import, repeat:

- **guid matches an existing note** → updated, but only if the content actually differs (unchanged files are skipped). Updates go through the normal write path, so private notes are re-encrypted and hub-spoke sync change tracking keeps working.
- **guid present but unknown** → created, preserving the frontmatter `created`/`updated` timestamps.
- **no frontmatter at all** (a plain Markdown file) → created; the title comes from the filename and the containing folder becomes its category. The generated guid is **written back into the file** so a second import won't duplicate it.

Notes:

- Frontmatter categories are authoritative; missing categories are created on the fly. Categories are only ever added — removing one from a file does not unlink it in GoNotes.
- Filenames/folders are just presentation; renaming or moving a file changes nothing as long as the `guid` line is intact.

### Important: stop the server first

As with `import-gob`, the databases are single-writer, so stop the running server before invoking `export-md` or `import-md`. If you forget, the command refuses to start rather than opening files the server has open.

---

## Importing Notes from Legacy `go_notes`

GoNotes can bulk-import notes from a `.gob` file produced by the legacy [`go_notes`](https://github.com/) project (single `[]note.Note` value encoded with `encoding/gob`).

### Usage

```bash
./gonotes import-gob --file /path/to/notes.gob --user <username>
```

Flags:

| Flag     | Aliases | Required | Description                                                                 |
|----------|---------|----------|-----------------------------------------------------------------------------|
| `--file` | `-f`    | Yes      | Path to the `.gob` file to import                                           |
| `--user` | `-u`    | Yes      | Username to import notes under (must already exist)                         |
| `--dir`  | `-d`    | No       | Working directory (inherited from the top-level flag, default `~/.gonotes`) |

The command prints a one-line summary on completion:

```
import-gob: 42 imported, 0 skipped (duplicate GUID), 0 errored (of 42 total)
```

### Behavior

- **Timestamps are preserved.** Each imported note keeps its original `CreatedAt` and `UpdatedAt`; `AuthoredAt` is set to the source `UpdatedAt`.
- **Idempotent.** Notes are matched by source `Guid`; running the same import twice will skip everything on the second run.
- **Ownership.** All imported notes get `created_by` / `updated_by` set to the GUID of the user passed via `--user`.
- **Privacy.** All imported notes are stored as `IsPrivate=false` (no encryption). The legacy `Public` flag has different semantics (cross-user sharing, not encryption) and is intentionally discarded. Toggle individual notes to private after import if encryption is desired.
- **Tags pass through.** The legacy singular `Tag` field maps to the destination `Tags` field as-is (comma-separated string).

### Important: stop the server first

The bytdb databases are single-writer, so the running server must be stopped before invoking `import-gob` (it refuses to start while the server holds the files). After the import completes, restart the server normally.

### Field mapping

| Source (`go_notes/note.Note`)                 | Destination                   | Notes                                                                     |
|-----------------------------------------------|-------------------------------|---------------------------------------------------------------------------|
| `Guid`                                        | `GUID`                        | Preserved verbatim — drives duplicate detection                           |
| `Title`                                       | `Title`                       | Direct                                                                    |
| `Description`, `Body`, `Tag`                  | `Description`, `Body`, `Tags` | Empty source strings → `NULL`                                             |
| `CreatedAt`                                   | `CreatedAt`                   | Preserved                                                                 |
| `UpdatedAt`                                   | `UpdatedAt`, `AuthoredAt`     | Both populated from source `UpdatedAt`                                    |
| `Id`, `User`, `Creator`, `SharedBy`, `Public` | —                             | Discarded; destination assigns its own ID; ownership comes from `--user`  |

---

Built with Go, RWeb, Element, and Claude Opus
