package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"gonotes/models"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Sync, in the terminal.
//
// GoNotes no longer syncs in the background by default (see
// models/sync_config.go). Something therefore has to ask, and in a terminal
// that is this file. It is three small pieces:
//
//	syncState    what this process last heard about the sync clock, polled
//	             on a timer and read by the browse list's banner.
//	syncScreen   the dialog: sync now, compact and sync, or not yet. It is
//	             the same screen whether the user opened it (S), the clock
//	             raised it (due), or they tried to leave with changes still
//	             on this machine (quitting) — only the question at the top
//	             and the shape of the "no" answer differ.
//	commands     the store calls, as tea.Cmds, since every one of them is a
//	             network round trip in HTTP mode.
//
// The whole feature is invisible on an installation with no hub configured:
// SyncStatus answers nil there, syncState reports itself unconfigured, and
// neither the banner nor the quit guard ever appears.

// ---- State -----------------------------------------------------------------

// syncState is the session's copy of the sync clock. It is mutated in exactly
// one place — the root's Update, on a syncStatusMsg — for the same reason the
// cats state is: the poll that produces it runs on a command goroutine, and a
// screen reading it mid-render must never see a half-written struct.
type syncState struct {
	// status is nil until the first poll answers, and stays nil forever on an
	// installation with no sync configured.
	status *models.SyncClientStatus

	// polling guards against starting a second timer. The poll is kicked off
	// on login, and a re-login (or a second loggedInMsg) must not double it.
	polling bool

	// asked records that the due prompt has already been raised in this
	// session. The banner keeps showing while a sync is owed, but the dialog
	// is not thrown in front of the user again and again — being asked twice
	// is how a prompt becomes a nag.
	asked bool
}

// configured reports whether this installation syncs at all. Everything the
// TUI shows about sync is gated on it.
func (s *syncState) configured() bool {
	return s != nil && s.status != nil && s.status.Enabled
}

// due reports that the clock says it is time to ask.
func (s *syncState) due() bool {
	return s.configured() && s.status.Due
}

// pending is how many local changes have not reached the hub.
func (s *syncState) pending() int {
	if !s.configured() {
		return 0
	}
	return s.status.Pending
}

// needsAttention is how many items sync parked for a person (it gave up
// landing them). Zero when sync is not configured.
func (s *syncState) needsAttention() int {
	if !s.configured() {
		return 0
	}
	return s.status.NeedsAttention
}

// banner is the one line the browse list shows about sync, or "" when there is
// nothing worth saying. It leads with the count because that is the part that
// answers "does this matter to me right now".
//
// Two conditions raise it, in this order:
//
//	due              the overdue summary (which names parked items too),
//	                 and the key that syncs
//	parked items     only what did not land, and the key that reviews it
//
// The second exists because a parked item is not tied to the clock. In auto
// mode nothing is ever "due", and in prompt mode a sync that has just run
// leaves the clock quiet for hours; either way, an item that sync gave up on
// would otherwise go unmentioned until the next prompt, which in auto mode
// is never. It stays up until the item syncs or is dismissed, which is the
// point: dismissing is how a person says "seen it".
func (s *syncState) banner() string {
	if s.due() {
		return "⟲ " + s.overdueSummary() + " — " + keys.Sync.Help().Key + " to sync"
	}
	if s.needsAttention() > 0 {
		return "⚠ " + attentionPhrase(s.status) + " — " + keys.Sync.Help().Key + " to review"
	}
	return ""
}

// overdueSummary phrases the state in the two terms a person actually holds:
// how much is waiting, and how long it has been.
func (s *syncState) overdueSummary() string {
	if !s.configured() {
		return "sync is not configured"
	}
	parts := []string{}
	if n := s.status.Pending; n > 0 {
		parts = append(parts, plural(n, "change", "changes")+" not synced")
	}
	if s.status.LastSync == nil {
		parts = append(parts, "never synced with the hub")
	} else if ago := time.Since(*s.status.LastSync); ago > time.Minute {
		parts = append(parts, "last synced "+humanAge(ago)+" ago")
	}
	parts = append(parts, syncProblems(s.status)...)
	if len(parts) == 0 {
		return "sync is due"
	}
	return strings.Join(parts, ", ")
}

