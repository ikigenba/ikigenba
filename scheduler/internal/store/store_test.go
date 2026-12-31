package store_test

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"io"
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
	d    *db.DB
	cfg  store.Config
	rand *sequence
	now  time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, rand: &sequence{}, now: time.Date(2030, 3, 4, 13, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return f.now }
	d, err := db.Open(t.Context(), db.Config{Path: filepath.Join(t.TempDir(), "scheduler.db"), Migrations: scheduler.Migrations(), Now: clock, Service: "scheduler", Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	f.d = d
	f.cfg = store.Config{Now: clock, Rand: f.rand, Notice: when.Notice{Days: 0, Zone: time.UTC}, RequestsPerHour: 1, MaxHolds: 100, EmailsPerDay: 100}
	f.Store = store.New(d, f.cfg)
	return f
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
	if unreachable == "" || strings.Contains(unreachable, "\n") {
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

// R-BXKE-91B4
func TestMethods(t *testing.T) {
	var _ methods = newFixture(t).Store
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

// R-AB0H-FTUF: each secret spells 16 of the bytes the random source gave, and
// nothing else of any booking depends on them.
func TestSecrets(t *testing.T) {
	// made makes three bookings, the last in place of the first, with the
	// random bytes from one place up to another inverted.
	made := func(from, to int) ([]store.Booking, []byte) {
		f := newFixture(t)
		f.rand.from, f.rand.to = from, to
		first := f.hold(request("dana@example.com", noon))
		other := f.hold(request("other@example.com", noon.Add(time.Hour)))
		r := request("dana.b@example.com", noon)
		r.Fix = first.Fix
		return []store.Booking{first, other, f.hold(r)}, f.rand.given
	}
	want, given := made(0, 0)
	for i := range want {
		for _, secret := range []func(*store.Booking) *string{
			func(b *store.Booking) *string { return &b.Link },
			func(b *store.Booking) *string { return &b.Fix },
		} {
			text := *secret(&want[i])
			eq(t, store.IsSecret(text), true)
			spelled := must(base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(text)))(t)
			eq(t, len(spelled), 16)
			at := bytes.Index(given, spelled)
			if at < 0 {
				t.Fatalf("%q spells no bytes of the random source", text)
			}
			got, _ := made(at, at+16)
			eq(t, *secret(&got[i]) == text, false)
			*secret(&got[i]) = text
			eq(t, got, want)
		}
	}
}

// R-DGHA-LBEX: every booking the store returns tells the state now, and nothing
// runs between the hold and its end but the clock.
func TestHoldEnds(t *testing.T) {
	for name, tc := range map[string]struct{ start, lasts time.Duration }{
		"after HoldFor":            {store.HoldFor + time.Hour, store.HoldFor},
		"at the start of its hour": {time.Hour, time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			ctx := t.Context()
			made := f.now
			start := made.Add(tc.start)
			b := f.hold(request("dana@example.com", start))
			eq(t, b.State, store.Held)
			// With a Confirm tried, the lists have it before and after its end.
			eq(t, must(f.Mark(ctx, b.ID))(t).State, store.Held)
			reads := func(want string) {
				t.Helper()
				eq(t, must(f.ByID(ctx, b.ID))(t).State, want)
				eq(t, must(f.ByLink(ctx, b.Link))(t).State, want)
				eq(t, must(f.ByFix(ctx, b.Fix))(t).State, want)
				marked := must(f.Marked(ctx))(t)
				eq(t, len(marked), 1)
				eq(t, marked[0].State, want)
				hours := must(f.Hours(ctx, start))(t)
				eq(t, len(hours), 1)
				eq(t, hours[0].Booking.State, want)
			}
			f.now = made.Add(tc.lasts - time.Millisecond)
			reads(store.Held)
			f.now = made.Add(tc.lasts)
			reads(store.Expired)
			eq(t, must(f.Mark(ctx, b.ID))(t).State, store.Expired)
			eq(t, must(f.Schedule(ctx, b.ID, ""))(t).State, store.Expired)
			eq(t, must(f.MarkTaken(ctx, b.ID))(t).State, store.Expired)
			refused, err := f.Cancel(ctx, b.ID, false)
			errIs(t, err, store.ErrNotCancellable)
			eq(t, refused.State, store.Expired)
			ok(t, f.Unmark(ctx, b.ID))
			eq(t, must(f.Hours(ctx, start))(t), []store.Hour{{Start: start, Opened: true}})
		})
	}
}

// R-DGHA-LBEX: the hour of an ended hold is another's at once, or, when a
// Confirm was tried, once its event is known to be gone.
func TestEndedHoldFreesItsHour(t *testing.T) {
	for name, tried := range map[string]bool{"no Confirm tried": false, "a Confirm tried": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			ctx := t.Context()
			b := f.hold(request("dana@example.com", noon))
			if tried {
				must(f.Mark(ctx, b.ID))(t)
			}
			f.now = f.now.Add(store.HoldFor)
			other := request("other@example.com", noon)
			if tried {
				_, err := f.Hold(ctx, other)
				errIs(t, err, store.ErrTaken)
				ok(t, f.Unmark(ctx, b.ID))
			}
			eq(t, must(f.Hold(ctx, other))(t).State, store.Held)
		})
	}
}
