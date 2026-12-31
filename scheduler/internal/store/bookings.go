package store

import (
	"context"
	"database/sql"
	"encoding/base32"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
)

const selectBooking = "SELECT id, link, coalesce(fix, ''), start, state, hold_ends, name, email, phone, note, zone, event, taken, not_sent, moved, moved_at, coalesce(meet_url, ''), coalesce(tracking, '') FROM bookings "

// byFix finds a booking by the secret that corrects it. One stored without it
// has NULL there, which equals nothing.
const byFix = "WHERE fix = ?"

// latestLast orders the bookings of one hour as they were made, as far as their
// rows tell. Holds cut short by the start of their hour end together; the one
// replaced is then the one cancelled that was no call and whose time was not
// taken. When the later one was given up as well, nothing tells them apart and
// the id decides, which says nothing of their age.
const latestLast = "hold_ends, state, was_scheduled, taken, id"

// scanBooking reads one row of selectBooking, its state judged at now. It is the
// one place that judges whether a hold has ended.
func (s *Store) scanBooking(row interface{ Scan(...any) error }, now int64) (Booking, error) {
	var b Booking
	var start, ends int64
	var moved, movedAt sql.NullInt64
	if err := row.Scan(&b.ID, &b.Link, &b.Fix, &start, &b.State, &ends, &b.Name, &b.Email, &b.Phone, &b.Note, &b.Zone, &b.Event, &b.Taken, &b.NotSent, &moved, &movedAt, &b.MeetURL, &b.Tracking); err != nil {
		return Booking{}, err
	}
	b.Start, b.HoldEnds = instant(start), instant(ends)
	if b.State == Held && ends <= now && (start <= now || !s.confirming.outlasts(b.ID, ends)) {
		b.State = Expired
	}
	b.NotSent = b.State == Scheduled && b.NotSent
	if moved.Valid {
		b.Moved = instant(moved.Int64)
		if movedAt.Valid {
			b.MovedAt = instant(movedAt.Int64)
		}
	}
	return b, nil
}

func (s *Store) one(ctx context.Context, tx *sql.Tx, now int64, where string, args ...any) (Booking, error) {
	b, err := s.scanBooking(tx.QueryRowContext(ctx, selectBooking+where, args...), now)
	if errors.Is(err, sql.ErrNoRows) {
		return Booking{}, ErrNotFound
	}
	return b, err
}

