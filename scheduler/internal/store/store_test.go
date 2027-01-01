package store_test

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// noon is an hour three days after every fixture's first now.
var noon = time.Date(2030, 3, 7, 12, 0, 0, 0, time.UTC)

// sequence is a random source whose every eight bytes differ, and which keeps
// what it gave. The bytes from one place up to another it gives inverted.
type sequence struct {
	n        uint64
	given    []byte
	from, to int
}

func (r *sequence) Read(p []byte) (int, error) {
	for i := range p {
		if i%8 == 0 {
			r.n++
		}
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], r.n*0x9e3779b97f4a7c15)
		p[i] = b[i%8]
		if at := len(r.given) + i; at >= r.from && at < r.to {
			p[i] = ^p[i]
		}
	}
	r.given = append(r.given, p...)
	return len(p), nil
}

// fixture is a store over a database of its own, with a clock the test sets.
type fixture struct {
	*store.Store
	t    *testing.T
	path string
	d    *db.DB
	cfg  store.Config
	rand *sequence
	now  time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, rand: &sequence{}, now: time.Date(2030, 3, 4, 13, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return f.now }
	f.path = filepath.Join(t.TempDir(), "scheduler.db")
	f.cfg = store.Config{Now: clock, Rand: f.rand, Notice: when.Notice{Days: 0, Zone: time.UTC}, RequestsPerHour: 1, MaxHolds: 100, EmailsPerDay: 100,
		Write: func(kind string, b store.Booking, _ time.Time) ([]byte, error) { return []byte(kind + " " + b.ID), nil }}
	f.reopen(scheduler.Migrations())
	return f
}

// reopen opens the database, closed first when it is open, with those migrations,
// and a store over it, as another start does.
func (f *fixture) reopen(migrations fs.FS) {
	f.t.Helper()
	if f.d != nil {
		ok(f.t, f.d.Close())
	}
	d, err := db.Open(f.t.Context(), db.Config{Path: f.path, Migrations: migrations, Now: f.cfg.Now, Service: "scheduler", Stderr: io.Discard})
	ok(f.t, err)
	f.t.Cleanup(func() {
		if err := d.Close(); err != nil {
			f.t.Error(err)
		}
	})
	f.d, f.Store = d, store.New(d, f.cfg)
}

func request(email string, start time.Time) store.Request {
	return store.Request{Start: start, Name: "Dana", Email: email, Phone: "+1 555 0100", Note: "a note", Zone: "America/Chicago"}
}

