package calls_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

func TestConstantsAndErrors(t *testing.T) {
	// R-7292-CUOI
	const (
		every, fresh, remind                 time.Duration = calls.Every, calls.Fresh, calls.RemindBefore
		open, soon, held, scheduled, blocked string        = calls.Open, calls.Soon, calls.Held, calls.Scheduled, calls.Blocked
	)
	wantEqual(t, "durations", []time.Duration{every, fresh, remind}, []time.Duration{2 * time.Minute, 10 * time.Minute, 24 * time.Hour})
	wantEqual(t, "states", []string{open, soon, held, scheduled, blocked}, []string{"open", "soon", "held", "scheduled", "blocked"})
	if calls.ErrBlocked == nil || calls.ErrUnavailable == nil || errors.Is(calls.ErrBlocked, calls.ErrUnavailable) || errors.Is(calls.ErrUnavailable, calls.ErrBlocked) {
		t.Errorf("errors %v and %v, want two distinct ones", calls.ErrBlocked, calls.ErrUnavailable)
	}
}

func TestTypes(t *testing.T) {
	// R-IQW3-V0OJ
	w := newWorld(t)
	// Assigning to these unnamed structs checks the exact fields and order.
	var _ struct {
		Store        *store.Store
		Google       *google.Client
		Settings     settings.Settings
		ServicesPath string
		Telemetry    *telemetry.Writer
		Now          func() time.Time
		After        func(d time.Duration) <-chan time.Time
	} = w.cfg
	b := &store.Booking{ID: "one"}
	var hour struct {
		Start   time.Time
		State   string
		Opened  bool
		Booking *store.Booking
	} = calls.Hour{Start: thursday, State: calls.Held, Opened: true, Booking: b}
	if !hour.Start.Equal(thursday) || hour.State != calls.Held || !hour.Opened || hour.Booking != b {
		t.Errorf("hour %+v", hour)
	}
	build := func(f func(calls.Config) *calls.Engine) *calls.Engine { return f(w.cfg) }
	if build(calls.New) == nil {
		t.Error("New returned nil")
	}
}

func TestMethods(t *testing.T) {
	// R-IS40-8SF8
	w := newWorld(t)
	var e interface {
		Start(ctx context.Context)
		Stop(ctx context.Context)
		Learn(ctx context.Context, c identity.Caller) error
		Ready() bool
		Broken() []string
		Hours(ctx context.Context, from time.Time) ([]calls.Hour, error)
		OpenTimes(ctx context.Context, starts []time.Time) (int, error)
		CloseTimes(ctx context.Context, starts []time.Time) (int, error)
		Request(ctx context.Context, address string, r store.Request) (store.Booking, error)
		Find(ctx context.Context, link string) (store.Booking, error)
		Confirm(ctx context.Context, link string) (store.Booking, error)
		CancelLink(ctx context.Context, link string) (store.Booking, error)
		CancelCall(ctx context.Context, id string) (store.Booking, error)
	} = w.engine
	n, err := e.OpenTimes(t.Context(), []time.Time{thursday, thursday.Add(time.Hour)})
	w.must(err)
	wantEqual(t, "opened", n, 2)
	n, err = e.CloseTimes(t.Context(), []time.Time{thursday})
	w.must(err)
	wantEqual(t, "closed", n, 1)
	wantEqual(t, "closed hour", w.state(thursday), "")
	wantEqual(t, "open hour", w.state(thursday.Add(time.Hour)), calls.Open)
	b := w.held(thursday, "dana@example.com")
	found, err := e.Find(t.Context(), b.Link)
	w.must(err)
	wantEqual(t, "found", found, b)
}

