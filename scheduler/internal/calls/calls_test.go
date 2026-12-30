package calls_test

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

func TestConstantsAndErrors(t *testing.T) {
	// R-CC76-UA7G
	const (
		every, starting, fresh, remind          time.Duration = calls.Every, calls.StartingEvery, calls.Fresh, calls.RemindBefore
		open, soon, held, scheduled, blocked    string        = calls.Open, calls.Soon, calls.Held, calls.Scheduled, calls.Blocked
		unknown, working, refusing, unavailable string        = calls.GoogleUnknown, calls.GoogleWorking, calls.GoogleRefusing, calls.GoogleUnavailable
	)
	wantEqual(t, "durations", []time.Duration{every, starting, fresh, remind}, []time.Duration{2 * time.Minute, 30 * time.Second, 10 * time.Minute, 24 * time.Hour})
	wantEqual(t, "states", []string{open, soon, held, scheduled, blocked}, []string{"open", "soon", "held", "scheduled", "blocked"})
	wantEqual(t, "states of Google", []string{unknown, working, refusing, unavailable}, []string{"unknown", "working", "refusing", "unavailable"})
	if calls.ErrUnavailable == nil {
		t.Error("ErrUnavailable is nil")
	}
}

func TestTypes(t *testing.T) {
	// R-HOD3-JSO9
	w := newWorld(t)
	// Assigning to these unnamed structs checks the exact fields and order.
	var _ struct {
		Store     *store.Store
		Google    *google.Client
		Campaigns *campaigns.Client
		Settings  settings.Settings
		Telemetry *telemetry.Writer
		Now       func() time.Time
		After     func(d time.Duration) <-chan time.Time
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
	// R-HPKZ-XKEY
	w := newWorld(t)
	var e interface {
		Start(ctx context.Context)
		Stop(ctx context.Context)
		Ready() bool
		Google() calls.Google
		Hours(ctx context.Context, from time.Time) ([]calls.Hour, error)
		OpenTimes(ctx context.Context, starts []time.Time) (int, error)
		CloseTimes(ctx context.Context, starts []time.Time) (int, error)
		Request(ctx context.Context, address string, r store.Request) (store.Booking, error)
		Find(ctx context.Context, link string) (store.Booking, error)
		FindFix(ctx context.Context, secret string) (store.Booking, error)
		Confirm(ctx context.Context, link string) (store.Booking, error)
		CancelLink(ctx context.Context, link string) (store.Booking, error)
		CancelCall(ctx context.Context, id string) (store.Booking, error)
		Trackings(ctx context.Context, codes []string) (map[string]campaigns.Tracking, error)
	} = w.engine
	denied := &google.DeniedError{Status: 401}
	// Assigning to this unnamed struct checks the exact fields and order.
	var state struct {
		State  string
		Denied *google.DeniedError
	} = calls.Google{State: calls.GoogleRefusing, Denied: denied}
	if state.State != calls.GoogleRefusing || state.Denied != denied {
		t.Errorf("Google %+v", state)
	}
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
	found, err = e.FindFix(t.Context(), b.Fix)
	w.must(err)
	wantEqual(t, "found by its fix", found, b)
}

func TestStoreErrorsAreReturned(t *testing.T) {
	// R-ITBW-MK5X
	t.Run("before anything else", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.db.SetFailing(true)
		ctx, e := t.Context(), w.engine
		for name, call := range map[string]func() error{
			"Hours":      func() error { _, err := e.Hours(ctx, monday); return err },
			"OpenTimes":  func() error { _, err := e.OpenTimes(ctx, []time.Time{thursday}); return err },
			"CloseTimes": func() error { _, err := e.CloseTimes(ctx, []time.Time{thursday}); return err },
			"Request":    func() error { _, err := e.Request(ctx, "192.0.2.1", ask(thursday, "eve@example.com")); return err },
			"Find":       func() error { _, err := e.Find(ctx, b.Link); return err },
			"FindFix":    func() error { _, err := e.FindFix(ctx, b.Fix); return err },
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
		wantErr(t, err, store.ErrHeld)
		_, err = e.Request(ctx, "192.0.2.1", ask(thursday, "eve@example.com"))
		wantErr(t, err, store.ErrTaken)
	})
}

func TestHours(t *testing.T) {
	// R-FGJY-3M8I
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
	saturday := time.Date(2027, 1, 9, 0, 0, 0, 0, chicago()) // two days after today
	w.open(saturday.Add(-time.Hour), saturday)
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
		{Start: saturday.Add(-time.Hour), State: calls.Soon, Opened: true},
		{Start: saturday, State: calls.Open, Opened: true},
		{Start: at(0), State: calls.Open, Opened: true},
		{Start: at(1), State: calls.Blocked, Opened: true},
		{Start: at(2), State: calls.Held, Opened: false, Booking: find(held)},
		{Start: at(3), State: calls.Blocked, Opened: true},
		{Start: at(4), State: calls.Scheduled, Opened: true, Booking: find(call)},
	}
	wantEqual(t, "hours", describe(hours), describe(want))
	hours, err = w.engine.Hours(ctx, at(3))
	w.must(err)
	wantEqual(t, "hours from later on", describe(hours), describe(want[6:]))

	// The hold ends by the clock alone, and its hour with it.
	w.clock.advance(store.HoldFor)
	wantEqual(t, "an ended hold's closed hour", w.state(at(2)), "")
	// A conflict tells before nearness.
	w.clock.set(at(1).Add(-time.Hour))
	wantEqual(t, "a near hour that conflicts", w.state(at(1)), calls.Blocked)
}