// hold opens an hour and holds it.
func (f *fixture) hold(r store.Request) store.Booking {
	f.t.Helper()
	must(f.Open(f.t.Context(), []time.Time{r.Start}))(f.t)
	return must(f.Hold(f.t.Context(), r))(f.t)
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		ok(t, err)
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

// R-R8IA-MLUR
func TestConstants(t *testing.T) {
	const (
		held, scheduled, cancelled, expired string        = store.Held, store.Scheduled, store.Cancelled, store.Expired
		holdFor, requestWindow, emailWindow time.Duration = store.HoldFor, store.RequestWindow, store.EmailWindow
		remind, starting, sendFor           time.Duration = store.RemindBefore, store.StartingBefore, store.SendFor
		_, _, _, _                          store.Result  = store.Sent, store.Failed, store.Refused, store.Unknown
		confirm, already, confirmed, moved  string        = store.MailConfirm, store.MailAlready, store.MailScheduled, store.MailMoved
		reminder, soon, gone                string        = store.MailReminder, store.MailStarting, store.MailCancelled
		ownerScheduled, ownerCancelled      string        = store.MailOwnerScheduled, store.MailOwnerCancelled
	)
	eq(t, []string{held, scheduled, cancelled, expired}, []string{"held", "scheduled", "cancelled", "expired"})
	eq(t, []time.Duration{holdFor, requestWindow, emailWindow, remind, starting, sendFor},
		[]time.Duration{2 * time.Hour, time.Hour, 24 * time.Hour, 24 * time.Hour, 15 * time.Minute, 24 * time.Hour})
	eq(t, reflect.TypeFor[store.Result]().Kind(), reflect.String)
	if reflect.TypeFor[store.Result]() == reflect.TypeFor[string]() {
		t.Error("a result is of no type of its own")
	}
	// As values of any they keep the type they have by themselves.
	eq(t, []any{store.Sent, store.Failed, store.Refused, store.Unknown}, []any{store.Result("sent"), store.Result("failed"), store.Result("refused"), store.Result("unknown")})
	eq(t, []string{confirm, already, confirmed, moved, reminder, soon, gone, ownerScheduled, ownerCancelled},
		[]string{"confirm", "already-booked", "scheduled", "moved", "reminder", "starting", "cancelled", "owner-scheduled", "owner-cancelled"})
}

// fields are those of a struct in their order, each with its type.
func fields[T any]() []string {
	var all []string
	for f := range reflect.TypeFor[T]().Fields() {
		all = append(all, f.Name+" "+f.Type.String())
	}
	return all
}

// R-R9Q7-0DLG
func TestTypes(t *testing.T) {
	func(func(*db.DB, store.Config) *store.Store) {}(store.New)
	eq(t, fields[store.Config](), []string{
		"Now func() time.Time", "Rand io.Reader", "Notice when.Notice", "RequestsPerHour int", "MaxHolds int", "EmailsPerDay int",
		"Write func(string, store.Booking, time.Time) ([]uint8, error)",
	})
	eq(t, fields[store.Booking](), []string{
		"ID string", "Link string", "Fix string", "Start time.Time", "Minutes int", "State string", "HoldEnds time.Time",
		"Name string", "Email string", "Phone string", "Note string", "Zone string", "Event bool", "Taken bool", "NotSent bool", "MeetURL string", "Tracking string",
	})
	eq(t, fields[store.Request](), []string{
		"Start time.Time", "Name string", "Email string", "Phone string", "Note string", "Zone string", "Fix string", "Tracking string",
	})
	eq(t, fields[store.Hour](), []string{"Start time.Time", "Opened bool", "Booking *store.Booking"})
	eq(t, fields[store.Mail](), []string{"ID int64", "Kind string", "Booking string", "Attempts int", "Message []uint8"})
	eq(t, fields[store.Telling](), []string{"Booking string", "Code string", "Start time.Time", "Confirmed time.Time", "Cancelled time.Time"})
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
	Schedule(ctx context.Context, id, meetURL string, r store.Result) (store.Booking, error)
	Cancel(ctx context.Context, id string, byOwner bool) (store.Booking, error)
	Change(ctx context.Context, id string, start time.Time, minutes int) (store.Booking, error)
	Marked(ctx context.Context) ([]store.Booking, error)
	Unmark(ctx context.Context, id string) error
	Trigger(ctx context.Context) (next time.Time, err error)
	TakeMail(ctx context.Context, trying []int64) (m store.Mail, next time.Time, ok bool, err error)
	MailDone(ctx context.Context, m store.Mail, r store.Result) (gaveUp bool, err error)
	NextTelling(ctx context.Context, after string) (store.Telling, bool, error)
	Told(ctx context.Context, t store.Telling, known bool) error
}

// R-CJ7D-Q6IT
func TestMethods(t *testing.T) {
	var _ methods = newFixture(t).Store
	func(func(a, b string) bool) {}(store.SameAddress)
	func(func(store.Booking) time.Time) {}(store.Booking.End)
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
	if unreachable == "" || strings.Contains(unreachable, "\n") {
		t.Fatalf("copy %q", unreachable)
	}
}

// R-IJV1-CU37
func TestIsSecret(t *testing.T) {
	const secret = "abcdefghijklmnopqrstuvwxyz"
	for _, i := range []int{0, 13, 25} {
		for c := range 256 {
			text := secret[:i] + string([]byte{byte(c)}) + secret[i+1:]
			if got, want := store.IsSecret(text), c >= 'a' && c <= 'z' || c >= '2' && c <= '7'; got != want {
				t.Errorf("%q: %v, want %v", text, got, want)
			}
		}
	}
	for _, text := range []string{"", secret[1:], secret + "a"} {
		eq(t, store.IsSecret(text), false)
	}
}