// syncProblems words what sync has not managed to land, for both sentences a
// person reads (the banner's summary and the line after a sync). A cycle
// with any of these still counts as a success, so these phrases are the only
// sign of them on screen; the reasons are in the log and in the status.
//
// A change the hub refused but sync then repaired (by resending the item in
// full) is not mentioned: it landed. What is left is what is still in
// flight, and what needs a person:
//
//	PushRetrying     the hub refused for now; sent again next sync
//	PullRetrying     a change from the hub could not be saved here; pulled again
//	NeedsAttention   sync gave up; named by title when there is only one
func syncProblems(st *models.SyncClientStatus) []string {
	if st == nil {
		return nil
	}
	var parts []string
	if n := st.PushRetrying; n > 0 {
		parts = append(parts, plural(n, "item was", "items were")+" refused by the hub and will be sent again")
	}
	if n := st.PullRetrying; n > 0 {
		parts = append(parts, plural(n, "change", "changes")+" from the hub could not be saved and will be pulled again")
	}
	if st.NeedsAttention > 0 {
		parts = append(parts, attentionPhrase(st))
	}
	return parts
}

// attentionPhrase words the parked items for a sentence: the one item by its
// title when that is all there is and it has one, otherwise a count. Shared
// by the summaries above and the banner's attention-only form, so the two
// cannot describe the same state in different words.
func attentionPhrase(st *models.SyncClientStatus) string {
	n := st.NeedsAttention
	if n == 1 && len(st.Attention) == 1 && st.Attention[0].Title != "" {
		return strconv.Quote(st.Attention[0].Title) + " could not be synced"
	}
	return plural(n, "item", "items") + " could not be synced"
}

// plural renders a count with the right noun. Small enough to inline and
// repeated often enough here that inlining it would be the noisier choice.
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// humanAge renders an elapsed time at the coarsest useful unit, in words. The
// question the reader is answering is "is this stale enough to act on", and no
// answer to that needs seconds once it is past an hour.
//
// Separate from locked.go's humanDuration, which is Go's own duration
// formatting truncated to one unit ("5h0m0s"). That reads correctly beside a
// lock holder's name and badly in the middle of a sentence, which is where
// this one lives.
func humanAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "moments"
	case d < time.Hour:
		return plural(int(d.Minutes()), "minute", "minutes")
	case d < 24*time.Hour:
		return plural(int(d.Hours()), "hour", "hours")
	default:
		return plural(int(d.Hours()/24), "day", "days")
	}
}

// ---- Messages and commands -------------------------------------------------

// syncStatusMsg carries a poll result to the root. err is kept rather than
// surfaced: a hub that cannot be reached is the normal state of a laptop on a
// train, and a status bar reporting it every minute would be noise.
type syncStatusMsg struct {
	status *models.SyncClientStatus
	err    error
}

// backupStatusMsg carries a backup poll (N-085): nil status means nothing
// to show (no access, or the read failed, which is not worth a message).
type backupStatusMsg struct{ status *models.BackupStatus }

func backupStatusCmd(st Store) tea.Cmd {
	return func() tea.Msg {
		status, err := st.BackupStatus()
		if err != nil {
			return backupStatusMsg{}
		}
		return backupStatusMsg{status: status}
	}
}

// syncTickMsg is the poll timer.
type syncTickMsg struct{}

// syncDoneMsg reports the outcome of a cycle the user asked for.
type syncDoneMsg struct {
	status   *models.SyncClientStatus
	compact  bool // the cycle was asked to compact on the way
	quitting bool // the user asked to sync AND leave
	err      error
}