func TestStoreErrorsAreReturned(t *testing.T) {
	// R-ITBW-MK5X
	t.Run("before anything else", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.db.SetFailing(true)
		ctx, e := t.Context(), w.engine
		for name, call := range map[string]func() error{
			"Learn":      func() error { return e.Learn(ctx, identity.Caller{UserID: "new", Email: calendarEmail}) },
			"Hours":      func() error { _, err := e.Hours(ctx, monday); return err },
			"OpenTimes":  func() error { _, err := e.OpenTimes(ctx, []time.Time{thursday}); return err },
			"CloseTimes": func() error { _, err := e.CloseTimes(ctx, []time.Time{thursday}); return err },
			"Request":    func() error { _, err := e.Request(ctx, "192.0.2.1", ask(thursday, "eve@example.com")); return err },
			"Find":       func() error { _, err := e.Find(ctx, b.Link); return err },
			"Confirm":    func() error { _, err := e.Confirm(ctx, b.Link); return err },
			"CancelLink": func() error { _, err := e.CancelLink(ctx, b.Link); return err },
			"CancelCall": func() error { _, err := e.CancelCall(ctx, b.ID); return err },
		} {
			if err := call(); !errors.Is(err, store.ErrUnreachable) {
				t.Errorf("%s: error %v, want %v", name, err, store.ErrUnreachable)
			}
		}
	})
	t.Run("after Google was asked", func(t *testing.T) {
		for _, op := range []string{opList, opInsert} {
			w := newWorld(t)
			b := w.held(thursday, "dana@example.com")
			w.open(thursday.Add(time.Hour))
			w.google.on(op, func(context.Context, request) verdict {
				w.db.SetFailing(true)
				return verdict{}
			})
			_, err := w.engine.Confirm(t.Context(), b.Link)
			wantErr(t, err, store.ErrUnreachable)
			w.db.SetFailing(false)
			if op == opInsert {
				continue
			}
			_, err = w.engine.Request(t.Context(), "192.0.2.1", ask(thursday.Add(time.Hour), "eve@example.com"))
			wantErr(t, err, store.ErrUnreachable)
			w.db.SetFailing(false)
		}
	})
	t.Run("refusals", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.open(thursday.Add(time.Hour))
		ctx, e := t.Context(), w.engine
		_, err := e.Find(ctx, "unknown")
		wantErr(t, err, store.ErrNotFound)
		_, err = e.CancelLink(ctx, "unknown")
		wantErr(t, err, store.ErrNotFound)
		_, err = e.CancelCall(ctx, "unknown")
		wantErr(t, err, store.ErrNotFound)
		_, err = e.CancelCall(ctx, b.ID)
		wantErr(t, err, store.ErrNotCancellable)
		_, err = e.Request(ctx, "192.0.2.1", ask(thursday.Add(time.Hour), "Dana@example.com"))
		wantErr(t, err, store.ErrAlready)
		_, err = e.Request(ctx, "192.0.2.1", ask(thursday, "eve@example.com"))
		wantErr(t, err, store.ErrTaken)
	})
}

func TestLearn(t *testing.T) {
	// R-IVRP-E3NB
	w := newWorld(t)
	learn := func(user, email string) error {
		return w.engine.Learn(t.Context(), identity.Caller{UserID: user, Email: email})
	}
	id := func(email string) string {
		got, err := w.store.UserID(t.Context(), email)
		w.must(err)
		return got
	}
	w.must(learn("calendar-two", "cALENDAR@EXAMPLE.com"))
	w.must(learn("sending-two", "bOT@example.com"))
	w.must(learn("stranger", "stranger@example.com"))
	w.must(learn("", calendarEmail))
	wantEqual(t, "ids", []string{id(calendarEmail), id(sendingEmail), id("stranger@example.com")}, []string{"calendar-two", "sending-two", ""})

	b := w.held(thursday, "dana@example.com")
	_, err := w.engine.Confirm(t.Context(), b.Link)
	w.must(err)
	w.google.awaitSent(t, 1)
	w.scheduled(thursday.Add(time.Hour), "eve@example.com")
	w.google.remove(w.google.ids()[0])
	gone := w.scheduled(thursday.Add(2*time.Hour), "finn@example.com")
	_, err = w.engine.CancelCall(t.Context(), gone.ID)
	w.must(err)
	w.start()
	for op, token := range map[string]string{
		opList: "Bearer token-of-calendar-two", opInsert: "Bearer token-of-calendar-two", opGet: "Bearer token-of-calendar-two",
		opDelete: "Bearer token-of-calendar-two", opSend: "Bearer token-of-sending-two",
	} {
		made := w.google.log(op)
		if len(made) == 0 {
			t.Errorf("no %s request was made", op)
		}
		for _, r := range made {
			wantEqual(t, op+" acts as", r.token, token)
		}
	}
	if total := w.connections.total(); w.connections.asks("calendar-two", calendarEmail)+w.connections.asks("sending-two", sendingEmail) != total {
		t.Error("a token was asked for as another account than the settings'")
	}

	// Once writing to accounts is refused, only a call that would write fails.
	w.must(w.db.Write(t.Context(), refuseAccounts))
	wantErr(t, learn("calendar-three", calendarEmail), store.ErrUnreachable)
	w.must(learn("calendar-two", calendarEmail))
	w.must(learn("stranger", "stranger@example.com"))
	w.must(learn("", sendingEmail))
}

