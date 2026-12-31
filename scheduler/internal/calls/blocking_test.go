package calls_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// The three hours of the Thursday that the tests of blocking open, in the
// owner's zone.
var nine, ten, eleven = hourAfter(-1), thursday, hourAfter(1)

// wantBlocked checks which of the three hours are blocked, the others being open.
func (w *world) wantBlocked(what string, want ...time.Time) {
	w.t.Helper()
	for _, h := range []time.Time{nine, ten, eleven} {
		state := calls.Open
		if slices.Contains(want, h) {
			state = calls.Blocked
		}
		wantEqual(w.t, what+" at "+h.In(chicago()).Format(time.Kitchen), w.state(h), state)
	}
}

func TestEventsBlockHours(t *testing.T) {
	// R-IZZD-5A12
	minutes := func(h time.Time, n int) time.Time { return h.Add(time.Duration(n) * time.Minute) }
	owners := func(*world) string { return "theirs" }
	// Each returns the id of an event that stands somewhere else.
	for whose, put := range map[string]func(w *world) string{
		"the owner's": owners,
		"a call's":    func(w *world) string { return w.scheduled(hourAfter(24), "eve@example.com").ID },
		"a call's that has begun": func(w *world) string {
			b := w.scheduled(hourAfter(-60), "eve@example.com")
			w.clock.set(b.Start)
			return b.ID
		},
		"a cancelled call's": func(w *world) string {
			b := w.scheduled(hourAfter(24), "eve@example.com")
			w.cancelled(b)
			return b.ID
		},
		"an ended hold's": func(w *world) string {
			b := w.held(hourAfter(24), "eve@example.com")
			w.linkless(b)
			w.clock.advance(store.HoldFor)
			return b.ID
		},
	} {
		t.Run(whose, func(t *testing.T) {
			w := newWorldWith(t, 0)
			w.open(nine, ten, eleven)
			w.google.fail(opDelete, 503)
			id := put(w)
			w.google.put(id, hourAfter(24), hourAfter(25))
			w.start()
			w.wantBlocked("before")
			for what, c := range map[string]struct {
				from, to time.Time
				want     []time.Time
			}{
				"10:00 to 11:00":       {ten, eleven, []time.Time{ten}},
				"10:30 to 10:45":       {minutes(ten, 30), minutes(ten, 45), []time.Time{ten}},
				"9:59 to 11:01":        {minutes(ten, -1), minutes(eleven, 1), []time.Time{nine, ten, eleven}},
				"10:59 to 11:00":       {minutes(eleven, -1), eleven, []time.Time{ten}},
				"the evening to noon":  {hourAfter(-16), hourAfter(2), []time.Time{nine, ten, eleven}},
				"the whole day":        {time.Time{}, time.Time{}, []time.Time{nine, ten, eleven}},
				"the hour after these": {hourAfter(2), hourAfter(3), nil},
			} {
				if c.from.IsZero() {
					w.google.allDay(id, thursday)
				} else {
					w.google.span(id, c.from, c.to)
				}
				w.wantBlocked(what + ", before a pass finds it")
				w.pass()
				w.wantBlocked(what, c.want...)
				w.google.move(id, hourAfter(24))
				w.google.fail(opList, 503)
				w.passAfter(calls.Fresh + time.Minute) // however old the reading that found it
				w.wantBlocked(what+", before a pass finds it elsewhere", c.want...)
				w.google.on(opList, nil)
				w.pass()
				w.wantBlocked(what + ", once it is elsewhere")
			}
		})
	}
	t.Run("a call's once it follows it", func(t *testing.T) {
		w := newWorld(t)
		w.open(nine, ten, eleven)
		b := w.scheduled(hourAfter(24), "eve@example.com")
		w.start()
		w.google.span(b.ID, minutes(ten, 30), minutes(eleven, 30))
		w.pass()
		w.clock.advance(calls.MoveAfter)
		w.pass()
		wantEqual(t, "its start", w.booking(b.ID).Start, minutes(ten, 30))
		w.wantBlocked("the call's event", ten, eleven)
	})
	t.Run("one a visitor's request finds", func(t *testing.T) {
		w := newWorld(t)
		w.open(nine, ten, eleven)
		w.start()
		b := w.scheduled(hourAfter(24), "eve@example.com")
		w.google.move(b.ID, ten)
		_, err := w.request(ten, "dana@example.com", "")
		wantErr(t, err, store.ErrTaken)
		w.wantBlocked("an event only a request has found")
	})
	t.Run("a cancelled call's that a visitor's request finds", func(t *testing.T) {
		w := newWorld(t)
		w.open(nine, ten, eleven)
		w.start()
		b := w.scheduled(hourAfter(24), "eve@example.com")
		w.google.fail(opDelete, 503)
		w.cancelled(b)
		w.google.move(b.ID, ten)
		for _, address := range []string{b.Email, "dana@example.com"} {
			_, err := w.request(ten, address, "")
			wantErr(t, err, store.ErrTaken)
		}
	})
	t.Run("one the scheduler takes off", func(t *testing.T) {
		w := newWorld(t)
		w.open(nine, ten, eleven)
		w.start()
		b := w.scheduled(hourAfter(24), "eve@example.com")
		w.google.span(b.ID, nine, eleven)
		w.pass()
		w.wantBlocked("the call's event", nine, ten)
		w.google.fail(opList, 503) // so that no pass finds it gone
		w.google.fail(opDelete, 503)
		cancels["by the owner"](w, b)
		w.wantBlocked("the event of the call just cancelled", nine, ten)
		w.pass()
		w.wantBlocked("the event still to be removed", nine, ten)
		w.google.on(opDelete, nil)
		w.pass()
		w.wantBlocked("the event removed")
	})
	t.Run("one taken off while a pass reads", func(t *testing.T) {
		w := newWorld(t)
		w.open(nine, ten, eleven)
		w.start()
		b := w.scheduled(hourAfter(24), "eve@example.com")
		w.google.move(b.ID, ten)
		w.pass()
		late := newGate(t)
		w.google.on(opList, func(context.Context, request) verdict { return verdict{late: late} })
		w.begin()
		late.wait(t)
		_, err := w.engine.CancelCall(t.Context(), b.ID)
		w.must(err)
		w.google.until(t, "removal", func() bool { return w.google.events[b.ID]["status"] == "cancelled" })
		late.release()
		w.passed()
		w.wantBlocked("the event removed")
	})
}

