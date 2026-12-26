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

// MailDone removes an email that was sent or is no longer wanted.
func (s *Store) MailDone(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx, _ int64) error {
		return exec(ctx, tx, "DELETE FROM mails WHERE id = ?", id)
	})
}

// MailFailed puts an email off: 2 minutes, doubled for each attempt before
// this one, and never more than an hour.
func (s *Store) MailFailed(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx, now int64) error {
		return exec(ctx, tx, "UPDATE mails SET attempts = attempts + 1, due = ? + CASE WHEN attempts < 5 THEN 120000 << attempts ELSE 3600000 END WHERE id = ?", now, id)
	})
}

// Learn records the user id of an account's address.
func (s *Store) Learn(ctx context.Context, email, userID string) error {
	return s.write(ctx, func(tx *sql.Tx, _ int64) error {
		return exec(ctx, tx, "INSERT INTO accounts (email, user_id) VALUES (?, ?) ON CONFLICT (email) DO UPDATE SET user_id = excluded.user_id", key(email), userID)
	})
}

// UserID returns the user id recorded for an address, empty when none is.
func (s *Store) UserID(ctx context.Context, email string) (string, error) {
	var id string
	err := s.read(ctx, func(tx *sql.Tx, _ int64) error {
		err := tx.QueryRowContext(ctx, "SELECT user_id FROM accounts WHERE email = ?", key(email)).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return "", err
	}
	return id, nil
}
