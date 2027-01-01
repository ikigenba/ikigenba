package store

import (
	"context"
	"database/sql"
	"time"
)

// coming is a call to come as far as its reminder and its starting email go by
// it: whether each is still to be handed over.
type coming struct {
	id               string
	start            time.Time
	remind, starting bool
}

// toTrigger picks the calls to come with an email still to be handed over. When a
// call was confirmed counts only against the start it was confirmed for. What an
// earlier release could not tell to have sent it has left.
const toTrigger = `SELECT id, start, reminded = 0, starting FROM (
	SELECT id, start, reminded, starting_sent = 0 AND starting_unknown < ? AND (followed = 1 OR coalesce(confirmed, 0) <= start - ?) AS starting
	FROM bookings WHERE state IN ('held', 'scheduled') AND state = 'scheduled' AND start > ?)
	WHERE reminded = 0 OR starting ORDER BY start`

// Trigger hands over every reminder and every starting email that is due, each in
// a change of its own, and returns when the next will be, the zero time for none.
func (s *Store) Trigger(ctx context.Context) (next time.Time, err error) {
	for again := true; again && err == nil; {
		err = s.write(ctx, func(tx *sql.Tx, now int64) (err error) {
			again, next, err = s.triggerOne(ctx, tx, now)
			return err
		})
	}
	if err != nil {
		return time.Time{}, err
	}
	return next, nil
}

// triggerOne hands over the first email it finds due, or returns when the next
// will be.
func (s *Store) triggerOne(ctx context.Context, tx *sql.Tx, now int64) (handed bool, next time.Time, err error) {
	calls, err := callsToCome(ctx, tx, now)
	if err != nil {
		return false, time.Time{}, err
	}
	for _, c := range calls {
		if c.remind {
			at := c.start.Add(-RemindBefore)
			if !at.After(instant(now)) {
				return true, time.Time{}, s.trigger(ctx, tx, now, c.id, MailReminder, "reminded")
			}
			next = Earliest(next, at)
		}
		if c.starting {
			at := c.start.Add(-StartingBefore)
			if !at.After(instant(now)) {
				return true, time.Time{}, s.trigger(ctx, tx, now, c.id, MailStarting, "starting_sent")
			}
			next = Earliest(next, at)
		}
	}
	return false, next, nil
}

func callsToCome(ctx context.Context, tx *sql.Tx, now int64) ([]coming, error) {
	rows, err := tx.QueryContext(ctx, toTrigger, maxUnknown, StartingBefore.Milliseconds(), now)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []coming
	for rows.Next() {
		var c coming
		var start int64
		if err := rows.Scan(&c.id, &start, &c.remind, &c.starting); err != nil {
			return nil, err
		}
		c.start = instant(start)
		out = append(out, c)
	}
	return out, rows.Err()
}

// trigger hands an email over and sets the mark that it was, which the release
// before goes by too.
func (s *Store) trigger(ctx context.Context, tx *sql.Tx, now int64, id, kind, mark string) error {
	b, err := s.one(ctx, tx, now, "WHERE id = ?", id)
	if err != nil {
		return err
	}
	if err := exec(ctx, tx, "UPDATE bookings SET "+mark+" = 1 WHERE id = ?", id); err != nil {
		return err
	}
	return s.hand(ctx, tx, now, kind, b)
}

// Earliest returns the earlier of two moments, the zero time being none.
func Earliest(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}
