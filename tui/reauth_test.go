package tui

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gonotes/models"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/golang-jwt/jwt/v5"
)

// N-068: a session that ends mid-edit. Over HTTP the store renews a token in
// use before it expires, and when a 401 cannot be recovered silently it says
// so, and the TUI asks for the password over the current screen.

func jwtIssued(t *testing.T, ago time.Duration) string {
	t.Helper()
	now := time.Now()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, models.TokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(now.Add(-ago)),
			ExpiresAt: jwt.NewNumericDate(now.Add(7*24*time.Hour - ago)),
		},
		Username: "me",
	}).SignedString([]byte("any-key-the-client-never-checks"))
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestHTTPStoreRefreshesATokenOverADayOld(t *testing.T) {
	var refreshes atomic.Int32
	fresh := jwtIssued(t, 0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/refresh":
			refreshes.Add(1)
			writeOK(w, http.StatusOK, map[string]string{"token": fresh})
		default:
			writeOK(w, http.StatusOK, map[string]string{})
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv(envTokenFile, filepath.Join(t.TempDir(), ".api_token"))
	s := NewHTTPStore(srv.URL).(*httpStore)
	s.token = jwtIssued(t, 2*24*time.Hour)

	if err := s.request(http.MethodGet, "/api/v1/anything", nil, nil); err != nil {
		t.Fatalf("request: %v", err)
	}
	if refreshes.Load() != 1 || s.token != fresh {
		t.Fatalf("refreshes %d, token renewed %v", refreshes.Load(), s.token == fresh)
	}
	// Looked at most once an hour.
	s.token = jwtIssued(t, 2*24*time.Hour)
	_ = s.request(http.MethodGet, "/api/v1/anything", nil, nil)
	if refreshes.Load() != 1 {
		t.Errorf("refreshed again within the hour (%d)", refreshes.Load())
	}

	// A fresh token is left alone.
	s2 := NewHTTPStore(srv.URL).(*httpStore)
	s2.token = jwtIssued(t, time.Hour)
	_ = s2.request(http.MethodGet, "/api/v1/anything", nil, nil)
	if refreshes.Load() != 1 {
		t.Errorf("an hour-old token was refreshed")
	}
}

// A resumed session holds no password: an expired token is reported to the
// handler, once per failing call, and the call fails with the 401.
func TestHTTPStoreReportsAnExpiryItCannotRecover(t *testing.T) {
	api := newFakeAPI(t)
	for _, k := range []string{envUser, envSyncUser, envPassword, envPasswordB64} {
		t.Setenv(k, "")
	}
	s := api.store(t)
	s.token = api.currentToken() // resumed: a token, no password
	var reported atomic.Int32
	s.SetSessionExpiredHandler(func() { reported.Add(1) })

	api.expireTokens()
	_, err := s.ListNotes(api.user.GUID)
	var ae *apiError
	if !asAPIError(err, &ae) || ae.status != http.StatusUnauthorized {
		t.Fatalf("ListNotes after expiry: %v, want the 401", err)
	}
	if reported.Load() != 1 {
		t.Errorf("expiry reported %d times, want 1", reported.Load())
	}

	// With the password (a login in this process) it recovers silently.
	if _, err := s.AuthenticateUser("api_user", fakeAPIPassword); err != nil {
		t.Fatalf("login: %v", err)
	}
	api.expireTokens()
	if _, err := s.ListNotes(api.user.GUID); err != nil {
		t.Errorf("silent re-login failed: %v", err)
	}
	if reported.Load() != 1 {
		t.Errorf("a recoverable expiry was reported")
	}
}

func runCmd(cmd tea.Cmd) tea.Msg {
	if cmd == nil {
		return nil
	}
	return cmd()
}

// The root opens one password prompt per burst, asks again with the reason
// on a failed sign-in, and lets esc close it for now.
func TestSessionExpiredOpensOnePasswordPrompt(t *testing.T) {
	m := newAppModel(newFakeStore())
	m.sess.user = &models.User{Username: "me"}

	next, cmd := m.Update(sessionExpiredMsg{})
	m = next.(appModel)
	push, ok := runCmd(cmd).(pushMsg)
	if !ok {
		t.Fatalf("session expiry did not push a prompt")
	}
	prompt, ok := push.s.(*promptScreen)
	if !ok || prompt.input.EchoMode != textinput.EchoPassword {
		t.Fatalf("pushed %T, want a password prompt", push.s)
	}
	if _, cmd := m.Update(sessionExpiredMsg{}); cmd != nil {
		t.Error("a second expiry opened a second prompt")
	}

	next, cmd = m.Update(reauthDoneMsg{err: errors.New("invalid credentials")})
	m = next.(appModel)
	if again, ok := runCmd(cmd).(pushMsg); !ok || !strings.Contains(again.s.(*promptScreen).title, "invalid credentials") {
		t.Error("a failed sign-in did not ask again with the reason")
	}

	next, cmd = m.Update(reauthDoneMsg{})
	m = next.(appModel)
	if note, ok := runCmd(cmd).(statusNote); !ok || note.isErr || m.reauthOpen {
		t.Errorf("success: %+v, reauthOpen %v", note, m.reauthOpen)
	}

	// esc on the prompt: closed, and the next expiry asks again.
	next, _ = m.Update(sessionExpiredMsg{})
	m = next.(appModel)
	next, _ = m.Update(reauthDismissedMsg{})
	m = next.(appModel)
	if _, cmd := m.Update(sessionExpiredMsg{}); cmd == nil {
		t.Error("after esc the prompt never opens again")
	}
}

// N-085: a failed backup reaches the status line once per distinct failure.
func TestBackupFailureIsReportedOnce(t *testing.T) {
	m := newAppModel(newFakeStore())
	failed := &models.BackupStatus{LastError: "disk full"}

	next, cmd := m.Update(backupStatusMsg{status: failed})
	m = next.(appModel)
	if note, ok := runCmd(cmd).(statusNote); !ok || !note.isErr || !strings.Contains(note.text, "disk full") {
		t.Fatalf("first report = %+v", note)
	}
	if _, cmd := m.Update(backupStatusMsg{status: failed}); cmd != nil {
		t.Error("the same failure was reported again")
	}
	next, _ = m.Update(backupStatusMsg{status: &models.BackupStatus{}})
	m = next.(appModel)
	if _, cmd := m.Update(backupStatusMsg{status: failed}); cmd == nil {
		t.Error("a failure after a success was not reported")
	}
}
