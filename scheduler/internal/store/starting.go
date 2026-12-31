package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// startingDue picks the first call whose starting email is due. When it was
// confirmed counts only against the start it was confirmed for. The condition of
// the index bookings_hour is repeated, so that the index serves it.
const startingDue = `WHERE state IN ('held', 'scheduled') AND state = 'scheduled' AND start > ? AND start <= ?
	AND starting_sent = 0 AND starting_unknown < ? AND (confirmed IS NULL OR followed = 1 OR confirmed <= start - ?)
	ORDER BY start LIMIT 1`

// TakeStarting returns the first call that starts after a time and whose
// starting email is due, if there is one, and counts an attempt at that email.
// Until StartingDone the attempt is one that may have sent it.
func (s *Store) TakeStarting(ctx context.Context, after time.Time) (Starting, bool, error) {
	var taken Starting
	err := s.write(ctx, func(tx *sql.Tx, now int64) (err error) {
		before := StartingBefore.Milliseconds()
		taken.Booking, err = s.one(ctx, tx, now, startingDue, max(now, after.UnixMilli()), now+before, MaxUnknown, before)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "UPDATE bookings SET starting_attempts = starting_attempts + 1, starting_unknown = starting_unknown + 1 WHERE id = ? RETURNING starting_attempts", taken.Booking.ID).
			Scan(&taken.Attempts)
	})
	if errors.Is(err, ErrNotFound) {
		return Starting{}, false, nil
	}
	if err != nil {
		return Starting{}, false, err
	}
	return taken, true, nil
}

// StartingDone records what became of an attempt at a call's starting email,
// unless the call was given another start meanwhile. One that sent nothing no
// longer counts as one that may have. Once it was sent, the visitor has the time
// and the link and was reminded, so the scheduled email, one with a new time and
// the reminder are not needed any more.
func (s *Store) StartingDone(ctx context.Context, d Starting, sent bool) error {
	const thisStart = "WHERE id = ? AND start = ?"
	id, start := d.Booking.ID, d.Booking.Start.UnixMilli()
	return s.write(ctx, func(tx *sql.Tx, _ int64) error {
		if !sent {
			return exec(ctx, tx, "UPDATE bookings SET starting_unknown = starting_unknown - 1 "+thisStart+" AND starting_unknown > 0", id, start)
		}
		found, err := changed(ctx, tx, "UPDATE bookings SET starting_sent = 1, reminded = 1, not_sent = 0 "+thisStart, id, start)
		if err != nil || !found {
			return err
		}
		return exec(ctx, tx, "DELETE FROM mails WHERE booking = ? AND kind IN (?, ?, ?)", id, MailScheduled, MailMoved, MailReminder)
	})
}
