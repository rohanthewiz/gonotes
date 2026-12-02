package tui

import (
	"database/sql"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"gonotes/models"
	"gonotes/summarize"

	"github.com/rohanthewiz/serr"
)

// fakeStore is an in-memory Store, and it is the reason the seam in store.go
// was worth building.
//
// Before Phase 4 every teatest flow needed models.InitTestDB: a temp dir, two
// bytdb files, a bcrypt user creation, and a CloseDB in a cleanup — per test.
// That is slow, it serializes (the models layer keeps its databases in package
// globals, so two tests cannot hold different ones at once), and it made the
// UI tests fail for storage reasons.
//
// This has none of that. It is also the only way to exercise failure paths the
// real stores make hard to produce on demand — see the failWith hook.
type fakeStore struct {
	backupStatus *models.BackupStatus // BackupStatus answer (N-085)
	mu           sync.Mutex

	users  map[string]*models.User // by username
	passwd map[string]string       // by username

	notes []models.Note
	cats  []models.Category
	// links is note id → its category links, in attach order. Each link carries
	// the subcategory selection, because that is where the real schema keeps it
	// (the note_categories junction row) and a fake that stored selections on the
	// category instead would hide the bugs this seam exists to catch.
	links map[int64][]fakeLink

	nextNoteID int64
	nextCatID  int64

	// linkWrites counts every write to the junction — attach, detach, or a
	// change of selection. In production each of those records a sync change, so
	// a test can assert that an edit-free re-save costs nothing by watching this
	// rather than by inspecting state that looks identical either way.
	linkWrites int

	// resume, when set, is what ResumeSession returns — the HTTP store's
	// cached-token path expressed without a token.
	resume *models.User

	// failWith, when set, is returned by every read method. Injecting a
	// storage failure any other way means corrupting a real database.
	failWith error

	// failCategoryDetails, when set, is returned by GetNoteCategoryDetails
	// alone. That one read is both the form's category prefill and the first
	// step of a save's category sync, so failing it by itself produces the two
	// half-failures failWith cannot: a form whose prefill never arrived, and a
	// save whose note was written while its categories were not.
	failCategoryDetails error

	// queryCalls and lastQuery record what the advanced search asked for. A
	// query that never reaches the store looks the same from the outside as one
	// that matched nothing, and the difference is what several of the query
	// screen's tests are about.
	queryCalls int
	lastQuery  string
	// recorded is every query RecordQuery was handed, in order — how a test
	// tells a deliberate run (recorded) from a refresh (not).
	recorded []string
	// saved is the named queries SaveQuery stored, in save order, and forgot
	// is every id DeleteSavedQuery was handed. Together they are how a test
	// sees the query screen's ctrl+s and shift+delete reach the store.
	saved      []models.SavedQuery
	forgot     []int64
	nextSaveID int64

	// ---- Sync ---------------------------------------------------------------
	// syncStatus is what SyncStatus reports; nil means this installation has no
	// sync configured, which is what most do. The counters are how a test says
	// "the user answered the prompt with this" without a hub anywhere in sight.
	syncStatus    *models.SyncClientStatus
	syncFailWith  error // when set, SyncNow reports this instead of succeeding
	syncCalls     int
	syncCompacted bool // a SyncNow was asked to compact on the way
	snoozeCalls   int
	compactCalls  int
	declineCalls  int
	// syncAttention is the parked-item list SyncAttention returns, and
	// dismissed records each DismissSyncAttention as "type/guid" ("" for
	// all). A dismissal also removes the item from syncAttention and keeps the
	// status's count in step, which is all a review screen reads back.
	syncAttention []models.SyncIssue
	dismissed     []string

	// The summarizer's fake. summarizedText is what the last call was handed,
	// which is how a test checks that ctrl+r sent the BODY and not, say, the
	// title.
	summarizeCalls  int
	summarizedText  string
	summarizeResult *summarize.Result
	summarizeErr    error

	// tokens mirrors what the real stores keep: the lease tokens this "session"
	// holds. Same type, same bookkeeping — so a test exercises the same
	// token-by-note-id plumbing production uses.
	tokens *lockTokens
}

// fakeLink is one row of the note_categories junction.
type fakeLink struct {
	catID int64
	subs  []string
}