func TestNotice(t *testing.T) {
	// R-FE45-C2R4
	for _, c := range []struct {
		days        int
		start, last time.Time // last is the last second it can be requested
		after       string    // its state a second later
	}{
		{0, thursday, thursday.Add(-time.Second), ""},
		{2, time.Date(2027, 1, 7, 0, 0, 0, 0, chicago()), time.Date(2027, 1, 5, 23, 59, 59, 0, chicago()), calls.Soon},
	} {
		w := newWorldWith(t, c.days)
		w.open(c.start)
		w.clock.set(c.last.Add(time.Second))
		wantEqual(t, "a second later", w.state(c.start), c.after)
		_, err := w.engine.Request(t.Context(), client, ask(c.start, "dana@example.com"))
		wantErr(t, err, store.ErrTaken)
		w.clock.set(c.last)
		wantEqual(t, "at the last second", w.state(c.start), calls.Open)
		b, err := w.engine.Request(t.Context(), client, ask(c.start, "dana@example.com"))
		w.must(err)
		wantEqual(t, "state", b.State, store.Held)
	}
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

func TestGoogle(t *testing.T) {
	// R-CIAO-R4WX R-5Q3X-1UVA
	// visit has a visitor ask Google about an hour that is taken, so that it
	// makes one calendar contact and nothing else.
	visit := func(w *world, address string) error {
		_, err := w.engine.Request(w.t.Context(), address, ask(thursday, "dana@example.com"))
		return err
	}
	taken := func(t *testing.T) *world {
		w := newWorld(t)
		w.open(thursday)
		w.google.put("theirs", thursday, thursday.Add(time.Hour))
		return w
	}
	t.Run("before a pass has read the calendar", func(t *testing.T) {
		w := taken(t)
		w.wantGoogle("before any contact", calls.GoogleUnknown)
		wantErr(t, visit(w, client), store.ErrTaken)
		w.wantGoogle("after a contact", calls.GoogleUnknown)
		w.google.fail(opList, 503)
		wantErr(t, visit(w, client), calls.ErrUnavailable)
		w.wantGoogle("after one that failed", calls.GoogleUnavailable)
		w.google.refuse(opList, 401, "authError")
		wantErr(t, visit(w, client), calls.ErrUnavailable)
		w.wantDenied("after one denied", opList, 401, "authError")
		w.google.on(opList, nil)
		wantErr(t, visit(w, client), store.ErrTaken)
		w.wantGoogle("after another contact", calls.GoogleUnknown)
	})
	t.Run("reading the calendar", func(t *testing.T) {
		w := taken(t)
		w.start()
		w.wantGoogle("after a pass", calls.GoogleWorking)
		w.clock.advance(calls.Fresh - time.Second)
		w.wantGoogle("just before the times are stale", calls.GoogleWorking)
		w.clock.advance(time.Second)
		w.wantGoogle("once they are", calls.GoogleUnavailable)
		wantErr(t, visit(w, client), store.ErrTaken)
		w.wantGoogle("after a contact that is no pass's", calls.GoogleUnavailable)
		w.pass()
		w.wantGoogle("after another pass", calls.GoogleWorking)
		// A list that is refused for what it is has failed all the same.
		for _, status := range []int{400, 500} {
			w.google.fail(opList, status)
			w.pass()
			w.wantGoogle("after a list failed", calls.GoogleUnavailable)
		}
		w.google.on(opList, nil)
		wantErr(t, visit(w, client), store.ErrTaken)
		w.wantGoogle("after a visitor's contact", calls.GoogleWorking)
		w.google.refuse(opToken, 400, "invalid_grant")
		w.google.fail(opList, 401) // which has the token thrown away
		w.pass()
		w.wantDenied("after the list was denied", opList, 401, "")
		w.pass()
		w.wantDenied("after a token was", opToken, 400, "invalid_grant")
	})
	t.Run("the last contact to end", func(t *testing.T) {
		w := taken(t)
		w.start()
		gate, first := w.google.hold(t, opList), make(chan error, 1)
		go func() { first <- visit(w, "192.0.2.1") }()
		gate.wait(t)
		w.google.fail(opList, 500)
		wantErr(t, visit(w, "192.0.2.2"), calls.ErrUnavailable)
		w.wantGoogle("after the second failed", calls.GoogleUnavailable)
		gate.release()
		wantErr(t, receive(t, first, "the first"), store.ErrTaken)
		w.wantGoogle("after the first succeeded", calls.GoogleWorking)
	})
	for op, contact := range map[string]func(w *world){
		opInsert: func(w *world) {
			b := w.held(thursday, "dana@example.com")
			w.drain()
			_, err := w.engine.Confirm(w.t.Context(), b.Link)
			wantErr(w.t, err, calls.ErrUnavailable)
		},
		opPatch: func(w *world) {
			b := w.held(thursday, "dana@example.com")
			w.drain()
			w.standing(b)
			_, err := w.engine.Confirm(w.t.Context(), b.Link)
			wantErr(w.t, err, calls.ErrUnavailable)
		},
		opGet: func(w *world) {
			b := w.scheduled(thursday, "dana@example.com")
			w.google.remove(b.ID)
			w.drain()
			w.pass()
			wantEqual(w.t, "the call", w.booking(b.ID), b)
		},
		opDelete: func(w *world) {
			_, err := w.store.Cancel(w.t.Context(), w.scheduled(thursday, "dana@example.com").ID, false)
			w.must(err)
			w.drain()
			w.pass()
		},
	} {
		t.Run(op, func(t *testing.T) {
			for status, state := range map[int]string{400: calls.GoogleWorking, 500: calls.GoogleUnavailable, 403: calls.GoogleRefusing} {
				w := newWorld(t)
				w.start()
				w.google.refuse(op, status, "forbidden")
				contact(w)
				wantEqual(t, "requests", len(w.google.log(op)), 1)
				if state == calls.GoogleRefusing {
					w.wantDenied("after a denial", op, status, "forbidden")
				} else {
					w.wantGoogle("after "+http.StatusText(status), state)
				}
			}
		})
	}
	t.Run("an event without a link or gone", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		first, second := w.held(thursday, "dana@example.com"), w.held(thursday.Add(time.Hour), "eve@example.com")
		w.google.meets(meetNone)
		_, err := w.engine.Confirm(t.Context(), first.Link)
		wantErr(t, err, calls.ErrUnavailable)
		w.wantGoogle("after no link", calls.GoogleWorking)
		w.standing(second)
		w.google.remove(second.ID)
		_, err = w.engine.Confirm(t.Context(), second.Link)
		w.must(err)
		w.wantGoogle("after an event that is gone", calls.GoogleWorking)
	})
	t.Run(opSend, func(t *testing.T) {
		w := newWorld(t)
		hour := func(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }
		due := func(n int) { w.held(hour(n), strconv.Itoa(n)+"@example.com") }
		answers := func(status int, reason string) {
			w.google.refuse(opSend, status, reason)
			w.pass()
		}
		w.start()
		due(0)
		answers(400, "")
		w.wantGoogle("after an email refused for what it is", calls.GoogleWorking)
		due(1)
		answers(503, "")
		w.wantGoogle("after an email with no answer", calls.GoogleWorking)
		due(2)
		answers(403, "accessNotConfigured")
		w.wantDenied("after Gmail refused", opSend, 403, "accessNotConfigured")
		answers(401, "authError")
		w.wantDenied("after it refused again", opSend, 401, "authError")
		answers(503, "")
		w.wantDenied("through an outage", opSend, 401, "authError")

		// The calendar's own refusal is told first, and Gmail's before an outage.
		w.google.refuse(opList, 403, "forbidden")
		w.pass()
		w.wantDenied("with both refusing", opList, 403, "forbidden")
		w.google.fail(opList, 500)
		w.pass()
		w.wantDenied("with the calendar out", opSend, 401, "authError")
		w.google.on(opList, nil)

		answers(400, "")
		w.wantGoogle("after an email was refused for what it is", calls.GoogleWorking)
		due(3)
		answers(403, "")
		w.wantDenied("after a new refusal", opSend, 403, "")
		w.google.on(opSend, nil)
		w.pass()
		w.wantGoogle("after an email was taken", calls.GoogleWorking)
		due(4)
		answers(403, "")
		w.wantDenied("before the hold ends", opSend, 403, "")
		w.clock.advance(store.HoldFor)
		w.pass()
		w.wantGoogle("with no email left to test with", calls.GoogleWorking)
		due(5)
		answers(403, "")
		w.wantDenied("before the email is put off", opSend, 403, "")
		w.putOff()
		w.google.forget()
		w.pass()
		wantEqual(t, "emails tried", len(w.google.log(opSend)), 0)
		w.wantGoogle("with the only email put off", calls.GoogleWorking)
		w.clock.advance(2 * time.Minute)
		wantEqual(t, "emails left", w.drain(), []string{store.MailConfirm})
	})
}