func TestHours(t *testing.T) {
	// R-IZFE-JEVE
	w := newWorld(t)
	ctx := t.Context()
	hour := func(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }
	started := w.scheduled(hour(0), "a@example.com")
	w.open(hour(1))                           // gone by, opened
	ended := w.held(hour(2), "b@example.com") // gone by, and its event may stand
	_, err := w.store.Mark(ctx, ended.ID)
	w.must(err)

	now := hour(3).Add(30 * time.Minute)
	w.open(hour(3))
	later := now.Truncate(time.Hour).Add(72 * time.Hour)
	at := func(n int) time.Time { return later.Add(time.Duration(n) * time.Hour) }
	w.clock.set(now)
	w.open(at(-40)) // 32 hours off: too near
	w.open(now.Add(store.Notice), now.Add(store.Notice+time.Second))
	w.open(at(0))
	w.google.put("lunch", at(1), at(2))
	w.google.put("meeting", at(4), at(5))
	w.open(at(1))
	held := w.held(at(2), "c@example.com")
	w.must(closeHour(w, at(2)))
	cancelled := w.scheduled(at(3), "d@example.com")
	_, err = w.store.Cancel(ctx, cancelled.ID, true)
	w.must(err)
	call := w.scheduled(at(4), "e@example.com")
	w.google.fail(opDelete, 500) // so that the cancelled call's event stays
	w.start()

	hours, err := w.engine.Hours(ctx, hour(0))
	w.must(err)
	find := func(b store.Booking) *store.Booking {
		found := w.booking(b.ID)
		return &found
	}
	want := []calls.Hour{
		{Start: hour(0), State: calls.Scheduled, Opened: true, Booking: find(started)},
		{Start: at(-40), State: calls.Soon, Opened: true},
		{Start: now.Add(store.Notice), State: calls.Soon, Opened: true},
		{Start: now.Add(store.Notice + time.Second), State: calls.Open, Opened: true},
		{Start: at(0), State: calls.Open, Opened: true},
		{Start: at(1), State: calls.Blocked, Opened: true},
		{Start: at(2), State: calls.Held, Opened: false, Booking: find(held)},
		{Start: at(3), State: calls.Blocked, Opened: true},
		{Start: at(4), State: calls.Scheduled, Opened: true, Booking: find(call)},
	}
	wantEqual(t, "hours", describe(hours), describe(want))
	hours, err = w.engine.Hours(ctx, at(3))
	w.must(err)
	wantEqual(t, "hours from later on", describe(hours), describe(want[7:]))

	// The hold ends by the clock alone, and its hour with it.
	w.clock.advance(store.HoldFor)
	wantEqual(t, "an ended hold's closed hour", w.state(at(2)), "")
	// A conflict tells before nearness.
	w.clock.set(at(1).Add(-time.Hour))
	wantEqual(t, "a near hour that conflicts", w.state(at(1)), calls.Blocked)
}

func closeHour(w *world, start time.Time) error {
	_, err := w.store.Close(w.t.Context(), []time.Time{start})
	return err
}

// described is an hour with its booking in place of a pointer to it.
type described struct {
	start   string
	state   string
	opened  bool
	booking store.Booking
}

func describe(hours []calls.Hour) []described {
	var out []described
	for _, h := range hours {
		d := described{start: h.Start.UTC().String(), state: h.State, opened: h.Opened}
		if h.Booking != nil {
			d.booking = *h.Booking
		}
		out = append(out, d)
	}
	return out
}

