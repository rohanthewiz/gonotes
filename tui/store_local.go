package tui

import (
	"context"
	"errors"
	"time"

	"gonotes/models"
	"gonotes/summarize"
)

// localStore is the in-process implementation: the TUI owns the bytdb files
// and calls the models layer directly, exactly as it did before the Store seam
// existed.
//
// Every method here is a one-line pass-through, and that is the point. The
// seam only earns its keep if the *default* path stays trivially correct;
// anything clever in this file would be a behavior change smuggled in under a
// refactor. The arguments the interface takes were chosen to make that
// possible — where the models function has an extra parameter the TUI always
// passed the same value for (ListNotes' limit/offset), it is supplied here
// rather than pushed onto every caller.
//
// The one exception to "no state here" is the lock-token map, and it is not a
// behavior change so much as the same bookkeeping the HTTP store does: a lease
// is issued with a bearer token, and whoever took the lease has to keep the
// token to renew, release, or write under it. Holding it in the store rather
// than passing it through every screen is what keeps the token out of five
// signatures — see lockTokens in lock.go.
type localStore struct {
	tokens *lockTokens
}

// NewLocalStore returns a Store backed by the process's own bytdb databases.
// models.InitDB must have succeeded before any method is called.
func NewLocalStore() Store { return &localStore{tokens: newLockTokens()} }

// ---- Session ---------------------------------------------------------------

// ResumeSession never resumes: with direct database access there is no session
// to resume, only a password to check. Returning (nil, nil) sends the caller
// to the login screen.
func (s *localStore) ResumeSession() (*models.User, error) { return nil, nil }

func (s *localStore) ListUsernames() ([]string, error) { return models.ListUsernames() }

func (s *localStore) AuthenticateUser(username, password string) (*models.User, error) {
	return models.AuthenticateUser(models.UserLoginInput{Username: username, Password: password})
}

func (s *localStore) CreateUser(username, password string) (*models.User, error) {
	return models.CreateUser(models.UserRegisterInput{Username: username, Password: password})
}

// ---- Notes -----------------------------------------------------------------

// ListNotes passes limit/offset 0, which the models layer reads as "no cap".
func (s *localStore) ListNotes(userGUID string) ([]models.Note, error) {
	return models.ListNotes(userGUID, 0, 0)
}

func (s *localStore) GetCategoryNotes(categoryID int64, userGUID string) ([]models.Note, error) {
	return models.GetCategoryNotes(categoryID, userGUID)
}

func (s *localStore) GetCategorySubcategoryNotes(categoryName string, subcategories []string, match models.SubcategoryMatch, userGUID string) ([]models.Note, error) {
	// The models function already special-cases an empty subcategory list as
	// "the whole category", so no branch is needed here.
	return models.GetNotesByCategorySubcategoryMatch(categoryName, subcategories, match, userGUID)
}

func (s *localStore) GetNoteByID(id int64, userGUID string) (*models.Note, error) {
	return models.GetNoteByID(id, userGUID)
}

func (s *localStore) CreateNote(input models.NoteInput, userGUID string) (*models.Note, error) {
	return models.CreateNote(input, userGUID)
}

// UpdateNote is the one write that checks the lock before delegating — the
// same check web/api/notes.go performs on the HTTP path.
//
// It looks redundant in local mode, where bytdb's single-process rule means
// this TUI is the only session there is, and in the common case it costs one
// map lookup that always passes. It is here so the invariant "no write lands
// past a foreign lock" holds at the seam rather than in one of its two
// implementations. A rule that is true on one side of an interface and merely
// customary on the other is a rule that stops being true the first time
// somebody adds a third implementation.
func (s *localStore) UpdateNote(id int64, input models.NoteInput, userGUID string) (*models.Note, error) {
	if err := models.AuthorizeNoteWrite(id, s.tokens.get(id)); err != nil {
		return nil, err
	}
	return models.UpdateNote(id, input, userGUID)
}