func TestAStandingHoldsEventBlocksNothing(t *testing.T) {
	// R-PX8Y-N1BU
	w := newWorld(t)
	w.open(nine, ten, eleven)
	hold := w.held(hourAfter(2), "dana@example.com")
	w.linkless(hold)
	w.google.span(hold.ID, nine, hourAfter(3))
	w.start()
	w.wantBlocked("the hold's event")
	other, err := w.request(ten, "eve@example.com", "")
	w.must(err)
	w.confirm(other)
	w.confirm(hold)
}

func TestACorrectedHoldsEventIsNotInTheWay(t *testing.T) {
	// R-PYGV-0T2J
	for name, c := range map[string]struct {
		event  time.Time   // where the first hold's event stands
		starts []time.Time // of the corrections, one after another
	}{
		"at the same hour":               {thursday, []time.Time{thursday}},
		"at an hour the event moved to":  {hourAfter(1), []time.Time{hourAfter(1)}},
		"twice at the same hour":         {thursday, []time.Time{thursday, thursday}},
		"back to the hour, by a detour":  {thursday, []time.Time{hourAfter(1), thursday}},
		"by a detour, the event half in": {hourAfter(1).Add(-30 * time.Minute), []time.Time{hourAfter(2), hourAfter(1)}},
	} {
		for _, address := range []string{"dana@example.com", "dnaa@example.com"} {
			t.Run(name+", first held for "+address, func(t *testing.T) {
				w := newWorld(t)
				w.open(thursday, hourAfter(1), hourAfter(2))
				b := w.held(thursday, address)
				w.linkless(b)
				first := b.ID
				w.google.move(first, c.event)
				w.google.fail(opDelete, 503)
				w.start()
				for _, start := range c.starts {
					var err error
					b, err = w.request(start, "dana@example.com", b.Fix)
					w.must(err)
					w.pass()
				}
				if !slices.Contains(w.google.ids(), first) {
					t.Fatal("the first event is not on the calendar any more")
				}
				w.restart()
				w.confirm(b)
			})
		}
	}
}
