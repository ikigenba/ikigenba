package store

import (
	"context"
	"database/sql"
)

// Reconcile repairs at most n of the records the previous release left without
// a tracking id or a page row, and reports whether it repaired any.
func (s *Store) Reconcile(ctx context.Context, n int) (bool, error) {
	return result(ctx, s, true, func(tx *sql.Tx) (bool, error) {
		if n < 1 {
			return false, ErrUnreachable
		}
		// Visits take their piece's id, so pieces come first.
		pieces, e := s.reconcilePieces(ctx, tx, n)
		if e != nil {
			return false, e
		}
		left := int64(n - pieces)
		for _, q := range []string{
			"UPDATE visits SET tracking_id=(SELECT tracking_id FROM pieces WHERE id=visits.piece) WHERE seq IN (SELECT v.seq FROM visits v CROSS JOIN pieces p ON p.id=v.piece WHERE v.tracking_id='' AND p.tracking_id<>'' LIMIT ?)",
			"INSERT INTO pages(url) SELECT DISTINCT destination FROM campaigns WHERE deleted=0 AND NOT EXISTS(SELECT 1 FROM pages WHERE url=campaigns.destination) LIMIT ?",
		} {
			if left == 0 {
				break
			}
			r, e := tx.ExecContext(ctx, q, left)
			if e != nil {
				return false, e
			}
			done, e := r.RowsAffected()
			if e != nil {
				return false, e
			}
			left -= done
		}
		return left < int64(n), nil
	})
}

func (s *Store) reconcilePieces(ctx context.Context, tx *sql.Tx, n int) (int, error) {
	ps, e := query[Piece](ctx, tx, "SELECT p.* FROM pieces p CROSS JOIN members m ON m.campaign=p.campaign AND m.candidate=p.candidate WHERE p.tracking_id='' LIMIT ?", n)
	if e != nil {
		return 0, e
	}
	for _, p := range ps {
		m, e := one[Member](ctx, tx, "SELECT added_user_id,added_user_email FROM members WHERE campaign=? AND candidate=?", p.Campaign, p.Candidate)
		if e != nil {
			return 0, e
		}
		t := TrackingID{Code: p.Token, Candidate: p.Candidate, Created: p.Created, CreatedUserID: m.AddedUserID, CreatedUserEmail: m.AddedUserEmail}
		if t.ID, e = s.mintTrackingID(ctx, tx); e != nil {
			return 0, e
		}
		if e = insertTrackingID(ctx, tx, t); e != nil {
			return 0, e
		}
		if e = exec(ctx, tx, "UPDATE pieces SET tracking_id=? WHERE id=?", t.ID, p.ID); e != nil {
			return 0, e
		}
	}
	return len(ps), nil
}
