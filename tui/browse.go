package tui

import (
	"regexp"
	"strings"

	"gonotes/models"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// browseScreen is the home screen: the user's notes in a filterable list, with
// a markdown preview beside it when the terminal is wide enough.
//
// Search & filtering (two complementary mechanisms):
//   - "/" activates bubbles/list's built-in fuzzy filter, which we point at
//     title + tags + description + a slice of the body (see FilterValue), so
//     typing "/duck" finds notes that merely mention DuckDB in passing.
//   - "c" opens the category screen; picking a category narrows the list to
//     that category's notes (server-side via the join table). esc clears it.
//
// The two compose: you can filter by category first, then "/" within it.
//
// Layout:
//
//	width < 100                    width >= 100
//	┌──────────────────┐           ┌───────────┬──────────────────┐
//	│ list (full)      │           │ list ~40% │ markdown preview │
//	└──────────────────┘           └───────────┴──────────────────┘
//
// The preview costs nothing extra to populate — loadNotesCmd already returns
// full bodies, because the fuzzy filter searches them — so the wide layout is
// purely a rendering decision, made per frame from the current width.
type browseScreen struct {
	sess *session
	list list.Model

	// loadGen counts list loads; each reply carries the generation it was
	// asked under, and only the newest is applied (see reloadNotes).
	loadGen int

	// refilterSelect is set while a reload under an applied "/" filter waits
	// for the list's re-filter (FilterMatchesMsg): the note to select again
	// once it lands, and that pagination must be recomputed (N-079).
	refilterPending bool
	refilterSelect  int64

	// catFilter is the active category filter; nil means "all notes".
	catFilter *models.Category
	// subFilter narrows catFilter to the notes carrying ALL of these
	// subcategories (or ANY of them — see subMatch). Only ever non-empty
	// alongside catFilter, and cleared one step before it by esc — a
	// subcategory is a refinement of a category, so backing out of it should
	// land on the category rather than on everything.
	subFilter []string
	// subMatch is how subFilter's names combine. It travels with subFilter
	// (set from the same message, cleared by the same esc) so a later pick of
	// one subcategory can never inherit an OR left over from an earlier pick.
	subMatch models.SubcategoryMatch

	// queryFilter is the advanced-search query in force, or "" for none. It is
	// a THIRD way of loading this list, alongside "all notes" and the category
	// filter, and it wins over both — a query names its own conditions, and
	// silently intersecting it with a category picked five minutes ago would
	// answer a question nobody asked. See reloadNotes and query.go.
	//
	// The query lives here rather than on the query screen because the query
	// screen is transient: it pops the moment enter is pressed, and what
	// survives is a list showing its results. Holding the text here is also
	// what lets ":" reopen the screen with the current query already in it.
	queryFilter string

	// listWidth is the list's width under the current layout: the full
	// terminal when narrow, a fraction of it when the preview pane is showing.
	// Zero until the first layout.
	listWidth int
	// previewWidth is the preview pane's total width including its rule and
	// gutter, or 0 when the layout is narrow — which is also the "is the
	// preview showing" test.
	previewWidth int
	// paneHeight is the height the list and preview get: the session height,
	// less the full-width help footer in the wide layout.
	paneHeight int

	// clicks turns two clicks on one row into "open that note". See mouse.go.
	clicks clickTracker

	// locks is who is editing what right now, keyed by note id, refreshed
	// alongside the notes. It drives the ✎ badge and nothing else — pressing
	// "e" always asks the server rather than trusting this map, because it is a
	// snapshot and the answer that matters is the one at the moment of asking.
	locks map[int64]models.NoteLock
}

// widePaneMin is the terminal width at which the preview pane appears. Below
// it the list alone would be squeezed under ~60 columns, which is where note
// titles start truncating badly; a preview bought at that price is a bad trade.
const widePaneMin = 100

// listWidthFraction is the share of a wide terminal given to the list. Titles
// and dates fit comfortably at 40% of 100 columns, and prose reads better with
// the larger half.
const listWidthFraction = 0.4

// noteItem adapts a models.Note to the list.Item interface.
//
// heldBy is the label of the session editing this note right now, or "" — the
// list's one piece of state that is not the note itself. It rides on the item
// rather than being looked up at render time because Title() is called once per
// visible row per frame, and a map lookup per row per frame for a badge that
// changes every few minutes is work spent for nothing.
type noteItem struct {
	note   models.Note
	heldBy string
	// filterValue is FilterValue computed once (newNoteItem); "" falls back
	// to building it on the call.
	filterValue string
}

func (i noteItem) Title() string {
	var prefix strings.Builder
	if i.note.IsFlagged {
		prefix.WriteString(flaggedStyle.Render("⚑ "))
	}
	if i.note.IsPrivate {
		prefix.WriteString(privateStyle.Render("🔒 "))
	}
	// A pencil, not a padlock: 🔒 already means "private" on this row and would
	// say two different things in the same column. The badge answers "can I
	// edit this right now", which is a different question from "is this secret".
	if i.heldBy != "" {
		prefix.WriteString(errorTextStyle.Render("✎ "))
	}
	return prefix.String() + i.note.Title
}

func (i noteItem) Description() string {
	// Prefer the explicit description; fall back to the body's first line so
	// every row gives a hint of its content.
	desc := i.note.Description.String
	if desc == "" && i.note.Body.Valid {
		desc = firstLine(i.note.Body.String)
	}
	date := i.note.UpdatedAt.Format("2006-01-02")
	if tags := i.note.Tags.String; tags != "" {
		return dimStyle.Render(date+"  #"+tags) + "  " + desc
	}
	return dimStyle.Render(date) + "  " + desc
}

// filterBodyRunes caps how much of a note body feeds the filter. The cap keeps
// matching fast with hundreds of long notes while still making "/" a genuine
// content search rather than a title search.
const filterBodyRunes = 2000

// filterSep divides the two halves of a FilterValue, which notesFilter searches
// by different rules. A NUL is used because it is the one byte that cannot
// occur in a note: titles, tags and bodies all come back from the store as Go
// strings holding user-typed text, and no keyboard, paste or markdown import
// produces one — so the split can never land in the middle of real content.
const filterSep = "\x00"

// FilterValue feeds the filter, in two parts: the note's short fields, then a
// capped slice of its body, separated by filterSep. notesFilter splits them
// back apart; nothing else reads this string.
//
// The cap is applied in runes, not bytes. Slicing a UTF-8 string at a byte
// offset can land mid-rune, and the resulting invalid byte would flow into
// bubbles' matcher — which normalizes and compares runes, so a note whose
// 2000th byte falls inside a multi-byte character would match slightly
// differently than the same note one character shorter. Rare and silent, which
// is precisely why it is worth not having.
//
// It is computed once per item (newNoteItem), not per call: bubbles asks every
// item for it on every keystroke of the filter prompt, and building it meant
// slicing every body by runes and, in notesFilter, lowercasing every body,
// each time (N-075). The body half is stored lowercased and without embedded
// images (data: URIs, long runs of base64 that are not text and gave false
// hits on short terms), which is all notesFilter's substring search needs.
func (i noteItem) FilterValue() string {
	if i.filterValue != "" {
		return i.filterValue
	}
	return noteFilterValue(i.note)
}

// noteFilterValue builds a note's FilterValue; see FilterValue.
func noteFilterValue(n models.Note) string {
	body := strings.ToLower(dataURIRe.ReplaceAllString(truncateRunes(n.Body.String, filterBodyRunes), " "))
	return n.Title + " " + n.Tags.String + " " + n.Description.String + filterSep + body
}

// dataURIRe matches an embedded image (a base64 data: URI).
var dataURIRe = regexp.MustCompile(`(?i)data:[a-z]+/[a-z0-9.+-]+;base64,[a-z0-9+/=]+`)

// newNoteItem builds a list row with its filter text computed once.
func newNoteItem(n models.Note, heldBy string) noteItem {
	return noteItem{note: n, heldBy: heldBy, filterValue: noteFilterValue(n)}
}

// notesFilter is the note list's filter, replacing bubbles' DefaultFilter.
//
// WHY THE DEFAULT DOES NOT WORK HERE. DefaultFilter is sahilm/fuzzy, which
// matches a SUBSEQUENCE: "apm" matches any haystack containing an a, later a p,
// later an m. That is a good rule for a list of short titles and a useless one
// the moment 2000 characters of prose are in the haystack, because a few
// hundred words of English contain nearly every short query as a subsequence.
// Measured on five realistic notes, "apm", "cats" and "meal" each matched all
// five, and "disk" matched four — a filter that filters nothing, which is
// exactly what "the filter doesn't work" looks like from the outside.
//
// THE SPLIT RULE. Fuzzy stays where it earns its keep (title, tags,
// description — short strings where typo tolerance and abbreviations like
// "dtflw" are the point), and the body is searched as a plain case-insensitive
// substring, every whitespace-separated token having to appear. So "/duck"
// still finds a note that merely mentions DuckDB in passing, while "/apm" no
// longer drags in every note that happens to contain those three letters in
// that order.
//
// MATCHED INDEXES COME FROM THE HEAD ONLY, and that is a fix in itself. The
// list delegate applies them to the item's TITLE to underline the matched
// characters; DefaultFilter returned offsets into the whole FilterValue, so a
// match deep in a body underlined arbitrary letters of an unrelated title. A
// body hit now reports no indexes, which renders as no underline.
func notesFilter(term string, targets []string) []list.Rank {
	heads := make([]string, len(targets))
	bodies := make([]string, len(targets))
	for i, t := range targets {
		head, body, _ := strings.Cut(t, filterSep)
		heads[i], bodies[i] = head, body
	}

	// The head pass is the default behavior, unchanged — including whatever it
	// does with an empty term, which is why this is delegated rather than
	// reimplemented.
	ranks := list.DefaultFilter(term, heads)

	fields := strings.Fields(term)
	if len(fields) == 0 {
		return ranks
	}

	matched := make(map[int]bool, len(ranks))
	for _, r := range ranks {
		matched[r.Index] = true
	}

	// Body hits are appended after the fuzzy ones rather than merged into the
	// ranking: a title match is a stronger signal than a mention buried in a
	// body, and DefaultFilter's scores are not on a scale this could join.
	for i, body := range bodies {
		if matched[i] || !containsAllFold(body, fields) {
			continue
		}
		ranks = append(ranks, list.Rank{Index: i})
	}
	return ranks
}

// containsAllFold reports whether every token appears in s, case-insensitively.
//
// All tokens rather than any: multi-word queries narrow, which is what a second
// word is typed for. Order is not required — "release checklist" finds a note
// that says "checklist for the release" — a search box is not a phrase query.
//
// s is the FilterValue's body half, already lowercased once per note
// (noteFilterValue), so only the tokens are lowered here.
func containsAllFold(s string, tokens []string) bool {
	lower := s
	for _, tok := range tokens {
		if !strings.Contains(lower, strings.ToLower(tok)) {
			return false
		}
	}
	return true
}

// truncateRunes returns at most n runes of s, cutting on a character boundary.
// Unlike truncate() in tui.go it appends no ellipsis — this is for machine
// consumption, where a stray "…" would be one more token to match against.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		// A string of n bytes can hold at most n runes, so this is a safe fast
		// path that skips the conversion for the common short-body case.
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	// Strip a leading markdown heading marker so the preview reads cleanly.
	return strings.TrimSpace(strings.TrimLeft(s, "# "))
}

