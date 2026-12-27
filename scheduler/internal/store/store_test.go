package store_test

import (
	"context"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

var ctx = context.Background()

// noon is an hour three days after every fixture's first now.
var noon = time.Date(2030, 3, 7, 12, 0, 0, 0, time.UTC)

// sequence is a random source whose every eight bytes differ. It is not safe
// for two readers at once, and says when it had them.
type sequence struct {
	n       uint64
	reading atomic.Bool
	overlap atomic.Bool
	hook    func()
}

func (r *sequence) Read(p []byte) (int, error) {
	if !r.reading.CompareAndSwap(false, true) {
		r.overlap.Store(true)
		return 0, errors.New("two readers at once")
	}
	defer r.reading.Store(false)
	if r.hook != nil {
		r.hook()
	}
	for i := range p {
		if i%8 == 0 {
			r.n++
		}
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], r.n*0x9e3779b97f4a7c15)
		p[i] = b[i%8]
	}
	return len(p), nil
}

type fixture struct {
	t    *testing.T
	path string
	// migrations are those the next opening applies.
	migrations fs.FS

	d    *db.DB
	s    *store.Store
	rand *sequence
	cfg  store.Config

	mu     sync.Mutex
	now    time.Time
	onRead func()
}

func newFixture(t *testing.T, limits ...int) *fixture {
	t.Helper()
	return newFixtureOver(t, scheduler.Migrations(), limits...)
}

// newFixtureOver opens its database with migrations.
func newFixtureOver(t *testing.T, migrations fs.FS, limits ...int) *fixture {
	t.Helper()
	f := &fixture{t: t, path: filepath.Join(t.TempDir(), "scheduler.db"), migrations: migrations, rand: &sequence{}, now: time.Date(2030, 3, 4, 13, 0, 0, 0, time.UTC)}
	f.cfg = store.Config{Now: f.clock, Rand: f.rand, RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100}
	if len(limits) == 3 {
		f.cfg.RequestsPerHour, f.cfg.MaxHolds, f.cfg.EmailsPerDay = limits[0], limits[1], limits[2]
	}
	f.open()
	t.Cleanup(func() {
		if err := f.d.Close(); err != nil {
			t.Error(err)
		}
	})
	return f
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onRead != nil {
		f.onRead()
	}
	return f.now
}

// onClock has fn run at every reading of the clock, nil for nothing.
func (f *fixture) onClock(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onRead = fn
}

func (f *fixture) set(now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = now
}

func (f *fixture) advance(d time.Duration) { f.set(f.clock().Add(d)) }

func (f *fixture) open() {
	f.t.Helper()
	d, err := db.Open(ctx, db.Config{Path: f.path, Migrations: f.migrations, Now: f.clock, Service: "scheduler", Stderr: io.Discard})
	if err != nil {
		f.t.Fatal(err)
	}
	f.d, f.s = d, store.New(d, f.cfg)
}

// reopen builds a new store over the same path.
func (f *fixture) reopen() {
	f.t.Helper()
	if err := f.d.Close(); err != nil {
		f.t.Fatal(err)
	}
	f.open()
}

func (f *fixture) opened(starts ...time.Time) {
	f.t.Helper()
	if _, err := f.s.Open(ctx, starts); err != nil {
		f.t.Fatal(err)
	}
}

func request(email string, start time.Time) store.Request {
	return store.Request{Start: start, Name: "Name of " + email, Email: email, Phone: "+1 555 0100", Note: "a note", Zone: "America/Chicago"}
}

// hold opens an hour and holds it.
func (f *fixture) hold(email string, start time.Time) store.Booking {
	f.t.Helper()
	f.opened(start)
	return must(f.s.Hold(ctx, request(email, start)))(f.t)
}

// call opens an hour, holds it and schedules it.
func (f *fixture) call(email string, start time.Time) store.Booking {
	f.t.Helper()
	return must(f.s.Schedule(ctx, f.hold(email, start).ID))(f.t)
}

func (f *fixture) byID(id string) store.Booking {
	f.t.Helper()
	return must(f.s.ByID(ctx, id))(f.t)
}

// occupies returns the booking on an hour, nil when there is none.
func (f *fixture) occupies(start time.Time) *store.Booking {
	f.t.Helper()
	for _, h := range must(f.s.Hours(ctx, start))(f.t) {
		if h.Start.Equal(start) {
			return h.Booking
		}
	}
	return nil
}

type queued struct{ kind, booking string }

// drain takes every due email off the queue.
func (f *fixture) drain() []queued {
	f.t.Helper()
	out := []queued{}
	for range 100 {
		m, ok, err := f.s.NextMail(ctx)
		if err != nil {
			f.t.Fatal(err)
		}
		if !ok {
			return out
		}
		out = append(out, queued{m.Kind, m.Booking})
		if err := f.s.MailDone(ctx, m.ID); err != nil {
			f.t.Fatal(err)
		}
	}
	f.t.Fatal("the queue never empties")
	return nil
}

// write runs one statement straight on the database.
func (f *fixture) write(q string, args ...any) error {
	return f.d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, q, args...)
		return err
	})
}

const insertBooking = `INSERT INTO bookings (id, link, start, state, live, hold_ends, event, reminded, name, email, email_key, phone, note, zone)
	VALUES (?, ?, ?, ?, ?, ?, 0, 0, 'n', 'e', ?, 'p', 't', 'z')`

// admits says whether the schema would take a live booking of an address on an
// hour. It never leaves the row behind.
func (f *fixture) admits(start time.Time, emailKey string) bool {
	f.t.Helper()
	undo := errors.New("undo")
	err := f.d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, insertBooking, "probe", "probe", start.UnixMilli(), "held", 1, start.UnixMilli(), emailKey); err != nil {
			return err
		}
		return undo
	})
	return errors.Is(err, undo)
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func eq[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v; want %+v", got, want)
	}
}