// compactDoneMsg reports a compaction run on its own.
type compactDoneMsg struct {
	result *models.CompactionResult
	err    error
}

// syncPollInterval is how often the TUI re-reads the clock. A minute is far
// finer than the two-hour prompt interval it is watching for, and coarse
// enough that in HTTP mode it is one request per minute rather than a stream.
const syncPollInterval = time.Minute

// syncIdlePollInterval is the rate for an installation that has answered "no
// sync here". Most GoNotes installations are a single machine with no hub, and
// a request a minute forever to be told that again is the wrong price for a
// feature that is not in use.
//
// It backs off rather than stopping, because the answer is not quite
// immutable: in HTTP mode the server could be restarted with sync configured
// while this TUI stays open. Fifteen minutes finds that without anyone
// noticing the polling.
const syncIdlePollInterval = 15 * time.Minute

// syncStatusCmd reads the sync clock.
func syncStatusCmd(st Store) tea.Cmd {
	return func() tea.Msg {
		status, err := st.SyncStatus()
		return syncStatusMsg{status: status, err: err}
	}
}

// syncTickCmd schedules the next poll, at the rate the current state deserves.
func syncTickCmd(interval time.Duration) tea.Cmd {
	return tea.Tick(interval, func(time.Time) tea.Msg { return syncTickMsg{} })
}

// pollInterval is how soon this state wants to be looked at again.
func (s *syncState) pollInterval() time.Duration {
	if s.configured() {
		return syncPollInterval
	}
	return syncIdlePollInterval
}

// syncNowCmd runs a cycle, optionally compacting first. quitting is carried
// through untouched so the reply knows whether the user is still here.
func syncNowCmd(st Store, compact, quitting bool) tea.Cmd {
	return func() tea.Msg {
		status, err := st.SyncNow(compact)
		return syncDoneMsg{status: status, compact: compact, quitting: quitting, err: err}
	}
}

// snoozeSyncCmd defers the prompt without syncing.
func snoozeSyncCmd(st Store) tea.Cmd {
	return func() tea.Msg {
		status, err := st.SnoozeSync()
		return syncStatusMsg{status: status, err: err}
	}
}

// compactCmd collapses the pending change log without syncing.
func compactCmd(st Store) tea.Cmd {
	return func() tea.Msg {
		res, err := st.CompactChanges()
		return compactDoneMsg{result: res, err: err}
	}
}

// ---- The dialog ------------------------------------------------------------

// syncPurpose is why the dialog is on screen. It decides the question and what
// the escape hatch does — nothing else about the screen changes.
type syncPurpose int

const (
	// syncAsked: the user pressed S. Cancelling leaves everything as it was.
	syncAsked syncPurpose = iota
	// syncDue: the clock reached the prompt interval. Cancelling defers.
	syncDue
	// syncQuitting: the user is leaving with changes still here. Cancelling
	// stays in the app; the third answer leaves without syncing.
	syncQuitting
)

// syncScreen is the modal that asks. Like the unsaved-changes dialog it is a
// three-way question rather than a yes/no, and for the same reason: "sync" and
// "don't sync" leave out the answer the user most often wants when the log has
// been piling up for a day, which is "sync, but pack it down first".
//
//	     S, or the clock, or q with changes pending
//	                     │
//	           ┌─────────▼──────────┐
//	           │  sync now?         │
//	           └──┬────────┬────────┘
//	s ────────────┘        │        └──────────── esc / q
//	sync now               │        later, or leave without syncing
//	                       c
//	               compact, then sync
type syncScreen struct {
	sess    *session
	purpose syncPurpose

	// busy is set while a cycle is in flight. The dialog stays up rather than
	// popping, because a sync is the one thing here that takes long enough to
	// need saying so — and because popping would put the result on a screen
	// that never asked.
	busy bool
	note string // in-dialog progress or error line
}

func newSyncScreen(sess *session, purpose syncPurpose) *syncScreen {
	return &syncScreen{sess: sess, purpose: purpose}
}