func newFakeStore() *fakeStore {
	// The lock registry is process-global (see models/lock.go), so a lease left
	// behind by one test would arrive in the next one as a note mysteriously
	// held by a session that no longer exists. Clearing it here rather than in
	// each test's cleanup means no test can forget.
	models.ResetNoteLocksForTest()
	return &fakeStore{
		users:      map[string]*models.User{},
		passwd:     map[string]string{},
		links:      map[int64][]fakeLink{},
		nextNoteID: 1,
		nextCatID:  1,
		tokens:     newLockTokens(),
	}
}

// addUser registers an account and returns it, mirroring what setupTestDB
// gives a test from the real database.
func (f *fakeStore) addUser(username, password string) *models.User {
	f.mu.Lock()
	defer f.mu.Unlock()

	u := &models.User{
		ID:        int64(len(f.users) + 1),
		GUID:      "guid-" + username,
		Username:  username,
		IsActive:  true,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	f.users[username] = u
	f.passwd[username] = password
	return u
}

// seedNote inserts a note directly, skipping the Store call — for tests whose
// subject is the UI, not the write path.
func (f *fakeStore) seedNote(userGUID, title, body string) models.Note {
	note, err := f.CreateNote(models.NoteInput{
		GUID:  "fake-" + title,
		Title: title,
		Body:  &body,
	}, userGUID)
	if err != nil {
		panic(err) // impossible: fakeStore.CreateNote only fails via failWith
	}
	return *note
}

// ---- Session ---------------------------------------------------------------

func (f *fakeStore) ResumeSession() (*models.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resume, nil
}

func (f *fakeStore) ListUsernames() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	names := make([]string, 0, len(f.users))
	for name := range f.users {
		names = append(names, name)
	}
	// Map iteration order is random; the login screen's single-user prefill
	// would otherwise be tested against a coin flip.
	sort.Strings(names)
	return names, nil
}

func (f *fakeStore) AuthenticateUser(username, password string) (*models.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if want, ok := f.passwd[username]; !ok || want != password {
		// (nil, nil) is what the real local store returns for bad credentials.
		return nil, nil
	}
	return f.users[username], nil
}

func (f *fakeStore) CreateUser(username, password string) (*models.User, error) {
	f.mu.Lock()
	if _, exists := f.users[username]; exists {
		f.mu.Unlock()
		return nil, serr.New("username already exists")
	}
	f.mu.Unlock()
	return f.addUser(username, password), nil
}

// ---- Notes -----------------------------------------------------------------

func (f *fakeStore) ListNotes(userGUID string) ([]models.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	out := make([]models.Note, 0, len(f.notes))
	for _, n := range f.notes {
		if n.CreatedBy.String == userGUID && !n.DeletedAt.Valid {
			out = append(out, n)
		}
	}
	return out, nil
}

func (f *fakeStore) GetCategoryNotes(categoryID int64, userGUID string) ([]models.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	var out []models.Note
	for _, n := range f.notes {
		if n.CreatedBy.String != userGUID || n.DeletedAt.Valid {
			continue
		}
		for _, l := range f.links[n.ID] {
			if l.catID == categoryID {
				out = append(out, n)
				break
			}
		}
	}
	return out, nil
}

// GetCategorySubcategoryNotes mirrors the real semantics: in AND mode a note
// qualifies only if its link carries EVERY requested subcategory, in OR mode
// if it carries at least one. Getting that wrong in the double would make a
// broken filter look like a working one.
func (f *fakeStore) GetCategorySubcategoryNotes(categoryName string, subcategories []string, match models.SubcategoryMatch, userGUID string) ([]models.Note, error) {
	cat, err := f.GetCategoryByName(categoryName, userGUID)
	if err != nil {
		return nil, err
	}
	if cat == nil {
		return nil, nil
	}
	if len(subcategories) == 0 {
		return f.GetCategoryNotes(cat.ID, userGUID)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}

	var out []models.Note
	for _, n := range f.notes {
		if n.CreatedBy.String != userGUID || n.DeletedAt.Valid {
			continue
		}
		for _, l := range f.links[n.ID] {
			if l.catID != cat.ID {
				continue
			}
			// Written out independently of models.subcategorySetMatches rather
			// than calling it, so a bug there is caught by the HTTP-store tests
			// that compare the two instead of being copied into the double.
			hits := 0
			for _, want := range subcategories {
				if slices.Contains(l.subs, want) {
					hits++
				}
			}
			if (match == models.MatchAnySubcategory && hits > 0) ||
				(match != models.MatchAnySubcategory && hits == len(subcategories)) {
				out = append(out, n)
			}
			break
		}
	}
	return out, nil
}

