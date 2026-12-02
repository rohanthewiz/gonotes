// GoNotes Application JavaScript
// Handles all client-side interactivity for the landing page

(function() {
  'use strict';

  // Application state
  const state = {
    notes: [],
    categories: [],
    noteCategoryMap: {},  // { noteId: [{ categoryId, categoryName, subcategories }] }
    currentNote: null,
    selectedNotes: new Set(),
    isEditing: false,
    // Tags of the note in the edit form. The form has no tags field, so these
    // are carried through a save rather than typed (see saveNote).
    editTags: null,
    // Leases other sessions hold, keyed by note id: { label, since }. Drives
    // the ✎ badge in the list and nothing else (see refreshNoteLocks).
    noteLocks: new Map(),
    filters: {
      search: '',
      regex: false,            // when true, search term is treated as a regular expression
      categoryId: null,        // selected category ID from search bar dropdown
      categoryName: '',        // selected category name (for display)
      subcategories: [],       // selected subcategory chips
      subcatMode: 'all',       // how the chips combine: 'all' (AND) or 'any' (OR)
      privacy: 'all',
      date: 'all',
      unsynced: false,
      flagged: false
    },
    sort: {
      field: 'updated_at',
      order: 'desc'
    },
    // Advanced query state, owned by advanced_search.js.
    //
    // It sits beside `filters` rather than inside it for one concrete reason:
    // clearAllFilters() REPLACES state.filters with a fresh literal, which
    // would silently drop any key added there. It is also conceptually not a
    // filter — when a query is active it REPLACES the filter pipeline (see
    // getFilteredNotes), because the server has already done the selecting
    // and intersecting a SQL result with a category dropdown would answer a
    // question nobody asked.
    //
    //   active  — the query bar is open AND a query has been run
    //   text    — the query as typed
    //   notes   — the server's result, already ordered
    //   ordered — the query named its own ORDER BY (so don't re-sort)
    advanced: {
      active: false,
      text: '',
      notes: null,
      ordered: false,
      matched: 0,
      scanned: 0
    },
    user: null,
    // unsyncedGuids is the "Unsynced" filter's answer from the server: a Set
    // of note GUIDs, or null when the filter is off or not loaded yet.
    unsyncedGuids: null
  };

  // API configuration
  const API_BASE = '/api/v1';

  // ============================================
  // Markdown Configuration with Syntax Highlighting
  // ============================================

  // Copy icon: two offset rounded rectangles (the familiar "copy to clipboard"
  // glyph). Shared by the fenced-code-block button and the inline-codespan
  // button so both read as the same affordance at their different sizes.
  function copyIconSvg(size) {
    return `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>`;
  }

  // Configure Marked.js to use highlight.js for code blocks.
  // This provides syntax highlighting for Go, Python, JavaScript, TypeScript,
  // HTML, CSS, JSON, SQL, and Bash code blocks in note previews.
  // Mermaid code blocks are rendered as diagrams instead of code.
  function configureMarkdown() {
    const renderer = new marked.Renderer();

    // Custom code block renderer that integrates highlight.js
    // Design: Marked calls this synchronously for each fenced code block
    // Note: Marked v5+ passes a token object {text, lang, escaped} instead of separate params
    renderer.code = function(token) {
      const code = token.text || token;  // Handle both v5+ (object) and older (string) API
      const language = token.lang || '';
      // Normalize language identifier - handle null/undefined and trim whitespace
      const lang = (language || '').trim().toLowerCase();

      // Mermaid diagrams: render as a special div that mermaid.js will process
      if (lang === 'mermaid') {
        const id = 'mermaid-' + Math.random().toString(36).substr(2, 9);
        return `<div class="mermaid-diagram" id="${id}">${escapeHtmlForCode(code)}</div>`;
      }

      // Map common language aliases to highlight.js recognized names
      // This improves UX by accepting variations users commonly type
      const langMap = {
        'js': 'javascript',
        'ts': 'typescript',
        'sh': 'bash',
        'shell': 'bash',
        'py': 'python',
        'golang': 'go'
      };
      const resolvedLang = langMap[lang] || lang;

      // Apply syntax highlighting if highlight.js is available and knows the language
      let highlighted;
      if (typeof hljs !== 'undefined' && resolvedLang && hljs.getLanguage(resolvedLang)) {
        try {
          highlighted = hljs.highlight(code, { language: resolvedLang }).value;
        } catch (err) {
          // Fallback gracefully - log warning and show plain code
          console.warn('Highlight.js error for language:', resolvedLang, err);
          highlighted = escapeHtmlForCode(code);
        }
      } else {
        // No highlighting available - escape HTML for safe display
        highlighted = escapeHtmlForCode(code);
      }

      // Wrap in a container with a copy button overlay (top-right).
      // Raw code is stashed in a data attribute so the copy handler can read
      // the original (unescaped, un-highlighted) text.
      const rawB64 = btoa(unescape(encodeURIComponent(code)));
      const copyIcon = copyIconSvg(16);
      return `<div class="code-block-wrapper"><button type="button" class="code-copy-btn" data-code="${rawB64}" onclick="app.copyCodeBlock(this)" title="Copy code" aria-label="Copy code">${copyIcon}</button><pre><code class="hljs language-${resolvedLang || 'plaintext'}">${highlighted}</code></pre></div>`;
    };

    // Inline code (`backticked` spans) gets its own small copy button so short
    // snippets — commands, paths, identifiers — can be lifted out of a note in
    // the read-only view without a fiddly selection drag.
    //
    // Marked API note: current marked passes a token object whose `text` is the
    // RAW source and expects the renderer to escape it; older builds passed an
    // already-escaped plain string. Normalizing to raw text up front lets one
    // renderer serve both, and keeps the clipboard payload un-escaped.
    renderer.codespan = function(token) {
      const raw = typeof token === 'string'
        ? unescapeHtmlEntities(token)
        : (token.text || '');

      // Same stash-as-base64 trick as the block renderer: the button carries
      // the original text so the copy handler never has to reverse escaping or
      // syntax highlighting out of the DOM.
      const rawB64 = btoa(unescape(encodeURIComponent(raw)));
      const copyIcon = copyIconSvg(12);
      return `<span class="inline-code-wrapper"><code>${escapeHtmlForCode(raw)}</code>` +
        `<button type="button" class="inline-copy-btn" data-code="${rawB64}" title="Copy" aria-label="Copy code">${copyIcon}</button></span>`;
    };

    // Configure Marked options for GitHub Flavored Markdown
    marked.setOptions({
      renderer: renderer,
      gfm: true,           // Enable GitHub Flavored Markdown
      breaks: true,        // Convert single newlines to <br>
      pedantic: false,     // Don't be overly strict about markdown spec
      smartLists: true     // Better list handling
    });
  }

  // HTML escape for code blocks - separate from escapeHtml to avoid circular dependency
  function escapeHtmlForCode(text) {
    const div = document.createElement('div');
    div.textContent = text;
    return div.innerHTML;
  }

  // Inverse of escapeHtmlForCode: turns "&lt;div&gt;" back into "<div>".
  // A <textarea> is used deliberately — its content model is raw text, so
  // assigning innerHTML decodes entities without parsing any markup (no tags
  // are constructed, no scripts can run).
  function unescapeHtmlEntities(text) {
    const ta = document.createElement('textarea');
    ta.innerHTML = text;
    return ta.value;
  }

  // Initialize markdown configuration when marked library is available
  // Note: Configuration is deferred since marked is loaded from CDN
  function initMarkdownIfReady() {
    if (typeof marked !== 'undefined' && typeof hljs !== 'undefined') {
      configureMarkdown();
      return true;
    }
    return false;
  }

  // Try immediately, then retry in init() if not ready
  initMarkdownIfReady();

  // ============================================
  // MsgPack Body Encoding Utilities
  // ============================================

  // Enable/disable msgpack encoding for API requests
  // When enabled, note body content is encoded as msgpack for efficient transport
  // Can be toggled via settings or feature flag for backwards compatibility
  //
  // OFF, and the page no longer loads the MessagePack library. Three reasons:
  //
  //  - It never ran. The library's script URL was a 404 from the day it was
  //    added (see web/pages/landing/page.go), so `typeof MessagePack` was
  //    always 'undefined' and every request already took the plain-JSON path.
  //    Off is the behaviour the app has always had.
  //  - It does not save bytes. The body is a single string: msgpack adds a
  //    few bytes of framing and base64 then adds a third, so body_encoded is
  //    LARGER than the JSON string it replaces.
  //  - The encoded path was the riskier one. Its encoder failed on bodies
  //    past ~100 KB and the save went out with no usable body (fixed, both
  //    here and on the server, but only reachable with this flag on).
  //
  // The helpers below and the server's X-Body-Encoding support stay, so
  // turning this back on is this flag plus a pinned, vendored copy of the
  // library, not a rewrite.
  const USE_MSGPACK_ENCODING = false;

  // Encode note body to Base64-encoded msgpack format
  // Used before sending note data to server to reduce payload size
  // Design: Only the body field is msgpack-encoded; metadata stays as JSON for debugging
  function encodeMsgPackBody(body) {
    if (!body || typeof MessagePack === 'undefined') {
      return null;
    }

    try {
      // Encode string to msgpack bytes using @msgpack/msgpack library
      const encoded = MessagePack.encode(body);
      // Convert Uint8Array to Base64 string for JSON transport.
      //
      // The bytes go through String.fromCharCode in CHUNKS. Passing the whole
      // array in one apply() call makes every byte a function argument, and
      // engines cap the argument count: past roughly 100 KB (less in WebKit)
      // the call throws RangeError. That used to send this function to its
      // catch for any large note - a pasted screenshot, a long capture - and
      // the save then went out without a usable body. 32 KB per call is far
      // below every engine's limit.
      const CHUNK = 0x8000;
      let binary = '';
      for (let i = 0; i < encoded.length; i += CHUNK) {
        binary += String.fromCharCode.apply(null, encoded.subarray(i, i + CHUNK));
      }
      return btoa(binary);
    } catch (err) {
      console.error('MsgPack encode error:', err);
      return null;
    }
  }

  // Decode Base64-encoded msgpack to string
  // Used after receiving note data from server
  function decodeMsgPackBody(base64Encoded) {
    if (!base64Encoded || typeof MessagePack === 'undefined') {
      return null;
    }

    try {
      // Convert Base64 to Uint8Array
      const binaryString = atob(base64Encoded);
      const bytes = new Uint8Array(binaryString.length);
      for (let i = 0; i < binaryString.length; i++) {
        bytes[i] = binaryString.charCodeAt(i);
      }
      // Decode msgpack to string
      return MessagePack.decode(bytes);
    } catch (err) {
      console.error('MsgPack decode error:', err);
      return null;
    }
  }

  // Transform single note response from msgpack format to standard format
  // Handles body_encoded -> body conversion transparently
  function transformNoteFromMsgPack(note) {
    if (note && note.body_encoded !== undefined) {
      note.body = decodeMsgPackBody(note.body_encoded);
      delete note.body_encoded;
    }
    return note;
  }

  // Transform array of note responses from msgpack format
  function transformNotesFromMsgPack(notes) {
    if (!Array.isArray(notes)) {
      return notes;
    }
    return notes.map(transformNoteFromMsgPack);
  }

  // ============================================
  // API Helper Functions
  // ============================================

  function getAuthToken() {
    return localStorage.getItem('token');
  }

  function setAuthToken(token) {
    localStorage.setItem('token', token);
  }

  function clearAuthToken() {
    localStorage.removeItem('token');
  }

  // apiRequest wraps fetch with auth, msgpack decoding and error handling.
  //
  // By default a failure is toasted here, so the one-off call sites (save,
  // flag, load) need no error UI of their own. Batch loops opt out with
  // `quiet: true`: fifty locked notes would otherwise stack fifty toasts under
  // a summary toast that already says the same thing once. A quiet request
  // still logs and still throws, so the caller keeps the error and its
  // server-supplied message for that summary.
  async function apiRequest(endpoint, options = {}) {
    // `quiet`, `noReauth` and `_retried` are ours, not fetch's, so they are
    // peeled off before the options reach fetch rather than riding along as
    // unknown RequestInit keys. The originals are kept for a retry after
    // signing in again.
    const original = options;
    const { quiet = false, noReauth = false, _retried = false, ...fetchOptions } = options;
    options = fetchOptions;
    const token = getAuthToken();
    const headers = {
      'Content-Type': 'application/json',
      ...options.headers
    };

    // Add msgpack encoding header if enabled and MessagePack library is available
    // This signals to the server that we want body_encoded in responses
    const useMsgPack = USE_MSGPACK_ENCODING && typeof MessagePack !== 'undefined';
    if (useMsgPack) {
      headers['X-Body-Encoding'] = 'msgpack';
    }

    if (token) {
      headers['Authorization'] = `Bearer ${token}`;
    }

    // While this tab holds a note's lease, every request about that note
    // presents the token. Without it, the server's lock gate would refuse this
    // tab's own save, flag or delete, because the lease looks like somebody
    // else's to a request that doesn't prove otherwise. Matching on the
    // endpoint here covers every writer (form save, batch bar, flag button)
    // without each one having to know that leases exist.
    const leaseHeader = leaseHeaderFor(endpoint);
    if (leaseHeader) {
      headers[LEASE_HEADER] = leaseHeader;
    }

    try {
      let response;
      try {
        response = await fetch(`${API_BASE}${endpoint}`, {
          ...options,
          headers
        });
      } catch (networkError) {
        // No response at all: the server is down or the network is. Say so
        // in words rather than the browser's "Failed to fetch", and count it
        // toward the status bar's "Server unreachable" (noteServerContact).
        noteServerContact(false);
        const err = new Error('Cannot reach the GoNotes server');
        err.unreachable = true;
        throw err;
      }
      // A gateway's 502/503/504 means the same from here: the server behind
      // it is not answering (503 is also what a server shutting down sends).
      noteServerContact(![502, 503, 504].includes(response.status));

      const data = await response.json();

      if (!response.ok) {
        if (response.status === 401 && !endpoint.startsWith('/auth/login')) {
          // The session ended (token expired, or its account changed). This
          // used to clear the token and navigate to /login from ANY request,
          // the 30s lease heartbeat included, which threw away an open edit
          // (N-068). Now the user is asked for their password over whatever
          // is on screen, and the request is made again once they have
          // signed in. checkAuth opts out (noReauth): at page load there is
          // nothing on screen to keep, and it sends the user to /login.
          const err = new Error('Your session has ended; sign in again');
          err.status = 401;
          if (noReauth || _retried) throw err;
          if (await reauthenticate()) {
            return apiRequest(endpoint, { ...original, _retried: true });
          }
          throw err;
        }
        const err = new Error(data.error || 'Request failed');
        // The status lets a caller tell an expected refusal (a 404 for a link
        // that is already gone, say) from a real failure.
        err.status = response.status;
        // A 409 is a conflict, not a failure: either another session has the
        // note open (a GoNotes TUI in a cats pane, say) or somebody saved it
        // while this form was open. Both carry a detail object explaining
        // which, and both need the SERVER's message shown rather than a
        // generic one — "note is locked by pane w1:p3 since 2m ago" tells the
        // user what to do; "failed to save" does not. Callers test isConflict.
        if (response.status === 409) {
          err.isConflict = true;
          err.conflict = data.data || {};
        }
        throw err;
      }

      // Transform msgpack-encoded responses back to standard format
      // This handles body_encoded -> body conversion transparently
      if (useMsgPack && data.data) {
        if (Array.isArray(data.data)) {
          data.data = transformNotesFromMsgPack(data.data);
        } else if (data.data.body_encoded !== undefined) {
          data.data = transformNoteFromMsgPack(data.data);
        }
      }

      return data;
    } catch (error) {
      console.error('API request error:', error);
      // Background polls pass quiet, so an unreachable server is reported by
      // the status bar (noteServerContact), not a toast a minute; something
      // the user did, like Save, still says why it failed.
      if (!quiet) showToast(error.message, 'error');
      throw error;
    }
  }

  // ============================================
  // Server reachability
  // ============================================
  //
  // A stopped server used to show a "Failed to fetch" toast every minute
  // while the status bar went on saying "Synced" (N-072). Every request now
  // reports whether it reached the server; after UNREACHABLE_AFTER
  // consecutive failures the status bar says "Server unreachable" (and the
  // per-request toasts stop), and the first request that gets through puts
  // back what it said before and says so once. The periodic polls (note
  // locks every 30s, sync status every minute; both quiet) are what notice,
  // so it takes about a minute either way.
  const UNREACHABLE_AFTER = 2;
  const serverReach = { failures: 0, unreachable: false, saved: null };

  function noteServerContact(ok) {
    if (ok) {
      serverReach.failures = 0;
      if (!serverReach.unreachable) return;
      serverReach.unreachable = false;
      const saved = serverReach.saved || { status: 'synced', text: 'Ready' };
      serverReach.saved = null;
      updateSyncStatus(saved.status, saved.text);
      showToast('Connected to the server again', 'success');
      return;
    }
    serverReach.failures++;
    if (serverReach.unreachable || serverReach.failures < UNREACHABLE_AFTER) return;
    serverReach.unreachable = true;
    const statusEl = document.getElementById('sync-status');
    const textEl = document.getElementById('sync-status-text');
    serverReach.saved = {
      status: statusEl ? statusEl.className.replace(/^sync-status\s*/, '').split(' ')[0] || 'synced' : 'synced',
      text: textEl ? textEl.textContent : 'Ready'
    };
    updateSyncStatus('error', 'Server unreachable');
    showToast('Cannot reach the GoNotes server', 'error');
  }

  // ============================================
  // Note Leases (edit locks)
  // ============================================
  //
  // A lease tells other sessions (a GoNotes TUI in a cats pane, another
  // browser tab) that this tab has a note open for editing, so they are
  // refused before they start instead of colliding at save time. The server
  // keeps the registry (models/lock.go, web/api/locks.go); this is the web
  // client's side of it:
  //
  //   editNote ──► POST /notes/:id/lock ─┬─ granted ──► edit, renew every 30s
  //                                      └─ 409 held ─► confirm "take over?"
  //                                                      ├─ yes ► POST ?steal=true
  //                                                      └─ no  ► stay in preview
  //   leaving edit mode / new note / closing the tab ──► DELETE /notes/:id/lock
  //
  // The version guard (expected_version on save) stays in force underneath.
  // A lease stops a second editor from starting; the guard stops a second
  // write from landing if a lease lapses or is taken. The lease is therefore
  // best-effort: if taking one fails for any reason other than "someone else
  // has it", editing goes ahead and the guard still protects the save.

  // LEASE_HEADER must match api.LockHeaderName.
  const LEASE_HEADER = 'X-GoNotes-Lock';

  // Renew at models.LockHeartbeat (a third of the 90s TTL), so two missed
  // renewals still leave the lease alive. A background tab's timers are
  // throttled to about once a minute, which is still inside the TTL, and the
  // visibilitychange handler renews immediately when the tab comes back.
  const LEASE_HEARTBEAT_MS = 30000;

  // One session per page load, deliberately not kept in sessionStorage.
  // Duplicating a tab copies its sessionStorage, and two tabs sharing a
  // session id would share one lease, which is the case leases exist to
  // prevent. A reload therefore gets a new session, and the pagehide
  // release below frees the old one's lease so the reloaded tab can take it.
  const LEASE_SESSION_ID = generateGUID();

  // lease is the one lease this tab holds, or null. A tab edits one note at a
  // time, so one slot is all there is.
  let lease = null; // { noteId, token, timer }

  // leaseHolder is how this tab introduces itself. The server shows it to
  // whoever is turned away ("note is locked by web browser since 2m
  // ago"), so it has to be recognisable to a person.
  function leaseHolder() {
    return { session_id: LEASE_SESSION_ID, label: 'web browser', client: 'web' };
  }

  // leaseHeaderFor returns the token to send with a request for `endpoint`,
  // or '' when the request isn't about the leased note. It matches
  // /notes/42 and /notes/42/anything, but not /notes/421.
  function leaseHeaderFor(endpoint) {
    if (!lease || !lease.token) return '';
    const prefix = `/notes/${lease.noteId}`;
    const path = endpoint.split('?')[0];
    return (path === prefix || path.startsWith(prefix + '/')) ? lease.token : '';
  }

  // requestLease asks for the note's lease. It resolves to
  //   { granted: true, token }                 the lease is ours
  //   { granted: false, message }              somebody else holds it
  //   { granted: false, message, error: true } the request itself failed
  async function requestLease(noteId, steal) {
    try {
      const resp = await apiRequest(`/notes/${noteId}/lock${steal ? '?steal=true' : ''}`, {
        method: 'POST',
        quiet: true,
        body: JSON.stringify(leaseHolder())
      });
      return { granted: true, token: resp && resp.data ? resp.data.token : '' };
    } catch (error) {
      if (error.isConflict) return { granted: false, message: error.message };
      return { granted: false, message: error.message, error: true };
    }
  }

  // beginEditLease takes the lease for noteId before the edit form opens.
  // It resolves to true when editing should go ahead and false when the user
  // chose to leave the note to its current holder.
  async function beginEditLease(noteId) {
    // Re-entering edit on the note already leased (a second click on Edit)
    // keeps the lease as it is.
    if (lease && lease.noteId === noteId) return true;
    releaseLease();

    let result = await requestLease(noteId, false);
    if (!result.granted && !result.error) {
      // confirm() rather than a custom dialog: this is a yes/no question with
      // a consequence for someone else, and it has to block until answered.
      const takeOver = confirm(
        `${result.message}.\n\nTake over editing? If they save afterwards, their save will be refused.`);
      if (!takeOver) return false;
      result = await requestLease(noteId, true);
    }

    if (!result.granted) {
      // Not a conflict: the lock request itself failed. Edit anyway; the
      // version guard still stops a save from overwriting someone else's.
      console.error('Could not lease note for editing:', noteId, result.message);
      showToast('Could not reserve this note for editing — saves are still checked for conflicts', 'warning');
      return true;
    }

    lease = { noteId: noteId, token: result.token, timer: null };
    lease.timer = setInterval(renewLease, LEASE_HEARTBEAT_MS);
    return true;
  }

  // renewLease is the heartbeat. When a renewal fails, it tries to take the
  // lease again: a lease that merely lapsed (laptop asleep, network blip, a
  // throttled background tab) is taken back without bothering the user. Only
  // when someone else now holds the note is the user told, while they are
  // still typing rather than when they press Save.
  async function renewLease() {
    if (!lease) return;
    const held = lease;
    try {
      await apiRequest(`/notes/${held.noteId}/lock`, { method: 'PUT', quiet: true });
      return;
    } catch (error) {
      // Fall through to the re-acquire below.
    }
    if (lease !== held) return; // released while the request was in flight

    const result = await requestLease(held.noteId, false);
    if (lease !== held) return;
    if (result.granted) {
      held.token = result.token;
      return;
    }
    if (result.error) return; // server unreachable; the next tick tries again

    // Someone else has it. Stop renewing and drop the token, so this tab's
    // next save goes to the lock gate without it and gets the holder named in
    // the refusal, and the form keeps the user's text either way.
    clearInterval(held.timer);
    lease = null;
    showToast(`Your hold on this note was taken over — ${result.message}. Saving will be refused until they finish.`, 'warning', { persist: true });
  }

  // releaseLease gives the lease back. Safe to call with no lease held, so
  // every path out of edit mode can call it without checking first.
  function releaseLease() {
    if (!lease) return;
    const held = lease;
    lease = null;
    clearInterval(held.timer);
    // The token is sent explicitly: the lease slot is already cleared, so
    // apiRequest's automatic header would not add it.
    apiRequest(`/notes/${held.noteId}/lock`, {
      method: 'DELETE',
      quiet: true,
      headers: { [LEASE_HEADER]: held.token }
    }).catch(() => {
      // Nothing to do: an unreleased lease lapses on its own within the TTL.
    });
  }

  // A tab that is closed or navigated away can't await a request, so the
  // release goes out as a keepalive fetch, which the browser finishes after
  // the page is gone. If even that fails, the lease lapses within the TTL.
  window.addEventListener('pagehide', function() {
    if (!lease) return;
    const token = getAuthToken();
    try {
      fetch(`${API_BASE}/notes/${lease.noteId}/lock`, {
        method: 'DELETE',
        keepalive: true,
        headers: {
          'Authorization': token ? `Bearer ${token}` : '',
          [LEASE_HEADER]: lease.token
        }
      });
    } catch (err) {
      // Nothing to report to a page that is going away.
    }
    lease = null;
  });

  // A tab coming back to the foreground renews at once, rather than waiting
  // for a throttled timer that may be most of a TTL away.
  document.addEventListener('visibilitychange', function() {
    if (document.visibilityState === 'visible' && lease) renewLease();
  });

  // ---- "Being edited elsewhere" badges --------------------------------------
  //
  // The list marks a note with ✎ while another session (a TUI, another tab)
  // holds its lease, the web twin of the TUI's browse badge. One bulk
  // GET /note-locks per poll, never one per row.
  //
  // It is a hint, not a gate: editNote still asks the server at the moment of
  // editing, so a badge that is up to a poll interval stale costs nothing but
  // a moment of surprise. That is what sets the interval: the lease TTL is
  // 90s, so a 30s poll shows a lock within half a minute and drops a released
  // one about as fast, for one small request per tab per half minute. Hidden
  // tabs skip the poll entirely and refresh on return.
  //
  // This tab's own lease is left out by session id: the tab knows it is
  // editing, and badging the note it has open would read as a conflict.
  const NOTE_LOCK_POLL_MS = 30000;

  async function refreshNoteLocks() {
    if (document.visibilityState !== 'visible') return;
    let resp;
    try {
      // quiet: a failed poll is not worth a toast; the next one will retry.
      resp = await apiRequest('/note-locks', { quiet: true });
    } catch (err) {
      return;
    }
    const next = new Map();
    for (const l of (resp && resp.data) || []) {
      if (l.holder && l.holder.session_id === LEASE_SESSION_ID) continue;
      next.set(l.note_id, {
        label: (l.holder && l.holder.label) || 'another session',
        since: l.acquired_at
      });
    }
    // Re-render only on a change. The list can be long, and a redraw every
    // 30s would also reset hover state for nothing.
    const sig = m => [...m.entries()].map(([id, l]) => id + ':' + l.label).sort().join('|');
    if (sig(next) === sig(state.noteLocks)) return;
    state.noteLocks = next;
    renderNoteList();
  }

  setInterval(refreshNoteLocks, NOTE_LOCK_POLL_MS);
  document.addEventListener('visibilitychange', function() {
    if (document.visibilityState === 'visible') refreshNoteLocks();
  });

  // ============================================
  // Unsaved edits: dirty check, discard guard, local drafts
  // ============================================
  //
  // Leaving the edit form used to drop whatever was typed in it without a word:
  // a click on any list row, Escape in any input, `n`, a clipboard summary
  // landing, closing or reloading the tab. Three layers now stand between an
  // edit and its loss:
  //
  //   1. confirmDiscard()  every in-app way out of the form asks first, when
  //                        the form differs from what it was opened with.
  //   2. beforeunload      closing or reloading the tab gets the browser's own
  //                        "leave site?" question under the same test.
  //   3. local draft       while the form differs, a copy sits in localStorage,
  //                        so a crash, a killed tab or a "Leave" clicked by
  //                        mistake still loses nothing. It is offered back the
  //                        next time that note is edited, or at page load.
  //
  //   form opened ─► baseline = snapshot of the form
  //                       │
  //                       ▼  every DRAFT_TICK_MS while editing
  //        snapshot == baseline ? remove draft : write draft (when it changed)
  //
  //   way out ─► confirmDiscard ─┬─ clean ────────► leave (no draft to keep)
  //                              ├─ dirty, OK ────► leave, drop the draft
  //                              └─ dirty, Cancel ► stay in the form
  //   save ok ──────────────────────────────────► drop the draft
  //   pagehide / tab hidden ────────────────────► flush the draft, keep it
  //
  // DIRTY IS COMPUTED, NOT SET. "Dirty" is a comparison of the form against the
  // baseline, not a flag raised by input events. The form is written by more
  // paths than fire events — typing, the Monaco mirror, image paste/drop/attach,
  // Link to Note, Summarize, category cards, the Private box — and a flag would
  // have to be raised by each one and would silently miss the next one added.
  // A comparison cannot miss a writer, and it also goes clean again when the
  // user types their way back to the original, so reverting a stray keystroke
  // does not leave a question behind. The cost is one JSON.stringify of the
  // form per check: checks happen at exits and once per tick, and even a body
  // with embedded images serializes in about a millisecond.
  //
  // THE DRAFT IS KEYED BY USER AND NOTE GUID: gonotes-draft:<user>:<note>. The
  // GUID, not the numeric id, because a new note has a GUID from the moment the
  // form opens and an id only once it is saved, and because the GUID is what
  // survives a sync. The user, because localStorage belongs to the browser,
  // not to the account, and one person's draft must never be offered to the
  // next person who signs in on the same machine.
  //
  // PRIVATE NOTES GET NO DRAFT. They are encrypted at rest on the server, and a
  // plaintext copy in localStorage would undo that on disk. The dirty check and
  // beforeunload still protect them; only the crash copy is given up.
  //
  // A draft written by another tab that is still open must not be offered here:
  // restoring a new-note draft would put the same GUID into two forms. An
  // editing tab therefore stamps a small "live" key beside its draft every
  // DRAFT_LIVE_TOUCH_MS and removes it on pagehide; page load skips drafts whose
  // live stamp is fresher than DRAFT_LIVE_TTL_MS. A reload removes the stamp on
  // its way out (pagehide), so the reloaded page offers the draft at once; after
  // a crash, the stamp lapses within the TTL.
  const DRAFT_PREFIX = 'gonotes-draft:';
  const DRAFT_LIVE_PREFIX = 'gonotes-draft-live:';
  // Two seconds bounds what a crash can lose to the typing of the last tick;
  // close and reload lose nothing, because pagehide flushes.
  const DRAFT_TICK_MS = 2000;
  // The TTL leaves room for background-tab timer throttling (about one tick a
  // minute in Chrome), so a hidden tab's draft is not mistaken for abandoned.
  const DRAFT_LIVE_TOUCH_MS = 15000;
  const DRAFT_LIVE_TTL_MS = 90000;
  // A draft nobody came back to in a month is not going to be wanted.
  const DRAFT_MAX_AGE_MS = 30 * 24 * 60 * 60 * 1000;

  // edit is the edit session the form is in, or null in preview mode.
  //   guid        the note's GUID (the draft key)
  //   noteId      the note's id, or null for a note not yet saved
  //   wasPrivate  the note was private when opened: never drafted
  //   baseline    snapshotForm() as opened; baselineJSON is its string
  //   written     JSON of the form last written as a draft ('' = none yet)
  //   holdDraft   true until a draft left by an earlier session has been
  //               offered back, so the tick cannot delete it as "clean" first
  //   liveAt      when the live stamp was last written
  //   quotaWarned the "draft too large" toast was shown for this session
  let edit = null;

  function draftOwner() {
    return state.user ? (state.user.guid || String(state.user.id || '')) : '';
  }

  function draftKey(guid) {
    const owner = draftOwner();
    return owner && guid ? `${DRAFT_PREFIX}${owner}:${guid}` : '';
  }

  function draftLiveKey(guid) {
    const owner = draftOwner();
    return owner && guid ? `${DRAFT_LIVE_PREFIX}${owner}:${guid}` : '';
  }

  // snapshotForm is everything Save would send from the form, in one plain
  // object. Tags and categories are in it because the form changes them too
  // (the clipboard summary adds a tag; the cards add and remove categories),
  // and a draft that left them out would restore half an edit.
  function snapshotForm() {
    const val = id => {
      const el = document.getElementById(id);
      return el ? el.value : '';
    };
    const priv = document.getElementById('edit-private');
    return {
      title: val('edit-title'),
      description: val('edit-description'),
      body: val('edit-body'),
      is_private: !!(priv && priv.checked),
      tags: state.editTags || '',
      categories: window.app._snapshotCategoryEntries ? window.app._snapshotCategoryEntries() : []
    };
  }

  // isFormDirty reports whether the form differs from what it was opened with.
  function isFormDirty() {
    if (!edit || !state.isEditing) return false;
    return JSON.stringify(snapshotForm()) !== edit.baselineJSON;
  }

  // beginEditSession starts tracking a form that has just been filled (or
  // cleared, for a new note). Called after populateEditForm/clearEditForm, so
  // the baseline is the note as opened.
  //
  // The previous session must already be over: callers end it BEFORE they
  // refill the form, because ending it flushes its draft from what the form
  // holds, and once the form has the next note in it that flush would file
  // the next note's text under the previous note's GUID. The timer is
  // stopped here only as a backstop and nothing is written.
  function beginEditSession(guid, noteId, wasPrivate, holdDraft) {
    if (edit) clearInterval(edit.timer);
    const baseline = snapshotForm();
    edit = {
      guid: guid,
      noteId: noteId || null,
      wasPrivate: !!wasPrivate,
      baseline: baseline,
      baselineJSON: JSON.stringify(baseline),
      written: '',
      holdDraft: !!holdDraft,
      liveAt: 0,
      quotaWarned: false,
      timer: null
    };
    edit.timer = setInterval(draftTick, DRAFT_TICK_MS);
    if (window.app._resetSummaryUndo) window.app._resetSummaryUndo();
  }

  // rebaselineCategories folds the note's categories into the baseline once
  // they arrive. editNote opens the form before the categories request returns
  // (so the form is up at once), which means the baseline is taken with no
  // cards; without this, every existing note would read as dirty the moment
  // its categories rendered. Only the categories are replaced, so anything
  // typed while they loaded still counts as an edit.
  function rebaselineCategories() {
    if (!edit) return;
    edit.baseline.categories = snapshotForm().categories;
    edit.baselineJSON = JSON.stringify(edit.baseline);
  }

  // endEditSession stops tracking the form.
  //   'saved' / 'discarded'  the draft has no further use and is removed.
  //   anything else          the draft is flushed: kept when the form still
  //                          differs (an exit nobody guarded then still loses
  //                          nothing), removed when it is clean.
  function endEditSession(outcome) {
    if (!edit) return;
    if (outcome === 'saved' || outcome === 'discarded') {
      removeDraft(edit.guid);
    } else if (!edit.holdDraft) {
      writeDraft();
    }
    clearInterval(edit.timer);
    edit = null;
    if (window.app._resetSummaryUndo) window.app._resetSummaryUndo();
  }

  function draftTick() {
    if (!edit || !state.isEditing || edit.holdDraft) return;
    writeDraft();
  }

  // writeDraft brings the stored draft in line with the form: removed when the
  // form is clean or private, rewritten when it changed since the last write.
  function writeDraft() {
    if (!edit) return;
    const key = draftKey(edit.guid);
    if (!key) return;
    const snap = snapshotForm();
    const json = JSON.stringify(snap);
    if (json === edit.baselineJSON || snap.is_private || edit.wasPrivate) {
      removeDraft(edit.guid);
      edit.written = '';
      return;
    }
    if (json !== edit.written) {
      const draft = {
        v: 1,
        guid: edit.guid,
        noteId: edit.noteId,
        // The version the form was opened on, so a restore can tell whether
        // the note has moved on since. Read at write time because a refused
        // save that the user then forces through advances it (see saveNote).
        baseVersion: (state.currentNote && edit.noteId && state.currentNote.id === edit.noteId)
          ? (state.currentNote.version || 0) : 0,
        savedAt: Date.now(),
        form: snap
      };
      try {
        localStorage.setItem(key, JSON.stringify(draft));
        edit.written = json;
      } catch (err) {
        // Almost always the quota: a body with embedded images can outgrow the
        // few megabytes a browser allows. The previous (older) draft is left
        // in place, since an older copy beats none, and its age is shown when
        // it is offered. Said once per session, not every tick.
        console.warn('Could not keep a local draft of this note:', err);
        if (!edit.quotaWarned) {
          edit.quotaWarned = true;
          showToast('This note is too large to keep a local backup copy — save often', 'warning');
        }
        return;
      }
    }
    touchDraftLive();
  }

  // pageGoing is set from pagehide until a back/forward-cache restore. While
  // it is set, the live stamp is not written: an unloading page still gets a
  // visibilitychange(hidden) AFTER pagehide, and its flush would otherwise
  // re-stamp the draft as live just after pagehide removed the stamp, so the
  // reloaded page would skip its own draft as "open in another tab".
  let pageGoing = false;

  function touchDraftLive() {
    if (!edit || pageGoing || Date.now() - edit.liveAt < DRAFT_LIVE_TOUCH_MS) return;
    try {
      localStorage.setItem(draftLiveKey(edit.guid), String(Date.now()));
      edit.liveAt = Date.now();
    } catch (err) {
      // A missing stamp only means another tab might offer this draft; the
      // lease (existing notes) and the duplicate GUID refusal (new ones) still
      // stop it from being saved twice.
    }
  }

  function readDraft(guid) {
    const key = draftKey(guid);
    if (!key) return null;
    try {
      const draft = JSON.parse(localStorage.getItem(key) || 'null');
      return draft && draft.form ? draft : null;
    } catch (err) {
      localStorage.removeItem(key);
      return null;
    }
  }

  function removeDraft(guid) {
    const key = draftKey(guid);
    if (!key) return;
    localStorage.removeItem(key);
    localStorage.removeItem(draftLiveKey(guid));
  }

  // applyDraft puts a draft's fields into the open form. The baseline is left
  // alone, so the form reads as dirty afterwards — which it is: the restored
  // text is not saved.
  function applyDraft(form) {
    document.getElementById('edit-title').value = form.title || '';
    document.getElementById('edit-description').value = form.description || '';
    document.getElementById('edit-body').value = form.body || '';
    document.getElementById('edit-private').checked = !!form.is_private;
    state.editTags = form.tags || null;
    if (window.app._syncBodyToMonaco) window.app._syncBodyToMonaco();
    if (window.app._restoreCategoryEntries) window.app._restoreCategoryEntries(form.categories || []);
    updateEditMetaSummary();
  }

  function draftAge(draft) {
    return formatRelativeTime(new Date(draft.savedAt || Date.now()).toISOString()).toLowerCase();
  }

  // offerDraft runs once a note's form is fully open (categories included) and
  // asks whether to bring back a draft an earlier session left for it.
  //   choice 'ask'      confirm first; Cancel removes the draft
  //   choice 'restore'  the user already said yes (the page-load offer)
  // A draft identical to the form is removed without asking: it is what a
  // save that succeeded just before a crash leaves behind.
  function offerDraft(choice) {
    if (!edit) return;
    edit.holdDraft = false;
    const draft = readDraft(edit.guid);
    if (!draft) return;
    if (JSON.stringify(draft.form) === JSON.stringify(snapshotForm())) {
      removeDraft(edit.guid);
      return;
    }
    if (choice !== 'restore') {
      const name = (draft.form.title || '').trim() || 'this note';
      let msg = `“${name}” has unsaved changes kept in this browser (${draftAge(draft)}).`;
      if (draft.baseVersion && state.currentNote && state.currentNote.version &&
          draft.baseVersion !== state.currentNote.version) {
        msg += '\n\nThe note has been changed elsewhere since then. Restoring puts your ' +
          'version over that change when you save.';
      }
      msg += '\n\nOK: restore them.\nCancel: discard them and edit the note as saved.';
      if (!confirm(msg)) {
        removeDraft(edit.guid);
        return;
      }
    }
    applyDraft(draft.form);
    showToast('Unsaved changes restored — Save to keep them', 'success');
  }

  // offerDraftAtLoad offers back what a reload, a closed tab or a crash left
  // behind. One draft per load, the newest, because a tab edits one note at a
  // time; drafts of existing notes that are not chosen here are still offered
  // when their note is next edited.
  function offerDraftAtLoad() {
    pruneDrafts();
    const owner = draftOwner();
    if (!owner) return;
    const mine = `${DRAFT_PREFIX}${owner}:`;
    const candidates = [];
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (!key || !key.startsWith(mine)) continue;
      const draft = readDraft(key.slice(mine.length));
      if (!draft) continue;
      // Still being written by another open tab: not abandoned, not ours.
      const live = Number(localStorage.getItem(draftLiveKey(draft.guid)) || 0);
      if (live && Date.now() - live < DRAFT_LIVE_TTL_MS) continue;
      candidates.push(draft);
    }
    candidates.sort((a, b) => (b.savedAt || 0) - (a.savedAt || 0));

    for (const draft of candidates) {
      const note = state.notes.find(n => n.guid === draft.guid);
      // Already saved as the draft has it (a save that landed just before the
      // tab died): nothing to offer.
      if (note && draftMatchesNote(draft, note)) {
        removeDraft(draft.guid);
        continue;
      }

      const name = (draft.form.title || '').trim() || (note ? 'a note' : 'a new note');
      const gone = !note && draft.noteId;
      let msg = `Unsaved changes to “${name}” were kept in this browser (${draftAge(draft)}).`;
      if (gone) msg += '\n\nThat note has since been deleted; restoring opens your changes as a new note.';
      msg += '\n\nOK: open them in the editor.\nCancel: discard them.';
      if (!confirm(msg)) {
        removeDraft(draft.guid);
        return;
      }

      if (note) {
        // editNote takes the lease and loads categories, then offerDraft
        // applies this draft without asking again.
        editNoteWithDraft(note.id, 'restore');
        return;
      }
      // A note never saved keeps its GUID. A deleted one gets a fresh GUID:
      // reusing it could collide with the deletion's sync tombstone.
      const guid = gone ? generateGUID() : draft.guid;
      if (gone) removeDraft(draft.guid);
      startNewNote(guid);
      applyDraft(draft.form);
      showToast('Unsaved changes restored — Save to keep them', 'success');
      return;
    }
  }

  // draftMatchesNote reports whether a draft holds nothing the saved note does
  // not, judged from what the page has loaded: the list payload for the fields
  // and tags, noteCategoryMap for the categories. Every field Save writes is
  // compared, categories included: a draft whose only change is a category
  // card is still an unsaved edit and must not be dropped as "already saved".
  // When in doubt it answers false, which costs one needless question; the
  // other mistake would cost the edit.
  function draftMatchesNote(draft, note) {
    const f = draft.form;
    if ((note.title || '') !== (f.title || '') ||
        (note.description || '') !== (f.description || '') ||
        (note.body || '') !== (f.body || '') ||
        !!note.is_private !== !!f.is_private ||
        (note.tags || '') !== (f.tags || '')) {
      return false;
    }
    // Categories as "name → sorted selected subcategories", the comparison
    // the server makes (names folded, subcategory order ignored).
    const canon = list => JSON.stringify(list
      .map(c => [String(c.name || '').toLowerCase(), (c.subs || []).slice().sort()])
      .sort((x, y) => (x[0] < y[0] ? -1 : x[0] > y[0] ? 1 : 0)));
    const saved = (state.noteCategoryMap[note.id] || [])
      .map(m => ({ name: m.categoryName, subs: m.subcategories }));
    const drafted = (f.categories || [])
      .map(c => ({ name: c.categoryName, subs: c.selectedSubcats }));
    return canon(saved) === canon(drafted);
  }

  // pruneDrafts drops drafts (any user's) older than DRAFT_MAX_AGE_MS, and
  // live stamps left by a tab that died, so storage cannot fill with them.
  function pruneDrafts() {
    const now = Date.now();
    const stale = [];
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (!key) continue;
      if (key.startsWith(DRAFT_PREFIX)) {
        let savedAt = 0;
        try { savedAt = (JSON.parse(localStorage.getItem(key) || '{}') || {}).savedAt || 0; } catch (err) { /* unreadable: prune */ }
        if (now - savedAt > DRAFT_MAX_AGE_MS) stale.push(key);
      } else if (key.startsWith(DRAFT_LIVE_PREFIX)) {
        if (now - Number(localStorage.getItem(key) || 0) > DRAFT_MAX_AGE_MS) stale.push(key);
      }
    }
    stale.forEach(key => localStorage.removeItem(key));
  }

  // confirmDiscard is the one question every in-app way out of the edit form
  // asks: list rows, the sync panel's Open, Escape, Cancel, `n`, New, a
  // clipboard summary, logout. It answers true when leaving may go ahead —
  // the form is clean, or the user agreed to discard — and false when the user
  // chose to stay. Agreeing ends the session as discarded (the draft goes), so
  // the caller's own exit finds nothing left to protect.
  //
  // confirm() rather than a custom dialog, as for the lease takeover: the
  // caller has to stop until it is answered, and every caller is synchronous.
  function confirmDiscard() {
    if (!isFormDirty()) return true;
    const title = (document.getElementById('edit-title').value || '').trim();
    const name = title ? `“${title}”` : 'this new note';
    if (!confirm(`Discard unsaved changes to ${name}?\n\nOK: discard them.\nCancel: keep editing.`)) {
      return false;
    }
    endEditSession('discarded');
    return true;
  }
  window.app = window.app || {};
  window.app._confirmDiscard = confirmDiscard;
  window.app._isFormDirty = isFormDirty;
  // The GUID of the note in the edit form, or '' when none is open. Lets the
  // summarizer tell whether the form it started from is still the one open.
  window.app._editingGuid = function() { return edit && state.isEditing ? edit.guid : ''; };

  // Closing or reloading the tab. Browsers show their own wording and ignore
  // any custom message; returnValue is set for the ones that still read it.
  // The draft is flushed first, so even "Leave" keeps the text.
  window.addEventListener('beforeunload', function(e) {
    if (!isFormDirty()) return;
    if (!edit.holdDraft) writeDraft();
    e.preventDefault();
    e.returnValue = '';
  });

  // pagehide is the last event a closing tab reliably gets. The draft is
  // flushed and the live stamp removed, so the next load (a reload, usually)
  // treats the draft as abandoned and offers it. The session itself is kept:
  // a page restored from the back/forward cache carries on editing, and its
  // next tick stamps the draft live again.
  window.addEventListener('pagehide', function() {
    pageGoing = true;
    if (!edit) return;
    if (!edit.holdDraft) writeDraft();
    localStorage.removeItem(draftLiveKey(edit.guid));
    edit.liveAt = 0;
  });

  // Back from the back/forward cache: this page is editing again, so its
  // draft is live again from the next tick.
  window.addEventListener('pageshow', function(e) {
    if (e.persisted) pageGoing = false;
  });

  // A hidden tab may be discarded without a pagehide (mobile browsers, memory
  // pressure), so going to the background flushes too.
  document.addEventListener('visibilitychange', function() {
    if (document.visibilityState === 'hidden' && edit && !edit.holdDraft) writeDraft();
  });

  // ============================================
  // Authentication Functions
  // ============================================

  // checkAuth confirms the stored token at page load. Only a 401 signs the
  // page out. A 5xx or a network failure used to clear the token as well
  // (N-068), so a server restarting under an open tab sent its user to the
  // sign-in page with a perfectly good session; now the page waits for the
  // server, saying so, and carries on when it answers.
  async function checkAuth() {
    const token = getAuthToken();
    if (!token) {
      window.location.href = '/login';
      return false;
    }

    for (let attempt = 0; ; attempt++) {
      try {
        const response = await apiRequest('/auth/me', { quiet: true, noReauth: true });
        if (response && response.data) {
          state.user = response.data;
          updateUserDisplay();
          return true;
        }
        return false;
      } catch (error) {
        if (error.status === 401) {
          clearAuthToken();
          window.location.href = '/login';
          return false;
        }
        if (attempt === 0) showToast('Cannot reach the GoNotes server; retrying…', 'error');
        updateSyncStatus('error', 'Server unreachable');
        await new Promise(r => setTimeout(r, Math.min(30000, 2000 * (attempt + 1))));
      }
    }
  }

  // ============================================
  // Session: refresh while active, sign in again in place
  // ============================================
  //
  // A session token lasts TokenExpirationHours (7 days) from when it was
  // issued, and /auth/refresh, which issues a new one for a still-valid
  // token, was never called. So a tab in daily use signed its user out on day
  // seven, mid-edit or not. Now:
  //
  //   active use ──► token over a day old ──► POST /auth/refresh (new 7 days)
  //   a 401 anyway ──► reauthenticate(): password dialog over the page,
  //                    the failed request retried after signing in
  //
  // "Active" is a key or pointer press in the last hour, so a tab left open
  // and untouched still expires a week after it was last used.
  const REFRESH_AFTER_MS = 24 * 3600 * 1000;   // refresh tokens older than this
  const ACTIVE_WINDOW_MS = 3600 * 1000;        // "active" means input this recently
  const REFRESH_CHECK_MS = 10 * 60 * 1000;     // how often to look
  let lastActivity = Date.now();
  ['keydown', 'pointerdown'].forEach(ev =>
    document.addEventListener(ev, () => { lastActivity = Date.now(); }, { capture: true, passive: true }));

  // tokenTimes reads iat/exp (ms) from a JWT's payload without verifying it:
  // the server verifies; this only decides when to ask for a fresh one.
  function tokenTimes(token) {
    try {
      const payload = JSON.parse(atob(token.split('.')[1].replace(/-/g, '+').replace(/_/g, '/')));
      return { iat: (payload.iat || 0) * 1000, exp: (payload.exp || 0) * 1000 };
    } catch (e) {
      return null;
    }
  }

  async function maybeRefreshToken() {
    const token = getAuthToken();
    const t = token && tokenTimes(token);
    if (!t || Date.now() - lastActivity > ACTIVE_WINDOW_MS) return;
    if (Date.now() - t.iat < REFRESH_AFTER_MS || Date.now() >= t.exp) return;
    try {
      // Plain fetch, not apiRequest: a refusal here is not worth a dialog;
      // the next real request meets the 401 and asks.
      const resp = await fetch(`${API_BASE}/auth/refresh`, {
        method: 'POST',
        headers: { 'Authorization': `Bearer ${token}` }
      });
      if (!resp.ok) return;
      const data = await resp.json();
      if (data && data.data && data.data.token && getAuthToken() === token) {
        setAuthToken(data.data.token);
      }
    } catch (e) {
      // Unreachable: try again on the next check.
    }
  }
  setInterval(maybeRefreshToken, REFRESH_CHECK_MS);

  // reauthenticate asks for the password over the page and resolves true once
  // the user has signed in again (the new token stored), false if they chose
  // the sign-in page instead. Concurrent 401s share one dialog.
  let reauthPromise = null;
  function reauthenticate() {
    if (reauthPromise) return reauthPromise;
    reauthPromise = new Promise(resolve => {
      const username = (state.user && state.user.username) || '';
      const overlay = document.createElement('div');
      overlay.className = 'reauth-overlay';
      overlay.innerHTML = `
        <form class="reauth-dialog" autocomplete="on">
          <h3>Signed out</h3>
          <p>Your session has ended. Sign in again to carry on; what you have open stays as it is.</p>
          <input type="text" class="form-input" name="username" autocomplete="username" readonly>
          <input type="password" class="form-input" name="password" autocomplete="current-password" placeholder="Password" required>
          <p class="reauth-error" role="alert"></p>
          <div class="reauth-actions">
            <button type="button" class="btn btn-secondary reauth-leave">Go to the sign-in page</button>
            <button type="submit" class="btn btn-primary">Sign in</button>
          </div>
        </form>`;
      const form = overlay.querySelector('form');
      const errEl = overlay.querySelector('.reauth-error');
      form.elements.username.value = username;
      if (!username) form.elements.username.removeAttribute('readonly');
      document.body.appendChild(overlay);
      (username ? form.elements.password : form.elements.username).focus();

      const finish = (ok) => {
        overlay.remove();
        reauthPromise = null;
        resolve(ok);
      };
      overlay.querySelector('.reauth-leave').addEventListener('click', () => {
        finish(false);
        // beforeunload still asks about a dirty form, and pagehide keeps its
        // draft (non-private notes), as for any other way of leaving.
        window.location.href = '/login';
      });
      form.addEventListener('submit', async (e) => {
        e.preventDefault();
        errEl.textContent = '';
        const submit = form.querySelector('button[type=submit]');
        submit.disabled = true;
        try {
          const resp = await fetch(`${API_BASE}/auth/login`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ username: form.elements.username.value, password: form.elements.password.value })
          });
          const data = await resp.json().catch(() => ({}));
          if (resp.ok && data.data && data.data.token) {
            setAuthToken(data.data.token);
            if (data.data.user) { state.user = data.data.user; updateUserDisplay(); }
            showToast('Signed in again', 'success');
            finish(true);
            return;
          }
          errEl.textContent = data.error || 'Sign-in failed';
        } catch (err) {
          errEl.textContent = 'Cannot reach the GoNotes server';
        }
        submit.disabled = false;
        form.elements.password.select();
      });
    });
    return reauthPromise;
  }

  function updateUserDisplay() {
    if (state.user) {
      const avatar = document.getElementById('user-avatar');
      const username = document.getElementById('username-display');
      if (avatar) {
        avatar.textContent = (state.user.username || 'U').charAt(0).toUpperCase();
      }
      if (username) {
        username.textContent = state.user.username || '';
      }
    }
  }

  window.app = window.app || {};
  window.app.logout = function() {
    // Logging out leaves the page, so an open form is asked about first. A
    // confirmed discard also drops its draft, so nothing of it is kept.
    if (!confirmDiscard()) return;
    clearAuthToken();
    window.location.href = '/login';
  };

  // ============================================
  // Theme Toggle
  // ============================================

  window.app.toggleTheme = function() {
    const html = document.documentElement;
    const current = html.getAttribute('data-theme');
    const next = current === 'dark-green' ? 'light' : 'dark-green';
    html.setAttribute('data-theme', next);
    localStorage.setItem('gonotes-theme', next);
    // Update toggle button icon
    const btn = document.getElementById('btn-theme-toggle');
    if (btn) btn.textContent = next === 'dark-green' ? '\u2600' : '\u263E';
    // Update highlight.js theme for code blocks
    const hljsLink = document.getElementById('hljs-theme');
    // Both stylesheets' URLs (vendored, content-hashed) are on the link
    // element; see page.go.
    if (hljsLink) {
      hljsLink.href = hljsLink.getAttribute(next === 'dark-green' ? 'data-dark' : 'data-light');
    }
  };

  // ============================================
  // Notes CRUD Functions
  // ============================================

  // loadNotes pulls the WHOLE library into state.notes — no limit parameter.
  //
  // That is deliberate, not careless. Every filter this UI offers (search,
  // regex, category, subcategory, flagged, privacy) runs client-side in
  // getFilteredNotes over state.notes; there is no pagination control and no
  // server-side search. So whatever this request leaves behind is not merely
  // "below the fold" — it is invisible to search, uncountable in the result
  // count, and unreachable by select-all. The old `?limit=100` therefore did
  // not page the library, it silently truncated it: with 400 notes, a search
  // combed 100 of them and select-all-then-delete removed at most 100.
  //
  // Asking for everything costs the server nothing extra either. ListNotes
  // reads both databases in full, merges, and sorts before it applies
  // limit/offset in memory (models/note.go), so N paged requests would be N
  // full scans to obtain what one request already has in hand.
  //
  // Omitting `limit` is how the API spells "no limit" — see ListNotes, where
  // an absent parameter leaves limit at 0 and 0 means unbounded.
  //
  // Resolves to true when the list was loaded and false when it was not, for
  // callers that must not read an empty state.notes as "there are no notes"
  // (offerDraftAtLoad would take every draft's note for deleted).
  async function loadNotes() {
    updateSyncStatus('syncing', 'Loading...');
    try {
      const response = await apiRequest('/notes');
      if (response && response.data) {
        state.notes = response.data;
        // renderNoteList prunes the batch selection against what it renders,
        // so ids that vanished server-side (deleted elsewhere, synced away)
        // drop out of the selection here rather than lingering as phantoms.
        renderNoteList();
        updateResultCount();
        updateSyncStatus('synced', 'Synced');
        notesChanged();
        return true;
      }
    } catch (error) {
      updateSyncStatus('error', 'Failed to load');
    }
    return false;
  }

  // notesChanged brings the list's derived views up to date after the notes
  // changed: every reload, and every change patched in without one (a flag).
  //
  // Two views do not derive from state.notes (N-076). An active advanced
  // query shows the server's answer, a snapshot: a note flagged, edited or
  // deleted kept its old row until the query was run again, so it is re-run
  // now (debounced in advanced_search.js). And the "Unsynced" filter shows
  // the notes the server says are still owed to the hub, which a save
  // changes.
  function notesChanged() {
    if (state.advanced.active && window.app._refreshAdvancedQuery) window.app._refreshAdvancedQuery();
    if (state.filters.unsynced) loadUnsyncedGuids();
  }

  // upsertNote and removeNotes patch state.notes from a write's own response
  // instead of re-downloading the whole library, bodies and all, after every
  // save, delete, duplicate or privacy change (N-073): the server answers
  // each of those with the note as it now stands. Both re-render and run
  // notesChanged, as a reload would.
  function upsertNote(note) {
    if (!note || note.id === undefined) return;
    const idx = state.notes.findIndex(n => n.id === note.id);
    if (idx === -1) state.notes.push(note);
    else state.notes[idx] = note;
    afterLocalNotesPatch();
  }

  // patchNotes upserts several notes with one re-render.
  function patchNotes(notes) {
    for (const note of notes) {
      const idx = state.notes.findIndex(n => n.id === note.id);
      if (idx === -1) state.notes.push(note);
      else state.notes[idx] = note;
    }
    afterLocalNotesPatch();
  }

  function removeNotes(ids) {
    const gone = new Set(ids);
    if (gone.size === 0) return;
    state.notes = state.notes.filter(n => !gone.has(n.id));
    afterLocalNotesPatch();
  }

  function afterLocalNotesPatch() {
    renderNoteList();
    updateResultCount();
    notesChanged();
  }

  // ============================================
  // "Unsynced" filter
  // ============================================

  // loadUnsyncedGuids fetches the GUIDs of notes with changes the hub has not
  // received (GET /sync/control/unsynced) into state.unsyncedGuids and
  // re-renders. A server that does not sync answers 503: the chip is turned
  // off and hidden, since there is nothing for a note to be unsynced from.
  let unsyncedSeq = 0;
  async function loadUnsyncedGuids() {
    const seq = ++unsyncedSeq;
    let resp;
    try {
      resp = await apiRequest('/sync/control/unsynced', { quiet: true });
    } catch (err) {
      if (seq !== unsyncedSeq) return;
      if (err.status === 503) {
        state.filters.unsynced = false;
        state.unsyncedGuids = null;
        setUnsyncedChipVisible(false);
        showToast('This server does not sync with a hub, so no note is unsynced', 'info');
      } else {
        showToast('Could not read which notes are unsynced: ' + err.message, 'error');
      }
      renderNoteList();
      updateResultCount();
      updateActiveFilters();
      return;
    }
    if (seq !== unsyncedSeq) return; // a newer request is on its way
    state.unsyncedGuids = new Set((resp && resp.data && resp.data.note_guids) || []);
    renderNoteList();
    updateResultCount();
  }

  // setUnsyncedChipVisible shows or hides the chip (and clears it when hidden).
  function setUnsyncedChipVisible(visible) {
    const input = document.getElementById('filter-unsynced');
    if (!input) return;
    const chip = input.closest('.filter-chip');
    if (chip) chip.style.display = visible ? '' : 'none';
    if (!visible) input.checked = false;
  }

  // newNote opens an empty form. It answers false when the user chose to keep
  // editing the note already open (see confirmDiscard), so a caller that
  // fills the new form in afterwards (the clipboard summary) knows not to.
  window.app.newNote = function() {
    if (!confirmDiscard()) return false;
    startNewNote(generateGUID());
    return true;
  };

  // startNewNote is newNote past the discard question, with the GUID chosen
  // by the caller: a fresh one, or a never-saved draft's own (offerDraftAtLoad).
  function startNewNote(guid) {
    // A new note has no id to lease; whatever this tab was editing is done.
    // Its session ends while the form still shows it (see beginEditSession).
    releaseLease();
    endEditSession();
    state.currentNote = null;
    state.isEditing = true;
    clearEditForm();
    document.getElementById('edit-guid').value = guid;
    // Nothing earlier can have written a draft under a GUID minted just now,
    // so there is nothing to hold for; a restored draft is applied by the
    // caller, after this baseline, and so reads as the unsaved edit it is.
    beginEditSession(guid, null, false, false);
    showEditMode();
  }

  window.app.editNote = function(noteId) {
    return editNoteWithDraft(noteId, 'ask');
  };

  // editNoteWithDraft is editNote with a say over a draft left for the note:
  // 'ask' offers it back, 'restore' applies it (the page-load offer already
  // asked). See offerDraft.
  async function editNoteWithDraft(noteId, draftChoice) {
    const note = state.notes.find(n => n.id === noteId);
    if (note) {
      // Asking to edit the note that is already in the form (`e`, or its
      // row's Edit button) is a no-op. It used to re-read the note and refill
      // the form, which threw away everything typed so far.
      if (state.isEditing && edit && edit.noteId === noteId) {
        document.getElementById('edit-title').focus();
        return;
      }
      // Switching from another open form to this one asks first, before the
      // lease request below can release that form's lease.
      if (!confirmDiscard()) return;
      const wasEditing = state.isEditing;

      // Lease first, form second. Opening the form before knowing whether
      // someone else has the note open would let the user start typing into an
      // edit they might then be asked to abandon.
      if (!(await beginEditLease(noteId))) {
        // Turned away from this note while another form was open. That form's
        // lease is already gone (beginEditLease releases before asking) and
        // its edits, if any, were just discarded, so it is closed rather than
        // left on screen looking editable with nothing tracking it.
        if (wasEditing && state.isEditing) leaveEdit();
        return;
      }

      // Open the form on the note as the server has it NOW, not as the list
      // had it when the page last loaded. A tab can sit open for hours while
      // the TUI, gn-clip or a sync pull changes the note; editing the cached
      // copy would put stale text in the form and name a stale version on
      // save. The lease is already held, so nothing else can change the note
      // between this read and the form opening.
      //
      // The fresh fields are copied ONTO the cached object rather than
      // replacing it, so the list row and state.currentNote keep pointing at
      // one object. A failed read (server briefly unreachable) falls back to
      // the cached copy: the version guard still refuses the save if that
      // copy turns out to be behind.
      try {
        const fresh = await apiRequest(`/notes/${noteId}`, { quiet: true });
        if (fresh && fresh.data) {
          const moved = fresh.data.version !== note.version;
          Object.assign(note, fresh.data);
          if (moved) renderNoteList();
        }
      } catch (err) {
        console.warn('Could not refresh the note before editing; using the cached copy', err);
      }

      // Whatever form was open ends here, while it still shows its own note
      // (see beginEditSession); confirmDiscard above has already asked.
      endEditSession();
      state.currentNote = note;
      state.isEditing = true;
      populateEditForm(note);
      // holdDraft: a draft an earlier session left for this note must not be
      // swept away as "clean" by a tick before offerDraft below has asked.
      beginEditSession(note.guid, note.id, note.is_private, true);
      const session = edit;
      showEditMode();

      // Fetch note's categories from the API and populate multi-category entries.
      // Done after showEditMode so the form is visible while categories load.
      await window.app._loadEditNoteCategories(noteId);

      // The user may have left the form while the categories loaded; what is
      // open now (if anything) is some other session's business.
      if (edit !== session) return;
      rebaselineCategories();

      // Categories arrive after the fold state was applied, so refresh the
      // collapsed summary now that the count is known.
      updateEditMetaSummary();

      // Last, so a restored draft lands on a form that is complete: applying
      // it before the categories arrived would have them added back on top.
      offerDraft(draftChoice);
    }
  }

  window.app.editCurrentNote = function() {
    if (state.currentNote) {
      window.app.editNote(state.currentNote.id);
    }
  };

  window.app.saveNote = async function(event) {
    event.preventDefault();
    // One save at a time. The button is disabled while one is in flight, but
    // Ctrl/Cmd+S and Enter dispatch the form's submit directly, and a quick
    // double press sent two (N-082). The stale-write retry below re-enables
    // the button before calling back in, so it still gets through.
    const inFlight = document.getElementById('btn-save');
    if (inFlight && inFlight.disabled) return false;

    // If the optional Monaco editor is active, flush its content into the
    // hidden textarea so the FormData read below sees the latest body
    if (window.app._syncMonacoToBody) window.app._syncMonacoToBody();

    const form = document.getElementById('edit-form');
    const formData = new FormData(form);

    const bodyContent = formData.get('body') || null;

    // Build note data object
    // When msgpack is enabled, body goes to body_encoded field instead of body.
    //
    // Tags have no field on this form, but they must still be SENT: an update
    // writes every column, so a null here would erase tags the TUI, gn-clip.sh
    // or a Markdown import put on the note. state.editTags carries the note's
    // tags through the edit untouched (plus any the form itself adds, such as
    // the summarizer's "summary"). If they changed elsewhere since the list
    // loaded, the version guard below refuses the save, so a stale tag string
    // can't overwrite newer tags.
    const noteData = {
      guid: formData.get('guid'),
      title: formData.get('title'),
      description: formData.get('description') || null,
      tags: state.editTags || null,
      is_private: document.getElementById('edit-private').checked,
      is_flagged: state.currentNote ? (state.currentNote.is_flagged || false) : false
    };

    // Add body field based on encoding mode
    // If msgpack is enabled and we can encode, use body_encoded; otherwise use plain body
    const useMsgPack = USE_MSGPACK_ENCODING && typeof MessagePack !== 'undefined';
    if (useMsgPack && bodyContent) {
      const encodedBody = encodeMsgPackBody(bodyContent);
      if (encodedBody) {
        noteData.body_encoded = encodedBody;
      } else {
        // Fallback to plain body if encoding fails
        noteData.body = bodyContent;
      }
    } else {
      noteData.body = bodyContent;
    }

    if (!noteData.title.trim()) {
      showToast('Title is required', 'error');
      return false;
    }

    const saveBtn = document.getElementById('btn-save');
    saveBtn.disabled = true;
    saveBtn.textContent = 'Saving...';

    try {
      let response;
      if (state.currentNote && state.currentNote.id) {
        // Name the version this form was opened on, so a save built on a note
        // somebody else has since changed is refused rather than silently
        // overwriting them. Omitted when the note predates the field (an older
        // server), where the server reads a missing version as "do not check"
        // and behaves exactly as it did before.
        if (state.currentNote.version) {
          noteData.expected_version = state.currentNote.version;
        }
        // Update existing note
        response = await apiRequest(`/notes/${state.currentNote.id}`, {
          method: 'PUT',
          body: JSON.stringify(noteData)
        });
      } else {
        // Create new note
        response = await apiRequest('/notes', {
          method: 'POST',
          body: JSON.stringify(noteData)
        });
      }

      if (response && response.data) {
        const savedNoteId = response.data.id;

        // The server has the text now, so the form is no longer the only copy:
        // end the session before anything below can be slow or throw, and so
        // the selectNote at the end leaves the form without asking.
        endEditSession('saved');

        // Multi-category diff-based save — delegated to cats_subcats.js
        try {
          await window.app._saveCategoryAssignments(savedNoteId);
        } catch (catError) {
          // Log but don't fail the note save — category assignment is secondary
          console.error('Failed to handle categories:', catError);
        }

        showToast('Note saved successfully', 'success');
        // The response is the saved note; only the category lists, which a
        // save can extend (a new category typed in), are fetched again.
        upsertNote(response.data);
        await window.app._loadCategories();
        await window.app._loadNoteCategoryMappings();
        renderNoteList();

        // Select the saved note
        state.currentNote = response.data;
        window.app.selectNote(response.data.id);
        showPreviewMode();
      }
    } catch (error) {
      if (error.isConflict) {
        // Say what actually happened, and leave the form exactly as it is: the
        // user's text is the only copy of their edit, and a refused save must
        // never be the reason they lose it. A stale conflict also reloads the
        // list, so the winning version is visible alongside the form.
        showToast(error.message, 'error');
        if (error.conflict && error.conflict.reason === 'stale') {
          // The note changed underneath this form. state.currentNote is kept
          // as it is (loadNotes builds new objects and does not touch it), so
          // the form still names the version it was opened on and a plain
          // retry is refused again - which is right until the user has
          // decided. The decision is offered here, because without it there
          // is no way forward except copying the text out by hand:
          //
          //   OK      save this form over the other change. The form's own
          //           fields win; the two it cannot edit (tags, flag) are
          //           taken from the other change so they are not reverted
          //           by a form that never showed them.
          //   Cancel  keep editing. Nothing is saved, the text stays put, and
          //           the next Save asks again.
          const theirs = error.conflict.current;
          await loadNotes();
          renderNoteList();
          if (theirs && state.currentNote && confirm(
              'This note was changed somewhere else while you were editing it.\n\n' +
              'OK: save your version over that change.\n' +
              'Cancel: keep editing. Your text stays in the form and nothing is saved yet.')) {
            state.currentNote.version = theirs.version;
            state.currentNote.is_flagged = theirs.is_flagged;
            state.editTags = theirs.tags || null;
            saveBtn.disabled = false;
            saveBtn.textContent = 'Save';
            return window.app.saveNote(event);
          }
        }
      } else {
        showToast('Failed to save note', 'error');
      }
    } finally {
      saveBtn.disabled = false;
      saveBtn.textContent = 'Save';
    }

    return false;
  };

  // cancelEdit is the Cancel button and Escape. It answers false when the user
  // chose to keep editing a form with unsaved changes.
  window.app.cancelEdit = function() {
    if (!confirmDiscard()) return false;
    leaveEdit();
    return true;
  };

  // leaveEdit closes the form back to the preview, past the discard question.
  function leaveEdit() {
    state.isEditing = false;
    if (state.currentNote) {
      showPreviewMode();
      renderPreview(state.currentNote);
    } else {
      showPreviewMode();
      // A new note abandoned before its first save leaves nothing to preview;
      // at narrow widths hand the space back to the list.
      setRightPanelOpen(false);
    }
  }

  window.app.deleteCurrentNote = async function() {
    if (!state.currentNote) return;

    if (!confirm('Are you sure you want to delete this note?')) {
      return;
    }

    try {
      await apiRequest(`/notes/${state.currentNote.id}`, {
        method: 'DELETE'
      });

      showToast('Note deleted', 'success');
      const deletedId = state.currentNote.id;
      state.currentNote = null;
      removeNotes([deletedId]);
      clearPreview();
    } catch (error) {
      showToast('Failed to delete note', 'error');
    }
  };

  // ============================================
  // Duplicate Note
  // ============================================

  // COPY_PREFIX marks a duplicate at a glance. It leads the title rather than
  // trailing it so copies group together when the list is sorted or scanned,
  // instead of hiding behind a long title.
  const COPY_PREFIX = 'COPY ';

  // duplicateCurrentNote opens a "what should be copied" dialog instead of
  // duplicating straight away. Categories are the reason it exists: they live
  // in a junction table rather than on the note, so they have to be fetched
  // deliberately — and once fetched they are worth showing, because a copy that
  // silently loses (or silently keeps) a category is the surprising outcome.
  window.app.duplicateCurrentNote = async function() {
    if (!state.currentNote) return;
    const note = state.currentNote;

    // The notes list payload carries no categories, so ask for this note's.
    // A failure here is not fatal: the dialog simply offers no category row.
    let noteCategories = [];
    try {
      const resp = await apiRequest(`/notes/${note.id}/categories`);
      if (resp && Array.isArray(resp.data)) noteCategories = resp.data;
    } catch (error) {
      console.error('Failed to load categories for duplicate:', error);
    }

    showDuplicateDialog(note, noteCategories);
  };

  // categoryDetailLabel renders one note-category link the way the rest of the
  // app writes categories — "Work/backend" — listing every subcategory this
  // note selected so the dialog shows exactly what would carry over.
  function categoryDetailLabel(cat) {
    const subs = cat.selected_subcategories || [];
    if (subs.length === 0) return cat.name;
    return subs.map(sub => `${cat.name}/${sub}`).join(', ');
  }

  // showDuplicateDialog builds the copy options. Only fields the source note
  // actually has get a row: an unchecked-by-default or permanently empty
  // checkbox is noise in a dialog whose whole point is being quick to confirm.
  // Everything shown starts checked — "duplicate" means duplicate, and the
  // user unticks what they don't want.
  function showDuplicateDialog(note, noteCategories) {
    const modalTitle = document.getElementById('modal-title');
    const modalBody = document.getElementById('modal-body');
    const modalFooter = document.getElementById('modal-footer');

    modalTitle.textContent = 'Duplicate Note';

    const option = (id, label, detail) => `
      <label class="dup-option">
        <input type="checkbox" class="dup-checkbox" id="${id}" checked>
        <span class="dup-option-label">${label}</span>
        ${detail ? `<span class="dup-option-detail">${detail}</span>` : ''}
      </label>`;

    const rows = [];
    if (noteCategories.length > 0) {
      rows.push(option('dup-categories', 'Categories &amp; subcategories',
        escapeHtml(noteCategories.map(categoryDetailLabel).join(', '))));
    }
    if (note.body) rows.push(option('dup-body', 'Body'));
    if (note.description) rows.push(option('dup-description', 'Description'));
    if (note.tags) rows.push(option('dup-tags', 'Tags', escapeHtml(note.tags)));
    if (note.is_private) rows.push(option('dup-private', 'Private'));
    if (note.is_flagged) rows.push(option('dup-flagged', 'Follow-up flag'));

    modalBody.innerHTML = `
      <div class="form-group">
        <label class="form-label" for="dup-title">Title</label>
        <input type="text" class="form-input" id="dup-title" placeholder="Note title...">
      </div>
      ${rows.length > 0
        ? `<p class="settings-description">Also copy from the original:</p>
           <div class="dup-options">${rows.join('')}</div>`
        : ''}
    `;

    // The title is assigned as a property, not interpolated into the markup:
    // escapeHtml() escapes element text, not attribute quotes, so a title
    // containing a double quote would otherwise break out of value="…".
    const titleInput = document.getElementById('dup-title');
    titleInput.value = COPY_PREFIX + note.title;

    // Keyboard: the title and the checkboxes form one vertical list.
    //
    //   Title          ↓ → first checkbox
    //   [x] Categories ↑/↓ move between rows (↑ from the first returns to the title)
    //   [x] Body       space toggles (native checkbox behaviour)
    //   [x] Tags       Enter anywhere = Duplicate
    //
    // Enter confirms from any row, not only the title: once the user has
    // arrowed down to untick something, making them go back up to confirm
    // would be the one step the arrows were meant to save. Tab still works
    // as usual; this adds to it rather than replacing it.
    const fields = [titleInput, ...modalBody.querySelectorAll('.dup-checkbox')];
    modalBody.addEventListener('keydown', function(e) {
      const at = fields.indexOf(document.activeElement);
      if (at < 0) return;
      if (e.key === 'Enter') {
        e.preventDefault();
        window.app.confirmModal();
      } else if (e.key === 'ArrowDown' && at < fields.length - 1) {
        e.preventDefault();
        fields[at + 1].focus();
      } else if (e.key === 'ArrowUp' && at > 0) {
        e.preventDefault();
        fields[at - 1].focus();
      }
    });

    modalFooter.style.display = '';
    const confirmBtn = document.getElementById('modal-confirm');
    if (confirmBtn) confirmBtn.textContent = 'Duplicate';
    modalConfirmHandler = () => performDuplicate(note, noteCategories);

    document.getElementById('modal-overlay').classList.add('open');
    titleInput.focus();
    // Caret at the end rather than a full selection: the prefix is the default
    // answer, so the next keystroke should extend the title, not wipe it.
    titleInput.setSelectionRange(titleInput.value.length, titleInput.value.length);
  }

  // performDuplicate creates the copy from whatever the dialog left checked.
  // A missing checkbox reads as "not offered, so not copied", which is what
  // showDuplicateDialog means by omitting a row for an empty field.
  async function performDuplicate(note, noteCategories) {
    const checked = (id) => {
      const el = document.getElementById(id);
      return !!(el && el.checked);
    };

    const titleInput = document.getElementById('dup-title');
    const title = titleInput ? titleInput.value.trim() : '';
    if (!title) {
      showToast('Title is required', 'error');
      return;
    }

    const copyCategories = checked('dup-categories');
    const bodyContent = checked('dup-body') ? note.body : null;

    const noteData = {
      guid: generateGUID(),
      title: title,
      description: checked('dup-description') ? note.description : null,
      tags: checked('dup-tags') ? note.tags : null,
      is_private: checked('dup-private'),
      is_flagged: checked('dup-flagged')
    };

    // Body field selection mirrors saveNote: msgpack when available, plain
    // text otherwise, and plain text again if the encoder declines.
    const useMsgPack = USE_MSGPACK_ENCODING && typeof MessagePack !== 'undefined';
    if (useMsgPack && bodyContent) {
      const encodedBody = encodeMsgPackBody(bodyContent);
      if (encodedBody) {
        noteData.body_encoded = encodedBody;
      } else {
        noteData.body = bodyContent;
      }
    } else {
      noteData.body = bodyContent;
    }

    const confirmBtn = document.getElementById('modal-confirm');
    if (confirmBtn) {
      confirmBtn.disabled = true;
      confirmBtn.textContent = 'Duplicating...';
    }

    try {
      const response = await apiRequest('/notes', {
        method: 'POST',
        body: JSON.stringify(noteData)
      });
      if (!response || !response.data) throw new Error('empty create response');

      const newNoteId = response.data.id;

      if (copyCategories && noteCategories.length > 0) {
        // All links in one PUT, after the note exists. Each entry carries the
        // original's own subcategory selection, so the copy keeps not just the
        // categories but which subcategories were ticked for the original —
        // that pairing is the point of the feature.
        try {
          await apiRequest(`/notes/${newNoteId}/categories`, {
            method: 'PUT',
            // quiet: the warning below says the same thing in context.
            quiet: true,
            body: JSON.stringify({
              categories: noteCategories.map(cat => ({
                category_id: cat.id,
                subcategories: cat.selected_subcategories || []
              }))
            })
          });
        } catch (catError) {
          // Secondary to the note itself: keep the copy, say what it lost.
          // The server validates the whole set before writing, so a failure
          // means the copy has none of the categories rather than some.
          console.error('Failed to copy categories to duplicate:', catError);
          showToast(`Could not copy categories: ${catError.message}`, 'warning');
        }
      }

      // closeModal also restores the shared footer button's label and state.
      window.app.closeModal();
      showToast('Note duplicated', 'success');

      upsertNote(response.data);
      if (copyCategories) await window.app._loadNoteCategoryMappings();
      renderNoteList();
      window.app.selectNote(newNoteId);
    } catch (error) {
      // Leave the dialog open with the user's title intact so they can retry.
      console.error('Duplicate failed:', error);
      showToast('Failed to duplicate note', 'error');
      if (confirmBtn) {
        confirmBtn.disabled = false;
        confirmBtn.textContent = 'Duplicate';
      }
    }
  }

  // ============================================
  // Note Selection and Preview
  // ============================================

  window.app.selectNote = function(noteId) {
    const note = state.notes.find(n => n.id === noteId);
    if (note) {
      // Selecting a note shows it in place of the edit form, so an open form
      // with unsaved changes is asked about first. This covers every caller:
      // list rows and their Preview button, the sync panel's Open, note links.
      if (!confirmDiscard()) return;
      state.currentNote = note;
      state.isEditing = false;

      // Update selected state in UI
      document.querySelectorAll('.note-row').forEach(row => {
        row.classList.remove('selected');
      });
      const selectedRow = document.querySelector(`.note-row[data-id="${noteId}"]`);
      if (selectedRow) {
        selectedRow.classList.add('selected');
      }

      showPreviewMode();
      renderPreview(note);
      setRightPanelOpen(true);
    }
  };

  window.app.previewNote = function(noteId) {
    window.app.selectNote(noteId);
  };

  function renderPreview(note) {
    document.getElementById('preview-title').textContent = note.title;
    document.getElementById('preview-footer').style.display = 'flex';

    const descEl = document.getElementById('preview-description');
    if (note.description && note.description.trim()) {
      descEl.textContent = note.description;
      descEl.style.display = '';
    } else {
      descEl.textContent = '';
      descEl.style.display = 'none';
    }

    // Render meta information (tags removed — categories shown separately)
    const metaHtml = [];
    if (note.is_flagged) {
      metaHtml.push('<span class="preview-meta-item preview-flag-indicator"><span class="flag-icon-red">&#9873;</span> Flagged</span>');
    }
    if (note.is_private) {
      metaHtml.push('<span class="preview-meta-item"><span>🔒</span> Private</span>');
    }
    metaHtml.push(`<span class="preview-meta-item">Modified: ${formatRelativeTime(note.updated_at)}</span>`);
    document.getElementById('preview-meta').innerHTML = metaHtml.join('');

    // Fetch and render category rows for this note.
    // Each row displays a bold category name followed by its selected subcategories.
    window.app._renderPreviewCategories(note.id);

    // Render markdown content (renderNoteBodyHtml falls back to plain text
    // when the rendering libraries are missing).
    const content = note.body || '';
    const html = renderNoteBodyHtml(content);
    document.getElementById('preview-content').innerHTML = html || '<p class="text-muted">No content</p>';

    // Convert note link syntax [[note:UUID|Title]] to clickable links
    // (delegated to note_links.js)
    if (window.app._renderNoteLinks) window.app._renderNoteLinks();

    // Render any mermaid diagrams found in the preview content
    renderMermaidDiagrams();

    // Mark the toolbar search term in the freshly rendered description/body.
    applyListSearchHighlights();

    // If the in-note search bar is open, re-run the query against the new content.
    if (window.app.refreshNoteSearch) window.app.refreshNoteSearch();
  }

  // renderNoteBodyHtml turns a note body into the preview's HTML: markdown
  // through marked, sanitized by DOMPurify (which must allow data: URIs for
  // base64 embedded images).
  //
  // When either library is missing (a script that failed to load) or marked
  // throws, the body is shown as escaped plain text under a one-line notice
  // instead (N-072). Before, the ReferenceError escaped this function, the
  // preview was never written, and the pane silently kept the previous
  // note's content. Never unsanitized HTML: without DOMPurify, marked's
  // output is not used at all.
  // NOTE_SANITIZE_CONFIG is what a note body may contain once rendered
  // (N-077). Narrower than DOMPurify's defaults in two ways:
  //
  //   SANITIZE_NAMED_PROPS  prefixes every id and name with "user-content-".
  //                         The body sits in the app's own document, and an
  //                         element there with id="edit-title" or
  //                         "modal-confirm" could take over a lookup the app
  //                         makes by that id. ('id' used to be added to the
  //                         allowed attributes on purpose; nothing needs it:
  //                         mermaid finds its blocks by class.)
  //   FORBID_TAGS           no form controls. A note is read, not filled in,
  //                         and a form in the preview could pose as part of
  //                         the app. Task-list checkboxes are the exception,
  //                         kept by the hook below, disabled.
  const NOTE_SANITIZE_CONFIG = {
    ADD_ATTR: ['class', 'data-note-guid'],
    ADD_TAGS: ['div', 'a'],
    SANITIZE_NAMED_PROPS: true,
    FORBID_TAGS: ['form', 'button', 'select', 'option', 'optgroup', 'textarea', 'fieldset', 'legend', 'label', 'datalist', 'output'],
  };
  let sanitizeHooksInstalled = false;

  // installSanitizeHooks keeps <input> only as a disabled checkbox, which is
  // what marked emits for a "- [x]" task list item.
  function installSanitizeHooks() {
    if (sanitizeHooksInstalled || typeof DOMPurify === 'undefined') return;
    sanitizeHooksInstalled = true;
    // A link to another site opens in a new tab (N-082): in the same tab it
    // replaced the app, an open edit with it. Note links (data-note-guid,
    // href "#") and in-page anchors are left alone.
    DOMPurify.addHook('afterSanitizeAttributes', (node) => {
      if (node.tagName !== 'A') return;
      const href = node.getAttribute('href') || '';
      if (/^(https?:)?\/\//i.test(href) || /^mailto:/i.test(href)) {
        node.setAttribute('target', '_blank');
        node.setAttribute('rel', 'noopener noreferrer');
      }
    });
    DOMPurify.addHook('uponSanitizeElement', (node, data) => {
      if (data.tagName !== 'input') return;
      if ((node.getAttribute('type') || '').toLowerCase() !== 'checkbox') {
        node.remove();
        return;
      }
      node.setAttribute('disabled', '');
    });
  }

  function renderNoteBodyHtml(content) {
    if (!content) return '';
    if (typeof marked !== 'undefined' && typeof DOMPurify !== 'undefined') {
      installSanitizeHooks();
      try {
        return DOMPurify.sanitize(marked.parse(content), NOTE_SANITIZE_CONFIG);
      } catch (err) {
        console.warn('Markdown rendering failed; showing the note as plain text:', err);
      }
    }
    return '<p class="text-muted render-fallback-notice">Formatting is unavailable; showing the note as written.</p>' +
      '<pre class="render-fallback">' + escapeHtml(content) + '</pre>';
  }

  // ============================================
  // Mermaid Diagram Rendering
  // ============================================

  // Process all mermaid-diagram divs in the preview content.
  // Each div contains escaped mermaid source; mermaid.run() renders them as SVG.
  function renderMermaidDiagrams() {
    if (typeof mermaid === 'undefined') return;

    const container = document.getElementById('preview-content');
    if (!container) return;

    const diagrams = container.querySelectorAll('.mermaid-diagram');
    if (diagrams.length === 0) return;

    // Decode HTML entities back to plain text for mermaid processing
    diagrams.forEach(el => {
      const tmp = document.createElement('textarea');
      tmp.innerHTML = el.innerHTML;
      el.textContent = tmp.value;
    });

    // Use mermaid.run() to render the specific elements
    try {
      mermaid.run({ nodes: diagrams });
    } catch (err) {
      console.warn('Mermaid rendering error:', err);
    }
  }

  function clearPreview() {
    document.getElementById('preview-title').textContent = 'Select a note';
    const descEl = document.getElementById('preview-description');
    descEl.textContent = '';
    descEl.style.display = 'none';
    document.getElementById('preview-meta').innerHTML = '';
    document.getElementById('preview-categories').innerHTML = '';
    document.getElementById('preview-content').innerHTML = '<p class="text-muted">Select a note from the list to preview its content.</p>';
    document.getElementById('preview-footer').style.display = 'none';
    if (window.app.closeNoteSearch) window.app.closeNoteSearch();
    // Nothing to show: at narrow widths give the space back to the list.
    setRightPanelOpen(false);
  }

  // ============================================
  // Note List Rendering
  // ============================================

  function renderNoteList() {
    const container = document.getElementById('note-list');
    const loadingState = document.getElementById('loading-state');
    const emptyState = document.getElementById('empty-state');

    // Get filtered and sorted notes. The count is kept for updateResultCount,
    // which every caller runs straight after this: computing the list twice
    // per keystroke or checkbox tick was half the work (N-073).
    const filteredNotes = getFilteredNotes();
    lastRenderedCount = filteredNotes.length;
    renderedThisTurn = true;
    queueMicrotask(() => { renderedThisTurn = false; });

    // The batch selection is reconciled against the rows about to be drawn, on
    // every render, so the invariant "what is selected is what is visible"
    // holds no matter which path got us here.
    reconcileSelection(filteredNotes);
    updateBatchActions(filteredNotes.length);

    // Hide loading state
    if (loadingState) loadingState.classList.add('hidden');

    // Show empty state if no notes
    if (filteredNotes.length === 0) {
      if (emptyState) emptyState.classList.remove('hidden');
      // Remove any existing note rows
      container.querySelectorAll('.note-row').forEach(row => row.remove());
      return;
    }

    // Hide empty state
    if (emptyState) emptyState.classList.add('hidden');

    // Rows whose content has not changed are reused rather than rebuilt
    // (N-073): a re-render after a checkbox tick or a search keystroke used
    // to rebuild every row. rowSignature covers everything createNoteRow
    // draws; the two bits that change without a re-render (the highlighted
    // row, the ticked checkbox) are set on reuse instead.
    const fragment = document.createDocumentFragment();
    const keep = new Map();
    filteredNotes.forEach(note => {
      const sig = rowSignature(note);
      const cached = rowCache.get(note.id);
      let row;
      if (cached && cached.sig === sig) {
        row = cached.row;
        row.classList.toggle('selected', state.currentNote?.id === note.id);
        const cb = row.querySelector('.note-checkbox');
        if (cb) cb.checked = state.selectedNotes.has(note.id);
      } else {
        row = createNoteRow(note);
      }
      keep.set(note.id, { sig, row });
      fragment.appendChild(row); // moves a reused row; order follows the list
    });
    rowCache = keep;

    // Remove old rows and append new ones
    container.querySelectorAll('.note-row').forEach(row => row.remove());
    container.appendChild(fragment);
  }

  // rowKeydown: Enter or Space on a focused row opens that note.
  function rowKeydown(e) {
    if (e.target !== e.currentTarget) return; // a key on the row's own buttons
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      window.app.selectNote(Number(e.currentTarget.dataset.id));
    }
  }

  // moveRowFocus moves keyboard focus one row along the list (dir 1 or -1)
  // and shows that note, as a click would. From outside the list it lands on
  // the selected row, or the first. Reports whether it moved.
  function moveRowFocus(dir, from) {
    const rows = [...document.querySelectorAll('#note-list .note-row')];
    if (rows.length === 0) return false;
    const current = from && from.closest ? from.closest('.note-row') : null;
    let target;
    if (current && rows.includes(current)) {
      target = rows[rows.indexOf(current) + dir];
    } else {
      target = document.querySelector('#note-list .note-row.selected') || rows[0];
    }
    if (!target) return false;
    target.focus();
    target.scrollIntoView({ block: 'nearest' });
    window.app.selectNote(Number(target.dataset.id));
    return true;
  }

  // Render bookkeeping for the two optimizations above.
  let rowCache = new Map();   // note id → { sig, row } from the last render
  let lastRenderedCount = 0;  // length of the list the last render drew
  let renderedThisTurn = false;

  // rowSignature is everything a row shows, as one string: when it is the
  // same as last render's, the row can be reused as it is.
  function rowSignature(note) {
    const lock = state.noteLocks.get(note.id);
    const cats = state.noteCategoryMap[note.id];
    return [
      note.title, note.is_flagged, note.is_private, note.updated_at,
      formatRelativeTime(note.updated_at),
      lock ? lock.label + '@' + lock.since : '',
      cats ? cats.map(c => c.categoryName).join(',') : '',
      (note.body || '').substring(0, 101),
    ].join('\u0000');
  }

  function createNoteRow(note) {
    const row = document.createElement('div');
    row.className = 'note-row' + (state.currentNote?.id === note.id ? ' selected' : '');
    row.dataset.id = note.id;
    row.onclick = () => window.app.selectNote(note.id);
    // Focusable, so the list can be walked from the keyboard (N-082).
    row.tabIndex = 0;
    row.setAttribute('role', 'button');
    row.setAttribute('aria-label', note.title || 'Untitled note');
    row.addEventListener('keydown', rowKeydown);

    const checkbox = document.createElement('input');
    checkbox.type = 'checkbox';
    checkbox.className = 'note-checkbox';
    checkbox.checked = state.selectedNotes.has(note.id);
    checkbox.onclick = (e) => {
      e.stopPropagation();
      window.app.toggleNoteSelection(note.id);
    };

    const content = document.createElement('div');
    content.className = 'note-content';

    // Title row — compact: title, categories, timestamp, and actions all on one line
    const titleRow = document.createElement('div');
    titleRow.className = 'note-title-row';
    // Flag icon — always present, toggles on click
    const flagIcon = document.createElement('span');
    flagIcon.className = 'note-flag-icon' + (note.is_flagged ? ' flagged' : '');
    flagIcon.title = note.is_flagged ? 'Remove flag' : 'Flag for follow-up';
    flagIcon.innerHTML = '&#9873;'; // Unicode flag character U+2691
    flagIcon.onclick = (e) => {
      e.stopPropagation();
      window.app.toggleNoteFlag(note.id);
    };
    titleRow.appendChild(flagIcon);

    if (note.is_private) {
      const privacyIcon = document.createElement('span');
      privacyIcon.className = 'note-privacy-icon';
      privacyIcon.title = 'Private note';
      privacyIcon.textContent = '🔒';
      titleRow.appendChild(privacyIcon);
    }
    // A pencil, not a padlock: 🔒 already means "private" on this row. Same
    // glyph and reasoning as the TUI's browse badge (tui/browse.go).
    const heldBy = state.noteLocks.get(note.id);
    if (heldBy) {
      const lockIcon = document.createElement('span');
      lockIcon.className = 'note-lock-badge';
      lockIcon.textContent = '✎';
      lockIcon.title = `Being edited in ${heldBy.label}` +
        (heldBy.since ? ` (opened ${formatRelativeTime(heldBy.since).toLowerCase()})` : '');
      titleRow.appendChild(lockIcon);
    }
    const title = document.createElement('span');
    title.className = 'note-title';
    title.textContent = note.title;
    titleRow.appendChild(title);

    // Inline categories — shown right after title
    const noteCats = state.noteCategoryMap[note.id];
    if (noteCats && noteCats.length > 0) {
      const catsSpan = document.createElement('span');
      catsSpan.className = 'note-categories-inline';
      catsSpan.textContent = noteCats.map(c => c.categoryName).join(', ');
      titleRow.appendChild(catsSpan);
    }

    // Right-side group: timestamp + action buttons
    const titleRight = document.createElement('div');
    titleRight.className = 'note-title-right';

    const timestamp = document.createElement('span');
    timestamp.className = 'note-timestamp';
    timestamp.textContent = formatRelativeTime(note.updated_at);

    const actions = document.createElement('div');
    actions.className = 'note-actions';

    const viewBtn = document.createElement('button');
    viewBtn.className = 'note-action-btn';
    viewBtn.title = 'Preview';
    viewBtn.textContent = '👁';
    viewBtn.onclick = (e) => {
      e.stopPropagation();
      window.app.previewNote(note.id);
    };

    const editBtn = document.createElement('button');
    editBtn.className = 'note-action-btn';
    editBtn.title = 'Edit';
    editBtn.textContent = 'Edit';
    editBtn.onclick = (e) => {
      e.stopPropagation();
      window.app.editNote(note.id);
    };

    actions.appendChild(viewBtn);
    actions.appendChild(editBtn);
    titleRight.appendChild(timestamp);
    titleRight.appendChild(actions);
    titleRow.appendChild(titleRight);

    // Preview
    const preview = document.createElement('div');
    preview.className = 'note-preview';
    preview.textContent = (note.body || '').substring(0, 100) + ((note.body?.length || 0) > 100 ? '...' : '');

    content.appendChild(titleRow);
    content.appendChild(preview);

    row.appendChild(checkbox);
    row.appendChild(content);

    return row;
  }

  // ============================================
  // Filtering and Search
  // ============================================

  function getFilteredNotes() {
    // An active advanced query has already selected AND ordered the notes on
    // the server, over the full library including rows this page never loaded
    // (soft-deleted ones, when the query asked for them). So it replaces the
    // client-side pipeline rather than composing with it — see state.advanced.
    // The toolbar's sort still applies unless the query named its own
    // ORDER BY, in which case re-sorting would override an explicit
    // instruction.
    if (state.advanced.active && state.advanced.notes) {
      const queried = [...state.advanced.notes];
      return state.advanced.ordered ? queried : applyNoteSort(queried);
    }

    let notes = [...state.notes];

    // Apply search filter — supports text match, numeric ID match, and regex.
    // If the search term is purely numeric, also match against note.id
    // so users can jump directly to a note by its database ID.
    if (state.filters.search) {
      const searchTerm = state.filters.search.trim();
      const isNumericSearch = /^\d+$/.test(searchTerm);

      if (state.filters.regex) {
        // Regex mode: compile the search term as a case-insensitive regex
        let re;
        try {
          re = new RegExp(searchTerm, 'i');
        } catch (e) {
          // Invalid regex — skip filtering until the pattern is valid
          re = null;
        }
        if (re) {
          notes = notes.filter(note => {
            if (isNumericSearch && note.id === parseInt(searchTerm, 10)) {
              return true;
            }
            const t = noteSearchText(note);
            return re.test(note.title) || re.test(t.body) ||
              (note.description && re.test(note.description));
          });
        }
      } else {
        // Substring mode (default): case-insensitive .includes() against the
        // cached lowercase text (noteSearchText).
        const searchLower = searchTerm.toLowerCase();
        notes = notes.filter(note => {
          if (isNumericSearch && note.id === parseInt(searchTerm, 10)) {
            return true;
          }
          return noteSearchText(note).lower.includes(searchLower);
        });
      }
    }

    // Apply category filter from search bar dropdown.
    // Uses the pre-loaded noteCategoryMap for instant lookups.
    if (state.filters.categoryId) {
      const catId = state.filters.categoryId;
      notes = notes.filter(note => {
        const mappings = state.noteCategoryMap[note.id];
        if (!mappings) return false;
        return mappings.some(m => m.categoryId === catId);
      });

      // Apply subcategory filter. 'all' (AND, the default): the note must have
      // every selected subcat. 'any' (OR): at least one. Same two rules as
      // models.GetNotesByCategorySubcategoryMatch on the server.
      if (state.filters.subcategories.length > 0) {
        const wantAny = state.filters.subcatMode === 'any';
        notes = notes.filter(note => {
          const mappings = state.noteCategoryMap[note.id];
          if (!mappings) return false;
          // Find the mapping for the selected category
          const catMapping = mappings.find(m => m.categoryId === catId);
          if (!catMapping) return false;
          const has = sub => catMapping.subcategories.includes(sub);
          return wantAny
            ? state.filters.subcategories.some(has)
            : state.filters.subcategories.every(has);
        });
      }
    }

    // Apply flagged filter
    if (state.filters.flagged) {
      notes = notes.filter(note => note.is_flagged);
    }

    // Unsynced: notes the server says the hub has not received yet. Until the
    // set has loaded nothing is hidden, rather than briefly showing an empty
    // list that is not true.
    if (state.filters.unsynced && state.unsyncedGuids) {
      notes = notes.filter(note => state.unsyncedGuids.has(note.guid));
    }

    // Apply privacy filter
    if (state.filters.privacy !== 'all') {
      notes = notes.filter(note =>
        state.filters.privacy === 'private' ? note.is_private : !note.is_private
      );
    }

    // Apply date filter
    if (state.filters.date !== 'all') {
      const now = new Date();
      let cutoff;
      switch (state.filters.date) {
        case 'today':
          cutoff = new Date(now.getFullYear(), now.getMonth(), now.getDate());
          break;
        case 'week':
          cutoff = new Date(now.getTime() - 7 * 24 * 60 * 60 * 1000);
          break;
        case 'month':
          cutoff = new Date(now.getTime() - 30 * 24 * 60 * 60 * 1000);
          break;
      }
      if (cutoff) {
        notes = notes.filter(note => new Date(note.updated_at) >= cutoff);
      }
    }

    return applyNoteSort(notes);
  }

  // noteSearchText is what search matches a note against, computed once per
  // version of the note instead of on every pass (N-073): the title,
  // description and body joined and lowercased, with embedded images
  // (data: URIs, often hundreds of KB of base64) taken out of the body. The
  // search used to lowercase every body on every keystroke, images included,
  // which was most of the cost and also matched short terms inside the
  // base64. Fields are joined with newlines, which a search term (one line
  // of input) cannot contain, so a match never spans two fields.
  const searchTextCache = new WeakMap(); // note object → { key, body, lower }
  const DATA_URI_RE = /data:[a-z]+\/[a-z0-9.+-]+;base64,[a-z0-9+\/=]+/gi;

  function noteSearchText(note) {
    const key = note.updated_at + '|' + note.version;
    let cached = searchTextCache.get(note);
    if (!cached || cached.key !== key) {
      const body = (note.body || '').replace(DATA_URI_RE, ' ');
      cached = {
        key,
        body,
        lower: [note.title || '', note.description || '', body].join('\n').toLowerCase()
      };
      searchTextCache.set(note, cached);
    }
    return cached;
  }

  // applyNoteSort orders a note array by the toolbar's sort control. Split out
  // of getFilteredNotes so the advanced-query path can reuse it rather than
  // carry a second copy that would drift.
  function applyNoteSort(notes) {
    notes.sort((a, b) => {
      let valueA, valueB;
      switch (state.sort.field) {
        case 'title':
          valueA = a.title.toLowerCase();
          valueB = b.title.toLowerCase();
          break;
        case 'created_at':
          valueA = new Date(a.created_at).getTime();
          valueB = new Date(b.created_at).getTime();
          break;
        case 'updated_at':
        default:
          valueA = new Date(a.updated_at).getTime();
          valueB = new Date(b.updated_at).getTime();
          break;
      }

      if (state.sort.order === 'asc') {
        return valueA > valueB ? 1 : -1;
      } else {
        return valueA < valueB ? 1 : -1;
      }
    });

    return notes;
  }

  let searchDebounceTimer;
  window.app.handleSearch = function(value) {
    clearTimeout(searchDebounceTimer);
    searchDebounceTimer = setTimeout(() => {
      state.filters.search = value;
      renderNoteList();
      updateResultCount();
      updateActiveFilters();
    }, 300);
  };

  // syncRegexControls — makes the regex button and the search input's
  // placeholder reflect state.filters.regex. The two are one piece of UI
  // state, so every path that changes the flag (toggle, Clear, Reset) calls
  // this rather than touching them separately; when only the button was reset,
  // the input kept advertising regex mode after it was off.
  function syncRegexControls() {
    const btn = document.getElementById('regex-toggle');
    if (btn) {
      btn.classList.toggle('active', state.filters.regex);
    }
    const input = document.getElementById('search-input');
    if (input) {
      // The text-mode string must match the server-rendered default in
      // web/pages/landing/toolbar.go.
      input.placeholder = state.filters.regex
        ? 'Search by regex pattern...'
        : 'Search by text or ID...';
    }
  }

  window.app.toggleRegex = function() {
    state.filters.regex = !state.filters.regex;
    syncRegexControls();
    // Re-apply the current search with updated mode
    renderNoteList();
    updateResultCount();
    updateActiveFilters();
  };

  // clearSearch — empties only the text query (the toolbar's inline "×").
  // Regex, category and filter-bar state are untouched; clearSearchBar is the
  // reset-everything path.
  window.app.clearSearch = function() {
    // Cancel any keystroke still waiting out handleSearch's 300ms debounce,
    // otherwise typing then clicking × quickly lets that timer fire afterwards
    // and put the old text back into state.filters.search.
    clearTimeout(searchDebounceTimer);
    const input = document.getElementById('search-input');
    input.value = '';
    state.filters.search = '';
    renderNoteList();
    updateResultCount();
    updateActiveFilters();
    // Return focus so the user can type the next query straight away.
    input.focus();
  };

  // clearSearchBar — resets all search bar state: text input, regex, category dropdown, subcats
  window.app.clearSearchBar = function() {
    // The advanced query goes too. It replaces this whole pipeline when it is
    // active (see getFilteredNotes), so a Clear that left it running would
    // appear to do nothing at all.
    if (window.app.clearAdvancedQuery) window.app.clearAdvancedQuery();

    // Reset text search
    document.getElementById('search-input').value = '';
    state.filters.search = '';

    // Reset regex toggle
    state.filters.regex = false;
    syncRegexControls();

    // Reset category dropdown
    const select = document.getElementById('search-category-select');
    if (select) select.value = '';
    state.filters.categoryId = null;
    state.filters.categoryName = '';
    state.filters.subcategories = [];
    state.filters.subcatMode = 'all';

    // Clear subcategory chips
    window.app._renderSubcategoryChips([]);

    renderNoteList();
    updateResultCount();
    updateActiveFilters();
  };

  window.app.setPrivacyFilter = function(value) {
    state.filters.privacy = value;
    renderNoteList();
    updateResultCount();
    updateActiveFilters();
  };

  window.app.setDateFilter = function(value) {
    state.filters.date = value;
    renderNoteList();
    updateResultCount();
    updateActiveFilters();
  };

  window.app.toggleUnsyncedFilter = function(checked) {
    state.filters.unsynced = checked;
    if (checked) {
      loadUnsyncedGuids();
    } else {
      state.unsyncedGuids = null;
    }
    renderNoteList();
    updateResultCount();
    updateActiveFilters();
  };

  window.app.toggleFlaggedFilter = function(checked) {
    state.filters.flagged = checked;
    renderNoteList();
    updateResultCount();
    updateActiveFilters();
  };

  window.app.toggleNoteFlag = async function(noteId) {
    try {
      const response = await apiRequest(`/notes/${noteId}/flag`, { method: 'PUT' });
      if (response && response.data) {
        // Update in state.notes
        const idx = state.notes.findIndex(n => n.id === noteId);
        // A flag toggle bumps the note's version on the server. The cached
        // copies take the new version along with the flag; otherwise the next
        // save from this tab would name the pre-toggle version and be refused
        // as stale against this tab's own click.
        if (idx !== -1) {
          state.notes[idx].is_flagged = response.data.is_flagged;
          state.notes[idx].version = response.data.version;
        }
        // Update currentNote if it's the same
        if (state.currentNote && state.currentNote.id === noteId) {
          state.currentNote.is_flagged = response.data.is_flagged;
          state.currentNote.version = response.data.version;
          renderPreview(state.currentNote);
        }
        // An advanced query's rows are their own copies: patch the flag in
        // at once, then notesChanged re-runs the query, since the flag may
        // be what it selects on.
        const queried = state.advanced.notes && state.advanced.notes.find(n => n.id === noteId);
        if (queried) {
          queried.is_flagged = response.data.is_flagged;
          queried.version = response.data.version;
        }
        renderNoteList();
        notesChanged();
      }
    } catch (error) {
      showToast('Failed to toggle flag', 'error');
    }
  };

  window.app.clearAllFilters = function() {
    // "Clear All Filters" must mean all of them, including the query bar.
    if (window.app.clearAdvancedQuery) window.app.clearAdvancedQuery();

    state.filters = {
      search: '',
      regex: false,
      categoryId: null,
      categoryName: '',
      subcategories: [],
      subcatMode: 'all',
      privacy: 'all',
      date: 'all',
      unsynced: false,
      flagged: false
    };

    // Reset search bar UI
    document.getElementById('search-input').value = '';
    syncRegexControls();
    const select = document.getElementById('search-category-select');
    if (select) select.value = '';
    window.app._renderSubcategoryChips([]);

    // Reset the filter bar UI (privacy/date are <select>s since the sidebar
    // became a row above the list; 'all' is the first option of each).
    const privacyEl = document.getElementById('filter-privacy');
    if (privacyEl) privacyEl.value = 'all';
    const dateEl = document.getElementById('filter-date');
    if (dateEl) dateEl.value = 'all';
    const unsyncedEl = document.getElementById('filter-unsynced');
    if (unsyncedEl) unsyncedEl.checked = false;
    const flaggedEl = document.getElementById('filter-flagged');
    if (flaggedEl) flaggedEl.checked = false;

    renderNoteList();
    updateResultCount();
    updateActiveFilters();
  };

  // ============================================
  // Sorting
  // ============================================

  // setSort — selects a sort field from the dropdown, resets direction to desc
  window.app.setSort = function(field) {
    state.sort.field = field;
    state.sort.order = 'desc';

    const labels = { updated_at: 'Modified', created_at: 'Created', title: 'Title' };
    document.getElementById('sort-label').textContent = labels[field] || field;

    updateSortDirIcon();
    window.app.toggleSortMenu();
    renderNoteList();
    updateActiveFilters();
  };

  // cycleSortDir — cycles through desc → asc → off (default updated_at desc)
  // "off" resets to the default sort (Modified descending)
  window.app.cycleSortDir = function() {
    if (state.sort.order === 'desc') {
      state.sort.order = 'asc';
    } else if (state.sort.order === 'asc') {
      // Reset to default sort
      state.sort.field = 'updated_at';
      state.sort.order = 'desc';
      document.getElementById('sort-label').textContent = 'Modified';
    }
    updateSortDirIcon();
    renderNoteList();
    updateActiveFilters();
  };

  // updateSortDirIcon — syncs the arrow icon with current sort direction
  function updateSortDirIcon() {
    var icon = document.getElementById('sort-dir-icon');
    if (!icon) return;
    icon.textContent = state.sort.order === 'desc' ? '\u25BC' : '\u25B2';
  }

  window.app.toggleSortMenu = function() {
    const menu = document.getElementById('sort-menu');
    menu.classList.toggle('open');
  };

  // ============================================
  // Batch Operations
  // ============================================

  window.app.toggleNoteSelection = function(noteId) {
    if (state.selectedNotes.has(noteId)) {
      state.selectedNotes.delete(noteId);
    } else {
      state.selectedNotes.add(noteId);
    }
    updateBatchActions();
    renderNoteList();
  };

  window.app.toggleSelectAll = function(checked) {
    if (checked) {
      getFilteredNotes().forEach(note => state.selectedNotes.add(note.id));
    } else {
      state.selectedNotes.clear();
    }
    updateBatchActions();
    renderNoteList();
  };

  // reconcileSelection drops any batch-selected note the list is not showing.
  //
  // The selection is a set of note ids kept across re-renders, which is what
  // makes ticking several boxes possible at all. Kept across a change of *view*,
  // though, it turns into a trap: select twenty notes, then search or switch
  // category, and the batch bar still reads "20 selected" above three rows — so
  // "Delete 20 notes?" quietly removes seventeen notes that are nowhere on
  // screen. Same trap in the other direction after a reload: an id deleted from
  // another session (a TUI, a sync pull) stays in the set as a phantom that
  // every later batch re-attempts and fails on.
  //
  // Reconciling here, at the single choke point every filter/sort/search/reload
  // path funnels through, covers those paths by construction — including ones
  // added later, which is the reason it lives here rather than as a clear()
  // sprinkled over a dozen filter mutation sites.
  //
  // The resulting rule: a note that falls out of the filter is deselected, and
  // re-widening the filter does not bring the tick back. That is the honest
  // reading of "Delete N notes" — N is what you can see.
  function reconcileSelection(visibleNotes) {
    if (state.selectedNotes.size === 0) return;
    const visible = new Set(visibleNotes.map(note => note.id));
    for (const id of state.selectedNotes) {
      // Deleting the entry the loop is standing on is defined behaviour for a
      // Set iterator: it simply is not revisited.
      if (!visible.has(id)) state.selectedNotes.delete(id);
    }
  }

  // updateBatchActions shows/hides the batch bar and syncs the header tick.
  //
  // visibleCount is how many rows the list is currently showing. Callers that
  // already filtered pass it in; the rest omit it and pay for one more filter
  // pass, which is cheap next to the full re-render that follows.
  function updateBatchActions(visibleCount) {
    const batchBar = document.getElementById('batch-actions');
    const count = state.selectedNotes.size;

    batchBar.classList.toggle('visible', count > 0);
    // Written even when the bar is hidden, so an emptied selection can never
    // flash a stale "20 selected" the moment the bar comes back.
    document.getElementById('batch-count').textContent = `${count} selected`;

    // The header checkbox has to follow the selection, not lead it. Left
    // ticked after reconcileSelection has dropped notes, the user's next click
    // on it registers as "deselect all" when they meant "select all".
    const selectAll = document.getElementById('select-all');
    if (!selectAll) return;
    const visible = visibleCount === undefined ? getFilteredNotes().length : visibleCount;
    selectAll.checked = visible > 0 && count >= visible;
    // Indeterminate is the partial-selection state a plain checkbox cannot
    // otherwise express — and the state a batch bar is usually in.
    selectAll.indeterminate = count > 0 && count < visible;
  }

  // deleteSelected removes every checked note, one request at a time.
  //
  // Serial rather than parallel on purpose: each delete is gated by the
  // note-lock registry and recorded as a sync change against a single-process
  // store, so firing fifty concurrent DELETEs buys no throughput and scrambles
  // the order failures come back in.
  //
  // The part that matters is what happens to the notes that DON'T delete. A
  // note another session holds open (a GoNotes TUI in a cats pane, say) answers
  // 409 and stays exactly where it was. Reporting a flat "Notes deleted" made a
  // batch that deleted nothing look identical to one that deleted everything —
  // which is precisely what "delete isn't working" looks like from the outside.
  // So survivors stay in the selection (their checkboxes come back ticked after
  // the reload, ready to retry once the other session lets go) and the toast
  // says how many were left behind and why.
  window.app.deleteSelected = async function() {
    const total = state.selectedNotes.size;
    if (total === 0) return;
    if (!confirm(`Delete ${total} notes?`)) return;

    // Iterate a snapshot: the live set is edited as each delete lands, so that
    // a mid-batch failure leaves exactly the survivors selected.
    const targets = [...state.selectedNotes];
    const failures = [];
    const deleted = [];

    for (const noteId of targets) {
      try {
        // quiet: the summary toast below reports failures once, not per note.
        await apiRequest(`/notes/${noteId}`, { method: 'DELETE', quiet: true });
        deleted.push(noteId);
        state.selectedNotes.delete(noteId);
        // The preview pane may be showing a note that no longer exists.
        if (state.currentNote && state.currentNote.id === noteId) {
          state.currentNote = null;
          clearPreview();
        }
      } catch (error) {
        // Keep the server's own wording ("note is locked by pane w1:p3 since
        // 2m ago") so the summary can repeat the first one instead of the
        // useless "some failed".
        console.error('Failed to delete note:', noteId, error);
        failures.push({ noteId: noteId, message: error.message });
      }
    }

    updateBatchActions();
    removeNotes(deleted);

    if (failures.length === 0) {
      showToast(total === 1 ? 'Note deleted' : `${total} notes deleted`, 'success');
    } else if (failures.length === total) {
      showToast(`Nothing deleted — ${failures[0].message}`, 'error');
    } else {
      showToast(
        `Deleted ${total - failures.length} of ${total}; ${failures.length} still selected — ${failures[0].message}`,
        'error');
    }
  };

  // batchSummary builds the closing toast for a batch action that leaves the
  // selection in place (add category, privacy). One toast per batch, never one
  // per note, and it repeats the first failure's server wording ("note is
  // locked by pane w1:p3…") because that tells the user what to do next.
  function batchSummary(verbPast, total, failures) {
    if (failures.length === 0) {
      showToast(total === 1 ? `1 note ${verbPast}` : `${total} notes ${verbPast}`, 'success');
    } else if (failures.length === total) {
      showToast(`No notes ${verbPast} — ${failures[0].message}`, 'error');
    } else {
      showToast(`${total - failures.length} of ${total} notes ${verbPast}; ` +
        `${failures.length} failed — ${failures[0].message}`, 'error');
    }
  }

  // addCategorySelected files every checked note under one or more categories.
  //
  // "Add", not "set": a note's existing categories are kept. Replacing them
  // across a batch would silently strip categories from notes the user cannot
  // see side by side, which is the wrong default for a bulk action. Taking a
  // category off many notes is its own, explicitly named action
  // (removeCategorySelected).
  //
  // The input takes the same comma-separated names as the note form's
  // category field, and a name no category has yet is created, as it is there.
  window.app.addCategorySelected = function() {
    openBatchCategoryDialog('add');
  };

  // removeCategorySelected takes one or more categories off every checked
  // note. Only existing categories can be named; notes that don't carry a
  // named category are left alone and still count as done.
  window.app.removeCategorySelected = function() {
    openBatchCategoryDialog('remove');
  };

  // openBatchCategoryDialog is the shared dialog behind Add Category and
  // Remove Category: one comma-separated input, suggesting names from the
  // note form's datalist.
  //
  // The datalist is the note form's (category-datalist), already kept in step
  // with state.categories. Its options are rebuilt per keystroke so the name
  // after a comma is suggested too (see refreshCategorySuggestions); the
  // dialog asks for plain names, since the batch actions don't set
  // subcategories. The note form rebuilds the list for its own input on its
  // next keystroke.
  function openBatchCategoryDialog(mode) {
    const count = state.selectedNotes.size;
    if (count === 0) return;
    const adding = mode === 'add';
    const noun = count === 1 ? 'note' : 'notes';

    document.getElementById('modal-title').textContent = adding
      ? `Add category to ${count} ${noun}`
      : `Remove category from ${count} ${noun}`;
    document.getElementById('modal-body').innerHTML = `
      <div class="form-group">
        <label class="form-label" for="batch-category">Category</label>
        <input type="text" class="form-input" id="batch-category"
               list="category-datalist" autocomplete="off"
               autocapitalize="off" autocorrect="off"
               placeholder="Category name (comma-separate several)...">
      </div>
      <p class="settings-description">${adding
        ? 'Existing categories on these notes are kept.'
        : 'Other categories on these notes are kept.'}</p>
    `;

    const input = document.getElementById('batch-category');
    input.addEventListener('keydown', function(e) {
      if (e.key === 'Enter') {
        e.preventDefault();
        window.app.confirmModal();
      }
    });
    input.addEventListener('input', function() {
      if (window.app._refreshCategorySuggestions) window.app._refreshCategorySuggestions(this, false);
    });
    if (window.app._refreshCategorySuggestions) window.app._refreshCategorySuggestions(input, false);

    document.getElementById('modal-footer').style.display = '';
    const confirmBtn = document.getElementById('modal-confirm');
    if (confirmBtn) confirmBtn.textContent = adding ? 'Add' : 'Remove';
    modalConfirmHandler = adding ? performAddCategorySelected : performRemoveCategorySelected;

    document.getElementById('modal-overlay').classList.add('open');
    input.focus();
  }

  // readBatchCategoryNames returns the distinct names typed in the batch
  // dialog, or null (after a warning toast) when the input can't be used.
  //
  // "Work/backend" is refused rather than half-applied. In the note form that
  // text means "Work, with backend ticked", but a batch action has no per-note
  // subcategory selection to merge into, so quietly dropping the "/backend"
  // would file notes somewhere other than what was typed. An existing category
  // whose name really contains "/" is still accepted (parseCategorySpec's
  // exact-match rule).
  function readBatchCategoryNames() {
    const input = document.getElementById('batch-category');
    const segments = (input ? input.value : '').split(',').map(n => n.trim()).filter(Boolean);
    if (segments.length === 0) {
      showToast('Enter a category name', 'warning');
      return null;
    }
    const parse = window.app._parseCategorySpec;
    const withSubcats = parse ? segments.filter(seg => parse(seg).subs.length > 0) : [];
    if (withSubcats.length > 0) {
      showToast(`Subcategories can't be set from the batch bar ("${withSubcats[0]}"). ` +
        'Use the category name alone.', 'warning');
      return null;
    }
    return [...new Set(segments)];
  }

  function resetBatchConfirm(label) {
    const confirmBtn = document.getElementById('modal-confirm');
    if (confirmBtn) {
      confirmBtn.disabled = false;
      confirmBtn.textContent = label;
    }
  }

  function busyBatchConfirm(label) {
    const confirmBtn = document.getElementById('modal-confirm');
    if (confirmBtn) {
      confirmBtn.disabled = true;
      confirmBtn.textContent = label;
    }
  }

  // refreshAfterBatchCategoryChange reloads what a batch category action
  // touched. The selection is kept: filing notes doesn't remove them from
  // view, and the next batch action often goes to the same notes.
  async function refreshAfterBatchCategoryChange() {
    await window.app._loadCategories();
    await window.app._loadNoteCategoryMappings();
    // The open note's category row would otherwise be stale until reselected.
    // Not while editing: selectNote leaves edit mode and would drop the form.
    if (state.currentNote && !state.isEditing && state.selectedNotes.has(state.currentNote.id)) {
      window.app.selectNote(state.currentNote.id);
    }
    renderNoteList();
  }

  // performAddCategorySelected resolves the typed names to category ids
  // (creating unknown ones), then attaches each to each selected note.
  //
  // One POST per (note, category), serial, for the same reasons as
  // deleteSelected: every write goes through one store and one sync log, so
  // parallel requests gain nothing and scramble the failure order. A note
  // that already has the category answers 409 "already added", which counts
  // as success because the note ends up filed where the user asked.
  async function performAddCategorySelected() {
    const names = readBatchCategoryNames();
    if (!names) return;

    busyBatchConfirm('Adding...');

    // Resolve names → ids. Matching is case-insensitive, as in the note form's
    // addCategoryEntry, so "work" files under an existing "Work" instead of
    // creating a near-duplicate.
    const categoryIds = [];
    // The names as stored, for the summary toast: "work" typed against an
    // existing "Work" is reported as "Work".
    const resolvedNames = [];
    try {
      for (const name of names) {
        const lower = name.toLowerCase();
        const existing = state.categories.find(c => c.name.toLowerCase() === lower);
        if (existing) {
          categoryIds.push(existing.id);
          resolvedNames.push(existing.name);
          continue;
        }
        const resp = await apiRequest('/categories', {
          method: 'POST',
          body: JSON.stringify({ name: name, subcategories: [] })
        });
        if (resp && resp.data) {
          categoryIds.push(resp.data.id);
          resolvedNames.push(resp.data.name || name);
        }
      }
    } catch (error) {
      // apiRequest already toasted the reason. Leave the dialog open so the
      // name can be corrected.
      console.error('Failed to resolve batch categories:', error);
      resetBatchConfirm('Add');
      return;
    }

    window.app.closeModal();

    const targets = [...state.selectedNotes];
    const failures = [];
    for (const noteId of targets) {
      for (const categoryId of categoryIds) {
        try {
          await apiRequest(`/notes/${noteId}/categories/${categoryId}`, {
            method: 'POST',
            quiet: true,
            body: JSON.stringify({})
          });
        } catch (error) {
          if (error.isConflict && /already added/i.test(error.message)) continue;
          console.error('Failed to add category to note:', noteId, categoryId, error);
          failures.push({ noteId: noteId, message: error.message });
          // One failure per note is enough for the summary. The remaining
          // categories would probably fail the same way (the note is gone, or
          // the category is), so they are skipped.
          break;
        }
      }
    }

    await refreshAfterBatchCategoryChange();
    batchSummary(`filed under ${resolvedNames.join(', ')}`, targets.length, failures);
  }

  // performRemoveCategorySelected takes the named categories off every
  // selected note.
  //
  // Unlike Add, an unknown name is an error, not a create: there is nothing
  // to remove, and a typo ("Wrok") should say so rather than report success
  // on notes it never touched. The dialog stays open to correct it.
  //
  // Requests go only to (note, category) pairs the loaded mappings say exist,
  // so a batch over notes that mostly lack the category costs nothing extra.
  // If the mappings are stale and the link is already gone, the server's 404
  // "relationship not found" counts as success: the note ends up without the
  // category, which is what was asked. Serial, one DELETE per pair, for the
  // same reasons as the add path.
  async function performRemoveCategorySelected() {
    const names = readBatchCategoryNames();
    if (!names) return;

    const resolved = [];
    const unknown = [];
    for (const name of names) {
      const lower = name.toLowerCase();
      const existing = state.categories.find(c => c.name.toLowerCase() === lower);
      if (existing) resolved.push(existing);
      else unknown.push(name);
    }
    if (unknown.length > 0) {
      showToast(`No category named ${unknown.map(n => `"${n}"`).join(', ')}`, 'warning');
      return;
    }

    busyBatchConfirm('Removing...');
    window.app.closeModal();

    const targets = [...state.selectedNotes];
    const failures = [];
    for (const noteId of targets) {
      const linked = new Set((state.noteCategoryMap[noteId] || []).map(m => m.categoryId));
      for (const category of resolved) {
        if (!linked.has(category.id)) continue;
        try {
          await apiRequest(`/notes/${noteId}/categories/${category.id}`, {
            method: 'DELETE',
            quiet: true
          });
        } catch (error) {
          if (error.status === 404 && /relationship not found/i.test(error.message)) continue;
          console.error('Failed to remove category from note:', noteId, category.id, error);
          failures.push({ noteId: noteId, message: error.message });
          break;
        }
      }
    }

    await refreshAfterBatchCategoryChange();
    batchSummary(`taken out of ${resolved.map(c => c.name).join(', ')}`, targets.length, failures);
  }

  // togglePrivacySelected moves every checked note to the same privacy.
  //
  // For a mixed selection, "toggle" means: if any selected note is public,
  // make them all private; if all are already private, make them all public.
  // Flipping each note independently would turn a mixed selection into a
  // different mixed selection, which nobody asks for. Private wins the tie
  // because it is the safer direction to err in, and the confirm names the
  // direction before anything moves.
  //
  // Each note is one PUT /notes/:id/privacy naming the target value, not a
  // toggle, so a retried request cannot flip a note back. The server keeps
  // every other field as stored.
  window.app.togglePrivacySelected = async function() {
    const targets = [...state.selectedNotes];
    if (targets.length === 0) return;

    const byId = new Map(state.notes.map(n => [n.id, n]));
    const anyPublic = targets.some(id => {
      const note = byId.get(id);
      return note && !note.is_private;
    });
    const makePrivate = anyPublic;
    const word = makePrivate ? 'private' : 'public';
    const noun = targets.length === 1 ? 'note' : 'notes';
    if (!confirm(`Make ${targets.length} ${noun} ${word}?`)) return;

    const failures = [];
    const moved = [];
    for (const noteId of targets) {
      const note = byId.get(noteId);
      // Already where it needs to be: skip the request. The server would
      // no-op anyway, but a large batch shouldn't pay a round trip per note.
      if (note && note.is_private === makePrivate) continue;
      try {
        const resp = await apiRequest(`/notes/${noteId}/privacy`, {
          method: 'PUT',
          quiet: true,
          body: JSON.stringify({ is_private: makePrivate })
        });
        // Each answer is the moved note; patched in once the batch is done.
        if (resp && resp.data) moved.push(resp.data);
      } catch (error) {
        console.error('Failed to set note privacy:', noteId, error);
        failures.push({ noteId: noteId, message: error.message });
      }
    }

    patchNotes(moved);
    // The preview's privacy badge and the edit form's checkbox read
    // state.currentNote, which loadNotes has just replaced in state.notes.
    // Not while editing: selectNote leaves edit mode and would drop the form.
    if (state.currentNote && !state.isEditing && state.selectedNotes.has(state.currentNote.id)) {
      window.app.selectNote(state.currentNote.id);
    }
    batchSummary(`made ${word}`, targets.length, failures);
  };

  // ============================================
  // UI Helpers
  // ============================================

  // addEditTag adds one tag to the note being edited, unless it is already
  // there (compared case-insensitively, as the query language compares tags).
  // Tags are the comma-separated column; this keeps that shape.
  window.app._addEditTag = function(tag) {
    const tags = (state.editTags || '').split(',').map(t => t.trim()).filter(Boolean);
    if (!tags.some(t => t.toLowerCase() === tag.toLowerCase())) tags.push(tag);
    state.editTags = tags.join(',');
  };

  function populateEditForm(note) {
    // Carried through to saveNote unchanged; see the comment there.
    state.editTags = note.tags || null;
    document.getElementById('edit-id').value = note.id;
    document.getElementById('edit-guid').value = note.guid;
    document.getElementById('edit-title').value = note.title;
    document.getElementById('edit-description').value = note.description || '';
    document.getElementById('edit-body').value = note.body || '';
    document.getElementById('edit-private').checked = note.is_private;

    // Setting .value fires no events, so push the body into Monaco explicitly
    // when the optional Monaco editor is present (monaco_editor.js)
    if (window.app._syncBodyToMonaco) window.app._syncBodyToMonaco();

    // Reset multi-category entries when populating edit form
    window.app._clearCategoryEntries();
  }

  function clearEditForm() {
    state.editTags = null;
    document.getElementById('edit-id').value = '';
    document.getElementById('edit-guid').value = '';
    document.getElementById('edit-title').value = '';
    document.getElementById('edit-description').value = '';
    document.getElementById('edit-body').value = '';
    document.getElementById('edit-private').checked = false;

    // Mirror the cleared body into Monaco when the optional editor is present
    if (window.app._syncBodyToMonaco) window.app._syncBodyToMonaco();

    // Clear multi-category entries
    window.app._clearCategoryEntries();
  }

  // setRightPanelOpen slides the preview/editor pane in or out at narrow
  // widths. At 1024px and below the stylesheet takes the pane out of the
  // layout and parks it off the right edge (.right-panel), and only the
  // "open" class brings it back (.right-panel.open). Nothing ever set that
  // class, so in a half-screen window selecting a note, New and Edit all
  // appeared to do nothing: the pane was drawn, just past the edge.
  //
  //   wide (>1024px)    pane is a normal column; the class is inert
  //   narrow (<=1024px) pane is a drawer over the list:
  //                       select / new / edit  -> open
  //                       its back button      -> closed (the list again)
  //
  // The class is set regardless of width, so a window that is resized narrow
  // while a note is showing keeps showing it.
  function setRightPanelOpen(open) {
    const panel = document.getElementById('right-panel');
    if (panel) panel.classList.toggle('open', open);
  }

  // The drawer's back button. Offered only in preview mode (the stylesheet
  // hides it while the edit form is up): leaving a form goes through Save or
  // Cancel, which know what to do with the text and the note's lease.
  window.app.closeRightPanel = function() {
    setRightPanelOpen(false);
  };

  function showEditMode() {
    setRightPanelOpen(true);
    document.getElementById('preview-mode').classList.add('hidden');
    document.getElementById('edit-mode').classList.add('active');
    document.getElementById('edit-title').focus();

    // Re-apply the remembered Description/Categories fold state
    applyEditMetaCollapsed();

    // Activate the Monaco editor if the user has opted into it
    // (monaco_editor.js — loads Monaco lazily on first use)
    if (window.app._monacoOnEditShown) window.app._monacoOnEditShown();
  }

  function showPreviewMode() {
    // Every way out of edit mode comes through here (save, cancel, picking
    // another note), so this is where the lease is given back and the edit
    // session ends. The ways out have already asked (confirmDiscard) or saved,
    // so the session is usually gone by now; one still running here left by a
    // path nobody guarded, and ending it without an outcome keeps its draft.
    releaseLease();
    endEditSession();
    document.getElementById('edit-mode').classList.remove('active');
    document.getElementById('preview-mode').classList.remove('hidden');
  }

  // ============================================
  // Edit mode: collapsible Description & Categories block
  // ============================================
  // Folding the meta block hands its vertical space to the body editor, which
  // is what you want once the note's description/categories are settled and the
  // work is all in the body. The choice is a workspace preference, not a
  // per-note one, so it persists in localStorage and is re-applied every time
  // edit mode opens.
  const EDIT_META_COLLAPSED_KEY = 'gonotes-edit-meta-collapsed';

  window.app.toggleEditMeta = function() {
    const meta = document.getElementById('edit-meta');
    if (!meta) return;
    const collapsed = !meta.classList.contains('collapsed');
    meta.classList.toggle('collapsed', collapsed);
    localStorage.setItem(EDIT_META_COLLAPSED_KEY, collapsed ? '1' : '0');
    updateEditMetaSummary();
  };

  // Restores the remembered fold state. Called on every entry into edit mode
  // because the form is a single reused DOM node — a note opened later would
  // otherwise inherit whatever the previous note left behind.
  function applyEditMetaCollapsed() {
    const meta = document.getElementById('edit-meta');
    if (!meta) return;
    meta.classList.toggle('collapsed',
      localStorage.getItem(EDIT_META_COLLAPSED_KEY) === '1');
    updateEditMetaSummary();
  }

  // While collapsed, echo what is hidden into the header strip so the values
  // are not silently out of sight (e.g. "Weekly log · 2 categories"). Cleared
  // when expanded, since the real fields are then on screen.
  function updateEditMetaSummary() {
    const meta = document.getElementById('edit-meta');
    const summary = document.getElementById('edit-meta-summary');
    if (!meta || !summary) return;

    if (!meta.classList.contains('collapsed')) {
      summary.textContent = '';
      return;
    }

    const parts = [];
    const desc = (document.getElementById('edit-description') || {}).value || '';
    if (desc.trim()) parts.push(desc.trim());

    const container = document.getElementById('category-entries-container');
    const count = container ? container.querySelectorAll('.category-entry').length : 0;
    if (count) parts.push(count === 1 ? '1 category' : count + ' categories');

    summary.textContent = parts.length ? parts.join(' \u00b7 ') : 'empty';
  }
  // Exposed so the category editor can refresh the strip after add/remove
  window.app._updateEditMetaSummary = updateEditMetaSummary;

  window.app.toggleSection = function(sectionId) {
    const section = document.getElementById(sectionId);
    if (section) {
      section.classList.toggle('collapsed');
    }
  };

  window.app.toggleUserMenu = function() {
    const menu = document.getElementById('user-menu');
    menu.classList.toggle('open');
  };

  function updateResultCount() {
    // renderNoteList, run just before in the same turn, already counted.
    const filtered = renderedThisTurn ? lastRenderedCount : getFilteredNotes().length;
    // Under an advanced query the denominator is what the SERVER scanned, not
    // what this page happens to hold: a query may match notes the page never
    // loaded (soft-deleted ones), and "12 of 8 notes" is worse than no count.
    const total = state.advanced.active ? state.advanced.scanned : state.notes.length;
    const countEl = document.getElementById('result-count');
    const viewCount = document.getElementById('view-count');

    if (countEl) {
      countEl.textContent = filtered === total
        ? `${total} notes`
        : `${filtered} of ${total} notes`;
    }
    if (viewCount) {
      viewCount.textContent = ` (${filtered})`;
    }
  }

  // buildQueryString — produces a human-readable query string from the current
  // filter and sort state, e.g.: search:"golang" regex:on cat:"Programming" sort:updated_at↓
  // When no filters are active, returns a minimal string like "all notes sort:updated_at↓"
  function buildQueryString() {
    const parts = [];

    // An advanced query owns the list on its own; showing the dormant filter
    // chips beside it would suggest they are still narrowing something.
    if (state.advanced.active) {
      return 'sql:"' + state.advanced.text + '"';
    }

    if (state.filters.search) {
      parts.push(`search:"${state.filters.search}"`);
    }
    if (state.filters.regex) {
      parts.push('regex:on');
    }
    if (state.filters.categoryName) {
      parts.push(`cat:"${state.filters.categoryName}"`);
      if (state.filters.subcategories.length > 0) {
        parts.push(`subcats:"${state.filters.subcategories.join(',')}"`);
        // Only OR is spelled out, and only where it differs from AND: the
        // query string has always meant AND, so it stays as it was otherwise.
        if (state.filters.subcatMode === 'any' && state.filters.subcategories.length > 1) {
          parts.push('match:any');
        }
      }
    }
    if (state.filters.privacy !== 'all') {
      parts.push(`privacy:${state.filters.privacy}`);
    }
    if (state.filters.date !== 'all') {
      parts.push(`date:${state.filters.date}`);
    }

    // Always include sort so the user knows the ordering
    const arrow = state.sort.order === 'desc' ? '\u2193' : '\u2191';
    parts.push(`sort:${state.sort.field}${arrow}`);

    // If the only part is sort, prefix with "all notes" for clarity
    if (parts.length === 1) {
      return 'all notes ' + parts[0];
    }
    return parts.join(' ');
  }

  function updateActiveFilters() {
    const queryDisplay = document.getElementById('query-display');
    const queryPopupText = document.getElementById('query-popup-text');
    if (!queryDisplay) return;

    const fullQuery = buildQueryString();

    // Truncate the visible display to ~60 chars with ellipsis
    const maxLen = 60;
    queryDisplay.textContent = fullQuery.length > maxLen
      ? fullQuery.substring(0, maxLen) + '\u2026'
      : fullQuery;

    // Popup always shows the full, untruncated query
    if (queryPopupText) {
      queryPopupText.textContent = fullQuery;
    }

    // Every filter change funnels through here (search text, regex toggle,
    // clear, advanced query on/off, sort, category…), which makes it the one
    // place that keeps the preview's search marks in step with the filter.
    applyListSearchHighlights();
  }

  // applyListSearchHighlights marks the toolbar search term inside the
  // previewed note's description and body (the mechanics live in
  // note_search.js). It decides *whether* to mark: only while a plain search
  // is narrowing the list, a note is previewed, and it is not being edited.
  // An advanced (SQL) query replaces the plain search entirely (see
  // getFilteredNotes), so its leftover term must not be marked.
  //
  // lastListHighlight remembers which (note, mode, term) was last marked, so
  // the first hit is scrolled into view only when one of those changes, not
  // every time an unrelated filter (sort, date) re-runs this.
  let lastListHighlight = '';
  function applyListSearchHighlights() {
    if (!window.app._highlightListSearch) return;
    const term = (state.filters.search || '').trim();
    const active = term && !state.advanced.active && state.currentNote && !state.isEditing;
    if (!active) {
      window.app._clearListSearch();
      lastListHighlight = '';
      return;
    }
    const key = state.currentNote.id + '\u0000' + (state.filters.regex ? 're' : 'txt') + '\u0000' + term;
    window.app._highlightListSearch(term, state.filters.regex, key !== lastListHighlight);
    lastListHighlight = key;
  }

  // copyCodeBlock — copies a rendered code block's original source to clipboard.
  // Invoked from the copy button overlay injected by the marked code renderer.
  window.app.copyCodeBlock = function(btn) {
    try {
      const code = decodeURIComponent(escape(atob(btn.dataset.code || '')));
      navigator.clipboard.writeText(code).then(() => {
        btn.classList.add('copied');
        setTimeout(() => btn.classList.remove('copied'), 1200);
      }).catch(() => {
        showToast('Failed to copy code', 'error');
      });
    } catch (err) {
      showToast('Failed to copy code', 'error');
    }
  };

  // copyQuery — copies the full query condition string to the clipboard
  window.app.copyQuery = function() {
    const fullQuery = buildQueryString();
    navigator.clipboard.writeText(fullQuery).then(() => {
      showToast('Query copied', 'success');
    }).catch(() => {
      showToast('Failed to copy query', 'error');
    });
  };

  function updateSyncStatus(status, text) {
    const statusEl = document.getElementById('sync-status');
    const iconEl = document.getElementById('sync-status-icon');
    const textEl = document.getElementById('sync-status-text');

    if (!statusEl) return;

    statusEl.className = 'sync-status ' + status;

    const icons = { synced: '✓', syncing: '↻', pending: '⚠', error: '✕' };
    if (iconEl) iconEl.textContent = icons[status] || '?';
    if (textEl) textEl.textContent = text;
  }

  // ============================================
  // Modal Dialogs
  // ============================================

  // modalConfirmHandler lets one dialog own the shared footer's primary button.
  // Null means the generic modal, whose Confirm does nothing but dismiss. The
  // handler closes the modal itself, so a failed action can keep the dialog
  // open with the user's input still in it.
  let modalConfirmHandler = null;

  window.app.closeModal = function() {
    document.getElementById('modal-overlay').classList.remove('open');
    modalConfirmHandler = null;
    // Restore default footer visibility in case a modal hid it
    const footer = document.getElementById('modal-footer');
    if (footer) footer.style.display = '';
    // ...and the shared button's default label/state, since a dialog may have
    // renamed it ("Duplicate") or disabled it while its action was in flight.
    const confirmBtn = document.getElementById('modal-confirm');
    if (confirmBtn) {
      confirmBtn.disabled = false;
      confirmBtn.textContent = 'Confirm';
    }
  };

  window.app.confirmModal = function() {
    if (modalConfirmHandler) {
      modalConfirmHandler();
      return;
    }
    window.app.closeModal();
  };

  // ============================================
  // Settings Modal
  // ============================================

  // The Sync + Settings panel (SettingsPanel in web/pages/landing). It is its
  // own overlay, not the shared #modal: the sync controls in its Sync tab are
  // static markup that sync.js binds to by id at page load, so they must never
  // be wiped by a modal's innerHTML. Tabs are plain show/hide of two panes.
  window.app.openSettingsPanel = function(tab) {
    // Close any open dropdown (the user menu, when opened from "Settings").
    document.querySelectorAll('.dropdown-menu.open').forEach(m => m.classList.remove('open'));
    window.app.showSettingsTab(tab || 'sync');
    document.getElementById('settings-overlay').classList.add('open');
  };

  window.app.closeSettingsPanel = function() {
    const overlay = document.getElementById('settings-overlay');
    if (overlay) overlay.classList.remove('open');
  };

  function isSettingsPanelOpen() {
    const overlay = document.getElementById('settings-overlay');
    return !!(overlay && overlay.classList.contains('open'));
  }

  window.app.showSettingsTab = function(tab) {
    ['sync', 'settings'].forEach(name => {
      const on = name === tab;
      const btn = document.getElementById('settings-tab-btn-' + name);
      const pane = document.getElementById('settings-tab-' + name);
      if (btn) {
        btn.classList.toggle('active', on);
        btn.setAttribute('aria-selected', on ? 'true' : 'false');
      }
      if (pane) pane.hidden = !on;
    });
    // Rebuilt on every visit rather than once at load: its content depends on
    // state.user, which is filled in asynchronously after init, and an admin's
    // half-typed password should not survive closing the panel.
    if (tab === 'settings') {
      const pane = document.getElementById('settings-tab-settings');
      if (pane) pane.innerHTML = buildSettingsHtml();
      loadBackupSummary();
    }
    // The hub's "could not be synced" list is read fresh on every visit to the
    // Sync tab (sync.js): it is not polled, and an item may have been parked
    // or cleared since the panel was last open. Guarded because sync.js loads
    // after this file and defines the hook itself.
    if (tab === 'sync' && typeof window.app.refreshSyncAttention === 'function') {
      window.app.refreshSyncAttention();
    }
  };

  // showSettings is kept as the entry point other code may call; it now opens
  // the panel on its Settings tab instead of filling the shared modal.
  window.app.showSettings = function() {
    window.app.openSettingsPanel('settings');
  };

  // buildSettingsHtml returns the Settings tab's content. The export section
  // is visible only to admins.
  function buildSettingsHtml() {
    let html = '';
    if (state.user && state.user.is_admin) {
      html += `
        <div class="settings-section">
          <h3>Spoke Configuration Export</h3>
          <p class="settings-description">
            Generate a config file for setting up a new spoke instance.
            This creates an invite token and packages all required settings.
          </p>
          <div class="form-group">
            <label class="form-label" for="export-hub-url">Hub address spokes will use</label>
            <input type="url" class="form-input" id="export-hub-url"
                   value="${escapeHtml(defaultExportHubURL())}"
                   placeholder="e.g. http://192.168.1.20:8444">
            ${isLoopbackHost(location.hostname) ? `<p class="settings-description">
              You are browsing this hub as ${escapeHtml(location.hostname)}, which other machines cannot
              reach. Enter the address they use (its LAN IP or host name).</p>` : ''}
          </div>
          <div class="form-group">
            <label class="form-label" for="export-password">Confirm your password</label>
            <input type="password" class="form-input" id="export-password"
                   placeholder="Enter your login password" autocomplete="current-password">
          </div>
          <button class="btn btn-primary" onclick="app.exportSpokeConfig()">
            Export Spoke Config
          </button>
        </div>
      `;
    }
    if (state.user && state.user.is_admin) {
      // Backups (N-085): admin only, like the endpoints behind it. Filled in
      // by loadBackupSummary once the tab is on screen.
      html += `
        <div class="settings-section" id="settings-backups">
          <h3>Backups</h3>
          <p class="settings-description" id="backup-summary">Loading…</p>
          <button class="btn btn-secondary" id="btn-backup-now" onclick="app.backupNow()">Back up now</button>
        </div>
      `;
    }
    if (!html) {
      html = '<p>No settings available.</p>';
    }
    return html;
  }

  // describeBackups turns GET /admin/backups into the panel's few lines:
  // the newest backup, the schedule, where they are, and anything wrong.
  function describeBackups(d) {
    const lines = [];
    const newest = d.backups && d.backups[0];
    if (newest) {
      lines.push(`Last backup ${formatRelativeTime(newest.taken_at).toLowerCase()} ` +
        `(${humanSize((newest.public.bytes || 0) + (newest.private.bytes || 0))}), ${d.backups.length} kept.`);
    } else {
      lines.push('No backups yet.');
    }
    lines.push(d.interval_seconds > 0
      ? `Taken every ${humanDuration(d.interval_seconds)}, keeping ${d.keep}, in ${d.dir}.`
      : `Scheduled backups are off (GONOTES_BACKUP_INTERVAL); backups go to ${d.dir}.`);
    if (d.last_error) lines.push(`⚠ The last backup failed: ${d.last_error}`);
    if (d.same_disk_as_data) {
      lines.push('These are on the same disk as the notes: they undo a mistake, not a lost disk. ' +
        'Set GONOTES_BACKUP_DIR to keep them elsewhere.');
    }
    return lines;
  }

  function humanSize(bytes) {
    if (bytes < 1024) return bytes + ' B';
    if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
    return (bytes / 1024 / 1024).toFixed(1) + ' MiB';
  }

  function humanDuration(seconds) {
    if (seconds % 86400 === 0) return seconds / 86400 === 1 ? 'day' : (seconds / 86400) + ' days';
    if (seconds % 3600 === 0) return seconds / 3600 === 1 ? 'hour' : (seconds / 3600) + ' hours';
    return Math.round(seconds / 60) + ' minutes';
  }

  async function loadBackupSummary() {
    const el = document.getElementById('backup-summary');
    if (!el) return null;
    try {
      const resp = await apiRequest('/admin/backups', { quiet: true });
      const d = resp && resp.data;
      if (!d) return null;
      el.replaceChildren(...describeBackups(d).map(line => {
        const div = document.createElement('div');
        div.textContent = line;
        if (line.startsWith('⚠')) div.className = 'backup-warning';
        return div;
      }));
      return d;
    } catch (err) {
      el.textContent = 'Could not read the backups: ' + err.message;
      return null;
    }
  }

  // backupNow is the panel's button: POST /admin/backup, then the summary
  // again. An unchanged library keeps the newest set and says so.
  window.app.backupNow = async function() {
    const btn = document.getElementById('btn-backup-now');
    if (btn) { btn.disabled = true; btn.textContent = 'Backing up…'; }
    try {
      const resp = await apiRequest('/admin/backup', { method: 'POST' });
      const r = resp && resp.data;
      if (r) showToast(r.unchanged ? 'Notes unchanged since the last backup; kept it' : 'Backup taken', 'success');
    } catch (err) {
      // apiRequest has toasted the reason.
    } finally {
      if (btn) { btn.disabled = false; btn.textContent = 'Back up now'; }
      loadBackupSummary();
    }
  };

  // warnIfBackupFailed tells an admin, once per page load, that the last
  // scheduled backup failed: otherwise only the server's log knew (N-085).
  async function warnIfBackupFailed() {
    if (!state.user || !state.user.is_admin) return;
    try {
      const resp = await apiRequest('/admin/backups', { quiet: true });
      const d = resp && resp.data;
      if (d && d.last_error) {
        showToast('The last backup failed: ' + d.last_error + ' (see ⚙ Settings)', 'error');
      }
    } catch (err) {
      // Not worth a second message.
    }
  }

  // isLoopbackHost reports whether a host name is this machine only. The
  // server makes the same check (isLoopbackHubURL) and warns on export.
  function isLoopbackHost(host) {
    host = (host || '').toLowerCase().replace(/^\[|\]$/g, '');
    return host === 'localhost' || host.endsWith('.localhost') || host === '::1' || /^127\./.test(host);
  }

  // defaultExportHubURL is the hub address the export field starts with:
  // this page's origin, unless that is a loopback address, which would point
  // a spoke on another machine at itself (N-086). Then the field starts
  // empty and the admin types the address other machines use.
  function defaultExportHubURL() {
    return isLoopbackHost(location.hostname) ? '' : location.origin;
  }

  // exportSpokeConfig sends the admin's password (and the hub address, when
  // given) to the hub, which verifies the password and returns a
  // downloadable JSON file containing all spoke env vars.
  window.app.exportSpokeConfig = async function() {
    const passwordInput = document.getElementById('export-password');
    const password = passwordInput ? passwordInput.value : '';
    if (!password) {
      showToast('Please enter your password', 'warning');
      return;
    }
    const hubInput = document.getElementById('export-hub-url');
    const hubURL = hubInput ? hubInput.value.trim() : '';

    const token = localStorage.getItem('token');
    try {
      const response = await fetch(`${API_BASE}/admin/export-spoke-config`, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Authorization': `Bearer ${token}`
        },
        body: JSON.stringify(hubURL ? { password, hub_url: hubURL } : { password })
      });

      if (!response.ok) {
        // The error response is JSON even though success is a file download
        const data = await response.json();
        showToast(data.error || 'Export failed', 'error');
        return;
      }

      // Trigger browser file download from the response blob
      const blob = await response.blob();
      const url = window.URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      // Extract filename from Content-Disposition header, fall back to default
      const disposition = response.headers.get('Content-Disposition') || '';
      const match = disposition.match(/filename="?([^"]+)"?/);
      a.download = match ? match[1] : 'gonotes-spoke-config.json';
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.URL.revokeObjectURL(url);

      // The hub warns when the address in the file is a loopback one; say
      // so instead of the plain success, and keep the panel open to redo it.
      const warning = response.headers.get('X-Hub-URL-Warning');
      if (warning) {
        showToast(warning, 'warning');
        return;
      }
      showToast('Spoke config exported for ' + (response.headers.get('X-Hub-URL') || 'this hub'), 'success');
      window.app.closeSettingsPanel();
    } catch (err) {
      console.error('Export error:', err);
      showToast('Network error during export', 'error');
    }
  };

  // escapeHtml makes text safe in HTML text AND in a quoted attribute value.
  // It once went through textContent/innerHTML, which escapes & < > but not
  // quotes, so in value="${escapeHtml(x)}" a double quote in x ended the
  // attribute (N-077). Inside an inline handler's JS (onchange="f('${x}')")
  // no HTML escaping is enough, because the browser decodes the entity
  // before the JS runs: use jsArg there.
  function escapeHtml(text) {
    return String(text == null ? '' : text).replace(/[&<>"']/g, c => ({
      '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
    })[c]);
  }

  // jsArg renders a value as a JavaScript argument inside a double-quoted
  // inline handler attribute: JSON for the JS (quotes and backslashes
  // escaped), then escapeHtml for the attribute. The browser undoes the
  // second and the JS parser reads the first, so a category named "O'Brien"
  // reaches app.toggleEntrySubcat intact. With '${escapeHtml(x)}' an
  // apostrophe ended the JS string, and the checkbox toggled on screen and
  // changed nothing (N-077).
  function jsArg(value) {
    return escapeHtml(JSON.stringify(String(value == null ? '' : value)));
  }

  // ============================================
  // Toast Notifications
  // ============================================

  // How long a toast stays, by kind (N-082). Everything vanished after 3s,
  // a warning about a lost lease included; an error or warning now stays
  // long enough to read, hovering holds any toast, and { persist: true }
  // keeps one until it is closed.
  const TOAST_MS = { success: 3000, info: 4000, warning: 10000, error: 10000 };

  function showToast(message, type = 'info', opts = {}) {
    const container = document.getElementById('toast-container');
    if (!container) return;

    // Built from text nodes, never innerHTML: the message is often a
    // server's error text or a note's or category's name (N-077).
    const toast = document.createElement('div');
    toast.className = 'toast ' + type;
    const text = document.createElement('span');
    text.textContent = message;
    const close = document.createElement('button');
    close.className = 'toast-close';
    close.textContent = '×';
    close.addEventListener('click', () => toast.remove());
    toast.append(text, close);
    container.appendChild(toast);
    if (opts.persist) return;

    let timer = null;
    const dismiss = () => {
      toast.style.animation = 'slideOut 0.3s ease forwards';
      setTimeout(() => toast.remove(), 300);
    };
    const arm = () => { timer = setTimeout(dismiss, TOAST_MS[type] || 4000); };
    toast.addEventListener('mouseenter', () => clearTimeout(timer));
    toast.addEventListener('mouseleave', arm);
    arm();
  }

  // ============================================
  // Utility Functions
  // ============================================

  function generateGUID() {
    return 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, function(c) {
      const r = Math.random() * 16 | 0;
      const v = c === 'x' ? r : (r & 0x3 | 0x8);
      return v.toString(16);
    });
  }

  function formatRelativeTime(dateString) {
    const date = new Date(dateString);
    const now = new Date();
    const diffMs = now - date;
    const diffSec = Math.floor(diffMs / 1000);
    const diffMin = Math.floor(diffSec / 60);
    const diffHour = Math.floor(diffMin / 60);
    const diffDay = Math.floor(diffHour / 24);

    if (diffSec < 60) return 'Just now';
    if (diffMin < 60) return `${diffMin}m ago`;
    if (diffHour < 24) return `${diffHour}h ago`;
    if (diffDay < 7) return `${diffDay}d ago`;

    return date.toLocaleDateString();
  }

  // ============================================
  // Keyboard Shortcuts
  // ============================================

  document.addEventListener('keydown', function(e) {
    // A modal owns the screen while it is open: Escape dismisses it (including
    // from inside its own inputs, where the edit-form branch below would not
    // fire), and every other shortcut is swallowed so keys like 'n' can't act
    // on the list hidden behind the dialog.
    const overlay = document.getElementById('modal-overlay');
    if (overlay && overlay.classList.contains('open')) {
      if (e.key === 'Escape') {
        e.preventDefault();
        window.app.closeModal();
      }
      return;
    }
    // The Sync + Settings panel gets the same treatment. Checked after the
    // shared modal because that one can open on top of it (Resolve conflicts),
    // and Escape should peel off the top layer only.
    if (isSettingsPanelOpen()) {
      if (e.key === 'Escape') {
        e.preventDefault();
        window.app.closeSettingsPanel();
      }
      return;
    }

    // Ctrl/Cmd+S saves whenever the form is open, wherever focus is: it
    // only worked from inside an input, so with focus on a button or a
    // category chip it opened the browser's "Save page" instead (N-082).
    if ((e.ctrlKey || e.metaKey) && (e.key === 's' || e.key === 'S') && state.isEditing) {
      e.preventDefault();
      document.getElementById('edit-form').dispatchEvent(new Event('submit', { cancelable: true }));
      return;
    }

    // Arrow keys move through the list (N-082): from a focused row to the
    // next or previous, or, from nowhere in particular, onto the selected
    // row. Enter on a focused row opens it (rowKeydown).
    // Only from the list itself or from nowhere in particular (the page):
    // elsewhere, in the preview say, the arrows keep scrolling.
    if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && !e.altKey && !e.ctrlKey && !e.metaKey &&
        (e.target === document.body || (e.target.closest && e.target.closest('#note-list')))) {
      if (moveRowFocus(e.key === 'ArrowDown' ? 1 : -1, e.target)) e.preventDefault();
      return;
    }

    // Don't trigger shortcuts when typing in inputs
    if (e.target.tagName === 'INPUT' || e.target.tagName === 'TEXTAREA') {
      // Escape cancels the edit only from the edit form's own fields. Other
      // inputs use Escape for themselves — the search box and query bar clear
      // or close, the Link to Note popup closes — and used to cancel the edit
      // underneath as well. defaultPrevented skips an Escape a widget inside
      // the form already handled (Monaco's find and suggest boxes). Cancel
      // still asks before discarding anything (confirmDiscard).
      if (e.key === 'Escape' && state.isEditing && !e.defaultPrevented &&
          e.target.closest('#edit-form')) {
        window.app.cancelEdit();
      }
      return;
    }

    // Focus search with /
    if (e.key === '/') {
      e.preventDefault();
      document.getElementById('search-input').focus();
    }

    // New note with n
    if (e.key === 'n') {
      e.preventDefault();
      window.app.newNote();
    }

    // Edit current note with e
    if (e.key === 'e' && state.currentNote) {
      e.preventDefault();
      window.app.editCurrentNote();
    }
  });

  // ============================================
  // Close dropdowns when clicking outside
  // ============================================

  document.addEventListener('click', function(e) {
    if (!e.target.closest('.dropdown')) {
      document.querySelectorAll('.dropdown-menu.open').forEach(menu => {
        menu.classList.remove('open');
      });
    }
  });

  // ============================================
  // Copy buttons inside rendered markdown
  // ============================================

  // Delegated because the preview HTML is regenerated on every note render and
  // then passed through DOMPurify, which strips inline on* handlers from the
  // sanitized output. A listener on `document` survives both.
  //
  // The `btn.onclick` check keeps this compatible with markup whose inline
  // handler did survive sanitization: there the attribute handler has already
  // copied, so bailing out avoids writing the clipboard twice.
  document.addEventListener('click', function(e) {
    const btn = e.target.closest('.code-copy-btn, .inline-copy-btn');
    if (!btn || typeof btn.onclick === 'function') return;
    // An inline codespan can sit inside a markdown link; suppress the
    // navigation that clicking through the button would otherwise trigger.
    e.preventDefault();
    window.app.copyCodeBlock(btn);
  });

  // ============================================
  // Initialize Application
  // ============================================

  // Expose shared internals for cats_subcats.js to access.
  // Set before DOMContentLoaded fires so the category module can resolve references.
  window.app._internal = {
    state,
    apiRequest,
    jsArg,
    maybeRefreshToken,
    reauthenticate,
    notesChanged,
    setUnsyncedChipVisible,
    showToast,
    escapeHtml,
    renderNoteList,
    updateResultCount,
    updateActiveFilters,
    applyNoteSort,
    updateSyncStatus,
    loadNotes,
    generateGUID,
    formatRelativeTime,
    getAuthToken
  };

  // ============================================
  // Panel Splitter — drag to resize notes list / preview
  // ============================================
  function initPanelSplitter() {
    const splitter = document.getElementById('panel-splitter');
    const rightPanel = document.getElementById('right-panel');
    const appMain = document.querySelector('.app-main');
    if (!splitter || !rightPanel || !appMain) return;

    let startX, startWidth;

    function onMouseDown(e) {
      e.preventDefault();
      startX = e.clientX;
      startWidth = rightPanel.getBoundingClientRect().width;
      splitter.classList.add('dragging');
      document.body.style.cursor = 'col-resize';
      document.body.style.userSelect = 'none';
      document.addEventListener('mousemove', onMouseMove);
      document.addEventListener('mouseup', onMouseUp);
    }

    function onMouseMove(e) {
      // Dragging left increases right panel width, dragging right decreases it.
      // Max is capped so the center list still has room to breathe, but is
      // permissive enough to let the preview dominate the viewport.
      const delta = startX - e.clientX;
      const containerWidth = appMain.getBoundingClientRect().width;
      const newWidth = Math.min(
        Math.max(250, startWidth + delta),
        Math.max(250, containerWidth - 240)
      );
      rightPanel.style.width = newWidth + 'px';
    }

    function onMouseUp() {
      splitter.classList.remove('dragging');
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      document.removeEventListener('mousemove', onMouseMove);
      document.removeEventListener('mouseup', onMouseUp);
      // Persist preference
      localStorage.setItem('gonotes-splitter-width', rightPanel.style.width);
    }

    splitter.addEventListener('mousedown', onMouseDown);

    // Restore saved width
    const saved = localStorage.getItem('gonotes-splitter-width');
    if (saved) {
      rightPanel.style.width = saved;
    }
  }

  // ============================================
  // Focus Mode — collapse filter/list, expand preview to full width
  // ============================================
  // Toggles `.focus-mode` on `.app-main`. State is persisted so the layout
  // survives reloads. A left-edge handle (rendered in page.go) calls this
  // same toggle to restore the normal three-pane layout.
  window.app.toggleFocusMode = function() {
    const appMain = document.getElementById('app-main');
    if (!appMain) return;
    const enabled = !appMain.classList.contains('focus-mode');
    appMain.classList.toggle('focus-mode', enabled);
    localStorage.setItem('gonotes-focus-mode', enabled ? '1' : '0');
    const btn = document.getElementById('btn-focus-mode');
    if (btn) {
      btn.title = enabled ? 'Exit focus mode' : 'Toggle focus mode (expand preview)';
    }
  };

  function initFocusMode() {
    if (localStorage.getItem('gonotes-focus-mode') === '1') {
      const appMain = document.getElementById('app-main');
      if (appMain) appMain.classList.add('focus-mode');
      const btn = document.getElementById('btn-focus-mode');
      if (btn) btn.title = 'Exit focus mode';
    }
  }

  async function init() {
    // Ensure markdown/highlight.js is configured (retry in case CDN scripts loaded late)
    initMarkdownIfReady();

    // Initialize mermaid with sensible defaults (no auto-render — we trigger manually)
    if (typeof mermaid !== 'undefined') {
      // 'strict', not 'loose' (N-077): loose lets a diagram in a note carry
      // click handlers and unsanitised links, and a note can come from
      // another device by sync. Strict encodes label HTML and disables
      // clicks, which nothing here uses.
      mermaid.initialize({
        startOnLoad: false,
        theme: 'default',
        securityLevel: 'strict',
      });
    }

    // Initialize draggable splitter between notes list and preview panel
    initPanelSplitter();

    // Restore focus-mode state from localStorage (must run after DOM ready)
    initFocusMode();

    // Initialize category input handlers (defined in cats_subcats.js)
    window.app._initCategoryHandlers();

    // Initialize sync module (defined in sync.js)
    window.app._initSyncHandlers();
    // Set up image paste and drag-and-drop handlers on the body textarea
    // (delegated to image_embed.js)
    if (window.app._setupImagePasteHandler) window.app._setupImagePasteHandler();
    if (window.app._setupImageDropHandler) window.app._setupImageDropHandler();

    const isAuthenticated = await checkAuth();
    if (!isAuthenticated) return;
    warnIfBackupFailed();

    // Load notes, categories, and category mappings.
    // Notes and categories load in parallel; mappings depend on auth but
    // can run concurrently with the other two since it's a separate endpoint.
    const [notesLoaded] = await Promise.all([
      loadNotes(),
      window.app._loadCategories(),
      window.app._loadNoteCategoryMappings()
    ]);
    // Badges for notes open elsewhere; the interval takes it from here.
    refreshNoteLocks();
    // Re-render after mappings are loaded so categories show in the list
    renderNoteList();
    // Last: the offer may open the editor, which wants the list and the
    // categories in place. Skipped when the list did not load: it decides
    // which drafts belong to deleted notes by their absence from the list.
    // The drafts stay, for the next load or the next edit of their note.
    if (notesLoaded) offerDraftAtLoad();
  }

  // Start the app when DOM is ready
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }

})();