func (s *syncScreen) Init() tea.Cmd { return nil }

func (s *syncScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case syncDoneMsg:
		s.busy = false
		if msg.err != nil {
			// Staying on the dialog with the error in it is deliberate: the
			// user asked for something that did not happen, and if they were
			// quitting, the choice they made is no longer available to make.
			s.note = "Sync failed: " + msg.err.Error()
			return s, nil
		}
		if msg.quitting {
			return s, tea.Quit
		}
		// Three things follow a completed cycle, and each is here for its own
		// reason:
		//
		//	pop(true)     a pull can have brought notes in, so the list under
		//	              this dialog is stale the moment the cycle finishes.
		//	syncStatusMsg the clock has moved. Without this the banner would
		//	              keep saying "sync is due" until the next poll — up to
		//	              a minute of the UI contradicting what just happened.
		//	status(...)   what it achieved, in the bottom line.
		return s, tea.Batch(
			pop(true),
			func() tea.Msg { return syncStatusMsg{status: msg.status} },
			status(syncSuccessLine(msg)),
		)

	case compactDoneMsg:
		s.busy = false
		if msg.err != nil {
			s.note = "Compaction failed: " + msg.err.Error()
			return s, nil
		}
		s.note = compactionLine(msg.result)
		return s, nil

	case tea.KeyPressMsg:
		if s.busy {
			return s, nil // every answer is already given; wait for the reply
		}
		switch {
		case key.Matches(msg, keys.SyncGo):
			s.busy = true
			s.note = "Syncing…"
			return s, syncNowCmd(s.sess.store, false, s.purpose == syncQuitting)

		case key.Matches(msg, keys.SyncCompact):
			s.busy = true
			s.note = "Compacting, then syncing…"
			return s, syncNowCmd(s.sess.store, true, s.purpose == syncQuitting)

		case key.Matches(msg, keys.SyncCompactOnly):
			s.busy = true
			s.note = "Compacting…"
			return s, compactCmd(s.sess.store)

		case key.Matches(msg, keys.SyncReview):
			// Pushed over this dialog rather than replacing it: the review is
			// a detour, and coming back (esc) should find the question still
			// asked, with its own esc meaning what it meant before.
			if s.sess.sync.needsAttention() > 0 {
				return s, push(newSyncAttentionScreen(s.sess))
			}

		case key.Matches(msg, keys.SyncQuitAnyway):
			// Only the quit dialog offers this, and it has to say so to the
			// process's exit path as well as to itself — otherwise the exit
			// cycle would sync the very changes the user just declined to.
			//
			// The decline is recorded INLINE rather than as a command paired
			// with tea.Quit. A command is a goroutine, and the one thing that
			// must be true before the program stops is precisely this: a
			// decline that lost the race would be a user answering "no" and
			// being synced anyway. It costs nothing to do here — the local
			// store sets a flag, the HTTP store does nothing at all.
			if s.purpose == syncQuitting {
				_ = s.sess.store.DeclineExitSync()
				return s, tea.Quit
			}

		case key.Matches(msg, keys.SyncLater):
			// "Later" defers the clock; cancelling a dialog the user opened
			// themselves does not, because they were not being asked.
			//
			// Batch rather than Sequence: closing the dialog and telling the
			// server to stop asking are independent — one is a stack pop, the
			// other a round trip — and sequencing them would make the dialog
			// linger on screen for the length of a network call that has
			// nothing to say.
			if s.purpose == syncAsked {
				return s, pop(false)
			}
			return s, tea.Batch(pop(false), snoozeSyncCmd(s.sess.store))
		}
	}
	return s, nil
}

