package models

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/rohanthewiz/logger"
	"github.com/rohanthewiz/serr"
)

// backup_restore.go puts a backup set back in place of the live databases
// (`gonotes restore`), and gives a restored sync spoke a fresh identity so it
// catches up with its hub (N-085).
//
// WHY A RESTORED SPOKE NEEDS A NEW IDENTITY. Checked at runtime with a hub
// and a spoke: back up the spoke, edit a note and create another on it, sync,
// then restore the backup by copying the files and sync again. The spoke never
// gets either change back:
//
//	hub:   N1 (edited after the backup), N2, N3
//	spoke: N1 (as it was),               N2        ← stays this way
//
// The hub keeps, per peer id, what it has delivered (and a spoke's own pushes
// are never delivered back to it). The backup holds the spoke's view from
// before those changes, under the same peer id the hub has since marked them
// delivered to. Nothing will ever send them.
//
// The repair is to become a new peer, while keeping the record of what this
// spoke had SENT as of the backup:
//
//	sync_state.peer_id            old → new
//	*_change_sync_peers, sync_issues   rows for old moved to new
//
// The hub then serves the new peer the account's whole change log (it filters
// by owner, N-065). Changes the restored spoke already holds are skipped by
// GUID (changeGUIDExists); the ones it lost are applied. Its local changes keep
// their "sent" marks under the new id, so it does not push the backup's old
// edits as if they were new, and conflict detection does not see them as
// pending (N-063). Checked at runtime: after `gonotes restore` the spoke
// converges with the hub on the first sync.

// RestorePlan is a verified set ready to put in place.
type RestorePlan struct {
	Set     BackupSet
	Dir     string // the set's directory
	DataDir string // where the live databases are (DataDir, resolved)
}

// FindBackupSet resolves which set to restore: "latest" (or ""), a set name
// in backupDir, or a path to a set's directory. The manifest is read and both
// files are checked against its SHA-256 sums before anything is touched.
func FindBackupSet(backupDir, which string) (*RestorePlan, error) {
	var dir string
	switch {
	case which == "" || which == "latest":
		sets, err := ListBackups(backupDir)
		if err != nil {
			return nil, err
		}
		if len(sets) == 0 {
			return nil, serr.New("there are no backups in " + backupDir)
		}
		dir = sets[0].Path
	default:
		if st, err := os.Stat(which); err == nil && st.IsDir() {
			dir = which
		} else {
			dir = filepath.Join(backupDir, which)
		}
	}

	raw, err := os.ReadFile(filepath.Join(dir, backupManifestName))
	if err != nil {
		return nil, serr.Wrap(err, "not a backup set (no readable manifest)", "dir", dir)
	}
	var set BackupSet
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, serr.Wrap(err, "the backup manifest is unreadable", "dir", dir)
	}
	set.Path = dir
	for _, f := range []BackupFile{set.Public, set.Private} {
		sum, err := fileSHA256(filepath.Join(dir, f.Name))
		if err != nil {
			return nil, serr.Wrap(err, "a backup file is missing or unreadable", "file", f.Name)
		}
		if sum != f.SHA256 {
			return nil, serr.New("a backup file does not match its manifest (damaged or edited)", "file", f.Name)
		}
	}
	data, _ := filepath.Abs(DataDir)
	return &RestorePlan{Set: set, Dir: dir, DataDir: data}, nil
}

// fileSHA256 hashes a file's contents.
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// RestoreResult says what a restore did.
type RestoreResult struct {
	Set         BackupSet
	MovedAside  string   // where the databases that were replaced now are
	SpokePeers  []string // hub URLs whose sync identity was renewed
	OpenedAfter bool     // the restored databases opened (with the key, if one is needed)
}