func errIs(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got error %v; want %v", err, want)
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// R-GY9F-L6DQ
func TestConstants(t *testing.T) {
	const (
		_ string        = store.Held + store.Scheduled + store.Cancelled + store.Expired
		_ string        = store.MailConfirm + store.MailAlready + store.MailReminder + store.MailCancelled + store.MailOwnerScheduled + store.MailOwnerCancelled
		_ time.Duration = store.HoldFor + store.Notice + store.RequestWindow + store.EmailWindow
	)
	eq(t, []string{store.Held, store.Scheduled, store.Cancelled, store.Expired}, []string{"held", "scheduled", "cancelled", "expired"})
	eq(t, []time.Duration{store.HoldFor, store.Notice, store.RequestWindow, store.EmailWindow}, []time.Duration{2 * time.Hour, 48 * time.Hour, time.Hour, 24 * time.Hour})
	eq(t, []string{store.MailConfirm, store.MailAlready, store.MailReminder, store.MailCancelled, store.MailOwnerScheduled, store.MailOwnerCancelled},
		[]string{"confirm", "already-booked", "reminder", "cancelled", "owner-scheduled", "owner-cancelled"})
}

// R-GZHB-YY4F
func TestErrorsAndCopy(t *testing.T) {
	all := []error{store.ErrUnreachable, store.ErrLimit, store.ErrTaken, store.ErrAlready, store.ErrNotFound, store.ErrNotCancellable}
	for i, a := range all {
		if a == nil {
			t.Fatalf("error %d is nil", i)
		}
		for j, b := range all {
			eq(t, errors.Is(a, b), i == j)
		}
	}
	const unreachable string = store.Unreachable
	if unreachable == "" || strings.ContainsAny(unreachable, "\r\n") {
		t.Fatalf("copy %q", unreachable)
	}
}

// R-H0P8-CPV4: each conversion compiles only for exactly these fields in this order.
func TestTypes(t *testing.T) {
	newStore := []func(*db.DB, store.Config) *store.Store{store.New}[0]
	f := newFixture(t)
	if newStore(f.d, store.Config(struct {
		Now                                     func() time.Time
		Rand                                    io.Reader
		RequestsPerHour, MaxHolds, EmailsPerDay int
	}(f.cfg))) == nil {
		t.Fatal("no store")
	}
	eq(t, store.Booking(struct {
		ID, Link                       string
		Start                          time.Time
		State                          string
		HoldEnds                       time.Time
		Name, Email, Phone, Note, Zone string
		Event                          bool
	}{ID: "i"}), store.Booking{ID: "i"})
	eq(t, store.Request(struct {
		Start                               time.Time
		Name, Email, Phone, Note, Zone, Fix string
	}{Fix: "f"}), store.Request{Fix: "f"})
	eq(t, store.Hour(struct {
		Start   time.Time
		Opened  bool
		Booking *store.Booking
	}{Opened: true}), store.Hour{Opened: true})
	eq(t, store.Mail(struct {
		ID            int64
		Kind, Booking string
		Attempts      int
	}{ID: 7}), store.Mail{ID: 7})
}

// methods is what a store offers.
type methods interface {
	Open(ctx context.Context, starts []time.Time) (int, error)
	Close(ctx context.Context, starts []time.Time) (int, error)
	Hours(ctx context.Context, from time.Time) ([]store.Hour, error)
	Admit(ctx context.Context, address string) error
	Forget(ctx context.Context) error
	Hold(ctx context.Context, r store.Request) (store.Booking, error)
	ByLink(ctx context.Context, link string) (store.Booking, error)
	ByID(ctx context.Context, id string) (store.Booking, error)
	Mark(ctx context.Context, id string) (store.Booking, error)
	Schedule(ctx context.Context, id string) (store.Booking, error)
	Cancel(ctx context.Context, id string, byOwner bool) (store.Booking, error)
	Marked(ctx context.Context) ([]store.Booking, error)
	Unmark(ctx context.Context, id string) error
	Remind(ctx context.Context, id string) (bool, error)
	NextMail(ctx context.Context) (store.Mail, bool, error)
	MailDone(ctx context.Context, id int64) error
	MailFailed(ctx context.Context, id int64) error
}

// R-545Q-5ZIS R-H351-49CI: every method is called through the interface, over
// a failing handle, over a closed one, and then over a working one again.
func TestEveryMethodUnreachable(t *testing.T) {
	f := newFixture(t, 1, 100, 100)
	held := f.hold("held@example.com", noon)
	marked := f.hold("marked@example.com", noon.Add(time.Hour))
	must(f.s.Mark(ctx, marked.ID))(t)
	called := f.call("called@example.com", noon.Add(2*time.Hour))
	free := noon.Add(3 * time.Hour)
	f.opened(free)
	mail, _, err := f.s.NextMail(ctx)
	ok(t, err)

	type state struct {
		hours  []store.Hour
		marked []store.Booking
		mail   store.Mail
	}
	read := func() state {
		t.Helper()
		m, _, err := f.s.NextMail(ctx)
		ok(t, err)
		return state{must(f.s.Hours(ctx, noon))(t), must(f.s.Marked(ctx))(t), m}
	}
	before := read()
	fails := func() {
		t.Helper()
		var s methods = f.s
		for name, call := range map[string]func() error{
			"Open":   func() error { _, err := s.Open(ctx, []time.Time{noon.Add(9 * time.Hour)}); return err },
			"Close":  func() error { _, err := s.Close(ctx, []time.Time{free}); return err },
			"Hours":  func() error { _, err := s.Hours(ctx, noon); return err },
			"Admit":  func() error { return s.Admit(ctx, "192.0.2.1") },
			"Forget": func() error { return s.Forget(ctx) },
			"Hold":   func() error { _, err := s.Hold(ctx, request("new@example.com", free)); return err },
			"ByLink": func() error { _, err := s.ByLink(ctx, held.Link); return err },
			"ByID":   func() error { _, err := s.ByID(ctx, held.ID); return err },
			"Mark":   func() error { _, err := s.Mark(ctx, held.ID); return err },
			"Schedule": func() error {
				_, err := s.Schedule(ctx, held.ID)
				return err
			},
			"Cancel":     func() error { _, err := s.Cancel(ctx, called.ID, true); return err },
			"Marked":     func() error { _, err := s.Marked(ctx); return err },
			"Unmark":     func() error { return s.Unmark(ctx, marked.ID) },
			"Remind":     func() error { _, err := s.Remind(ctx, called.ID); return err },
			"NextMail":   func() error { _, _, err := s.NextMail(ctx); return err },
			"MailDone":   func() error { return s.MailDone(ctx, mail.ID) },
			"MailFailed": func() error { return s.MailFailed(ctx, mail.ID) },
		} {
			if err := call(); !errors.Is(err, store.ErrUnreachable) {
				t.Fatalf("%s: got error %v", name, err)
			}
		}
	}
	f.d.SetFailing(true)
	fails()
	f.d.SetFailing(false)
	eq(t, read(), before)
	ok(t, f.d.Close())
	fails()
	f.open()
	eq(t, read(), before)
	// Neither failed Admit was counted, and neither failed Remind recorded.
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
	eq(t, must(f.s.Remind(ctx, called.ID))(t), true)
}

// R-H351-49CI: a hold whose write fails half way leaves the one it replaces.
func TestHoldFailingHalfWay(t *testing.T) {
	f := newFixture(t)
	first := f.hold("dana@example.com", noon)
	f.opened(noon.Add(time.Hour))
	f.drain()
	broken, cancel := context.WithCancel(ctx)
	f.rand.hook = cancel
	r := request("dana@example.com", noon.Add(time.Hour))
	r.Fix = first.Link
	_, err := f.s.Hold(broken, r)
	errIs(t, err, store.ErrUnreachable)
	f.rand.hook = nil
	eq(t, f.byID(first.ID), first)
	eq(t, f.occupies(noon.Add(time.Hour)), nil)
	eq(t, f.drain(), []queued{})
}

// R-H4CX-I137 R-NLEZ-SED1
func TestMigrations(t *testing.T) {
	want := strings.Join([]string{
		`CREATE TABLE times (start INTEGER PRIMARY KEY);`,
		`CREATE TABLE bookings (id TEXT PRIMARY KEY, link TEXT NOT NULL UNIQUE, start INTEGER NOT NULL, state TEXT NOT NULL CHECK (state IN ('held', 'scheduled', 'cancelled', 'expired')), live INTEGER NOT NULL CHECK (live = 0 AND state <> 'held' OR live = 1 AND state IN ('held', 'scheduled')), hold_ends INTEGER NOT NULL, event INTEGER NOT NULL CHECK (event IN (0, 1)), reminded INTEGER NOT NULL CHECK (reminded IN (0, 1)), name TEXT NOT NULL, email TEXT NOT NULL, email_key TEXT NOT NULL, phone TEXT NOT NULL, note TEXT NOT NULL, zone TEXT NOT NULL) WITHOUT ROWID;`,
		`CREATE UNIQUE INDEX bookings_hour ON bookings (start) WHERE state IN ('held', 'scheduled');`,
		`CREATE UNIQUE INDEX bookings_person ON bookings (email_key) WHERE live = 1;`,
		`CREATE INDEX bookings_event ON bookings (start) WHERE event = 1;`,
		`CREATE TABLE mails (id INTEGER PRIMARY KEY, kind TEXT NOT NULL, booking TEXT NOT NULL, attempts INTEGER NOT NULL, due INTEGER NOT NULL);`,
		`CREATE INDEX mails_due ON mails (due);`,
		`CREATE TABLE counted (kind TEXT NOT NULL, address TEXT NOT NULL, at INTEGER NOT NULL);`,
		`CREATE INDEX counted_at ON counted (kind, address, at);`,
		`CREATE TABLE accounts (email TEXT PRIMARY KEY, user_id TEXT NOT NULL) WITHOUT ROWID;`,
	}, "\n") + "\n"
	eq(t, string(must(fs.ReadFile(scheduler.Migrations(), "0001_scheduler.sql"))(t)), want)
	eq(t, string(must(fs.ReadFile(scheduler.Migrations(), "0002_drop_accounts.sql"))(t)), "DROP TABLE accounts;\n")
}

// R-H5KT-VSTW
func TestSchemaRefusesDoubleBooking(t *testing.T) {
	f := newFixture(t)
	other := noon.Add(time.Hour)
	held, called := f.hold("held@example.com", noon), f.call("called@example.com", other)
	free := noon.Add(5 * time.Hour)
	f.opened(free)
	before := must(f.s.Hours(ctx, noon))(t)
	refused := func(q string, args ...any) {
		t.Helper()
		err := f.d.Write(ctx, func(tx *sql.Tx) error {
			// An earlier change of the same write goes with the refused one.
			if _, err := tx.ExecContext(ctx, "DELETE FROM times"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, q, args...)
			return err
		})
		if err == nil {
			t.Fatalf("accepted: %s %v", q, args)
		}
		eq(t, must(f.s.Hours(ctx, noon))(t), before)
	}
	for _, state := range []string{"held", "scheduled"} {
		for _, start := range []time.Time{noon, other} {
			refused(insertBooking, "x", "x", start.UnixMilli(), state, 1, start.UnixMilli(), "x@example.com")
		}
		for _, key := range []string{"held@example.com", "called@example.com"} {
			refused(insertBooking, "x", "x", free.UnixMilli(), state, 1, free.UnixMilli(), key)
		}
	}
	// A scheduled booking put away still keeps its hour.
	refused(insertBooking, "x", "x", other.UnixMilli(), "scheduled", 0, other.UnixMilli(), "x@example.com")
	refused("UPDATE bookings SET start = ? WHERE id = ?", noon.UnixMilli(), called.ID)
	refused("UPDATE bookings SET email_key = ? WHERE id = ?", "called@example.com", held.ID)
	// The same write is taken where there is no clash.
	ok(t, f.write(insertBooking, "x", "x", free.UnixMilli(), "held", 1, free.UnixMilli(), "x@example.com"))
}

// R-H6SQ-9KKL
func TestStoredForms(t *testing.T) {
	f := newFixture(t)
	f.set(time.Date(2030, 3, 4, 8, 0, 0, 7_900_000, time.FixedZone("west", -5*3600)))
	later := noon.Add(30 * 24 * time.Hour)
	b := f.hold(" Dana@Example.COM\t", noon)
	eq(t, b.Email, " Dana@Example.COM\t")
	eq(t, b.HoldEnds, time.Date(2030, 3, 4, 15, 0, 0, 7_000_000, time.UTC))
	f.reopen()
	eq(t, f.byID(b.ID), b)

	// The start is the milliseconds, the key trimmed and lower: the schema
	// refuses a second row with either, and takes one with anything near.
	eq(t, f.admits(noon, "free@example.com"), false)
	eq(t, f.admits(noon.Add(time.Millisecond), "free@example.com"), true)
	eq(t, f.admits(later, "dana@example.com"), false)
	eq(t, f.admits(later, b.Email), true)

	// A scheduled booking is live, and a cancelled one is not.
	must(f.s.Schedule(ctx, b.ID))(t)
	eq(t, f.admits(later, "dana@example.com"), false)
	must(f.s.Cancel(ctx, b.ID, false))(t)
	eq(t, f.admits(later, "dana@example.com"), true)

	// An ended hold and a started call are live until a write puts them away.
	call := f.call("call@example.com", noon.Add(time.Hour))
	f.set(call.Start.Add(-time.Hour))
	hold := f.hold("hold@example.com", later)
	f.set(hold.HoldEnds)
	eq(t, f.admits(later.Add(time.Hour), "hold@example.com"), false)
	eq(t, f.admits(later.Add(time.Hour), "call@example.com"), false)
	f.hold("next@example.com", later.Add(2*time.Hour))
	eq(t, f.admits(later.Add(time.Hour), "hold@example.com"), true)
	eq(t, f.admits(later.Add(time.Hour), "call@example.com"), true)
	eq(t, f.byID(call.ID).State, store.Scheduled)

	// What another writer spelled in milliseconds reads as those times.
	f.drain()
	at := f.clock().Add(time.Hour)
	ok(t, f.write(insertBooking, "raw", "raw-link", later.Add(9*time.Hour).UnixMilli(), "held", 1, at.UnixMilli(), "raw@example.com"))
	raw := f.byID("raw")
	eq(t, raw.Start, later.Add(9*time.Hour))
	eq(t, raw.HoldEnds.UnixMilli(), at.UnixMilli())
	ok(t, f.write("INSERT INTO mails (kind, booking, attempts, due) VALUES ('confirm', 'raw', 0, ?)", at.UnixMilli()))
	f.set(at.Add(-time.Millisecond))
	eq(t, f.drain(), []queued{})
	f.set(at)
	eq(t, f.drain(), []queued{{"confirm", "raw"}})
}

// R-H80M-NCBA
func TestStateNow(t *testing.T) {
	f := newFixture(t)
	b := f.hold("dana@example.com", noon)
	eq(t, b.State, store.Held)
	eq(t, must(f.s.Mark(ctx, b.ID))(t).State, store.Held)
	states := func() []string {
		t.Helper()
		marked := must(f.s.Marked(ctx))(t)
		eq(t, len(marked), 1)
		return []string{f.byID(b.ID).State, must(f.s.ByLink(ctx, b.Link))(t).State, f.occupies(noon).State, marked[0].State}
	}
	f.set(time.Date(2030, 3, 4, 14, 59, 59, 0, time.UTC))
	eq(t, states(), []string{"held", "held", "held", "held"})
	f.set(time.Date(2030, 3, 4, 15, 0, 0, 0, time.UTC))
	eq(t, states(), []string{"expired", "expired", "expired", "expired"})
	eq(t, must(f.s.Mark(ctx, b.ID))(t).State, store.Expired)
	eq(t, must(f.s.Schedule(ctx, b.ID))(t).State, store.Expired)
	for _, byOwner := range []bool{false, true} {
		refused, err := f.s.Cancel(ctx, b.ID, byOwner)
		errIs(t, err, store.ErrNotCancellable)
		eq(t, refused.State, store.Expired)
	}
	// Put away by the next hold, it reads the same.
	f.hold("next@example.com", noon.Add(time.Hour))
	eq(t, f.byID(b.ID).State, store.Expired)
	// The end of a hold is nothing to a booking that is no longer held.
	c := f.call("call@example.com", noon.Add(2*time.Hour))
	x := f.hold("gone@example.com", noon.Add(3*time.Hour))
	must(f.s.Cancel(ctx, x.ID, false))(t)
	f.set(noon.Add(24 * time.Hour))
	eq(t, f.byID(c.ID).State, store.Scheduled)
	eq(t, f.byID(x.ID).State, store.Cancelled)
}

// R-H98J-141Z
func TestOpenAndClose(t *testing.T) {
	f := newFixture(t)
	a, b, c := noon, noon.Add(time.Hour), noon.Add(2*time.Hour)
	eq(t, must(f.s.Open(ctx, []time.Time{b, a}))(t), 2)
	eq(t, must(f.s.Open(ctx, []time.Time{a, c, c.In(time.FixedZone("east", 3600))}))(t), 1)
	eq(t, must(f.s.Open(ctx, nil))(t), 0)
	f.reopen()
	eq(t, must(f.s.Hours(ctx, a))(t), []store.Hour{{Start: a, Opened: true}, {Start: b, Opened: true}, {Start: c, Opened: true}})
	held := must(f.s.Hold(ctx, request("dana@example.com", a)))(t)
	eq(t, must(f.s.Close(ctx, []time.Time{a, c, noon.Add(9 * time.Hour)}))(t), 2)
	eq(t, must(f.s.Close(ctx, []time.Time{a, c}))(t), 0)
	eq(t, must(f.s.Hours(ctx, a))(t), []store.Hour{{Start: a, Booking: &held}, {Start: b, Opened: true}})
	eq(t, f.byID(held.ID), held)
}

// R-HAGF-EVSO
func TestHours(t *testing.T) {
	f := newFixture(t)
	eq(t, len(must(f.s.Hours(ctx, noon))(t)), 0)
	at := func(n int) time.Time { return noon.Add(time.Duration(n) * time.Hour) }
	f.opened(at(5), at(0), at(-1))
	held := f.hold("held@example.com", at(3))
	called := f.call("called@example.com", at(1))
	cancelled := f.hold("cancelled@example.com", at(2))
	must(f.s.Mark(ctx, cancelled.ID))(t)
	must(f.s.Schedule(ctx, cancelled.ID))(t)
	cancelled = must(f.s.Cancel(ctx, cancelled.ID, true))(t)
	bare := f.hold("bare@example.com", at(4))
	must(f.s.Cancel(ctx, bare.ID, false))(t)
	must(f.s.Close(ctx, []time.Time{at(1), at(2), at(4)}))(t)
	want := []store.Hour{
		{Start: at(0), Opened: true},
		{Start: at(1), Booking: &called},
		{Start: at(2), Booking: &cancelled},
		{Start: at(3), Opened: true, Booking: &held},
		{Start: at(5), Opened: true},
	}
	eq(t, must(f.s.Hours(ctx, noon))(t), want)
	eq(t, must(f.s.Hours(ctx, at(3)))(t), want[3:])
	eq(t, must(f.s.Hours(ctx, at(3).Add(time.Nanosecond)))(t), want[4:])
	eq(t, want[2].Booking.State, store.Cancelled)

	// Unmarking frees the cancelled hour; the hold's end frees its own.
	ok(t, f.s.Unmark(ctx, cancelled.ID))
	f.set(held.HoldEnds)
	eq(t, must(f.s.Hours(ctx, noon))(t), []store.Hour{want[0], want[1], {Start: at(3), Opened: true}, want[4]})
	// A call that has started occupies its hour still.
	f.set(at(1))
	eq(t, f.occupies(at(1)), &called)
}

// R-HAGF-EVSO: of several bookings on an hour the standing one occupies it,
// and then the latest that may have an event.
func TestHoursOccupiedByTheLatest(t *testing.T) {
	f := newFixture(t)
	first := f.hold("one@example.com", noon)
	must(f.s.Mark(ctx, first.ID))(t)
	marked := []store.Booking{first}
	last := first
	for range 6 {
		f.advance(time.Minute)
		r := request("one@example.com", noon)
		r.Fix = last.Link
		last = must(f.s.Hold(ctx, r))(t)
		eq(t, f.occupies(noon), &last)
		last = must(f.s.Mark(ctx, last.ID))(t)
		marked = append(marked, last)
	}
	f.set(last.HoldEnds)
	for i := len(marked) - 1; i >= 0; i-- {
		got := f.occupies(noon)
		if got == nil {
			t.Fatalf("hour is free with %d events left", i+1)
		}
		eq(t, got.ID, marked[i].ID)
		ok(t, f.s.Unmark(ctx, marked[i].ID))
	}
	eq(t, f.occupies(noon), nil)
}

// R-HBOB-SNJD
func TestAdmitRequests(t *testing.T) {
	f := newFixture(t, 5, 100, 100)
	start := f.clock()
	for range 5 {
		ok(t, f.s.Admit(ctx, "192.0.2.1"))
		f.advance(time.Minute)
	}
	f.reopen()
	errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)
	ok(t, f.s.Admit(ctx, "192.0.2.2"))
	f.set(start.Add(time.Hour - time.Millisecond))
	errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)
	// The refused ones were not counted: only the first has aged out.
	f.set(start.Add(time.Hour))
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
	errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)
}

