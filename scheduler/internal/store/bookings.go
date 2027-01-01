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

const selectBooking = "SELECT id, link, coalesce(fix, ''), start, minutes, state, hold_ends, name, email, phone, note, zone, event, taken, not_sent, coalesce(meet_url, ''), coalesce(tracking, ''), confirmed, cancelled FROM bookings "

// byFix finds a booking by the secret that corrects it. One stored without it
// has NULL there, which equals nothing.
const byFix = "WHERE fix = ?"

// firstLength is how many minutes a booking has until the owner gives its call
// another length. The column's default is the same.
const firstLength = 60

// scanBooking reads one row of selectBooking, its state judged at now. It is the
// one place that judges whether a hold has ended.
func (s *Store) scanBooking(row interface{ Scan(...any) error }, now int64) (Booking, error) {
	var b Booking
	var start, ends int64
	var confirmed, cancelled sql.NullInt64
	if err := row.Scan(&b.ID, &b.Link, &b.Fix, &start, &b.Minutes, &b.State, &ends, &b.Name, &b.Email, &b.Phone, &b.Note, &b.Zone, &b.Event, &b.Taken, &b.NotSent, &b.MeetURL, &b.Tracking, &confirmed, &cancelled); err != nil {
		return Booking{}, err
	}
	b.Start, b.HoldEnds = instant(start), instant(ends)
	b.Confirmed, b.Cancelled = recorded(confirmed), recorded(cancelled)
	if b.State == Held && ends <= now && (start <= now || !s.confirming.outlasts(b.ID, ends)) {
		b.State = Expired
	}
	b.NotSent = b.State == Scheduled && b.NotSent
	return b, nil
}

// recorded is the time a column holds, zero when it has none.
func recorded(at sql.NullInt64) time.Time {
	if !at.Valid {
		return time.Time{}
	}
	return instant(at.Int64)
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

// standing reports whether a booking takes its hours.
func standing(b Booking) bool { return b.State == Held || b.State == Scheduled }

// toCome reports whether a booking is a hold that stands or a call to come.
func toCome(b Booking, now int64) bool {
	return b.State == Held || b.State == Scheduled && b.Start.UnixMilli() > now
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
		if theirs.ID != fix.ID && toCome(theirs, now) {
			kind := MailAlready
			refusal = ErrAlready
			if theirs.State == Held {
				kind, refusal = MailConfirm, ErrHeld
			}
			return s.emailStranger(ctx, tx, now, kind, theirs)
		}
		if err := s.available(ctx, tx, now, r.Start, fix); err != nil {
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
		if err := exec(ctx, tx, `INSERT INTO bookings (id, link, fix, start, state, live, hold_ends, event, reminded, name, email, email_key, phone, note, zone, tracking)
			VALUES (?, ?, ?, ?, ?, 1, ?, 0, 0, ?, ?, ?, ?, ?, ?, nullif(?, ''))`,
			id, link, secret, r.Start.UnixMilli(), Held, min(now+HoldFor.Milliseconds(), r.Start.UnixMilli()), r.Name, r.Email, key(r.Email), r.Phone, r.Note, r.Zone, tracking); err != nil {
			return err
		}
		if held, err = s.one(ctx, tx, now, "WHERE id = ?", id); err != nil {
			return err
		}
		return s.emailStranger(ctx, tx, now, MailConfirm, held)
	})
	if err != nil {
		return Booking{}, err
	}
	return held, refusal
}

// available says whether an hour can be held, leaving out the hold replaced,
// whose own hour is not too soon however near it is.
func (s *Store) available(ctx context.Context, tx *sql.Tx, now int64, start time.Time, fix Booking) error {
	holds, err := s.many(ctx, tx, now, "WHERE live = 1 AND state = 'held' AND id <> ?", fix.ID)
	if err != nil {
		return err
	}
	holds = slices.DeleteFunc(holds, func(b Booking) bool { return b.State != Held })
	if len(holds) >= s.cfg.MaxHolds {
		return ErrLimit
	}
	opened, err := count(ctx, tx, "SELECT count(*) FROM times WHERE start = ?", start.UnixMilli())
	if err != nil {
		return err
	}
	kept := fix.State == Held && fix.Start.Equal(start)
	if opened == 0 || !kept && !s.cfg.Notice.Met(start, instant(now)) {
		return ErrTaken
	}
	return s.free(ctx, tx, now, Booking{ID: fix.ID, Start: start, Minutes: firstLength})
}

