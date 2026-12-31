package store

import (
	"context"
	"database/sql"
	"errors"
)

// The kinds of count behind the limits.
const (
	countedRequest = "request"
	countedEmail   = "email"
)

// Admit counts a request from a client address, unless a limit is reached.
func (s *Store) Admit(ctx context.Context, address string) error {
	refused := false
	err := s.write(ctx, func(tx *sql.Tx, now int64) error {
		if err := forget(ctx, tx, now); err != nil {
			return err
		}
		requests, err := counted(ctx, tx, countedRequest, address, now-RequestWindow.Milliseconds())
		if err != nil {
			return err
		}
		full, err := s.emailsFull(ctx, tx, now)
		if err != nil {
			return err
		}
		if full || requests >= s.cfg.RequestsPerHour {
			refused = true
			return nil
		}
		return record(ctx, tx, now, countedRequest, address)
	})
	if err == nil && refused {
		return ErrLimit
	}
	return err
}

// Forget removes the counts older than their window, and with them the client
// addresses they were kept for.
func (s *Store) Forget(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx, now int64) error { return forget(ctx, tx, now) })
}

func forget(ctx context.Context, tx *sql.Tx, now int64) error {
	return exec(ctx, tx, "DELETE FROM counted WHERE kind = ? AND at <= ? OR kind = ? AND at <= ?",
		countedRequest, now-RequestWindow.Milliseconds(), countedEmail, now-EmailWindow.Milliseconds())
}

func counted(ctx context.Context, tx *sql.Tx, kind, address string, after int64) (int, error) {
	return count(ctx, tx, "SELECT count(*) FROM counted WHERE kind = ? AND address = ? AND at > ?", kind, address, after)
}

func record(ctx context.Context, tx *sql.Tx, now int64, kind, address string) error {
	return exec(ctx, tx, "INSERT INTO counted (kind, address, at) VALUES (?, ?, ?)", kind, address, now)
}

func (s *Store) emailsFull(ctx context.Context, tx *sql.Tx, now int64) (bool, error) {
	n, err := counted(ctx, tx, countedEmail, "", now-EmailWindow.Milliseconds())
	return n >= s.cfg.EmailsPerDay, err
}

// emailStranger queues an email a stranger caused and counts it.
func (s *Store) emailStranger(ctx context.Context, tx *sql.Tx, now int64, kind, booking string) error {
	if err := queue(ctx, tx, now, kind, booking); err != nil {
		return err
	}
	return record(ctx, tx, now, countedEmail, "")
}

func queue(ctx context.Context, tx *sql.Tx, now int64, kind, booking string) error {
	return exec(ctx, tx, "INSERT INTO mails (kind, booking, attempts, due) VALUES (?, ?, 0, ?)", kind, booking, now)
}

// firstDelay is how long an email waits, in milliseconds, after it first failed.
const firstDelay = 120000

// queueFailed queues an email that was tried once already.
func queueFailed(ctx context.Context, tx *sql.Tx, now int64, kind, booking string) error {
	return exec(ctx, tx, "INSERT INTO mails (kind, booking, attempts, due) VALUES (?, ?, 1, ?)", kind, booking, now+firstDelay)
}

// NextMail returns the email that has been due longest, if any is due.
func (s *Store) NextMail(ctx context.Context) (Mail, bool, error) {
	var m Mail
	err := s.read(ctx, func(tx *sql.Tx, now int64) error {
		err := tx.QueryRowContext(ctx, "SELECT id, kind, booking, attempts FROM mails WHERE due <= ? ORDER BY due, id LIMIT 1", now).
			Scan(&m.ID, &m.Kind, &m.Booking, &m.Attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return Mail{}, false, nil
	}
	if err != nil {
		return Mail{}, false, err
	}
	return m, true, nil
}

// thisMail finds a queued email by its id, its kind and its booking, because the
// id of one removed while it was being sent may be another's by now.
const thisMail = "WHERE id = ? AND kind = ? AND booking = ?"

// MailDone removes an email that was sent or is no longer wanted. One that was
// sent and carries the call's time and link ends the booking's mark that it was
// not sent. The scheduled email sent again takes the place of a first one or one
// with a new time still queued, and a reminder that of those Gmail refused.
func (s *Store) MailDone(ctx context.Context, m Mail, sent bool) error {
	return s.write(ctx, func(tx *sql.Tx, _ int64) error {
		removed, err := changed(ctx, tx, "DELETE FROM mails "+thisMail, m.ID, m.Kind, m.Booking)
		if err != nil {
			return err
		}
		if !removed || !sent {
			return nil
		}
		switch m.Kind {
		case MailScheduled, MailMoved:
		case MailAlready, MailReminder:
			if err := exec(ctx, tx, "DELETE FROM mails WHERE kind IN (?, ?) AND booking = ? AND (refused = 1 OR ?)",
				MailScheduled, MailMoved, m.Booking, m.Kind == MailAlready); err != nil {
				return err
			}
		default:
			return nil
		}
		return exec(ctx, tx, "UPDATE bookings SET not_sent = 0 WHERE id = ?", m.Booking)
	})
}

// MailFailed puts an email off: 2 minutes, doubled for each attempt before
// this one, and never more than an hour. One Gmail refused is marked so, and,
// when it is the scheduled email or one with a new time, its booking as not sent.
func (s *Store) MailFailed(ctx context.Context, m Mail, refused bool) error {
	return s.write(ctx, func(tx *sql.Tx, now int64) error {
		waits, err := changed(ctx, tx, "UPDATE mails SET attempts = attempts + 1, refused = max(refused, ?), due = ? + CASE WHEN attempts < 5 THEN ? << attempts ELSE 3600000 END "+thisMail, refused, now, firstDelay, m.ID, m.Kind, m.Booking)
		if err != nil {
			return err
		}
		if !waits || !refused || m.Kind != MailScheduled && m.Kind != MailMoved {
			return nil
		}
		// The email is marked before its booking: a trigger marks the scheduled
		// email of a booking marked while none of its emails is, which is how an
		// earlier release leaves one, and here that email may only have failed.
		return exec(ctx, tx, "UPDATE bookings SET not_sent = 1 WHERE id = ?", m.Booking)
	})
}
