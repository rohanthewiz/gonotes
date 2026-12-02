package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gonotes/models"

	tea "charm.land/bubbletea/v2"
	"github.com/google/uuid"
	"github.com/rohanthewiz/serr"
)

// This file holds every asynchronous operation the TUI performs, expressed as
// tea.Cmd functions plus the message types they resolve to.
//
// Design choice: all data access happens inside tea.Cmd closures, never in
// Update(). Bubble Tea runs commands on separate goroutines, so storage
// latency (bytdb disk writes, or a round trip to the server in HTTP mode)
// never blocks rendering or key handling. Each message carries its own err
// field; screens surface failures through the shared status bar rather than
// crashing the program.
//
// Every command takes the Store as its first argument rather than reaching for
// models.* directly. Callers pass s.sess.store, which is set once at startup —
// see store.go for why the seam exists and tui.go for where it is threaded in.

// ---- Navigation messages -------------------------------------------------
// Screens never mutate the root's stack directly; they emit these messages
// and the root model performs the push/pop. This keeps navigation ordering
// deterministic (via tea.Sequence) and screens decoupled from the root.

type pushMsg struct{ s screen }

type popMsg struct {
	refresh bool // when true, the newly exposed screen is asked to reload its data
}

func push(s screen) tea.Cmd {
	return func() tea.Msg { return pushMsg{s: s} }
}

func pop(refresh bool) tea.Cmd {
	return func() tea.Msg { return popMsg{refresh: refresh} }
}

// statusNote sets the one-line feedback message at the bottom of the screen.
type statusNote struct {
	text  string
	isErr bool
}

func status(text string) tea.Cmd {
	return func() tea.Msg { return statusNote{text: text} }
}

// statusErr reports a failure as "<context>: <reason>", the reason shortened
// by errReason so a transport failure still says why within one line.
func statusErr(err error, context string) tea.Cmd {
	return func() tea.Msg { return statusNote{text: context + ": " + errReason(err), isErr: true} }
}

// ---- Auth ------------------------------------------------------------------

type usernamesLoadedMsg struct {
	names []string
	err   error
}

// bootstrapCmd is the login screen's opening move. It asks the store whether
// the user is already authenticated — a cached token or environment
// credentials in HTTP mode — and only falls back to loading the username list
// for the prefill when they are not.
//
// The two live in one command because they are alternatives, not a pair: if
// the session resumes, the login screen is replaced outright and the username
// list would be answering a question nobody asked. Sequencing them here also
// means the resume decision is made before the screen renders anything the
// user could type into.
//
// A resume error is swallowed deliberately. "Could not resume" is not a
// failure the user needs to read; it just means the login screen stays.
func bootstrapCmd(st Store) tea.Cmd {
	return func() tea.Msg {
		if user, err := st.ResumeSession(); err == nil && user != nil {
			return loggedInMsg{user: user}
		}
		names, err := st.ListUsernames()
		return usernamesLoadedMsg{names: names, err: err}
	}
}

// loggedInMsg is handled by the root model: it stores the user in the shared
// session and swaps the login screen for the notes browser.
type loggedInMsg struct{ user *models.User }

type loginFailedMsg struct{ err error }

func loginCmd(st Store, username, password string) tea.Cmd {
	return func() tea.Msg {
		user, err := st.AuthenticateUser(username, password)
		if err != nil {
			return loginFailedMsg{err: err}
		}
		if user == nil {
			// The local store reports bad credentials this way (nil user, nil
			// error); without this the screen would sit on "Signing in..."
			// forever after a typo.
			return loginFailedMsg{err: serr.New("invalid username or password")}
		}
		return loggedInMsg{user: user}
	}
}

func registerCmd(st Store, username, password string) tea.Cmd {
	return func() tea.Msg {
		user, err := st.CreateUser(username, password)
		if err != nil {
			return loginFailedMsg{err: err}
		}
		return loggedInMsg{user: user}
	}
}

// ---- Notes -----------------------------------------------------------------

type notesLoadedMsg struct {
	notes []models.Note
	err   error
	// gen is the browse screen's load generation when it asked (0 for a load
	// it did not stamp). Only the newest load is applied: two in flight can
	// finish in either order, and the older one must not win (N-078).
	gen int
}

