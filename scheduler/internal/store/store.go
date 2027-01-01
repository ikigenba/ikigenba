// Package store owns scheduler's records: opened hours, bookings, outgoing
// mail and the counts behind the limits.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// The states of a booking.
const (
	Held      = "held"
	Scheduled = "scheduled"
	Cancelled = "cancelled"
	Expired   = "expired"
)

// The lengths of a hold and of the counting windows, how long before a call its
// reminder and its starting email are due, and how long an email is tried for.
const (
	HoldFor        = 2 * time.Hour
	RequestWindow  = time.Hour
	EmailWindow    = 24 * time.Hour
	RemindBefore   = 24 * time.Hour
	StartingBefore = 15 * time.Minute
	SendFor        = 24 * time.Hour
)

// Result is what became of a try at an email.
type Result string

// The results of a try. Failed surely sent nothing, Refused is Gmail's answer to
// what the message is, and after Unknown it may have gone out.
const (
	Sent    Result = "sent"
	Failed  Result = "failed"
	Refused Result = "refused"
	Unknown Result = "unknown"
)

// The kinds of email.
const (
	MailConfirm        = "confirm"
	MailAlready        = "already-booked"
	MailScheduled      = "scheduled"
	MailMoved          = "moved"
	MailReminder       = "reminder"
	MailStarting       = "starting"
	MailCancelled      = "cancelled"
	MailOwnerScheduled = "owner-scheduled"
	MailOwnerCancelled = "owner-cancelled"
)

// Unreachable is the public answer when the records cannot be reached.
const Unreachable string = "The scheduler's records are unavailable. Please try again in a few minutes."

// Store errors distinguish the refusals of a change from a database failure.
var (
	ErrUnreachable    = errors.New("database unreachable")
	ErrLimit          = errors.New("limit reached")
	ErrTaken          = errors.New("hour not available")
	ErrAlready        = errors.New("address already has a call")
	ErrHeld           = errors.New("address already has a hold")
	ErrNotFound       = errors.New("booking not found")
	ErrNotCancellable = errors.New("booking cannot be cancelled")
)

// Config supplies the clock, the randomness, the notice a call needs, whose zone
// is the owner's, the limits and what writes an email's message; none has a
// default.
type Config struct {
	Now                                     func() time.Time
	Rand                                    io.Reader
	Notice                                  when.Notice
	RequestsPerHour, MaxHolds, EmailsPerDay int
	Write                                   func(kind string, b Booking, now time.Time) ([]byte, error)
}

// Store owns the records over an existing database handle.
type Store struct {
	d    *db.DB
	cfg  Config
	rand sync.Mutex

	confirming confirmations
}

// New builds a store without opening a database.
func New(d *db.DB, cfg Config) *Store { return &Store{d: d, cfg: cfg} }

// Booking is one person's hold or call; its State is its state now. Link is
// the secret its emails carry, Fix the one its browser is given to correct it
// and nothing else, empty when a release that had none stored the booking.
// Event tells that Google may hold an event for it, Taken a hold that an earlier
// release ended because the calendar took its time, NotSent that the visitor was
// not sent the call's time and link, and MeetURL is the call's own Meet link,
// empty when it has the owner's standing one. Tracking is the code of the
// tracking link that brought the visitor, empty for none.
type Booking struct {
	ID, Link, Fix                  string
	Start                          time.Time
	Minutes                        int
	State                          string
	HoldEnds                       time.Time
	Name, Email, Phone, Note, Zone string
	Event, Taken, NotSent          bool
	MeetURL, Tracking              string
}

// End is when the call is over.
func (b Booking) End() time.Time { return b.Start.Add(time.Duration(b.Minutes) * time.Minute) }

// Request asks to hold an hour; Fix is that of the hold it corrects. Tracking is
// whatever was sent as the visitor's tracking code.
type Request struct {
	Start                                         time.Time
	Name, Email, Phone, Note, Zone, Fix, Tracking string
}

// Hour is an hour that is opened, taken by a booking, or both.
type Hour struct {
	Start   time.Time
	Opened  bool
	Booking *Booking
}

// Mail is a waiting email that is being tried; Attempts counts this try.
type Mail struct {
	ID            int64
	Kind, Booking string
	Attempts      int
	Message       []byte
}

// Telling is what campaigns is told of a call that has a tracking code.
// Cancelled is zero while it stands.
type Telling struct {
	Booking, Code               string
	Start, Confirmed, Cancelled time.Time
}

// read runs fn in a read transaction, giving it the time now in milliseconds.
func (s *Store) read(ctx context.Context, fn func(tx *sql.Tx, now int64) error) error {
	return reached(s.d.Read(ctx, func(tx *sql.Tx) error { return fn(tx, s.cfg.Now().UnixMilli()) }))
}

// write runs fn in the write transaction. The clock is read inside it, so a
// change that waited for another one is judged by the time it is made.
func (s *Store) write(ctx context.Context, fn func(tx *sql.Tx, now int64) error) error {
	return reached(s.d.Write(ctx, func(tx *sql.Tx) error { return fn(tx, s.cfg.Now().UnixMilli()) }))
}

// reached marks every failure that is not a refusal as the database's.
func reached(err error) error {
	for _, refusal := range []error{ErrLimit, ErrTaken, ErrNotFound} {
		if errors.Is(err, refusal) {
			return refusal
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	return nil
}

func exec(ctx context.Context, tx *sql.Tx, q string, args ...any) error {
	_, err := tx.ExecContext(ctx, q, args...)
	return err
}

// changed is exec that says whether any row was changed.
func changed(ctx context.Context, tx *sql.Tx, q string, args ...any) (bool, error) {
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func count(ctx context.Context, tx *sql.Tx, q string, args ...any) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, err
}

func instant(ms int64) time.Time { return time.UnixMilli(ms).UTC() }