// R-HBOB-SNJD: counts past their window are gone, not only passed over, so a
// clock set back does not find them, whether the Admit that met them was
// refused or not.
func TestAdmitRemovesOldCounts(t *testing.T) {
	f := newFixture(t, 1, 100, 1)
	start := f.clock()
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
	f.set(start.Add(store.RequestWindow))
	ok(t, f.s.Admit(ctx, "192.0.2.2"))
	f.set(start.Add(time.Minute))
	ok(t, f.s.Admit(ctx, "192.0.2.1"))

	f.hold("dana@example.com", noon)
	f.set(start.Add(time.Minute + store.RequestWindow))
	errIs(t, f.s.Admit(ctx, "192.0.2.3"), store.ErrLimit)
	f.set(start.Add(time.Minute + store.EmailWindow))
	ok(t, f.s.Admit(ctx, "192.0.2.3"))
	f.set(start.Add(2 * time.Minute))
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
}

// R-65PI-Q0I9: what Forget left is told by a clock set back to when all of it
// still counted.
func TestForget(t *testing.T) {
	f := newFixture(t, 1, 100, 100)
	start := f.clock()
	addresses := []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"}
	left := func(want ...string) {
		t.Helper()
		f.set(start.Add(2 * time.Millisecond))
		for _, address := range addresses {
			// One that is gone is admitted, which counts it anew.
			var err error
			if slices.Contains(want, address) {
				err = store.ErrLimit
			}
			errIs(t, f.s.Admit(ctx, address), err)
		}
	}
	for i, address := range addresses {
		f.set(start.Add(time.Duration(i) * time.Millisecond))
		ok(t, f.s.Admit(ctx, address))
	}
	f.set(start.Add(store.RequestWindow - time.Millisecond))
	ok(t, f.s.Forget(ctx))
	left(addresses...)
	f.set(start.Add(store.RequestWindow + time.Millisecond))
	ok(t, f.s.Forget(ctx))
	left("192.0.2.3")
}