func (f *fakeStore) GetNoteByID(id int64, userGUID string) (*models.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	for i := range f.notes {
		if f.notes[i].ID == id && f.notes[i].CreatedBy.String == userGUID {
			n := f.notes[i]
			return &n, nil
		}
	}
	return nil, nil
}

func (f *fakeStore) CreateNote(input models.NoteInput, userGUID string) (*models.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	now := time.Now()
	n := models.Note{
		ID:          f.nextNoteID,
		GUID:        input.GUID,
		Title:       input.Title,
		Description: ptrToNull(input.Description),
		Body:        ptrToNull(input.Body),
		Tags:        ptrToNull(input.Tags),
		IsPrivate:   input.IsPrivate,
		IsFlagged:   input.IsFlagged,
		CreatedBy:   sql.NullString{String: userGUID, Valid: true},
		CreatedAt:   now,
		UpdatedAt:   now,
		// Version 1, matching models.CreateNote. A double that left this at
		// zero would silently disable the version guard for every note it made
		// — zero means "unchecked" — so conflict tests would pass by never
		// having a conflict to detect.
		Version: 1,
	}
	f.nextNoteID++
	f.notes = append(f.notes, n)
	return &n, nil
}

func (f *fakeStore) UpdateNote(id int64, input models.NoteInput, userGUID string) (*models.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	for i := range f.notes {
		if f.notes[i].ID != id || f.notes[i].CreatedBy.String != userGUID {
			continue
		}
		// The lock gate and the version guard, in the same order and with the
		// same meanings the real stores use — and BEFORE any field is touched.
		// A double that skipped them would let every conflict test pass by not
		// having any conflicts; one that ran them after the assignments would
		// report a refusal while having already applied the write.
		if err := models.AuthorizeNoteWrite(id, f.tokens.get(id)); err != nil {
			return nil, err
		}
		if input.ExpectedVersion != 0 && f.notes[i].Version != input.ExpectedVersion {
			current := f.notes[i]
			return nil, &models.StaleWriteError{Current: &current, ExpectedVersion: input.ExpectedVersion}
		}

		f.notes[i].Title = input.Title
		f.notes[i].Description = ptrToNull(input.Description)
		f.notes[i].Body = ptrToNull(input.Body)
		f.notes[i].Tags = ptrToNull(input.Tags)
		f.notes[i].IsPrivate = input.IsPrivate
		f.notes[i].IsFlagged = input.IsFlagged
		f.notes[i].UpdatedAt = time.Now()
		f.notes[i].Version++
		n := f.notes[i]
		return &n, nil
	}
	return nil, nil
}

// ---- Note locks --------------------------------------------------------------
//
// These delegate to the REAL registry rather than faking one. models/lock.go is
// pure in-memory state with no database behind it, so there is nothing to stub —
// and a hand-rolled second implementation of leases inside a test double is
// exactly the kind of thing that drifts from the real one and then certifies it.
//
// The registry is process-global, so newFakeStore resets it; see there.

func (f *fakeStore) AcquireNoteLock(noteID int64, userGUID string, holder models.LockHolder, steal bool) (*models.NoteLock, error) {
	lock, err := models.AcquireNoteLock(noteID, userGUID, holder, steal)
	if err != nil {
		return nil, err
	}
	f.tokens.set(noteID, lock.Token)
	return lock, nil
}

func (f *fakeStore) RenewNoteLock(noteID int64) (*models.NoteLock, error) {
	lock, err := models.RenewNoteLock(noteID, f.tokens.get(noteID))
	if err != nil {
		f.tokens.clear(noteID)
		return nil, err
	}
	return lock, nil
}

func (f *fakeStore) ReleaseNoteLock(noteID int64) error {
	models.ReleaseNoteLock(noteID, f.tokens.get(noteID))
	f.tokens.clear(noteID)
	return nil
}

