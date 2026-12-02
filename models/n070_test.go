package models

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// N-070: server hardening in the models layer.

// A disabled account is reported only to someone with its password; a wrong
// password reads as plain bad credentials, as for an unknown name.
func TestDisabledAccountIsRevealedOnlyWithItsPassword(t *testing.T) {
	n065DB(t)
	u, err := CreateUser(UserRegisterInput{Username: "gone", Password: "the-password-1"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := pubDB.Exec(`UPDATE users SET is_active = false WHERE id = ?`, u.ID); err != nil {
		t.Fatal(err)
	}
	if user, err := AuthenticateUser(UserLoginInput{Username: "gone", Password: "wrong"}); user != nil || err != nil {
		t.Errorf("wrong password on a disabled account = %v, %v; want nil, nil", user, err)
	}
	if _, err := AuthenticateUser(UserLoginInput{Username: "gone", Password: "the-password-1"}); err == nil ||
		!strings.Contains(err.Error(), "disabled") {
		t.Errorf("right password on a disabled account: err = %v, want disabled", err)
	}
}

// An unknown name costs a bcrypt comparison like a known one, so the two
// are not told apart by time. Checked loosely: the unknown-name path must
// take at least a third of the known-name time (it took ~0 before).
func TestUnknownNameCostsAPasswordComparison(t *testing.T) {
	n065DB(t)
	if _, err := CreateUser(UserRegisterInput{Username: "known", Password: "the-password-1"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	absentUserHash() // computed once; not part of what is timed
	timeIt := func(name string) time.Duration {
		start := time.Now()
		for range 3 {
			_, _ = AuthenticateUser(UserLoginInput{Username: name, Password: "wrong"})
		}
		return time.Since(start)
	}
	known, unknown := timeIt("known"), timeIt("nobody-by-this-name")
	if unknown < known/3 {
		t.Errorf("unknown name took %v against %v for a known one", unknown, known)
	}
}

// A push may not touch an item another account owns.
func TestPushToAnotherAccountsItemIsRefused(t *testing.T) {
	n065DB(t)
	if _, err := CreateNote(NoteInput{GUID: "n070-note", Title: "Alice's"}, "alice"); err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	title := "Mallory was here"
	edit := SyncChange{GUID: "n070-c1", EntityType: "note", EntityGUID: "n070-note", Operation: OperationUpdate,
		AuthoredAt: time.Now().UTC(), Fragment: &NoteFragmentOutput{Bitmask: FragmentTitle, Title: &title}}

	resp := ApplyPushedChanges("mallory-spoke", "mallory", []SyncChange{edit}, true)
	if len(resp.Rejected) != 1 || resp.Rejected[0].Retry || !strings.Contains(resp.Rejected[0].Reason, "another account") {
		t.Fatalf("push by another account: %+v", resp)
	}
	del := SyncChange{GUID: "n070-c2", EntityType: "note", EntityGUID: "n070-note", Operation: OperationDelete}
	if resp := ApplyPushedChanges("mallory-spoke", "mallory", []SyncChange{del}, true); len(resp.Rejected) != 1 {
		t.Fatalf("delete by another account was not refused: %+v", resp)
	}
	if n, _ := GetNoteByGUID("n070-note"); n == nil || n.Title != "Alice's" {
		t.Errorf("note after the refused pushes = %+v", n)
	}

	edit.GUID = "n070-c3"
	if resp := ApplyPushedChanges("alice-spoke", "alice", []SyncChange{edit}, true); len(resp.Accepted) != 1 {
		t.Errorf("the owner's push was refused: %+v", resp)
	}
}

// Without GONOTES_JWT_SECRET a random key is generated once, kept 0600, and
// reused on the next start.
func TestGeneratedJWTSecretIsKeptAndReused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "jwt_secret")
	first, err := loadOrCreateJWTSecret(path)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(first) < MinSecretLength {
		t.Errorf("generated key is %d characters", len(first))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("key file mode %v, want 0600", info.Mode().Perm())
	}
	again, err := loadOrCreateJWTSecret(path)
	if err != nil || again != first {
		t.Errorf("second start read %q, %v; want the same key", again, err)
	}

	old := jwtSecretFile
	jwtSecretFile = path
	t.Cleanup(func() { jwtSecretFile = old })
	t.Setenv(JWTSecretEnvVar, "")
	if err := InitJWT(); err != nil {
		t.Fatalf("InitJWT without the variable: %v", err)
	}
	if string(jwtSecret) != first {
		t.Error("InitJWT did not use the generated key")
	}
}
