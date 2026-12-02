// summarize.js — the web UI's two doors into the summarizer.
//
//   toolbar     Summarize clipboard → a NEW note, prefilled and unsaved
//   edit footer Summarize           → replaces the body being edited, in place
//               Undo summary        → puts that body back (one level)
//
// Both post to /api/v1/summarize, which runs the `claude` CLI on the machine
// the SERVER runs on (see web/api/summarize.go and package summarize). Two
// consequences shape this file:
//
//   - WHETHER THE FEATURE EXISTS IS A SERVER PROPERTY. A host without the CLI
//     cannot summarize no matter what the browser can do, so both buttons ship
//     hidden in the HTML and are revealed only after the GET says "available".
//     Revealing rather than hiding avoids a button that flashes on every load.
//   - THE CLIPBOARD IS A BROWSER PROPERTY. navigator.clipboard.readText needs a
//     secure context (localhost counts; a plain-http LAN address does not) and
//     a permission the user may refuse. That failure is not the summarizer's,
//     and is reported as its own thing with a usable fallback.
//
// Nothing here saves. A summary lands in the form and waits for Save — the same
// rule the TUI keeps (tui/summarize.go), and for the same reason: what a model
// wrote about a text is a proposal, and the person who pasted the text is the
// one who decides whether it is worth keeping.
(function() {
  'use strict';

  window.app = window.app || {};

  // Both buttons, resolved lazily: this file loads with the page, but the probe
  // that reveals them runs later.
  function clipBtn() { return document.getElementById('btn-summarize-clip'); }
  function bodyBtn() { return document.getElementById('btn-summarize-body'); }
  function undoBtn() { return document.getElementById('btn-summarize-undo'); }

  function internals() { return (window.app && window.app._internal) || null; }

  function toast(message, kind) {
    const api = internals();
    if (api && api.showToast) api.showToast(message, kind || 'info');
    else console.log('[summarize]', message);
  }

  // ============================================
  // Availability probe
  // ============================================

  // Asked once per page load. A failure (offline, 401 on the way to the login
  // redirect) leaves the buttons hidden, which is the safe direction: a hidden
  // button costs a user who has the CLI one reload, whereas a visible one on a
  // server without it costs every click.
  async function probeAvailability() {
    const api = internals();
    if (!api) return;
    try {
      const res = await api.apiRequest('/summarize');
      if (res && res.data && res.data.available) {
        if (clipBtn()) clipBtn().style.display = '';
        if (bodyBtn()) bodyBtn().style.display = '';
      }
    } catch (err) {
      console.warn('summarize: availability probe failed', err);
    }
  }

  // ============================================
  // The call
  // ============================================

  // requestSummary posts text and returns {title, description, body}, or null
  // after reporting why not. The server's own message is what gets shown: it
  // names what the model said back, or that the CLI is missing, and a generic
  // "summarize failed" would leave the user with nothing to act on.
  // inFlightIds are the request ids of summaries still running, so leaving
  // the page can cancel them (N-083): the server cannot tell that a tab has
  // gone, and the model call ran on for minutes for nobody.
  const inFlightIds = new Set();
  window.addEventListener('pagehide', function() {
    const token = localStorage.getItem('token');
    inFlightIds.forEach(function(id) {
      try {
        fetch('/api/v1/summarize/' + encodeURIComponent(id), {
          method: 'DELETE',
          keepalive: true,
          headers: token ? { 'Authorization': 'Bearer ' + token } : {}
        });
      } catch (e) {
        // Nothing to tell a page that is going away.
      }
    });
  });

  async function requestSummary(text) {
    const api = internals();
    if (!api) return null;
    const requestId = (window.crypto && crypto.randomUUID) ? crypto.randomUUID() : String(Date.now()) + Math.random();
    inFlightIds.add(requestId);
    try {
      const res = await api.apiRequest('/summarize', {
        method: 'POST',
        body: JSON.stringify({ text: text, request_id: requestId })
      });
      if (!res || !res.data || !res.data.body) {
        toast('The summarizer returned nothing usable', 'error');
        return null;
      }
      return res.data;
    } catch (err) {
      // No toast here: apiRequest already showed the server's message on its
      // way out, and a second one saying the same thing reads as two failures.
      console.warn('summarize: request failed', err);
      return null;
    } finally {
      inFlightIds.delete(requestId);
    }
  }

  // busy disables a button and says what it is doing, so a second click cannot
  // start a second model call over the same text. The label is restored from
  // what was there, not from a literal, so this cannot rename a button.
  //
  // aria-busy is set as well: it tells assistive tech the control is working,
  // and app.css animates the icon of a busy button, which is the only motion an
  // icon-only button has to show that a long call is still running.
  function busy(btn, on, label) {
    if (!btn) return;
    if (on) {
      btn.dataset.prevLabel = btn.dataset.prevLabel || btn.textContent;
      btn.disabled = true;
      btn.setAttribute('aria-busy', 'true');
      if (label && btn.textContent.trim()) btn.textContent = label;
    } else {
      btn.disabled = false;
      btn.removeAttribute('aria-busy');
      if (btn.dataset.prevLabel) {
        btn.textContent = btn.dataset.prevLabel;
        delete btn.dataset.prevLabel;
      }
    }
  }

  // ============================================
  // Body helpers
  // ============================================
  //
  // The body lives in the textarea; Monaco, when active, is a second surface
  // over the same value. Reading goes through _syncMonacoToBody and writing
  // through _syncBodyToMonaco, because assigning textarea.value fires no event
  // the editor could notice.

  function readBody() {
    if (window.app._syncMonacoToBody) window.app._syncMonacoToBody();
    const ta = document.getElementById('edit-body');
    return ta ? ta.value : '';
  }

  function writeBody(text) {
    const ta = document.getElementById('edit-body');
    if (ta) ta.value = text;
    if (window.app._syncBodyToMonaco) window.app._syncBodyToMonaco();
  }

  // ============================================
  // Door 1 — the clipboard
  // ============================================

  window.app.summarizeClipboard = async function() {
    const btn = clipBtn();

    let text = '';
    try {
      text = await navigator.clipboard.readText();
    } catch (err) {
      // A refused or unavailable clipboard is not a failure of this feature,
      // and the useful answer is the way around it: open an empty note, let the
      // user paste with ⌘V, and summarize that with the other button.
      toast('The browser would not give up the clipboard — paste into a new note and use Summarize', 'error');
      if (window.app.newNote) window.app.newNote();
      return;
    }

    if (!text || !text.trim()) {
      toast('Nothing to summarize — the clipboard is empty', 'info');
      return;
    }

    // The summary opens as a new note, replacing any form that is open. That
    // form is settled NOW, before the model call, rather than when the summary
    // lands: asking up front puts the question next to the click that caused
    // it, and a declined answer costs no model call. Agreeing closes the form
    // at once, so nothing can be typed into it during the wait that the new
    // note would then silently replace. (The clipboard is read first because
    // some browsers only allow it within the click's own user gesture.)
    if (window.app._editingGuid && window.app._editingGuid() && window.app.cancelEdit) {
      if (!window.app.cancelEdit()) return;
    }

    // The toolbar button is icon-only, so busy() has nothing to relabel — it
    // shows the disabled state plus a pulsing icon (aria-busy in app.css). The toast
    // carries the rest, and says the same thing the TUI's status line says on
    // ctrl+r. It auto-dismisses after 3s and a model call can outlast that;
    // past then the pulsing button is what tells the user the wait is real.
    toast('Summarizing the clipboard…', 'info');
    busy(btn, true);
    const res = await requestSummary(text);
    busy(btn, false);
    if (!res) return;

    // A NEW note, deliberately: the clipboard door never touches an existing
    // one. newNote() clears the form and mints the guid, so everything below is
    // filling in blanks. It asks before replacing a form with unsaved changes
    // (one opened during the wait); if the user keeps that form, the summary
    // is dropped rather than poured into it. The clipboard still holds the
    // text, so nothing is lost but the model call.
    if (window.app.newNote() === false) {
      toast('Summary not opened — you kept the note you were editing. Summarize the clipboard again when done.', 'info');
      return;
    }
    // Tagged "summary", as the TUI's clipboard summary is (summarizeTag in
    // tui/summarize.go), so "which notes did a model condense" stays a query:
    // tags = 'summary'. The body door doesn't tag, in either UI: it rewrites
    // a note the user already filed, and its tags are theirs.
    if (window.app._addEditTag) window.app._addEditTag('summary');
    const title = document.getElementById('edit-title');
    const desc = document.getElementById('edit-description');
    if (title) title.value = res.title || '';
    if (desc) desc.value = res.description || '';
    writeBody(res.body);
    if (title) title.focus();

    toast('Summarized from the clipboard — Save to keep it', 'success');
  };

  // ============================================
  // Door 2 — the body on screen
  // ============================================

  // ============================================
  // One-step undo for Door 2
  // ============================================
  //
  // Door 2 replaces text the user wrote, and a textarea's own undo cannot get
  // it back (assigning .value clears the native undo stack). So the body as it
  // stood just before the replacement is kept, together with the title and
  // description the summary filled in, and the "Undo summary" button beside
  // Summarize puts them back. One level: a second summary replaces the saved
  // state, and the saved state goes when the edit session ends (app.js calls
  // _resetSummaryUndo when a form opens or closes), so it can never be
  // restored into a different note.
  //
  //   guid      the note it belongs to (checked again on undo)
  //   body      the body before the summary replaced it
  //   summary   the body the summary put in (to tell whether it was edited)
  //   title / description  the value the summary filled in, or null when it
  //             left that field alone; undo empties a field only while it
  //             still holds exactly that value
  let undoState = null;

  function resetSummaryUndo() {
    undoState = null;
    const btn = undoBtn();
    if (btn) btn.style.display = 'none';
  }
  window.app._resetSummaryUndo = resetSummaryUndo;

  window.app.undoSummarizeBody = function() {
    const saved = undoState;
    const guid = window.app._editingGuid ? window.app._editingGuid() : '';
    if (!saved || !guid || guid !== saved.guid) {
      resetSummaryUndo();
      return;
    }
    // The summary is the user's to edit once it lands. Undoing after they
    // have would throw that work away as well, so it asks.
    if (readBody() !== saved.summary &&
        !confirm('You have edited the summary since it replaced the body.\n\n' +
          'OK: put the original body back anyway (those edits are lost).\nCancel: keep the summary.')) {
      return;
    }
    writeBody(saved.body);
    const title = document.getElementById('edit-title');
    const desc = document.getElementById('edit-description');
    if (title && saved.title !== null && title.value === saved.title) title.value = '';
    if (desc && saved.description !== null && desc.value === saved.description) desc.value = '';
    resetSummaryUndo();
    toast('Summary undone — the body is back as it was', 'success');
  };

  window.app.summarizeBody = async function() {
    const btn = bodyBtn();
    const text = readBody();
    if (!text || !text.trim()) {
      toast('Nothing to summarize — the body is empty', 'info');
      return;
    }
    // The form this summary is for. A model call takes seconds, long enough
    // to cancel, save, or open another note; the result must then not land
    // in whatever form happens to be open.
    const guid = window.app._editingGuid ? window.app._editingGuid() : '';

    // Announced as well as relabelled: the footer button can be scrolled out of
    // view or simply not where the eye is after a click, and this door is the
    // one that REPLACES text the user wrote. Being told it started is what
    // makes the replacement, when it lands, an expected event.
    toast('Summarizing the note body…', 'info');
    busy(btn, true, 'Summarizing…');
    const res = await requestSummary(text);
    busy(btn, false);
    if (!res) return;

    if (!guid || !window.app._editingGuid || window.app._editingGuid() !== guid) {
      toast('Summary dropped — the note it was for is no longer open', 'info');
      return;
    }

    // Kept for "Undo summary". Read now, not when the request went out, so
    // anything typed during the wait comes back too.
    const before = readBody();

    // The body is REPLACED — that is the request — but the note on disk is
    // untouched until Save, Cancel still walks away from all of it (asking
    // first, as for any unsaved edit), and Undo summary puts the old body
    // back. The toast says so, because a replaced body is the one change here
    // the user did not watch happen.
    writeBody(res.body);

    // Title and description are only FILLED IN, never overwritten: a title the
    // user typed is their own words, and this request was only about condensing
    // the text. Same rule as gn-clip.sh's -t and the TUI's applySummary.
    const filled = [];
    const title = document.getElementById('edit-title');
    const desc = document.getElementById('edit-description');
    if (title && !title.value.trim() && res.title) { title.value = res.title; filled.push('title'); }
    if (desc && !desc.value.trim() && res.description) { desc.value = res.description; filled.push('description'); }

    undoState = {
      guid: guid,
      body: before,
      summary: res.body,
      title: filled.includes('title') ? title.value : null,
      description: filled.includes('description') ? desc.value : null
    };
    if (undoBtn()) undoBtn().style.display = '';

    const suffix = filled.length ? ' (' + filled.join(' and ') + ' filled in)' : '';
    toast('Body replaced with the summary' + suffix + ' — Save to keep it, or Undo summary to go back', 'success');
  };

  // ============================================
  // Wiring
  // ============================================

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', probeAvailability);
  } else {
    probeAvailability();
  }
})();
