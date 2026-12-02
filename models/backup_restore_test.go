package models

import (
	"os"
	"path/filepath"
	"testing"
)

// N-085: `gonotes restore` puts a set back in place, keeps what it replaced,
// refuses a damaged set, and gives a spoke a fresh peer id with its sent
// marks carried over (the runtime check against a hub is in the session doc).
func TestRestoreBackupPutsTheSetBackAndRenewsTheSpoke(t *testing.T) {
	t.Chdir(t.TempDir()) // DataDir is ./data: keep it out of the source tree
	for _, k := range []string{BackupDirEnv, BackupKeepEnv, BackupIntervalEnv} {
		t.Setenv(k, "")
	}
	if err := InitDB(); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	if _, err := CreateNote(NoteInput{GUID: "n085-before", Title: "before"}, "u"); err != nil {
		t.Fatal(err)
	}
	state, err := GetOrCreateSyncState("http://hub.example")
	if err != nil {
		t.Fatal(err)
	}
	oldPeer := state.PeerID
	markAllSent(t, oldPeer)
	sent := countRows(t, pubDB, `SELECT COUNT(*) FROM note_change_sync_peers WHERE peer_id = ?`, oldPeer)

	cfg := LoadBackupConfig()
	if _, err := BackupDatabases(cfg); err != nil {
		t.Fatalf("BackupDatabases: %v", err)
	}
	if _, err := CreateNote(NoteInput{GUID: "n085-after", Title: "after"}, "u"); err != nil {
		t.Fatal(err)
	}
	CloseDB()

	plan, err := FindBackupSet(cfg.Dir, "latest")
	if err != nil {
		t.Fatalf("FindBackupSet: %v", err)
	}
	res, err := RestoreBackup(plan)
	if err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	if len(res.SpokePeers) != 1 || res.SpokePeers[0] != "http://hub.example" {
		t.Errorf("spoke peers renewed = %v", res.SpokePeers)
	}
	for _, f := range []string{"notes_public.bytdb", "notes_private.bytdb"} {
		if _, err := os.Stat(filepath.Join(res.MovedAside, f)); err != nil {
			t.Errorf("replaced %s not kept: %v", f, err)
		}
	}

	if err := InitDB(); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer CloseDB()
	if n, _ := GetNoteByGUID("n085-before"); n == nil {
		t.Error("the backed-up note is missing")
	}
	if n, _ := GetNoteByGUID("n085-after"); n != nil {
		t.Error("a note from after the backup survived the restore")
	}
	state, _ = GetOrCreateSyncState("http://hub.example")
	if state.PeerID == oldPeer {
		t.Fatal("the spoke kept its peer id")
	}
	if n := countRows(t, pubDB, `SELECT COUNT(*) FROM note_change_sync_peers WHERE peer_id = ?`, oldPeer); n != 0 {
		t.Errorf("%d marks left under the old peer id", n)
	}
	if n := countRows(t, pubDB, `SELECT COUNT(*) FROM note_change_sync_peers WHERE peer_id = ?`, state.PeerID); n != sent {
		t.Errorf("%d marks under the new peer id, want the %d sent before the backup", n, sent)
	}
}

func TestFindBackupSetRefusesADamagedSet(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv(BackupDirEnv, "")
	if err := InitDB(); err != nil {
		t.Fatal(err)
	}
	cfg := LoadBackupConfig()
	res, err := BackupDatabases(cfg)
	CloseDB()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(res.Set.Path, "notes_public.bytdb"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("tampered")
	f.Close()
	if _, err := FindBackupSet(cfg.Dir, res.Set.Name); err == nil {
		t.Error("a set whose file no longer matches its manifest was accepted")
	}
	if _, err := FindBackupSet(cfg.Dir, "no-such-set"); err == nil {
		t.Error("a missing set was accepted")
	}
}

// The status a UI shows records the last attempt, failure included.
func TestCurrentBackupStatusReportsTheLastAttempt(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv(BackupDirEnv, "")
	if err := InitDB(); err != nil {
		t.Fatal(err)
	}
	defer CloseDB()
	cfg := LoadBackupConfig()
	if _, err := BackupDatabases(cfg); err != nil {
		t.Fatal(err)
	}
	st, err := CurrentBackupStatus(cfg)
	if err != nil || st.Newest == nil || st.LastError != "" || st.LastAttemptAt == nil || !st.SameDiskAsData {
		t.Fatalf("status after a good backup = %+v, %v", st, err)
	}
	// A backup directory that cannot be created: a file sits where it goes.
	bad := cfg
	bad.Dir = filepath.Join("data", "blocked")
	if err := os.WriteFile(bad.Dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := BackupDatabases(bad); err == nil {
		t.Fatal("backup into a file succeeded")
	}
	st, _ = CurrentBackupStatus(cfg)
	if st.LastError == "" {
		t.Error("the failed attempt is not reported")
	}
}
