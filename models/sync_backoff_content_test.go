package models

import (
	"database/sql"
	"testing"
	"time"
)

// N-087: the backoff is measured from the last failure and grows from the
// sync interval; the consistency check sees content, not just membership.

func TestBackoffGrowsFromTheIntervalAndIsMeasuredFromTheFailure(t *testing.T) {
	sc := &SyncClient{config: &SyncConfig{Interval: 5 * time.Minute}}
	want := []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour, time.Hour}
	for i, w := range want {
		sc.consecutiveFailures = i + 1
		if got := sc.calculateBackoff(); got != w {
			t.Errorf("after %d failures: backoff %v, want %v", i+1, got, w)
		}
	}

	now := time.Now()
	sc.consecutiveFailures = 2
	sc.lastFailureAt = now.Add(-9 * time.Minute)
	sc.lastSync = now.Add(-3 * time.Hour) // long ago: it must not make the cycle due
	if sc.cycleDue(now) {
		t.Error("due 9 minutes after a second failure; the backoff is 10")
	}
	if !sc.cycleDue(now.Add(time.Minute)) {
		t.Error("not due once the backoff has passed")
	}

	sc.consecutiveFailures = 0
	sc.lastSync = now.Add(-4 * time.Minute)
	if sc.cycleDue(now) {
		t.Error("a healthy spoke is due before its interval")
	}
}

func TestContentChecksumFollowsWhatItemsSay(t *testing.T) {
	n065DB(t)
	note, err := CreateNote(NoteInput{GUID: "n087-note", Title: "T", Body: strPtr("body one")}, "u")
	if err != nil {
		t.Fatal(err)
	}
	sum := func() string {
		t.Helper()
		s, err := computeContentChecksum("")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	base := sum()
	if same := sum(); same != base {
		t.Fatal("the checksum is not deterministic")
	}

	// Not content: the flag (synced since N-084, but left out of the checksum
	// so peers on either side of that change agree) and the version it bumps.
	if _, err := ToggleNoteFlag(note.ID, "u"); err != nil {
		t.Fatal(err)
	}
	if sum() != base {
		t.Error("a flag toggle changed the content checksum")
	}
	// NULL and "" are the same description.
	if _, err := pubDB.Exec(`UPDATE notes SET description = '' WHERE id = ?`, note.ID); err != nil {
		t.Fatal(err)
	}
	if sum() != base {
		t.Error(`a NULL description and "" hash differently`)
	}

	// Content: the body, and the filing.
	if _, err := pubDB.Exec(`UPDATE notes SET body = ? WHERE id = ?`, sql.NullString{String: "body two", Valid: true}, note.ID); err != nil {
		t.Fatal(err)
	}
	afterBody := sum()
	if afterBody == base {
		t.Error("a different body left the checksum unchanged")
	}
	cat, err := CreateCategory(CategoryInput{Name: "C", Subcategories: []string{"b", "a"}}, "u")
	if err != nil {
		t.Fatal(err)
	}
	withCat := sum()
	if err := AddCategoryToNoteWithSubcategories(note.ID, cat.ID, []string{"b", "a"}, "u"); err != nil {
		t.Fatal(err)
	}
	filed := sum()
	if filed == withCat {
		t.Error("filing the note left the checksum unchanged")
	}
	// The order a subcategory selection was stored in does not matter.
	if err := UpdateNoteCategorySubcategories(note.ID, cat.ID, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if sum() != filed {
		t.Error("reordering a subcategory selection changed the checksum")
	}
}
