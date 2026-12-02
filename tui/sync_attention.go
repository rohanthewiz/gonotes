package tui

import (
	"strings"
	"time"

	"gonotes/models"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// The review list for items sync gave up on.
//
// When a change will not land and cannot be repaired (models/sync_issues.go),
// sync parks the item in the "attention" state and stops trying. Nothing more
// happens to it automatically, so a person has to see it, look at the note,
// and say they have dealt with it. The status names only a count (or one
// title); this screen is the whole list, with each item's reason, a way into
// the note, and the dismissal.
//
//	sync dialog ──a──► review list ──enter──► note (detail screen)
//	                     │   ▲
//	                     d   └── reloaded after each dismissal; popped once
//	                     │       a dismissal leaves it empty
//	                     ▼
//	             server clears the row (both directions of the item)
//	                     D ──► confirm ──► every row cleared
//
// It is reached only through the sync dialog (S from the list), never
// straight from browse: browse has no free key that says "attention", and the
// banner already names S when anything is parked.
//
// Dismissing changes no note on either side; it only stops sync reporting the
// item. That is why a single dismissal has no confirm, and why the screen
// says so in its header rather than leaving it to be guessed.

// ---- Messages and commands -------------------------------------------------

// syncAttentionMsg carries the full list (or why it could not be read).
type syncAttentionMsg struct {
	items []models.SyncIssue
	err   error
}

// syncDismissedMsg reports a dismissal. label is what was dismissed, worded
// for the status line ("" when it was every item).
type syncDismissedMsg struct {
	status *models.SyncClientStatus
	label  string
	err    error
}

// attentionNoteMsg is the note an "open" asked for. A nil note with no error
// means it is not here (deleted since the list was read, or not the user's).
type attentionNoteMsg struct {
	note *models.Note
	err  error
}

func listSyncAttentionCmd(st Store) tea.Cmd {
	return func() tea.Msg {
		items, err := st.SyncAttention()
		return syncAttentionMsg{items: items, err: err}
	}
}

// dismissSyncAttentionCmd clears one item, or every item when entityType and
// entityGUID are both empty.
func dismissSyncAttentionCmd(st Store, entityType, entityGUID, label string) tea.Cmd {
	return func() tea.Msg {
		status, err := st.DismissSyncAttention(entityType, entityGUID)
		return syncDismissedMsg{status: status, label: label, err: err}
	}
}

// openAttentionNoteCmd fetches the note to open. Fetched fresh by id rather
// than taken from the browse list, because the review screen does not hold
// the list, and because the point of opening it is to see it as it is now.
func openAttentionNoteCmd(st Store, noteID int64, userGUID string) tea.Cmd {
	return func() tea.Msg {
		note, err := st.GetNoteByID(noteID, userGUID)
		return attentionNoteMsg{note: note, err: err}
	}
}

// ---- Wording ---------------------------------------------------------------
//
// Shared with the sync dialog's preview (attentionPreview), so an item reads
// the same in both places.

// issueLabel names an item: a note by its quoted title, a category with the
// word "category" in front, and either one that is not on this machine (never
// created here, or deleted since) by the start of its GUID, which is the only
// handle left and the one the server log uses.
func issueLabel(is models.SyncIssue) string {
	switch {
	case is.Title != "" && is.EntityType == "category":
		return "category " + quoteTitle(is.Title)
	case is.Title != "":
		return quoteTitle(is.Title)
	}
	short := is.EntityGUID
	if len(short) > 8 {
		short = short[:8] + "…"
	}
	if is.EntityType == "category" {
		return "a category not on this machine (" + short + ")"
	}
	return "a note not on this machine (" + short + ")"
}

// quoteTitle puts typographic quotes round a title. Not strconv.Quote, which
// the one-line summaries use: that escapes non-ASCII, and a title in a list
// is for reading, not for parsing.
func quoteTitle(t string) string {
	return "“" + t + "”"
}

// issueDirectionText says which way an item failed, in terms of what the
// user has lost: their edit is not on the hub, or the hub's edit is not here.
func issueDirectionText(is models.SyncIssue) string {
	if is.Direction == models.SyncIssuePull {
		return "a change from the hub was not saved here"
	}
	return "your change did not reach the hub"
}

// ---- The screen ------------------------------------------------------------

type syncAttentionScreen struct {
	sess   *session
	items  []models.SyncIssue
	cursor int

	// loaded is false until the first list arrives, so the screen can say
	// "Loading…" instead of claiming the list is empty.
	loaded bool
	// busy is set while a dismissal or a note fetch is in flight; keys other
	// than esc wait for it, so a double "d" cannot dismiss the row that slid
	// up into the cursor after the first.
	busy bool
	// dismissed records that this visit has dismissed something. When a
	// reload after a dismissal comes back empty, the screen pops itself:
	// there is nothing left to review, and an empty dialog is a dead end.
	dismissed bool
	// note is an in-dialog error line (a failed load, dismissal or open).
	note string
}

func newSyncAttentionScreen(sess *session) *syncAttentionScreen {
	return &syncAttentionScreen{sess: sess}
}

func (s *syncAttentionScreen) Init() tea.Cmd {
	return listSyncAttentionCmd(s.sess.store)
}

// refresh is called when a screen above this one pops with refresh set (the
// note form after a save, by way of the detail screen). Saving a parked note
// can send it again and clear it, so the list is re-read.
func (s *syncAttentionScreen) refresh() tea.Cmd {
	return listSyncAttentionCmd(s.sess.store)
}

// selected is the highlighted item, or nil when the list is empty.
func (s *syncAttentionScreen) selected() *models.SyncIssue {
	if s.cursor < 0 || s.cursor >= len(s.items) {
		return nil
	}
	return &s.items[s.cursor]
}

// openable reports whether enter does anything on the highlighted row: only a
// note that exists here has an id to open it by.
func (s *syncAttentionScreen) openable() bool {
	is := s.selected()
	return is != nil && is.EntityType == "note" && is.NoteID > 0
}

func (s *syncAttentionScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case syncAttentionMsg:
		s.busy = false
		if msg.err != nil {
			s.note = "Could not read the list: " + errReason(msg.err)
			return s, nil
		}
		s.loaded = true
		s.items = msg.items
		// Keep the cursor on the same position rather than resetting it: after
		// a dismissal the next item slides up into place, which is the one the
		// user is most likely to look at next.
		if s.cursor >= len(s.items) {
			s.cursor = len(s.items) - 1
		}
		if s.cursor < 0 {
			s.cursor = 0
		}
		if len(s.items) == 0 && s.dismissed {
			return s, tea.Batch(pop(false), status("Nothing left that sync could not land"))
		}
		return s, nil

	case syncDismissedMsg:
		s.busy = false
		if msg.err != nil {
			s.note = "Dismiss failed: " + errReason(msg.err)
			return s, nil
		}
		s.dismissed = true
		s.note = ""
		line := "Dismissed " + msg.label
		if msg.label == "" {
			line = "Dismissed every item sync could not land"
		}
		cmds := []tea.Cmd{listSyncAttentionCmd(s.sess.store), status(line)}
		// The status after the dismissal goes to the root, which owns
		// syncState, so the banner and the dialog underneath stop counting the
		// item now rather than at the next minute's poll.
		if msg.status != nil {
			st := msg.status
			cmds = append(cmds, func() tea.Msg { return syncStatusMsg{status: st} })
		}
		return s, tea.Batch(cmds...)

	case attentionNoteMsg:
		s.busy = false
		if msg.err != nil {
			s.note = "Could not open the note: " + errReason(msg.err)
			return s, nil
		}
		if msg.note == nil {
			s.note = "That note is no longer on this machine"
			return s, nil
		}
		s.note = ""
		return s, push(newDetailScreen(s.sess, *msg.note))

	case tea.KeyPressMsg:
		if key.Matches(msg, keys.Back) {
			return s, pop(false)
		}
		if s.busy {
			return s, nil
		}
		switch {
		case key.Matches(msg, keys.Move):
			if len(s.items) == 0 {
				return s, nil
			}
			// Wraps at both ends, as the agent picker does: on a short list
			// that is quicker than walking back.
			if msg.Code == tea.KeyUp {
				s.cursor--
			} else {
				s.cursor++
			}
			if s.cursor < 0 {
				s.cursor = len(s.items) - 1
			}
			if s.cursor >= len(s.items) {
				s.cursor = 0
			}
			s.note = ""

		case key.Matches(msg, keys.Open):
			is := s.selected()
			if is == nil {
				return s, nil
			}
			if !s.openable() {
				// Say why rather than doing nothing: the row is still worth
				// dismissing once the user has decided it does not matter.
				if is.EntityType == "category" {
					s.note = "Only notes open from here; check the category from the list's categories screen"
				} else {
					s.note = "That note is not on this machine, so there is nothing to open"
				}
				return s, nil
			}
			s.busy = true
			return s, openAttentionNoteCmd(s.sess.store, is.NoteID, s.sess.user.GUID)

		case key.Matches(msg, keys.Dismiss):
			is := s.selected()
			if is == nil {
				return s, nil
			}
			s.busy = true
			return s, dismissSyncAttentionCmd(s.sess.store, is.EntityType, is.EntityGUID, issueLabel(*is))

		case key.Matches(msg, keys.DismissAll):
			if len(s.items) == 0 {
				return s, nil
			}
			// The confirm pops itself before running the dismissal, so the
			// reply lands here, on top, as a single dismissal's does.
			return s, push(newConfirmScreen(s.sess,
				"Dismiss all "+plural(len(s.items), "item", "items")+" sync could not land?\n"+
					helpStyle.Render("Your notes are not changed; sync only stops reporting them."),
				dismissSyncAttentionCmd(s.sess.store, "", "", "")))
		}
	}
	return s, nil
}