// newListDelegate builds the shared row renderer used by both list screens
// (notes and categories), accented with the app's primary color.
//
// The explicit NewDefaultItemStyles(pal.Dark) is not cosmetic bookkeeping.
// list.NewDefaultDelegate() in bubbles v2 hardcodes the dark style set — its
// own source marks that "XXX ... temporarily" — because lipgloss v2 removed
// AdaptiveColor and the widget has no way to ask the terminal itself. Without
// this, a light-background terminal loses the row contrast v1 gave for free.
func newListDelegate() list.DefaultDelegate {
	delegate := list.NewDefaultDelegate()
	delegate.Styles = list.NewDefaultItemStyles(pal.Dark)
	delegate.Styles.SelectedTitle = delegate.Styles.SelectedTitle.
		Foreground(colorPrimary).BorderLeftForeground(colorPrimary).
		Background(colorSel)
	delegate.Styles.SelectedDesc = delegate.Styles.SelectedDesc.
		Foreground(colorSubtle).BorderLeftForeground(colorPrimary).
		Background(colorSel)
	return delegate
}

// applyListStyles restyles a list.Model in place from the current palette.
// Shared by both list screens and called again on a palette change: everything
// it touches was copied into the model at construction and cannot see the new
// colors on its own.
//
// list.Model.Help is easy to miss — it is a nested help.Model with its own
// style set, hardcoded dark by the same v2 constructor pattern, and it draws
// the footer on every frame.
func applyListStyles(l *list.Model) {
	l.SetDelegate(newListDelegate())
	l.Styles = list.DefaultStyles(pal.Dark)
	l.Styles.Title = appTitleStyle
	l.Help.Styles = help.DefaultStyles(pal.Dark)
}