func (s *Store) many(ctx context.Context, tx *sql.Tx, now int64, where string, args ...any) ([]Booking, error) {
	rows, err := tx.QueryContext(ctx, selectBooking+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Booking{}
	for rows.Next() {
		b, err := s.scanBooking(rows, now)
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

// SameAddress reports whether two email addresses count as one person's.
func SameAddress(a, b string) bool { return key(a) == key(b) }

func key(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// mint draws a booking's id, link and fix. The lock is not left to the write
// transaction: a cancelled context can end one while its function still runs.
func (s *Store) mint() (id, link, fix string, err error) {
	s.rand.Lock()
	defer s.rand.Unlock()
	var b [48]byte
	if _, err := io.ReadFull(s.cfg.Rand, b[:]); err != nil {
		return "", "", "", err
	}
	id = base32.HexEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:16])
	secret := base32.StdEncoding.WithPadding(base32.NoPadding)
	link, fix = secret.EncodeToString(b[16:32]), secret.EncodeToString(b[32:])
	return strings.ToLower(id), strings.ToLower(link), strings.ToLower(fix), nil
}

// IsSecret reports whether text is spelled as mint spells a link or a fix.
func IsSecret(text string) bool {
	if len(text) != 26 {
		return false
	}
	for i := range len(text) {
		if c := text[i]; (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

// trackingCode returns text as a tracking code is kept, or nothing when it is
// none. The length is judged first: lowering a letter outside ASCII can make a
// text that is no code look like one.
func trackingCode(text string) string {
	if len(text) != 26 {
		return ""
	}
	if code := strings.ToLower(text); IsSecret(code) {
		return code
	}
	return ""
}

// Hold holds an hour for a visitor, in place of the hold r.Fix names, or says
// why not.
func (s *Store) Hold(ctx context.Context, r Request) (Booking, error) {
	var held Booking
	var refusal error
	err := s.write(ctx, func(tx *sql.Tx, now int64) error {
		full, err := s.emailsFull(ctx, tx, now)
		if err != nil {
			return err
		}
		if full {
			return ErrLimit
		}
		fix, err := s.one(ctx, tx, now, byFix, r.Fix)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if fix.State != Held {
			fix = Booking{}
		}
		theirs, err := s.one(ctx, tx, now, "WHERE email_key = ? AND live = 1", key(r.Email))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if theirs.ID != fix.ID && stands(theirs, now) {
			kind := MailAlready
			refusal = ErrAlready
			if theirs.State == Held {
				kind, refusal = MailConfirm, ErrHeld
			}
			return s.emailStranger(ctx, tx, now, kind, theirs.ID)
		}
		if err := s.available(ctx, tx, now, r.Start.UnixMilli(), fix); err != nil {
			return err
		}
		if err := s.putAway(ctx, tx, now, fix.ID); err != nil {
			return err
		}
		id, link, secret, err := s.mint()
		if err != nil {
			return err
		}
		tracking := fix.Tracking
		if tracking == "" {
			tracking = trackingCode(r.Tracking)
		}
		if err := exec(ctx, tx, `INSERT INTO bookings (id, link, fix, start, state, live, hold_ends, event, reminded, name, email, email_key, phone, note, zone, tracking, corrects)
			VALUES (?, ?, ?, ?, ?, 1, ?, 0, 0, ?, ?, ?, ?, ?, ?, nullif(?, ''), nullif(?, ''))`,
			id, link, secret, r.Start.UnixMilli(), Held, min(now+HoldFor.Milliseconds(), r.Start.UnixMilli()), r.Name, r.Email, key(r.Email), r.Phone, r.Note, r.Zone, tracking, fix.ID); err != nil {
			return err
		}
		if err := s.emailStranger(ctx, tx, now, MailConfirm, id); err != nil {
			return err
		}
		held, err = s.one(ctx, tx, now, "WHERE id = ?", id)
		return err
	})
	if err != nil {
		return Booking{}, err
	}
	return held, refusal
}

// replaced picks the bookings that a hold took the place of by one correction
// after another, and that Google may still hold an event for.
const replaced = `WITH RECURSIVE earlier (id) AS (
		SELECT corrects FROM bookings WHERE id = ?
		UNION SELECT bookings.corrects FROM bookings JOIN earlier ON bookings.id = earlier.id)
	SELECT bookings.id FROM bookings JOIN earlier ON bookings.id = earlier.id WHERE bookings.event = 1`

// Replaced returns the bookings that a hold took the place of by one correction
// after another, and that Google may still hold an event for.
func (s *Store) Replaced(ctx context.Context, id string) ([]string, error) {
	var out []string
	err := s.read(ctx, func(tx *sql.Tx, _ int64) error {
		rows, err := tx.QueryContext(ctx, replaced, id)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var one string
			if err := rows.Scan(&one); err != nil {
				return err
			}
			out = append(out, one)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// available says whether an hour can be held, leaving out the hold replaced,
// whose own hour is not too soon however near it is, and those it replaced.
func (s *Store) available(ctx context.Context, tx *sql.Tx, now, start int64, fix Booking) error {
	holds, err := s.many(ctx, tx, now, "WHERE live = 1 AND state = 'held' AND id <> ?", fix.ID)
	if err != nil {
		return err
	}
	holds = slices.DeleteFunc(holds, func(b Booking) bool { return b.State != Held })
	if len(holds) >= s.cfg.MaxHolds {
		return ErrLimit
	}
	opened, err := count(ctx, tx, "SELECT count(*) FROM times WHERE start = ?", start)
	if err != nil {
		return err
	}
	kept := fix.State == Held && fix.Start.UnixMilli() == start
	if opened == 0 || !kept && !s.cfg.Notice.Met(instant(start), instant(now)) {
		return ErrTaken
	}
	there, err := s.many(ctx, tx, now, "WHERE start = ? AND (state IN ('held', 'scheduled') OR event = 1) AND id NOT IN ("+replaced+") ORDER BY "+latestLast, start, fix.ID)
	if err != nil {
		return err
	}
	if b := occupant(there); b != nil && b.ID != fix.ID {
		return ErrTaken
	}
	return nil
}

// putAway ends the liveness of the holds that have ended and the calls that
// have started, and cancels the hold being replaced.
func (s *Store) putAway(ctx context.Context, tx *sql.Tx, now int64, fix string) error {
	past, err := s.many(ctx, tx, now, "WHERE live = 1 AND state = 'held' AND hold_ends <= ?", now)
	if err != nil {
		return err
	}
	for _, b := range past {
		if b.State != Expired {
			continue
		}
		if err := exec(ctx, tx, "UPDATE bookings SET state = 'expired', live = 0 WHERE id = ?", b.ID); err != nil {
			return err
		}
	}
	if err := exec(ctx, tx, "UPDATE bookings SET live = 0 WHERE live = 1 AND state = 'scheduled' AND start <= ?", now); err != nil {
		return err
	}
	return cancel(ctx, tx, now, fix)
}

// cancel ends a booking. was_scheduled tells a cancelled call, which campaigns
// hears of, from a hold given up; release-124, whose pages tell them apart too,
// reads it should a host go back to it.
func cancel(ctx context.Context, tx *sql.Tx, now int64, id string) error {
	return exec(ctx, tx, "UPDATE bookings SET was_scheduled = (state = 'scheduled'), state = 'cancelled', live = 0, cancelled = ? WHERE id = ?", now, id)
}

// ByLink returns the booking with that link.
func (s *Store) ByLink(ctx context.Context, link string) (Booking, error) {
	return s.find(ctx, "WHERE link = ?", link)
}

// ByFix returns the booking with that fix.
func (s *Store) ByFix(ctx context.Context, secret string) (Booking, error) {
	return s.find(ctx, byFix, secret)
}

// ByID returns the booking with that id.
func (s *Store) ByID(ctx context.Context, id string) (Booking, error) {
	return s.find(ctx, "WHERE id = ?", id)
}

func (s *Store) find(ctx context.Context, where string, args ...any) (Booking, error) {
	var b Booking
	err := s.read(ctx, func(tx *sql.Tx, now int64) (err error) {
		b, err = s.one(ctx, tx, now, where, args...)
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
		if b, err = s.one(ctx, tx, now, "WHERE id = ?", id); err != nil {
			return err
		}
		return fn(tx, now, &b)
	})
	if err != nil {
		return Booking{}, err
	}
	return b, nil
}

// Mark records that Google may hold an event for a booking still held. Its caller
// is a confirmation, taken to be under way until ctx has ended: a hold that stands
// now does not end before that, unless its hour starts.
func (s *Store) Mark(ctx context.Context, id string) (Booking, error) {
	s.confirming.note(ctx, id, s.cfg.Now)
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

// SetWithdrawn records whether the scheduler itself takes the event of a booking
// off the calendar, which tells it from one the owner deleted, and returns the
// booking.
func (s *Store) SetWithdrawn(ctx context.Context, id string, withdrawn bool) (Booking, error) {
	return s.change(ctx, id, func(tx *sql.Tx, _ int64, _ *Booking) error {
		return exec(ctx, tx, "UPDATE bookings SET withdrawn = ? WHERE id = ?", withdrawn, id)
	})
}

// Withdrawn says what SetWithdrawn last recorded of a booking.
func (s *Store) Withdrawn(ctx context.Context, id string) (bool, error) {
	var withdrawn bool
	err := s.read(ctx, func(tx *sql.Tx, _ int64) error {
		return tx.QueryRowContext(ctx, "SELECT withdrawn FROM bookings WHERE id = ?", id).Scan(&withdrawn)
	})
	return withdrawn, err
}

// Schedule turns a booking still held into a call, with meetURL as its own Meet
// link, empty for none, and queues the owner's notice. The visitor was sent the
// scheduled email already, or, when sent is false, tried once to no known end, so
// that it is queued as one that has failed once.
func (s *Store) Schedule(ctx context.Context, id, meetURL string, sent bool) (Booking, error) {
	return s.change(ctx, id, func(tx *sql.Tx, now int64, b *Booking) error {
		if b.State != Held {
			return nil
		}
		b.State, b.MeetURL = Scheduled, meetURL
		if err := exec(ctx, tx, "UPDATE bookings SET state = 'scheduled', meet_url = ?, confirmed = ? WHERE id = ?", meetURL, now, id); err != nil {
			return err
		}
		if !sent {
			if err := queueFailed(ctx, tx, now, MailScheduled, id); err != nil {
				return err
			}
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
		b.State, b.NotSent = Cancelled, false
		if err := cancel(ctx, tx, now, id); err != nil {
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

// MarkTaken ends a booking still held because the calendar took its time, and
// tells nobody.
func (s *Store) MarkTaken(ctx context.Context, id string) (Booking, error) {
	return s.change(ctx, id, func(tx *sql.Tx, now int64, b *Booking) error {
		if b.State != Held {
			return nil
		}
		return take(ctx, tx, now, b)
	})
}

// take ends a hold because its time was taken.
func take(ctx context.Context, tx *sql.Tx, now int64, b *Booking) error {
	b.State, b.Taken = Cancelled, true
	if err := cancel(ctx, tx, now, b.ID); err != nil {
		return err
	}
	return exec(ctx, tx, "UPDATE bookings SET taken = 1 WHERE id = ?", b.ID)
}

// Marked returns the bookings Google may hold an event for, but the calls that
// have started.
func (s *Store) Marked(ctx context.Context) ([]Booking, error) {
	var out []Booking
	err := s.read(ctx, func(tx *sql.Tx, now int64) (err error) {
		out, err = s.many(ctx, tx, now, "WHERE event = 1 AND (start > ? OR state <> 'scheduled') ORDER BY start, "+latestLast, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Remind queues the one reminder of a call to come for the start it has, and
// says whether it did. It waits for a scheduled email or one with a new time
// still to be sent, but not for one Gmail refused.
func (s *Store) Remind(ctx context.Context, id string) (bool, error) {
	var reminded bool
	err := s.write(ctx, func(tx *sql.Tx, now int64) error {
		res, err := tx.ExecContext(ctx, `UPDATE bookings SET reminded = 1 WHERE id = ? AND state = 'scheduled' AND start > ? AND reminded = 0
			AND NOT EXISTS (SELECT 1 FROM mails WHERE kind IN (?, ?) AND booking = bookings.id AND refused = 0)`, id, now, MailScheduled, MailMoved)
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

// Move records that the event of a call to come was found at start, the zero
// time for one that has none. Only a start to come that is not the call's own is
// a move, and MovedAt begins anew at each; anything else ends the move there was.
// Where campaigns knows the call to be is then forgotten, also when the start is
// the one it last answered about: it may have taken another since and its answer
// been lost.
func (s *Store) Move(ctx context.Context, id string, start time.Time) error {
	return s.write(ctx, func(tx *sql.Tx, now int64) error {
		b, err := s.one(ctx, tx, now, "WHERE id = ?", id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if b.State != Scheduled || !stands(b, now) {
			return nil
		}
		at := start.UnixMilli()
		if at <= now || at == b.Start.UnixMilli() {
			return exec(ctx, tx, "UPDATE bookings SET moved = NULL, told_start = NULL WHERE id = ? AND moved IS NOT NULL", id)
		}
		if !b.Moved.Equal(instant(at)) {
			// A change of moved alone empties moved_at, by a trigger, so that one
			// an earlier release makes leaves no time that is not its own.
			if err := exec(ctx, tx, "UPDATE bookings SET moved = ?, told_start = NULL WHERE id = ?", at, id); err != nil {
				return err
			}
		}
		return exec(ctx, tx, "UPDATE bookings SET moved_at = ? WHERE id = ? AND moved_at IS NULL", now, id)
	})
}

// Follow makes the start that Move recorded the call's own and queues the email
// that tells the visitor, unless one still waits. It does nothing while another
// call has that start. A hold there ends, its time taken, and is returned as
// ended. The new start has a reminder and a starting email of its own.
func (s *Store) Follow(ctx context.Context, id string) (followed bool, ended *Booking, err error) {
	err = s.write(ctx, func(tx *sql.Tx, now int64) error {
		b, err := s.one(ctx, tx, now, "WHERE id = ?", id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if b.State != Scheduled || !stands(b, now) || !b.Moved.After(instant(now)) {
			return nil
		}
		if err := s.putAway(ctx, tx, now, ""); err != nil {
			return err
		}
		there, err := s.one(ctx, tx, now, "WHERE start = ? AND state IN ('held', 'scheduled')", b.Moved.UnixMilli())
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return err
		case there.State == Scheduled:
			return nil
		default:
			if err := take(ctx, tx, now, &there); err != nil {
				return err
			}
			ended = &there
		}
		if err := exec(ctx, tx, `UPDATE bookings SET start = moved, moved = NULL, followed = 1, reminded = 0,
			starting_attempts = 0, starting_unknown = 0, starting_sent = 0 WHERE id = ?`, id); err != nil {
			return err
		}
		// A reminder that waits is one for the start before.
		if err := exec(ctx, tx, "DELETE FROM mails WHERE kind = ? AND booking = ?", MailReminder, id); err != nil {
			return err
		}
		followed = true
		waiting, err := count(ctx, tx, "SELECT count(*) FROM mails WHERE kind = ? AND booking = ?", MailMoved, id)
		if err != nil || waiting > 0 {
			return err
		}
		return queue(ctx, tx, now, MailMoved, id)
	})
	if err != nil {
		return false, nil, err
	}
	return followed, ended, nil
}