// R-65PI-Q0I9
func TestForgetEmails(t *testing.T) {
	f := newFixture(t, 100, 100, 2)
	start := f.clock()
	f.hold("one@example.com", noon)
	f.advance(time.Millisecond)
	f.hold("two@example.com", noon.Add(time.Hour))
	f.set(start.Add(store.EmailWindow - time.Millisecond))
	ok(t, f.s.Forget(ctx))
	f.set(start.Add(time.Minute))
	errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)
	f.set(start.Add(store.EmailWindow))
	ok(t, f.s.Forget(ctx))
	// The first is gone and the second is not: one more reaches the limit.
	f.set(start.Add(time.Minute))
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
	f.hold("three@example.com", noon.Add(2*time.Hour))
	errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)
}

// R-HBOB-SNJD
func TestAdmitEmails(t *testing.T) {
	f := newFixture(t, 1, 100, 2)
	f.hold("one@example.com", noon)
	f.advance(time.Minute)
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
	f.hold("two@example.com", noon.Add(time.Hour))
	errIs(t, f.s.Admit(ctx, "192.0.2.2"), store.ErrLimit)
	f.advance(store.EmailWindow - time.Minute - time.Millisecond)
	errIs(t, f.s.Admit(ctx, "192.0.2.2"), store.ErrLimit)
	f.advance(time.Millisecond)
	ok(t, f.s.Admit(ctx, "192.0.2.2"))
}

// R-HCW8-6FA2: each refusal comes before those after it.
func TestHoldOrderOfRefusals(t *testing.T) {
	f := newFixture(t, 100, 2, 4)
	free := noon.Add(5 * time.Hour)
	f.opened(free)
	dana := f.hold("dana@example.com", noon)
	hold := func(email string, start time.Time) error {
		_, err := f.s.Hold(ctx, request(email, start))
		return err
	}
	unopened := noon.Add(7 * time.Hour)
	errIs(t, hold("new@example.com", unopened), store.ErrTaken)
	f.hold("two@example.com", noon.Add(time.Hour))
	// Two holds stand: the address comes before their limit, and that before the hour.
	errIs(t, hold(" DANA@example.com ", unopened), store.ErrAlready)
	errIs(t, hold("new@example.com", unopened), store.ErrLimit)
	errIs(t, hold("new@example.com", free), store.ErrLimit)
	// The fourth email reaches the day's limit, which comes before everything.
	errIs(t, hold("dana@example.com", free), store.ErrAlready)
	errIs(t, hold("dana@example.com", free), store.ErrLimit)
	// Only standing holds count: once they end, and a day later, there is room.
	f.set(dana.HoldEnds)
	errIs(t, hold("dana@example.com", free), store.ErrLimit)
	f.set(dana.HoldEnds.Add(-store.HoldFor + store.EmailWindow))
	ok(t, hold("dana@example.com", free))
}