func TestTimesChangedAndAccountChanged(t *testing.T) {
	// R-63IT-9C0X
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

	working, unavailable := telemetry.Attrs{"state": "working"}, telemetry.Attrs{"state": "unavailable"}
	refusing := func(op string, status int64) telemetry.Attrs {
		return telemetry.Attrs{"state": "refusing", "operation": op, "status": status}
	}
	var want []telemetry.Attrs
	then := func(more ...telemetry.Attrs) {
		t.Helper()
		want = append(want, more...)
		w.wantRecorded("account.changed", want...)
	}
	w.start()
	then() // from none to working, which is no news
	w.google.fail(opList, 500)
	w.pass()
	w.pass()
	then(unavailable)
	w.google.fail(opList, 403)
	w.pass()
	w.pass()
	then(refusing(opList, 403))
	// Gmail refuses as the calendar comes back: refusing still.
	hold := w.held(thursday, "dana@example.com")
	w.google.fail(opSend, 401)
	w.pass()
	w.google.on(opList, nil)
	w.pass()
	then()
	w.google.on(opSend, nil)
	w.pass()
	then(working)
	w.held(later, "eve@example.com")
	w.google.fail(opSend, 403)
	w.pass()
	then(refusing(opSend, 403))
	w.clock.advance(store.HoldFor) // and the email is not wanted any more
	w.pass()
	then(working)
	// The times grow stale by themselves; the next contact tells it.
	w.clock.advance(calls.Fresh)
	then()
	_, err := w.engine.Confirm(t.Context(), hold.Link)
	w.must(err) // expired, so no contact
	then()
	b := w.held(thursday.Add(2*time.Hour), "finn@example.com")
	w.drain()
	_, err = w.engine.Confirm(t.Context(), b.Link)
	w.must(err)
	then(unavailable)

	t.Run("before the calendar was read", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		w.google.put("theirs", thursday, later)
		w.google.fail(opList, 503)
		visit := func() error {
			_, err := w.engine.Request(t.Context(), client, ask(thursday, "dana@example.com"))
			return err
		}
		wantErr(t, visit(), calls.ErrUnavailable)
		w.wantRecorded("account.changed", unavailable)
		w.google.on(opList, nil)
		wantErr(t, visit(), store.ErrTaken)
		w.wantRecorded("account.changed", unavailable) // unknown is not told
		w.start()
		w.wantRecorded("account.changed", unavailable, working)
	})
	t.Run("an email put off", func(t *testing.T) {
		w := newWorld(t)
		w.held(thursday, "dana@example.com")
		w.google.fail(opSend, 403)
		w.start()
		w.putOff()
		w.pass()
		w.wantRecorded("account.changed", refusing(opSend, 403), working)
	})
	t.Run("errands with no contact once the times are stale", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.drain()
		w.start()
		w.clock.advance(calls.Fresh + time.Second)
		w.google.forget()
		_, err := w.engine.CancelLink(t.Context(), b.Link)
		w.must(err)
		deadline := time.Now().Add(patience)
		for len(w.recorded("account.changed")) == 0 {
			if time.Now().After(deadline) {
				t.Fatal("the errands told nothing")
			}
			runtime.Gosched()
		}
		w.wantRecorded("account.changed", unavailable)
		wantEqual(t, "contacts", w.google.ops(), nil)
	})
	t.Run("many at once", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		w.google.put("theirs", thursday, later)
		w.start()
		var asked atomic.Int64
		w.google.on(opList, func(context.Context, request) verdict {
			return verdict{status: []int{0, 500, 403}[asked.Add(1)%3]}
		})
		together(24, func(i int) error {
			_, err := w.engine.Request(t.Context(), strconv.Itoa(i), ask(thursday, "dana@example.com"))
			return err
		})
		last := calls.GoogleWorking
		for _, e := range w.recorded("account.changed") {
			if e.Attrs["state"] == last {
				t.Errorf("%s was told twice in a row", last)
			}
			last, _ = e.Attrs["state"].(string)
		}
		wantEqual(t, "the state last told", last, w.engine.Google().State)
	})
}