func newBrowseScreen(sess *session) *browseScreen {
	l := list.New([]list.Item{}, newListDelegate(), sess.width, sess.height)
	l.Title = "GoNotes"
	// Only the note list swaps the matcher out. The category list keeps
	// DefaultFilter, which is the right tool there: its FilterValue is a bare
	// category name, exactly the short haystack fuzzy matching is good at.
	l.Filter = notesFilter
	applyListStyles(&l)
	l.SetShowStatusBar(true)
	l.SetStatusBarItemName("note", "notes")
	// We own quit ("q") and back ("esc") semantics; the widget must not
	// intercept them for its own quit behavior.
	l.DisableQuitKeybindings()
	// Surface our custom actions inside the list's built-in help footer, fed
	// from the same keymap the Update switch dispatches on so the footer can
	// never advertise a key that no longer works.
	l.AdditionalShortHelpKeys = func() []key.Binding { return keys.browseHelp() }
	// "?" shows the full help; it listed only the widget's keys before
	// (N-081). Every app key the screen handles, Capture aside (it is
	// deliberately unadvertised; see captureHint).
	l.AdditionalFullHelpKeys = func() []key.Binding { return keys.browseFullHelp() }

	return &browseScreen{sess: sess, list: l}
}

func (s *browseScreen) Init() tea.Cmd {
	s.list.Title = s.title() // before the first paint, not on the first load
	s.layout()
	return s.refresh()
}