func (f *fakeStore) ReleaseAllNoteLocks() error {
	for noteID, token := range f.tokens.drain() {
		models.ReleaseNoteLock(noteID, token)
	}
	return nil
}

func (f *fakeStore) GetNoteLock(noteID int64) (*models.NoteLock, error) {
	return models.GetNoteLock(noteID), nil
}

func (f *fakeStore) ListNoteLocks(userGUID string) ([]models.NoteLock, error) {
	return models.ListNoteLocks(userGUID), nil
}

// lockAsOther takes a note's lock as some OTHER session — how a test sets up
// contention, since there is no second process to run, only a second identity.
func (f *fakeStore) lockAsOther(noteID int64, label string) *models.NoteLock {
	lock, err := models.AcquireNoteLock(noteID, "", models.LockHolder{
		SessionID:  "session-" + label,
		Label:      label,
		PaneHandle: "w9:p9",
		Client:     "tui",
	}, false)
	if err != nil {
		return nil
	}
	return lock
}

func (f *fakeStore) DeleteNote(id int64, userGUID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return false, f.failWith
	}
	for i := range f.notes {
		if f.notes[i].ID == id && f.notes[i].CreatedBy.String == userGUID {
			f.notes[i].DeletedAt = sql.NullTime{Time: time.Now(), Valid: true}
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeStore) ToggleNoteFlag(id int64, userGUID string) (*models.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	for i := range f.notes {
		if f.notes[i].ID == id && f.notes[i].CreatedBy.String == userGUID {
			f.notes[i].IsFlagged = !f.notes[i].IsFlagged
			n := f.notes[i]
			return &n, nil
		}
	}
	return nil, nil
}

// ---- Advanced search ---------------------------------------------------------

// QueryNotes runs the REAL parser and evaluator over the fake's notes and
// links, rather than faking the language.
//
// That is deliberate and it is the point of this method: the query screen's
// tests are about the screen — what it sends, what it shows, what it hands to
// the browse list — and a hand-rolled matcher here would let a screen test pass
// against semantics the real store does not have. The parser has no storage
// behind it, so there is nothing to fake.
func (f *fakeStore) QueryNotes(query, userGUID string) ([]models.Note, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queryCalls++
	f.lastQuery = query
	if f.failWith != nil {
		return nil, f.failWith
	}
	q, err := models.ParseQuery(query)
	if err != nil {
		return nil, err
	}

	var out []models.Note
	for i := range f.notes {
		n := f.notes[i]
		if n.CreatedBy.String != userGUID || n.DeletedAt.Valid {
			continue
		}
		if q.Matches(&n, f.mappingsFor(n.ID), userGUID) {
			out = append(out, n)
		}
	}
	return out, nil
}

// mappingsFor converts the fake's links into the shape the evaluator reads.
// Called with the mutex already held.
func (f *fakeStore) mappingsFor(noteID int64) []models.NoteCategoryMapping {
	var out []models.NoteCategoryMapping
	for _, l := range f.links[noteID] {
		name := ""
		for _, c := range f.cats {
			if c.ID == l.catID {
				name = c.Name
				break
			}
		}
		out = append(out, models.NoteCategoryMapping{
			NoteID: noteID, CategoryID: l.catID, CategoryName: name,
			SelectedSubcategories: slices.Clone(l.subs),
		})
	}
	return out
}

// RecordQuery remembers what the query screen asked to record.
func (f *fakeStore) RecordQuery(query, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recorded = append(f.recorded, query)
	return nil
}

// SaveQuery applies the models layer's checks that need no database — a name,
// a query, and that the query parses — so the screen's error paths are driven
// by the same errors the real stores return. Saving under an existing name
// (ignoring case) replaces it, matching models.SaveNamedQuery.
func (f *fakeStore) SaveQuery(name, query, _ string) (*models.SavedQuery, error) {
	name, query = strings.TrimSpace(name), strings.TrimSpace(query)
	if name == "" {
		return nil, &models.SavedQueryInputError{Msg: "a saved query needs a name"}
	}
	if query == "" {
		return nil, &models.SavedQueryInputError{Msg: "nothing to save: the query is empty"}
	}
	if _, err := models.ParseQuery(query); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.saved {
		if strings.EqualFold(f.saved[i].Name, name) {
			f.saved[i].Name, f.saved[i].Query = name, query
			out := f.saved[i]
			return &out, nil
		}
	}
	f.nextSaveID++
	sq := models.SavedQuery{ID: f.nextSaveID, Kind: models.SavedQueryKindSaved, Name: name, Query: query}
	f.saved = append(f.saved, sq)
	return &sq, nil
}

// DeleteSavedQuery remembers the id and drops a matching saved row. An unknown
// id is not an error, per the interface's contract.
func (f *fakeStore) DeleteSavedQuery(id int64, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgot = append(f.forgot, id)
	f.saved = slices.DeleteFunc(f.saved, func(sq models.SavedQuery) bool { return sq.ID == id })
	return nil
}

// CompleteQuery answers from the real completer, seeded with nothing — the
// catalog half of a completion (fields, operators, keywords) needs no data, and
// the data half is what the DB-backed tests in models cover.
func (f *fakeStore) CompleteQuery(query string, pos int, _ string) (*models.QueryCompletion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	return models.CompleteQuery(query, pos, ""), nil
}

// ---- Categories ------------------------------------------------------------

func (f *fakeStore) ListCategories(userGUID string) ([]models.Category, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	out := make([]models.Category, 0, len(f.cats))
	for _, c := range f.cats {
		if c.CreatedBy.String == userGUID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeStore) CreateCategory(name, userGUID string) (*models.Category, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	now := time.Now()
	c := models.Category{
		ID:        f.nextCatID,
		GUID:      "cat-guid-" + name,
		Name:      name,
		CreatedBy: sql.NullString{String: userGUID, Valid: true},
		CreatedAt: now,
		UpdatedAt: now,
	}
	f.nextCatID++
	f.cats = append(f.cats, c)
	return &c, nil
}

func (f *fakeStore) DeleteCategory(id int64, userGUID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.cats {
		if f.cats[i].ID == id && f.cats[i].CreatedBy.String == userGUID {
			f.cats = append(f.cats[:i], f.cats[i+1:]...)
			return nil
		}
	}
	return serr.New("category not found")
}

// SetCategorySubcategories writes the definition and, like the real update,
// leaves the name and description it was handed in place — a caller that dropped
// them would see them preserved here and blanked in production.
func (f *fakeStore) SetCategorySubcategories(cat models.Category, subcategories []string, userGUID string) (*models.Category, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	for i := range f.cats {
		if f.cats[i].ID != cat.ID || f.cats[i].CreatedBy.String != userGUID {
			continue
		}
		f.cats[i].Name = cat.Name
		f.cats[i].Description = cat.Description
		f.cats[i].Subcategories = subcategoriesJSON(subcategories)
		f.cats[i].UpdatedAt = time.Now()
		updated := f.cats[i]
		return &updated, nil
	}
	return nil, serr.New("category not found")
}

func (f *fakeStore) RenameCategory(cat models.Category, name, userGUID string) (*models.Category, error) {
	cat.Name = name
	return f.SetCategorySubcategories(cat, cat.SubcategoryList(), userGUID)
}

// RenameSubcategory mirrors models.RenameSubcategory: links first (each one
// counted as a write), then the definition, merging onto an existing name.
func (f *fakeStore) RenameSubcategory(categoryID int64, from, to, userGUID string) (*models.Category, int, error) {
	rename := func(list []string) []string {
		hasTo := slices.Contains(list, to)
		out := []string{}
		for _, v := range list {
			switch {
			case v == from && hasTo:
			case v == from:
				out = append(out, to)
			default:
				out = append(out, v)
			}
		}
		return out
	}

	f.mu.Lock()
	var cat *models.Category
	for i := range f.cats {
		if f.cats[i].ID == categoryID && f.cats[i].CreatedBy.String == userGUID {
			c := f.cats[i]
			cat = &c
		}
	}
	if cat == nil || !slices.Contains(cat.SubcategoryList(), from) {
		f.mu.Unlock()
		return nil, 0, serr.New("subcategory not found")
	}
	// The same lock gate as models.RenameSubcategory: check every target
	// before the first write, and refuse if any note is open in a form.
	var targets []int64
	for noteID, links := range f.links {
		for _, l := range links {
			if l.catID == categoryID && slices.Contains(l.subs, from) {
				targets = append(targets, noteID)
			}
		}
	}
	if err := models.AuthorizeBulkNoteWrite(targets); err != nil {
		f.mu.Unlock()
		return nil, 0, err
	}
	changed := 0
	for noteID, links := range f.links {
		for i, l := range links {
			if l.catID == categoryID && slices.Contains(l.subs, from) {
				f.links[noteID][i].subs = rename(l.subs)
				f.linkWrites++
				changed++
			}
		}
	}
	f.mu.Unlock()

	updated, err := f.SetCategorySubcategories(*cat, rename(cat.SubcategoryList()), userGUID)
	return updated, changed, err
}

func (f *fakeStore) SubcategoryNoteCounts(categoryID int64, _ string) (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	var all []models.NoteCategoryMapping
	for noteID := range f.links {
		all = append(all, f.mappingsFor(noteID)...)
	}
	return countSubcategoryNotes(all, categoryID), nil
}

func (f *fakeStore) GetCategoryByName(name, userGUID string) (*models.Category, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	for i := range f.cats {
		if f.cats[i].Name == name && f.cats[i].CreatedBy.String == userGUID {
			c := f.cats[i]
			return &c, nil
		}
	}
	return nil, nil
}

func (f *fakeStore) GetNoteCategories(noteID int64, userGUID string) ([]models.Category, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	var out []models.Category
	for _, l := range f.links[noteID] {
		for _, c := range f.cats {
			if c.ID == l.catID {
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// GetNoteCategoryDetails joins the definition (on the category) to the selection
// (on the link), which is exactly the join the real one does across two
// databases — and sorts by name, because the real one does and the form's
// prefill string is built in that order.
func (f *fakeStore) GetNoteCategoryDetails(noteID int64, userGUID string) ([]models.NoteCategoryDetailOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	if f.failCategoryDetails != nil {
		return nil, f.failCategoryDetails
	}
	var out []models.NoteCategoryDetailOutput
	for _, l := range f.links[noteID] {
		for _, c := range f.cats {
			if c.ID != l.catID {
				continue
			}
			detail := models.NoteCategoryDetailOutput{
				ID:                    c.ID,
				Name:                  c.Name,
				Subcategories:         c.ToOutput().Subcategories,
				SelectedSubcategories: slices.Clone(l.subs),
				CreatedAt:             c.CreatedAt,
				UpdatedAt:             c.UpdatedAt,
			}
			if c.Description.Valid {
				desc := c.Description.String
				detail.Description = &desc
			}
			out = append(out, detail)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakeStore) AddCategoryToNote(noteID, categoryID int64, userGUID string) error {
	return f.AddCategoryToNoteWithSubcategories(noteID, categoryID, nil, userGUID)
}

func (f *fakeStore) AddCategoryToNoteWithSubcategories(noteID, categoryID int64, subcategories []string, userGUID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// The lock gate the real stores run on every link write (N-049), before
	// anything is touched. AddCategoryToNote delegates here, so it is covered.
	if err := models.AuthorizeNoteWrite(noteID, f.tokens.get(noteID)); err != nil {
		return err
	}
	for _, l := range f.links[noteID] {
		if l.catID == categoryID {
			return serr.New("category already added to this note")
		}
	}
	f.links[noteID] = append(f.links[noteID],
		fakeLink{catID: categoryID, subs: slices.Clone(subcategories)})
	f.linkWrites++
	return nil
}

func (f *fakeStore) SetNoteCategorySubcategories(noteID, categoryID int64, subcategories []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// The lock gate, as in AddCategoryToNoteWithSubcategories.
	if err := models.AuthorizeNoteWrite(noteID, f.tokens.get(noteID)); err != nil {
		return err
	}
	for i, l := range f.links[noteID] {
		if l.catID == categoryID {
			f.links[noteID][i].subs = slices.Clone(subcategories)
			f.linkWrites++
			return nil
		}
	}
	return serr.New("relationship not found")
}

// SetNoteCategories mirrors models.SetNoteCategories closely enough for the
// tests that count writes: linkWrites goes up once per link actually added,
// removed or re-selected, so an identical re-save still counts zero.
func (f *fakeStore) SetNoteCategories(noteID int64, assignments []models.NoteCategoryAssignment, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// The lock gate, as in AddCategoryToNoteWithSubcategories.
	if err := models.AuthorizeNoteWrite(noteID, f.tokens.get(noteID)); err != nil {
		return err
	}

	desired := map[int64][]string{}
	var order []int64
	for _, a := range assignments {
		if _, seen := desired[a.CategoryID]; !seen {
			order = append(order, a.CategoryID)
		}
		desired[a.CategoryID] = a.Subcategories
	}

	// Validate every id before touching a link, as the models function does,
	// so a rejected set leaves the note exactly as it was.
	for _, id := range order {
		if !slices.ContainsFunc(f.cats, func(c models.Category) bool { return c.ID == id }) {
			return serr.New("category not found")
		}
	}

	current := map[int64][]string{}
	var kept []fakeLink
	for _, l := range f.links[noteID] {
		if _, keep := desired[l.catID]; !keep {
			f.linkWrites++
			continue
		}
		current[l.catID] = l.subs
		kept = append(kept, l)
	}
	for _, id := range order {
		have, linked := current[id]
		switch {
		case !linked:
			kept = append(kept, fakeLink{catID: id, subs: slices.Clone(desired[id])})
			f.linkWrites++
		case !models.SameSubcategories(have, desired[id]):
			for i := range kept {
				if kept[i].catID == id {
					kept[i].subs = slices.Clone(desired[id])
				}
			}
			f.linkWrites++
		}
	}
	f.links[noteID] = kept
	return nil
}

func (f *fakeStore) RemoveCategoryFromNote(noteID, categoryID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// The lock gate, as in AddCategoryToNoteWithSubcategories.
	if err := models.AuthorizeNoteWrite(noteID, f.tokens.get(noteID)); err != nil {
		return err
	}
	for i, l := range f.links[noteID] {
		if l.catID == categoryID {
			f.links[noteID] = append(f.links[noteID][:i], f.links[noteID][i+1:]...)
			f.linkWrites++
			return nil
		}
	}
	return serr.New("relationship not found")
}

// ---- Sync ------------------------------------------------------------------
//
// The fake's sync is a struct a test sets and four methods that read it. That
// is enough for everything the TUI does with sync — the banner, the due
// prompt, the quit guard, the compact answer — because the TUI never computes
// any of it, it only renders what the store reports and calls back.

// syncStatus, when non-nil, is what SyncStatus returns. Nil is the common
// installation: no hub, nothing about sync on screen anywhere.
func (f *fakeStore) setSyncStatus(status *models.SyncClientStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncStatus = status
}

// BackupStatus returns what a test set with setBackupStatus (nil by default).
func (f *fakeStore) BackupStatus() (*models.BackupStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.backupStatus, nil
}

func (f *fakeStore) setBackupStatus(st *models.BackupStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.backupStatus = st
}

func (f *fakeStore) SyncStatus() (*models.SyncClientStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	return f.syncStatus, nil
}

func (f *fakeStore) SyncNow(compact bool) (*models.SyncClientStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncCalls++
	f.syncCompacted = f.syncCompacted || compact
	if f.syncFailWith != nil {
		return f.syncStatus, f.syncFailWith
	}
	// A successful cycle clears the two things the UI reads: nothing is
	// pending any more, and nothing is due.
	if f.syncStatus != nil {
		f.syncStatus.Pending = 0
		f.syncStatus.Due = false
	}
	return f.syncStatus, nil
}

func (f *fakeStore) SnoozeSync() (*models.SyncClientStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snoozeCalls++
	if f.syncStatus != nil {
		f.syncStatus.Due = false
	}
	return f.syncStatus, nil
}

func (f *fakeStore) CompactChanges() (*models.CompactionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.compactCalls++
	return &models.CompactionResult{ChangesBefore: 9, ChangesAfter: 3}, nil
}

// Summarize returns a canned result and records the text it was given, so a
// test can assert what was sent without a model call. summarizeErr forces the
// failure path.
func (f *fakeStore) Summarize(text, model string) (*summarize.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.summarizeCalls++
	f.summarizedText = text
	if f.summarizeErr != nil {
		return nil, f.summarizeErr
	}
	if f.summarizeResult != nil {
		return f.summarizeResult, nil
	}
	return &summarize.Result{Title: "Fake summary", Body: "condensed"}, nil
}

// setSyncAttention parks items for a review screen to list, and makes the
// status (when there is one) agree on how many there are.
func (f *fakeStore) setSyncAttention(items ...models.SyncIssue) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncAttention = items
	if f.syncStatus != nil {
		f.syncStatus.NeedsAttention = len(items)
		f.syncStatus.Attention = append([]models.SyncIssue(nil), items...)
	}
}

func (f *fakeStore) SyncAttention() ([]models.SyncIssue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	return append([]models.SyncIssue(nil), f.syncAttention...), nil
}

func (f *fakeStore) DismissSyncAttention(entityType, entityGUID string) (*models.SyncClientStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	if entityType == "" && entityGUID == "" {
		f.dismissed = append(f.dismissed, "")
		f.syncAttention = nil
	} else {
		f.dismissed = append(f.dismissed, entityType+"/"+entityGUID)
		// Both directions of the item go, as on the real server.
		kept := f.syncAttention[:0]
		for _, is := range f.syncAttention {
			if is.EntityType != entityType || is.EntityGUID != entityGUID {
				kept = append(kept, is)
			}
		}
		f.syncAttention = kept
	}
	if f.syncStatus != nil {
		f.syncStatus.NeedsAttention = len(f.syncAttention)
		f.syncStatus.Attention = append([]models.SyncIssue(nil), f.syncAttention...)
	}
	return f.syncStatus, nil
}

func (f *fakeStore) DeclineExitSync() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.declineCalls++
	return nil
}

func ptrToNull(p *string) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}

// The compile-time check is the whole contract: if Store grows a method, this
// file stops building and every teatest flow that depends on it says so.
var _ Store = (*fakeStore)(nil)

// ---- Tests on the double itself --------------------------------------------

// TestFakeStoreRoundTripsTheCategorySync exercises syncNoteCategories — the
// one piece of real logic in commands.go that is not a one-line wrapper — with
// no database and no server. It is the clearest demonstration of what the seam
// bought: this test used to be impossible without InitTestDB.
func TestFakeStoreRoundTripsTheCategorySync(t *testing.T) {
	fs := newFakeStore()
	user := fs.addUser("sync_tester", "pw")
	note := fs.seedNote(user.GUID, "Categorized", "body")

	// First pass creates both categories on the fly.
	if err := syncNoteCategories(fs, note.ID, "work, reading", user.GUID); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	if got := categoryNames(t, fs, note.ID, user.GUID); got != "reading,work" {
		t.Errorf("after initial sync, categories are %q, want %q", got, "reading,work")
	}

	// Second pass drops one and adds one; the survivor must not be recreated.
	if err := syncNoteCategories(fs, note.ID, "work,archive", user.GUID); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if got := categoryNames(t, fs, note.ID, user.GUID); got != "archive,work" {
		t.Errorf("after second sync, categories are %q, want %q", got, "archive,work")
	}

	// The dropped category still exists as a category — unlinking a note must
	// never delete the category itself, which other notes may be using.
	cats, err := fs.ListCategories(user.GUID)
	if err != nil {
		t.Fatalf("ListCategories: %v", err)
	}
	if len(cats) != 3 {
		t.Errorf("expected work/reading/archive to all still exist, got %d categories", len(cats))
	}

	// Empty CSV clears every link.
	if err := syncNoteCategories(fs, note.ID, "  ", user.GUID); err != nil {
		t.Fatalf("clearing sync: %v", err)
	}
	if got := categoryNames(t, fs, note.ID, user.GUID); got != "" {
		t.Errorf("after clearing, categories are %q, want empty", got)
	}
}

// categoryNames returns the note's category names, sorted, comma-joined —
// sorted because the desired-set loop in syncNoteCategories iterates a map and
// therefore attaches in random order.
func categoryNames(t *testing.T, st Store, noteID int64, userGUID string) string {
	t.Helper()
	cats, err := st.GetNoteCategories(noteID, userGUID)
	if err != nil {
		t.Fatalf("GetNoteCategories: %v", err)
	}
	names := make([]string, 0, len(cats))
	for _, c := range cats {
		names = append(names, c.Name)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}