func (s *localStore) DeleteNote(id int64, userGUID string) (bool, error) {
	if err := models.AuthorizeNoteWrite(id, s.tokens.get(id)); err != nil {
		return false, err
	}
	deleted, err := models.DeleteNote(id, userGUID)
	if deleted {
		// The note is gone; its lease is meaningless. Drop both sides so the
		// registry and this store's bookkeeping agree.
		models.ReleaseNoteLock(id, s.tokens.get(id))
		s.tokens.clear(id)
	}
	return deleted, err
}

func (s *localStore) ToggleNoteFlag(id int64, userGUID string) (*models.Note, error) {
	if err := models.AuthorizeNoteWrite(id, s.tokens.get(id)); err != nil {
		return nil, err
	}
	return models.ToggleNoteFlag(id, userGUID)
}

// ---- Advanced search --------------------------------------------------------

// QueryNotes parses and runs the query in-process. The QueryOptions are left
// empty on purpose: the query text carries its own LIMIT and ORDER BY, and a
// TUI showing a filtered list wants every match, not a page of them.
func (s *localStore) QueryNotes(query, userGUID string) ([]models.Note, error) {
	res, err := models.QueryNotes(query, userGUID, models.QueryOptions{})
	if err != nil {
		return nil, err
	}
	return res.Notes, nil
}

// CompleteQuery cannot fail locally — the completer answers from the catalog
// and whatever data it can read — so the error is always nil and exists only to
// match the interface the HTTP store needs.
func (s *localStore) CompleteQuery(query string, pos int, userGUID string) (*models.QueryCompletion, error) {
	return models.CompleteQuery(query, pos, userGUID), nil
}

// RecordQuery writes the history row in-process, into the same table the web
// UI's POST /notes/query/history reaches.
func (s *localStore) RecordQuery(query, userGUID string) error {
	return models.RecordQueryHistory(userGUID, query)
}

// SaveQuery names a query in-process; the same models call the web UI's
// POST /notes/query/saved makes, parse check included.
func (s *localStore) SaveQuery(name, query, userGUID string) (*models.SavedQuery, error) {
	return models.SaveNamedQuery(userGUID, name, query)
}

// DeleteSavedQuery forgets a row in-process. ErrSavedQueryNotFound is folded
// into success to match the interface's contract (and the HTTP store, which
// treats the server's 404 the same way).
func (s *localStore) DeleteSavedQuery(id int64, userGUID string) error {
	err := models.DeleteSavedQuery(userGUID, id)
	if errors.Is(err, models.ErrSavedQueryNotFound) {
		return nil
	}
	return err
}

// ---- Categories ------------------------------------------------------------

func (s *localStore) ListCategories(userGUID string) ([]models.Category, error) {
	return models.ListCategories(0, 0, userGUID)
}

func (s *localStore) CreateCategory(name, userGUID string) (*models.Category, error) {
	return models.CreateCategory(models.CategoryInput{Name: name}, userGUID)
}

func (s *localStore) DeleteCategory(id int64, userGUID string) error {
	return models.DeleteCategory(id, userGUID)
}

// SetCategorySubcategories carries the category's existing name and description
// into the update. models.UpdateCategory writes all three columns from the
// input, so omitting the description here would silently erase it — the one
// place in this file where a pass-through needs more than the arguments given.
func (s *localStore) SetCategorySubcategories(cat models.Category, subcategories []string, userGUID string) (*models.Category, error) {
	input := models.CategoryInput{Name: cat.Name, Subcategories: subcategories}
	if cat.Description.Valid {
		desc := cat.Description.String
		input.Description = &desc
	}
	return models.UpdateCategory(cat.ID, input, userGUID)
}

func (s *localStore) RenameCategory(cat models.Category, name, userGUID string) (*models.Category, error) {
	input := models.CategoryInput{Name: name, Subcategories: cat.SubcategoryList()}
	if cat.Description.Valid {
		desc := cat.Description.String
		input.Description = &desc
	}
	return models.UpdateCategory(cat.ID, input, userGUID)
}

