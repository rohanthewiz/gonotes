package tui

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gonotes/models"
	"gonotes/summarize"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/rohanthewiz/serr"
)

// httpStore talks to a running GoNotes server over its v1 REST API.
//
// This is the mode a cats-hosted TUI runs in: bytdb is single-process, so when
// the server (or the MacApp that embeds it) already holds the data directory,
// HTTP is the only safe path to the same notes. See store.go for the split.
//
// Conventions are lifted wholesale from scripts/gn-clip.sh, which has been the
// de-facto API client for a while — same env vars, same token cache file, same
// find-or-create category dance. Anything a user already configured for
// gn-clip works here unchanged.
//
// Concurrency: every Store call happens inside a tea.Cmd, and Bubble Tea runs
// those on their own goroutines, so two calls can be in flight at once. The
// mutex guards the token and the cached credentials — the http.Client itself
// is already safe for concurrent use.
type httpStore struct {
	baseURL   string
	hc        *http.Client
	tokenFile string

	mu       sync.Mutex
	token    string
	username string // remembered from the last successful login, for silent re-auth
	password string

	// refreshCheckedAt throttles maybeRefreshToken to one look an hour.
	refreshCheckedAt time.Time
	// onExpired is called when a 401 could not be recovered silently (a
	// resumed session holds no password). The TUI sets it to post
	// sessionExpiredMsg, which asks for the password over the current
	// screen instead of the user having to restart and lose it (N-068).
	onExpired func()

	// tokens are the note-lock bearer tokens this session holds, one per
	// locked note. The store attaches the right one to each write by note id,
	// which is why no Store method takes a lock token — see lockTokens.
	tokens *lockTokens

	// hcSlow carries the summarize call only; see the note where it is built.
	hcSlow *http.Client
}

// Environment variables, all shared with gn-clip.sh.
const (
	envURL          = "GONOTES_URL"
	envUser         = "GONOTES_USER"
	envSyncUser     = "GONOTES_SYNC_USERNAME"
	envPassword     = "GONOTES_PASSWORD"
	envPasswordB64  = "GONOTES_SYNC_PASSWORD_B64"
	envTokenFile    = "GONOTES_TOKEN_FILE"
	envRegistration = "GONOTES_REGISTRATION_SECRET"
)

// DefaultServerURL is where a locally running GoNotes server listens.
const DefaultServerURL = "http://localhost:8444"

// ServerURL returns the base URL the TUI should probe and, if the probe
// succeeds, talk to.
func ServerURL() string {
	url, _ := serverURL()
	return url
}

// ServerURLIsExplicit reports whether the URL came from GONOTES_URL rather than
// from the built-in default.
//
// The distinction decides how much the launch is allowed to second-guess a
// server that answers. A URL the user set is an instruction — possibly to a
// server on another machine, whose data directory is a path in someone else's
// filesystem and means nothing here — so it is honored as given. The default
// URL is a GUESS that a local server is holding these files, and a guess is
// exactly what deserves to be checked. See runTui.
func ServerURLIsExplicit() bool {
	_, explicit := serverURL()
	return explicit
}

func serverURL() (url string, explicit bool) {
	if u := strings.TrimRight(strings.TrimSpace(os.Getenv(envURL)), "/"); u != "" {
		return u, true
	}
	return DefaultServerURL, false
}

// NewHTTPStore returns a Store that reaches the server at baseURL.
//
// Nothing is contacted here — construction is pure so main.go can decide the
// mode from the health probe alone and so tests can point the store at an
// httptest.Server with no side effects.
func NewHTTPStore(baseURL string) Store {
	return &httpStore{
		baseURL: strings.TrimRight(baseURL, "/"),
		// The timeout is generous compared with the probe's: this covers real
		// work (a note save with a long body), not a liveness check.
		hc: &http.Client{Timeout: 15 * time.Second},
		// A second client for the one call that waits on a model rather than on
		// a database. Separate rather than a raised timeout on hc, because a
		// three-minute ceiling on ordinary note traffic would turn a dead server
		// into a TUI that appears to hang.
		hcSlow:    &http.Client{Timeout: summarizeHTTPTimeout},
		tokenFile: tokenFilePath(baseURL),
		tokens:    newLockTokens(),
	}
}

// tokenFilePath resolves the JWT cache location, honoring the same override
// gn-clip.sh does. A failure to find HOME is not fatal: an empty path simply
// disables caching, and every launch logs in afresh.
//
// The cache is per server (N-080). One file for every server meant a TUI
// pointed at a second server sent it the first one's token. The default
// server keeps ".api_token", the file gn-clip.sh shares; any other gets
// ".api_token-<8 hex of the URL's sha256>". GONOTES_TOKEN_FILE, when set, is
// used as given: whoever set it chose the file.
func tokenFilePath(baseURL string) string {
	if p := strings.TrimSpace(os.Getenv(envTokenFile)); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	name := ".api_token"
	if u := strings.TrimRight(strings.TrimSpace(baseURL), "/"); u != "" && u != DefaultServerURL {
		sum := sha256.Sum256([]byte(u))
		name += "-" + hex.EncodeToString(sum[:4])
	}
	return filepath.Join(home, ".gonotes", name)
}

// ---- Health probe ----------------------------------------------------------

// ServerInfo is what a successful probe learned about the server that answered.
type ServerInfo struct {
	// DataDir is the absolute, symlink-resolved directory whose databases that
	// server owns, as it reported them — or "" when it did not say, which is
	// what every GoNotes server before this field did. Empty means UNKNOWN and
	// must never be compared as if it were a path: two servers that both keep
	// quiet are not thereby serving the same notes.
	DataDir string
}