// R-HCW8-6FA2
func TestHoldLimitCountsOnlyHolds(t *testing.T) {
	f := newFixture(t, 100, 1, 100)
	f.call("one@example.com", noon)
	b := f.hold("two@example.com", noon.Add(time.Hour))
	f.opened(noon.Add(2 * time.Hour))
	r := request("three@example.com", noon.Add(2*time.Hour))
	_, err := f.s.Hold(ctx, r)
	errIs(t, err, store.ErrLimit)
	// The hold a request replaces is not one of the others.
	r.Fix = b.Link
	c := must(f.s.Hold(ctx, r))(t)
	f.set(c.HoldEnds)
	must(f.s.Hold(ctx, request("four@example.com", noon.Add(2*time.Hour))))(t)
}

// R-HCW8-6FA2
func TestHoldAddress(t *testing.T) {
	f := newFixture(t)
	called := f.call("Dana@example.com", noon)
	later := noon.Add(100 * time.Hour)
	f.opened(later)
	r := request("dana@EXAMPLE.com", later)
	_, err := f.s.Hold(ctx, r)
	errIs(t, err, store.ErrAlready)
	// A link that names no hold that stands is as none.
	for _, fix := range []string{called.Link, "nothing", called.ID} {
		r.Fix = fix
		_, err = f.s.Hold(ctx, r)
		errIs(t, err, store.ErrAlready)
	}
	f.set(noon.Add(-time.Millisecond))
	_, err = f.s.Hold(ctx, r)
	errIs(t, err, store.ErrAlready)
	f.set(noon)
	must(f.s.Hold(ctx, r))(t)
	// A correction by one person does not free the address of another.
	other := f.hold("other@example.com", later.Add(time.Hour))
	f.opened(later.Add(2 * time.Hour))
	r = request("dana@example.com", later.Add(2*time.Hour))
	r.Fix = other.Link
	_, err = f.s.Hold(ctx, r)
	errIs(t, err, store.ErrAlready)
	eq(t, f.byID(other.ID), other)
}

// R-HCW8-6FA2
func TestHoldHour(t *testing.T) {
	f := newFixture(t)
	taken := func(email string, start time.Time) {
		t.Helper()
		_, err := f.s.Hold(ctx, request(email, start))
		errIs(t, err, store.ErrTaken)
	}
	taken("a@example.com", noon) // Not opened.
	f.opened(noon)
	f.set(noon.Add(-store.Notice))
	taken("a@example.com", noon)
	f.advance(-time.Millisecond)
	a := must(f.s.Hold(ctx, request("a@example.com", noon)))(t)
	taken("b@example.com", noon)
	must(f.s.Schedule(ctx, a.ID))(t)
	taken("b@example.com", noon)

	// A cancelled or ended booking keeps the hour while it is marked.
	later := noon.Add(24 * time.Hour)
	c := f.hold("c@example.com", later)
	must(f.s.Mark(ctx, c.ID))(t)
	must(f.s.Cancel(ctx, c.ID, false))(t)
	taken("b@example.com", later)
	ok(t, f.s.Unmark(ctx, c.ID))
	b := must(f.s.Hold(ctx, request("b@example.com", later)))(t)
	must(f.s.Mark(ctx, b.ID))(t)
	f.set(b.HoldEnds)
	taken("d@example.com", later)
	// Nor does the link of an ended hold open it.
	r := request("d@example.com", later)
	r.Fix = b.Link
	_, err := f.s.Hold(ctx, r)
	errIs(t, err, store.ErrTaken)
	ok(t, f.s.Unmark(ctx, b.ID))
	must(f.s.Hold(ctx, r))(t)
	eq(t, f.byID(b.ID).State, store.Expired)
}

// R-HE44-K70R
func TestHoldSucceeds(t *testing.T) {
	f := newFixture(t, 100, 100, 2)
	f.opened(noon)
	r := request("Dana@example.com", noon)
	b := must(f.s.Hold(ctx, r))(t)
	eq(t, b, store.Booking{ID: b.ID, Link: b.Link, Start: noon, State: store.Held, HoldEnds: f.clock().Add(2 * time.Hour),
		Name: r.Name, Email: r.Email, Phone: r.Phone, Note: r.Note, Zone: r.Zone})
	f.reopen()
	eq(t, f.byID(b.ID), b)
	eq(t, f.drain(), []queued{{store.MailConfirm, b.ID}})

	// A correction, here of the address alone, replaces the hold in place.
	must(f.s.Mark(ctx, b.ID))(t)
	r = request("dana.b@example.com", noon)
	r.Fix = b.Link
	c := must(f.s.Hold(ctx, r))(t)
	eq(t, c.Event, false)
	eq(t, f.byID(b.ID).State, store.Cancelled)
	eq(t, f.byID(b.ID).Event, true)
	eq(t, f.occupies(noon), &c)
	eq(t, f.drain(), []queued{{store.MailConfirm, c.ID}})
	// Each of the two counted one email, so the limit of two is reached.
	_, err := f.s.Hold(ctx, r)
	errIs(t, err, store.ErrLimit)
}

// R-HE44-K70R
func TestHoldRefused(t *testing.T) {
	f := newFixture(t, 100, 2, 3)
	free := noon.Add(5 * time.Hour)
	f.opened(free)
	first := f.hold("dana@example.com", noon)
	f.drain()
	correct := func(email string, start time.Time, want error) {
		t.Helper()
		r := request(email, start)
		r.Fix = first.Link
		_, err := f.s.Hold(ctx, r)
		errIs(t, err, want)
		eq(t, f.byID(first.ID), first)
		eq(t, f.occupies(noon), &first)
		eq(t, f.occupies(free), nil)
	}
	// Refused for the hour: nothing queued, and nothing counted as the end shows.
	correct("dana@example.com", noon.Add(9*time.Hour), store.ErrTaken)
	eq(t, f.drain(), []queued{})
	other := f.hold("other@example.com", noon.Add(time.Hour))
	f.drain()
	_, err := f.s.Hold(ctx, request("new@example.com", free))
	errIs(t, err, store.ErrLimit)
	eq(t, f.drain(), []queued{})
	// Refused for the address: that email names the booking it has, and counts.
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
	correct("Other@example.com", free, store.ErrAlready)
	eq(t, f.byID(other.ID), other)
	eq(t, f.drain(), []queued{{store.MailAlready, other.ID}})
	errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)
	// Refused by a limit, a correction leaves the first hold standing.
	correct("dana.b@example.com", free, store.ErrLimit)
	eq(t, f.drain(), []queued{})
}

// together runs two calls at the same time and returns their errors.
func together(calls ...func() error) []error {
	errs := make([]error, len(calls))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, call := range calls {
		wg.Go(func() {
			<-start
			errs[i] = call()
		})
	}
	close(start)
	wg.Wait()
	return errs
}

// R-HGJX-BQI5
func TestTwoHoldsAtOnce(t *testing.T) {
	f := newFixture(t)
	for n := range 20 {
		start := noon.Add(time.Duration(n) * time.Hour)
		f.opened(start)
		var got [2]store.Booking
		hold := func(i int, email string) func() error {
			r := request(fmt.Sprint(n, email), start)
			return func() (err error) { got[i], err = f.s.Hold(ctx, r); return err }
		}
		errs := together(hold(0, "one@example.com"), hold(1, "two@example.com"))
		won := 0
		if errs[0] != nil {
			won = 1
		}
		ok(t, errs[won])
		errIs(t, errs[1-won], store.ErrTaken)
		eq(t, f.occupies(start), &got[won])
		eq(t, f.drain(), []queued{{store.MailConfirm, got[won].ID}})
	}
}

