package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// untold picks the calls campaigns is still to be told of. Its condition is
// spelled as that of the index bookings_untold is, so that the index serves it.
const untold = `SELECT id, tracking, coalesce(moved, start), state = 'cancelled', hold_ends, confirmed, cancelled FROM bookings
	WHERE tracking IS NOT NULL AND unknown_code = 0 AND (state = 'scheduled' OR was_scheduled = 1)
	AND (told_start IS NOT coalesce(moved, start) OR told_cancelled <> (state = 'cancelled'))
	AND id > ? ORDER BY id LIMIT 1`

// nextTelling reads the first untold telling after a booking. When an earlier
// release scheduled or cancelled the call and stored no time of it, dated is
// false and the telling has the nearest times known at now.
func nextTelling(ctx context.Context, tx *sql.Tx, now int64, after string) (t Telling, dated bool, err error) {
	var start, holdEnds int64
	var over bool
	var confirmed, cancelled sql.NullInt64
	err = tx.QueryRowContext(ctx, untold, after).Scan(&t.Booking, &t.Code, &start, &over, &holdEnds, &confirmed, &cancelled)
	if errors.Is(err, sql.ErrNoRows) {
		return Telling{}, true, ErrNotFound
	}
	if err != nil {
		return Telling{}, false, err
	}
	dated = confirmed.Valid && (cancelled.Valid || !over)
	nearest := min(holdEnds, now)
	if over {
		if !cancelled.Valid {
			cancelled.Int64 = now
		}
		nearest = min(nearest, cancelled.Int64)
		t.Cancelled = instant(cancelled.Int64)
	}
	if !confirmed.Valid {
		confirmed.Int64 = nearest
	}
	t.Start, t.Confirmed = instant(start), instant(confirmed.Int64)
	return t, dated, nil
}

// NextTelling returns the untold telling of the first booking whose id is
// greater than after, if there is one. Times it had to make up are stored, so
// that it returns the same ones again.
func (s *Store) NextTelling(ctx context.Context, after string) (Telling, bool, error) {
	var t Telling
	var dated bool
	err := s.read(ctx, func(tx *sql.Tx, now int64) (err error) {
		t, dated, err = nextTelling(ctx, tx, now, after)
		return err
	})
	if err == nil && !dated {
		err = s.write(ctx, func(tx *sql.Tx, now int64) (err error) {
			if t, dated, err = nextTelling(ctx, tx, now, after); err != nil || dated {
				return err
			}
			return exec(ctx, tx, "UPDATE bookings SET confirmed = ?, cancelled = ? WHERE id = ?", t.Confirmed.UnixMilli(), moment(t.Cancelled), t.Booking)
		})
	}
	if errors.Is(err, ErrNotFound) {
		return Telling{}, false, nil
	}
	if err != nil {
		return Telling{}, false, err
	}
	return t, true, nil
}

// moment is how a time that may be zero is stored.
func moment(t time.Time) sql.NullInt64 {
	return sql.NullInt64{Int64: t.UnixMilli(), Valid: !t.IsZero()}
}

// Told records that campaigns was told t, and for good that it does not know
// the code when known is false.
func (s *Store) Told(ctx context.Context, t Telling, known bool) error {
	return s.write(ctx, func(tx *sql.Tx, _ int64) error {
		return exec(ctx, tx, "UPDATE bookings SET told_start = ?, told_cancelled = ?, unknown_code = max(unknown_code, ?) WHERE id = ?",
			t.Start.UnixMilli(), !t.Cancelled.IsZero(), !known, t.Booking)
	})
}
