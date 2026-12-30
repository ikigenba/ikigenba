package store

import (
	"context"
	"database/sql"
	"time"
)

// Call is a scheduled call that came from a tracking id.
type Call struct {
	Call, TrackingID            string
	Start, Confirmed, Cancelled time.Time
}

// RecordCall keeps a call against the id the code belongs to, or brings one it holds up to date.
func (s *Store) RecordCall(ctx context.Context, code string, c Call) (bool, error) {
	// As in Visit, an unknown code takes no write.
	ids, e := result(ctx, s, false, func(tx *sql.Tx) ([]string, error) {
		if c.Call == "" || c.Start.IsZero() || c.Confirmed.IsZero() {
			return nil, ErrInvalid
		}
		return keys(ctx, tx, "SELECT id FROM tracking_ids WHERE code=?", code)
	})
	if e != nil || len(ids) == 0 {
		return false, e
	}
	return result(ctx, s, true, func(tx *sql.Tx) (bool, error) {
		e := exec(ctx, tx, "INSERT INTO calls(call,tracking_id,start,confirmed,cancelled)VALUES(?,?,?,?,?) ON CONFLICT(call) DO UPDATE SET start=excluded.start,cancelled=CASE WHEN calls.cancelled='' THEN excluded.cancelled ELSE calls.cancelled END", c.Call, ids[0], text(c.Start), text(c.Confirmed), text(c.Cancelled))
		return e == nil, e
	})
}

// CallsFirst is the indexed SQL statement for this window.
const CallsFirst = "SELECT call FROM calls WHERE tracking_id=? ORDER BY confirmed DESC,call DESC LIMIT ?"

// CallsAfter is the indexed SQL statement for this window.
const CallsAfter = "SELECT call FROM calls WHERE tracking_id=? AND (confirmed,call)<(?,?) ORDER BY confirmed DESC,call DESC LIMIT ?"

// ListCalls reads a tracking id's calls, latest confirmed first.
func (s *Store) ListCalls(ctx context.Context, id, confirmed, call string, n int) ([]Call, error) {
	return result(ctx, s, false, func(tx *sql.Tx) ([]Call, error) {
		if n < 1 {
			return nil, ErrUnreachable
		}
		if _, e := trackingID(ctx, tx, id); e != nil {
			return nil, e
		}
		q, args := CallsFirst, []any{id, n}
		if call != "" {
			q, args = CallsAfter, []any{id, confirmed, call, n}
		}
		return each(ctx, tx, func(key string) (Call, error) {
			return one[Call](ctx, tx, "SELECT * FROM calls WHERE call=?", key)
		}, q, args...)
	})
}