// R-HGJX-BQI5
func TestHoldAfterAnEndedOne(t *testing.T) {
	f := newFixture(t)
	first := f.hold("dana@example.com", noon)
	f.set(first.HoldEnds)
	// The hour of an ended hold is anyone's, its own holder's too.
	second := must(f.s.Hold(ctx, request("dana@example.com", noon)))(t)
	eq(t, f.occupies(noon), &second)
	must(f.s.Schedule(ctx, second.ID))(t)
	f.set(noon)
	third := f.hold("dana@example.com", noon.Add(72*time.Hour))
	eq(t, third.State, store.Held)
	eq(t, f.byID(second.ID).State, store.Scheduled)
}

// R-HHRT-PI8U
func TestIDsAndLinks(t *testing.T) {
	f := newFixture(t)
	b := f.hold("dana@example.com", noon)
	drawn := make([]byte, 32)
	must(io.ReadFull(&sequence{}, drawn))(t)
	eq(t, b.ID, strings.ToLower(base32.HexEncoding.WithPadding(base32.NoPadding).EncodeToString(drawn[:16])))
	eq(t, b.Link, strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(drawn[16:])))
	eq(t, []int{len(b.ID), len(b.Link)}, []int{26, 26})
	eq(t, strings.Trim(b.ID, "0123456789abcdefghijklmnopqrstuv"), "")
	eq(t, strings.Trim(b.Link, "abcdefghijklmnopqrstuvwxyz234567"), "")

	calls := []func() error{}
	for n := range 16 {
		start := noon.Add(time.Duration(n+1) * time.Hour)
		f.opened(start)
		r := request(fmt.Sprintf("%d@example.com", n), start)
		calls = append(calls, func() error { _, err := f.s.Hold(ctx, r); return err })
	}
	for _, err := range together(calls...) {
		ok(t, err)
	}
	eq(t, f.rand.overlap.Load(), false)
}

// R-HIZQ-39ZJ
func TestFind(t *testing.T) {
	f := newFixture(t)
	a, b := f.hold("a@example.com", noon), f.hold("b@example.com", noon.Add(time.Hour))
	for _, want := range []store.Booking{a, b} {
		eq(t, must(f.s.ByLink(ctx, want.Link))(t), want)
		eq(t, must(f.s.ByID(ctx, want.ID))(t), want)
		for _, link := range []string{"", want.ID, strings.ToUpper(want.Link), want.Link[:25], want.Link + " ", "%"} {
			_, err := f.s.ByLink(ctx, link)
			errIs(t, err, store.ErrNotFound)
		}
		for _, id := range []string{"", want.Link, strings.ToUpper(want.ID), want.ID[:25], want.ID + " ", "%"} {
			_, err := f.s.ByID(ctx, id)
			errIs(t, err, store.ErrNotFound)
		}
	}
}

// R-HK7M-H1Q8
func TestMarkAndUnmark(t *testing.T) {
	f := newFixture(t)
	b := f.hold("dana@example.com", noon)
	want := b
	want.Event = true
	eq(t, must(f.s.Mark(ctx, b.ID))(t), want)
	eq(t, must(f.s.Mark(ctx, b.ID))(t), want)
	f.reopen()
	eq(t, f.byID(b.ID), want)
	ok(t, f.s.Unmark(ctx, b.ID))
	eq(t, f.byID(b.ID), b)

	unchanged := func(b store.Booking) {
		t.Helper()
		eq(t, must(f.s.Mark(ctx, b.ID))(t), b)
		eq(t, f.byID(b.ID), b)
	}
	unchanged(f.call("call@example.com", noon.Add(time.Hour)))
	x := f.hold("gone@example.com", noon.Add(2*time.Hour))
	unchanged(must(f.s.Cancel(ctx, x.ID, false))(t))
	f.set(b.HoldEnds)
	b.State = store.Expired
	unchanged(b)
}

// R-HLFI-UTGX
func TestSchedule(t *testing.T) {
	f := newFixture(t)
	b := f.hold("dana@example.com", noon)
	must(f.s.Mark(ctx, b.ID))(t)
	f.drain()
	want := b
	want.State, want.Event = store.Scheduled, true
	eq(t, must(f.s.Schedule(ctx, b.ID))(t), want)
	eq(t, must(f.s.Schedule(ctx, b.ID))(t), want)
	f.reopen()
	eq(t, f.byID(b.ID), want)
	eq(t, f.drain(), []queued{{store.MailOwnerScheduled, b.ID}})

	x := f.hold("gone@example.com", noon.Add(time.Hour))
	x = must(f.s.Cancel(ctx, x.ID, false))(t)
	late := f.hold("late@example.com", noon.Add(2*time.Hour))
	f.drain()
	f.set(late.HoldEnds)
	late.State = store.Expired
	for _, b := range []store.Booking{x, late} {
		eq(t, must(f.s.Schedule(ctx, b.ID))(t), b)
		eq(t, f.byID(b.ID), b)
	}
	eq(t, f.drain(), []queued{})
	for _, call := range []func(context.Context, string) (store.Booking, error){f.s.Mark, f.s.Schedule} {
		_, err := call(ctx, "unknown")
		errIs(t, err, store.ErrNotFound)
	}

	// Two at the same time queue one email.
	both := f.hold("both@example.com", noon.Add(3*time.Hour))
	f.drain()
	schedule := func() error { _, err := f.s.Schedule(ctx, both.ID); return err }
	for _, err := range together(schedule, schedule) {
		ok(t, err)
	}
	eq(t, f.drain(), []queued{{store.MailOwnerScheduled, both.ID}})
}

// R-HMNF-8L7M
func TestCancel(t *testing.T) {
	f := newFixture(t)
	refused := func(b store.Booking, byOwner bool) {
		t.Helper()
		got, err := f.s.Cancel(ctx, b.ID, byOwner)
		errIs(t, err, store.ErrNotCancellable)
		eq(t, got, b)
		eq(t, f.byID(b.ID), b)
		eq(t, f.drain(), []queued{})
	}
	held := must(f.s.Mark(ctx, f.hold("dana@example.com", noon).ID))(t)
	f.drain()
	refused(held, true)
	held.State = store.Cancelled
	eq(t, must(f.s.Cancel(ctx, held.ID, false))(t), held)
	f.reopen()
	eq(t, f.byID(held.ID), held)
	eq(t, f.drain(), []queued{})
	refused(held, false)
	refused(held, true)

	for i, want := range [][]string{{store.MailOwnerCancelled}, {store.MailOwnerCancelled, store.MailCancelled}} {
		b := f.call("dana@example.com", noon.Add(time.Duration(i+1)*time.Hour))
		f.drain()
		f.set(b.Start.Add(-time.Millisecond))
		b.State = store.Cancelled
		eq(t, must(f.s.Cancel(ctx, b.ID, i == 1))(t), b)
		eq(t, f.byID(b.ID), b)
		got := map[queued]int{}
		for _, m := range f.drain() {
			got[m]++
		}
		all := map[queued]int{}
		for _, kind := range want {
			all[queued{kind, b.ID}]++
		}
		eq(t, got, all)
		refused(b, i == 1)
		f.set(time.Date(2030, 3, 4, 13, 0, 0, 0, time.UTC))
	}

	started := f.call("started@example.com", noon.Add(9*time.Hour))
	f.drain()
	f.set(started.Start)
	refused(started, false)
	refused(started, true)
	for _, byOwner := range []bool{false, true} {
		_, err := f.s.Cancel(ctx, "unknown", byOwner)
		errIs(t, err, store.ErrNotFound)
	}
}