// Free is ErrTaken when a booking other than b takes one of the hours b, as it is
// given, would.
func (s *Store) Free(ctx context.Context, b Booking) error {
	return s.read(ctx, func(tx *sql.Tx, now int64) error { return s.free(ctx, tx, now, b) })
}

// free does what Free does. Only b's own time is widened to whole hours: whatever
// touches one of those takes it.
func (s *Store) free(ctx context.Context, tx *sql.Tx, now int64, b Booking) error {
	first, last := s.hours(b)
	there, err := s.many(ctx, tx, now, "WHERE state IN ('held', 'scheduled') AND id <> ? AND start < ? AND start + minutes * 60000 > ?", b.ID, last, first)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(there, standing) {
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

// cancel ends a booking. was_scheduled tells a cancelled call from a hold given
// up, for the release before this one, which reads it.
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

// Schedule turns a booking still held into a call, with meetURL as its own Meet
// link, empty for none, and hands over the owner's notice. r is what became of the
// try its scheduled email had: unless it was sent, the email waits as one tried
// once.
func (s *Store) Schedule(ctx context.Context, id, meetURL string, r Result) (Booking, error) {
	return s.change(ctx, id, func(tx *sql.Tx, now int64, b *Booking) error {
		if b.State != Held {
			return nil
		}
		b.State, b.MeetURL, b.Confirmed = Scheduled, meetURL, instant(now)
		if err := exec(ctx, tx, "UPDATE bookings SET state = 'scheduled', meet_url = ?, confirmed = ? WHERE id = ?", meetURL, now, id); err != nil {
			return err
		}
		if r != Sent {
			if err := s.handTried(ctx, tx, now, MailScheduled, *b, r); err != nil {
				return err
			}
		}
		return s.hand(ctx, tx, now, MailOwnerScheduled, *b)
	})
}

// Change gives a scheduled call a start and a length, or is ErrTaken. A new start
// has a reminder and a starting email of its own, and the visitor is told of it by
// an email. What an earlier release noted of a move of the event is over. Any
// other booking is returned as it is.
func (s *Store) Change(ctx context.Context, id string, start time.Time, minutes int) (Booking, error) {
	return s.change(ctx, id, func(tx *sql.Tx, now int64, b *Booking) error {
		if b.State != Scheduled {
			return nil
		}
		moved := !b.Start.Equal(start)
		b.Start, b.Minutes = instant(start.UnixMilli()), minutes
		if err := s.free(ctx, tx, now, *b); err != nil {
			return err
		}
		// An ended hold keeps its start from others until it is put away.
		if err := s.putAway(ctx, tx, now, ""); err != nil {
			return err
		}
		if err := exec(ctx, tx, "UPDATE bookings SET start = ?, minutes = ?, moved = NULL WHERE id = ?", start.UnixMilli(), minutes, id); err != nil || !moved {
			return err
		}
		// followed has the starting email go out however late the call was confirmed.
		if err := exec(ctx, tx, `UPDATE bookings SET followed = 1, reminded = 0,
			starting_attempts = 0, starting_unknown = 0, starting_sent = 0 WHERE id = ?`, id); err != nil {
			return err
		}
		return s.hand(ctx, tx, now, MailMoved, *b)
	})
}

// Cancel cancels a hold or a call to come; the owner cancels calls only. One
// that cannot be cancelled is returned as it is with ErrNotCancellable.
func (s *Store) Cancel(ctx context.Context, id string, byOwner bool) (Booking, error) {
	refused := false
	b, err := s.change(ctx, id, func(tx *sql.Tx, now int64, b *Booking) error {
		if !toCome(*b, now) || byOwner && b.State == Held {
			refused = true
			return nil
		}
		called := b.State == Scheduled
		b.State, b.NotSent, b.Cancelled = Cancelled, false, instant(now)
		if err := cancel(ctx, tx, now, id); err != nil {
			return err
		}
		if !called {
			return nil
		}
		if err := s.hand(ctx, tx, now, MailOwnerCancelled, *b); err != nil {
			return err
		}
		if !byOwner {
			return nil
		}
		return s.hand(ctx, tx, now, MailCancelled, *b)
	})
	if err == nil && refused {
		err = ErrNotCancellable
	}
	return b, err
}

// Marked returns the bookings whose event may have to be taken off the calendar:
// those that have ended, and the holds, which will unless they become calls.
func (s *Store) Marked(ctx context.Context) ([]Booking, error) {
	var out []Booking
	err := s.read(ctx, func(tx *sql.Tx, now int64) (err error) {
		out, err = s.many(ctx, tx, now, "WHERE event = 1 AND state <> 'scheduled' ORDER BY start, id")
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