// loadNotesCmd fetches all of the user's notes — see Store.ListNotes for why
// there is no pagination.
func loadNotesCmd(st Store, userGUID string) tea.Cmd {
	return func() tea.Msg {
		notes, err := st.ListNotes(userGUID)
		return notesLoadedMsg{notes: notes, err: err}
	}
}

// loadCategoryNotesCmd fetches only the notes attached to one category —
// used when a category filter is active in the browser.
func loadCategoryNotesCmd(st Store, categoryID int64, userGUID string) tea.Cmd {
	return func() tea.Msg {
		notes, err := st.GetCategoryNotes(categoryID, userGUID)
		return notesLoadedMsg{notes: notes, err: err}
	}
}

// loadCategorySubNotesCmd narrows a category filter further, to the notes filed
// under every one of the given subcategories — or any one of them, when match
// is models.MatchAnySubcategory.
//
// It resolves to the same notesLoadedMsg as the two commands above, which is
// what keeps the browse screen's handling of "here are your notes" in one place
// no matter which of the three filters produced them.
func loadCategorySubNotesCmd(st Store, categoryName string, subcategories []string, match models.SubcategoryMatch, userGUID string) tea.Cmd {
	return func() tea.Msg {
		notes, err := st.GetCategorySubcategoryNotes(categoryName, subcategories, match, userGUID)
		return notesLoadedMsg{notes: notes, err: err}
	}
}

type noteLoadedMsg struct {
	note *models.Note
	err  error
}

func loadNoteCmd(st Store, id int64, userGUID string) tea.Cmd {
	return func() tea.Msg {
		note, err := st.GetNoteByID(id, userGUID)
		return noteLoadedMsg{note: note, err: err}
	}
}

type noteSavedMsg struct {
	note *models.Note
	err  error
}

// saveNoteCmd creates or updates a note, then reconciles its category
// assignments. noteID == 0 means create. categoriesCSV is the raw
// comma-separated specs from the form ("Work/backend, Personal"); unknown
// categories and unknown subcategories are created on the fly so assigning a
// brand-new one doesn't require a separate trip to the category screen.
//
// catMode says how the typed specs relate to the links already stored; see
// categorySyncMode.
func saveNoteCmd(st Store, noteID int64, input models.NoteInput, categoriesCSV string, catMode categorySyncMode, userGUID string) tea.Cmd {
	return func() tea.Msg {
		var note *models.Note
		var err error

		if noteID == 0 {
			// Both stores expect the caller to supply the GUID (the web API
			// does the same), so we generate one here.
			input.GUID = uuid.New().String()
			note, err = st.CreateNote(input, userGUID)
		} else {
			note, err = st.UpdateNote(noteID, input, userGUID)
		}
		if err != nil {
			return noteSavedMsg{err: err}
		}
		if note == nil {
			return noteSavedMsg{err: serr.New("note not found or not owned by you")}
		}

		if err = syncNoteCategoriesMode(st, note.ID, categoriesCSV, catMode, userGUID); err != nil {
			// The note itself saved fine; report the category issue but
			// still return the note so the UI reflects the save. The form
			// relies on getting the note back here: it adopts it, so that a
			// retry updates this note instead of creating another.
			return noteSavedMsg{note: note, err: serr.Wrap(err, "note saved, but category update failed")}
		}
		return noteSavedMsg{note: note}
	}
}

// categorySyncMode says what the form's Categories field means for a save.
//
//	categoriesReplace  the field is the whole truth: links it does not name
//	                   are removed. Right whenever the field was prefilled
//	                   from storage (or the note is new and has no links).
//	categoriesAddOnly  the field holds additions only: every stored link is
//	                   kept, and what is typed is added or re-selected. Used
//	                   when the prefill could not be loaded, so the field's
//	                   emptiness means "unknown", not "none". Replacing in
//	                   that state would strip every category from a note
//	                   whose owner only edited its body.
type categorySyncMode int

const (
	categoriesReplace categorySyncMode = iota
	categoriesAddOnly
)