// filingSpec is where the list is looking, in the note form's category
// notation ("Work/backend"), or "" when it isn't narrowed to a category. A
// query outranks the category filter in reloadNotes, so while one is in force
// there is no single place the list is "in", and this answers "".
//
// The spec ignores subMatch: filing a note under every subcategory of an OR
// filter still puts it in the list (it carries at least one), so the same
// spec serves both modes.
func (s *browseScreen) filingSpec() string {
	if s.queryFilter != "" || s.catFilter == nil {
		return ""
	}
	return models.FormatCategorySpec(s.catFilter.Name, s.subFilter)
}

// title is the list's heading: the app name, the active category filter, and
// the mode badge.
//
// The badge is here rather than in a startup message because it answers "which
// notes are these" — a question that stays asked. It is empty for the ordinary
// local launch, so the common case reads exactly as it always has, and an
// unusual one (a server, a second data directory) is labelled for as long as it
// lasts. See Mode in tui.go.
func (s *browseScreen) title() string {
	t := "GoNotes"
	// A query owns the list outright, so it is what the title says. Truncated,
	// because a query can be longer than the heading has room for and the
	// beginning is the part that identifies it.
	if s.queryFilter != "" {
		return t + " — " + truncateRunes(s.queryFilter, 60)
	}
	if s.catFilter != nil {
		// The same notation the form field takes, so "Work/backend" in the title
		// is a string the user could type back into a note to file it here.
		t += " — " + models.FormatCategorySpec(s.catFilter.Name, s.subFilter) +
			subMatchSuffix(s.subFilter, s.subMatch)
	}
	if b := s.sess.mode.Badge; b != "" {
		t += " · " + b
	}
	return t
}

// layout splits the terminal between the list and the preview pane. Called on
// init and on every resize; the result is read by View.
func (s *browseScreen) layout() {
	if s.sess.width < widePaneMin {
		s.listWidth = s.sess.width
		s.previewWidth = 0
	} else {
		s.listWidth = int(float64(s.sess.width) * listWidthFraction)
		s.previewWidth = s.sess.width - s.listWidth
	}
	// In the wide layout the help footer spans the whole width under both
	// panes (footerView). Drawn inside the list, as before, it was cut to
	// the list's width and lost most of the app's keys (N-081). Narrow, the
	// list's own footer already has the full width.
	if s.previewWidth > 0 {
		s.list.SetShowHelp(false)
		s.paneHeight = max(1, s.sess.height-lipgloss.Height(s.footerView()))
	} else {
		s.list.SetShowHelp(true)
		s.paneHeight = s.sess.height
	}
	s.list.SetSize(s.listWidth, s.paneHeight)
}

// footerView is the help line (or, after "?", the full help) at the full
// terminal width, built from the list's own help model so it lists the same
// keys the list's footer would: the widget's and the app's.
func (s *browseScreen) footerView() string {
	h := s.list.Help // a copy: the width set here is the footer's alone
	h.SetWidth(s.sess.width)
	return h.View(s.list)
}

// restyle rebuilds everything the list copied in at construction. The markdown
// preview needs no attention: its cache is keyed on the palette generation, so
// a palette change orphans the old entries automatically.
func (s *browseScreen) restyle() {
	applyListStyles(&s.list)
}

// takingText is true only while the fuzzy filter prompt is up — the one state
// in which this screen's unmodified keys are characters rather than note
// actions. It is the same condition Update checks before its own switch, and it
// is what stops ⌘F from typing an "f" into a half-typed search. See metakeys.go.
func (s *browseScreen) takingText() bool {
	return s.list.FilterState() == list.Filtering
}

// refresh reloads the list honoring the active category filter. Also called
// by the root when a pushed screen (form/detail/confirm) pops with changes.
// refresh reloads the notes AND the lock badges. The two travel together
// because a stale badge is worse than no badge: "nobody is editing this" is a
// claim, and one held over from a minute ago is a claim that walks the user
// into a contention dialog they were told not to expect.
func (s *browseScreen) refresh() tea.Cmd {
	return tea.Batch(s.reloadNotes(), loadLocksCmd(s.sess.store, s.sess.user.GUID))
}

// heldBy names the session editing a note, or "" when nobody is.
//
// This session's OWN lease reads as unheld. A form that is open right now holds
// a lock on the note behind it, and badging that row would tell the user
// somebody is editing a note they are editing themselves.
func (s *browseScreen) heldBy(noteID int64) string {
	l, ok := s.locks[noteID]
	if !ok || l.Holder.SessionID == sessionIdentity().SessionID {
		return ""
	}
	return holderLabelOf(&l)
}

