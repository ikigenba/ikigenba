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

// MailDone removes an email that was sent or is no longer wanted. One that was
// sent and carries the call's link ends the booking's mark that it was not
// sent. The scheduled email sent again takes the place of a first one still
// queued, and a reminder that of one Gmail refused.
func (s *Store) MailDone(ctx context.Context, id int64, sent bool) error {
	return s.write(ctx, func(tx *sql.Tx, _ int64) error {
		kind, booking, err := mailOf(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := exec(ctx, tx, "DELETE FROM mails WHERE id = ?", id); err != nil {
			return err
		}
		if !sent || kind != MailScheduled && kind != MailAlready && kind != MailReminder {
			return nil
		}
		if kind != MailScheduled {
			if err := exec(ctx, tx, "DELETE FROM mails WHERE kind = ? AND booking = (SELECT id FROM bookings WHERE id = ? AND (not_sent = 1 OR ?))", MailScheduled, booking, kind == MailAlready); err != nil {
				return err
			}
		}
		return exec(ctx, tx, "UPDATE bookings SET not_sent = 0 WHERE id = ?", booking)
	})
}

// MailFailed puts an email off: 2 minutes, doubled for each attempt before
// this one, and never more than an hour. A scheduled email that Gmail refused
// marks its booking as not sent.
func (s *Store) MailFailed(ctx context.Context, id int64, refused bool) error {
	return s.write(ctx, func(tx *sql.Tx, now int64) error {
		if err := exec(ctx, tx, "UPDATE mails SET attempts = attempts + 1, due = ? + CASE WHEN attempts < 5 THEN 120000 << attempts ELSE 3600000 END WHERE id = ?", now, id); err != nil {
			return err
		}
		if !refused {
			return nil
		}
		return exec(ctx, tx, "UPDATE bookings SET not_sent = 1 WHERE id = (SELECT booking FROM mails WHERE id = ? AND kind = ?)", id, MailScheduled)
	})
}

// mailOf returns the kind and the booking of a queued email, both empty when
// there is none.
func mailOf(ctx context.Context, tx *sql.Tx, id int64) (kind, booking string, err error) {
	err = tx.QueryRowContext(ctx, "SELECT kind, booking FROM mails WHERE id = ?", id).Scan(&kind, &booking)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return kind, booking, err
}