// syncNoteCategories makes the note's category assignments match the specs
// typed into the form's one-line field. A spec is "Name" or "Name/sub" or
// "Name/sub1/sub2" — see models.ParseCategorySpecs, which the Markdown importer
// uses for the same notation.
//
// It works in two phases:
//
//	resolve   each typed name → category id
//	          (already linked: reuse · known: look up · unknown: create)
//	          and merge never-seen subcategories into that category's
//	          DEFINITION
//	   │
//	   ▼
//	set       one SetNoteCategories call with the full desired set; the
//	          store diffs it against the stored links (add / re-select /
//	          remove) and leaves identical links untouched
//
// Resolving cannot be folded into the set: creating a category and widening its
// definition are catalog writes, not writes to this note's links. The
// definition merge is what makes "type it and it exists" work for
// subcategories the way it already did for categories. It only ever adds
// names, because another note may be filed under a name this form never
// mentioned.
//
// The set used to be one request per link (remove, update, attach). As one
// call it costs a single round trip over HTTP and a single sync change record.
// An unchanged re-save still writes nothing.
func syncNoteCategories(st Store, noteID int64, categoriesCSV string, userGUID string) error {
	return syncNoteCategoriesMode(st, noteID, categoriesCSV, categoriesReplace, userGUID)
}

// syncNoteCategoriesMode is syncNoteCategories with the meaning of the typed
// specs made explicit (see categorySyncMode). In add-only mode the stored
// links are folded into the desired set before it is applied, so the single
// SetNoteCategories call below keeps them; a name that is both stored and
// typed takes the typed selection, since that is the one the user just made.
func syncNoteCategoriesMode(st Store, noteID int64, categoriesCSV string, mode categorySyncMode, userGUID string) error {
	names, subsByName := models.ParseCategorySpecCSV(categoriesCSV)

	// Current links are read in the detail shape so that a name already on the
	// note resolves without a GetCategoryByName round trip, and so that the
	// definition merge has the category's fields to carry through.
	current, err := st.GetNoteCategoryDetails(noteID, userGUID)
	if err != nil {
		return serr.Wrap(err, "failed to load current note categories")
	}
	linked := map[string]models.NoteCategoryDetailOutput{}
	for _, c := range current {
		linked[c.Name] = c
	}

	if mode == categoriesAddOnly {
		if subsByName == nil {
			subsByName = map[string][]string{}
		}
		for _, c := range current {
			if _, typed := subsByName[c.Name]; typed {
				continue
			}
			names = append(names, c.Name)
			subsByName[c.Name] = c.SelectedSubcategories
		}
	}

	// Resolve in the parsed order, not map order: the writes then happen in
	// the order the user typed, which is the order any error names them in.
	assignments := make([]models.NoteCategoryAssignment, 0, len(names))
	for _, name := range names {
		subs := subsByName[name]

		var cat models.Category
		if existing, ok := linked[name]; ok {
			// categoryFromDetail is the existing detail→Category mapping (see
			// store_http.go); the definition merge needs a Category to carry the
			// fields the update must not blank.
			cat = categoryFromDetail(existing)
		} else {
			found, err := st.GetCategoryByName(name, userGUID)
			if err != nil {
				return serr.Wrap(err, "failed to look up category "+name)
			}
			if found == nil {
				found, err = st.CreateCategory(name, userGUID)
				if err != nil {
					return serr.Wrap(err, "failed to create category "+name)
				}
			}
			cat = *found
		}

		if err = registerSubcategories(st, cat, subs, userGUID); err != nil {
			return err
		}
		assignments = append(assignments, models.NoteCategoryAssignment{CategoryID: cat.ID, Subcategories: subs})
	}

	if err = st.SetNoteCategories(noteID, assignments, userGUID); err != nil {
		return serr.Wrap(err, "failed to save note categories")
	}
	return nil
}

// registerSubcategories adds any unfamiliar name in subs to the category's
// definition, and does nothing when they are all already there — which is the
// common case, so the no-op path costs no round trip.
func registerSubcategories(st Store, cat models.Category, subs []string, userGUID string) error {
	if len(subs) == 0 {
		return nil
	}
	merged, changed := models.MergeSubcategories(cat.ToOutput().Subcategories, subs)
	if !changed {
		return nil
	}
	if _, err := st.SetCategorySubcategories(cat, merged, userGUID); err != nil {
		return serr.Wrap(err, "failed to record new subcategories on "+cat.Name)
	}
	return nil
}

// noteDuplicatedMsg is the reply to the duplicate dialog. It carries the copy
// even when err is set, because the two failures it reports are not the same
// shape: a create that failed has no note, while a category that failed to
// attach has one — and the list must still refresh to show it.
type noteDuplicatedMsg struct {
	note *models.Note
	err  error
}

