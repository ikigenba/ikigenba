// Package store owns mailbox's records: the sessions, the names they hold, the
// messages sent to each and the watches they set.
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

// Service is the name exit signals come from.
const Service = "mailbox-service"

// Unreachable is the answer to a caller when the records cannot be reached.
const Unreachable string = "The mailbox's records are unavailable. Please try again in a minute."

// The texts of an exit signal: with the address watched and the id of the
// session that ended, or with the address alone.
const (
	ExitText    string = "The session you watched as %s has ended. Its session id was %s."
	ExitUnknown string = "No live session is reached at %s, which you watched."
)

// The errors tell the refusals of a call from a failure of the database.
var (
	ErrNoSession   = errors.New("session is not live")
	ErrTaken       = errors.New("session ended by another that took its place")
	ErrNeedsName   = errors.New("session id cannot be an address")
	ErrNoAddress   = errors.New("no live session at the address")
	ErrAmbiguous   = errors.New("several sessions at the address")
	ErrConfirm     = errors.New("no message of this session has the number")
	ErrUnreachable = errors.New("database unreachable")
)

// HeldError refuses a name and says which session holds it.
type HeldError struct{ Session, Process string }

func (e *HeldError) Error() string {
	return fmt.Sprintf("name held by session %q of process %q", e.Session, e.Process)
}

// Config supplies the clock and how long after it was last heard from a session
// is silent.
type Config struct {
	Now    func() time.Time
	Silent time.Duration
}

// Store keeps the records over an existing database handle.
type Store struct {
	d   *db.DB
	cfg Config

	// mu puts the open waits and the changes to the records in one order: a
	// change holds it until those it concerns are told, and a list while it reads.
	mu   sync.RWMutex
	open map[Session]*waits
}

// New builds a store without opening a database.
func New(d *db.DB, cfg Config) *Store {
	return &Store{d: d, cfg: cfg, open: make(map[Session]*waits)}
}

// Session is who calls; all four must match a live session to act for it, the
// host and the id whatever the case of their ASCII letters.
type Session struct{ User, Host, ID, Process string }

// key is the same for every spelling of the session.
func (s Session) key() Session {
	s.Host, s.ID = fold(s.Host), fold(s.ID)
	return s
}

// Address is a name on a host or a session without one. Session is empty when
// nobody holds the name.
type Address struct {
	Name, Host, Session, State string
	LastHeard                  time.Time
}

// String spells the address as name@host, or as session@host without a name.
func (a Address) String() string {
	if a.Name == "" {
		return a.Session + "@" + a.Host
	}
	return a.Name + "@" + a.Host
}

// Exit is what an exit signal tells: the address watched and the id of the
// session that ended, which is empty when it is not known or has not ended.
type Exit struct{ Address, Session string }

// Message is a text sent to a session. Only an exit signal has an Exit.
type Message struct {
	Number int64
	From   string
	Sent   time.Time
	Text   string
	Exit   *Exit
}

// Filter keeps the addresses that match each of its texts that is not empty; in
// Name * stands for any run of characters. All adds the sessions without a name.
type Filter struct {
	State, Host, Name string
	All               bool
}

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
	var held *HeldError
	if err == nil || errors.As(err, &held) {
		return err
	}
	for _, refusal := range []error{ErrNoSession, ErrTaken, ErrNeedsName, ErrNoAddress, ErrAmbiguous, ErrConfirm} {
		if errors.Is(err, refusal) {
			return refusal
		}
	}
	return fmt.Errorf("%w: %w", ErrUnreachable, err)
}

func exec(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	_, err := tx.ExecContext(ctx, query, args...)
	return err
}

// collect reads every row of a query.
func collect[T any](ctx context.Context, tx *sql.Tx, scan func(rows *sql.Rows, to *T) error, query string, args ...any) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var all []T
	for rows.Next() {
		var one T
		if err := scan(rows, &one); err != nil {
			return nil, err
		}
		all = append(all, one)
	}
	return all, rows.Err()
}

func instant(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

// fold puts the ASCII letters in lower case, and leaves every other character.
func fold(text string) string {
	folded := []byte(text)
	for i, c := range folded {
		if 'A' <= c && c <= 'Z' {
			folded[i] = c - 'A' + 'a'
		}
	}
	return string(folded)
}

// isName says whether the text has the form of a name.
func isName(text string) bool {
	for _, c := range []byte(text) {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return text != "" && len(text) <= 64
}