// applyLockBadges re-stamps the badge on every row without reloading the notes.
// Locks change on their own schedule — somebody else opens a note, somebody
// else saves — so the badges have to be able to move independently of the list
// they sit on.
func (s *browseScreen) applyLockBadges() tea.Cmd {
	items := s.list.Items()
	updated := make([]list.Item, 0, len(items))
	for _, it := range items {
		ni, ok := it.(noteItem)
		if !ok {
			updated = append(updated, it)
			continue
		}
		ni.heldBy = s.heldBy(ni.note.ID)
		updated = append(updated, ni)
	}
	return s.list.SetItems(updated)
}

// subMatchSuffix marks an OR subcategory filter in a heading. The category
// notation ("Work/backend/api") has no way to say "any of", and it reads as
// AND because that is what it means in the form field, so OR needs a marker
// of its own. Nothing is added for AND, or for a single subcategory, where
// the two rules give the same answer — the common case reads as it always has.
func subMatchSuffix(subs []string, match models.SubcategoryMatch) string {
	if match != models.MatchAnySubcategory || len(subs) < 2 {
		return ""
	}
	return " (any)"
}

// reloadNotes asks for the list under the current filter, stamped with a new
// generation (N-078). Replies are routed to this screen by the root wherever
// it sits in the stack: they used to go to whichever screen was on top, so a
// load that finished after `n` opened a form was dropped and the list stayed
// empty. And two loads in flight (a filter typed quickly, a save landing) can
// finish in either order, so a reply older than the newest asked is ignored.
func (s *browseScreen) reloadNotes() tea.Cmd {
	s.loadGen++
	gen := s.loadGen
	load := s.loadNotesForFilter()
	return func() tea.Msg {
		msg := load()
		if nl, ok := msg.(notesLoadedMsg); ok {
			nl.gen = gen
			return nl
		}
		return msg
	}
}

// loadNotesForFilter is the load command for the current filter, unstamped.
func (s *browseScreen) loadNotesForFilter() tea.Cmd {
	// A query supersedes the category filter rather than composing with it.
	// Routing it through the same notesLoadedMsg as every other load is what
	// makes a query result an ordinary list: the preview pane, the lock badges,
	// "/" within the results, edit, delete and duplicate all keep working with
	// no second code path.
	if s.queryFilter != "" {
		return runQueryCmd(s.sess.store, s.queryFilter, s.sess.user.GUID)
	}
	if s.catFilter != nil {
		if len(s.subFilter) > 0 {
			// The subcategory filter is name-keyed rather than id-keyed; see
			// Store.GetCategorySubcategoryNotes for why that is the only door.
			return loadCategorySubNotesCmd(s.sess.store,
				s.catFilter.Name, s.subFilter, s.subMatch, s.sess.user.GUID)
		}
		return loadCategoryNotesCmd(s.sess.store, s.catFilter.ID, s.sess.user.GUID)
	}
	return loadNotesCmd(s.sess.store, s.sess.user.GUID)
}

// selectNoteByID moves the cursor to the note with this id among the rows on
// show, paging as needed; a note no longer listed leaves the cursor alone.
func (s *browseScreen) selectNoteByID(id int64) {
	if id == 0 {
		return
	}
	for i, it := range s.list.VisibleItems() {
		if ni, ok := it.(noteItem); ok && ni.note.ID == id {
			s.list.Select(i)
			return
		}
	}
}

func (s *browseScreen) selectedNote() *models.Note {
	if item, ok := s.list.SelectedItem().(noteItem); ok {
		return &item.note
	}
	return nil
}

