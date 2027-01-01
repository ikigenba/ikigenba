package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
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

// emailStranger hands over an email a stranger caused and counts it.
func (s *Store) emailStranger(ctx context.Context, tx *sql.Tx, now int64, kind string, b Booking) error {
	if err := s.hand(ctx, tx, now, kind, b); err != nil {
		return err
	}
	return record(ctx, tx, now, countedEmail, "")
}

// kinds are the kinds of email this release has.
var kinds = []any{MailConfirm, MailAlready, MailScheduled, MailMoved, MailReminder, MailStarting, MailCancelled, MailOwnerScheduled, MailOwnerCancelled}

// maxUnknown is how many tries of an email may each have sent it; after them it
// is given up.
const maxUnknown = 2

// Delay is how long after the last of so many tries the next one comes: 2
// minutes, doubled for each try before the last, and never more than an hour.
func Delay(tries int) time.Duration {
	switch {
	case tries < 1:
		return 0
	case tries > 5:
		return time.Hour
	}
	return 2 * time.Minute << (tries - 1)
}

// hand hands an email over to the sender, its message written now.
func (s *Store) hand(ctx context.Context, tx *sql.Tx, now int64, kind string, b Booking) error {
	return s.insert(ctx, tx, now, kind, b, 0, 0)
}

// handTried hands over an email that was tried once, with the result r.
func (s *Store) handTried(ctx context.Context, tx *sql.Tx, now int64, kind string, b Booking, r Result) error {
	unknown := 0
	if r == Unknown {
		unknown = 1
	}
	return s.insert(ctx, tx, now, kind, b, 1, unknown)
}

func (s *Store) insert(ctx context.Context, tx *sql.Tx, now int64, kind string, b Booking, attempts, unknown int) error {
	message, err := s.cfg.Write(kind, b, instant(now))
	if err != nil {
		return err
	}
	return exec(ctx, tx, "INSERT INTO mails (kind, booking, attempts, due, message, handed, unknown) VALUES (?, ?, ?, ?, ?, ?, ?)",
		kind, b.ID, attempts, now+Delay(attempts).Milliseconds(), message, now, unknown)
}

// TakeMail returns the waiting email due longest, leaving out those in trying,
// and counts a try of it, or returns when the next one is due, the zero time for
// none. Until MailDone the try is one that may have sent it, so that a crash
// leaves it as that.
func (s *Store) TakeMail(ctx context.Context, trying []int64) (m Mail, next time.Time, ok bool, err error) {
	// An empty list, never null, which would match nothing.
	ids, err := json.Marshal(append([]int64{}, trying...))
	if err != nil {
		return Mail{}, time.Time{}, false, err
	}
	const others = "id NOT IN (SELECT value FROM json_each(?))"
	err = s.write(ctx, func(tx *sql.Tx, now int64) error {
		if err := exec(ctx, tx, "DELETE FROM mails WHERE kind NOT IN (?, ?, ?, ?, ?, ?, ?, ?, ?)", kinds...); err != nil {
			return err
		}
		if err := s.adopt(ctx, tx, now); err != nil {
			return err
		}
		if _, err := giveUp(ctx, tx, others, string(ids)); err != nil {
			return err
		}
		var due int64
		err := tx.QueryRowContext(ctx, "SELECT id, kind, booking, attempts, message, due FROM mails WHERE "+others+" ORDER BY due, id LIMIT 1", string(ids)).
			Scan(&m.ID, &m.Kind, &m.Booking, &m.Attempts, &m.Message, &due)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if due > now {
			next = instant(due)
			return nil
		}
		m.Attempts++
		ok = true
		return exec(ctx, tx, "UPDATE mails SET attempts = ?, unknown = unknown + 1, due = ? WHERE id = ?", m.Attempts, now+Delay(m.Attempts).Milliseconds(), m.ID)
	})
	if err != nil || !ok {
		return Mail{}, next, false, err
	}
	return m, time.Time{}, true, nil
}