// attentionRowLines is how many lines one item takes in the list: its label,
// then which way it failed and when.
const attentionRowLines = 2

// attentionChrome is the dialog's fixed height outside the item rows: border
// and padding (4), title and blank (2), explanation and blank (2), the
// highlighted item's reason (up to attentionReasonLines, plus a blank), an
// error line and blank (2), the scroll hint (1), and the footer (1).
const (
	attentionReasonLines = 4
	attentionChrome      = 4 + 2 + 2 + attentionReasonLines + 1 + 2 + 1 + 1
)

// width is the dialog's inner width: wide enough for a long reason to wrap
// into a few readable lines, capped so it does not sprawl on a wide terminal,
// and never wider than the terminal minus the box's border and padding (8).
func (s *syncAttentionScreen) width() int {
	return max(30, min(76, s.sess.width-8))
}

// window returns the slice of items to draw, keeping the cursor in view.
// Items beyond the terminal's height are scrolled rather than cut, because
// the whole reason this screen exists is that a list was being cut short.
func (s *syncAttentionScreen) window() (start, end int) {
	fit := max(1, (s.sess.height-attentionChrome)/attentionRowLines)
	if len(s.items) <= fit {
		return 0, len(s.items)
	}
	start = min(max(0, s.cursor-fit/2), len(s.items)-fit)
	return start, start + fit
}