// duplicateNoteCmd creates the copy and files it under the given categories.
//
// It takes the category DETAILS rather than ids because a copy has to reproduce
// the note's selection within each category ("Work/backend", not "Work"), and
// the detail struct is the only shape that carries both. All links are
// attached in one SetNoteCategories call, the same one the form's category
// sync ends with, so a copy with many categories costs one request.
//
// The GUID is generated here for the same reason saveNoteCmd generates one:
// both stores require the caller to supply it, matching the web API.
func duplicateNoteCmd(st Store, input models.NoteInput, cats []models.NoteCategoryDetailOutput, userGUID string) tea.Cmd {
	return func() tea.Msg {
		input.GUID = uuid.New().String()
		note, err := st.CreateNote(input, userGUID)
		if err != nil {
			return noteDuplicatedMsg{err: err}
		}
		if note == nil {
			return noteDuplicatedMsg{err: serr.New("the copy was not created")}
		}

		if len(cats) == 0 {
			return noteDuplicatedMsg{note: note}
		}
		assignments := make([]models.NoteCategoryAssignment, 0, len(cats))
		for _, c := range cats {
			assignments = append(assignments,
				models.NoteCategoryAssignment{CategoryID: c.ID, Subcategories: c.SelectedSubcategories})
		}
		if err = st.SetNoteCategories(note.ID, assignments, userGUID); err != nil {
			// The copy is real and is returned regardless; what it means that
			// note is non-nil here is the receiving screen's to phrase. The set
			// is validated before any write, so a failure here means the copy
			// has none of the categories, not some of them.
			return noteDuplicatedMsg{note: note,
				err: serr.Wrap(err, "failed to attach categories to the copy")}
		}
		return noteDuplicatedMsg{note: note}
	}
}

type noteDeletedMsg struct{ err error }

func deleteNoteCmd(st Store, id int64, userGUID string) tea.Cmd {
	return func() tea.Msg {
		ok, err := st.DeleteNote(id, userGUID)
		if err == nil && !ok {
			err = serr.New("note not found or not owned by you")
		}
		return noteDeletedMsg{err: err}
	}
}

type flagToggledMsg struct {
	note *models.Note
	err  error
}

func toggleFlagCmd(st Store, id int64, userGUID string) tea.Cmd {
	return func() tea.Msg {
		note, err := st.ToggleNoteFlag(id, userGUID)
		return flagToggledMsg{note: note, err: err}
	}
}

// ---- Categories ------------------------------------------------------------

type categoriesLoadedMsg struct {
	cats []models.Category
	err  error
}

func loadCategoriesCmd(st Store, userGUID string) tea.Cmd {
	return func() tea.Msg {
		cats, err := st.ListCategories(userGUID)
		return categoriesLoadedMsg{cats: cats, err: err}
	}
}

// categoryPickedMsg is emitted by the category (or subcategory) screen after it
// pops itself; the browse screen (newly on top) receives it and applies the
// filter. A nil cat means "show all notes" (clear the filter).
//
// subs narrows within the category — the notes filed under ALL of those
// subcategories, or ANY of them when match says so. It is only ever non-empty
// alongside a cat, since a subcategory has no meaning without the category
// that defines it. match is meaningless without subs; the zero value (AND) is
// what the category screen's plain pick carries.
type categoryPickedMsg struct {
	cat   *models.Category
	subs  []string
	match models.SubcategoryMatch
}

type categoryCreatedMsg struct{ err error }

func createCategoryCmd(st Store, name string, userGUID string) tea.Cmd {
	return func() tea.Msg {
		_, err := st.CreateCategory(name, userGUID)
		return categoryCreatedMsg{err: err}
	}
}

type categoryRenamedMsg struct {
	name string
	err  error
}

// renameCategoryCmd renames a category, refusing a name another category
// already has. Names aren't unique in the schema, but everything that files
// by name (the note form, gn-clip -c, Markdown import) takes the first match,
// so a second "Work" would quietly split notes between two categories. The
// check is case-insensitive for the same reason: the web form matches names
// that way. A case-only rename of the same category ("work" → "Work") is
// allowed.
func renameCategoryCmd(st Store, cat models.Category, name, userGUID string) tea.Cmd {
	return func() tea.Msg {
		cats, err := st.ListCategories(userGUID)
		if err != nil {
			return categoryRenamedMsg{err: err}
		}
		for _, c := range cats {
			if c.ID != cat.ID && strings.EqualFold(c.Name, name) {
				return categoryRenamedMsg{err: serr.New("a category named \"" + c.Name + "\" already exists")}
			}
		}
		_, err = st.RenameCategory(cat, name, userGUID)
		return categoryRenamedMsg{name: name, err: err}
	}
}