func (s *browseScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {

	case tea.WindowSizeMsg:
		s.layout()
		return s, nil

	case notesLoadedMsg:
		if msg.gen != 0 && msg.gen != s.loadGen {
			return s, nil // an older load finished after a newer one was asked
		}
		if msg.err != nil {
			return s, statusErr(msg.err, "Failed to load notes")
		}
		items := make([]list.Item, 0, len(msg.notes))
		for _, n := range msg.notes {
			items = append(items, newNoteItem(n, s.heldBy(n.ID)))
		}
		s.list.Title = s.title()

		// Keep the selection on the same note across the reload, by id: a
		// save or a flag reloads the list, and the cursor should not jump.
		var keep int64
		if n := s.selectedNote(); n != nil {
			keep = n.ID
		}
		cmd := s.list.SetItems(items)
		if s.list.FilterState() == list.Unfiltered {
			s.selectNoteByID(keep)
			return s, cmd
		}
		// Under an applied "/" filter, SetItems has emptied the filtered set
		// and paginated that (one page, cursor at the top); the matches come
		// back asynchronously in a FilterMatchesMsg, which does not paginate
		// again. So both are finished there. (bubbles v2 list; N-079.)
		s.refilterPending = true
		s.refilterSelect = keep
		return s, cmd

	case list.FilterMatchesMsg:
		var cmd tea.Cmd
		s.list, cmd = s.list.Update(msg)
		if s.refilterPending {
			s.refilterPending = false
			// SetSize is the list's public way to paginate again.
			s.list.SetSize(s.list.Width(), s.list.Height())
			s.selectNoteByID(s.refilterSelect)
		}
		return s, cmd

	case locksLoadedMsg:
		// A failure here is deliberately silent. The badge is a convenience;
		// the lock itself is enforced at acquire time and again at write time,
		// so a missing badge costs the user one extra dialog and nothing else.
		// A red status line for it would train them to ignore red status lines.
		if msg.err != nil {
			return s, nil
		}
		s.locks = msg.locks
		return s, s.applyLockBadges()

	case lockAcquiredMsg:
		// The reply to pressing "e". Three outcomes, and only one of them opens
		// a form — which is the entire point of asking before opening.
		switch {
		case msg.err != nil:
			return s, statusErr(msg.err, "Could not open for editing")
		case msg.blockedBy != nil:
			// Read-only from here means the ordinary detail view: it shows the
			// whole note and has never been able to write.
			note := *msg.note
			return s, push(newLockedScreen(s.sess, msg.note, msg.blockedBy,
				func() tea.Cmd { return push(newDetailScreen(s.sess, note)) }))
		default:
			return s, push(newFormScreen(s.sess, msg.note))
		}

	case queryRanMsg:
		// The query screen has already popped and handed its result down. The
		// notes are adopted directly rather than triggering a reload: the query
		// has just been run, and running it twice would show the same list a
		// beat later while also doubling the work on a hub.
		if msg.err != nil {
			return s, statusErr(msg.err, "Query failed")
		}
		s.queryFilter = msg.query
		// An empty query is how the query screen says "clear the filter", which
		// falls back to whatever category filter was in force before it.
		if msg.query == "" {
			s.list.Title = s.title()
			return s, s.refresh()
		}
		items := make([]list.Item, 0, len(msg.notes))
		for _, n := range msg.notes {
			items = append(items, newNoteItem(n, s.heldBy(n.ID)))
		}
		s.list.Title = s.title()
		return s, tea.Batch(
			s.list.SetItems(items),
			status(queryResultSummary(len(msg.notes))),
		)

	case categoryPickedMsg:
		s.catFilter = msg.cat
		// Both filters are set from the one message: a pick either replaces the
		// pair or clears it, and a subcategory left over from a previous pick
		// would silently narrow the new category (or, with no category, narrow
		// nothing while claiming to).
		s.subFilter = msg.subs
		s.subMatch = msg.match
		if msg.cat == nil {
			s.subFilter = nil
			s.subMatch = models.MatchAllSubcategories
		}
		// A category pick also retires any query, because a query outranks the
		// category filter in reloadNotes — leaving it in place would make the
		// pick appear to do nothing at all, which is the worst of the three
		// possible behaviors. The user asked for this category; they can ask
		// for the query again with ":".
		s.queryFilter = ""
		return s, s.refresh()

	case flagToggledMsg:
		if msg.err != nil {
			return s, statusErr(msg.err, "Failed to toggle flag")
		}
		return s, s.refresh()

	case noteDeletedMsg:
		if msg.err != nil {
			return s, statusErr(msg.err, "Delete failed")
		}
		return s, tea.Batch(s.refresh(), status("Note deleted"))

	case noteDuplicatedMsg:
		// The list reloads either way: an error here can still have left a copy
		// behind (a category that would not attach), and a list that does not
		// show it would be the second wrong thing to happen. Which of the two
		// failures happened is read off the note, not off the error text —
		// serr's wrap message is context for the log, not part of Error().
		if msg.err != nil {
			return s, tea.Batch(s.refresh(), statusErr(msg.err, duplicateErrContext(msg.note)))
		}
		return s, tea.Batch(s.refresh(), status("Duplicated as \""+msg.note.Title+"\""))

	case tea.MouseWheelMsg:
		// Only over the list: the preview pane renders a fixed block rather than
		// a viewport, so there is nothing on that side to scroll, and rolling
		// the wheel there must not move the selection out from under the note
		// the user is reading.
		if s.overList(msg.X) && wheelList(&s.list, msg) {
			return s, nil
		}
		return s, nil

	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft || !s.overList(msg.X) {
			return s, nil
		}
		idx, ok := listRowAt(&s.list, msg.Y)
		if !ok {
			return s, nil
		}
		// Select on the first click, open on the second. Selecting on every
		// click (rather than only when the row changes) is what makes the
		// preview follow the pointer, and it is also what a double-click's first
		// half has to do for the second half to open the right note.
		s.list.Select(idx)
		if s.clicks.double(idx) {
			if n := s.selectedNote(); n != nil {
				return s, push(newDetailScreen(s.sess, *n))
			}
		}
		return s, nil

	case tea.KeyPressMsg:
		// While the fuzzy filter prompt is active, every key belongs to it.
		if s.list.FilterState() == list.Filtering {
			break
		}

		switch {
		case key.Matches(msg, keys.Quit):
			return s, s.leave()

		case key.Matches(msg, keys.Back):
			// esc peels back UI state one layer at a time, narrowest first:
			// applied fuzzy filter, then the subcategory, then the category, and
			// nothing at the home state. Dropping the subcategory and the category
			// together would make "Work/backend" one esc away from every note the
			// user owns, which is a longer fall than the key implies.
			if s.list.FilterState() == list.FilterApplied {
				break // let the list clear its own filter
			}
			// A query is peeled before the category filter for the same reason
			// the subcategory is: it is the narrowest thing on screen and the
			// most recently applied, so it is what the user means to undo.
			if s.queryFilter != "" {
				s.queryFilter = ""
				s.list.Title = s.title()
				return s, s.refresh()
			}
			if len(s.subFilter) > 0 {
				s.subFilter = nil
				s.subMatch = models.MatchAllSubcategories
				return s, s.refresh()
			}
			if s.catFilter != nil {
				s.catFilter = nil
				return s, s.refresh()
			}
			// Nothing left to peel: esc has reached the bottom of the stack and
			// the bottom of the filter state, so it means what it means on the
			// login screen — leave. Every layer above still pops one at a time,
			// so this can only be reached from the home view, and only after the
			// keypress that would have undone something has already found it.
			//
			// A dirty form can never be one of those layers: it raises the
			// unsaved-changes dialog before it lets esc past. See formScreen.
			return s, s.leave()

		case key.Matches(msg, keys.Refresh):
			// There was no way to ask for the list again: changes made in the
			// web UI or by sync stayed invisible until something else reloaded.
			return s, tea.Batch(s.refresh(), status("Reloading…"))

		case key.Matches(msg, keys.Open):
			if n := s.selectedNote(); n != nil {
				return s, push(newDetailScreen(s.sess, *n))
			}

		case key.Matches(msg, keys.New):
			return s, push(newFormScreen(s.sess, nil))

		case key.Matches(msg, keys.Edit):
			if n := s.selectedNote(); n != nil {
				// Claim the note BEFORE the form opens, not on save. Discovering
				// contention at save time would mean the user typed for ten
				// minutes into a form that was never going to be allowed to
				// write — the exact failure this whole mechanism exists to
				// prevent. The form is pushed from the reply.
				return s, acquireLockCmd(s.sess.store, n, s.sess.user.GUID, false)
			}

		case key.Matches(msg, keys.Flag):
			if n := s.selectedNote(); n != nil {
				return s, toggleFlagCmd(s.sess.store, n.ID, s.sess.user.GUID)
			}

		case key.Matches(msg, keys.Duplicate):
			if n := s.selectedNote(); n != nil {
				// No lock is taken: duplicating READS the selected note and
				// writes a different one, so it neither blocks nor is blocked by
				// whoever has the original open for editing.
				return s, push(newDuplicateScreen(s.sess, *n))
			}

		case key.Matches(msg, keys.Sync):
			// The door to the sync dialog, openable whether or not a sync is
			// due — "I am about to close the laptop" is a reason the clock
			// cannot know about. On an installation with no hub it says so
			// rather than opening a dialog with no useful answers in it.
			if !s.sess.sync.configured() {
				return s, status("Sync is not configured on this installation")
			}
			return s, push(newSyncScreen(s.sess, syncAsked))

		case key.Matches(msg, keys.Delete):
			if n := s.selectedNote(); n != nil {
				return s, push(newConfirmScreen(s.sess,
					"Delete \""+n.Title+"\"?",
					deleteNoteCmd(s.sess.store, n.ID, s.sess.user.GUID)))
			}

		case key.Matches(msg, keys.Categories):
			return s, push(newCategoriesScreen(s.sess))

		case key.Matches(msg, keys.Query):
			// Opened with the query already in force, so ":" is "edit this
			// query" as often as it is "write a new one".
			return s, push(newQueryScreen(s.sess, s.queryFilter))

		case key.Matches(msg, keys.Capture):
			return s, s.openCapture()

		case key.Matches(msg, keys.SummarizeClip):
			// The clipboard read happens inside the command, not here: a
			// keystroke must not shell out to pbpaste on the event loop. Which
			// means the status line cannot name the size yet — it says what is
			// starting, and summarizeDone says what came of it.
			return s, tea.Batch(
				status("Summarizing the clipboard…"),
				summarizeClipboardCmd(s.sess.store),
			)
		}
	}

	var cmd tea.Cmd
	showAll := s.list.Help.ShowAll
	s.list, cmd = s.list.Update(msg)
	if s.list.Help.ShowAll != showAll && s.previewWidth > 0 {
		s.layout() // "?" changed the footer's height
	}
	return s, cmd
}