// R-HNVB-MCYB
func TestMarked(t *testing.T) {
	f := newFixture(t)
	eq(t, len(must(f.s.Marked(ctx))(t)), 0)
	mark := func(email string, start time.Time) store.Booking {
		t.Helper()
		return must(f.s.Mark(ctx, f.hold(email, start).ID))(t)
	}
	d := mark("d@example.com", noon.Add(4*time.Hour))
	c := mark("c@example.com", noon.Add(3*time.Hour))
	a := mark("a@example.com", noon)
	b := mark("b@example.com", noon.Add(2*time.Hour))
	f.hold("unmarked@example.com", noon.Add(time.Hour))
	a = must(f.s.Schedule(ctx, a.ID))(t)
	b = must(f.s.Cancel(ctx, b.ID, false))(t)
	c = must(f.s.Schedule(ctx, c.ID))(t)
	eq(t, must(f.s.Marked(ctx))(t), []store.Booking{a, b, c, d})
	ok(t, f.s.Unmark(ctx, c.ID))
	d.State = store.Expired
	f.set(noon.Add(-time.Millisecond))
	eq(t, must(f.s.Marked(ctx))(t), []store.Booking{a, b, d})
	f.set(noon)
	eq(t, must(f.s.Marked(ctx))(t), []store.Booking{b, d})
}

// R-HP38-04P0
func TestRemind(t *testing.T) {
	f := newFixture(t)
	held := f.hold("held@example.com", noon.Add(time.Hour))
	called := f.call("called@example.com", noon)
	started := f.call("started@example.com", noon.Add(-time.Hour))
	cancelled := f.call("cancelled@example.com", noon.Add(2*time.Hour))
	must(f.s.Cancel(ctx, cancelled.ID, true))(t)
	f.drain()
	eq(t, must(f.s.Remind(ctx, held.ID))(t), false)
	f.set(started.Start)
	for _, id := range []string{held.ID, started.ID, cancelled.ID, "unknown"} {
		eq(t, must(f.s.Remind(ctx, id))(t), false)
	}
	eq(t, f.drain(), []queued{})
	eq(t, must(f.s.Remind(ctx, called.ID))(t), true)
	eq(t, f.byID(called.ID), called)
	f.reopen()
	eq(t, must(f.s.Remind(ctx, called.ID))(t), false)
	eq(t, f.drain(), []queued{{store.MailReminder, called.ID}})
}

// R-HQB4-DWFP
func TestMailOrder(t *testing.T) {
	f := newFixture(t)
	next := func() store.Mail {
		t.Helper()
		m, found, err := f.s.NextMail(ctx)
		ok(t, err)
		eq(t, found, true)
		return m
	}
	none := func() {
		t.Helper()
		m, found, err := f.s.NextMail(ctx)
		ok(t, err)
		eq(t, found, false)
		eq(t, m, store.Mail{})
	}
	none()
	a := f.hold("a@example.com", noon)
	b := f.hold("b@example.com", noon.Add(time.Hour))
	first := next()
	eq(t, first, store.Mail{ID: first.ID, Kind: store.MailConfirm, Booking: a.ID})
	eq(t, next(), first)
	ok(t, f.s.MailFailed(ctx, first.ID)) // Due in two minutes.
	second := next()
	eq(t, second.Booking, b.ID)
	eq(t, second.ID > first.ID, true)
	f.advance(3 * time.Minute)
	c := f.hold("c@example.com", noon.Add(2*time.Hour))
	// Due times: b at 0, a at 2 minutes, c at 3.
	for _, want := range []store.Booking{b, a, c} {
		m := next()
		eq(t, m.Booking, want.ID)
		ok(t, f.s.MailDone(ctx, m.ID))
	}
	none()
}

// R-HQB4-DWFP
func TestMailFailures(t *testing.T) {
	f := newFixture(t)
	b := f.hold("dana@example.com", noon)
	m, _, err := f.s.NextMail(ctx)
	ok(t, err)
	for i, minutes := range []int{2, 4, 8, 16, 32, 60, 60, 60} {
		ok(t, f.s.MailFailed(ctx, m.ID))
		f.reopen()
		f.advance(time.Duration(minutes)*time.Minute - time.Millisecond)
		_, found, err := f.s.NextMail(ctx)
		ok(t, err)
		eq(t, found, false)
		f.advance(time.Millisecond)
		got, _, err := f.s.NextMail(ctx)
		ok(t, err)
		eq(t, got, store.Mail{ID: m.ID, Kind: store.MailConfirm, Booking: b.ID, Attempts: i + 1})
	}
}

// R-HRJ0-RO6E
func TestLimitsStopNothingElse(t *testing.T) {
	f := newFixture(t, 1, 3, 3)
	a, b, c := f.hold("a@example.com", noon), f.hold("b@example.com", noon.Add(time.Hour)), f.hold("c@example.com", noon.Add(2*time.Hour))
	errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)
	f.drain()
	must(f.s.Mark(ctx, a.ID))(t)
	must(f.s.Schedule(ctx, a.ID))(t)
	must(f.s.Schedule(ctx, b.ID))(t)
	eq(t, must(f.s.Remind(ctx, a.ID))(t), true)
	must(f.s.Cancel(ctx, a.ID, true))(t)
	must(f.s.Cancel(ctx, c.ID, false))(t)
	got := map[queued]int{}
	for _, m := range f.drain() {
		got[m]++
	}
	eq(t, got, map[queued]int{
		{store.MailOwnerScheduled, a.ID}: 1, {store.MailOwnerScheduled, b.ID}: 1, {store.MailReminder, a.ID}: 1,
		{store.MailOwnerCancelled, a.ID}: 1, {store.MailCancelled, a.ID}: 1,
	})
	// A day after the three confirmations, none of those five counts, nor
	// does any other call: a request and three more emails go through.
	f.advance(store.EmailWindow)
	d := f.hold("d@example.com", noon.Add(3*time.Hour))
	f.hold("e@example.com", noon.Add(4*time.Hour))
	must(f.s.Schedule(ctx, d.ID))(t)
	must(f.s.Remind(ctx, d.ID))(t)
	must(f.s.Cancel(ctx, d.ID, true))(t)
	must(f.s.ByLink(ctx, d.Link))(t)
	must(f.s.ByID(ctx, d.ID))(t)
	must(f.s.Hours(ctx, noon))(t)
	must(f.s.Marked(ctx))(t)
	ok(t, f.s.Unmark(ctx, d.ID))
	m, _, err := f.s.NextMail(ctx)
	ok(t, err)
	ok(t, f.s.MailFailed(ctx, m.ID))
	ok(t, f.s.MailDone(ctx, m.ID))
	must(f.s.Close(ctx, []time.Time{noon}))(t)
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
	f.hold("f@example.com", noon.Add(5*time.Hour))
	errIs(t, f.s.Admit(ctx, "192.0.2.2"), store.ErrLimit)
}

