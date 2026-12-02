# Session: N-070, N-086, N-071, N-072 — server hardening, spoke export address, assets

**Session ID:** `1b907dfd-b957-45df-b6b8-26b72e8fe1b1`
**Date:** 2026-12-02
**Branch:** master
**Base commit:** `c3609ef`, "Session doc: N-089, N-066, N-069; close all three, raise N-092"
**Code commits:** `dcecd41` (N-070), `bf530d3` (N-086), `c7b53e9` (N-071), `eb7d584` (N-072)

## The ask

Third batch of `/work-next-list` (triage in
`2026-1201-2338-n064-n065-n063-sync-ownership`). N-070 and N-086 touch the
server's exposure; N-071 and N-072 the static assets.

## N-070: hardening a hub reachable from a phone

- **Login throttle** (`web/api/login_limit.go`): only failures count; per
  client address 20 per 15 min, per address+username (lowercased) 5 per
  15 min; sliding window; 429 with Retry-After, checked before the password
  (no bcrypt for a blocked client); success clears that name's count. Keyed
  by address+name so nobody can lock the owner out from elsewhere.
- **Timing:** `AuthenticateUser` runs a bcrypt compare against
  `absentUserHash()` (random password at the real cost, computed once) for
  unknown names; "account is disabled" only after the password matches.
- **Client address** (`api.ClientAddr`): `GetConn().RemoteAddr()`, or rweb's
  `ClientIP()` (X-Forwarded-For first hop, X-Real-IP) only with
  `GONOTES_TRUST_PROXY=true`. `RateLimitMiddleware` now uses it; still not
  installed.
- **Body cap:** `web.ServerOptions(port)` sets `MaxRequestBodySize` 32 MB
  (`GONOTES_MAX_BODY_MB`). The spoke's `pushChanges` halves its batch on 413
  (`errPushTooLarge`) and re-reads the unsent stream; a single change over
  the cap errors naming the setting.
- **JWT secret:** unset → `loadOrCreateJWTSecret("data/jwt_secret")`, 64 hex
  chars from crypto/rand, 0600, `O_EXCL` (a race reads the winner's), warning
  logged. The old constant is gone; sessions signed with it end once.
- **Push ownership** (`pushOwnershipError` in `sync_refusal.go`): a pushed
  change to an existing item whose `created_by` is another user is a
  permanent refusal. Ownerless items and `userGUID == ""` unchecked.
- **TLS:** `GONOTES_TLS_CERT` + `GONOTES_TLS_KEY` → rweb `TLSCfg` on the same
  port. README: "Reaching a hub from outside your network" (Caddy example,
  trust-proxy, TUI's `GONOTES_URL`, limits, key file).
- Runtime: HTTPS with an openssl scratch cert answers, plain HTTP does not,
  2 MB body under a 1 MB cap → 413, key file mode 0600.
- Tests: `web/api/login_limit_test.go`, `web/api/login_throttle_test.go`,
  `models/n070_test.go`, `web/server_options_test.go`, two push tests.

## N-086: exported hub address

`POST /api/v1/admin/export-spoke-config` takes optional `hub_url`
(`normalizeHubURL`: http/https base, no path/query; else 400); default still
from Host, now `https` when the server serves TLS (`api.TLSCertEnv`/`TLSKeyEnv`,
which `web` reuses). Loopback result → `X-Hub-URL-Warning`; `X-Hub-URL` echoes
the address. ⚙ Settings: "Hub address spokes will use", prefilled with
`location.origin` unless loopback (then empty plus a hint); the warning
toast keeps the panel open. Test: `web/api/config_export_test.go`; headless
6 checks.

## N-071: asset versioning, caching, compression

- New package `gonotes/web/static` (`web/static/static.go`) owns the embed
  (`//go:embed all:css all:js all:vendor`) and `URL(path)` →
  `/static/<path>?v=<10 hex of sha256>` (`Hash` cached in a sync.Map). Content
  hash chosen over the build commit (documented): unchanged files stay cached
  across releases; a dirty dev build can't serve stale JS. All 16 page links
  use it.
- `web/static.go` `serveStatic`: matching `?v` → `immutable` 1 year; else
  `no-cache` + ETag, 304 on If-None-Match. `isAsset` (1-year cache for bare
  vendor paths, wrong after a re-vendor) removed. Static text gzipped once per
  file (`gzippedStaticCache`).
- `web/gzip.go` `GzipMiddleware` (after Drain): text responses ≥1 KB, client
  accepts gzip (q=0 respected), not already encoded.
- Tests: `web/static_test.go`; headless 11 checks across the four pages,
  Monaco activation via bare vendor paths.
- Memory note `cdp-browser-harness` updated: `?v` is automatic now.

## N-072: vendored rendering libraries, fallback, unreachable status

- `scripts/vendor_libs.sh` (curl+tar, npm tarballs) → `web/static/vendor/`
  `marked` 15.0.12 (jsdelivr's unpinned `npm/marked/marked.min.js` serves
  15.0.12, the last release with that root file; npm latest is 18.x),
  `dompurify` 3.5.0 (from 3.0.6), `highlight` 11.9.0 (go, python, bash, sql;
  github and github-dark styles), `mermaid` 11.17.2 (deferred; safe because
  `init` runs on DOMContentLoaded). VERSION and LICENSE files beside each.
  The hljs link carries `data-dark`/`data-light`; the inline script and
  `toggleTheme` read them.
- `renderNoteBodyHtml` in app.js: escaped `<pre class="render-fallback">`
  under a notice when marked/DOMPurify is missing or throws.
- `apiRequest` splits the fetch so a network failure (or 502/503/504) calls
  `noteServerContact(false)`; `UNREACHABLE_AFTER = 2` → status bar
  "Server unreachable" + one toast, saving the prior status; success restores
  it with "Connected to the server again". Network errors read "Cannot reach
  the GoNotes server". The spoke status poll is `quiet`. User actions still
  toast (a first draft muted them while unreachable; reverted).
- Headless 13 checks with jsdelivr/unpkg blocked, including a real server
  stop/restart (`cdp/server.sh restart`, which keeps the data dir).

## Harness

Scratchpad `cdp/lib.mjs` (openPage with token/localStorage, evaluate,
waitFor, screenshot, console error and dialog capture, checker, api helper)
and `cdp/server.sh start|restart|stop` on :18999.

## Verification

`gofmt -l .` clean, `go vet ./...`, `go test ./...` green after each item.

## Next

Closed: N-070, N-086, N-071, N-072. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: N-082 (a long toast does not wrap). Full list: `ai_docs/todo/next-list.md`.