// overList reports whether a column belongs to the note list rather than to the
// preview pane beside it. In the narrow layout there is no preview, so every
// column is the list's — which is why this asks previewWidth and not width.
func (s *browseScreen) overList(x int) bool {
	return s.previewWidth == 0 || x < s.listWidth
}

// openCapture is the ctrl+g door: pick a sibling agent pane and turn its output
// into a note. See capture.go for the feature; this is only the entry.
//
// Three outcomes, and the two that are not the picker are both one status line.
// Below Tier 1 the feature does not exist, and inside a cats session with no
// other agent running there is nothing to offer — a modal listing nothing would
// be a dialog the user has to dismiss to learn that.
func (s *browseScreen) openCapture() tea.Cmd {
	cs := s.sess.cats
	if !cs.tier1() {
		return status("Capturing an agent pane needs cats — GoNotes is running standalone")
	}

	// The refresh is for the NEXT opening, not this one: the picker is built
	// from the cache that is already in hand, because a keystroke must not wait
	// on a socket. Rate-limited, so holding ctrl+g down costs one call.
	refresh := cs.pollPanes(false)

	if len(cs.agentPanes()) == 0 {
		return tea.Batch(refresh, status("No agent panes to capture from"))
	}
	return tea.Batch(refresh, push(newAgentPickerScreen(s.sess)))
}

