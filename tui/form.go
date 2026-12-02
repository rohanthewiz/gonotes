package tui

import (
	"strconv"
	"strings"

	"gonotes/models"
	"gonotes/summarize"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// formScreen creates a new note or edits an existing one.
//
// Field order: Title → Description → Tags → Categories → Private → Body.
// tab/shift+tab cycle focus, ctrl+s saves from anywhere, esc cancels.
//
// The body can be edited two ways:
//   - inline, in the textarea (fine for quick tweaks), or
//   - in $VISUAL/$EDITOR via ctrl+e (tea.ExecProcess suspends the TUI and
//     restores it when the editor exits) — the comfortable path for long
//     markdown notes, and the main convenience win over the web form.
//
// Categories are a comma-separated field rather than a picker: typing a name
// that doesn't exist yet auto-creates the category on save, which makes
// organizing notes a zero-ceremony affair (see syncNoteCategories).
//
// Subcategories ride in the same field, after a slash: "Work/backend, Personal"
// files the note under Work's backend subcategory and under Personal plainly.
// That notation is not invented here — it is what the Markdown frontmatter and
// gn-clip.sh's -c already take (models.ParseCategorySpecs) — and it is why a
// one-line field is enough for a two-level hierarchy. A subcategory typed here
// for the first time is added to the category's definition too, so it shows up
// as a chip in the web UI and a row on the TUI's subcategory screen.
type formScreen struct {
	sess *session

	// editing is nil when creating a new note; otherwise the note being edited.
	editing *models.Note

	title      textinput.Model
	desc       textinput.Model
	tags       textinput.Model
	categories textinput.Model
	body       textarea.Model
	isPrivate  bool

	focus int // 0 title, 1 desc, 2 tags, 3 categories, 4 private toggle, 5 body
	busy  bool

	// summarizing is up while a ctrl+r summary is in flight. Separate from busy
	// on purpose: busy freezes the whole form (a save is writing), whereas a
	// summary leaves every field editable — it only has to stop a second ctrl+r
	// from starting a second model call over text the first one is already
	// condensing.
	summarizing bool

	// ---- Lock state --------------------------------------------------------
	//
	// The form does not TAKE the lock — whoever pushed it did, which is why a
	// blocked edit never reaches this screen at all (see lockedScreen). What
	// the form owns is keeping the lease alive for as long as it is open, and
	// telling the user the moment it stops being theirs.

	// keeper renews the lease in the background. nil for a new note (nothing to
	// lock yet) and after the lease is released or lost.
	keeper *leaseKeeper

	// lostTo is set when the lease is gone: whoever holds it now, or nil if
	// nobody does. Non-nil lostTo OR lockLost true means the banner is up and a
	// save will be refused until the lock is retaken.
	lockLost bool
	lostTo   *models.NoteLock

	// overrideVersion carries a decision made on the stale-write dialog: save
	// again, but against THIS version rather than the one the form loaded. Zero
	// means the ordinary guarded save. It is cleared after one use, so an
	// override never silently applies to a later save.
	overrideVersion int64

	// catsPrefill tracks the async load that fills the Categories field of an
	// existing note. The field's meaning depends on it: once loaded, the field
	// is the note's whole category set and a save replaces the stored links
	// with it; until then an empty field says nothing about the note, and a
	// save must not read it as "no categories". See save() and
	// categorySyncMode.
	catsPrefill catsPrefillState

	// baseline is what the form held the last time its contents matched what is
	// stored — at construction, and again after the async category load fills a
	// field the user never touched. Everything since is unsaved work, and esc
	// asks before dropping it. See dirty().
	baseline formValues
}

// formValues is a comparable snapshot of every editable field. A struct rather
// than a bool flag flipped on keypress because the flag would be wrong in the
// common case that matters most: type a character, delete it, and a flag says
// dirty while the note is byte-for-byte what it was. Comparing values means
// only a real difference can raise the dialog, which is what keeps the dialog
// worth reading.
type formValues struct {
	title      string
	desc       string
	tags       string
	categories string
	body       string
	isPrivate  bool
}

// catsPrefillState is where the Categories prefill stands.
//
//	catsPrefillNone     nothing to load: a new note has no stored links, so
//	                    the field as typed is already the whole set
//	catsPrefillLoading  asked for, not yet answered: saving waits
//	catsPrefillLoaded   the field reflects storage (plus the user's edits)
//	catsPrefillFailed   could not be read: a save keeps every stored link and
//	                    only adds what is typed
type catsPrefillState int

const (
	catsPrefillNone catsPrefillState = iota
	catsPrefillLoading
	catsPrefillLoaded
	catsPrefillFailed
)

const (
	focusTitle = iota
	focusDesc
	focusTags
	focusCats
	focusPrivate
	focusBody
	focusCount
)

func newFormScreen(sess *session, editing *models.Note) *formScreen {
	// bubbles v2 builds each widget's default styles from a hardcoded dark
	// set (its own source calls that out as temporary). v1's AdaptiveColor
	// used to make this automatic, so every constructor now has to re-apply
	// the palette's light/dark answer or a light terminal renders grey text
	// on grey.
	newInput := func(placeholder string, limit int) textinput.Model {
		ti := textinput.New()
		ti.Placeholder = placeholder
		ti.CharLimit = limit
		return ti
	}

	f := &formScreen{
		sess:       sess,
		editing:    editing,
		title:      newInput("note title (required)", 200),
		desc:       newInput("short description", 300),
		tags:       newInput("comma,separated,tags", 300),
		categories: newInput("Work/backend, Personal — created if new", 300),
		body:       textarea.New(),
	}
	f.restyle()
	f.body.Placeholder = "markdown body — ctrl+e opens $EDITOR"
	f.body.CharLimit = 0 // unlimited; notes can be long

	if editing != nil {
		f.title.SetValue(editing.Title)
		f.desc.SetValue(editing.Description.String)
		f.tags.SetValue(editing.Tags.String)
		f.body.SetValue(editing.Body.String)
		f.isPrivate = editing.IsPrivate
	}

	f.title.Focus()
	// Read the baseline back OUT of the widgets rather than off the note that
	// seeded them: a widget is free to normalize what it is given (the textarea
	// does its own line-ending handling), and a baseline that skipped the round
	// trip would report a form as dirty the instant it opened.
	f.baseline = f.values()
	return f
}

// adoptSavedNote makes this form an edit of note, after a save that wrote the
// note and then failed on its categories.
//
//	before                      after
//	editing = nil (a new note)  editing = the note just created
//	editing = v7 of the note    editing = v8, what this save produced
//
// The note's own fields now match storage, so they stop counting as unsaved
// work; the Categories field keeps its old baseline, because that part is
// exactly what did not get saved.
//
// A note created this way holds no lease (a new note has nothing to lock), and
// none is taken here: the form is seconds from either a successful retry or
// being closed, and the version guard covers the gap as it does for any
// unlocked write.
func (s *formScreen) adoptSavedNote(note *models.Note) {
	wasNew := s.editing == nil
	s.editing = note

	cats := s.baseline.categories
	s.baseline = s.values()
	s.baseline.categories = cats

	if wasNew {
		// A note that did not exist a moment ago has no stored links to load,
		// so the field as typed is the whole desired set.
		s.catsPrefill = catsPrefillNone
	}
}

// values snapshots the fields as they stand right now.
func (s *formScreen) values() formValues {
	return formValues{
		title:      s.title.Value(),
		desc:       s.desc.Value(),
		tags:       s.tags.Value(),
		categories: s.categories.Value(),
		body:       s.body.Value(),
		isPrivate:  s.isPrivate,
	}
}

// dirty reports whether there is unsaved work in this form.
func (s *formScreen) dirty() bool { return s.values() != s.baseline }

// prefill seeds a NEW note's fields from something other than the user typing —
// today, a capture from a sibling agent pane (capture.go).
//
// It deliberately does not touch focus. The title it is given is generated, so
// the title field is exactly where the user's first keystroke should land, and
// that is already where a fresh form starts. It is also deliberately separate
// from the `editing` path in newFormScreen: this note does not exist yet, so it
// must save as a create (noteID 0) and must not try to load categories for an
// id that was never assigned.
//
// It also deliberately does NOT move the dirty baseline. Captured text is
// unsaved work that exists nowhere else — losing a pane capture to a stray esc
// is precisely the loss the unsaved-changes dialog is for — so a prefilled form
// counts as dirty from the moment it opens, even though the user typed none of
// it.
func (s *formScreen) prefill(title, tags, body string) {
	s.title.SetValue(title)
	s.tags.SetValue(tags)
	s.body.SetValue(body)
}

// presetCategories fills a NEW note's Categories field with a default the user
// can see and change before saving, in the field's own notation
// ("Work/backend").
//
// Unlike prefill, it DOES move the baseline, for this one field. A default is
// not unsaved work: backing out of a form that holds nothing but a suggested
// category must not stop to ask about losing it.
func (s *formScreen) presetCategories(spec string) {
	if spec == "" {
		return
	}
	s.categories.SetValue(spec)
	s.baseline.categories = s.categories.Value()
}

// summarize is the form's ctrl+r: condense the body that is on screen right
// now. Returns the command, or a status line explaining why there is nothing
// to do.
//
// The body is read from the widget rather than from s.editing, so it covers the
// case the feature is mostly for: a long text pasted into a NEW note, which
// exists nowhere else yet.
func (s *formScreen) summarize() tea.Cmd {
	if s.summarizing {
		return status("Already summarizing…")
	}
	body := s.body.Value()
	if strings.TrimSpace(body) == "" {
		return status("Nothing to summarize — the body is empty")
	}
	s.summarizing = true
	return tea.Batch(
		status("Summarizing "+strconv.Itoa(len(body))+" characters…"),
		summarizeTextCmd(s.sess.store, body, summarizeIntoForm, s),
	)
}

// applySummary writes a finished summary into the form and returns the status
// line describing what it did.
//
// TWO RULES ABOUT WHAT IT TOUCHES:
//
//   - The body is REPLACED. That is the request — "summarize this" means the
//     summary takes its place — and it is safe because nothing here is saved:
//     the note on disk is untouched until ctrl+s, and esc still offers to
//     discard. The status line says so, because a replaced body is exactly the
//     kind of change a user needs to be told about rather than notice.
//   - The title and description are only FILLED IN, never overwritten. A title
//     the user typed is their own words; the generated one was produced by a
//     request that was only about condensing the text. This is the same rule
//     gn-clip.sh -s keeps, where an explicit -t outranks the model's title.
func (s *formScreen) applySummary(res *summarize.Result) string {
	s.body.SetValue(res.Body)

	filled := make([]string, 0, 2)
	if strings.TrimSpace(s.title.Value()) == "" && res.Title != "" {
		s.title.SetValue(res.Title)
		filled = append(filled, "title")
	}
	if strings.TrimSpace(s.desc.Value()) == "" && res.Description != "" {
		s.desc.SetValue(res.Description)
		filled = append(filled, "description")
	}

	msg := "Body replaced with the summary"
	if len(filled) > 0 {
		msg += " (" + strings.Join(filled, " and ") + " filled in)"
	}
	return msg + " — ctrl+s to save, esc to discard"
}

func (s *formScreen) Init() tea.Cmd {
	s.layout()
	cmds := []tea.Cmd{textinput.Blink}
	if s.editing != nil {
		// Prefill the categories field with the note's current assignments.
		s.catsPrefill = catsPrefillLoading
		cmds = append(cmds, loadNoteCategoriesCmd(s.sess.store, s.editing.ID, s.sess.user.GUID))

		// Start the heartbeat. The lease was acquired by whoever pushed this
		// screen — a form that opened at all is a form that holds the note —
		// and from here the only job is keeping it, until save or esc.
		s.keeper = startLeaseKeeper(s.sess.store, s.editing.ID)
		cmds = append(cmds, s.keeper.watch())
	}
	return tea.Batch(cmds...)
}

// restyle applies the palette's current light/dark answer to the five widgets.
// bubbles v2 defaults every widget to a hardcoded dark style set (lipgloss v2
// removed AdaptiveColor, so the widget cannot ask the terminal itself) and
// copies that set in at construction — so this runs once at construction and
// again whenever the palette changes.
func (s *formScreen) restyle() {
	st := textinput.DefaultStyles(pal.Dark)
	for _, ti := range s.inputs() {
		ti.SetStyles(st)
	}
	s.body.SetStyles(textarea.DefaultStyles(pal.Dark))
}

// takingText is unconditional here: every focus position except the private
// checkbox has a text widget under the cursor, and the checkbox is one tab away
// from one. So a ⌘ chord with no ctrl-shaped twin is swallowed on this screen
// rather than translated — see metakeys.go.
func (s *formScreen) takingText() bool { return true }

// inputs returns the four single-line fields in focus order. Having one place
// that enumerates them keeps restyle and layout from drifting apart as fields
// are added.
func (s *formScreen) inputs() []*textinput.Model {
	return []*textinput.Model{&s.title, &s.desc, &s.tags, &s.categories}
}

// layout sizes the inputs to the terminal. The textarea takes all vertical
// space left after the chrome, so bigger terminals give more body room
// automatically.
//
// The chrome height is *measured*, not counted. It used to be `height - 14`,
// derived from a comment tallying "heading(2) + 4 labeled inputs(4*2=8) +
// private(1) + body label(1) + help(2) ≈ 14" — a constant that was wrong the
// moment any of those lines wrapped, and that nothing would have flagged if a
// field were added. Rendering the chrome and asking lipgloss how tall it came
// out is both exact and self-maintaining, and it is cheap: the strings are
// built once per resize, not per frame.
func (s *formScreen) layout() {
	w := s.sess.width - 4
	if w < 20 {
		w = 20
	}
	// v2 made the input width unexported; SetWidth replaces `ti.Width = w`.
	for _, ti := range s.inputs() {
		ti.SetWidth(w)
	}
	s.body.SetWidth(w)

	above, below := s.chrome()
	bodyHeight := s.sess.height - lipgloss.Height(above) - lipgloss.Height(below)
	// A floor rather than a hard requirement: on a terminal too short to hold
	// the chrome the form scrolls off the bottom, which is survivable and
	// recoverable by resizing. A zero-height textarea is neither — it renders
	// nothing and swallows every keystroke typed into it.
	if bodyHeight < minBodyHeight {
		bodyHeight = minBodyHeight
	}
	s.body.SetHeight(bodyHeight)
}

// minBodyHeight is the smallest textarea that is still usable: one line of
// text plus room to see a line above and below it while scrolling.
const minBodyHeight = 3

func (s *formScreen) setFocus(idx int) tea.Cmd {
	s.focus = (idx + focusCount) % focusCount

	s.title.Blur()
	s.desc.Blur()
	s.tags.Blur()
	s.categories.Blur()
	s.body.Blur()

	switch s.focus {
	case focusTitle:
		return s.title.Focus()
	case focusDesc:
		return s.desc.Focus()
	case focusTags:
		return s.tags.Focus()
	case focusCats:
		return s.categories.Focus()
	case focusBody:
		return s.body.Focus()
	}
	return nil // private toggle has no input to focus
}

func (s *formScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {

	case tea.WindowSizeMsg:
		s.layout()
		return s, nil

	case noteCatsLoadedMsg:
		// Prefill in the same notation the field accepts, subcategory selections
		// included: a note filed under Work/backend must come back as
		// "Work/backend", or the first save from this form would quietly drop the
		// subcategory the user never touched.
		//
		// A reply for some other note is not this form's: replies go to whatever
		// screen is on top when they land, and adopting another note's categories
		// here would file this note under them at the next save.
		if s.editing == nil || (msg.noteID != 0 && msg.noteID != s.editing.ID) {
			return s, nil
		}
		if msg.err != nil {
			// The field stays as it is, and from here it means "additions": a
			// save keeps every stored link (see categorySyncMode). Saying so
			// matters, because an empty Categories field on a note that has
			// categories otherwise looks like a fact about the note.
			s.catsPrefill = catsPrefillFailed
			return s, statusErr(msg.err, "Could not load this note's categories; saving will keep them and add any typed here")
		}
		s.catsPrefill = catsPrefillLoaded
		stored := models.FormatCategorySpecCSV(noteCatSpecs(msg.cats))
		if typed := strings.TrimSpace(s.categories.Value()); typed != "" && s.categories.Value() != s.baseline.categories {
			// The user got to the field before the answer did. Their text is kept
			// after the stored set rather than replaced by it: dropping it would
			// lose what they typed, and keeping only it would unfile the note
			// from everything it was already in.
			if stored != "" {
				s.categories.SetValue(stored + ", " + typed)
			}
		} else if stored != "" {
			s.categories.SetValue(stored)
		}
		// What came from storage is not an edit — move the baseline to it.
		// Without this, every edit form would be dirty the moment this message
		// landed, and esc would always stop to ask. (Text the user typed ahead
		// of the answer stays an edit: the baseline is the stored set alone.)
		if stored != "" {
			s.baseline.categories = stored
		}
		return s, nil

	case editorFinishedMsg:
		// Close the host-reported span first, and on BOTH outcomes: an editor
		// that exited with an error is still an editor that is no longer
		// running, and leaving the pane badged "editing" would be worse than
		// never having badged it. openEditorCmd opens the span; see the note
		// there for why the two edges live apart.
		s.sess.cats.idle()
		if msg.err != nil {
			return s, statusErr(msg.err, "External editor")
		}
		s.body.SetValue(strings.TrimRight(msg.body, "\n"))
		return s, status("Body updated from editor — ctrl+s to save")

	case lockLostMsg:
		// The heartbeat stopped succeeding. Raise the banner NOW rather than at
		// save time: the user is presumably still typing, and the difference
		// between finding out here and finding out on ctrl+s is the difference
		// between a decision and a nasty surprise.
		if s.editing == nil || msg.noteID != s.editing.ID {
			return s, nil
		}
		s.keeper = nil
		s.lockLost, s.lostTo = true, msg.lock
		return s, status("Lock lost — ctrl+l to retake before saving")

	case lockAcquiredMsg:
		// The answer to a retake (ctrl+l). Only a success clears the banner; a
		// refusal leaves it up with the current holder's name refreshed, since
		// nothing about the situation improved.
		if s.editing == nil || msg.noteID != s.editing.ID {
			return s, nil
		}
		s.busy = false
		switch {
		case msg.err != nil:
			return s, statusErr(msg.err, "Could not retake the lock")
		case msg.blockedBy != nil:
			s.lostTo = msg.blockedBy
			return s, status("Still held by " + holderLabelOf(msg.blockedBy))
		}
		s.lockLost, s.lostTo = false, nil
		s.keeper = startLeaseKeeper(s.sess.store, s.editing.ID)
		return s, tea.Batch(s.keeper.watch(), status("Lock retaken"))

	case noteSavedMsg:
		s.busy = false
		if msg.err != nil && msg.note != nil {
			// Half a save: the note was written and the category step after it
			// was not. From here on this form is editing THAT note. Without this
			// the form kept no id, so each retry of a new note created another
			// note, and a retry on an existing one named the pre-save version
			// and was refused as stale against the user's own save.
			s.adoptSavedNote(msg.note)
		}
		if msg.err != nil {
			// Two refusals are not failures and must not be reported as one.
			//
			// A LOCKED refusal means the lease moved while the form was open —
			// the banner goes up and the text stays exactly where it is, because
			// the user's next move (retake, or copy the text out) needs it.
			if blocking, ok := lockedBy(msg.err); ok {
				s.lockLost, s.lostTo = true, blocking
				return s, status("Save refused — " + holderLabelOf(blocking) + " holds this note (ctrl+l to retake)")
			}
			// A STALE refusal means both writers were right, so it gets a dialog
			// rather than a message: this is a decision, and the only person who
			// can make it is looking at both versions.
			if stale, ok := staleWrite(msg.err); ok {
				return s, push(newStaleScreen(s.sess, stale, s.adoptTheirs, s.overwriteTheirs))
			}
			if msg.note != nil {
				return s, statusErr(msg.err, "Note saved, but its categories were not updated (ctrl+s retries)")
			}
			return s, statusErr(msg.err, "Save failed")
		}
		// Saved: the lease has done its job, so give the note back rather than
		// making the next session wait out the TTL for a note nobody has open.
		noteID := s.editingID() // 0 for a create, which took no lease
		s.releaseLease()
		return s, tea.Sequence(
			releaseLockCmd(s.sess.store, noteID),
			pop(true),
			status("Saved \""+msg.note.Title+"\""),
		)

	case tea.KeyPressMsg:
		if s.busy {
			return s, nil
		}

		switch {
		case key.Matches(msg, keys.Save):
			return s, s.save()

		case key.Matches(msg, keys.Retake):
			// Only meaningful while the banner is up. Off the banner it is a
			// no-op rather than a second acquire, since a lease this session
			// already holds needs nothing done to it.
			if !s.lockLost || s.editing == nil {
				return s, nil
			}
			s.busy = true
			return s, acquireLockCmd(s.sess.store, s.editing, s.sess.user.GUID, true)

		case key.Matches(msg, keys.Editor):
			return s, openEditorCmd(s.sess.cats, s.body.Value(), s.title.Value())

		case key.Matches(msg, keys.Summarize):
			return s, s.summarize()

		case key.Matches(msg, keys.Back):
			// The guard, and the only place esc is not immediate. A clean form
			// leaves exactly as it always did; a dirty one stops to offer the
			// third answer. See unsavedScreen.
			if s.dirty() {
				return s, push(newUnsavedScreen(s.sess, s.unsavedPrompt(), s.save, s.abandon))
			}
			return s, s.abandon()

		case key.Matches(msg, keys.NextField):
			return s, s.setFocus(s.focus + 1)

		case key.Matches(msg, keys.PrevField):
			return s, s.setFocus(s.focus - 1)

		case key.Matches(msg, keys.Submit):
			// Enter advances through single-line fields (web-form muscle
			// memory), toggles the checkbox, and inside the body falls
			// through to insert a newline.
			if s.focus < focusPrivate {
				return s, s.setFocus(s.focus + 1)
			}
			if s.focus == focusPrivate {
				s.isPrivate = !s.isPrivate
				return s, nil
			}

		case key.Matches(msg, keys.TogglePrivate):
			// Only claim the space bar on the checkbox row; everywhere else it
			// has to reach the focused input as a literal character.
			if s.focus == focusPrivate {
				s.isPrivate = !s.isPrivate
				return s, nil
			}
		}
	}

	// Route remaining messages (typing, paste, cursor blink) to the focused widget.
	var cmd tea.Cmd
	switch s.focus {
	case focusTitle:
		s.title, cmd = s.title.Update(msg)
	case focusDesc:
		s.desc, cmd = s.desc.Update(msg)
	case focusTags:
		s.tags, cmd = s.tags.Update(msg)
	case focusCats:
		s.categories, cmd = s.categories.Update(msg)
	case focusBody:
		s.body, cmd = s.body.Update(msg)
	}
	return s, cmd
}

// abandon leaves the form without saving. It is the plain esc path and also
// the dialog's discard arm, which is why it is a method and not two copies of
// a tea.Sequence: the wording of the departure should not depend on how many
// keys it took to get there.
//
// pop(false) — no refresh. Nothing was written, so there is nothing behind this
// screen that has gone stale.
//
// It also gives the lease back, which is the difference between a note that is
// editable again the instant you press esc and one that stays locked for up to
// models.LockTTL because a colleague changed their mind. Both arms release —
// discarding work is still leaving.
func (s *formScreen) abandon() tea.Cmd {
	noteID := s.editingID()
	s.releaseLease()

	msg := "Edit canceled"
	if s.dirty() {
		msg = "Discarded unsaved changes"
	}
	return tea.Sequence(releaseLockCmd(s.sess.store, noteID), pop(false), status(msg))
}

// releaseLease stops the heartbeat and forgets the lock state. It is the local
// half of letting go; releaseLockCmd is the half that tells the server, and the
// two are always used together.
//
// Safe on a form that never held a lease (a new note), so no caller needs to
// check first.
func (s *formScreen) releaseLease() {
	s.keeper.Stop()
	s.keeper = nil
	s.lockLost, s.lostTo = false, nil
}

// editingID is the note's id, or 0 for a new note — the value releaseLockCmd
// and the lock commands read as "nothing to do".
func (s *formScreen) editingID() int64 {
	if s.editing == nil {
		return 0
	}
	return s.editing.ID
}

// adoptTheirs replaces the form's contents with the note that won a stale-write
// conflict: their text, their version. The user's edits are gone, which is why
// this is never automatic and never the enter key.
//
// The baseline moves with the fields, so the form is immediately clean — what
// is on screen now IS what is stored, and pressing esc should not stop to ask
// about changes the user just chose to abandon.
func (s *formScreen) adoptTheirs(current *models.Note) tea.Cmd {
	if current == nil {
		return status("Nothing to reload")
	}
	s.editing = current
	s.title.SetValue(current.Title)
	s.desc.SetValue(current.Description.String)
	s.tags.SetValue(current.Tags.String)
	s.body.SetValue(current.Body.String)
	s.isPrivate = current.IsPrivate
	s.baseline = s.values()
	s.overrideVersion = 0
	return status("Loaded the other session's version")
}

// overwriteTheirs re-runs the save against the version that beat it, which is
// what makes the second attempt land. The user has seen the other version and
// decided their own text should win.
//
// It re-reads the fields rather than replaying the earlier attempt, so anything
// typed while the dialog was up is included — the alternative would silently
// save a snapshot older than what is on screen.
func (s *formScreen) overwriteTheirs(current *models.Note) tea.Cmd {
	if current == nil {
		return status("Nothing to overwrite")
	}
	// Adopt their version number ONLY — not their text. The guard is satisfied
	// because the form now names the version it is overwriting, which is the
	// honest description of what the user just asked for.
	s.overrideVersion = current.Version
	if s.editing != nil {
		s.editing.Version = current.Version
	}
	return s.save()
}

// unsavedPrompt names the thing at risk. A new note has no title of its own to
// quote yet — and may have no title at all — so it is described rather than
// named.
func (s *formScreen) unsavedPrompt() string {
	if s.editing != nil {
		return "Unsaved changes to \"" + s.editing.Title + "\"."
	}
	if t := strings.TrimSpace(s.title.Value()); t != "" {
		return "\"" + t + "\" has not been saved."
	}
	return "This new note has not been saved."
}

func (s *formScreen) save() tea.Cmd {
	title := strings.TrimSpace(s.title.Value())
	if title == "" {
		return status("Title is required")
	}
	// The banner says saving is blocked, and now it is (N-080): the save
	// would be refused by the lock anyway, after a round trip, with a less
	// useful message. ctrl+l retakes the lock, and the save then goes ahead.
	if s.lockLost {
		return status("Lock lost — ctrl+l to retake it, then save; your text is kept")
	}

	// What the Categories field means for this save depends on whether it was
	// ever filled from storage (see catsPrefillState). While the answer is
	// still on its way the save waits: saving now would have to guess between
	// "replace" (wrong if the note has categories the field does not show yet)
	// and "add only" (wrong if the user is deliberately clearing them), and the
	// wait is the length of one local read or one HTTP round trip.
	catMode := categoriesReplace
	switch s.catsPrefill {
	case catsPrefillLoading:
		return status("This note's categories are still loading; try the save again in a moment")
	case catsPrefillFailed:
		catMode = categoriesAddOnly
	}

	// Optional fields become nil pointers when empty so the DB stores NULL
	// rather than empty strings.
	strPtr := func(v string) *string {
		v = strings.TrimSpace(v)
		if v == "" {
			return nil
		}
		return &v
	}

	body := s.body.Value()
	input := models.NoteInput{
		Title:       title,
		Description: strPtr(s.desc.Value()),
		Body:        strPtr(body),
		Tags:        strPtr(s.tags.Value()),
		IsPrivate:   s.isPrivate,
	}

	var noteID int64
	if s.editing != nil {
		noteID = s.editing.ID
		// UpdateNote overwrites all fields, so carry the flag through
		// unchanged — the form intentionally has no flag control (flagging
		// is a one-key action on the list/detail screens).
		input.IsFlagged = s.editing.IsFlagged

		// Name the version this edit was built on. This is the backstop the
		// lock cannot be: a lease can expire, be stolen, or never have been
		// taken by whatever else writes to these notes, and none of those may
		// end in the user's text overwriting somebody else's without anyone
		// noticing. If the stored version has moved, the save is refused and
		// the stale dialog puts the choice where it belongs.
		//
		// overrideVersion is the one-shot exception, set by that dialog's
		// "overwrite" arm. It is consumed here so it can never leak into a
		// later save.
		input.ExpectedVersion = s.editing.Version
		if s.overrideVersion != 0 {
			input.ExpectedVersion = s.overrideVersion
			s.overrideVersion = 0
		}
	}

	// Deliberately NOT reported to the cats host as a working span, unlike the
	// external editor. cats turns a working→idle edge into a "finished" toast
	// and a phone push, so a span is a claim that the user might reasonably
	// have walked away during it. A save is one bytdb write, or one POST — it
	// resolves faster than the badge would render, and pushing a notification
	// for it is how a channel earns being muted. The editor, where the user is
	// in another program for as long as they like, is the span that qualifies.
	s.busy = true
	return saveNoteCmd(s.sess.store, noteID, input, s.categories.Value(), catMode, s.sess.user.GUID)
}

// chrome renders everything drawn around the body textarea: above is the
// heading and the labeled fields, below is the help/busy line.
//
// Split out of View so layout() can measure it. Neither half carries a
// trailing newline — View joins with them — so lipgloss.Height on each returns
// exactly the lines it will occupy, and the two heights plus the textarea's
// add up to the whole screen.
func (s *formScreen) chrome() (above, below string) {
	var b strings.Builder

	heading := "New note"
	if s.editing != nil {
		heading = "Edit: " + s.editing.Title
	}
	b.WriteString(appTitleStyle.Render(heading))
	b.WriteString("\n\n")

	writeField := func(idx int, label string, view string) {
		style := labelStyle
		if s.focus == idx {
			style = labelFocusedStyle
		}
		b.WriteString(style.Render(label) + " " + view + "\n")
	}

	writeField(focusTitle, "Title      ", s.title.View())
	writeField(focusDesc, "Description", s.desc.View())
	writeField(focusTags, "Tags       ", s.tags.View())
	writeField(focusCats, "Categories ", s.categories.View())

	check := "[ ]"
	if s.isPrivate {
		check = "[x]"
	}
	privLabel := labelStyle
	if s.focus == focusPrivate {
		privLabel = labelFocusedStyle
	}
	b.WriteString(privLabel.Render("Private    ") + " " + check +
		dimStyle.Render("  (encrypted at rest when a key is configured)") + "\n")

	bodyLabel := labelStyle
	if s.focus == focusBody {
		bodyLabel = labelFocusedStyle
	}
	b.WriteString(bodyLabel.Render("Body"))

	if s.busy {
		below = dimStyle.Render("Saving...")
	} else {
		below = renderHelp(keys.formHelp()...)
	}

	// The lock banner goes BELOW, next to the help line, rather than above with
	// the heading. It is a warning about what the next ctrl+s will do, so it
	// belongs where the eye goes when reaching for ctrl+s — and putting it above
	// would reflow every field on screen the moment it appeared, moving the
	// cursor's surroundings out from under someone mid-sentence.
	if s.lockLost {
		below = s.lockBanner() + "\n" + below
	}
	return b.String(), below
}

// lockBanner is the one line that says this form can no longer save.
func (s *formScreen) lockBanner() string {
	who := "another session"
	if s.lostTo != nil {
		who = holderLabelOf(s.lostTo)
	}
	h := keys.Retake.Help()
	return errorTextStyle.Render("⚠ lock lost to "+who+" — your text is safe, but saving is blocked") +
		helpStyle.Render("  "+h.Key+" "+h.Desc)
}

func (s *formScreen) View() string {
	above, below := s.chrome()
	return above + "\n" + s.body.View() + "\n" + below
}

var _ screen = (*formScreen)(nil)
var _ restyler = (*formScreen)(nil)
