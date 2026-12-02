package tui

import (
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// reauth.go asks for the password again when the session has ended and the
// store cannot sign in by itself (N-068).
//
// Over HTTP the store renews an expired token silently with the password the
// user typed at login. A session resumed from the cached token never saw a
// password, so after the token expired every call failed and the advice was
// to restart the TUI, which threw away an open form. Now the store reports
// the unrecoverable 401 (httpStore.onExpired → sessionExpiredMsg) and the
// root pushes this prompt over whatever is on screen:
//
//	form (text kept) ─► save ─► 401 ─► [password prompt] ─► signed in
//	                                    └─ esc: dismiss       └─ "retry"
//
// The action that failed is not replayed: it already reported its error, and
// the user retries it, now signed in, from the screen it was on.

// sessionExpiredMsg is posted by the HTTP store when a 401 could not be
// recovered silently.
type sessionExpiredMsg struct{}

// reauthDoneMsg carries the result of signing in again from the prompt.
type reauthDoneMsg struct{ err error }

// reauthDismissedMsg: the prompt was closed with esc. The next request that
// meets the expired session opens it again.
type reauthDismissedMsg struct{}

// expiryNotifier is the optional Store capability Run wires the message to.
// Only the HTTP store has it; the local store has no session to lose.
type expiryNotifier interface {
	SetSessionExpiredHandler(func())
}

// newReauthScreen is the prompt: a password field for the signed-in user,
// titled with the reason the last attempt failed when there is one.
func newReauthScreen(sess *session, failure string) *promptScreen {
	name := ""
	if sess.user != nil {
		name = sess.user.Username
	}
	title := "Session ended — password for " + name
	if failure != "" {
		title = "Sign-in failed (" + failure + ") — password for " + name
	}
	p := newPromptScreen(sess, title, func(password string) tea.Cmd {
		st := sess.store
		return func() tea.Msg {
			_, err := st.AuthenticateUser(name, password)
			return reauthDoneMsg{err: err}
		}
	})
	p.input.EchoMode = textinput.EchoPassword
	p.input.Placeholder = "password"
	p.onCancel = func() tea.Cmd { return func() tea.Msg { return reauthDismissedMsg{} } }
	return p
}
