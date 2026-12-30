package store_test

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/candidates"
	"github.com/ikigenba/ikigenba/candidates/internal/store"
)

// R-2YD5-OX6A
func TestTrackingVisitsMigrationBytes(t *testing.T) {
	raw, err := fs.ReadFile(candidates.Migrations(), "0032_tracking_visits.sql")
	contractOK(t, err)
	contractEqual(t, string(raw), "CREATE TABLE tracking_visits (tracking_id TEXT PRIMARY KEY, candidate TEXT NOT NULL, opened TEXT NOT NULL) WITHOUT ROWID;\n"+
		"CREATE INDEX tracking_visits_candidate ON tracking_visits(candidate,opened);\n"+
		"CREATE INDEX candidates_merged ON candidates(merged_into) WHERE merged_into <> '';\n")
}

// writeCandidateBeforeTracking names every column the files up to 0031 give candidates,
// with the previous store's conflict update.
func writeCandidateBeforeTracking(ctx context.Context, tx *sql.Tx, id, status, mergedInto string) error {
	const at = "2026-12-01T00:00:00Z"
	_, err := tx.ExecContext(ctx, `INSERT INTO candidates (id,status,merged_into,name,names,street,city,state,zip,county,phone,email,people,class,cargo,created,updated,name_source,name_record,address_source,address_record,phone_source,phone_record,email_source,email_record,other_names,other_addresses,other_phones,other_emails,names_lower) VALUES (?,?,?,'Prior business','["Prior business"]','','','','','','','','[]','','[]',?,?,'fmcsa','row','','','','','','','[]','[]','[]','[]','prior business') ON CONFLICT DO UPDATE SET status=excluded.status,merged_into=excluded.merged_into,updated=excluded.updated`, id, status, mergedInto, at, at)
	return err
}

// R-MS1U-JK0A
func TestTrackingVisitsMigrationAnswersPreviousMerges(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "upgrade.db")
	d, err := db.Open(ctx, db.Config{Path: path, Migrations: earlierMigrations(t, "0031_pass_kinds.sql")})
	contractOK(t, err)
	a, b, c, e := "cand_1111111111111111", "cand_2222222222222222", "cand_3333333333333333", "cand_4444444444444444"
	other, lone := "cand_5555555555555555", "cand_6666666666666666"
	contractOK(t, d.Write(ctx, func(tx *sql.Tx) error {
		for _, r := range [][3]string{{a, store.StatusMerged, b}, {b, store.StatusMerged, c}, {c, store.StatusActive, ""}, {e, store.StatusMerged, c}, {other, store.StatusMerged, lone}, {lone, store.StatusActive, ""}} {
			if err := writeCandidateBeforeTracking(ctx, tx, r[0], r[1], r[2]); err != nil {
				return err
			}
		}
		return nil
	}))
	contractOK(t, d.Close())
	d, err = db.Open(ctx, db.Config{Path: path, Migrations: candidates.Migrations()})
	contractOK(t, err)
	defer func() { contractOK(t, d.Close()) }()
	s := store.New(d, store.Config{})
	for id, want := range map[string][]string{a: {}, b: {a}, c: {a, b, e}, e: {}, other: {}, lone: {other}} {
		visits, err := s.TrackingVisits(ctx, id)
		contractOK(t, err)
		contractEqual(t, visits, []store.TrackingVisit{})
		ids, more, err := s.MergedIDs(ctx, id)
		contractOK(t, err)
		contractEqual(t, ids, want)
		contractEqual(t, more, false)
	}
}

// R-MOE5-E8S7
func TestPreviousCandidateWritesPreserveTrackingVisits(t *testing.T) {
	f := contractDB(t)
	ctx := context.Background()
	ids := trackingSeed(t, f, "c", "d")
	c, d := ids[0], ids[1]
	contractOK(t, f.s.RecordTrackingVisit(ctx, c, "trk_kept", f.now))
	want := trackingVisits(t, f, c)
	contractEqual(t, len(want), 1)
	inserted := "cand_eeeeeeeeeeeeeeee"
	contractOK(t, f.d.Write(ctx, func(tx *sql.Tx) error {
		return writeCandidateBeforeTracking(ctx, tx, inserted, store.StatusActive, "")
	}))
	contractOK(t, f.d.Write(ctx, func(tx *sql.Tx) error {
		return writeCandidateBeforeTracking(ctx, tx, d, store.StatusMerged, c)
	}))
	for range 2 {
		contractEqual(t, trackingVisits(t, f, c), want)
		got, more := mergedIDs(t, f, c)
		contractEqual(t, got, []string{d})
		contractEqual(t, more, false)
		row, err := f.s.GetCandidate(ctx, inserted)
		contractOK(t, err)
		contractEqual(t, row.Status, store.StatusActive)
		f.reopen()
	}
}