// R-NNUS-JXUF: one course through every method. Its every answer is the same
// whatever step the schema changes after, as when a release takes over the
// database of the one before.
func TestRecordsOutliveTheChangeOfSchema(t *testing.T) {
	first := fstest.MapFS{"0001_scheduler.sql": {Data: must(fs.ReadFile(scheduler.Migrations(), "0001_scheduler.sql"))(t)}}
	// course returns every step's answers. The schema changes after the step
	// numbered change, and never when it is 0.
	course := func(t *testing.T, change int, statements ...string) [][]any {
		f := newFixtureOver(t, first, 2, 3, 4)
		for _, q := range statements {
			ok(t, f.write(q))
		}
		var said [][]any
		say := func(v ...any) {
			if said = append(said, v); len(said) == change {
				f.migrations = scheduler.Migrations()
				f.reopen()
			}
		}
		for range 3 {
			say(f.s.Admit(ctx, "192.0.2.1"))
		}
		f.advance(store.RequestWindow)
		say(f.s.Forget(ctx))
		say(f.s.Admit(ctx, "192.0.2.1"))
		say(f.s.Open(ctx, []time.Time{noon, noon.Add(time.Hour), noon.Add(2 * time.Hour), noon.Add(3 * time.Hour)}))
		say(f.s.Close(ctx, []time.Time{noon.Add(3 * time.Hour)}))
		a, err := f.s.Hold(ctx, request("owner@example.com", noon))
		say(a, err)
		say(f.s.Hold(ctx, request("owner@example.com", noon.Add(time.Hour))))
		say(f.s.Hold(ctx, request("b@example.com", noon)))
		b, err := f.s.Hold(ctx, request("b@example.com", noon.Add(time.Hour)))
		say(b, err)
		say(f.s.ByLink(ctx, a.Link))
		say(f.s.ByID(ctx, a.ID))
		say(f.s.ByID(ctx, "unknown"))
		say(f.s.Mark(ctx, a.ID))
		say(f.s.Schedule(ctx, a.ID))
		// Someone with a call gets no other, and this is the last email of the
		// day that a visitor can cause, so the next one is refused for that.
		say(f.s.Hold(ctx, request("owner@example.com", noon.Add(2*time.Hour))))
		say(f.s.Hold(ctx, request("c@example.com", noon.Add(2*time.Hour))))
		say(f.s.Mark(ctx, b.ID))
		say(f.s.Remind(ctx, a.ID))
		say(f.s.Remind(ctx, a.ID))
		say(f.s.Cancel(ctx, b.ID, true))
		say(f.s.Cancel(ctx, b.ID, false))
		say(f.s.Marked(ctx))
		say(f.s.Unmark(ctx, b.ID))
		say(f.s.Marked(ctx))
		say(f.s.Cancel(ctx, a.ID, true))
		say(f.s.Hours(ctx, noon))
		m, found, err := f.s.NextMail(ctx)
		say(m, found, err)
		say(f.s.MailFailed(ctx, m.ID))
		for found {
			m, found, err = f.s.NextMail(ctx)
			say(m, found, err)
			say(f.s.MailDone(ctx, m.ID))
		}
		f.advance(2*time.Minute - time.Millisecond)
		say(f.s.NextMail(ctx))
		f.advance(time.Millisecond)
		say(f.s.NextMail(ctx))
		return said
	}
	want := course(t, 0)
	for name, statements := range map[string][]string{
		"no rows":   nil,
		"with rows": {"INSERT INTO accounts (email, user_id) VALUES ('owner@example.com', 'u-1'), ('b@example.com', 'u-2')"},
	} {
		t.Run(name, func(t *testing.T) {
			for change := range len(want) {
				eq(t, course(t, change+1, statements...), want)
			}
		})
	}
}

// R-H98J-141Z R-HE44-K70R R-HLFI-UTGX R-HMNF-8L7M R-HP38-04P0: the database
// starts to refuse transactions while a change is being made. One made in one
// transaction is there whole or not at all, and says which.
func TestChangesAreWhole(t *testing.T) {
	hours := []time.Time{noon, noon.Add(time.Hour), noon.Add(2 * time.Hour)}
	open := func(f *fixture) int {
		f.t.Helper()
		n := 0
		for _, h := range must(f.s.Hours(ctx, noon))(f.t) {
			if h.Opened {
				n++
			}
		}
		return n
	}
	// Each case prepares a store and returns the change and a check of what is
	// left, given whether the change says it was made.
	for name, prepare := range map[string]func(f *fixture) (func() error, func(made bool)){
		"open": func(f *fixture) (func() error, func(bool)) {
			return func() error { _, err := f.s.Open(ctx, hours); return err },
				func(made bool) { eq(f.t, open(f), map[bool]int{true: 3, false: 0}[made]) }
		},
		"close": func(f *fixture) (func() error, func(bool)) {
			f.opened(hours...)
			return func() error { _, err := f.s.Close(ctx, hours); return err },
				func(made bool) { eq(f.t, open(f), map[bool]int{true: 0, false: 3}[made]) }
		},
		"hold": func(f *fixture) (func() error, func(bool)) {
			first := f.hold("dana@example.com", noon)
			f.opened(hours...)
			f.drain()
			r := request("dana.b@example.com", hours[1])
			r.Fix = first.Link
			return func() error { _, err := f.s.Hold(ctx, r); return err }, func(made bool) {
				if !made {
					eq(f.t, f.byID(first.ID), first)
					eq(f.t, f.occupies(hours[1]), nil)
					eq(f.t, f.drain(), []queued{})
					return
				}
				eq(f.t, f.byID(first.ID).State, store.Cancelled)
				b := f.occupies(hours[1])
				if b == nil {
					f.t.Fatal("the hold is missing")
				}
				eq(f.t, f.drain(), []queued{{store.MailConfirm, b.ID}})
			}
		},
		"schedule": func(f *fixture) (func() error, func(bool)) {
			b := f.hold("dana@example.com", noon)
			f.drain()
			return func() error { _, err := f.s.Schedule(ctx, b.ID); return err }, func(made bool) {
				state, mails := store.Held, []queued{}
				if made {
					state, mails = store.Scheduled, []queued{{store.MailOwnerScheduled, b.ID}}
				}
				eq(f.t, f.byID(b.ID).State, state)
				eq(f.t, f.drain(), mails)
			}
		},
		"cancel": func(f *fixture) (func() error, func(bool)) {
			b := f.call("dana@example.com", noon)
			f.drain()
			return func() error { _, err := f.s.Cancel(ctx, b.ID, true); return err }, func(made bool) {
				state, mails := store.Scheduled, map[queued]bool{}
				if made {
					state, mails = store.Cancelled, map[queued]bool{{store.MailOwnerCancelled, b.ID}: true, {store.MailCancelled, b.ID}: true}
				}
				eq(f.t, f.byID(b.ID).State, state)
				got := map[queued]bool{}
				for _, m := range f.drain() {
					got[m] = true
				}
				eq(f.t, got, mails)
			}
		},
		"remind": func(f *fixture) (func() error, func(bool)) {
			b := f.call("dana@example.com", noon)
			f.drain()
			return func() error { _, err := f.s.Remind(ctx, b.ID); return err }, func(made bool) {
				mails := []queued{}
				if made {
					mails = append(mails, queued{store.MailReminder, b.ID})
				}
				eq(f.t, f.drain(), mails)
				// It is recorded as reminded exactly when the email was queued.
				eq(f.t, must(f.s.Remind(ctx, b.ID))(f.t), !made)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			change, check := prepare(f)
			f.onClock(func() { f.d.SetFailing(true) })
			err := change()
			f.onClock(nil)
			f.d.SetFailing(false)
			if err != nil {
				errIs(t, err, store.ErrUnreachable)
			}
			check(err == nil)
		})
	}
}

// R-HHRT-PI8U: a cancelled Hold gives up the database while Rand is still
// being read for it, so the next Hold gets as far as wanting Rand too.
func TestRandAfterACancelledHold(t *testing.T) {
	f := newFixture(t)
	f.opened(noon, noon.Add(time.Hour))
	reading, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.rand.hook = func() { once.Do(func() { close(reading); <-release }) }
	broken, cancel := context.WithCancel(ctx)
	defer cancel()
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := f.s.Hold(broken, request("one@example.com", noon)); first <- err }()
	<-reading
	begun := make(chan struct{})
	var begin sync.Once
	f.onClock(func() { begin.Do(func() { close(begun) }) })
	cancel()
	go func() {
		_, err := f.s.Hold(ctx, request("two@example.com", noon.Add(time.Hour)))
		second <- err
	}()
	select {
	case <-begun:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("the second hold never began")
	}
	// The second has a few statements to run before it wants Rand. Many more
	// run here meanwhile, so a store that does not wait its turn is caught.
	for range 500 {
		if f.rand.overlap.Load() {
			break
		}
		must(f.s.Hours(ctx, noon))(t)
	}
	close(release)
	errIs(t, <-first, store.ErrUnreachable)
	err := <-second
	eq(t, f.rand.overlap.Load(), false)
	ok(t, err)
}
