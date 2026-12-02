package models

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/rohanthewiz/serr"
)

// computeContentChecksum hashes what every live note and category SAYS, for
// the consistency check (N-087). computeSyncChecksum hashes which GUIDs exist,
// so two sides holding the same items with different text agreed with it.
//
// One line per item, sorted, hashed:
//
//	n <guid> <sha256 of title, description, body, tags, private, filing>
//	c <guid> <sha256 of name, description, subcategories>
//
// Only what sync carries is included, normalised so that two copies that
// mean the same thing hash the same: NULL and "" are equal (one side may have
// stored either), a note's filing is its category GUIDs with their selected
// subcategories, each list sorted. Ids, versions and timestamps are left out:
// each machine assigns its own.
//
// The follow-up flag is left out too, although sync carries it since N-084.
// Both sides compute this independently and compare, so adding a field means
// a hub and a spoke on either side of the change disagree on every note, for
// good. A flag that disagrees is not worth that.
func computeContentChecksum(userGUID string) (string, error) {
	var lines []string

	// Category id → GUID, to express filing portably.
	catGUID := map[int64]string{}
	rows, err := pubDB.Query(`SELECT id, guid FROM categories`)
	if err != nil {
		return "", serr.Wrap(err, "failed to read categories for the content checksum")
	}
	for rows.Next() {
		var id int64
		var guid string
		if err := rows.Scan(&id, &guid); err != nil {
			rows.Close()
			return "", serr.Wrap(err, "failed to scan a category")
		}
		catGUID[id] = guid
	}
	rows.Close()

	for _, en := range []*dbEngine{pubDB, privDB} {
		filing, err := noteFilingByID(en, catGUID)
		if err != nil {
			return "", err
		}
		q := `SELECT id, guid, title, description, body, tags, is_private FROM notes WHERE deleted_at IS NULL`
		var args []any
		if userGUID != "" {
			q += ` AND created_by = ?`
			args = append(args, userGUID)
		}
		rows, err := en.Query(q, args...)
		if err != nil {
			return "", serr.Wrap(err, "failed to read notes for the content checksum")
		}
		for rows.Next() {
			var id int64
			var guid, title string
			var desc, body, tags sql.NullString
			var private bool
			if err := rows.Scan(&id, &guid, &title, &desc, &body, &tags, &private); err != nil {
				rows.Close()
				return "", serr.Wrap(err, "failed to scan a note")
			}
			lines = append(lines, "n "+guid+" "+hashFields(title, desc.String, body.String, tags.String,
				strconv.FormatBool(private), filing[id]))
		}
		rows.Close()
	}

	q := `SELECT guid, name, description, subcategories FROM categories`
	var args []any
	if userGUID != "" {
		q += ` WHERE created_by = ?`
		args = append(args, userGUID)
	}
	rows, err = pubDB.Query(q, args...)
	if err != nil {
		return "", serr.Wrap(err, "failed to read categories for the content checksum")
	}
	for rows.Next() {
		var guid, name string
		var desc, subs sql.NullString
		if err := rows.Scan(&guid, &name, &desc, &subs); err != nil {
			rows.Close()
			return "", serr.Wrap(err, "failed to scan a category")
		}
		lines = append(lines, "c "+guid+" "+hashFields(name, desc.String, sortedSubcats(subs.String)))
	}
	rows.Close()

	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:]), nil
}

// noteFilingByID reads one database's links as "catGUID:sub,sub" entries per
// note id, sorted and joined, for the content checksum.
func noteFilingByID(en *dbEngine, catGUID map[int64]string) (map[int64]string, error) {
	rows, err := en.Query(`SELECT note_id, category_id, subcategories FROM note_categories`)
	if err != nil {
		return nil, serr.Wrap(err, "failed to read note filing for the content checksum")
	}
	defer rows.Close()
	parts := map[int64][]string{}
	for rows.Next() {
		var noteID, catID int64
		var subs sql.NullString
		if err := rows.Scan(&noteID, &catID, &subs); err != nil {
			return nil, serr.Wrap(err, "failed to scan a note link")
		}
		guid, ok := catGUID[catID]
		if !ok {
			continue // a link to a category that is gone; sync does not carry it
		}
		parts[noteID] = append(parts[noteID], guid+":"+sortedSubcats(subs.String))
	}
	out := make(map[int64]string, len(parts))
	for id, p := range parts {
		sort.Strings(p)
		out[id] = strings.Join(p, ";")
	}
	return out, rows.Err()
}

// sortedSubcats normalises a subcategory JSON array to its names sorted and
// comma-joined; anything unparsable is used as it is.
func sortedSubcats(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var subs []string
	if err := json.Unmarshal([]byte(raw), &subs); err != nil {
		return raw
	}
	sort.Strings(subs)
	return strings.Join(subs, ",")
}

// hashFields hashes fields joined by a separator no field can contain.
func hashFields(fields ...string) string {
	h := sha256.New()
	for i, f := range fields {
		if i > 0 {
			h.Write([]byte{0x1f})
		}
		h.Write([]byte(f))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
