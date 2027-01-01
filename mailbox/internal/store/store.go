// Package store owns mailbox's records: who holds which name, and the messages
// sent to each.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
)

// BatchSize is the most messages Unconfirmed returns at once.
const BatchSize = 4

// The states of an address.
const (
	Registered = "registered"
	Listening  = "listening"
	Silent     = "silent"
	Ended      = "ended"
)

// Unreachable is the answer to a caller when the records cannot be reached.
const Unreachable string = "The mailbox's records are unavailable. Please try again in a minute."

// The errors tell the refusals of a call from a failure of the database.
var (
	ErrNoName      = errors.New("session holds no name")
	ErrTaken       = errors.New("name taken over by another session")
	ErrNoAddress   = errors.New("address never registered")
	ErrAmbiguous   = errors.New("several addresses have the name")
	ErrConfirm     = errors.New("no message of this address has the number")
	ErrUnreachable = errors.New("database unreachable")
)

// Config supplies the clock and how long after it was last heard from an
// address is silent.
type Config struct {
	Now    func() time.Time
	Silent time.Duration
}

// Store keeps the records over an existing database handle.
type Store struct {
	d   *db.DB
	cfg Config

	// mu puts the open waits and the changes to the records in one order: a
	// change holds it until those it concerns are told, and List while it reads.
	mu   sync.RWMutex
	open map[Session]*waits
}

// New builds a store without opening a database.
func New(d *db.DB, cfg Config) *Store {
	return &Store{d: d, cfg: cfg, open: make(map[Session]*waits)}
}

// Session is who calls; all four must match the registration for it to hold the
// name.
type Session struct{ User, Host, ID, Process string }

// Address is a name on a host, its state and when it was last heard from.
type Address struct {
	Name, Host, State string
	LastHeard         time.Time
}

// String spells the address as name@host.
func (a Address) String() string { return a.Name + "@" + a.Host }

// Message is a text sent to an address.
type Message struct {
	Number int64
	From   string
	Sent   time.Time
	Text   string
}

// Filter keeps the addresses that match each of its fields that is not empty;
// in Name * stands for any run of characters.
type Filter struct{ State, Host, Name string }

// write runs fn in the write transaction, giving it the time now in
// milliseconds, and once that is committed tells the open waits of the sessions
// fn returns.
func (s *Store) write(ctx context.Context, fn func(tx *sql.Tx, now int64) ([]Session, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var concerned []Session
	err := s.d.Write(ctx, func(tx *sql.Tx) (err error) {
		concerned, err = fn(tx, s.cfg.Now().UnixMilli())
		return err
	})
	if err != nil {
		return reached(err)
	}
	for _, session := range concerned {
		s.tell(session)
	}
	return nil
}

// reached marks every failure that is not a refusal as the database's.
func reached(err error) error {
	for _, refusal := range []error{ErrNoName, ErrTaken, ErrNoAddress, ErrAmbiguous, ErrConfirm} {
		if errors.Is(err, refusal) {
			return refusal
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	return nil
}

func exec(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	_, err := tx.ExecContext(ctx, query, args...)
	return err
}

func instant(ms int64) time.Time { return time.UnixMilli(ms).UTC() }