// adopt hands over the emails that an earlier release left waiting, which have no
// message, whatever that release put them off to. All are at once, so that none
// tells of what became of its booking while it waited for its turn.
func (s *Store) adopt(ctx context.Context, tx *sql.Tx, now int64) error {
	for {
		var m Mail
		err := tx.QueryRowContext(ctx, "SELECT id, kind, booking FROM mails WHERE message IS NULL ORDER BY id LIMIT 1").Scan(&m.ID, &m.Kind, &m.Booking)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		b, err := s.one(ctx, tx, now, "WHERE id = ?", m.Booking)
		if err != nil {
			return err
		}
		message, err := s.cfg.Write(m.Kind, b, instant(now))
		if err != nil {
			return err
		}
		if err := exec(ctx, tx, "UPDATE mails SET message = ?, handed = ?, due = ?, attempts = 0, unknown = 0 WHERE id = ?", message, now, now, m.ID); err != nil {
			return err
		}
	}
}

// MailDone records what became of a try and says whether the email is given up.
// One that was sent is not sent again, and may end its booking's mark.
func (s *Store) MailDone(ctx context.Context, m Mail, r Result) (gaveUp bool, err error) {
	err = s.write(ctx, func(tx *sql.Tx, now int64) error {
		if r == Sent {
			if err := s.unmark(ctx, tx, now, m); err != nil {
				return err
			}
			return exec(ctx, tx, "DELETE FROM mails WHERE id = ?", m.ID)
		}
		// The email is marked refused before its booking is marked, as the release
		// before does: by a trigger of its own a booking marked while no email of
		// its is refused has its scheduled email marked.
		if err := exec(ctx, tx, "UPDATE mails SET unknown = unknown - ?, refused = max(refused, ?), due = ? WHERE id = ?",
			r != Unknown, r == Refused, now+Delay(m.Attempts).Milliseconds(), m.ID); err != nil {
			return err
		}
		if r == Refused && (m.Kind == MailScheduled || m.Kind == MailMoved) {
			if err := exec(ctx, tx, "UPDATE bookings SET not_sent = 1 WHERE id = ?", m.Booking); err != nil {
				return err
			}
		}
		gaveUp, err = giveUp(ctx, tx, "id = ?", m.ID)
		return err
	})
	return gaveUp && err == nil, err
}

// unmark ends the mark that a booking's visitor was not sent its time and link, if
// the email m, just sent, told them: if it is what one of its kind, written when it
// was handed over, would say of the booking as it is now. One from before a move is
// not, unless the call is back at the start it tells. When that cannot be written
// the mark stays, as the email must be noted as sent all the same.
func (s *Store) unmark(ctx context.Context, tx *sql.Tx, now int64, m Mail) error {
	switch m.Kind {
	case MailScheduled, MailAlready, MailMoved, MailReminder, MailStarting:
	default:
		return nil
	}
	b, err := s.one(ctx, tx, now, "WHERE id = ?", m.Booking)
	if err != nil {
		return err
	}
	var handed int64 // 0 when this was noted before and the email is gone
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(handed), 0) FROM mails WHERE id = ?", m.ID).Scan(&handed); err != nil {
		return err
	}
	if message, err := s.cfg.Write(m.Kind, b, instant(handed)); err == nil {
		return exec(ctx, tx, "UPDATE bookings SET not_sent = 0 WHERE id = ? AND EXISTS (SELECT 1 FROM mails WHERE id = ? AND message = ?)", b.ID, m.ID, message)
	}
	return nil
}

// giveUp removes those of the emails where picks that are not to be tried again,
// and says whether there were any: one that two tries may have sent, and one
// whose next try would come too long after it was handed over, which an untried
// one, due as it is handed over, never is.
func giveUp(ctx context.Context, tx *sql.Tx, where string, arg any) (bool, error) {
	where = " WHERE (unknown >= ? OR due > handed + ?) AND " + where
	args := []any{maxUnknown, SendFor.Milliseconds(), arg}
	// Marked first for the trigger MailDone tells of.
	if err := exec(ctx, tx, "UPDATE mails SET refused = 1"+where, args...); err != nil {
		return false, err
	}
	if err := exec(ctx, tx, "UPDATE bookings SET not_sent = 1 WHERE id IN (SELECT booking FROM mails"+where+" AND kind IN ('scheduled', 'moved'))", args...); err != nil {
		return false, err
	}
	return changed(ctx, tx, "DELETE FROM mails"+where, args...)
}
