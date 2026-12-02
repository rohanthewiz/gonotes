// Package static holds the web UI's files (embedded in the binary) and the
// one helper every page uses to link to them.
//
// # WHY A HELPER
//
// Pages used to link each asset with a hand-kept "?v=N", bumped by whoever
// remembered. It drifted (N-071): image_embed.js changed and kept ?v=2,
// auth.js and setup.js had no version, the login page linked app.css?v=4
// against the main page's v=19. With a one-hour cache that meant a browser
// could run last release's JavaScript against this release's HTML for up to
// an hour, and every asset was re-fetched every hour whether it changed or
// not.
//
// URL(path) appends the file's own content hash instead:
//
//	/static/js/app.js?v=3f9a1c2e7b
//	                    └─ first 10 hex digits of sha256(app.js as embedded)
//
// The hash changes exactly when the file does, so a versioned URL can be
// cached forever (Cache-Control: immutable) and an upgrade still fetches
// what changed and nothing else. The build commit was the suggested key; a
// content hash is better on both counts: unchanged files survive a release
// in the cache, and a development build with uncommitted edits (same commit,
// different bytes) cannot serve stale JavaScript.
//
// The server side (web/static.go) serves a request whose ?v matches the
// current hash as immutable, and anything else with an ETag to revalidate.
package static

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"sync"
)

// FS is the embedded UI: css/, js/ and vendor/ at its root, so paths are
// "js/app.js", "vendor/monaco/vs/loader.js".
//
//go:embed all:css all:js all:vendor
var FS embed.FS

// hashes caches each file's content hash: the files are embedded, so a hash
// can never change while the process runs.
var hashes sync.Map // path → string ("" for a missing file)

// Hash returns the first 10 hex digits of the sha256 of the embedded file at
// path, or "" when there is no such file.
func Hash(path string) string {
	if h, ok := hashes.Load(path); ok {
		return h.(string)
	}
	h := ""
	if data, err := fs.ReadFile(FS, path); err == nil {
		sum := sha256.Sum256(data)
		h = hex.EncodeToString(sum[:])[:10]
	}
	hashes.Store(path, h)
	return h
}

// URL is the address a page links an asset by: /static/<path>?v=<hash>. A
// path with no embedded file gets no version (and will 404), which makes a
// typo show up in the browser rather than be papered over.
func URL(path string) string {
	if h := Hash(path); h != "" {
		return "/static/" + path + "?v=" + h
	}
	return "/static/" + path
}