func (s *localStore) RenameSubcategory(categoryID int64, from, to, userGUID string) (*models.Category, int, error) {
	return models.RenameSubcategory(categoryID, from, to, userGUID)
}

func (s *localStore) SubcategoryNoteCounts(categoryID int64, userGUID string) (map[string]int, error) {
	mappings, err := models.GetAllNoteCategoryMappings(userGUID)
	if err != nil {
		return nil, err
	}
	return countSubcategoryNotes(mappings, categoryID), nil
}

func (s *localStore) GetCategoryByName(name, userGUID string) (*models.Category, error) {
	return models.GetCategoryByName(name, userGUID)
}

func (s *localStore) GetNoteCategories(noteID int64, userGUID string) ([]models.Category, error) {
	return models.GetNoteCategories(noteID, userGUID)
}

func (s *localStore) GetNoteCategoryDetails(noteID int64, userGUID string) ([]models.NoteCategoryDetailOutput, error) {
	return models.GetNoteCategoryDetails(noteID, userGUID)
}

// The five link writers below are gated like UpdateNote, and for the same
// reason the HTTP handlers in web/api/categories.go are: a note's links are
// part of what its edit form holds, and the form's save writes its whole set
// back (SetNoteCategories), undoing any refile that slipped in meanwhile. This
// session's own form passes, because s.tokens holds its token.

func (s *localStore) AddCategoryToNote(noteID, categoryID int64, userGUID string) error {
	if err := models.AuthorizeNoteWrite(noteID, s.tokens.get(noteID)); err != nil {
		return err
	}
	return models.AddCategoryToNote(noteID, categoryID, userGUID)
}

func (s *localStore) AddCategoryToNoteWithSubcategories(noteID, categoryID int64, subcategories []string, userGUID string) error {
	if err := models.AuthorizeNoteWrite(noteID, s.tokens.get(noteID)); err != nil {
		return err
	}
	return models.AddCategoryToNoteWithSubcategories(noteID, categoryID, subcategories, userGUID)
}

func (s *localStore) SetNoteCategorySubcategories(noteID, categoryID int64, subcategories []string) error {
	if err := models.AuthorizeNoteWrite(noteID, s.tokens.get(noteID)); err != nil {
		return err
	}
	return models.UpdateNoteCategorySubcategories(noteID, categoryID, subcategories)
}

func (s *localStore) SetNoteCategories(noteID int64, assignments []models.NoteCategoryAssignment, userGUID string) error {
	if err := models.AuthorizeNoteWrite(noteID, s.tokens.get(noteID)); err != nil {
		return err
	}
	// The changed flag only matters to the HTTP handler's log line.
	_, err := models.SetNoteCategories(noteID, assignments, userGUID)
	return err
}

func (s *localStore) RemoveCategoryFromNote(noteID, categoryID int64) error {
	if err := models.AuthorizeNoteWrite(noteID, s.tokens.get(noteID)); err != nil {
		return err
	}
	return models.RemoveCategoryFromNote(noteID, categoryID)
}

// ---- Note locks --------------------------------------------------------------
//
// These call the very same registry functions the HTTP handlers call, which is
// why the two modes cannot disagree about what a lease means: there is one
// implementation of the protocol, and store_http.go reaches it over a socket
// instead of a function call.

func (s *localStore) AcquireNoteLock(noteID int64, userGUID string, holder models.LockHolder, steal bool) (*models.NoteLock, error) {
	lock, err := models.AcquireNoteLock(noteID, userGUID, holder, steal)
	if err != nil {
		return nil, err
	}
	// Remember the token: from here on, writes to this note carry it and the
	// screens never have to know it exists.
	s.tokens.set(noteID, lock.Token)
	return lock, nil
}

func (s *localStore) RenewNoteLock(noteID int64) (*models.NoteLock, error) {
	lock, err := models.RenewNoteLock(noteID, s.tokens.get(noteID))
	if err != nil {
		// The lease is gone, so the token is worthless. Dropping it here means
		// a subsequent write is correctly refused rather than presenting a
		// token the registry no longer recognizes.
		s.tokens.clear(noteID)
		return nil, err
	}
	return lock, nil
}

