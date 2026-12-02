package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gonotes/models"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
)

// N-080: smaller TUI reliability items.

// renewScript answers RenewNoteLock from a script of errors, then succeeds.
type renewScript struct {
	Store
	mu    sync.Mutex
	errs  []error
	calls int
}

func (r *renewScript) RenewNoteLock(int64) (*models.NoteLock, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if len(r.errs) > 0 {
		e := r.errs[0]
		r.errs = r.errs[1:]
		return nil, e
	}
	return &models.NoteLock{}, nil
}

func (r *renewScript) GetNoteLock(int64) (*models.NoteLock, error) { return nil, nil }

func (r *renewScript) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func testKeeper(st Store) *leaseKeeper {
	k := &leaseKeeper{store: st, noteID: 1, lost: make(chan *models.NoteLock, 1),
		stop: make(chan struct{}), beat: 5 * time.Millisecond}
	go k.run()
	return k
}

// A renewal that cannot reach the server is tried again, not reported as a
// lost lock; a Stop ends the watch instead of leaving it blocked forever.
func TestLeaseKeeperRidesOutUnreachableServer(t *testing.T) {
	st := &renewScript{Store: newFakeStore(), errs: []error{errors.New("connection refused"), errors.New("timeout")}}
	k := testKeeper(st)
	watched := make(chan tea.Msg, 1)
	go func() { watched <- k.watch()() }()

	deadline := time.Now().Add(2 * time.Second)
	for st.count() < 5 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if st.count() < 5 {
		t.Fatalf("the keeper stopped renewing after %d attempts", st.count())
	}
	select {
	case msg := <-watched:
		t.Fatalf("a transient failure was reported: %+v", msg)
	default:
	}
	k.Stop()
	select {
	case msg := <-watched:
		if msg != nil {
			t.Errorf("watch after Stop returned %+v, want nil", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("watch is still blocked after Stop: the goroutine leaks")
	}
}

// A renewal the server refuses (the lease is gone) is reported.
func TestLeaseKeeperReportsALeaseThatIsGone(t *testing.T) {
	st := &renewScript{Store: newFakeStore(), errs: []error{models.ErrLockNotHeld}}
	k := testKeeper(st)
	done := make(chan tea.Msg, 1)
	go func() { done <- k.watch()() }()
	select {
	case msg := <-done:
		if _, ok := msg.(lockLostMsg); !ok {
			t.Errorf("watch = %+v, want lockLostMsg", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a lost lease was never reported")
	}
}

func TestEditorCommandSplitsArguments(t *testing.T) {
	c := editorCommand("code -w", "/tmp/x.md")
	if got := strings.Join(c.Args, " "); got != "code -w /tmp/x.md" {
		t.Errorf("args = %q", got)
	}
	if c := editorCommand("  ", "/tmp/x.md"); c.Args[0] != "vim" {
		t.Errorf("an empty editor runs %q", c.Args[0])
	}
}

func TestTokenFileIsPerServer(t *testing.T) {
	t.Setenv(envTokenFile, "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	def := tokenFilePath(DefaultServerURL)
	other := tokenFilePath("https://notes.example.com")
	if filepath.Base(def) != ".api_token" {
		t.Errorf("default server's file = %s, want .api_token (shared with gn-clip.sh)", def)
	}
	if other == def || !strings.HasPrefix(filepath.Base(other), ".api_token-") {
		t.Errorf("another server's file = %s", other)
	}
	if tokenFilePath("https://notes.example.com/") != other {
		t.Error("a trailing slash changed the file")
	}
	t.Setenv(envTokenFile, filepath.Join(home, "mine"))
	if tokenFilePath("https://notes.example.com") != filepath.Join(home, "mine") {
		t.Error("GONOTES_TOKEN_FILE is not used as given")
	}
	_ = os.Remove(def)
}

// The sync-due dialog does not open while the "/" prompt is taking text.
func TestSyncPromptWaitsWhileTyping(t *testing.T) {
	m, b := browseApp(t)
	m.sess.sync.status = &models.SyncClientStatus{Enabled: true, Mode: models.SyncModePrompt, Due: true, Pending: 3}
	if m.maybeAskToSync() == nil {
		t.Fatal("test setup: the prompt would not open at all")
	}
	m.sess.sync.asked = false
	b.list.SetItems(nil)
	b.list.SetItems([]list.Item{newNoteItem(models.Note{ID: 1, Title: "a"}, "")})
	_, _ = b.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !b.takingText() {
		t.Fatal("test setup: the filter prompt is not open")
	}
	if m.maybeAskToSync() != nil {
		t.Error("the sync prompt opened while the filter prompt was taking text")
	}
}
