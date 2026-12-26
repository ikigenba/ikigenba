package store

import (
	"context"
	"database/sql"
	"encoding/base32"
	"errors"
	"io"
	"strings"
)

const selectBooking = "SELECT id, link, start, state, hold_ends, name, email, phone, note, zone, event FROM bookings "

// scanBooking reads one row of selectBooking, its state judged at now.
func scanBooking(row interface{ Scan(...any) error }, now int64) (Booking, error) {
	var b Booking
	var start, ends int64
	if err := row.Scan(&b.ID, &b.Link, &start, &b.State, &ends, &b.Name, &b.Email, &b.Phone, &b.Note, &b.Zone, &b.Event); err != nil {
		return Booking{}, err
	}
	b.Start, b.HoldEnds = instant(start), instant(ends)
	if b.State == Held && ends <= now {
		b.State = Expired
	}
	return b, nil
}

func one(ctx context.Context, tx *sql.Tx, now int64, where string, args ...any) (Booking, error) {
	b, err := scanBooking(tx.QueryRowContext(ctx, selectBooking+where, args...), now)
	if errors.Is(err, sql.ErrNoRows) {
		return Booking{}, ErrNotFound
	}
	return b, err
}

func many(ctx context.Context, tx *sql.Tx, now int64, where string, args ...any) ([]Booking, error) {
	rows, err := tx.QueryContext(ctx, selectBooking+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Booking{}
	for rows.Next() {
		b, err := scanBooking(rows, now)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// stands reports whether a booking is a hold that stands or a call to come.
func stands(b Booking, now int64) bool {
	return b.State == Held || b.State == Scheduled && b.Start.UnixMilli() > now
}

// occupant picks the booking that occupies an hour from those of its bookings
// that may, oldest first: the held or scheduled one, or else the latest.
func occupant(bookings []Booking) *Booking {
	var last *Booking
	for i := range bookings {
		b := &bookings[i]
		if b.State == Held || b.State == Scheduled {
			return b
		}
		if b.Event {
			last = b
		}
	}
	return last
}

func key(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// mint draws a booking's id and link. The lock is not left to the write
// transaction: a cancelled context can end one while its function still runs.
func (s *Store) mint() (id, link string, err error) {
	s.rand.Lock()
	defer s.rand.Unlock()
	var b [32]byte
	if _, err := io.ReadFull(s.cfg.Rand, b[:]); err != nil {
		return "", "", err
	}
	id = base32.HexEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:16])
	link = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[16:])
	return strings.ToLower(id), strings.ToLower(link), nil
}

// Hold holds an hour for a visitor, in place of the hold r.Fix names, or says
// why not.
func (s *Store) Hold(ctx context.Context, r Request) (Booking, error) {
	var held Booking
	already := false
	err := s.write(ctx, func(tx *sql.Tx, now int64) error {
		full, err := s.emailsFull(ctx, tx, now)
		if err != nil {
			return err
		}
		if full {
			return ErrLimit
		}
		fix, err := one(ctx, tx, now, "WHERE link = ?", r.Fix)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if fix.State != Held {
			fix = Booking{}
		}
		theirs, err := one(ctx, tx, now, "WHERE email_key = ? AND live = 1", key(r.Email))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if theirs.ID != fix.ID && stands(theirs, now) {
			already = true
			return s.emailStranger(ctx, tx, now, MailAlready, theirs.ID)
		}
		if err := s.available(ctx, tx, now, r.Start.UnixMilli(), fix.ID); err != nil {
			return err
		}
		if err := putAway(ctx, tx, now, fix.ID); err != nil {
			return err
		}
		id, link, err := s.mint()
		if err != nil {
			return err
		}
		if err := exec(ctx, tx, `INSERT INTO bookings (id, link, start, state, live, hold_ends, event, reminded, name, email, email_key, phone, note, zone)
			VALUES (?, ?, ?, ?, 1, ?, 0, 0, ?, ?, ?, ?, ?, ?)`,
			id, link, r.Start.UnixMilli(), Held, now+HoldFor.Milliseconds(), r.Name, r.Email, key(r.Email), r.Phone, r.Note, r.Zone); err != nil {
			return err
		}
		if err := s.emailStranger(ctx, tx, now, MailConfirm, id); err != nil {
			return err
		}
		held, err = one(ctx, tx, now, "WHERE id = ?", id)
		return err
	})
	if err != nil {
		return Booking{}, err
	}
	if already {
		return Booking{}, ErrAlready
	}
	return held, nil
}

// available says whether an hour can be held, leaving out the hold replaced.
func (s *Store) available(ctx context.Context, tx *sql.Tx, now, start int64, fix string) error {
	holds, err := count(ctx, tx, "SELECT count(*) FROM bookings WHERE live = 1 AND state = 'held' AND hold_ends > ? AND id <> ?", now, fix)
	if err != nil {
		return err
	}
	if holds >= s.cfg.MaxHolds {
		return ErrLimit
	}
	opened, err := count(ctx, tx, "SELECT count(*) FROM times WHERE start = ?", start)
	if err != nil {
		return err
	}
	if opened == 0 || start <= now+Notice.Milliseconds() {
		return ErrTaken
	}
	there, err := many(ctx, tx, now, "WHERE start = ? AND (state IN ('held', 'scheduled') OR event = 1) ORDER BY hold_ends, id", start)
	if err != nil {
		return err
	}
	if b := occupant(there); b != nil && b.ID != fix {
		return ErrTaken
	}
	return nil
}

// putAway ends the liveness of the holds that have ended and the calls that
// have started, and cancels the hold being replaced.
func putAway(ctx context.Context, tx *sql.Tx, now int64, fix string) error {
	if err := exec(ctx, tx, "UPDATE bookings SET state = 'expired', live = 0 WHERE live = 1 AND state = 'held' AND hold_ends <= ?", now); err != nil {
		return err
	}
	if err := exec(ctx, tx, "UPDATE bookings SET live = 0 WHERE live = 1 AND state = 'scheduled' AND start <= ?", now); err != nil {
		return err
	}
	return cancel(ctx, tx, fix)
}

func cancel(ctx context.Context, tx *sql.Tx, id string) error {
	return exec(ctx, tx, "UPDATE bookings SET state = 'cancelled', live = 0 WHERE id = ?", id)
}

// ByLink returns the booking with that link.
func (s *Store) ByLink(ctx context.Context, link string) (Booking, error) {
	return s.find(ctx, "WHERE link = ?", link)
}

// ByID returns the booking with that id.
func (s *Store) ByID(ctx context.Context, id string) (Booking, error) {
	return s.find(ctx, "WHERE id = ?", id)
}

func (s *Store) find(ctx context.Context, where, arg string) (Booking, error) {
	var b Booking
	err := s.read(ctx, func(tx *sql.Tx, now int64) (err error) {
		b, err = one(ctx, tx, now, where, arg)
		return err
	})
	if err != nil {
		return Booking{}, err
	}
	return b, nil
}

// change gives fn the booking with that id and returns it as fn leaves it.
func (s *Store) change(ctx context.Context, id string, fn func(tx *sql.Tx, now int64, b *Booking) error) (Booking, error) {
	var b Booking
	err := s.write(ctx, func(tx *sql.Tx, now int64) (err error) {
		if b, err = one(ctx, tx, now, "WHERE id = ?", id); err != nil {
			return err
		}
		return fn(tx, now, &b)
	})
	if err != nil {
		return Booking{}, err
	}
	return b, nil
}

// Mark records that Google may hold an event for a booking still held.
func (s *Store) Mark(ctx context.Context, id string) (Booking, error) {
	return s.change(ctx, id, func(tx *sql.Tx, _ int64, b *Booking) error {
		if b.State != Held {
			return nil
		}
		b.Event = true
		return exec(ctx, tx, "UPDATE bookings SET event = 1 WHERE id = ?", id)
	})
}

// Unmark records that Google holds no event for a booking.
func (s *Store) Unmark(ctx context.Context, id string) error {
	return s.write(ctx, func(tx *sql.Tx, _ int64) error {
		return exec(ctx, tx, "UPDATE bookings SET event = 0 WHERE id = ?", id)
	})
}

// Schedule turns a booking still held into a call and tells the owner.
func (s *Store) Schedule(ctx context.Context, id string) (Booking, error) {
	return s.change(ctx, id, func(tx *sql.Tx, now int64, b *Booking) error {
		if b.State != Held {
			return nil
		}
		b.State = Scheduled
		if err := exec(ctx, tx, "UPDATE bookings SET state = 'scheduled' WHERE id = ?", id); err != nil {
			return err
		}
		return queue(ctx, tx, now, MailOwnerScheduled, id)
	})
}

// Cancel cancels a hold or a call to come; the owner cancels calls only. One
// that cannot be cancelled is returned as it is with ErrNotCancellable.
func (s *Store) Cancel(ctx context.Context, id string, byOwner bool) (Booking, error) {
	refused := false
	b, err := s.change(ctx, id, func(tx *sql.Tx, now int64, b *Booking) error {
		if !stands(*b, now) || byOwner && b.State == Held {
			refused = true
			return nil
		}
		called := b.State == Scheduled
		b.State = Cancelled
		if err := cancel(ctx, tx, id); err != nil {
			return err
		}
		if !called {
			return nil
		}
		if err := queue(ctx, tx, now, MailOwnerCancelled, id); err != nil {
			return err
		}
		if !byOwner {
			return nil
		}
		return queue(ctx, tx, now, MailCancelled, id)
	})
	if err == nil && refused {
		err = ErrNotCancellable
	}
	return b, err
}

// Marked returns the bookings to come that Google may hold an event for.
func (s *Store) Marked(ctx context.Context) ([]Booking, error) {
	var out []Booking
	err := s.read(ctx, func(tx *sql.Tx, now int64) (err error) {
		out, err = many(ctx, tx, now, "WHERE event = 1 AND start > ? ORDER BY start, hold_ends, id", now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Remind queues the one reminder of a call to come, and says whether it did.
func (s *Store) Remind(ctx context.Context, id string) (bool, error) {
	var reminded bool
	err := s.write(ctx, func(tx *sql.Tx, now int64) error {
		res, err := tx.ExecContext(ctx, "UPDATE bookings SET reminded = 1 WHERE id = ? AND state = 'scheduled' AND start > ? AND reminded = 0", id, now)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		reminded = true
		return queue(ctx, tx, now, MailReminder, id)
	})
	return reminded && err == nil, err
}