func (s *localStore) ReleaseNoteLock(noteID int64) error {
	models.ReleaseNoteLock(noteID, s.tokens.get(noteID))
	s.tokens.clear(noteID)
	return nil
}

func (s *localStore) ReleaseAllNoteLocks() error {
	for noteID, token := range s.tokens.drain() {
		models.ReleaseNoteLock(noteID, token)
	}
	return nil
}

func (s *localStore) GetNoteLock(noteID int64) (*models.NoteLock, error) {
	return models.GetNoteLock(noteID), nil
}

func (s *localStore) ListNoteLocks(userGUID string) ([]models.NoteLock, error) {
	return models.ListNoteLocks(userGUID), nil
}

// ---- Sync ------------------------------------------------------------------
//
// The local store drives the sync client this process started (see runTui). It
// is nil on any installation that has not configured a hub, which is the
// common case — so every method here starts by asking, and "no sync here" is
// answered with a nil status rather than an error.

// BackupStatus: in local mode this process takes the backups itself
// (StartBackupSchedule in runTui), so it reads its own record.
func (s *localStore) BackupStatus() (*models.BackupStatus, error) {
	return models.CurrentBackupStatus(models.LoadBackupConfig())
}

func (s *localStore) SyncStatus() (*models.SyncClientStatus, error) {
	client := models.GetSyncClient()
	if client == nil {
		return nil, nil
	}
	return client.GetStatus(), nil
}

func (s *localStore) SyncNow(compact bool) (*models.SyncClientStatus, error) {
	client := models.GetSyncClient()
	if client == nil {
		return nil, errSyncNotConfigured
	}
	if compact {
		if _, err := client.Compact(); err != nil {
			// The user asked for their changes to go out; how they were packed
			// on the way is the part that failed. Sync anyway and let the
			// cycle's own result be the answer.
			return client.GetStatus(), err
		}
	}
	if err := client.SyncNow(); err != nil {
		return client.GetStatus(), err
	}
	return client.GetStatus(), nil
}

func (s *localStore) SnoozeSync() (*models.SyncClientStatus, error) {
	client := models.GetSyncClient()
	if client == nil {
		return nil, errSyncNotConfigured
	}
	client.Snooze(client.SnoozeDuration())
	return client.GetStatus(), nil
}

func (s *localStore) CompactChanges() (*models.CompactionResult, error) {
	client := models.GetSyncClient()
	if client == nil {
		return nil, errSyncNotConfigured
	}
	return client.Compact()
}

func (s *localStore) SyncAttention() ([]models.SyncIssue, error) {
	client := models.GetSyncClient()
	if client == nil {
		return nil, errSyncNotConfigured
	}
	return client.AttentionItems()
}

func (s *localStore) DismissSyncAttention(entityType, entityGUID string) (*models.SyncClientStatus, error) {
	client := models.GetSyncClient()
	if client == nil {
		return nil, errSyncNotConfigured
	}
	if _, err := client.DismissAttention(entityType, entityGUID); err != nil {
		return nil, err
	}
	return client.GetStatus(), nil
}

// summarizeLocalTimeout bounds the model call made in this process. Matches the
// server's ceiling (web/api/summarize.go) so the same paste behaves the same
// way whichever store is under the TUI.
const summarizeLocalTimeout = 3 * time.Minute

// Summarize runs the local `claude` CLI directly. No server is involved, which
// is the whole point of local mode: a TUI that owns the databases also owns the
// machine, and that machine is where the CLI's credentials live.
func (s *localStore) Summarize(text, model string) (*summarize.Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), summarizeLocalTimeout)
	defer cancel()
	return summarize.Summarize(ctx, text, model)
}

func (s *localStore) DeclineExitSync() error {
	if client := models.GetSyncClient(); client != nil {
		client.DeclineExitSync()
	}
	return nil
}

// Compile-time check: the interface and this implementation must not drift.
var _ Store = (*localStore)(nil)