func (s *syncAttentionScreen) View() string {
	w := s.width()
	var b strings.Builder

	title := "Items sync could not land"
	if s.loaded {
		title += " (" + plural(len(s.items), "item", "items") + ")"
	}
	b.WriteString(labelFocusedStyle.Render(title) + "\n\n")
	b.WriteString(lipgloss.NewStyle().Width(w).Foreground(colorSubtle).Render(
		"Sync stopped trying these. Open a note to check it, then dismiss it. "+
			"Dismissing changes nothing in your notes.") + "\n\n")

	switch {
	case !s.loaded && s.note == "":
		b.WriteString(helpStyle.Render("Loading…") + "\n")
	case s.loaded && len(s.items) == 0:
		b.WriteString(helpStyle.Render("Nothing needs attention.") + "\n")
	default:
		start, end := s.window()
		for i := start; i < end; i++ {
			b.WriteString(s.row(i, s.items[i], w) + "\n")
		}
		if start > 0 || end < len(s.items) {
			b.WriteString(helpStyle.Render("  "+itoa(s.cursor+1)+" of "+itoa(len(s.items))) + "\n")
		}
		if is := s.selected(); is != nil && is.Reason != "" {
			reason := lipgloss.NewStyle().Width(w).Render("Why: " + is.Reason)
			b.WriteString("\n" + dimStyle.Render(clipLines(reason, attentionReasonLines)) + "\n")
		}
	}

	if s.note != "" {
		b.WriteString("\n" + errorTextStyle.Render(truncate(s.note, w)) + "\n")
	}

	b.WriteString("\n" + renderHelp(keys.syncAttentionHelp(s.openable())...))

	box := dialogBoxStyle.Render(b.String())
	return lipgloss.Place(s.sess.width, s.sess.height, lipgloss.Center, lipgloss.Center, box)
}

// row renders one item over two lines: its label, and below it which way it
// failed and how long ago. The highlighted row is a continuous bar across the
// dialog's width, as in the agent picker, so it reads as one selection rather
// than two highlighted strings.
func (s *syncAttentionScreen) row(i int, is models.SyncIssue, w int) string {
	label := truncate(issueLabel(is), w-2)
	detail := truncate(issueDirectionText(is)+" · "+humanAge(time.Since(is.UpdatedAt))+" ago", w-4)

	top := lipgloss.NewStyle().Width(w)
	bottom := lipgloss.NewStyle().Width(w)
	if i == s.cursor {
		top = top.Background(colorSel).Foreground(colorFg).Bold(true)
		bottom = bottom.Background(colorSel).Foreground(colorFg)
	} else {
		bottom = bottom.Foreground(colorSubtle)
	}
	return top.Render("  "+label) + "\n" + bottom.Render("    "+detail)
}

// clipLines keeps the first n lines of an already-wrapped block, ending the
// last kept line with an ellipsis when anything was dropped. Reasons are Go
// error chains and can run long; the full text is in the server log.
func clipLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	lines = lines[:n]
	lines[n-1] = strings.TrimRight(lines[n-1], " ") + "…"
	return strings.Join(lines, "\n")
}

var (
	_ screen    = (*syncAttentionScreen)(nil)
	_ refresher = (*syncAttentionScreen)(nil)
)
