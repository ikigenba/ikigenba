package calls_test

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// contact is a calls.Contact with its refusal in place of a pointer to it.
type contact struct {
	state  string
	denied google.DeniedError
}

func refusing(op string, v verdict) contact {
	return contact{calls.GoogleRefusing, google.DeniedError{Operation: op, Status: v.status, Code: v.reason}}
}

// contacts returns what a Look tells of the last contact with each service.
func (w *world) contacts() (calendar, gmail contact) {
	w.t.Helper()
	_, g, err := w.engine.Look(w.t.Context(), monday)
	w.must(err)
	flat := func(c calls.Contact) contact {
		if c.Denied == nil {
			return contact{state: c.State}
		}
		return contact{c.State, *c.Denied}
	}
	return flat(g.Calendar), flat(g.Gmail)
}

// answers are what Google can say to a request of an operation, and what the
// contact then is.
func answers(op string) map[string]struct {
	verdict
	want contact
} {
	type said = struct {
		verdict
		want contact
	}
	all := map[string]said{}
	for _, v := range []verdict{{status: 400}, {}} {
		all[fmt.Sprintf("%s answered %d", op, v.status)] = said{v, contact{state: calls.GoogleWorking}}
	}
	for _, v := range []verdict{{status: 401, reason: "authError"}, {status: 403, reason: "accessNotConfigured"}} {
		all[fmt.Sprintf("%s answered %d", op, v.status)] = said{v, refusing(op, v)}
	}
	for _, v := range []verdict{{status: 403, reason: "rateLimitExceeded"}, {status: 429}, {status: 503}, {lost: true}} {
		all[fmt.Sprintf("%s answered %d %s, lost %v", op, v.status, v.reason, v.lost)] = said{v, contact{state: calls.GoogleUnavailable}}
	}
	return all
}

var (
	working     = contact{state: calls.GoogleWorking}
	unknown     = contact{state: calls.GoogleUnknown}
	noToken     = verdict{status: 400, reason: "invalid_grant"}
	shutOut     = verdict{status: 403, reason: "forbidden"}
	outOfOrder  = verdict{status: 503}
	unavailable = contact{state: calls.GoogleUnavailable}
)

// saying has Google answer every request of op so, the zero verdict being as it
// does by itself.
func (w *world) saying(op string, v verdict) {
	w.google.on(op, func(context.Context, request) verdict { return v })
}

func TestTheLastContactWithCalendar(t *testing.T) {
	// R-BEIG-S2CA
	t.Parallel()
	check := func(w *world, when string, want contact) {
		w.t.Helper()
		calendar, gmail := w.contacts()
		wantEqual(w.t, "Calendar "+when, calendar, want)
		wantEqual(w.t, "Gmail "+when, gmail, unknown)
	}
	eachIn(t, answers(opList), func(t *testing.T, c struct {
		verdict
		want contact
	}) {
		w := newWorld(t)
		before, as := shutOut, refusing(opList, shutOut)
		if c.want.state == calls.GoogleRefusing {
			before, as = verdict{}, working
		}
		w.saying(opList, before)
		check(w, "before", as)
		w.saying(opList, c.verdict)
		check(w, "after that answer", c.want)
		w.saying(opList, verdict{})
		check(w, "once it answers", working)
	})
	for v, want := range map[verdict]contact{noToken: refusing(opToken, noToken), outOfOrder: unavailable, {lost: true}: unavailable} {
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			w.saying(opToken, v)
			check(w, "without a token", want)
			w.saying(opToken, verdict{})
			check(w, "with one", working)
		})
	}
}

func TestTheLastContactWithGmail(t *testing.T) {
	// R-BEIG-S2CA
	t.Parallel()
	// Each has one more email tried, the nth of its world.
	ways := map[string]func(w *world, n int){
		"by the sender": func(w *world, n int) {
			if n == 0 {
				w.start()
			}
			w.open(hourAfter(n))
			w.did(w.request(hourAfter(n), fmt.Sprintf("%d@example.com", n), ""))
			synctest.Wait()
		},
		"by a confirmation": func(w *world, n int) {
			b := w.held(hourAfter(n), fmt.Sprintf("%d@example.com", n))
			w.drain()
			_, _ = w.engine.Confirm(w.t.Context(), b.Link)
		},
	}
	check := func(w *world, when string, wantCalendar, want contact) {
		w.t.Helper()
		calendar, gmail := w.contacts()
		wantEqual(w.t, "Calendar "+when, calendar, wantCalendar)
		wantEqual(w.t, "Gmail "+when, gmail, want)
	}
	for name, try := range ways {
		t.Run(name, func(t *testing.T) {
			eachIn(t, answers(opSend), func(t *testing.T, c struct {
				verdict
				want contact
			}) {
				w := newWorld(t)
				check(w, "before any email", working, unknown)
				before, as := shutOut, refusing(opSend, shutOut)
				if c.want.state == calls.GoogleRefusing {
					before, as = verdict{}, working
				}
				w.saying(opSend, before)
				try(w, 0)
				check(w, "before", working, as)
				w.saying(opSend, c.verdict)
				try(w, 1)
				w.saying(opList, outOfOrder)
				check(w, "after that answer, with the calendar out", unavailable, c.want)
				w.saying(opList, verdict{})
				check(w, "after that answer", working, c.want)
				w.saying(opSend, verdict{})
				try(w, 2)
				check(w, "once it takes an email", working, working)
				w.engine = w.newEngine()
				check(w, "in another run", working, unknown)
			})
		})
	}
	t.Run("by a confirmation whose time runs out", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			ways["by a confirmation"](w, 0)
			check(w, "before", working, working)
			b := w.held(hourAfter(1), "eve@example.com")
			w.drain()
			gate := w.google.hold(t, opSend)
			confirming := begin(func(ctx context.Context) (store.Booking, error) { return w.engine.Confirm(ctx, b.Link) })
			gate.wait(t)
			w.clock.advance(calls.ConfirmWithin)
			_, _ = confirming.wait(t)
			check(w, "after no answer in time", working, unavailable)
		})
	})
	for v, want := range map[verdict]contact{noToken: refusing(opToken, noToken), outOfOrder: unavailable} {
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			w.saying(opToken, v)
			ways["by the sender"](w, 0)
			w.saying(opToken, verdict{})
			check(w, "after an email without a token", working, want)
		})
	}
}
