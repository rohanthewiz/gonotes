package models

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

// N-074: "unsent to a peer" became a LEFT JOIN anti-join instead of
// `id NOT IN (SELECT …)`. The failure an anti-join invites is putting the
// peer test in the wrong place: a mark for ANOTHER peer must not hide a
// change, which only holds while `sp.peer_id = ?` stays in the ON clause.
// This pins that, plus the owner filter and both note databases, across
// every reader of the unsent log: the pull/push list, the prompt count and
// the per-item pending reads conflict detection uses.
func TestUnsentAntiJoinOnlyHonoursThisPeersMarks(t *testing.T) {
	n065DB(t)
	const (
		hub   = "n074-hub"
		other = "n074-other"
	)

	// u1: a public note, a private note (the other database) and a
	// category. u2: one public note, which the owner filter must drop.
	pub, err := CreateNote(NoteInput{GUID: "n074-pub", Title: "pub"}, "u1")
	if err != nil {
		t.Fatalf("CreateNote pub: %v", err)
	}
	priv, err := CreateNote(NoteInput{GUID: "n074-priv", Title: "priv", IsPrivate: true}, "u1")
	if err != nil {
		t.Fatalf("CreateNote priv: %v", err)
	}
	if _, err := CreateNote(NoteInput{GUID: "n074-u2", Title: "u2"}, "u2"); err != nil {
		t.Fatalf("CreateNote u2: %v", err)
	}
	cat, err := CreateCategory(CategoryInput{Name: "N074"}, "u1")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}

	// Marks: the public note's changes for the OTHER peer only, the private
	// note's for the hub, the category's for the other peer only.
	markNoteChanges(t, pub.GUID, other)
	markNoteChanges(t, priv.GUID, hub)
	cats, err := GetUnsentCategoryChangesForPeer(other, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cats {
		if c.CategoryGUID == cat.GUID {
			if err := MarkCategoryChangeSyncedToPeer(c.ID, other); err != nil {
				t.Fatal(err)
			}
		}
	}

	// The unsent list, per peer and owner.
	assertUnsentNotes(t, hub, "u1", []string{pub.GUID})
	assertUnsentNotes(t, hub, "", []string{pub.GUID, "n074-u2"})
	assertUnsentNotes(t, other, "u1", []string{priv.GUID})
	assertUnsentCategories(t, hub, "u1", []string{cat.GUID})
	assertUnsentCategories(t, other, "u1", nil)

	// The prompt count agrees with the lists: for the hub, the public note's
	// create plus the category's; for the other peer, the private note's.
	for _, tc := range []struct {
		peer, user string
		want       int
	}{{hub, "u1", 2}, {other, "u1", 1}, {hub, "", 3}} {
		n, err := CountUnsentChangesForPeer(tc.peer, tc.user)
		if err != nil {
			t.Fatalf("CountUnsentChangesForPeer(%s, %q): %v", tc.peer, tc.user, err)
		}
		if n != tc.want {
			t.Errorf("CountUnsentChangesForPeer(%s, %q) = %d, want %d", tc.peer, tc.user, n, tc.want)
		}
	}

	// Per-item pending reads, as conflict detection asks them.
	for _, tc := range []struct {
		peer, guid string
		want       bool
	}{{hub, pub.GUID, true}, {other, pub.GUID, false}, {hub, priv.GUID, false}, {other, priv.GUID, true}} {
		got, err := GetPendingNoteChanges(tc.peer, tc.guid)
		if err != nil {
			t.Fatal(err)
		}
		if (len(got) > 0) != tc.want {
			t.Errorf("GetPendingNoteChanges(%s, %s) = %d changes, want pending=%v", tc.peer, tc.guid, len(got), tc.want)
		}
	}
	for _, tc := range []struct {
		peer string
		want bool
	}{{hub, true}, {other, false}} {
		got, err := GetPendingCategoryChanges(tc.peer, cat.GUID)
		if err != nil {
			t.Fatal(err)
		}
		if (len(got) > 0) != tc.want {
			t.Errorf("GetPendingCategoryChanges(%s) = %d changes, want pending=%v", tc.peer, len(got), tc.want)
		}
	}
}

