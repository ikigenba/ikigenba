package store

import (
	"context"
	"database/sql"
	"slices"
	"time"
)

// MergedIDsMax bounds the ids one MergedIDs call answers.
const MergedIDsMax = 500

// TrackingVisit is the first visit to a tracking id that belongs to no campaign.
type TrackingVisit struct {
	Candidate, TrackingID string
	Opened                time.Time
}

var trackingVisitColumns = columns("candidate:Candidate tracking_id:TrackingID opened:Opened")

// RecordTrackingVisit keeps a tracking id's earliest visit on the active candidate it first named.
func (s *Store) RecordTrackingVisit(ctx context.Context, candidate, trackingID string, at time.Time) error {
	return unreachable(s.writeTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if candidate == "" || trackingID == "" || at.IsZero() {
			return ErrUnreachable
		}
		c, err := activeEnd(ctx, tx, candidate)
		if err != nil {
			return err
		}
		vs, err := readRecords[TrackingVisit](ctx, tx, "tracking_visits", trackingVisitColumns, " WHERE tracking_id=?", trackingID)
		if err != nil {
			return err
		}
		v := TrackingVisit{Candidate: c.ID, TrackingID: trackingID, Opened: at.UTC().Truncate(time.Second)}
		if len(vs) > 0 {
			if !v.Opened.Before(vs[0].Opened) {
				return nil
			}
			v.Candidate = vs[0].Candidate
		}
		return insertRecord(ctx, tx, "tracking_visits", trackingVisitColumns, v, nil)
	}))
}

// TrackingVisits reads a candidate's own visits, newest first, without following merges.
func (s *Store) TrackingVisits(ctx context.Context, candidate string) ([]TrackingVisit, error) {
	var out []TrackingVisit
	err := unreachable(s.readTx(ctx, func(tx *sql.Tx) error {
		if _, err := candidateKey(ctx, tx, candidate); err != nil {
			return err
		}
		var err error
		out, err = readRecords[TrackingVisit](ctx, tx, "tracking_visits", trackingVisitColumns, " WHERE candidate=? ORDER BY opened DESC,tracking_id", candidate)
		return err
	}))
	if err != nil {
		return nil, err
	}
	return out, nil
}

// MergedIDs reads the ids merged into a candidate, directly or through another,
// and whether more than MergedIDsMax are.
func (s *Store) MergedIDs(ctx context.Context, candidate string) ([]string, bool, error) {
	ids := []string{}
	err := unreachable(s.readTx(ctx, func(tx *sql.Tx) error {
		if _, err := candidateKey(ctx, tx, candidate); err != nil {
			return err
		}
		// Repeating the partial index's condition lets each step search it.
		rows, err := querySQL(ctx, tx, `WITH RECURSIVE merged(id) AS (SELECT id FROM candidates WHERE merged_into=? AND merged_into<>'' UNION SELECT c.id FROM merged JOIN candidates c ON c.merged_into=merged.id WHERE c.merged_into<>'') SELECT id FROM merged LIMIT ?`, candidate, MergedIDsMax+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	}))
	if err != nil {
		return nil, false, err
	}
	more := len(ids) > MergedIDsMax
	ids = ids[:min(len(ids), MergedIDsMax)]
	slices.Sort(ids)
	return ids, more, nil
}

func mergeTrackingVisits(ctx context.Context, tx *sql.Tx, survivor, other string) error {
	return execSQL(ctx, tx, "UPDATE tracking_visits SET candidate=? WHERE candidate=?", survivor, other)
}