// syncSuccessLine says what a completed cycle achieved, in the status bar.
func syncSuccessLine(msg syncDoneMsg) string {
	line := "Synced with the hub"
	if msg.compact {
		line = "Compacted and synced with the hub"
	}
	if msg.status != nil && msg.status.Pending > 0 {
		// A cycle pushes in batches, so a very long backlog can survive one
		// run. Saying so beats a "Synced" that leaves the banner up.
		line += " — " + plural(msg.status.Pending, "change", "changes") + " still queued"
	}
	if problems := syncProblems(msg.status); len(problems) > 0 {
		// "Synced" alone would be untrue for what did not land.
		line += " — " + strings.Join(problems, ", ")
	}
	return line
}

// compactionLine reports a compaction in terms of what it removed rather than
// what it wrote: "12 changes packed into 3" is the sentence a person can check
// against the count they were just shown.
func compactionLine(res *models.CompactionResult) string {
	if res == nil || res.Removed() <= 0 {
		return "Nothing to compact — every pending change is already the only one for its note"
	}
	return fmt.Sprintf("Packed %d pending changes into %d", res.ChangesBefore, res.ChangesAfter)
}

func (s *syncScreen) View() string {
	var b strings.Builder
	b.WriteString(s.question())
	b.WriteString("\n\n")

	review := s.sess.sync.needsAttention() > 0
	if review {
		b.WriteString(attentionPreview(s.sess.sync.status))
		b.WriteString("\n\n")
	}

	if s.note != "" {
		b.WriteString(helpStyle.Render(s.note))
		b.WriteString("\n\n")
	}

	// The answer row is generated from the same bindings the switch matches,
	// for the reason keymap.go exists: a footer that names a key the dispatch
	// no longer honors is a lie the compiler cannot catch.
	var row strings.Builder
	for i, bind := range keys.syncHelp(s.purpose, review) {
		if i > 0 {
			row.WriteString(helpStyle.Render("   "))
		}
		h := bind.Help()
		keyStyle := lipgloss.NewStyle().Bold(true)
		// "Quit anyway" is the answer that leaves changes behind, so it takes
		// the same error color the delete dialog gives its "yes" — the
		// asymmetry the other dialogs use, pointed at whichever answer loses
		// something.
		if s.purpose == syncQuitting && bind.Help().Key == keys.SyncQuitAnyway.Help().Key {
			keyStyle = errorTextStyle.Bold(true)
		}
		row.WriteString(keyStyle.Render(h.Key) + helpStyle.Render(" "+h.Desc))
	}
	b.WriteString(row.String())

	box := dialogBoxStyle.Render(b.String())
	return lipgloss.Place(s.sess.width, s.sess.height, lipgloss.Center, lipgloss.Center, box)
}

// attentionPreviewRows is how many parked items the sync dialog names before
// it says "and N more". Three is enough to recognise what is wrong without
// turning a three-way question into a report; the review screen has the rest.
const attentionPreviewRows = 3

// attentionPreview names the first few parked items under the dialog's
// question, one line each: what the item is and which way it failed. It reads
// from the status (whose Attention holds the first few already), so opening
// the dialog costs no extra round trip; the review screen fetches the full
// list.
func attentionPreview(st *models.SyncClientStatus) string {
	var b strings.Builder
	b.WriteString(labelFocusedStyle.Render("Could not be synced:"))
	shown := 0
	for _, is := range st.Attention {
		if shown == attentionPreviewRows {
			break
		}
		b.WriteString("\n  • " + issueLabel(is) + helpStyle.Render(" — "+issueDirectionText(is)))
		shown++
	}
	if more := st.NeedsAttention - shown; more > 0 {
		b.WriteString("\n" + helpStyle.Render("  …and "+plural(more, "more item", "more items")))
	}
	return b.String()
}

// question is the line at the top: what happened, and what is at stake.
func (s *syncScreen) question() string {
	summary := s.sess.sync.overdueSummary()
	switch s.purpose {
	case syncQuitting:
		return "Leaving GoNotes — " + summary + "."
	case syncDue:
		return "Sync is due — " + summary + "."
	default:
		return "Sync with the hub — " + summary + "."
	}
}