// subcategoryRenamedMsg carries a finished subcategory rename back to the
// subcategory screen: the category as the store wrote it, the names (so a
// toggled selection can follow the rename), and how many notes moved.
type subcategoryRenamedMsg struct {
	cat      *models.Category
	from, to string
	notes    int
	err      error
}

func renameSubcategoryCmd(st Store, categoryID int64, from, to, userGUID string) tea.Cmd {
	return func() tea.Msg {
		cat, n, err := st.RenameSubcategory(categoryID, from, to, userGUID)
		return subcategoryRenamedMsg{cat: cat, from: from, to: to, notes: n, err: err}
	}
}

// subcategoryCountsMsg carries notes-per-subcategory for one category. The id
// rides along so a late answer can't be applied to a different category's
// screen.
type subcategoryCountsMsg struct {
	categoryID int64
	counts     map[string]int
	err        error
}

func subcategoryCountsCmd(st Store, categoryID int64, userGUID string) tea.Cmd {
	return func() tea.Msg {
		counts, err := st.SubcategoryNoteCounts(categoryID, userGUID)
		return subcategoryCountsMsg{categoryID: categoryID, counts: counts, err: err}
	}
}

// countSubcategoryNotes tallies, per subcategory name, the notes whose link to
// categoryID selects it. Shared by both stores (and the test fake) so they
// can't count differently. A note counts once per name even if its selection
// somehow repeats it.
func countSubcategoryNotes(mappings []models.NoteCategoryMapping, categoryID int64) map[string]int {
	counts := map[string]int{}
	for _, m := range mappings {
		if m.CategoryID != categoryID {
			continue
		}
		seen := map[string]bool{}
		for _, sub := range m.SelectedSubcategories {
			if !seen[sub] {
				seen[sub] = true
				counts[sub]++
			}
		}
	}
	return counts
}

type categoryDeletedMsg struct{ err error }

func deleteCategoryCmd(st Store, id int64, userGUID string) tea.Cmd {
	return func() tea.Msg {
		return categoryDeletedMsg{err: st.DeleteCategory(id, userGUID)}
	}
}

// noteCatsLoadedMsg carries the categories attached to a single note, each with
// the subcategories that note selected (used by the detail header and to
// prefill the form's category field).
//
// It carries details rather than plain categories because both consumers show
// the assignment, and "Work" where the note is really filed under
// "Work/backend" is not a shorter truth — in the form it is a WRONG prefill,
// which saving would then write back as a deselection.
type noteCatsLoadedMsg struct {
	// noteID is the note these categories belong to. The reply is delivered to
	// whichever screen is on top when it arrives, which need not be the one
	// that asked; a form checks this before treating the answer as its own.
	// Zero in hand-built messages (tests), which means "do not check".
	noteID int64
	cats   []models.NoteCategoryDetailOutput
	err    error
}

func loadNoteCategoriesCmd(st Store, noteID int64, userGUID string) tea.Cmd {
	return func() tea.Msg {
		cats, err := st.GetNoteCategoryDetails(noteID, userGUID)
		return noteCatsLoadedMsg{noteID: noteID, cats: cats, err: err}
	}
}

// noteCatSpecs renders a note's assignments in the one-line spec notation, in
// the order the store returned them (which is by category name).
//
// Shared by the detail header and the form's prefill so the two never disagree
// about how an assignment is spelled — and so what the form shows is exactly
// what syncNoteCategories will parse back out of it.
func noteCatSpecs(details []models.NoteCategoryDetailOutput) []string {
	specs := make([]string, 0, len(details))
	for _, d := range details {
		specs = append(specs, models.FormatCategorySpec(d.Name, d.SelectedSubcategories))
	}
	return specs
}

// categorySubsUpdatedMsg reports the result of editing a category's subcategory
// DEFINITION. It carries the updated category so the screen that asked can
// re-render from the server's answer rather than from what it hoped it wrote.
type categorySubsUpdatedMsg struct {
	cat *models.Category
	err error
}