func TestReady(t *testing.T) {
	// R-BPWZ-IONA
	w := newWorld(t)
	w.open(thursday)
	ready := func(what string, want bool) {
		t.Helper()
		wantEqual(t, "ready "+what, w.engine.Ready(), want)
	}
	ready("before any contact", false)
	b, err := w.engine.Request(t.Context(), "192.0.2.1", ask(thursday, "dana@example.com"))
	w.must(err)
	ready("with both accounts working and no pass", false)
	w.start()
	ready("after a pass", true)
	w.clock.advance(calls.Fresh - time.Second)
	ready("just before the times are stale", true)
	w.clock.advance(time.Second)
	ready("once they are", false)
	w.pass()
	ready("after another pass", true)

	w.google.fail(opList, 503)
	_, err = w.engine.Confirm(t.Context(), b.Link)
	wantErr(t, err, calls.ErrUnavailable)
	ready("after a visitor's contact failed", false)
	w.google.on(opList, nil)
	w.google.fail(opInsert, 400)
	_, err = w.engine.Confirm(t.Context(), b.Link)
	wantErr(t, err, calls.ErrUnavailable)
	ready("after an insert was refused for what it is", true)
	w.google.fail(opInsert, 500)
	_, err = w.engine.Confirm(t.Context(), b.Link)
	wantErr(t, err, calls.ErrUnavailable)
	ready("after an insert failed", false)
	w.google.on(opInsert, nil)
	w.google.fail(opSend, 400)
	_, err = w.engine.Confirm(t.Context(), b.Link)
	w.must(err)
	w.pass()
	ready("after an email was refused for what it is", true)
	w.google.fail(opList, 400)
	w.pass()
	ready("after the list was refused", false)
	w.google.on(opList, nil)
	w.pass()
	ready("after the list was read", true)
	w.connections.set(sendingUser, 404)
	w.pass()
	ready("with the sending account not connected", false)
	w.connections.set(sendingUser, 0)
	w.pass()
	ready("with it connected again", true)
	w.google.fail(opSend, 503)
	_, err = w.engine.CancelLink(t.Context(), b.Link)
	w.must(err)
	w.google.await(t, opSend, 3)
	w.pass()
	w.clock.advance(calls.Every)
	w.pass() // the check succeeds and then the email fails again
	ready("after an email failed", false)
}

func TestBroken(t *testing.T) {
	// R-J1V7-AYCS
	w := newWorld(t)
	broken := func(what string, want ...string) {
		t.Helper()
		got := w.engine.Broken()
		if got == nil || !slices.Equal(got, want) {
			t.Errorf("broken %s: %#v, want %v", what, got, want)
		}
	}
	w.must(w.store.Learn(t.Context(), sendingEmail, ""))
	broken("before any contact")
	w.start()
	broken("with no user id for the sending account", sendingEmail)
	w.must(w.engine.Learn(t.Context(), identity.Caller{UserID: sendingUser, Email: "bot@example.com"}))
	broken("until the next pass", sendingEmail)
	w.pass()
	broken("after it")
	w.clock.advance(calls.Fresh - time.Second)
	broken("while the times are fresh")
	w.clock.advance(time.Second)
	broken("once they are stale", calendarEmail)
	w.google.fail(opList, 500)
	w.connections.set(sendingUser, 409)
	w.pass()
	broken("with both failing", calendarEmail, sendingEmail)
	w.google.on(opList, nil)
	w.pass()
	broken("with the calendar back", sendingEmail)

	t.Run("one account for both", func(t *testing.T) {
		w := newWorld(t)
		w.cfg.Settings.SendingAccount = calendarEmail
		w.engine = w.newEngine()
		w.connections.set(calendarUser, 500)
		w.start()
		wantEqual(t, "broken", w.engine.Broken(), []string{calendarEmail})
	})
	t.Run("a calendar never reached is not stale", func(t *testing.T) {
		w := newWorld(t)
		w.google.fail(opList, 500)
		w.start()
		wantEqual(t, "broken", w.engine.Broken(), []string{calendarEmail})
	})
}

func TestTimesChangedAndAccountChanged(t *testing.T) {
	// R-L5GZ-0QBU
	w := newWorld(t)
	later := thursday.Add(time.Hour)
	for _, starts := range [][]time.Time{{thursday, later}, {thursday}, {}} {
		_, err := w.engine.OpenTimes(t.Context(), starts)
		w.must(err)
	}
	for _, starts := range [][]time.Time{{thursday}, {thursday}} {
		_, err := w.engine.CloseTimes(t.Context(), starts)
		w.must(err)
	}
	w.wantRecorded("times.changed",
		telemetry.Attrs{"change": "opened", "hours": int64(2)},
		telemetry.Attrs{"change": "closed", "hours": int64(1)})

	calendar := func(working bool) telemetry.Attrs { return telemetry.Attrs{"account": "calendar", "working": working} }
	sending := func(working bool) telemetry.Attrs { return telemetry.Attrs{"account": "sending", "working": working} }
	w.connections.set(sendingUser, 404)
	w.start() // the calendar goes from none to success, which is no change
	w.wantRecorded("account.changed", sending(false))
	w.pass()
	w.connections.set(sendingUser, 0)
	w.google.fail(opList, 500)
	w.pass()
	w.pass()
	w.google.on(opList, nil)
	w.pass()
	w.pass()
	w.wantRecorded("account.changed", sending(false), calendar(false), sending(true), calendar(true))
}