// RestoreBackup puts plan's set in place of the live databases. The caller
// must have checked that no other process has them open (see IsDBLocked); the
// databases must not be open in this process either.
//
//	live files ──move──► data/pre-restore-<stamp>/   (kept, never deleted)
//	set files  ──copy──► data/  (temp name, fsync, rename)
//	open the restored pair ── fails? ──► move the old files back, report
//	renew the spoke identity, if this is a spoke
//
// Nothing is deleted: the databases that were live are moved, not removed, so
// a restore of the wrong set is itself undone by moving them back.
func RestoreBackup(plan *RestorePlan) (*RestoreResult, error) {
	stamp := time.Now().UTC().Format(backupStampLayout)
	aside := filepath.Join(plan.DataDir, "pre-restore-"+stamp)
	if err := os.MkdirAll(aside, 0o700); err != nil {
		return nil, serr.Wrap(err, "failed to create the directory for the replaced databases", "dir", aside)
	}

	files := []BackupFile{plan.Set.Public, plan.Set.Private}
	var moved []string // live names moved aside so far, for the rollback
	rollback := func() {
		for _, name := range moved {
			_ = os.Remove(filepath.Join(plan.DataDir, name))
			_ = os.Rename(filepath.Join(aside, name), filepath.Join(plan.DataDir, name))
		}
	}

	for _, f := range files {
		live := filepath.Join(plan.DataDir, f.Name)
		if _, err := os.Stat(live); err == nil {
			if err := os.Rename(live, filepath.Join(aside, f.Name)); err != nil {
				rollback()
				return nil, serr.Wrap(err, "failed to move the live database aside", "file", f.Name)
			}
			moved = append(moved, f.Name)
		}
	}
	for _, f := range files {
		if err := copyFileSynced(filepath.Join(plan.Dir, f.Name), filepath.Join(plan.DataDir, f.Name)); err != nil {
			rollback()
			return nil, serr.Wrap(err, "failed to copy the backup into place", "file", f.Name)
		}
	}
	syncDir(plan.DataDir)

	res := &RestoreResult{Set: plan.Set, MovedAside: aside}

	// Open what was restored: proof it is a database this process can read
	// (the private copy needs the same encryption key it was taken with), and
	// the moment to renew a spoke's identity.
	if err := InitDB(); err != nil {
		CloseDB()
		rollback()
		return nil, serr.Wrap(err, "the restored databases would not open, so the previous ones were put back"+
			" (an encrypted private copy needs the same "+EncryptionKeyEnvVar+")")
	}
	defer CloseDB()
	res.OpenedAfter = true

	hubs, err := RenewSyncPeerIdentities()
	if err != nil {
		return res, serr.Wrap(err, "the backup is restored, but this spoke's sync identity could not be renewed;"+
			" it may not receive changes made since the backup")
	}
	res.SpokePeers = hubs
	return res, nil
}

// copyFileSynced copies src to dst through a temp file that is fsynced and
// renamed into place, mode 0600 like the backups themselves.
func copyFileSynced(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".restoring"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// RenewSyncPeerIdentities gives this machine a new peer id for every hub it
// syncs with, moving every row recorded under the old id to the new one (see
// the file header). It returns the hub URLs renewed; none on a machine that is
// not a spoke.
func RenewSyncPeerIdentities() ([]string, error) {
	rows, err := pubDB.Query(`SELECT hub_url, peer_id FROM sync_state`)
	if err != nil {
		return nil, serr.Wrap(err, "failed to read sync state")
	}
	type hubPeer struct{ url, peer string }
	var hubs []hubPeer
	for rows.Next() {
		var hp hubPeer
		if err := rows.Scan(&hp.url, &hp.peer); err != nil {
			rows.Close()
			return nil, serr.Wrap(err, "failed to scan sync state")
		}
		hubs = append(hubs, hp)
	}
	rows.Close()

	var renewed []string
	for _, hp := range hubs {
		newPeer := uuid.New().String()
		// The marks first, the sync_state row last: a crash part-way leaves
		// the old id in sync_state with some marks already moved, and
		// running the restore's renewal again finishes the move (the WHERE
		// on the old id matches only what is left).
		for _, en := range []*dbEngine{pubDB, privDB} {
			if _, err := en.Exec(`UPDATE note_change_sync_peers SET peer_id = ? WHERE peer_id = ?`, newPeer, hp.peer); err != nil {
				return renewed, serr.Wrap(err, "failed to move note change marks to the new peer id")
			}
		}
		for _, stmt := range []string{
			`UPDATE category_change_sync_peers SET peer_id = ? WHERE peer_id = ?`,
			`UPDATE sync_issues SET peer_id = ? WHERE peer_id = ?`,
		} {
			if _, err := pubDB.Exec(stmt, newPeer, hp.peer); err != nil {
				return renewed, serr.Wrap(err, "failed to move sync rows to the new peer id")
			}
		}
		if _, err := pubDB.Exec(`UPDATE sync_state SET peer_id = ?, updated_at = ? WHERE hub_url = ?`,
			newPeer, time.Now(), hp.url); err != nil {
			return renewed, serr.Wrap(err, "failed to record the new peer id")
		}
		logger.Info("Renewed this spoke's sync identity after a restore", "hub_url", hp.url,
			"old_peer_id", hp.peer, "new_peer_id", newPeer)
		renewed = append(renewed, hp.url)
	}
	return renewed, nil
}
