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
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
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
	f.cfg = store.Config{Now: f.clock, Rand: f.rand, Notice: when.Notice{Days: 2, Zone: time.UTC}, RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100}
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
	return must(f.s.Schedule(ctx, f.hold(email, start).ID, ""))(f.t)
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

// drain takes every due email off the queue, as sent.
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
		if err := f.s.MailDone(ctx, m, true); err != nil {
			f.t.Fatal(err)
		}
	}
	f.t.Fatal("the queue never empties")
	return nil
}

// next returns the email due next, which must be this one.
func (f *fixture) next(kind, booking string) store.Mail {
	f.t.Helper()
	m, found, err := f.s.NextMail(ctx)
	ok(f.t, err)
	eq(f.t, found, true)
	eq(f.t, queued{m.Kind, m.Booking}, queued{kind, booking})
	return m
}

// queue puts an email of any kind on the queue, ahead of every other.
func (f *fixture) queue(kind, booking string) store.Mail {
	f.t.Helper()
	ok(f.t, f.write("INSERT INTO mails (kind, booking, attempts, due) VALUES (?, ?, 0, (SELECT min(0, coalesce(min(due), 0)) - 1 FROM mails))", kind, booking))
	return f.next(kind, booking)
}

// notice rebuilds the store with another notice, in days.
func (f *fixture) notice(days int) {
	f.cfg.Notice.Days = days
	f.s = store.New(f.d, f.cfg)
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

// R-BV4L-HHTQ
func TestConstants(t *testing.T) {
	const (
		_ string        = store.Held + store.Scheduled + store.Cancelled + store.Expired
		_ string        = store.MailConfirm + store.MailAlready + store.MailScheduled + store.MailReminder + store.MailStarting + store.MailCancelled + store.MailOwnerScheduled + store.MailOwnerMoved + store.MailOwnerCancelled
		_ time.Duration = store.HoldFor + store.RequestWindow + store.EmailWindow + store.StartingBefore
		_ int           = store.MaxUnknown
	)
	eq(t, []string{store.Held, store.Scheduled, store.Cancelled, store.Expired}, []string{"held", "scheduled", "cancelled", "expired"})
	eq(t, []time.Duration{store.HoldFor, store.RequestWindow, store.EmailWindow, store.StartingBefore}, []time.Duration{2 * time.Hour, time.Hour, 24 * time.Hour, 15 * time.Minute})
	eq(t, store.MaxUnknown, 2)
	eq(t, []string{store.MailConfirm, store.MailAlready, store.MailScheduled, store.MailReminder, store.MailStarting, store.MailCancelled, store.MailOwnerScheduled, store.MailOwnerMoved, store.MailOwnerCancelled},
		[]string{"confirm", "already-booked", "scheduled", "reminder", "starting", "cancelled", "owner-scheduled", "owner-moved", "owner-cancelled"})
}

// R-VSIK-0XM8
func TestErrorsAndCopy(t *testing.T) {
	all := []error{store.ErrUnreachable, store.ErrLimit, store.ErrTaken, store.ErrAlready, store.ErrHeld, store.ErrNotFound, store.ErrNotCancellable}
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

// R-BWCH-V9KF: each conversion compiles only for exactly these fields in this order.
func TestTypes(t *testing.T) {
	newStore := []func(*db.DB, store.Config) *store.Store{store.New}[0]
	f := newFixture(t)
	if newStore(f.d, store.Config(struct {
		Now                                     func() time.Time
		Rand                                    io.Reader
		Notice                                  when.Notice
		RequestsPerHour, MaxHolds, EmailsPerDay int
	}(f.cfg))) == nil {
		t.Fatal("no store")
	}
	eq(t, store.Booking(struct {
		ID, Link, Fix                  string
		Start                          time.Time
		State                          string
		HoldEnds                       time.Time
		Name, Email, Phone, Note, Zone string
		Event, Taken, NotSent          bool
		Moved                          time.Time
		MeetURL, Tracking              string
	}{ID: "i"}), store.Booking{ID: "i"})
	eq(t, store.Request(struct {
		Start                                         time.Time
		Name, Email, Phone, Note, Zone, Fix, Tracking string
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
	eq(t, store.Starting(struct {
		Booking  store.Booking
		Attempts int
	}{Attempts: 1}), store.Starting{Attempts: 1})
	eq(t, store.Telling(struct {
		Booking, Code               string
		Start, Confirmed, Cancelled time.Time
	}{Code: "c"}), store.Telling{Code: "c"})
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
	ByFix(ctx context.Context, secret string) (store.Booking, error)
	ByID(ctx context.Context, id string) (store.Booking, error)
	Mark(ctx context.Context, id string) (store.Booking, error)
	Schedule(ctx context.Context, id, meetURL string) (store.Booking, error)
	Cancel(ctx context.Context, id string, byOwner bool) (store.Booking, error)
	MarkTaken(ctx context.Context, id string) (store.Booking, error)
	Marked(ctx context.Context) ([]store.Booking, error)
	Unmark(ctx context.Context, id string) error
	Remind(ctx context.Context, id string) (bool, error)
	Move(ctx context.Context, id string, start time.Time) error
	NextMail(ctx context.Context) (store.Mail, bool, error)
	MailDone(ctx context.Context, m store.Mail, sent bool) error
	MailFailed(ctx context.Context, m store.Mail, refused bool) error
	TakeStarting(ctx context.Context, after time.Time) (store.Starting, bool, error)
	StartingDone(ctx context.Context, id string, sent bool) error
	NextTelling(ctx context.Context, after string) (store.Telling, bool, error)
	Told(ctx context.Context, t store.Telling, known bool) error
}

// R-BXKE-91B4 R-H351-49CI: every method is called through the interface, over
// a failing handle, over a closed one, and then over a working one again.
func TestEveryMethodUnreachable(t *testing.T) {
	f := newFixture(t, 1, 100, 100)
	called := f.call("called@example.com", noon.Add(2*time.Hour))
	f.drain()
	held := f.hold("held@example.com", noon)
	marked := f.hold("marked@example.com", noon.Add(time.Hour))
	must(f.s.Mark(ctx, marked.ID))(t)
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
			"ByFix":  func() error { _, err := s.ByFix(ctx, held.Fix); return err },
			"ByID":   func() error { _, err := s.ByID(ctx, held.ID); return err },
			"Mark":   func() error { _, err := s.Mark(ctx, held.ID); return err },
			"Schedule": func() error {
				_, err := s.Schedule(ctx, held.ID, "")
				return err
			},
			"Cancel":     func() error { _, err := s.Cancel(ctx, called.ID, true); return err },
			"MarkTaken":  func() error { _, err := s.MarkTaken(ctx, held.ID); return err },
			"Marked":     func() error { _, err := s.Marked(ctx); return err },
			"Unmark":     func() error { return s.Unmark(ctx, marked.ID) },
			"Remind":     func() error { _, err := s.Remind(ctx, called.ID); return err },
			"Move":       func() error { return s.Move(ctx, called.ID, free) },
			"NextMail":   func() error { _, _, err := s.NextMail(ctx); return err },
			"MailDone":   func() error { return s.MailDone(ctx, mail, true) },
			"MailFailed": func() error { return s.MailFailed(ctx, mail, true) },
			"TakeStarting": func() error {
				now := f.clock()
				f.set(called.Start.Add(-store.StartingBefore)) // when there is one to take
				defer f.set(now)
				taken, found, err := s.TakeStarting(ctx, time.Time{})
				eq(t, taken, store.Starting{})
				eq(t, found, false)
				return err
			},
			"StartingDone": func() error { return s.StartingDone(ctx, called.ID, true) },
			"NextTelling": func() error {
				told, found, err := s.NextTelling(ctx, "")
				eq(t, told, store.Telling{})
				eq(t, found, false)
				return err
			},
			"Told": func() error { return s.Told(ctx, store.Telling{Booking: called.ID}, false) },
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
	// Neither failed Admit was counted, and neither failed Remind recorded, nor
	// was a starting email taken or sent.
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
	eq(t, must(f.s.Remind(ctx, called.ID))(t), true)
	f.set(called.Start.Add(-store.StartingBefore))
	f.takes(time.Time{}, called, 1)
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
	r.Fix = first.Fix
	_, err := f.s.Hold(broken, r)
	errIs(t, err, store.ErrUnreachable)
	f.rand.hook = nil
	eq(t, f.byID(first.ID), first)
	eq(t, f.occupies(noon.Add(time.Hour)), nil)
	eq(t, f.drain(), []queued{})
}

// R-H4CX-I137 R-NLEZ-SED1 R-CR8L-LKIW R-W29R-33JS R-XGZW-XZGQ R-FAGG-6RJ1 R-HN57-60XK R-C4VS-JNRA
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
	eq(t, string(must(fs.ReadFile(scheduler.Migrations(), "0003_own_email.sql"))(t)), strings.Join([]string{
		`ALTER TABLE bookings ADD COLUMN was_scheduled INTEGER NOT NULL DEFAULT 0 CHECK (was_scheduled IN (0, 1));`,
		`ALTER TABLE bookings ADD COLUMN not_sent INTEGER NOT NULL DEFAULT 0 CHECK (not_sent IN (0, 1));`,
		`ALTER TABLE bookings ADD COLUMN moved INTEGER;`,
	}, "\n")+"\n")
	eq(t, string(must(fs.ReadFile(scheduler.Migrations(), "0004_time_taken.sql"))(t)), "ALTER TABLE bookings ADD COLUMN taken INTEGER NOT NULL DEFAULT 0 CHECK (taken IN (0, 1));\n")
	eq(t, string(must(fs.ReadFile(scheduler.Migrations(), "0005_fix.sql"))(t)), "ALTER TABLE bookings ADD COLUMN fix TEXT;\nCREATE UNIQUE INDEX bookings_fix ON bookings (fix);\n")
	eq(t, string(must(fs.ReadFile(scheduler.Migrations(), "0006_meet_link.sql"))(t)), "ALTER TABLE bookings ADD COLUMN meet_url TEXT;\n")
	eq(t, string(must(fs.ReadFile(scheduler.Migrations(), "0007_tracking.sql"))(t)), strings.Join([]string{
		`ALTER TABLE bookings ADD COLUMN tracking TEXT;`,
		`ALTER TABLE bookings ADD COLUMN confirmed INTEGER;`,
		`ALTER TABLE bookings ADD COLUMN cancelled INTEGER;`,
		`ALTER TABLE bookings ADD COLUMN told_start INTEGER;`,
		`ALTER TABLE bookings ADD COLUMN told_cancelled INTEGER NOT NULL DEFAULT 0 CHECK (told_cancelled IN (0, 1));`,
		`ALTER TABLE bookings ADD COLUMN unknown_code INTEGER NOT NULL DEFAULT 0 CHECK (unknown_code IN (0, 1));`,
		`CREATE INDEX bookings_untold ON bookings (id) WHERE tracking IS NOT NULL AND unknown_code = 0 AND (state = 'scheduled' OR was_scheduled = 1) AND (told_start IS NOT coalesce(moved, start) OR told_cancelled <> (state = 'cancelled'));`,
	}, "\n")+"\n")
	eq(t, string(must(fs.ReadFile(scheduler.Migrations(), "0008_starting_email.sql"))(t)), strings.Join([]string{
		`ALTER TABLE bookings ADD COLUMN starting_attempts INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE bookings ADD COLUMN starting_unknown INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE bookings ADD COLUMN starting_sent INTEGER NOT NULL DEFAULT 0 CHECK (starting_sent IN (0, 1));`,
	}, "\n")+"\n")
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
	must(f.s.Schedule(ctx, b.ID, ""))(t)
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
	eq(t, must(f.s.Schedule(ctx, b.ID, ""))(t).State, store.Expired)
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
	must(f.s.Schedule(ctx, cancelled.ID, ""))(t)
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
		r.Fix = last.Fix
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

// R-HAGF-EVSO: holds of one hour that its start cuts short end together, and
// the latest of them occupies it still.
func TestHoursOccupiedByTheLatestOfHoldsEndingTogether(t *testing.T) {
	for _, end := range []string{"expired", "cancelled", "taken"} {
		f := newFixture(t)
		f.notice(0)
		f.set(noon.Add(-time.Hour))
		last := must(f.s.Mark(ctx, f.hold("one@example.com", noon).ID))(t)
		for range 6 {
			f.advance(time.Minute)
			r := request("one@example.com", noon)
			r.Fix = last.Fix
			last = must(f.s.Mark(ctx, must(f.s.Hold(ctx, r))(t).ID))(t)
		}
		switch end {
		case "cancelled":
			must(f.s.Schedule(ctx, last.ID, ""))(t)
			last = must(f.s.Cancel(ctx, last.ID, true))(t)
		case "taken":
			last = must(f.s.MarkTaken(ctx, last.ID))(t)
		default:
			f.set(noon)
			last.State = store.Expired
		}
		eq(t, f.occupies(noon), &last)
	}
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

// R-F6SR-1GAY: each refusal comes before those after it.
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
	errIs(t, hold(" DANA@example.com ", unopened), store.ErrHeld)
	errIs(t, hold("new@example.com", unopened), store.ErrLimit)
	errIs(t, hold("new@example.com", free), store.ErrLimit)
	// The fourth email reaches the day's limit, which comes before everything.
	errIs(t, hold("dana@example.com", free), store.ErrHeld)
	errIs(t, hold("dana@example.com", free), store.ErrLimit)
	// Only standing holds count: once they end, and a day later, there is room.
	f.set(dana.HoldEnds)
	errIs(t, hold("dana@example.com", free), store.ErrLimit)
	f.set(dana.HoldEnds.Add(-store.HoldFor + store.EmailWindow))
	ok(t, hold("dana@example.com", free))
}

// R-F6SR-1GAY
func TestHoldLimitCountsOnlyHolds(t *testing.T) {
	f := newFixture(t, 100, 1, 100)
	f.call("one@example.com", noon)
	b := f.hold("two@example.com", noon.Add(time.Hour))
	f.opened(noon.Add(2 * time.Hour))
	r := request("three@example.com", noon.Add(2*time.Hour))
	_, err := f.s.Hold(ctx, r)
	errIs(t, err, store.ErrLimit)
	// An address with a call is told so before the limit of holds, and before the hour.
	_, err = f.s.Hold(ctx, request("one@example.com", noon.Add(9*time.Hour)))
	errIs(t, err, store.ErrAlready)
	// The hold a request replaces is not one of the others.
	r.Fix = b.Fix
	c := must(f.s.Hold(ctx, r))(t)
	f.set(c.HoldEnds)
	must(f.s.Hold(ctx, request("four@example.com", noon.Add(2*time.Hour))))(t)
}

// R-F6SR-1GAY: the day's emails come before the address with a call too.
func TestHoldEmailLimitBeforeACall(t *testing.T) {
	f := newFixture(t, 100, 100, 2)
	f.call("dana@example.com", noon)
	f.opened(noon.Add(time.Hour))
	f.drain()
	r := request("dana@example.com", noon.Add(time.Hour))
	_, err := f.s.Hold(ctx, r)
	errIs(t, err, store.ErrAlready)
	f.drain()
	// That was the second email of the day.
	_, err = f.s.Hold(ctx, r)
	errIs(t, err, store.ErrLimit)
	eq(t, f.drain(), []queued{})
}

// R-F6SR-1GAY
func TestHoldAddress(t *testing.T) {
	f := newFixture(t)
	called := f.call("Dana@example.com", noon)
	later := noon.Add(100 * time.Hour)
	f.opened(later)
	r := request("dana@EXAMPLE.com", later)
	_, err := f.s.Hold(ctx, r)
	errIs(t, err, store.ErrAlready)
	// A secret that names no hold that stands is as none.
	for _, fix := range []string{called.Fix, called.Link, "nothing", called.ID} {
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
	r.Fix = other.Fix
	_, err = f.s.Hold(ctx, r)
	errIs(t, err, store.ErrHeld)
	eq(t, f.byID(other.ID), other)
}

// R-F6SR-1GAY
func TestHoldHour(t *testing.T) {
	f := newFixture(t)
	taken := func(email string, start time.Time) {
		t.Helper()
		_, err := f.s.Hold(ctx, request(email, start))
		errIs(t, err, store.ErrTaken)
	}
	taken("a@example.com", noon) // Not opened.
	f.opened(noon)
	f.set(noon.Truncate(24*time.Hour).AddDate(0, 0, -1))
	taken("a@example.com", noon)
	f.advance(-time.Millisecond)
	a := must(f.s.Hold(ctx, request("a@example.com", noon)))(t)
	taken("b@example.com", noon)
	must(f.s.Schedule(ctx, a.ID, ""))(t)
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
	// Nor does either secret of an ended hold open it.
	r := request("d@example.com", later)
	for _, fix := range []string{b.Link, b.Fix} {
		r.Fix = fix
		_, err := f.s.Hold(ctx, r)
		errIs(t, err, store.ErrTaken)
	}
	ok(t, f.s.Unmark(ctx, b.ID))
	must(f.s.Hold(ctx, r))(t)
	eq(t, f.byID(b.ID).State, store.Expired)
}

// R-F6SR-1GAY: the hold replaced stands in the way neither of its address, nor
// of the limit of holds, nor of its hour.
func TestHoldInPlaceOfAnother(t *testing.T) {
	f := newFixture(t, 100, 1, 100)
	last := f.hold("dana@example.com", noon)
	r := request("dana@example.com", noon)
	r.Fix = last.Fix
	b := must(f.s.Hold(ctx, r))(t)
	eq(t, f.byID(last.ID).State, store.Cancelled)
	eq(t, f.occupies(noon), &b)
}

// R-F6SR-1GAY: neither a link nor an empty fix names a hold to replace, one
// stored without a fix included.
func TestHoldInPlaceOfNone(t *testing.T) {
	f := newFixture(t)
	later := noon.Add(time.Hour)
	held := f.hold("dana@example.com", noon)
	f.opened(later)
	ok(t, f.write(insertBooking, "raw", "raw-link", later.UnixMilli(), "held", 1, noon.UnixMilli(), "raw@example.com"))
	raw := f.byID("raw")
	for n, fix := range []string{held.Link, raw.Link, ""} {
		free := noon.Add(time.Duration(n+2) * time.Hour)
		f.opened(free)
		hold := func(email string, start time.Time) error {
			r := request(email, start)
			r.Fix = fix
			_, err := f.s.Hold(ctx, r)
			return err
		}
		errIs(t, hold("dana@example.com", free), store.ErrHeld)
		errIs(t, hold("raw@example.com", free), store.ErrHeld)
		email := fmt.Sprintf("%d@example.com", n)
		errIs(t, hold(email, noon), store.ErrTaken)
		errIs(t, hold(email, later), store.ErrTaken)
		ok(t, hold(email, free))
		eq(t, f.byID(held.ID), held)
		eq(t, f.byID(raw.ID), raw)
	}
}

// R-F6SR-1GAY: the notice is the one the store was given, in its zone.
func TestHoldNotice(t *testing.T) {
	f := newFixture(t)
	f.opened(noon)
	for _, notice := range []when.Notice{{Days: 3, Zone: time.UTC}, {Days: 1, Zone: time.UTC}, {Days: 2, Zone: time.FixedZone("west", -6*3600)}} {
		f.cfg.Notice = notice
		f.reopen()
		// The midnight in that zone from which the hour is too soon.
		y, m, d := noon.In(notice.Zone).Date()
		f.set(time.Date(y, m, d-notice.Days+1, 0, 0, 0, 0, notice.Zone))
		_, err := f.s.Hold(ctx, request("dana@example.com", noon))
		errIs(t, err, store.ErrTaken)
		f.advance(-time.Millisecond)
		b := must(f.s.Hold(ctx, request("dana@example.com", noon)))(t)
		must(f.s.Cancel(ctx, b.ID, false))(t)
	}
	f.notice(0)
	f.set(noon)
	_, err := f.s.Hold(ctx, request("dana@example.com", noon))
	errIs(t, err, store.ErrTaken)
	f.advance(-time.Millisecond)
	must(f.s.Hold(ctx, request("dana@example.com", noon)))(t)
}

// R-F6SR-1GAY: a correction may keep its hour however soon it is, but not one
// that was closed, nor have another that is too soon.
func TestHoldKeepsItsHour(t *testing.T) {
	f := newFixture(t)
	midnight := noon.Truncate(24*time.Hour).AddDate(0, 0, -1)
	another, far := noon.Add(time.Hour), noon.Add(24*time.Hour)
	f.opened(another, far)
	f.set(midnight.Add(-30 * time.Minute))
	first := f.hold("dana@example.com", noon)
	f.set(midnight.Add(30 * time.Minute))

	correct := func(b store.Booking, start time.Time) (store.Booking, error) {
		r := request("dana.b@example.com", start)
		r.Fix = b.Fix
		return f.s.Hold(ctx, r)
	}
	_, err := correct(first, another)
	errIs(t, err, store.ErrTaken)
	eq(t, f.byID(first.ID), first)
	second := must(correct(first, noon))(t)
	eq(t, f.byID(first.ID).State, store.Cancelled)
	eq(t, f.occupies(noon), &second)

	must(f.s.Close(ctx, []time.Time{noon}))(t)
	_, err = correct(second, noon)
	errIs(t, err, store.ErrTaken)
	eq(t, f.byID(second.ID), second)
	f.opened(noon)

	// A hold that was replaced or has ended keeps no hour.
	_, err = correct(store.Booking{}, noon)
	errIs(t, err, store.ErrHeld) // the address has the second hold
	third := must(correct(second, far))(t)
	_, err = correct(third, noon)
	errIs(t, err, store.ErrTaken)
	must(f.s.Cancel(ctx, third.ID, false))(t)
	for _, b := range []store.Booking{first, second, {}} {
		_, err = correct(b, noon)
		errIs(t, err, store.ErrTaken)
	}
	f.set(midnight.Add(-3 * time.Hour))
	ended := f.hold("eve@example.com", noon)
	f.set(midnight.Add(30 * time.Minute))
	eq(t, f.byID(ended.ID).State, store.Expired)
	_, err = correct(ended, noon)
	errIs(t, err, store.ErrTaken)

	// Even a minute before it starts.
	f.notice(0)
	f.set(noon.Add(-2 * time.Minute))
	last := f.hold("eve@example.com", noon)
	f.notice(2)
	f.advance(time.Minute)
	last = must(correct(last, noon))(t)
	eq(t, f.occupies(noon), &last)
}

// R-HFTS-VEHE: a hold never outlasts the start of its hour.
func TestHoldEndsByTheStart(t *testing.T) {
	f := newFixture(t)
	f.notice(0)
	for i, tc := range []struct{ before, lasts time.Duration }{
		{store.HoldFor + time.Millisecond, store.HoldFor},
		{store.HoldFor, store.HoldFor},
		{store.HoldFor - time.Millisecond, store.HoldFor - time.Millisecond},
		{time.Millisecond, time.Millisecond},
	} {
		start := noon.Add(time.Duration(i) * 24 * time.Hour)
		f.set(start.Add(-tc.before))
		b := f.hold("dana@example.com", start)
		eq(t, b.HoldEnds, f.clock().Add(tc.lasts))
		eq(t, f.byID(b.ID), b)
		must(f.s.Cancel(ctx, b.ID, false))(t)
	}
}

// R-HFTS-VEHE
func TestHoldSucceeds(t *testing.T) {
	f := newFixture(t, 100, 100, 2)
	f.opened(noon)
	r := request("Dana@example.com", noon)
	b := must(f.s.Hold(ctx, r))(t)
	eq(t, b, store.Booking{ID: b.ID, Link: b.Link, Fix: b.Fix, Start: noon, State: store.Held, HoldEnds: f.clock().Add(2 * time.Hour),
		Name: r.Name, Email: r.Email, Phone: r.Phone, Note: r.Note, Zone: r.Zone})
	f.reopen()
	eq(t, f.byID(b.ID), b)
	eq(t, f.drain(), []queued{{store.MailConfirm, b.ID}})

	// A correction, here of the address alone, replaces the hold in place.
	must(f.s.Mark(ctx, b.ID))(t)
	r = request("dana.b@example.com", noon)
	r.Fix = b.Fix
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

// R-HFTS-VEHE
func TestHoldRefused(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		called     bool
		want       error
	}{
		{"an address with a hold", store.MailConfirm, false, store.ErrHeld},
		{"an address with a call", store.MailAlready, true, store.ErrAlready},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, 100, 2, 3)
			free := noon.Add(5 * time.Hour)
			f.opened(free)
			first := f.hold("dana@example.com", noon)
			f.drain()
			refused := func(r store.Request, want error) {
				t.Helper()
				// A hold made anew now would end later than the first.
				f.advance(time.Minute)
				b, err := f.s.Hold(ctx, r)
				errIs(t, err, want)
				eq(t, b, store.Booking{})
				eq(t, f.byID(first.ID), first)
				eq(t, f.occupies(noon), &first)
				eq(t, f.occupies(free), nil)
			}
			correct := func(email string, start time.Time, want error) {
				t.Helper()
				r := request(email, start)
				r.Fix = first.Fix
				refused(r, want)
			}
			// Refused for the hour: nothing queued, and nothing counted as the end shows.
			correct("dana@example.com", noon.Add(9*time.Hour), store.ErrTaken)
			eq(t, f.drain(), []queued{})
			other := f.hold("other@example.com", noon.Add(time.Hour))
			f.drain()
			refused(request("new@example.com", free), store.ErrLimit)
			eq(t, f.drain(), []queued{})
			if tc.called {
				other = must(f.s.Schedule(ctx, other.ID, ""))(t)
				f.drain()
			}
			// Refused for the address: that email names the booking it has, and counts.
			ok(t, f.s.Admit(ctx, "192.0.2.1"))
			correct("Other@example.com", free, tc.want)
			eq(t, f.byID(other.ID), other)
			eq(t, f.drain(), []queued{{tc.kind, other.ID}})
			errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)
			// Refused by a limit, a correction leaves the first hold standing.
			correct("dana.b@example.com", free, store.ErrLimit)
			eq(t, f.drain(), []queued{})
		})
	}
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
	must(f.s.Schedule(ctx, second.ID, ""))(t)
	f.set(noon)
	third := f.hold("dana@example.com", noon.Add(72*time.Hour))
	eq(t, third.State, store.Held)
	eq(t, f.byID(second.ID).State, store.Scheduled)
}

// R-XC4B-EWHY
func TestIDsAndSecrets(t *testing.T) {
	f := newFixture(t)
	b := f.hold("dana@example.com", noon)
	drawn := make([]byte, 48)
	must(io.ReadFull(&sequence{}, drawn))(t)
	eq(t, b.ID, strings.ToLower(base32.HexEncoding.WithPadding(base32.NoPadding).EncodeToString(drawn[:16])))
	eq(t, b.Link, strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(drawn[16:32])))
	eq(t, b.Fix, strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(drawn[32:])))
	eq(t, []int{len(b.ID), len(b.Link), len(b.Fix)}, []int{26, 26, 26})
	eq(t, strings.Trim(b.ID, "0123456789abcdefghijklmnopqrstuv"), "")
	eq(t, strings.Trim(b.Link+b.Fix, "abcdefghijklmnopqrstuvwxyz234567"), "")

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

// R-7HTZ-MSPL
func TestIsSecret(t *testing.T) {
	b := newFixture(t).hold("dana@example.com", noon)
	for _, secret := range []string{b.Link, b.Fix} {
		eq(t, store.IsSecret(secret), true)
		for _, text := range []string{secret + "a", "a" + secret, secret[1:], secret[:25], strings.ToUpper(secret), secret + secret} {
			if store.IsSecret(text) {
				t.Errorf("%q is a secret", text)
			}
		}
		for _, i := range []int{0, 13, 25} {
			for c := range 256 {
				text := secret[:i] + string([]byte{byte(c)}) + secret[i+1:]
				if got, want := store.IsSecret(text), c >= 'a' && c <= 'z' || c >= '2' && c <= '7'; got != want {
					t.Errorf("%q: %v, want %v", text, got, want)
				}
			}
		}
	}
	eq(t, store.IsSecret(""), false)
	eq(t, store.IsSecret(strings.Repeat("é", 13)), false)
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

// R-7GM3-90YW
func TestFindByCorrectingSecret(t *testing.T) {
	f := newFixture(t)
	a, b := f.hold("a@example.com", noon), f.call("b@example.com", noon.Add(time.Hour))
	for range 2 {
		for _, want := range []store.Booking{a, b} {
			eq(t, must(f.s.ByFix(ctx, want.Fix))(t), want)
			_, err := f.s.ByLink(ctx, want.Fix)
			errIs(t, err, store.ErrNotFound)
			for _, secret := range []string{"", want.ID, want.Link, strings.ToUpper(want.Fix), want.Fix[:25], want.Fix + " ", "%"} {
				_, err := f.s.ByFix(ctx, secret)
				errIs(t, err, store.ErrNotFound)
			}
		}
		f.reopen()
	}

	// Nothing corrects one stored by a release that knew no fix.
	ok(t, f.write(insertBooking, "raw", "raw-link", noon.Add(2*time.Hour).UnixMilli(), "held", 1, noon.UnixMilli(), "raw@example.com"))
	raw := f.byID("raw")
	eq(t, raw.Fix, "")
	eq(t, must(f.s.ByLink(ctx, raw.Link))(t), raw)
	for _, secret := range []string{raw.Fix, raw.Link, raw.ID} {
		_, err := f.s.ByFix(ctx, secret)
		errIs(t, err, store.ErrNotFound)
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

// ownLink is a made-up Meet link of a call's own.
const ownLink = "https://meet.example.com/own-link-xyz"

// R-F80N-F81N
func TestSchedule(t *testing.T) {
	f := newFixture(t)
	b := f.hold("dana@example.com", noon)
	must(f.s.Mark(ctx, b.ID))(t)
	f.drain()
	want := b
	want.State, want.Event, want.MeetURL = store.Scheduled, true, ownLink
	eq(t, must(f.s.Schedule(ctx, b.ID, ownLink))(t), want)
	for _, link := range []string{ownLink, "https://meet.example.com/another", ""} {
		eq(t, must(f.s.Schedule(ctx, b.ID, link))(t), want)
	}
	f.reopen()
	eq(t, f.byID(b.ID), want)
	eq(t, f.drain(), []queued{{store.MailScheduled, b.ID}, {store.MailOwnerScheduled, b.ID}})

	x := f.hold("gone@example.com", noon.Add(time.Hour))
	x = must(f.s.Cancel(ctx, x.ID, false))(t)
	late := f.hold("late@example.com", noon.Add(2*time.Hour))
	f.drain()
	f.set(late.HoldEnds)
	late.State = store.Expired
	for _, b := range []store.Booking{x, late} {
		eq(t, must(f.s.Schedule(ctx, b.ID, ownLink))(t), b)
		eq(t, f.byID(b.ID), b)
	}
	eq(t, f.drain(), []queued{})
	_, err := f.s.Mark(ctx, "unknown")
	errIs(t, err, store.ErrNotFound)
	_, err = f.s.Schedule(ctx, "unknown", ownLink)
	errIs(t, err, store.ErrNotFound)

	// What it is given takes the place of a link the hold had, when empty too.
	for i, link := range []string{"https://meet.example.com/another", ""} {
		b := f.hold("linked@example.com", noon.Add(time.Duration(4+i)*time.Hour))
		ok(t, f.write("UPDATE bookings SET meet_url = ? WHERE id = ?", ownLink, b.ID))
		b.State, b.MeetURL = store.Scheduled, link
		eq(t, must(f.s.Schedule(ctx, b.ID, link))(t), b)
		eq(t, f.byID(b.ID), b)
		must(f.s.Cancel(ctx, b.ID, false))(t)
	}

	// Two at the same time queue one email of each kind.
	both := f.hold("both@example.com", noon.Add(3*time.Hour))
	f.drain()
	schedule := func() error { _, err := f.s.Schedule(ctx, both.ID, ""); return err }
	for _, err := range together(schedule, schedule) {
		ok(t, err)
	}
	eq(t, f.drain(), []queued{{store.MailScheduled, both.ID}, {store.MailOwnerScheduled, both.ID}})
}

// R-F98J-SZSC
func TestMeetURL(t *testing.T) {
	f := newFixture(t)
	// answered checks every way to read a booking against b.
	answered := func(b store.Booking) {
		t.Helper()
		eq(t, f.byID(b.ID), b)
		eq(t, must(f.s.ByLink(ctx, b.Link))(t), b)
		eq(t, must(f.s.ByFix(ctx, b.Fix))(t), b)
	}
	fresh := f.hold("dana@example.com", noon)
	eq(t, fresh.MeetURL, "")
	answered(fresh)

	// The link a call was given stays, whatever becomes of the call.
	b := must(f.s.Mark(ctx, fresh.ID))(t)
	b = must(f.s.Schedule(ctx, b.ID, ownLink))(t)
	eq(t, b.MeetURL, ownLink)
	f.reopen()
	answered(b)
	eq(t, f.occupies(noon), &b)
	eq(t, must(f.s.Marked(ctx))(t), []store.Booking{b})
	b = must(f.s.Cancel(ctx, b.ID, true))(t)
	eq(t, b.MeetURL, ownLink)
	f.reopen()
	answered(b)

	// Another release wrote these.
	const theirs = "https://meet.example.com/theirs"
	hour := func(n int) time.Time { return noon.Add(time.Duration(n) * time.Hour) }
	call, held, ended := f.call("call@example.com", hour(1)), f.hold("held@example.com", hour(2)), f.hold("ended@example.com", hour(3))
	for _, b := range []*store.Booking{&call, &held, &ended} {
		ok(t, f.write("UPDATE bookings SET meet_url = ? WHERE id = ?", theirs, b.ID))
		b.MeetURL = theirs
		answered(*b)
		eq(t, f.occupies(b.Start), b)
	}
	held.Event = true
	eq(t, must(f.s.Mark(ctx, held.ID))(t), held)

	// The hold that replaces one has none, and the one replaced keeps its own.
	r := request("held.b@example.com", held.Start)
	r.Fix = held.Fix
	next := must(f.s.Hold(ctx, r))(t)
	eq(t, next.MeetURL, "")
	answered(next)
	held.State = store.Cancelled
	answered(held)
	f.set(ended.HoldEnds)
	ended.State = store.Expired
	answered(ended)
	taken := f.hold("taken@example.com", hour(4))
	ok(t, f.write("UPDATE bookings SET meet_url = ? WHERE id = ?", theirs, taken.ID))
	eq(t, must(f.s.MarkTaken(ctx, taken.ID))(t).MeetURL, theirs)

	ok(t, f.write("UPDATE bookings SET meet_url = NULL WHERE id = ?", call.ID))
	call.MeetURL = ""
	answered(call)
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

// R-L7WQ-UJED
func TestMarked(t *testing.T) {
	f := newFixture(t)
	marked := func(want ...store.Booking) {
		t.Helper()
		got := must(f.s.Marked(ctx))(t)
		eq(t, len(got), len(want))
		if len(want) > 0 {
			eq(t, got, want)
		}
	}
	marked()
	at := func(n int) time.Time { return noon.Add(time.Duration(n) * time.Hour) }
	mark := func(email string, n int) store.Booking {
		t.Helper()
		return must(f.s.Mark(ctx, f.hold(email, at(n)).ID))(t)
	}
	// Made in another order than that of their hours.
	ended := mark("ended@example.com", 6)
	called := mark("called@example.com", 0)
	cancelled := mark("cancelled@example.com", 2)
	givenUp := mark("given.up@example.com", 1)
	taken := mark("taken@example.com", 4)
	replaced := mark("replaced@example.com", 3)
	f.hold("unmarked@example.com", at(7))
	marked(called, givenUp, cancelled, replaced, taken, ended)

	called = must(f.s.Schedule(ctx, called.ID, ""))(t)
	cancelled = must(f.s.Schedule(ctx, cancelled.ID, ""))(t)
	cancelled = must(f.s.Cancel(ctx, cancelled.ID, true))(t)
	givenUp = must(f.s.Cancel(ctx, givenUp.ID, false))(t)
	taken = must(f.s.MarkTaken(ctx, taken.ID))(t)
	f.opened(at(5))
	r := request("replaced@example.com", at(5))
	r.Fix = replaced.Fix
	must(f.s.Hold(ctx, r))(t)
	replaced.State = store.Cancelled
	marked(called, givenUp, cancelled, replaced, taken, ended)

	f.set(noon.Add(-time.Millisecond))
	ended.State = store.Expired
	marked(called, givenUp, cancelled, replaced, taken, ended)
	// A call that has started is not returned, and all else is, however late.
	f.set(noon)
	marked(givenUp, cancelled, replaced, taken, ended)
	f.set(ended.Start)
	marked(givenUp, cancelled, replaced, taken, ended)
	f.set(ended.Start.Add(100 * 24 * time.Hour))
	f.reopen()
	left := []store.Booking{givenUp, cancelled, replaced, taken, ended}
	for len(left) > 0 {
		marked(left...)
		ok(t, f.s.Unmark(ctx, left[0].ID))
		left = left[1:]
	}
	marked()

	// A hold whose hour starts is returned before any write puts it away.
	f = newFixture(t)
	f.notice(0)
	f.set(at(0))
	short := mark("short@example.com", 1)
	f.set(short.Start)
	short.State = store.Expired
	marked(short)
}

// R-VYM1-XSBP
func TestMarkTaken(t *testing.T) {
	f := newFixture(t)
	// reads checks that every reading of a booking gives it as it is here.
	reads := func(b store.Booking) {
		t.Helper()
		f.reopen()
		eq(t, f.byID(b.ID), b)
		eq(t, must(f.s.ByLink(ctx, b.Link))(t), b)
	}
	taken := must(f.s.Mark(ctx, f.hold("taken@example.com", noon).ID))(t)
	bare := f.hold("bare@example.com", noon.Add(time.Hour))
	f.drain()
	taken.State, taken.Taken = store.Cancelled, true
	bare.State, bare.Taken = store.Cancelled, true
	for _, b := range []store.Booking{taken, bare} {
		// The second time it is held no more, and stays as it is.
		for range 2 {
			eq(t, must(f.s.MarkTaken(ctx, b.ID))(t), b)
			reads(b)
		}
	}
	eq(t, f.drain(), []queued{})
	eq(t, f.occupies(noon), &taken)
	eq(t, must(f.s.Marked(ctx))(t), []store.Booking{taken})
	// Its address, and an hour with no event, can be held again.
	again := must(f.s.Hold(ctx, request("taken@example.com", bare.Start)))(t)
	eq(t, again.Taken, false)

	// No other booking is changed, nor is any other end of one told as taken.
	first := f.hold("fixed@example.com", noon.Add(2*time.Hour))
	r := request("fixed@example.com", first.Start)
	r.Fix = first.Fix
	givenUp := must(f.s.Hold(ctx, r))(t)
	first.State = store.Cancelled
	givenUp = must(f.s.Cancel(ctx, givenUp.ID, false))(t)
	cancelled := f.call("cancelled@example.com", noon.Add(3*time.Hour))
	cancelled = must(f.s.Cancel(ctx, cancelled.ID, true))(t)
	called := f.call("called@example.com", noon.Add(4*time.Hour))
	ended := f.hold("ended@example.com", noon.Add(5*time.Hour))
	f.drain()
	f.set(ended.HoldEnds)
	ended.State = store.Expired
	others := []store.Booking{first, givenUp, cancelled, called, ended}
	unchanged := func() {
		t.Helper()
		for _, b := range others {
			eq(t, b.Taken, false)
			eq(t, must(f.s.MarkTaken(ctx, b.ID))(t), b)
			reads(b)
		}
		b, err := f.s.MarkTaken(ctx, "unknown")
		errIs(t, err, store.ErrNotFound)
		eq(t, b, store.Booking{})
		eq(t, f.drain(), []queued{})
	}
	unchanged()

	// Long after their hours, and once the next hold has put away what ended.
	f.set(noon.Add(365 * 24 * time.Hour))
	f.hold("next@example.com", f.clock().Add(100*time.Hour))
	f.drain()
	unchanged()
	reads(taken)
	reads(bare)
}

// R-CL53-OPTF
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

// R-CL53-OPTF: a reminder waits for a scheduled email still to be sent, but
// not for one Gmail refused, nor for another booking's.
func TestRemindWaits(t *testing.T) {
	f := newFixture(t)
	confirmed := func(email string, start time.Time) (store.Booking, store.Mail) {
		t.Helper()
		b := f.hold(email, start)
		f.drain()
		b = must(f.s.Schedule(ctx, b.ID, ""))(t)
		return b, f.next(store.MailScheduled, b.ID)
	}
	remind := func(b store.Booking, want bool) {
		t.Helper()
		eq(t, must(f.s.Remind(ctx, b.ID))(t), want)
	}
	waits, m := confirmed("waits@example.com", noon)
	remind(waits, false)
	ok(t, f.s.MailFailed(ctx, m, false))
	remind(waits, false)
	eq(t, f.drain(), []queued{{store.MailOwnerScheduled, waits.ID}})

	refused, m := confirmed("refused@example.com", noon.Add(time.Hour))
	ok(t, f.s.MailFailed(ctx, m, true))
	remind(refused, true)
	remind(refused, false)
	eq(t, f.drain(), []queued{{store.MailOwnerScheduled, refused.ID}, {store.MailReminder, refused.ID}})

	sent := f.call("sent@example.com", noon.Add(2*time.Hour))
	f.drain()
	remind(sent, true)
	eq(t, f.drain(), []queued{{store.MailReminder, sent.ID}})

	remind(waits, false)
	f.advance(time.Hour)
	eq(t, f.drain(), []queued{{store.MailScheduled, waits.ID}})
	remind(waits, true)
	eq(t, f.drain(), []queued{{store.MailReminder, waits.ID}})
}

// R-C183-ECJ7
func TestNotSent(t *testing.T) {
	kinds := []string{store.MailConfirm, store.MailAlready, store.MailScheduled, store.MailReminder, store.MailCancelled, store.MailOwnerScheduled, store.MailOwnerMoved, store.MailOwnerCancelled}
	// refused returns a call whose scheduled email Gmail refused, with that
	// email, the only one queued.
	refused := func(f *fixture, email string, start time.Time) (store.Booking, store.Mail) {
		f.t.Helper()
		b := f.call(email, start)
		eq(f.t, b.NotSent, false)
		f.drain()
		m := f.queue(store.MailScheduled, b.ID)
		ok(f.t, f.s.MailFailed(ctx, m, true))
		b.NotSent = true
		eq(f.t, f.byID(b.ID), b)
		return b, m
	}

	t.Run("marked by a refused scheduled email alone", func(t *testing.T) {
		f := newFixture(t)
		b := f.call("dana@example.com", noon)
		f.drain()
		for _, kind := range kinds {
			for _, refused := range []bool{false, true} {
				m := f.queue(kind, b.ID)
				ok(t, f.s.MailFailed(ctx, m, refused))
				eq(t, f.byID(b.ID).NotSent, refused && kind == store.MailScheduled)
				ok(t, f.s.MailDone(ctx, m, kind == store.MailScheduled))
				eq(t, f.byID(b.ID).NotSent, false)
			}
		}
	})

	t.Run("ended by the link sent alone", func(t *testing.T) {
		f := newFixture(t)
		for i, kind := range kinds {
			for j, sent := range []bool{false, true} {
				b, _ := refused(f, fmt.Sprint(i, j, "@example.com"), noon.Add(time.Duration(2*i+j)*time.Hour))
				m := f.queue(kind, b.ID)
				ok(t, f.s.MailDone(ctx, m, sent))
				f.reopen()
				eq(t, f.byID(b.ID).NotSent, !sent || kind != store.MailScheduled && kind != store.MailAlready && kind != store.MailReminder)
			}
		}
	})

	for _, kind := range []string{store.MailReminder, store.MailAlready} {
		t.Run("sent for good: "+kind, func(t *testing.T) {
			f := newFixture(t)
			b, scheduled := refused(f, "dana@example.com", noon)
			other, _ := refused(f, "other@example.com", noon.Add(time.Hour))
			m := f.queue(kind, b.ID)
			ok(t, f.s.MailFailed(ctx, m, true))
			eq(t, f.byID(b.ID).NotSent, true)
			ok(t, f.s.MailDone(ctx, m, true))
			eq(t, f.byID(b.ID).NotSent, false)
			eq(t, f.byID(other.ID), other)
			// Its scheduled email is gone, and with it what could mark it again.
			ok(t, f.s.MailFailed(ctx, scheduled, true))
			f.reopen()
			eq(t, f.byID(b.ID).NotSent, false)
			f.advance(time.Hour)
			eq(t, f.drain(), []queued{{store.MailScheduled, other.ID}})
		})
	}

	t.Run("the scheduled email of a call not marked", func(t *testing.T) {
		for _, tc := range []struct {
			kind        string
			sent, stays bool
		}{
			{store.MailReminder, true, true},
			{store.MailReminder, false, true},
			{store.MailAlready, true, false},
			{store.MailAlready, false, true},
		} {
			f := newFixture(t)
			b, other := f.call("dana@example.com", noon), f.call("other@example.com", noon.Add(time.Hour))
			f.drain()
			f.queue(store.MailScheduled, other.ID)
			f.queue(store.MailScheduled, b.ID)
			m := f.queue(tc.kind, b.ID)
			ok(t, f.s.MailDone(ctx, m, tc.sent))
			want := []queued{{store.MailScheduled, other.ID}}
			if tc.stays {
				want = []queued{{store.MailScheduled, b.ID}, {store.MailScheduled, other.ID}}
			}
			eq(t, f.drain(), want)
		}
	})

	t.Run("changed by queued emails alone", func(t *testing.T) {
		f := newFixture(t)
		bare := f.call("bare@example.com", noon.Add(time.Hour))
		f.drain()
		gone := f.queue(store.MailScheduled, bare.ID)
		ok(t, f.s.MailDone(ctx, gone, false))
		ok(t, f.s.MailFailed(ctx, gone, true))
		eq(t, f.byID(bare.ID).NotSent, false)
		b, m := refused(f, "dana@example.com", noon)
		for _, kind := range []string{store.MailScheduled, store.MailAlready, store.MailReminder} {
			ok(t, f.s.MailDone(ctx, store.Mail{ID: m.ID + 1, Kind: kind, Booking: b.ID}, true))
			eq(t, f.byID(b.ID).NotSent, true)
		}
		f.advance(time.Hour)
		eq(t, f.next(store.MailScheduled, b.ID), store.Mail{ID: m.ID, Kind: m.Kind, Booking: m.Booking, Attempts: 1})
	})

	t.Run("ended by the starting email sent", func(t *testing.T) {
		f := newFixture(t)
		b, scheduled := refused(f, "dana@example.com", noon)
		other, _ := refused(f, "other@example.com", noon.Add(time.Hour))
		ok(t, f.s.StartingDone(ctx, b.ID, true))
		b.NotSent = false
		eq(t, f.byID(b.ID), b)
		ok(t, f.s.MailFailed(ctx, scheduled, true))
		f.reopen()
		eq(t, f.byID(b.ID), b)
		eq(t, f.byID(other.ID), other)
	})

	t.Run("kept by every other call", func(t *testing.T) {
		f := newFixture(t)
		b, m := refused(f, "dana@example.com", noon)
		for _, call := range []func() error{
			func() error { return f.s.MailFailed(ctx, m, false) },
			func() error { _, err := f.s.Mark(ctx, b.ID); return err },
			func() error { return f.s.Unmark(ctx, b.ID) },
			func() error { _, err := f.s.Schedule(ctx, b.ID, ""); return err },
			func() error { _, err := f.s.MarkTaken(ctx, b.ID); return err },
			func() error { _, err := f.s.Remind(ctx, b.ID); return err },
			func() error { return f.s.Move(ctx, b.ID, noon.Add(time.Hour)) },
			func() error { return f.s.Move(ctx, b.ID, noon) },
			func() error { return f.s.Admit(ctx, "192.0.2.1") },
			func() error { return f.s.Forget(ctx) },
			func() error { _, err := f.s.Close(ctx, []time.Time{noon}); return err },
			func() error { f.hold("other@example.com", noon.Add(time.Hour)); return nil },
			func() error {
				f.set(noon.Add(-store.StartingBefore))
				f.takes(time.Time{}, b, 1)
				return nil
			},
			func() error { return f.s.StartingDone(ctx, b.ID, false) },
		} {
			ok(t, call())
			eq(t, f.byID(b.ID).NotSent, true)
		}
		// It is told of a scheduled booking only.
		b.State, b.NotSent = store.Cancelled, false
		eq(t, must(f.s.Cancel(ctx, b.ID, true))(t), b)
		eq(t, f.byID(b.ID), b)
	})
}

// R-CMD0-2HK4
func TestMove(t *testing.T) {
	f := newFixture(t)
	b := f.call("dana@example.com", noon)
	other := f.call("other@example.com", noon.Add(time.Hour))
	f.drain()
	eq(t, b.Moved, time.Time{})
	told := []queued{{store.MailOwnerMoved, b.ID}}
	move := func(start, moved time.Time) {
		t.Helper()
		ok(t, f.s.Move(ctx, b.ID, start))
		b.Moved = moved
		eq(t, f.byID(b.ID), b)
	}
	one, two := noon.Add(3*time.Hour), noon.Add(-30*time.Minute)

	// The call's own start is no move.
	move(noon.In(time.FixedZone("east", 3600)), time.Time{})
	eq(t, f.drain(), []queued{})
	// One start, again and again, queues one email, before it is sent and after.
	for range 2 {
		move(one, one)
		move(one.In(time.FixedZone("east", 3600)), one)
		f.reopen()
	}
	eq(t, f.drain(), told)
	move(one, one)
	f.reopen()
	move(one, one)
	eq(t, f.drain(), []queued{})
	// A second start queues another, and the first after the call's own too.
	move(two, two)
	eq(t, f.drain(), told)
	move(noon, time.Time{})
	eq(t, f.drain(), []queued{})
	move(one, one)
	// While one is queued no other is, whatever the starts.
	move(two, two)
	move(noon, time.Time{})
	move(one, one)
	// Another call's email is its own.
	ok(t, f.s.Move(ctx, other.ID, one))
	eq(t, f.byID(other.ID).Moved, one)
	eq(t, f.drain(), []queued{told[0], {store.MailOwnerMoved, other.ID}})

	// Nothing but a call to come is moved.
	f.set(noon.Add(-time.Millisecond))
	move(two, two)
	eq(t, f.drain(), told)
	f.set(noon)
	move(one, two)
	move(noon, two)
	held := f.hold("held@example.com", noon.Add(100*time.Hour))
	ended := f.hold("ended@example.com", noon.Add(101*time.Hour))
	cancelled := must(f.s.Cancel(ctx, f.call("cancelled@example.com", noon.Add(102*time.Hour)).ID, true))(t)
	f.drain()
	unmoved := func(b store.Booking) {
		t.Helper()
		ok(t, f.s.Move(ctx, b.ID, one))
		eq(t, f.byID(b.ID), b)
	}
	unmoved(held)
	unmoved(cancelled)
	f.set(ended.HoldEnds)
	ended.State = store.Expired
	unmoved(ended)
	ok(t, f.s.Move(ctx, "unknown", one))
	eq(t, f.drain(), []queued{})
}

// R-BYSA-MT1T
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
	ok(t, f.s.MailFailed(ctx, first, false)) // Due in two minutes.
	second := next()
	eq(t, second.Booking, b.ID)
	eq(t, second.ID > first.ID, true)
	f.advance(3 * time.Minute)
	c := f.hold("c@example.com", noon.Add(2*time.Hour))
	// Due times: b at 0, a at 2 minutes, c at 3.
	for _, want := range []store.Booking{b, a, c} {
		m := next()
		eq(t, m.Booking, want.ID)
		ok(t, f.s.MailDone(ctx, m, true))
	}
	none()
}

// R-BYSA-MT1T
func TestMailFailures(t *testing.T) {
	f := newFixture(t)
	b := f.hold("dana@example.com", noon)
	m, _, err := f.s.NextMail(ctx)
	ok(t, err)
	for i, minutes := range []int{2, 4, 8, 16, 32, 60, 60, 60} {
		ok(t, f.s.MailFailed(ctx, m, false))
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

// R-BYSA-MT1T: an email is settled only by its id, its kind and its booking
// together.
func TestMailSettledByWhatItIs(t *testing.T) {
	f := newFixture(t)
	b, other := f.call("dana@example.com", noon), f.call("other@example.com", noon.Add(time.Hour))
	f.drain()
	// settle settles m in every way, none of which finds it queued.
	settle := func(m store.Mail) {
		t.Helper()
		for _, how := range []bool{false, true} {
			ok(t, f.s.MailDone(ctx, m, how))
			ok(t, f.s.MailFailed(ctx, m, how))
		}
	}
	m := f.queue(store.MailScheduled, b.ID)
	for _, wrong := range []store.Mail{
		{ID: m.ID + 1, Kind: m.Kind, Booking: m.Booking},
		{ID: m.ID, Kind: store.MailReminder, Booking: m.Booking},
		{ID: m.ID, Kind: m.Kind, Booking: other.ID},
	} {
		settle(wrong)
		eq(t, f.next(store.MailScheduled, b.ID), m)
	}

	// Removed while it was being sent, it leaves its id to another.
	ok(t, f.s.StartingDone(ctx, b.ID, true))
	settle(m)
	for _, next := range []queued{{store.MailScheduled, other.ID}, {store.MailAlready, b.ID}} {
		later := f.queue(next.kind, next.booking)
		eq(t, later.ID, m.ID)
		settle(m)
		eq(t, f.next(next.kind, next.booking), later)
		ok(t, f.s.MailDone(ctx, later, true))
		eq(t, f.drain(), []queued{})
	}
	eq(t, f.byID(b.ID), b)
	eq(t, f.byID(other.ID), other)
}

// R-HRJ0-RO6E
func TestLimitsStopNothingElse(t *testing.T) {
	f := newFixture(t, 1, 3, 3)
	a, b, c := f.hold("a@example.com", noon), f.hold("b@example.com", noon.Add(time.Hour)), f.hold("c@example.com", noon.Add(2*time.Hour))
	errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)
	f.drain()
	ok(t, f.s.Forget(ctx))
	must(f.s.Mark(ctx, a.ID))(t)
	must(f.s.Schedule(ctx, a.ID, ""))(t)
	eq(t, must(f.s.MarkTaken(ctx, c.ID))(t).Taken, true)
	must(f.s.Schedule(ctx, b.ID, ""))(t)
	scheduled := f.drain()
	eq(t, must(f.s.Remind(ctx, a.ID))(t), true)
	must(f.s.Cancel(ctx, a.ID, true))(t)
	got := map[queued]int{}
	for _, m := range append(scheduled, f.drain()...) {
		got[m]++
	}
	eq(t, got, map[queued]int{
		{store.MailScheduled, a.ID}: 1, {store.MailScheduled, b.ID}: 1, {store.MailOwnerScheduled, a.ID}: 1, {store.MailOwnerScheduled, b.ID}: 1, {store.MailReminder, a.ID}: 1,
		{store.MailOwnerCancelled, a.ID}: 1, {store.MailCancelled, a.ID}: 1,
	})
	// A day after the three confirmations, none of those seven counts, nor
	// does any other call: a request and three more emails go through.
	f.advance(store.EmailWindow)
	d := f.hold("d@example.com", noon.Add(3*time.Hour))
	e := f.hold("e@example.com", noon.Add(4*time.Hour))
	eq(t, must(f.s.MarkTaken(ctx, e.ID))(t).Taken, true)
	ok(t, f.s.Forget(ctx))
	must(f.s.Schedule(ctx, d.ID, ""))(t)
	f.drain()
	must(f.s.Remind(ctx, d.ID))(t)
	ok(t, f.s.Move(ctx, d.ID, noon))
	_, _, err := f.s.TakeStarting(ctx, time.Time{})
	ok(t, err)
	ok(t, f.s.StartingDone(ctx, d.ID, true))
	must(f.s.Cancel(ctx, d.ID, true))(t)
	must(f.s.ByLink(ctx, d.Link))(t)
	must(f.s.ByID(ctx, d.ID))(t)
	must(f.s.Hours(ctx, noon))(t)
	must(f.s.Marked(ctx))(t)
	ok(t, f.s.Unmark(ctx, d.ID))
	m, _, err := f.s.NextMail(ctx)
	ok(t, err)
	ok(t, f.s.MailFailed(ctx, m, false))
	ok(t, f.s.MailDone(ctx, m, true))
	must(f.s.Close(ctx, []time.Time{noon}))(t)
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
	f.hold("f@example.com", noon.Add(5*time.Hour))
	errIs(t, f.s.Admit(ctx, "192.0.2.2"), store.ErrLimit)
}

// earlier is the bookings, one of each kind, that a release before this one
// left at a fixture's first now, as a Store answers them, in order of Start.
// They have what the columns say of the first migrations, as many as the
// release knew.
func (f *fixture) earlier(migrations int) []store.Booking {
	now := f.clock()
	bookings := []store.Booking{
		{ID: "started", Start: now.Add(-time.Hour), State: store.Scheduled, Event: true},
		{ID: "held", Start: noon, State: store.Held},
		{ID: "marked", Start: noon.Add(time.Hour), State: store.Held, Event: true},
		{ID: "ended", Start: noon.Add(2 * time.Hour), State: store.Expired, Event: true},
		{ID: "expired", Start: noon.Add(3 * time.Hour), State: store.Expired, Event: true},
		{ID: "call", Start: noon.Add(4 * time.Hour), State: store.Scheduled, Event: true},
		{ID: "reminded", Start: noon.Add(5 * time.Hour), State: store.Scheduled, Event: true},
		{ID: "cancelled", Start: noon.Add(6 * time.Hour), State: store.Cancelled, Event: true},
		{ID: "gone", Start: noon.Add(7 * time.Hour), State: store.Cancelled},
	}
	for i := range bookings {
		b := &bookings[i]
		b.Link, b.HoldEnds = "link-"+b.ID, now.Add(time.Hour)
		if b.State == store.Expired {
			b.HoldEnds = now
		}
		b.Name, b.Email, b.Phone, b.Note, b.Zone = "Name of "+b.ID, " "+b.ID+"@Example.com", "+1 555 0100", "a note", "America/Chicago"
		if migrations >= 3 {
			b.NotSent = b.ID == "call"
			if b.ID == "reminded" || b.ID == "cancelled" {
				b.Moved = b.Start.Add(30 * time.Minute)
			}
		}
		b.Taken = migrations >= 4 && b.ID == "gone"
		// The cancelled one was stored before there was a fix.
		if migrations >= 5 && b.ID != "cancelled" {
			b.Fix = "fix-" + b.ID
		}
		if migrations >= 7 && b.ID != "marked" && b.ID != "expired" {
			b.Tracking = codeOne
		}
		// The held one has none yet, and the call the standing one.
		if migrations >= 6 && b.ID != "held" && b.ID != "call" {
			b.MeetURL = "https://meet.example.com/" + b.ID
		}
	}
	return bookings
}

// earlierTellings is what the rows of insertEarlier leave untold: a call, and
// the cancellation of one told as standing. The call reminded was told, and the
// code of the one that started is unknown.
func (f *fixture) earlierTellings(migrations int) []store.Telling {
	if migrations < 7 {
		return nil
	}
	now := f.clock()
	return []store.Telling{
		{Booking: "call", Code: codeOne, Start: noon.Add(4 * time.Hour), Confirmed: now.Add(-30 * time.Minute)},
		{Booking: "cancelled", Code: codeOne, Start: noon.Add(6*time.Hour + 30*time.Minute), Confirmed: now.Add(-30 * time.Minute), Cancelled: now.Add(-20 * time.Minute)},
	}
}

// insertEarlier writes the rows of earlier, with opened hours, emails and
// counts beside them, by statements that name every column of so many
// migrations and no other.
func (f *fixture) insertEarlier(migrations int) {
	f.t.Helper()
	now := f.clock()
	insert := func(q string, args ...any) {
		f.t.Helper()
		ok(f.t, f.write(q, args...))
	}
	for _, start := range []time.Time{noon, noon.Add(8 * time.Hour), noon.Add(9 * time.Hour)} {
		insert("INSERT INTO times (start) VALUES (?)", start.UnixMilli())
	}
	for _, b := range f.earlier(migrations) {
		// The hold that ended was never put away.
		state := b.State
		if b.ID == "ended" {
			state = store.Held
		}
		live := state == store.Held || state == store.Scheduled
		row := []any{b.ID, b.Link, b.Start.UnixMilli(), state, live, b.HoldEnds.UnixMilli(), b.Event, b.ID == "reminded", b.Name, b.Email, b.ID + "@example.com", b.Phone, b.Note, b.Zone}
		columns := "id, link, start, state, live, hold_ends, event, reminded, name, email, email_key, phone, note, zone"
		if migrations >= 3 {
			columns += ", was_scheduled, not_sent, moved"
			row = append(row, b.ID == "cancelled", b.NotSent, sql.NullInt64{Int64: b.Moved.UnixMilli(), Valid: !b.Moved.IsZero()})
		}
		if migrations >= 4 {
			columns += ", taken"
			row = append(row, b.Taken)
		}
		if migrations >= 5 {
			columns += ", fix"
			row = append(row, sql.NullString{String: b.Fix, Valid: b.Fix != ""})
		}
		if migrations >= 6 {
			columns += ", meet_url"
			row = append(row, sql.NullString{String: b.MeetURL, Valid: b.MeetURL != ""})
		}
		if migrations >= 7 {
			columns += ", tracking, confirmed, cancelled, told_start, told_cancelled, unknown_code"
			called := b.State == store.Scheduled || b.ID == "cancelled"
			row = append(row, sql.NullString{String: b.Tracking, Valid: b.Tracking != ""},
				sql.NullInt64{Int64: now.Add(-30 * time.Minute).UnixMilli(), Valid: called},
				sql.NullInt64{Int64: now.Add(-20 * time.Minute).UnixMilli(), Valid: b.State == store.Cancelled},
				sql.NullInt64{Int64: b.Moved.UnixMilli(), Valid: b.ID == "reminded" || b.ID == "cancelled"},
				false, b.ID == "started")
		}
		insert("INSERT INTO bookings ("+columns+") VALUES (?"+strings.Repeat(", ?", len(row)-1)+")", row...)
	}
	insert("INSERT INTO mails (id, kind, booking, attempts, due) VALUES (3, 'confirm', 'held', 0, ?), (4, 'owner-scheduled', 'call', 2, ?), (7, 'reminder', 'reminded', 5, ?)",
		now.UnixMilli(), now.Add(4*time.Minute).UnixMilli(), now.Add(-time.Minute).UnixMilli())
	insert("INSERT INTO counted (kind, address, at) VALUES ('request', '192.0.2.1', ?), ('request', '192.0.2.1', ?), ('request', '192.0.2.2', ?), ('email', '', ?), ('email', '', ?)",
		now.Add(-59*time.Minute).UnixMilli(), now.UnixMilli(), now.UnixMilli(), now.Add(-23*time.Hour).UnixMilli(), now.UnixMilli())
}

// answersEarlier checks that the store answers by the rows of insertEarlier,
// with limits of 2 requests, 4 holds and 4 emails.
func (f *fixture) answersEarlier(migrations int) {
	t := f.t
	t.Helper()
	start := f.clock()
	bookings := f.earlier(migrations)
	byID := map[string]store.Booking{}
	for _, b := range bookings {
		byID[b.ID] = b
		eq(t, f.byID(b.ID), b)
		eq(t, must(f.s.ByLink(ctx, b.Link))(t), b)
		if b.Fix != "" {
			eq(t, must(f.s.ByFix(ctx, b.Fix))(t), b)
		}
	}
	eq(t, must(f.s.Marked(ctx))(t), []store.Booking{byID["marked"], byID["ended"], byID["expired"], byID["call"], byID["reminded"], byID["cancelled"]})
	f.untold(f.earlierTellings(migrations)...)
	hours := []store.Hour{}
	for _, b := range bookings[:8] {
		hours = append(hours, store.Hour{Start: b.Start, Opened: b.ID == "held", Booking: &b})
	}
	hours = append(hours, store.Hour{Start: noon.Add(8 * time.Hour), Opened: true}, store.Hour{Start: noon.Add(9 * time.Hour), Opened: true})
	eq(t, must(f.s.Hours(ctx, bookings[0].Start))(t), hours)

	// The emails, each with its attempts and at its time, and no other.
	next := func(want store.Mail) {
		t.Helper()
		m, found, err := f.s.NextMail(ctx)
		ok(t, err)
		eq(t, found, want != store.Mail{})
		eq(t, m, want)
	}
	next(store.Mail{ID: 7, Kind: store.MailReminder, Booking: "reminded", Attempts: 5})
	ok(t, f.s.MailDone(ctx, store.Mail{ID: 7, Kind: store.MailReminder, Booking: "reminded"}, true))
	next(store.Mail{ID: 3, Kind: store.MailConfirm, Booking: "held"})
	ok(t, f.s.MailDone(ctx, store.Mail{ID: 3, Kind: store.MailConfirm, Booking: "held"}, true))
	f.set(start.Add(4*time.Minute - time.Millisecond))
	next(store.Mail{})
	f.set(start.Add(4 * time.Minute))
	last := store.Mail{ID: 4, Kind: store.MailOwnerScheduled, Booking: "call", Attempts: 2}
	next(last)
	ok(t, f.s.MailFailed(ctx, last, false))
	f.advance(8*time.Minute - time.Millisecond)
	next(store.Mail{})
	f.advance(time.Millisecond)
	last.Attempts = 3
	next(last)
	ok(t, f.s.MailDone(ctx, last, true))
	f.set(noon.Add(-time.Hour))
	next(store.Mail{})
	f.set(start)

	// The counts: two requests of one address, one of the other, two emails.
	errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)
	ok(t, f.s.Admit(ctx, "192.0.2.2"))
	errIs(t, f.s.Admit(ctx, "192.0.2.2"), store.ErrLimit)
	f.advance(time.Minute)
	ok(t, f.s.Admit(ctx, "192.0.2.1"))
	errIs(t, f.s.Admit(ctx, "192.0.2.1"), store.ErrLimit)

	// What was reminded, and what was not.
	eq(t, must(f.s.Remind(ctx, "reminded"))(t), false)
	eq(t, must(f.s.Remind(ctx, "call"))(t), true)
	eq(t, f.drain(), []queued{{store.MailReminder, "call"}})

	// The two emails counted leave room for two: one of a new hold, and one that
	// tells an address of the booking it has.
	must(f.s.Hold(ctx, request("new@example.com", noon.Add(8*time.Hour))))(t)
	for _, want := range []error{store.ErrHeld, store.ErrLimit} {
		_, err := f.s.Hold(ctx, request("HELD@example.com", noon.Add(9*time.Hour)))
		errIs(t, err, want)
	}

	// No attempt was made at the starting email of a call: it has them all.
	for _, id := range []string{"call", "reminded"} {
		b := f.byID(id)
		f.set(b.Start.Add(-store.StartingBefore))
		f.takes(time.Time{}, b, 1)
		f.takes(time.Time{}, b, 2)
		f.takesNone(time.Time{})
	}
}

// R-C63O-XFHZ
func TestRecordsOutliveTheChangeOfSchema(t *testing.T) {
	files := []string{"0001_scheduler.sql", "0002_drop_accounts.sql", "0003_own_email.sql", "0004_time_taken.sql", "0005_fix.sql", "0006_meet_link.sql", "0007_tracking.sql"}
	accounts := "INSERT INTO accounts (email, user_id) VALUES ('owner@example.com', 'u-1'), ('b@example.com', 'u-2')"
	for name, tc := range map[string]struct {
		migrations int
		statements []string
	}{
		"accounts empty":     {1, nil},
		"accounts with rows": {1, []string{accounts}},
		"accounts dropped":   {2, nil},
		"own email":          {3, nil},
		"time taken":         {4, nil},
		"fix":                {5, nil},
		"meet link":          {6, nil},
		"tracking":           {7, nil},
	} {
		t.Run(name, func(t *testing.T) {
			earlier := fstest.MapFS{}
			for _, file := range files[:tc.migrations] {
				earlier[file] = &fstest.MapFile{Data: must(fs.ReadFile(scheduler.Migrations(), file))(t)}
			}
			f := newFixtureOver(t, earlier, 2, 4, 4)
			for _, q := range tc.statements {
				ok(t, f.write(q))
			}
			f.insertEarlier(tc.migrations)
			f.migrations = scheduler.Migrations()
			f.reopen()
			f.answersEarlier(tc.migrations)
		})
	}
}

// R-C7BL-B78O: the releases before this one write on this schema.
func TestTheReleasesBeforeWriteOnThisSchema(t *testing.T) {
	for migrations := 1; migrations <= 7; migrations++ {
		f := newFixture(t, 2, 4, 4)
		f.insertEarlier(migrations)
		f.answersEarlier(migrations)
	}
}

// R-H98J-141Z R-HFTS-VEHE R-F80N-F81N R-HMNF-8L7M R-VYM1-XSBP R-CL53-OPTF R-CMD0-2HK4
// R-C2FZ-S49W R-C3NW-5W0L: the database starts to refuse transactions while a
// change is being made. One made in one transaction is there whole or not at
// all, and says which.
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
			r.Fix = first.Fix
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
			return func() error { _, err := f.s.Schedule(ctx, b.ID, ownLink); return err }, func(made bool) {
				want, mails := b, []queued{}
				if made {
					want.State, want.MeetURL = store.Scheduled, ownLink
					mails = []queued{{store.MailScheduled, b.ID}, {store.MailOwnerScheduled, b.ID}}
				}
				eq(f.t, f.byID(b.ID), want)
				eq(f.t, f.drain(), mails)
			}
		},
		"taken": func(f *fixture) (func() error, func(bool)) {
			b := f.hold("dana@example.com", noon)
			f.drain()
			return func() error { _, err := f.s.MarkTaken(ctx, b.ID); return err }, func(made bool) {
				want := b
				if made {
					want.State, want.Taken = store.Cancelled, true
				}
				eq(f.t, f.byID(b.ID), want)
				eq(f.t, f.drain(), []queued{})
			}
		},
		"move": func(f *fixture) (func() error, func(bool)) {
			b := f.call("dana@example.com", noon)
			f.drain()
			return func() error { return f.s.Move(ctx, b.ID, hours[1]) }, func(made bool) {
				moved, mails := time.Time{}, []queued{}
				if made {
					moved, mails = hours[1], []queued{{store.MailOwnerMoved, b.ID}}
				}
				eq(f.t, f.byID(b.ID).Moved, moved)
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
		"take starting": func(f *fixture) (func() error, func(bool)) {
			b := f.call("dana@example.com", noon)
			f.set(noon.Add(-store.StartingBefore))
			return func() error { _, _, err := f.s.TakeStarting(ctx, time.Time{}); return err }, func(made bool) {
				if made {
					f.takes(time.Time{}, b, 2)
					f.takesNone(time.Time{})
					return
				}
				f.takes(time.Time{}, b, 1)
				f.takes(time.Time{}, b, 2)
			}
		},
		"starting done": func(f *fixture) (func() error, func(bool)) {
			b := f.call("dana@example.com", noon)
			f.drain()
			ok(f.t, f.s.MailFailed(ctx, f.queue(store.MailScheduled, b.ID), true))
			f.set(noon.Add(-store.StartingBefore))
			return func() error { return f.s.StartingDone(ctx, b.ID, true) }, func(made bool) {
				eq(f.t, f.byID(b.ID).NotSent, !made)
				// The one reminder is queued only when it was not recorded.
				eq(f.t, must(f.s.Remind(ctx, b.ID))(f.t), !made)
				if made {
					f.takesNone(time.Time{})
					eq(f.t, f.drain(), []queued{})
					return
				}
				f.takes(time.Time{}, b, 1)
				eq(f.t, f.drain(), []queued{{store.MailScheduled, b.ID}, {store.MailReminder, b.ID}})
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

// R-XC4B-EWHY: a cancelled Hold gives up the database while Rand is still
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