func (s *browseScreen) View() string {
	// Both layouts clamp the list to its pane. JoinHorizontal would pad a short
	// block itself, but it cannot rescue an over-wide one — and the list can be
	// over-wide, see the note on clampPane.
	if s.previewWidth == 0 {
		return clampPane(s.list.View(), s.listWidth, s.sess.height)
	}
	list := clampPane(s.list.View(), s.listWidth, s.paneHeight)
	return lipgloss.JoinHorizontal(lipgloss.Top, list, s.previewView()) + "\n" + s.footerView()
}

// leave is what q and the last esc do: quit, unless there is unsynced work on
// this machine, in which case the sync dialog gets the last word.
//
// This is the "or on exit" half of GoNotes' sync prompt. The clock's half
// (every two hours) can be ignored indefinitely by someone who never leaves
// the app open long enough; this one catches the case that actually loses
// data, which is a laptop closed on an afternoon of notes that never left it.
//
// The guard is pending changes, not due-ness. A spoke that is overdue but has
// written nothing has nothing to lose by quitting — the exit path will still
// pull if it is worth pulling — and a dialog on the way out of a session where
// the user only read notes is a toll for nothing.
func (s *browseScreen) leave() tea.Cmd {
	if s.sess.sync.pending() == 0 {
		return tea.Quit
	}
	return push(newSyncScreen(s.sess, syncQuitting))
}

// previewView renders the selected note's markdown into the right-hand pane.
//
// Rendering happens through the (id, width, palette) cache in markdown.go, so
// holding an arrow key down re-renders each note once, not once per frame —
// the difference between a responsive list and a laggy one over long notes.
func (s *browseScreen) previewView() string {
	// The border and its left gutter come out of the content width.
	inner := s.previewWidth - previewPaneStyle.GetHorizontalFrameSize()
	if inner < 1 {
		return ""
	}

	var body string
	switch n := s.selectedNote(); {
	case n == nil:
		body = dimStyle.Render("(no note selected)")
	default:
		title := previewTitleStyle.Render(truncate(n.Title, inner))
		meta := dimStyle.Render("updated " + n.UpdatedAt.Format("2006-01-02 15:04"))
		var content string
		if strings.TrimSpace(n.Body.String) == "" {
			content = dimStyle.Render("(this note has no body)")
		} else {
			// Only what the pane can show is rendered: it shows one screenful,
			// and rendering a long note whole through glamour on every
			// selection change was most of the cost of moving the cursor
			// (N-075). The detail view renders the whole note.
			head, cut := previewHead(n.Body.String, s.paneHeight)
			content = renderMarkdownCached(
				noteCacheKey(n.ID, n.UpdatedAt.Unix())+":head", head, inner)
			if cut {
				content += "\n" + dimStyle.Render("… (enter to read the whole note)")
			}
		}
		body = title + "\n" + meta + "\n\n" + content
	}

	// Clamp the content to the pane's inner box first, then let the style draw
	// the rule and gutter around it. Doing it the other way round would measure
	// the border as content and lose a column of every line.
	return previewPaneStyle.Render(clampPane(body, inner, s.paneHeight))
}

var _ screen = (*browseScreen)(nil)
var _ refresher = (*browseScreen)(nil)
var _ restyler = (*browseScreen)(nil)

// previewHead returns the start of a body, enough to fill a pane of the given
// height several times over even after wrapping and markdown spacing, and
// whether anything was cut. It cuts at a line boundary.
func previewHead(body string, height int) (string, bool) {
	maxLines := max(height*2, 20)
	const maxBytes = 16 << 10
	lines := 0
	for i := 0; i < len(body); i++ {
		if i >= maxBytes {
			if j := strings.LastIndexByte(body[:i], '\n'); j > 0 {
				return body[:j], true
			}
			return truncateRunes(body, maxBytes), true
		}
		if body[i] == '\n' {
			lines++
			if lines >= maxLines {
				return body[:i], true
			}
		}
	}
	return body, false
}