// setCategorySubcategoriesCmd replaces a category's subcategory definition.
// Used by the subcategory screen's add and delete; the form's save path reaches
// the same store call through registerSubcategories.
func setCategorySubcategoriesCmd(st Store, cat models.Category, subs []string, userGUID string) tea.Cmd {
	return func() tea.Msg {
		updated, err := st.SetCategorySubcategories(cat, subs, userGUID)
		return categorySubsUpdatedMsg{cat: updated, err: err}
	}
}

// ---- External editor ---------------------------------------------------------

type editorFinishedMsg struct {
	body string
	err  error
}

// openEditorCmd writes the current body to a temp markdown file, suspends the
// TUI, and hands the terminal to $VISUAL/$EDITOR (vim as a last resort).
// When the editor exits we read the file back and restore the TUI.
// This gives full-power editing (syntax highlighting, macros, etc.) for long
// notes, which a textarea widget can't match.
//
// This is the longest span the TUI has — the user is in another program, for
// as long as they like — which makes it the one worth telling the host about:
// cats badges the pane while it runs and turns the working→idle edge into a
// "finished" toast and phone push. cs is the reporter seam (nil-safe, inert
// outside cats); noteTitle names the note in that badge.
//
// The span is opened HERE rather than at the call site because only this
// function knows whether an editor is actually going to run: the temp-file
// write can fail, and a "working" report for an editor that never launched
// would leave the pane badged until the next transition. The closing edge is
// in form.go, on editorFinishedMsg — which every path below resolves to.
//
// Note that openEditorCmd runs on the event loop (it is called from a screen's
// Update); only the tea.Cmd it returns runs on its own goroutine. That is what
// makes the cs.working call safe — see the threading rule in cats_glue.go.
func openEditorCmd(cs *catsState, currentBody, noteTitle string) tea.Cmd {
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vim"
	}

	tmp := filepath.Join(os.TempDir(), "gonotes-edit-"+uuid.New().String()+".md")
	if err := os.WriteFile(tmp, []byte(currentBody), 0o600); err != nil {
		wrapped := serr.Wrap(err, "failed to create temp file for editor")
		return func() tea.Msg { return editorFinishedMsg{err: wrapped} }
	}

	cs.working(editorActivity(noteTitle))

	// $EDITOR may carry arguments ("code -w", "subl -n -w"): split it into a
	// program and its words. It was run as one program name, so those
	// failed to start at all (N-080). Quoting is not interpreted; a path
	// with spaces belongs in a wrapper script.
	c := editorCommand(editor, tmp)
	return tea.ExecProcess(c, func(execErr error) tea.Msg {
		content, readErr := os.ReadFile(tmp)
		if execErr != nil {
			// A non-zero exit (vim's :cq, an editor that crashed after
			// saving) used to delete the file unread. Keep it and say where,
			// so whatever was written there can still be recovered.
			if readErr == nil && string(content) != currentBody {
				return editorFinishedMsg{err: serr.Wrap(execErr,
					"the editor exited with an error; its text was not applied and is kept in "+tmp)}
			}
			os.Remove(tmp)
			return editorFinishedMsg{err: serr.Wrap(execErr, "editor exited with error")}
		}
		os.Remove(tmp) // best-effort cleanup; the file may hold decrypted text
		if readErr != nil {
			return editorFinishedMsg{err: serr.Wrap(readErr, "failed to read editor output")}
		}
		return editorFinishedMsg{body: string(content)}
	})
}

// editorCommand builds the editor's command line from $VISUAL/$EDITOR and the
// file: the variable split into words, the file last.
func editorCommand(editor, file string) *exec.Cmd {
	fields := strings.Fields(editor)
	if len(fields) == 0 {
		fields = []string{"vim"}
	}
	return exec.Command(fields[0], append(fields[1:], file)...)
}

// editorActivity is the phrase the host shows while the editor is open. An
// untitled note still gets a phrase rather than a bare "editing:", because the
// status is read on a phone with no other context.
//
// It is not truncated here: the reporter clamps to what cats will actually
// display (32 bytes, on a rune boundary), and doing it twice would mean two
// places that have to agree about the limit.
func editorActivity(noteTitle string) string {
	if t := strings.TrimSpace(noteTitle); t != "" {
		return "editing: " + t
	}
	return "editing a note"
}