// ProbeServer reports whether a GoNotes server is answering at baseURL, and
// what it says about itself.
//
// The check is deliberately stricter than "something returned 200": port 8444
// could be held by anything, and guessing wrong means the TUI starts in HTTP
// mode against a stranger. The response must be the GoNotes envelope with
// success true and data.status == "ok", which no unrelated service will
// produce by accident.
//
// Answering is only half of what the caller needs, which is why this returns
// ServerInfo rather than a bare bool — see the identity check in runTui.
func ProbeServer(baseURL string, timeout time.Duration) (ServerInfo, bool) {
	hc := &http.Client{Timeout: timeout}
	resp, err := hc.Get(strings.TrimRight(baseURL, "/") + "/api/v1/health")
	if err != nil {
		return ServerInfo{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ServerInfo{}, false
	}

	// Cap the read: a hostile or merely confused endpoint must not be able to
	// stall startup by streaming forever.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return ServerInfo{}, false
	}

	var env struct {
		Success bool `json:"success"`
		Data    struct {
			Status  string `json:"status"`
			DataDir string `json:"data_dir"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return ServerInfo{}, false
	}
	if !env.Success || env.Data.Status != "ok" {
		return ServerInfo{}, false
	}
	// A missing data_dir is not a failed probe: every server built before the
	// field omits it, and refusing those would break the launch this whole path
	// exists to make work. It travels as an empty string, and the caller decides
	// what to do knowing nothing.
	return ServerInfo{DataDir: env.Data.DataDir}, true
}

// ---- Transport -------------------------------------------------------------

// apiEnvelope mirrors web/api.APIResponse. Data stays raw so each caller
// decodes it into the shape that endpoint actually returns.
type apiEnvelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// apiError carries the HTTP status alongside the server's message, because
// several callers need to tell "not found" apart from "went wrong": a missing
// note is a nil return, not an error the status bar should shout about.
type apiError struct {
	status  int
	message string
	// data is the envelope's data field on a FAILED response, kept raw. Only
	// the 409s use it, and they need it: a conflict's whole value to the user
	// is in the detail (who holds the lock, what the note looks like now), and
	// discarding it here would leave the TUI with a sentence where it needs a
	// decision. See asConflictError.
	data json.RawMessage
}

func (e *apiError) Error() string {
	if e.message == "" {
		return "server returned " + strconv.Itoa(e.status)
	}
	return e.message
}

// isNotFound reports whether err is a 404 from the API.
func isNotFound(err error) bool {
	var ae *apiError
	if ok := asAPIError(err, &ae); ok {
		return ae.status == http.StatusNotFound
	}
	return false
}

// ---- Conflicts -------------------------------------------------------------

// conflictDetail is the shape web/api's 409 bodies share: a reason tag that
// says which of the two conflict kinds this is, plus the fields that kind
// carries. One struct rather than two, because the tag has to be read before
// the rest can be interpreted and a single decode is simpler than a probe.
type conflictDetail struct {
	Reason          string             `json:"reason"` // "locked" | "lost" | "stale" | "notes_locked"
	Lock            *models.NoteLock   `json:"lock,omitempty"`
	Locks           []*models.NoteLock `json:"locks,omitempty"` // "notes_locked" only
	ExpectedVersion int64              `json:"expected_version,omitempty"`
	Current         *models.NoteOutput `json:"current,omitempty"`
}

// asConflictError converts a 409 from the API into the SAME typed error the
// local store raises by calling the models layer directly.
//
// This function is the entire reason a screen can handle contention without
// knowing which mode it is in. models.AcquireNoteLock returns a
// *models.NoteLockedError; over HTTP that same condition arrives as a status
// code and a JSON body, and if it stayed in that form every screen would need
// two branches for every conflict. Translating once, here, is what makes
// lockedBy and staleWrite (lock.go) work identically on both sides of the seam.
//
// Returns nil when err is not a conflict, so callers can write:
//
//	if c := asConflictError(err); c != nil { return nil, c }
func asConflictError(err error) error {
	var ae *apiError
	if !asAPIError(err, &ae) || ae.status != http.StatusConflict {
		return nil
	}

	var detail conflictDetail
	if len(ae.data) > 0 {
		// A body that will not decode is not worth failing over — the status
		// code alone already establishes that this was a conflict, and the
		// fallbacks below produce a usable (if vaguer) error.
		_ = json.Unmarshal(ae.data, &detail)
	}

	switch detail.Reason {
	case "stale":
		stale := &models.StaleWriteError{ExpectedVersion: detail.ExpectedVersion}
		if detail.Current != nil {
			note := noteFromOutput(*detail.Current)
			stale.Current = &note
		}
		return stale
	case "notes_locked":
		// A bulk write (subcategory rename) refused because notes it would
		// touch are open in edit forms. It must not become a NoteLockedError:
		// lockedBy would match that and offer the one-note contention dialog,
		// which has nothing to offer a rename of many notes.
		return &models.NotesLockedError{Locks: detail.Locks}
	default:
		// "locked", "lost", and anything unrecognized. A conflict with no
		// reason we know is still somebody else holding the note — that is what
		// 409 means on these endpoints — and Lock may legitimately be nil (the
		// holder released between the refusal and the report), which
		// NoteLockedError already renders sensibly.
		return &models.NoteLockedError{Lock: detail.Lock}
	}
}

// asAPIError unwraps err looking for an *apiError. serr wraps errors, so a
// plain type assertion is not enough.
func asAPIError(err error, target **apiError) bool {
	for err != nil {
		if ae, ok := err.(*apiError); ok {
			*target = ae
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// request performs one authenticated API call and decodes the envelope's data
// into out (which may be nil when the caller only cares that it succeeded).
//
// The 401 path is the interesting one. JWTs expire, and a TUI can sit open for
// days, so a single silent re-login is attempted with the credentials from the
// last successful login (or from the environment) and the call is retried
// once. If that fails the error propagates and the user sees it — there is no
// retry loop, because a wrong password would otherwise be re-sent forever.
func (s *httpStore) request(method, path string, body, out any) error {
	return s.requestH(method, path, body, out, nil)
}

// requestH is request with extra headers — today, only the lock token.
//
// A separate entry point rather than a variadic on request, so that the
// hundred existing call sites keep reading as they did and the handful that
// carry a lock are visibly the ones that do.
func (s *httpStore) requestH(method, path string, body, out any, headers map[string]string) error {
	return s.requestHC(s.hc, method, path, body, out, headers)
}

// requestHC is requestH on a caller-supplied client. It exists for the one call
// that cannot live under the shared client's 15-second timeout — summarizing,
// which waits on a model — and keeps that call on the same auth, envelope and
// re-login path as everything else rather than hand-rolling a second one.
func (s *httpStore) requestHC(hc *http.Client, method, path string, body, out any, headers map[string]string) error {
	s.maybeRefreshToken()
	err := s.requestOnceHC(hc, method, path, body, out, headers)
	var ae *apiError
	if !asAPIError(err, &ae) || ae.status != http.StatusUnauthorized {
		return err
	}

	if relogErr := s.reauthenticate(); relogErr != nil {
		// Nothing to sign in again with (a resumed session keeps no password):
		// tell the UI, which asks for it in place. The action itself still
		// fails with the original 401, which is what happened to it.
		s.mu.Lock()
		notify := s.onExpired
		s.mu.Unlock()
		if notify != nil {
			notify()
		}
		return err
	}
	return s.requestOnceHC(hc, method, path, body, out, headers)
}

// SetSessionExpiredHandler installs the callback for a 401 that could not be
// recovered silently. See onExpired.
func (s *httpStore) SetSessionExpiredHandler(fn func()) {
	s.mu.Lock()
	s.onExpired = fn
	s.mu.Unlock()
}

// tokenRefreshAge is how old a token gets before a request in use renews it.
// Tokens last models.TokenExpirationHours (7 days); /auth/refresh issues a
// fresh one for a still-valid token, and was never called, so a TUI in daily
// use was signed out a week after it signed in, and a resumed one, holding
// no password, had to be restarted (N-068).
const tokenRefreshAge = 24 * time.Hour

// maybeRefreshToken renews the session token when it is over a day old,
// looking at most once an hour. It runs before a request, so a TUI in use
// stays signed in and one left idle expires a week after its last use.
// Failures are ignored: the request that follows meets the 401 and the
// usual recovery.
func (s *httpStore) maybeRefreshToken() {
	s.mu.Lock()
	tok := s.token
	due := tok != "" && time.Since(s.refreshCheckedAt) >= time.Hour
	if due {
		s.refreshCheckedAt = time.Now()
	}
	s.mu.Unlock()
	if !due {
		return
	}

	claims := &models.TokenClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(tok, claims); err != nil ||
		claims.IssuedAt == nil || claims.ExpiresAt == nil {
		return
	}
	if time.Since(claims.IssuedAt.Time) < tokenRefreshAge || time.Now().After(claims.ExpiresAt.Time) {
		return
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := s.requestOnce(http.MethodPost, "/api/v1/auth/refresh", nil, &out, nil); err != nil || out.Token == "" {
		return
	}
	s.mu.Lock()
	if s.token == tok { // a login meanwhile wins
		s.token = out.Token
	}
	s.mu.Unlock()
	s.cacheToken(out.Token)
}

func (s *httpStore) requestOnce(method, path string, body, out any, headers map[string]string) error {
	return s.requestOnceHC(s.hc, method, path, body, out, headers)
}

func (s *httpStore) requestOnceHC(hc *http.Client, method, path string, body, out any, headers map[string]string) error {
	var rdr io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return serr.Wrap(err, "failed to encode request body", "path", path)
		}
		rdr = bytes.NewReader(buf)
	}

	req, err := http.NewRequest(method, s.baseURL+path, rdr)
	if err != nil {
		return serr.Wrap(err, "failed to build request", "path", path)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}

	s.mu.Lock()
	tok := s.token
	s.mu.Unlock()
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := hc.Do(req)
	if err != nil {
		return serr.Wrap(err, "request to GoNotes server failed", "path", path)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return serr.Wrap(err, "failed to read response", "path", path)
	}

	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		// A non-JSON body means we are not talking to GoNotes (a proxy error
		// page, say). Surface the status rather than a decode error.
		return &apiError{status: resp.StatusCode, message: "unexpected response from " + s.baseURL + path}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !env.Success {
		return &apiError{status: resp.StatusCode, message: env.Error, data: env.Data}
	}
	if out == nil || len(env.Data) == 0 {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return serr.Wrap(err, "failed to decode response data", "path", path)
	}
	return nil
}

// ---- Authentication --------------------------------------------------------

// authResponse mirrors web/api.AuthResponse.
type authResponse struct {
	User  models.UserOutput `json:"user"`
	Token string            `json:"token"`
}

// login exchanges credentials for a JWT, remembering both: the token for
// subsequent calls, the credentials so an expired token can be renewed without
// interrupting the user.
//
// Holding the password in memory is a real (if small) cost. It is accepted
// because the alternative is worse: a TUI that dies on a token expiry mid-edit,
// or one that prompts again for a password already sitting in a textinput
// belonging to the same process.
func (s *httpStore) login(username, password string) (*models.User, error) {
	var out authResponse
	err := s.requestOnce(http.MethodPost, "/api/v1/auth/login",
		map[string]string{"username": username, "password": password}, &out, nil)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.token = out.Token
	s.username = username
	s.password = password
	s.mu.Unlock()

	s.cacheToken(out.Token)
	return userFromOutput(out.User), nil
}

// reauthenticate refreshes the token after a 401, preferring the credentials
// the user actually logged in with and falling back to the environment (the
// unattended case: a cats plugin tab whose token was cached long ago).
func (s *httpStore) reauthenticate() error {
	s.mu.Lock()
	user, pass := s.username, s.password
	s.mu.Unlock()

	if user == "" || pass == "" {
		user, pass = envCredentials()
	}
	if user == "" || pass == "" {
		return serr.New("no credentials available to re-authenticate")
	}
	_, err := s.login(user, pass)
	return err
}

// envCredentials reads the credential pair gn-clip.sh uses, including the
// base64 form a configured sync spoke already holds.
func envCredentials() (username, password string) {
	username = strings.TrimSpace(os.Getenv(envUser))
	if username == "" {
		username = strings.TrimSpace(os.Getenv(envSyncUser))
	}

	password = os.Getenv(envPassword)
	if password == "" {
		if b64 := strings.TrimSpace(os.Getenv(envPasswordB64)); b64 != "" {
			if decoded, err := base64.StdEncoding.DecodeString(b64); err == nil {
				password = string(decoded)
			}
		}
	}
	return username, password
}

// cacheToken writes the JWT so back-to-back TUI launches don't each need a
// password. Best-effort by design — a read-only HOME must not break the TUI —
// and 0600 with a 0700 parent, matching gn-clip.sh's umask 077.
func (s *httpStore) cacheToken(token string) {
	if s.tokenFile == "" || token == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.tokenFile), 0o700); err != nil {
		return
	}
	_ = os.WriteFile(s.tokenFile, []byte(token), 0o600)
}

func (s *httpStore) readCachedToken() string {
	if s.tokenFile == "" {
		return ""
	}
	b, err := os.ReadFile(s.tokenFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// ---- Store: session --------------------------------------------------------

// ResumeSession gets the user past the login screen without typing, in the two
// situations where that is possible and safe:
//
//  1. A cached JWT that /auth/me still accepts. This is the common case for a
//     second launch, and the reason the token file exists.
//  2. A full credential pair in the environment. This is the unattended case —
//     a cats plugin tab or a scripted launch — and it is opt-in by definition,
//     since the user had to put the password there.
//
// Any failure returns (nil, nil): "could not resume" is not an error worth
// showing, it just means the login screen appears as normal.
func (s *httpStore) ResumeSession() (*models.User, error) {
	if tok := s.readCachedToken(); tok != "" {
		s.mu.Lock()
		s.token = tok
		s.mu.Unlock()

		var out models.UserOutput
		// requestOnce, not request: a 401 here means the cached token is stale,
		// which is exactly what the credential fallback below handles. Going
		// through the retry path would just duplicate it.
		if err := s.requestOnce(http.MethodGet, "/api/v1/auth/me", nil, &out, nil); err == nil {
			return userFromOutput(out), nil
		}

		// Stale token — drop it so no later call sends it.
		s.mu.Lock()
		s.token = ""
		s.mu.Unlock()
	}

	if user, pass := envCredentials(); user != "" && pass != "" {
		u, err := s.login(user, pass)
		if err != nil {
			return nil, nil
		}
		return u, nil
	}
	return nil, nil
}

// ListUsernames always declines. See ErrNoUserList for the reasoning.
func (s *httpStore) ListUsernames() ([]string, error) { return nil, ErrNoUserList }

func (s *httpStore) AuthenticateUser(username, password string) (*models.User, error) {
	return s.login(username, password)
}

// CreateUser registers an account. Past the first user the server gates
// registration behind an invite token or a shared secret; the secret is passed
// through from the environment when present, which is the only one of the two
// a TUI could plausibly hold.
func (s *httpStore) CreateUser(username, password string) (*models.User, error) {
	payload := map[string]string{"username": username, "password": password}
	if secret := strings.TrimSpace(os.Getenv(envRegistration)); secret != "" {
		payload["registration_secret"] = secret
	}

	var out authResponse
	if err := s.requestOnce(http.MethodPost, "/api/v1/auth/register", payload, &out, nil); err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.token = out.Token
	s.username = username
	s.password = password
	s.mu.Unlock()

	s.cacheToken(out.Token)
	return userFromOutput(out.User), nil
}

// ---- Store: notes ----------------------------------------------------------

// The userGUID arguments go unused in this file: the server derives ownership
// from the JWT and scopes every query itself. They stay in the signatures
// because the local store genuinely needs them, and a Store whose two
// implementations took different arguments would not be a seam.

func (s *httpStore) ListNotes(_ string) ([]models.Note, error) {
	var out []models.NoteOutput
	if err := s.request(http.MethodGet, "/api/v1/notes", nil, &out); err != nil {
		return nil, serr.Wrap(err, "failed to list notes")
	}
	return notesFromOutputs(out), nil
}

// GetCategoryNotes uses the category's own notes endpoint rather than
// /notes?cat=<name>, so no name lookup is needed and a rename mid-session
// can't silently return the wrong set.
func (s *httpStore) GetCategoryNotes(categoryID int64, _ string) ([]models.Note, error) {
	var out []models.NoteOutput
	path := "/api/v1/categories/" + strconv.FormatInt(categoryID, 10) + "/notes"
	if err := s.request(http.MethodGet, path, nil, &out); err != nil {
		return nil, serr.Wrap(err, "failed to list category notes")
	}
	return notesFromOutputs(out), nil
}

// GetCategorySubcategoryNotes is the one read that has to go through
// /notes?cat=<name>, because the subcategory filter exists nowhere else in the
// API: /categories/:id/notes takes no parameters. The web UI reaches the same
// filter through this endpoint (see the subcats[] parsing in web/api/notes.go),
// so this is the shape the server is already exercised with.
//
// subcats[] is repeated once per subcategory rather than sent as a
// comma-joined value — the handler reads url.Values["subcats[]"], so a comma
// would arrive as one subcategory whose name happens to contain a comma, and
// the filter (which in AND mode requires ALL of them) would then match nothing.
//
// subcats_mode is sent only for OR. Leaving it off for AND keeps the request
// byte-identical to what this client sent before the mode existed, so a newer
// TUI against an older server still gets AND — and an older server that
// ignores the parameter would also answer an OR request with AND, which is the
// narrower (never the wider) of the two results.
func (s *httpStore) GetCategorySubcategoryNotes(categoryName string, subcategories []string, match models.SubcategoryMatch, _ string) ([]models.Note, error) {
	q := url.Values{}
	q.Set("cat", categoryName)
	for _, sub := range subcategories {
		q.Add("subcats[]", sub)
	}
	if match == models.MatchAnySubcategory {
		q.Set("subcats_mode", match.String())
	}

	var out []models.NoteOutput
	if err := s.request(http.MethodGet, "/api/v1/notes?"+q.Encode(), nil, &out); err != nil {
		return nil, serr.Wrap(err, "failed to list category notes by subcategory")
	}
	return notesFromOutputs(out), nil
}

func (s *httpStore) GetNoteByID(id int64, _ string) (*models.Note, error) {
	var out models.NoteOutput
	err := s.request(http.MethodGet, "/api/v1/notes/"+strconv.FormatInt(id, 10), nil, &out)
	if isNotFound(err) {
		return nil, nil // contract: missing is not an error
	}
	if err != nil {
		return nil, serr.Wrap(err, "failed to load note")
	}
	note := noteFromOutput(out)
	return &note, nil
}

// CreateNote fills in a GUID when the caller left it blank, matching what the
// local path does — the models layer expects the caller to supply one, and so
// does the API.
func (s *httpStore) CreateNote(input models.NoteInput, _ string) (*models.Note, error) {
	if input.GUID == "" {
		input.GUID = uuid.New().String()
	}
	var out models.NoteOutput
	if err := s.request(http.MethodPost, "/api/v1/notes", input, &out); err != nil {
		return nil, serr.Wrap(err, "failed to create note")
	}
	note := noteFromOutput(out)
	return &note, nil
}

// lockHeaders returns the lock token header for a note, or nil when this
// session holds no lease on it. nil is the right answer for an unlocked note:
// the server only demands a token when somebody actually holds the note.
func (s *httpStore) lockHeaders(noteID int64) map[string]string {
	tok := s.tokens.get(noteID)
	if tok == "" {
		return nil
	}
	return map[string]string{lockHeaderName: tok}
}

// lockHeaderName mirrors api.LockHeaderName. Duplicated as a constant rather
// than imported because the TUI must not depend on the web package — a TUI
// built against a server it talks to only over HTTP has no business linking
// that server's handlers.
const lockHeaderName = "X-GoNotes-Lock"

// UpdateNote carries two things the plain PUT does not: this session's lock
// token, and (via input.ExpectedVersion, set by the caller) the version it
// loaded. The first says "I am the session that claimed this note", the second
// says "and it had not changed when I started". Either can independently
// refuse the write with a 409, which arrives here as a typed error.
func (s *httpStore) UpdateNote(id int64, input models.NoteInput, _ string) (*models.Note, error) {
	var out models.NoteOutput
	err := s.requestH(http.MethodPut, "/api/v1/notes/"+strconv.FormatInt(id, 10),
		input, &out, s.lockHeaders(id))
	if isNotFound(err) {
		return nil, nil
	}
	if conflict := asConflictError(err); conflict != nil {
		// Deliberately NOT wrapped: the screens test this with errors.As, and
		// the message a conflict carries is already the one to show.
		return nil, conflict
	}
	if err != nil {
		return nil, serr.Wrap(err, "failed to update note")
	}
	note := noteFromOutput(out)
	return &note, nil
}

func (s *httpStore) DeleteNote(id int64, _ string) (bool, error) {
	err := s.requestH(http.MethodDelete, "/api/v1/notes/"+strconv.FormatInt(id, 10),
		nil, nil, s.lockHeaders(id))
	if isNotFound(err) {
		return false, nil
	}
	if conflict := asConflictError(err); conflict != nil {
		return false, conflict
	}
	if err != nil {
		return false, serr.Wrap(err, "failed to delete note")
	}
	// The server drops the lease on a successful delete; drop our side of the
	// bookkeeping to match, so a stale token never rides along on a later id.
	s.tokens.clear(id)
	return true, nil
}

func (s *httpStore) ToggleNoteFlag(id int64, _ string) (*models.Note, error) {
	var out models.NoteOutput
	err := s.requestH(http.MethodPut, "/api/v1/notes/"+strconv.FormatInt(id, 10)+"/flag",
		nil, &out, s.lockHeaders(id))
	if isNotFound(err) {
		return nil, nil
	}
	if conflict := asConflictError(err); conflict != nil {
		return nil, conflict
	}
	if err != nil {
		return nil, serr.Wrap(err, "failed to toggle flag")
	}
	note := noteFromOutput(out)
	return &note, nil
}

// ---- Store: advanced search --------------------------------------------------

// queryResponse mirrors api.QueryNotesResponse. Only the fields the TUI acts
// on are decoded; the rest of the envelope (timings, the normalized form) is
// the web UI's business.
type queryResponse struct {
	Notes   []models.NoteOutput `json:"notes"`
	Matched int                 `json:"matched"`
	Scanned int                 `json:"scanned"`
}

// QueryNotes runs an advanced query on the server that owns the notes.
//
// The interesting part is the error. A syntax error arrives as a 400 whose
// envelope data is the models.QueryError — position, length and all — and
// recovering it here is what makes the two stores behave identically: the query
// screen underlines the mistake in HTTP mode exactly as it does locally,
// instead of getting a sentence where the local path gets a structure.
func (s *httpStore) QueryNotes(query, _ string) ([]models.Note, error) {
	q := url.Values{}
	q.Set("q", query)

	var out queryResponse
	err := s.request(http.MethodGet, "/api/v1/notes/query?"+q.Encode(), nil, &out)
	if err != nil {
		if qe := asQueryError(err); qe != nil {
			return nil, qe
		}
		return nil, serr.Wrap(err, "failed to run query")
	}
	return notesFromOutputs(out.Notes), nil
}

// CompleteQuery asks the server what belongs at the cursor. It goes over the
// wire on every keystroke, which is the price of completing against the hub's
// real categories and tags rather than a list this process guessed at; the
// response is a few hundred bytes and the endpoint does no parsing.
func (s *httpStore) CompleteQuery(query string, pos int, _ string) (*models.QueryCompletion, error) {
	q := url.Values{}
	q.Set("q", query)
	q.Set("pos", strconv.Itoa(pos))

	var out models.QueryCompletion
	if err := s.request(http.MethodGet, "/api/v1/notes/query/complete?"+q.Encode(), nil, &out); err != nil {
		return nil, serr.Wrap(err, "failed to fetch completions")
	}
	return &out, nil
}

// RecordQuery posts a deliberate run to the server's history, so a query run
// here shows up as "recent" in the web bar too (and the other way round).
func (s *httpStore) RecordQuery(query, _ string) error {
	body := map[string]string{"query": query}
	if err := s.request(http.MethodPost, "/api/v1/notes/query/history", body, nil); err != nil {
		return serr.Wrap(err, "failed to record query history")
	}
	return nil
}

// saveQueryBody mirrors api.saveQueryRequest.
type saveQueryBody struct {
	Name  string `json:"name"`
	Query string `json:"query"`
}

// SaveQuery names a query on the server, so it shows up as ☆ in the web bar
// too. A parse failure comes back as the positioned 400 a run gives and is
// recovered with asQueryError, for the same reason QueryNotes does it: the
// screen underlines the mistake identically in both modes. Any other 400 (no
// name, too long) is left as the apiError, whose Error() is the server's
// sentence — already the reason the user needs.
func (s *httpStore) SaveQuery(name, query, _ string) (*models.SavedQuery, error) {
	var out models.SavedQuery
	err := s.request(http.MethodPost, "/api/v1/notes/query/saved", saveQueryBody{Name: name, Query: query}, &out)
	if err != nil {
		if qe := asQueryError(err); qe != nil {
			return nil, qe
		}
		return nil, serr.Wrap(err, "failed to save query")
	}
	return &out, nil
}

// DeleteSavedQuery forgets a saved or history row on the server. A 404 means
// the row is already gone — forgotten from another front end, or pruned off
// the end of history since the popup was drawn — which is the outcome asked
// for, so it is not reported. The web bar makes the same call.
func (s *httpStore) DeleteSavedQuery(id int64, _ string) error {
	path := "/api/v1/notes/query/saved/" + strconv.FormatInt(id, 10)
	if err := s.request(http.MethodDelete, path, nil, nil); err != nil {
		if isNotFound(err) {
			return nil
		}
		return serr.Wrap(err, "failed to forget saved query")
	}
	return nil
}

// asQueryError recovers a *models.QueryError from a 400's envelope data,
// returning nil when the error was anything else. The status check matters:
// only the query endpoints put a QueryError in `data`, and a 409's conflict
// detail would otherwise decode into a QueryError full of zero values —
// syntactically valid, entirely wrong.
func asQueryError(err error) *models.QueryError {
	var ae *apiError
	if !asAPIError(err, &ae) || ae.status != http.StatusBadRequest || len(ae.data) == 0 {
		return nil
	}
	var qe models.QueryError
	if jsonErr := json.Unmarshal(ae.data, &qe); jsonErr != nil || qe.Msg == "" {
		return nil
	}
	return &qe
}

// ---- Store: note locks -------------------------------------------------------

// lockAcquireBody mirrors api.lockAcquireRequest.
type lockAcquireBody struct {
	SessionID  string `json:"session_id"`
	Label      string `json:"label,omitempty"`
	Host       string `json:"host,omitempty"`
	PaneHandle string `json:"pane_handle,omitempty"`
	Client     string `json:"client,omitempty"`
}

func (s *httpStore) AcquireNoteLock(noteID int64, _ string, holder models.LockHolder, steal bool) (*models.NoteLock, error) {
	path := "/api/v1/notes/" + strconv.FormatInt(noteID, 10) + "/lock"
	if steal {
		path += "?steal=true"
	}

	var lock models.NoteLock
	err := s.request(http.MethodPost, path, lockAcquireBody{
		SessionID:  holder.SessionID,
		Label:      holder.Label,
		Host:       holder.Host,
		PaneHandle: holder.PaneHandle,
		Client:     holder.Client,
	}, &lock)
	if conflict := asConflictError(err); conflict != nil {
		return nil, conflict
	}
	if err != nil {
		return nil, serr.Wrap(err, "failed to lock note")
	}

	s.tokens.set(noteID, lock.Token)
	s.tokens.setSession(holder.SessionID)
	return &lock, nil
}

func (s *httpStore) RenewNoteLock(noteID int64) (*models.NoteLock, error) {
	tok := s.tokens.get(noteID)
	if tok == "" {
		// Nothing to renew, and asking would be a round trip guaranteed to fail.
		// Report it as the loss it is — the caller's heartbeat should stop.
		return nil, models.ErrLockNotHeld
	}

	var lock models.NoteLock
	err := s.requestH(http.MethodPut, "/api/v1/notes/"+strconv.FormatInt(noteID, 10)+"/lock",
		nil, &lock, map[string]string{lockHeaderName: tok})
	if err != nil {
		// Any failure to renew invalidates our token as far as this store is
		// concerned. Keeping it would mean a later write presents a credential
		// the registry has already forgotten — which the server would refuse
		// anyway, but with a confusing message about somebody else's lock.
		s.tokens.clear(noteID)
		if conflict := asConflictError(err); conflict != nil {
			return nil, models.ErrLockNotHeld
		}
		return nil, serr.Wrap(err, "failed to renew note lock")
	}
	return &lock, nil
}

// ReleaseNoteLock always reports success, matching the local store and the
// API: by the time a client releases, the outcome it cared about has already
// happened, and the lease expires on its own regardless.
func (s *httpStore) ReleaseNoteLock(noteID int64) error {
	tok := s.tokens.get(noteID)
	s.tokens.clear(noteID)
	if tok == "" {
		return nil
	}
	_ = s.requestH(http.MethodDelete, "/api/v1/notes/"+strconv.FormatInt(noteID, 10)+"/lock",
		nil, nil, map[string]string{lockHeaderName: tok})
	return nil
}

// ReleaseAllNoteLocks tells the server about every lease this session still
// holds, in one pass, on the way out.
//
// First choice is the bulk door, DELETE /api/v1/note-locks?session_id=…: one
// request however many leases are held. If that fails (most likely an older server without the route,
// answering 404), it falls back to releasing each held token.
//
// The fallback is sequential rather than concurrent: this runs during
// shutdown with the terminal already handed back, the count is the number of
// notes one user had open at once (one, in practice), and a goroutine fan-out
// here would trade nothing for a race against process exit.
func (s *httpStore) ReleaseAllNoteLocks() error {
	held := s.tokens.drain()
	if len(held) == 0 {
		return nil
	}
	if session := s.tokens.sessionID(); session != "" {
		err := s.request(http.MethodDelete, "/api/v1/note-locks?session_id="+url.QueryEscape(session), nil, nil)
		if err == nil {
			return nil
		}
	}
	for noteID, token := range held {
		_ = s.requestH(http.MethodDelete, "/api/v1/notes/"+strconv.FormatInt(noteID, 10)+"/lock",
			nil, nil, map[string]string{lockHeaderName: token})
	}
	return nil
}

// GetNoteLock reads the lease on a note. The API answers 404 for an unlocked
// note, which becomes (nil, nil) here — the same "missing is not an error"
// contract GetNoteByID follows.
func (s *httpStore) GetNoteLock(noteID int64) (*models.NoteLock, error) {
	var lock models.NoteLock
	err := s.request(http.MethodGet, "/api/v1/notes/"+strconv.FormatInt(noteID, 10)+"/lock", nil, &lock)
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, serr.Wrap(err, "failed to read note lock")
	}
	return &lock, nil
}

func (s *httpStore) ListNoteLocks(_ string) ([]models.NoteLock, error) {
	var locks []models.NoteLock
	if err := s.request(http.MethodGet, "/api/v1/note-locks", nil, &locks); err != nil {
		return nil, serr.Wrap(err, "failed to list note locks")
	}
	return locks, nil
}

// ---- Store: categories -----------------------------------------------------

func (s *httpStore) ListCategories(_ string) ([]models.Category, error) {
	var out []models.CategoryOutput
	if err := s.request(http.MethodGet, "/api/v1/categories", nil, &out); err != nil {
		return nil, serr.Wrap(err, "failed to list categories")
	}
	cats := make([]models.Category, 0, len(out))
	for _, c := range out {
		cats = append(cats, categoryFromOutput(c))
	}
	return cats, nil
}

func (s *httpStore) CreateCategory(name, _ string) (*models.Category, error) {
	var out models.CategoryOutput
	if err := s.request(http.MethodPost, "/api/v1/categories",
		map[string]string{"name": name}, &out); err != nil {
		return nil, serr.Wrap(err, "failed to create category")
	}
	cat := categoryFromOutput(out)
	return &cat, nil
}

func (s *httpStore) DeleteCategory(id int64, _ string) error {
	if err := s.request(http.MethodDelete,
		"/api/v1/categories/"+strconv.FormatInt(id, 10), nil, nil); err != nil {
		return serr.Wrap(err, "failed to delete category")
	}
	return nil
}

// SetCategorySubcategories sends the whole category, not a patch: PUT
// /api/v1/categories/:id rewrites name, description and subcategories from the
// body (and rejects an empty name outright), so the two fields this call is not
// about travel along to keep from being blanked.
func (s *httpStore) SetCategorySubcategories(cat models.Category, subcategories []string, _ string) (*models.Category, error) {
	body := models.CategoryInput{Name: cat.Name, Subcategories: subcategories}
	if cat.Description.Valid {
		desc := cat.Description.String
		body.Description = &desc
	}

	var out models.CategoryOutput
	if err := s.request(http.MethodPut,
		"/api/v1/categories/"+strconv.FormatInt(cat.ID, 10), body, &out); err != nil {
		return nil, serr.Wrap(err, "failed to update category subcategories")
	}
	updated := categoryFromOutput(out)
	return &updated, nil
}

// RenameCategory is the same whole-object PUT as SetCategorySubcategories,
// with the name changed and the subcategories carried through.
func (s *httpStore) RenameCategory(cat models.Category, name, _ string) (*models.Category, error) {
	body := models.CategoryInput{Name: name, Subcategories: cat.SubcategoryList()}
	if cat.Description.Valid {
		desc := cat.Description.String
		body.Description = &desc
	}
	var out models.CategoryOutput
	if err := s.request(http.MethodPut,
		"/api/v1/categories/"+strconv.FormatInt(cat.ID, 10), body, &out); err != nil {
		return nil, serr.Wrap(err, "failed to rename category")
	}
	updated := categoryFromOutput(out)
	return &updated, nil
}

// RenameSubcategory goes through the server's rename endpoint rather than a
// PUT of the definition: only the server can rewrite the selections of notes
// this client never loaded.
func (s *httpStore) RenameSubcategory(categoryID int64, from, to, _ string) (*models.Category, int, error) {
	var out struct {
		Category     models.CategoryOutput `json:"category"`
		NotesChanged int                   `json:"notes_changed"`
	}
	err := s.request(http.MethodPost,
		"/api/v1/categories/"+strconv.FormatInt(categoryID, 10)+"/subcategories/rename",
		map[string]string{"from": from, "to": to}, &out)
	if err != nil {
		// A 409 means notes it would rename are open for editing. It comes back as
		// the same *models.NotesLockedError the local store raises.
		if c := asConflictError(err); c != nil {
			return nil, 0, c
		}
		return nil, 0, serr.Wrap(err, "failed to rename subcategory")
	}
	updated := categoryFromOutput(out.Category)
	return &updated, out.NotesChanged, nil
}

// SubcategoryNoteCounts reads the bulk mappings the web UI's category filter
// uses and counts client-side: one request, whatever the number of rows.
func (s *httpStore) SubcategoryNoteCounts(categoryID int64, _ string) (map[string]int, error) {
	var mappings []models.NoteCategoryMapping
	if err := s.request(http.MethodGet, "/api/v1/note-category-mappings", nil, &mappings); err != nil {
		return nil, serr.Wrap(err, "failed to load note category mappings")
	}
	return countSubcategoryNotes(mappings, categoryID), nil
}

// GetCategoryByName is resolved client-side. The API has no lookup-by-name
// endpoint, and adding one for this would be the wrong trade: category lists
// are short, the call already happens once per save, and a client-side scan
// keeps the server surface unchanged.
func (s *httpStore) GetCategoryByName(name, userGUID string) (*models.Category, error) {
	cats, err := s.ListCategories(userGUID)
	if err != nil {
		return nil, err
	}
	for i := range cats {
		if cats[i].Name == name {
			return &cats[i], nil
		}
	}
	return nil, nil // contract: not found is not an error
}

// GetNoteCategories decodes the note-categories endpoint's richer detail
// shape. It carries the junction table's selected subcategories but no GUID
// or created_by — neither of which the TUI reads, since it shows names and
// filters by id. A caller that ever needs the GUID must fetch the category
// itself rather than assume this filled it in.
func (s *httpStore) GetNoteCategories(noteID int64, _ string) ([]models.Category, error) {
	var out []models.NoteCategoryDetailOutput
	path := "/api/v1/notes/" + strconv.FormatInt(noteID, 10) + "/categories"
	if err := s.request(http.MethodGet, path, nil, &out); err != nil {
		return nil, serr.Wrap(err, "failed to load note categories")
	}
	cats := make([]models.Category, 0, len(out))
	for _, d := range out {
		cats = append(cats, categoryFromDetail(d))
	}
	return cats, nil
}

// GetNoteCategoryDetails hands back the endpoint's own shape untouched. The
// detail struct is what the API returns and what the screens want, so unlike
// GetNoteCategories there is nothing to map — and nothing to lose in mapping.
func (s *httpStore) GetNoteCategoryDetails(noteID int64, _ string) ([]models.NoteCategoryDetailOutput, error) {
	var out []models.NoteCategoryDetailOutput
	path := "/api/v1/notes/" + strconv.FormatInt(noteID, 10) + "/categories"
	if err := s.request(http.MethodGet, path, nil, &out); err != nil {
		return nil, serr.Wrap(err, "failed to load note category details")
	}
	return out, nil
}

func (s *httpStore) AddCategoryToNote(noteID, categoryID int64, _ string) error {
	path := "/api/v1/notes/" + strconv.FormatInt(noteID, 10) +
		"/categories/" + strconv.FormatInt(categoryID, 10)
	// An empty object rather than no body: the handler decodes the body only
	// when it is non-empty, and this keeps the request shape identical to
	// gn-clip.sh's, which is the shape the endpoint is exercised with daily.
	return linkWriteErr(s.requestH(http.MethodPost, path, map[string]any{}, nil, s.lockHeaders(noteID)),
		"failed to attach category")
}

func (s *httpStore) AddCategoryToNoteWithSubcategories(noteID, categoryID int64, subcategories []string, _ string) error {
	path := "/api/v1/notes/" + strconv.FormatInt(noteID, 10) +
		"/categories/" + strconv.FormatInt(categoryID, 10)
	body := map[string]any{"subcategories": subcategories}
	return linkWriteErr(s.requestH(http.MethodPost, path, body, nil, s.lockHeaders(noteID)),
		"failed to attach category with subcategories")
}

// SetNoteCategorySubcategories uses PUT on the link, which exists for exactly
// this — changing the selection without detaching and re-attaching the category
// (which would lose the link's created_at and write two sync records).
func (s *httpStore) SetNoteCategorySubcategories(noteID, categoryID int64, subcategories []string) error {
	path := "/api/v1/notes/" + strconv.FormatInt(noteID, 10) +
		"/categories/" + strconv.FormatInt(categoryID, 10)
	// Always a body, even to clear: the handler treats an empty body as an
	// empty selection, but sending the field explicitly says which of the two
	// we meant.
	body := map[string]any{"subcategories": subcategories}
	return linkWriteErr(s.requestH(http.MethodPut, path, body, nil, s.lockHeaders(noteID)),
		"failed to update note subcategories")
}

// SetNoteCategories is one PUT on the note's category collection. The body
// always carries the field, even when the list is empty: the handler rejects a
// body without it so that a malformed request cannot wipe a note's categories,
// and an explicit [] is how "remove them all" is said.
func (s *httpStore) SetNoteCategories(noteID int64, assignments []models.NoteCategoryAssignment, _ string) error {
	path := "/api/v1/notes/" + strconv.FormatInt(noteID, 10) + "/categories"
	if assignments == nil {
		assignments = []models.NoteCategoryAssignment{}
	}
	body := map[string]any{"categories": assignments}
	return linkWriteErr(s.requestH(http.MethodPut, path, body, nil, s.lockHeaders(noteID)),
		"failed to set note categories")
}

func (s *httpStore) RemoveCategoryFromNote(noteID, categoryID int64) error {
	path := "/api/v1/notes/" + strconv.FormatInt(noteID, 10) +
		"/categories/" + strconv.FormatInt(categoryID, 10)
	return linkWriteErr(s.requestH(http.MethodDelete, path, nil, nil, s.lockHeaders(noteID)),
		"failed to detach category")
}

// linkWriteErr finishes a note-category link write. The server gates these
// writes on the note's lock as it gates UpdateNote, so each one carries this
// session's token (lockHeaders), and a lock refusal comes back as the same
// typed *models.NoteLockedError UpdateNote returns, unwrapped, so the screens
// can match it with errors.As. Any other failure is wrapped with msg as before.
//
// Only a 409 whose body says reason "locked" is converted. asConflictError
// treats ANY unrecognized 409 as a lock, which is right on the note endpoints
// but not here: POST on a link also answers 409 for "category already added
// to this note", and that must stay an ordinary error rather than open the
// contention dialog for a note nobody holds.
func linkWriteErr(err error, msg string) error {
	if err == nil {
		return nil
	}
	var ae *apiError
	if asAPIError(err, &ae) && ae.status == http.StatusConflict && len(ae.data) > 0 {
		var detail conflictDetail
		if json.Unmarshal(ae.data, &detail) == nil && detail.Reason == "locked" {
			return asConflictError(err)
		}
	}
	return serr.Wrap(err, msg)
}

// ---- Sync ------------------------------------------------------------------
//
// In HTTP mode the server owns the sync client; these call the sync control
// API it exposes for exactly this purpose. The response body of every one of
// them is a models.SyncClientStatus, so a single decode target serves the lot.

// BackupStatus reads GET /api/v1/admin/backups. A non-admin is refused
// (403), which is "nothing to show", not an error.
func (s *httpStore) BackupStatus() (*models.BackupStatus, error) {
	var out struct {
		Dir             string             `json:"dir"`
		IntervalSeconds float64            `json:"interval_seconds"`
		Keep            int                `json:"keep"`
		Backups         []models.BackupSet `json:"backups"`
		LastAttemptAt   *time.Time         `json:"last_attempt_at"`
		LastError       string             `json:"last_error"`
		SameDiskAsData  bool               `json:"same_disk_as_data"`
	}
	if err := s.request(http.MethodGet, "/api/v1/admin/backups", nil, &out); err != nil {
		var ae *apiError
		if asAPIError(err, &ae) && ae.status == http.StatusForbidden {
			return nil, nil
		}
		return nil, serr.Wrap(err, "failed to read backup status")
	}
	st := &models.BackupStatus{Dir: out.Dir, IntervalSeconds: out.IntervalSeconds, Keep: out.Keep,
		Count: len(out.Backups), LastAttemptAt: out.LastAttemptAt, LastError: out.LastError,
		SameDiskAsData: out.SameDiskAsData}
	if len(out.Backups) > 0 {
		st.Newest = &out.Backups[0]
	}
	return st, nil
}

func (s *httpStore) SyncStatus() (*models.SyncClientStatus, error) {
	var status models.SyncClientStatus
	if err := s.request(http.MethodGet, "/api/v1/sync/control/status", nil, &status); err != nil {
		return nil, serr.Wrap(err, "failed to read sync status")
	}
	return &status, nil
}

func (s *httpStore) SyncNow(compact bool) (*models.SyncClientStatus, error) {
	var status models.SyncClientStatus
	body := map[string]any{"compact": compact}
	// On the slow client: the server runs the cycle synchronously, 30s per
	// hub request, so the shared 15s client reported "Sync failed" on a slow
	// hub while the cycle went on and often succeeded (N-080).
	if err := s.requestHC(s.hcSlow, http.MethodPost, "/api/v1/sync/control/sync-now", body, &status, nil); err != nil {
		// The status is worth reporting even on failure — "sync failed, 12
		// changes still pending" says more than "sync failed" — but a failed
		// call may not have decoded one, so the error travels with whatever
		// arrived rather than instead of it.
		return nil, serr.Wrap(err, "sync failed")
	}
	return &status, nil
}

func (s *httpStore) SnoozeSync() (*models.SyncClientStatus, error) {
	var status models.SyncClientStatus
	if err := s.request(http.MethodPost, "/api/v1/sync/control/snooze", map[string]any{}, &status); err != nil {
		return nil, serr.Wrap(err, "failed to defer the sync prompt")
	}
	return &status, nil
}

func (s *httpStore) CompactChanges() (*models.CompactionResult, error) {
	// The compact endpoint answers with both the compaction and the status;
	// only the former is news here, and the caller re-reads status when it
	// wants it.
	var out struct {
		Compaction models.CompactionResult `json:"compaction"`
	}
	if err := s.request(http.MethodPost, "/api/v1/sync/control/compact", map[string]any{}, &out); err != nil {
		return nil, serr.Wrap(err, "failed to compact pending changes")
	}
	return &out.Compaction, nil
}

func (s *httpStore) SyncAttention() ([]models.SyncIssue, error) {
	var out struct {
		Items []models.SyncIssue `json:"items"`
	}
	if err := s.request(http.MethodGet, "/api/v1/sync/control/attention", nil, &out); err != nil {
		return nil, serr.Wrap(err, "failed to list items needing attention")
	}
	return out.Items, nil
}

// DismissSyncAttention sends both fields or neither. The server refuses half
// a name with a 400 (so "this one" can never widen to "all"), and the screen
// only ever passes a whole item or nothing, so the body mirrors the call.
func (s *httpStore) DismissSyncAttention(entityType, entityGUID string) (*models.SyncClientStatus, error) {
	body := map[string]any{}
	if entityType != "" || entityGUID != "" {
		body["entity_type"] = entityType
		body["entity_guid"] = entityGUID
	}
	var status models.SyncClientStatus
	if err := s.request(http.MethodPost, "/api/v1/sync/control/attention/dismiss", body, &status); err != nil {
		return nil, serr.Wrap(err, "failed to dismiss")
	}
	return &status, nil
}

// summarizeHTTPTimeout bounds a summarize round trip from the client side. It
// is longer than the server's own ceiling on the model call, so a slow summary
// fails with the SERVER's message ("the summarizer returned an empty body")
// rather than with a client timeout that explains nothing.
const summarizeHTTPTimeout = 4 * time.Minute

// Summarize asks the server to run its `claude` CLI over the text. The CLI runs
// where the server runs, which for a TUI attached to a hub means the hub's
// machine and the hub's credentials — see the interface doc.
func (s *httpStore) Summarize(text, model string) (*summarize.Result, error) {
	var out summarize.Result
	body := map[string]any{"text": text}
	if strings.TrimSpace(model) != "" {
		body["model"] = model
	}
	// The server's error message is the useful one here (it names what the model
	// said back, or that the CLI is missing), so it is wrapped rather than
	// replaced.
	if err := s.requestHC(s.hcSlow, http.MethodPost, "/api/v1/summarize", body, &out, nil); err != nil {
		return nil, serr.Wrap(err, "failed to summarize")
	}
	return &out, nil
}

// DeclineExitSync is deliberately a no-op over HTTP. See the interface doc:
// this TUI quitting is not the server exiting, and one client's answer must
// not disarm the shutdown cycle of a server that serves others.
func (s *httpStore) DeclineExitSync() error { return nil }

// ---- Output → model mapping ------------------------------------------------
//
// The API speaks in *Output structs (pointers and RFC3339 strings, so JSON
// omits empties cleanly); the TUI's screens are written against the models
// structs (sql.Null* and time.Time). These convert one to the other so no
// screen has to know which store it is talking to.
//
// Note what is deliberately NOT reconstructed: Note.EncryptionIV (dead since
// bytdb moved to whole-database encryption) and User.PasswordHash (the API
// never sends it, and the TUI never reads it).

func notesFromOutputs(out []models.NoteOutput) []models.Note {
	notes := make([]models.Note, 0, len(out))
	for _, o := range out {
		notes = append(notes, noteFromOutput(o))
	}
	return notes
}

func noteFromOutput(o models.NoteOutput) models.Note {
	return models.Note{
		ID:          o.ID,
		GUID:        o.GUID,
		Title:       o.Title,
		Description: nullString(o.Description),
		Body:        nullString(o.Body),
		Tags:        nullString(o.Tags),
		IsPrivate:   o.IsPrivate,
		IsFlagged:   o.IsFlagged,
		CreatedBy:   nullString(o.CreatedBy),
		UpdatedBy:   nullString(o.UpdatedBy),
		CreatedAt:   parseAPITime(o.CreatedAt),
		UpdatedAt:   parseAPITime(o.UpdatedAt),
		AuthoredAt:  nullTime(o.AuthoredAt),
		SyncedAt:    nullTime(o.SyncedAt),
		DeletedAt:   nullTime(o.DeletedAt),
		// Carrying the version across the wire is what lets an HTTP-mode form
		// participate in the optimistic-concurrency guard at all: it saves with
		// the version it loaded, and a server that has moved on refuses.
		Version: o.Version,
	}
}

func categoryFromOutput(o models.CategoryOutput) models.Category {
	return models.Category{
		ID:            o.ID,
		GUID:          o.GUID,
		Name:          o.Name,
		Description:   nullString(o.Description),
		Subcategories: subcategoriesJSON(o.Subcategories),
		CreatedAt:     o.CreatedAt,
		UpdatedAt:     o.UpdatedAt,
	}
}

func categoryFromDetail(d models.NoteCategoryDetailOutput) models.Category {
	return models.Category{
		ID:            d.ID,
		Name:          d.Name,
		Description:   nullString(d.Description),
		Subcategories: subcategoriesJSON(d.Subcategories),
		CreatedAt:     d.CreatedAt,
		UpdatedAt:     d.UpdatedAt,
	}
}

func userFromOutput(o models.UserOutput) *models.User {
	return &models.User{
		ID:          o.ID,
		GUID:        o.GUID,
		Username:    o.Username,
		Email:       nullString(o.Email),
		DisplayName: nullString(o.DisplayName),
		IsActive:    o.IsActive,
		IsAdmin:     o.IsAdmin,
		CreatedAt:   o.CreatedAt,
		UpdatedAt:   o.UpdatedAt,
	}
}

// subcategoriesJSON re-encodes the decoded list into the JSON-array-in-a-string
// form the Category model stores it as, so a Category from either store
// serializes identically.
func subcategoriesJSON(subs []string) sql.NullString {
	if len(subs) == 0 {
		return sql.NullString{}
	}
	b, err := json.Marshal(subs)
	if err != nil {
		return sql.NullString{}
	}
	return sql.NullString{String: string(b), Valid: true}
}

func nullString(p *string) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}

func nullTime(p *string) sql.NullTime {
	if p == nil || *p == "" {
		return sql.NullTime{}
	}
	t, err := time.Parse(time.RFC3339, *p)
	if err != nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: t, Valid: true}
}

// parseAPITime falls back to the zero time rather than failing the whole
// decode: a note with an unreadable timestamp still has a title and a body,
// and the list would rather show it than drop it.
func parseAPITime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Compile-time check: the interface and this implementation must not drift.
var _ Store = (*httpStore)(nil)