// markNoteChanges marks every change for noteGUID as sent to peer.
func markNoteChanges(t *testing.T, noteGUID, peer string) {
	t.Helper()
	changes, err := GetUnsentChangesForPeer(peer, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.NoteGUID == noteGUID {
			if err := MarkChangeSyncedToPeer(c.ID, peer); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func assertUnsentNotes(t *testing.T, peer, user string, want []string) {
	t.Helper()
	changes, err := GetUnsentChangesForPeer(peer, user, 0)
	if err != nil {
		t.Fatalf("GetUnsentChangesForPeer(%s, %q): %v", peer, user, err)
	}
	var got []string
	for _, c := range changes {
		got = append(got, c.NoteGUID)
	}
	assertGUIDSet(t, fmt.Sprintf("unsent notes to %s for %q", peer, user), got, want)
}

func assertUnsentCategories(t *testing.T, peer, user string, want []string) {
	t.Helper()
	changes, err := GetUnsentCategoryChangesForPeer(peer, user, 0)
	if err != nil {
		t.Fatalf("GetUnsentCategoryChangesForPeer(%s, %q): %v", peer, user, err)
	}
	var got []string
	for _, c := range changes {
		got = append(got, c.CategoryGUID)
	}
	assertGUIDSet(t, fmt.Sprintf("unsent categories to %s for %q", peer, user), got, want)
}

// assertGUIDSet compares as sets: one item can carry several changes.
func assertGUIDSet(t *testing.T, what string, got, want []string) {
	t.Helper()
	seen := map[string]bool{}
	var uniq []string
	for _, g := range got {
		if !seen[g] {
			seen[g] = true
			uniq = append(uniq, g)
		}
	}
	sort.Strings(uniq)
	w := append([]string(nil), want...)
	sort.Strings(w)
	if strings.Join(uniq, ",") != strings.Join(w, ",") {
		t.Errorf("%s = %v, want %v", what, uniq, w)
	}
}

// BenchmarkUnsentChangesForPeer measures the unsent-log reads on a log
// whose rows are all but 10 already marked for the peer: the steady state
// of a long-lived spoke, and the shape where NOT IN went quadratic.
//
// Run with: go test ./models -run '^$' -bench UnsentChangesForPeer
//
// Reference (2026-12-02, Apple silicon, one database, all-but-10 marked):
//
//	rows   NOT IN   anti-join
//	1000     8ms        2ms
//	4000    67ms        5ms
//	16000   1.0s       19ms
func BenchmarkUnsentChangesForPeer(b *testing.B) {
	for _, size := range []int{1000, 4000, 16000} {
		b.Run(fmt.Sprintf("rows=%d", size), func(b *testing.B) {
			if err := InitTestDB(b.TempDir()); err != nil {
				b.Fatalf("InitTestDB: %v", err)
			}
			defer CloseDB()
			seedMarkedNoteLog(b, size, "bench-hub")
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := CountUnsentChangesForPeer("bench-hub", ""); err != nil {
					b.Fatal(err)
				}
				if _, err := GetUnsentChangesForPeer("bench-hub", "", 100); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// seedMarkedNoteLog writes size bare note_changes rows to the public
// database, in 500-row statements, marking all but the last 10 for peer.
// Raw SQL rather than CreateNote: the benchmark is about the log's size,
// and building thousands of real notes would dominate the setup.
func seedMarkedNoteLog(b *testing.B, size int, peer string) {
	b.Helper()
	for start := 0; start < size; start += 500 {
		var vals, marks []string
		for i := start; i < start+500 && i < size; i++ {
			id := i + 1
			vals = append(vals, fmt.Sprintf(
				"(%d, 'bench-c-%d', 'bench-n-%d', %d, NULL, 'u', CURRENT_TIMESTAMP)", id, id, id%50, OperationUpdate))
			if i < size-10 {
				marks = append(marks, fmt.Sprintf("(%d, '%s')", id, peer))
			}
		}
		if _, err := pubDB.Exec(`INSERT INTO note_changes
			(id, guid, note_guid, operation, note_fragment_id, change_user, created_at) VALUES ` +
			strings.Join(vals, ",")); err != nil {
			b.Fatal(err)
		}
		if len(marks) > 0 {
			if _, err := pubDB.Exec(`INSERT INTO note_change_sync_peers (note_change_id, peer_id) VALUES ` +
				strings.Join(marks, ",")); err != nil {
				b.Fatal(err)
			}
		}
	}
}
