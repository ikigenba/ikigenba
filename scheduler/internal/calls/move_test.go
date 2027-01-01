package calls_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// fallBack is the first 1 AM of 2027-11-07 in Chicago, where the clock shows that
// hour twice.
var fallBack = time.Date(2027, 11, 7, 6, 0, 0, 0, time.UTC)

// spoils are what can have become of a call's event before the owner changes the
// call.
var spoils = map[string]func(w *world, b store.Booking){
	"as it was": func(*world, store.Booking) {},
	"deleted":   func(w *world, b store.Booking) { w.google.remove(b.ID) },
	"edited": func(w *world, b store.Booking) {
		w.google.put("other", hourAfter(40), hourAfter(41))
		w.google.move(b.ID, hourAfter(7))
		w.google.tell(b.ID, event{"summary": "another title", "description": "another text"})
	},
	"made an all-day one": func(w *world, b store.Booking) {
		w.google.tell(b.ID, event{"start": event{"date": "2027-01-08"}, "end": event{"date": "2027-01-09"}})
	},
	"changed by a try whose answer was lost": func(w *world, b store.Booking) {
		w.google.on(opPatch, func(context.Context, request) verdict { return verdict{lost: true} })
		_, err := w.engine.Move(w.t.Context(), b.ID, hourAfter(9))
		wantErr(w.t, err, calls.ErrUnsure)
		w.google.on(opPatch, nil)
	},
}

func TestMove(t *testing.T) {
	// R-BPHK-800J
	t.Parallel()
	type move struct {
		minutes, hours int
		to             time.Time
		spoil          string
	}
	cases := map[string]move{
		"to an opened hour":                      {60, 1, hourAfter(1), "as it was"},
		"to an hour not opened":                  {60, 1, hourAfter(3), "as it was"},
		"to an earlier hour":                     {60, 1, hourAfter(-3), "as it was"},
		"to an hour with no notice":              {60, 1, monday.Add(time.Hour), "as it was"},
		"to a day and an hour he does not open":  {60, 1, hourAfter(2*24 + 11), "as it was"},
		"months ahead":                           {60, 1, hourAfter(100 * 24), "as it was"},
		"to the first of an hour shown twice":    {60, 1, fallBack, "as it was"},
		"of a long call":                         {90, 2, hourAfter(3), "as it was"},
		"of a long call, over its own time":      {150, 3, hourAfter(1), "as it was"},
		"of a long call, back over its own time": {150, 3, hourAfter(-1), "as it was"},
		"of a short call":                        {30, 1, hourAfter(3), "as it was"},
	}
	for spoil := range spoils {
		cases["to another start, its event "+spoil] = move{90, 2, hourAfter(3), spoil}
		cases["to the start it has, its event "+spoil] = move{90, 2, thursday, spoil}
	}
	eachIn(t, cases, func(t *testing.T, c move) {
		w, b := aCall(t)
		w.open(hourAfter(1))
		if c.minutes != b.Minutes {
			w.did(w.engine.SetLength(t.Context(), b.ID, c.minutes))
			b = w.booking(b.ID)
		}
		spoils[c.spoil](w, b)
		had := w.taken(b.ID)
		moved, err := w.engine.Move(t.Context(), b.ID, c.to)
		w.must(err)
		want := b
		want.Start = c.to
		wantEqual(t, "what it returns", moved, want)
		wantEqual(t, "the call", w.booking(b.ID), want)
		w.wantEvent(want)
		takes := hoursFrom(c.to, c.hours)
		wantEqual(t, "the hours it takes", w.taken(b.ID), takes)

		// Another visitor can have each hour it left, and none it takes.
		w.clock.set(monday)
		for _, hour := range append(had, takes...) {
			start, err := time.Parse(time.RFC3339, hour)
			w.must(err)
			if !w.settings.Notice().Met(start, w.clock.Now()) {
				continue
			}
			w.open(start)
			other, err := w.request(start, "eve@example.com", "")
			if slices.Contains(takes, hour) {
				wantErr(t, err, store.ErrTaken)
				continue
			}
			w.must(err)
			w.did(w.engine.CancelLink(t.Context(), other.Link))
		}
	})

	t.Run("of a call that is off the hour", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w, b := aCall(t)
			w.did(w.store.Change(t.Context(), b.ID, thursday.Add(10*time.Minute), 60))
			w.did(w.engine.Move(t.Context(), b.ID, hourAfter(1)))
			b.Start = hourAfter(1)
			w.wantEvent(b)
			wantEqual(t, "the hours it takes", w.taken(b.ID), hoursFrom(hourAfter(1), 1))
		})
	})
}

func TestSetLength(t *testing.T) {
	// R-BRXC-ZJHX
	t.Parallel()
	type length struct {
		from, to, hours int
		spoil           string
	}
	cases := map[string]length{
		"shorter":                     {60, 30, 1, "as it was"},
		"longer by half an hour":      {60, 90, 2, "as it was"},
		"longer by an hour":           {60, 120, 2, "as it was"},
		"the longest":                 {60, calls.MaxLength, 24, "as it was"},
		"shorter by an hour and more": {180, 90, 2, "as it was"},
		"back to an hour":             {90, 60, 1, "as it was"},
	}
	for spoil := range spoils {
		if spoil == "changed by a try whose answer was lost" {
			continue // which for a length is the next
		}
		cases["longer, its event "+spoil] = length{60, 90, 2, spoil}
		cases["the same, its event "+spoil] = length{60, 60, 1, spoil}
		cases["shorter, its event "+spoil] = length{60, 30, 1, spoil}
	}
	eachIn(t, cases, func(t *testing.T, c length) {
		w, b := aCall(t)
		w.open(hoursAfter(0, 1, 2)...)
		if c.from != b.Minutes {
			w.did(w.engine.SetLength(t.Context(), b.ID, c.from))
			b = w.booking(b.ID)
		}
		spoils[c.spoil](w, b)
		changed, err := w.engine.SetLength(t.Context(), b.ID, c.to)
		w.must(err)
		b.Minutes = c.to
		wantEqual(t, "what it returns", changed, b)
		wantEqual(t, "the call", w.booking(b.ID), b)
		w.wantEvent(b)
		wantEqual(t, "the hours it takes", w.taken(b.ID), hoursFrom(thursday, c.hours))
		for n := range 3 {
			_, err := w.request(hourAfter(n), fmt.Sprintf("eve%d@example.com", n), "")
			if n < c.hours {
				wantErr(t, err, store.ErrTaken)
			} else {
				w.must(err)
			}
		}
	})

	t.Run("after a try whose answer was lost", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w, b := aCall(t)
			w.google.on(opPatch, func(context.Context, request) verdict { return verdict{lost: true} })
			_, err := w.engine.SetLength(t.Context(), b.ID, 120)
			wantErr(t, err, calls.ErrUnsure)
			w.google.on(opPatch, nil)
			for _, minutes := range []int{60, 120} { // the one it has, and the one it was to have
				w.did(w.engine.SetLength(t.Context(), b.ID, minutes))
				b.Minutes = minutes
				wantEqual(t, "the call", w.booking(b.ID), b)
				w.wantEvent(b)
			}
		})
	})
	t.Run("of a call that is off the hour", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w, b := aCall(t)
			w.did(w.store.Change(t.Context(), b.ID, thursday.Add(10*time.Minute), 60))
			b.Start = thursday.Add(10 * time.Minute)
			for _, c := range [][2]int{{30, 1}, {60, 2}, {120, 3}} {
				w.did(w.engine.SetLength(t.Context(), b.ID, c[0]))
				b.Minutes = c[0]
				w.wantEvent(b)
				wantEqual(t, "the hours it takes", w.taken(b.ID), hoursFrom(thursday, c[1]))
			}
		})
	})
}

func hoursAfter(all ...int) []time.Time {
	var out []time.Time
	for _, n := range all {
		out = append(out, hourAfter(n))
	}
	return out
}

func TestWhomAChangeBringsAnEmail(t *testing.T) {
	// R-BQPG-LRR8
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w, b := aCall(t)
		n := len(w.google.messages())
		moves := func(to time.Time) {
			t.Helper()
			w.did(w.engine.Move(t.Context(), b.ID, to))
			synctest.Wait()
			b.Start = to
			w.wantSent(n, w.built(store.MailMoved, b))
			n++
		}
		moves(hourAfter(3))
		moves(hourAfter(4))
		moves(thursday) // back to where it was
		for _, change := range []way{moveTo(thursday), lengthOf(90), lengthOf(60), lengthOf(60), lengthOf(30), moveTo(thursday)} {
			_, err := change(t.Context(), w.engine, b.ID)
			w.must(err)
			w.clock.advance(time.Hour)
			w.wantSent(n)
		}
	})
	t.Run("two moves while Gmail takes none", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w, b := aCall(t)
			n := len(w.google.messages())
			w.google.fail(opSend, 503)
			var want []string
			for _, to := range hoursAfter(3, 5) {
				w.did(w.engine.Move(t.Context(), b.ID, to))
				b.Start = to
				want = append(want, w.built(store.MailMoved, b))
				w.clock.advance(time.Second)
			}
			w.google.on(opSend, nil)
			w.clock.advance(time.Hour)
			w.wantSent(n, want...)
		})
	})
}

func TestAChangeThatIsRefused(t *testing.T) {
	// R-X7KG-AJAT
	t.Parallel()
	half := thursday.Add(90 * time.Minute)
	nothing := func(*world, store.Booking) {}
	begun := func(at time.Time) func(w *world, b store.Booking) {
		return func(w *world, _ store.Booking) { w.clock.set(at) }
	}
	other := func(n, minutes int) func(w *world, b store.Booking) {
		return func(w *world, _ store.Booking) {
			b := w.called(hourAfter(n), "eve@example.com")
			if minutes != b.Minutes {
				w.did(w.engine.SetLength(w.t.Context(), b.ID, minutes))
			}
		}
	}
	hold := func(n int) func(w *world, b store.Booking) {
		return func(w *world, _ store.Booking) {
			w.open(hourAfter(n))
			w.did(w.request(hourAfter(n), "eve@example.com", ""))
		}
	}
	busy := func(start, end time.Time) func(w *world, b store.Booking) {
		return func(w *world, _ store.Booking) { w.google.put("appointment", start, end) }
	}
	both := func(all ...func(w *world, b store.Booking)) func(w *world, b store.Booking) {
		return func(w *world, b store.Booking) {
			for _, one := range all {
				one(w, b)
			}
		}
	}
	long := func(w *world, b store.Booking) { w.did(w.engine.SetLength(w.t.Context(), b.ID, 90)) }
	cancel := func(w *world, b store.Booking) { w.did(w.engine.CancelCall(w.t.Context(), b.ID)) }
	unread := func(status int) func(w *world, b store.Booking) {
		return func(w *world, _ store.Booking) { w.google.fail(opList, status) }
	}
	// noToken has the scheduler need another token and get none.
	noToken := func(status int) func(w *world, b store.Booking) {
		return func(w *world, _ store.Booking) {
			w.clock.advance(time.Hour)
			w.google.fail(opToken, status)
		}
	}
	type refusal struct {
		before func(w *world, b store.Booking)
		change way
		want   error
	}
	// Each that has a reason before another stands for their order too.
	cases := map[string]refusal{
		"a cancelled call, moved to no hour":                {cancel, moveTo(half), calls.ErrGone},
		"a cancelled call, made longer":                     {cancel, lengthOf(90), calls.ErrGone},
		"a cancelled call whose hour has begun":             {both(cancel, begun(thursday)), moveTo(hourAfter(3)), calls.ErrGone},
		"a call that begins, moved":                         {begun(thursday), moveTo(hourAfter(3)), calls.ErrBegun},
		"a call that begins, made longer":                   {begun(thursday), lengthOf(90), calls.ErrBegun},
		"a call under way, moved to no hour":                {begun(thursday.Add(time.Minute)), moveTo(half), calls.ErrBegun},
		"a call that is over":                               {begun(hourAfter(30)), lengthOf(30), calls.ErrBegun},
		"a begun call, to another's hour":                   {both(other(3, 60), begun(thursday)), moveTo(hourAfter(3)), calls.ErrBegun},
		"to an hour gone by":                                {nothing, moveTo(monday.Add(-time.Hour)), calls.ErrPast},
		"to the hour that begins":                           {nothing, moveTo(monday), calls.ErrPast},
		"to half past":                                      {nothing, moveTo(half), calls.ErrPast},
		"to a second past the hour":                         {nothing, moveTo(hourAfter(3).Add(time.Second)), calls.ErrPast},
		"to less than a second past the hour":               {nothing, moveTo(hourAfter(3).Add(time.Nanosecond)), calls.ErrPast},
		"to the second of an hour shown twice":              {nothing, moveTo(fallBack.Add(time.Hour)), calls.ErrPast},
		"to half past in another's hour":                    {other(1, 60), moveTo(half), calls.ErrPast},
		"to another call's hour":                            {other(3, 60), moveTo(hourAfter(3)), store.ErrTaken},
		"to the last hour of a long call":                   {other(3, 90), moveTo(hourAfter(4)), store.ErrTaken},
		"to a hold's hour":                                  {hold(3), moveTo(hourAfter(3)), store.ErrTaken},
		"a long call to the hour before another":            {both(long, other(3, 60)), moveTo(hourAfter(2)), store.ErrTaken},
		"made longer into another call":                     {other(1, 60), lengthOf(90), store.ErrTaken},
		"made longer into a hold":                           {hold(1), lengthOf(90), store.ErrTaken},
		"made longer over an hour between":                  {other(2, 60), lengthOf(150), store.ErrTaken},
		"to another's hour when the calendar is not read":   {both(other(3, 60), unread(503)), moveTo(hourAfter(3)), store.ErrTaken},
		"longer into another when the calendar is not read": {both(other(1, 60), unread(403)), lengthOf(90), store.ErrTaken},
		"moved when the scheduler is refused":               {unread(403), moveTo(hourAfter(3)), calls.ErrUnread},
		"moved when the reading is refused":                 {unread(400), moveTo(hourAfter(3)), calls.ErrUnread},
		"moved when the reading fails":                      {unread(503), moveTo(hourAfter(3)), calls.ErrUnread},
		"moved to its own start when the reading fails":     {unread(503), moveTo(thursday), calls.ErrUnread},
		"moved when a token is refused":                     {noToken(400), moveTo(hourAfter(3)), calls.ErrUnread},
		"moved when no token comes":                         {noToken(503), moveTo(hourAfter(3)), calls.ErrUnread},
		"made longer when the scheduler is refused":         {unread(403), lengthOf(90), calls.ErrUnread},
		"made longer when the reading fails":                {unread(503), lengthOf(90), calls.ErrUnread},
		"to an hour an event fills":                         {busy(hourAfter(3), hourAfter(4)), moveTo(hourAfter(3)), calls.ErrBusy},
		"to an hour whose first minute is busy":             {busy(hourAfter(1), hourAfter(3).Add(time.Minute)), moveTo(hourAfter(3)), calls.ErrBusy},
		"to an hour whose last minute is busy":              {busy(hourAfter(4).Add(-time.Minute), hourAfter(9)), moveTo(hourAfter(3)), calls.ErrBusy},
		"a long call to an hour busy after it":              {both(long, busy(hourAfter(4), hourAfter(5))), moveTo(hourAfter(3)), calls.ErrBusy},
		"to its own start, which an event fills":            {busy(thursday, hourAfter(1)), moveTo(thursday), calls.ErrBusy},
		"made longer into an event":                         {busy(thursday.Add(89*time.Minute), hourAfter(3)), lengthOf(90), calls.ErrBusy},
		"made longer out of an event over its end":          {busy(thursday, thursday.Add(61*time.Minute)), lengthOf(90), calls.ErrBusy},
	}
	eachIn(t, cases, func(t *testing.T, c refusal) {
		w, b := aCall(t)
		c.before(w, b)
		synctest.Wait()
		w.untouched(b.ID, func() {
			_, err := c.change(t.Context(), w.engine, b.ID)
			wantErr(t, err, c.want)
		})
	})

	eachIn(t, map[string]func(w *world, b store.Booking){
		"that stands":         nothing,
		"given up":            func(w *world, b store.Booking) { w.did(w.engine.CancelLink(w.t.Context(), b.Link)) },
		"never confirmed":     func(w *world, _ store.Booking) { w.clock.advance(store.HoldFor) },
		"whose hour has come": begun(thursday),
	}, func(t *testing.T, end func(w *world, b store.Booking)) {
		w := newWorld(t)
		w.open(thursday)
		w.start()
		b, err := w.request(thursday, "dana@example.com", "")
		w.must(err)
		end(w, b)
		synctest.Wait()
		for _, change := range []way{moveTo(hourAfter(3)), moveTo(half), lengthOf(90), lengthOf(30)} {
			w.untouched(b.ID, func() {
				_, err := change(t.Context(), w.engine, b.ID)
				wantErr(t, err, calls.ErrGone)
			})
		}
	})

	// Another call is on its way to the hour, which Google has yet to answer.
	eachIn(t, map[string]string{"as the calendar is read for another": opList, "as another's event changes": opPatch}, func(t *testing.T, op string) {
		w, b := aCall(t)
		late := w.called(hourAfter(1), "eve@example.com")
		event := w.google.shown(late.ID)
		gate := w.google.first(t, op, verdict{})
		to := moveTo(hourAfter(5))
		one := begin(func(ctx context.Context) (store.Booking, error) { return to(ctx, w.engine, b.ID) })
		gate.wait(t)
		two := begin(func(ctx context.Context) (store.Booking, error) { return to(ctx, w.engine, late.ID) })
		synctest.Wait()
		gate.release()
		moved, err := one.wait(t)
		w.must(err)
		_, err = two.wait(t)
		wantErr(t, err, store.ErrTaken)
		synctest.Wait()
		wantEqual(t, "the first call's start", moved.Start.Equal(hourAfter(5)), true)
		w.wantEvent(moved)
		wantEqual(t, "the second call", w.booking(late.ID), late)
		wantEqual(t, "its event", w.google.shown(late.ID), event)
		wantEqual(t, "its emails with a new time", w.sentTimes(late.ID, store.MailMoved), 0)
	})

	t.Run("of no booking", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			for _, change := range []way{moveTo(hourAfter(3)), moveTo(half), lengthOf(90)} {
				_, err := change(t.Context(), w.engine, "nobodys")
				wantErr(t, err, store.ErrNotFound)
			}
		})
	})

	// What is not in the way of a change.
	eachIn(t, map[string]refusal{
		"moved between two events":                     {both(busy(hourAfter(2), hourAfter(3)), func(w *world, _ store.Booking) { w.google.put("later", hourAfter(4), hourAfter(5)) }), moveTo(hourAfter(3)), nil},
		"moved before an event in its unused half":     {both(long, busy(thursday.Add(270*time.Minute), hourAfter(5))), moveTo(hourAfter(3)), nil},
		"made longer up to an event":                   {busy(half, hourAfter(3)), lengthOf(90), nil},
		"made longer, an event in the time it has":     {busy(thursday, hourAfter(1)), lengthOf(90), nil},
		"made shorter when the calendar can't be read": {unread(503), lengthOf(30), nil},
		"moved over its own event":                     {func(w *world, b store.Booking) { w.google.move(b.ID, hourAfter(3)) }, moveTo(hourAfter(3)), nil},
		"made longer over its own event":               {func(w *world, b store.Booking) { w.google.move(b.ID, hourAfter(1)) }, lengthOf(90), nil},
		"moved between two calls":                      {both(other(2, 60), func(w *world, _ store.Booking) { w.called(hourAfter(4), "kim@example.com") }), moveTo(hourAfter(3)), nil},
		"moved to the hour a hold had":                 {both(hold(3), func(w *world, _ store.Booking) { w.clock.advance(store.HoldFor) }), moveTo(hourAfter(3)), nil},
	}, func(t *testing.T, c refusal) {
		w, b := aCall(t)
		c.before(w, b)
		changed, err := c.change(t.Context(), w.engine, b.ID)
		w.must(err)
		w.wantEvent(changed)
	})
}

// untouched checks that what fn does leaves a booking and its event as they were
// and sends no email.
func (w *world) untouched(id string, fn func()) {
	w.t.Helper()
	b, event, n := w.booking(id), w.google.shown(id), len(w.google.log(opSend))
	fn()
	synctest.Wait()
	wantEqual(w.t, "the booking", w.booking(id), b)
	wantEqual(w.t, "its event", w.google.shown(id), event)
	wantEqual(w.t, "emails tried", len(w.google.log(opSend))-n, 0)
}

func TestAChangeGoogleDoesNotTake(t *testing.T) {
	// R-33B2-EHPK
	t.Parallel()
	answers := func(v verdict) func(w *world, b store.Booking) {
		return func(w *world, _ store.Booking) {
			w.google.on(opPatch, func(context.Context, request) verdict { return v })
		}
	}
	noToken := func(status int) func(w *world, b store.Booking) {
		return func(w *world, _ store.Booking) {
			w.clock.advance(time.Hour)
			w.google.fail(opToken, status)
		}
	}
	type failure struct {
		before func(w *world, b store.Booking)
		change way
		want   error
	}
	cases := map[string]failure{
		// A shorter call needs no reading, so that the change itself asks for the token.
		"a token refused": {noToken(400), lengthOf(30), calls.ErrRefused},
		"no token":        {noToken(503), lengthOf(30), calls.ErrUnsure},
	}
	for how, change := range map[string]way{"moved": moveTo(hourAfter(3)), "moved to its own start": moveTo(thursday), "made longer": lengthOf(90), "made shorter": lengthOf(30)} {
		for name, c := range map[string]failure{
			"the change refused":    {answers(verdict{status: 400}), nil, calls.ErrRefused},
			"an event Google lacks": {func(w *world, b store.Booking) { w.google.forget(b.ID) }, nil, calls.ErrRefused},
			"the scheduler refused": {answers(verdict{status: 403, reason: "forbidden"}), nil, calls.ErrRefused},
			"its token refused":     {answers(verdict{status: 401}), nil, calls.ErrRefused},
			"too many requests":     {answers(verdict{status: 403, reason: "rateLimitExceeded"}), nil, calls.ErrUnsure},
			"an outage":             {answers(verdict{status: 503}), nil, calls.ErrUnsure},
			"its answer lost":       {answers(verdict{lost: true}), nil, calls.ErrUnsure},
		} {
			cases[how+", "+name] = failure{c.before, change, c.want}
		}
	}
	eachIn(t, cases, func(t *testing.T, c failure) {
		w, b := aCall(t)
		c.before(w, b)
		n := len(w.google.messages())
		_, err := c.change(t.Context(), w.engine, b.ID)
		wantErr(t, err, c.want)
		wantEqual(t, "the error is of one kind", errors.Is(err, calls.ErrRefused) && errors.Is(err, calls.ErrUnsure), false)
		wantEqual(t, "the call", w.booking(b.ID), b)
		wantEqual(t, "the hours it takes", w.taken(b.ID), hoursFrom(thursday, 1))
		w.clock.advance(3 * time.Hour)
		w.wantSent(n)
	})

	for how, change := range map[string]way{"moved": moveTo(hourAfter(3)), "made longer": lengthOf(90)} {
		t.Run(how+" when a stop ends", func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w, b := aCall(t)
				gate := w.google.hold(t, opPatch)
				c := begin(func(ctx context.Context) (store.Booking, error) { return change(ctx, w.engine, b.ID) })
				gate.wait(t)
				w.cut()
				_, err := c.wait(t)
				wantErr(t, err, calls.ErrUnsure)
				wantEqual(t, "the call", w.booking(b.ID), b)
			})
		})
	}
}

// forget has Google not know an event any more.
func (g *fakeGoogle) forget(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.events, id)
}

func TestAVisitorWhileACallIsChanged(t *testing.T) {
	// R-XCG1-TM9L
	t.Parallel()
	type during struct {
		op     string // the one Google is asked while the visitors come
		answer verdict
	}
	eachIn(t, map[string]during{
		"the calendar is read":                   {opList, verdict{}},
		"the calendar is read, which fails":      {opList, verdict{status: 503}},
		"the event is changed":                   {opPatch, verdict{}},
		"the event is changed, which is refused": {opPatch, verdict{status: 400}},
		"the event is changed, its answer lost":  {opPatch, verdict{lost: true}},
	}, func(t *testing.T, c during) {
		// ask has visitors come while change is under way. Each asks for an hour n
		// after thursday, and gets it when free says so.
		ask := func(w *world, b store.Booking, change way, free map[int]bool) {
			t.Helper()
			gate := w.google.first(t, c.op, c.answer)
			under := begin(func(ctx context.Context) (store.Booking, error) { return change(ctx, w.engine, b.ID) })
			gate.wait(t)
			asked := map[int]*changing{}
			for n := range free {
				asked[n] = begin(func(context.Context) (store.Booking, error) {
					return w.request(hourAfter(n), fmt.Sprintf("visitor%d@example.com", n), "")
				})
			}
			synctest.Wait()
			gate.release()
			_, err := under.wait(t)
			wantEqual(t, "changed", err == nil, c.answer == verdict{})
			for n, gets := range free {
				_, err := asked[n].wait(t)
				if gets {
					w.must(err)
				} else {
					wantErr(t, err, store.ErrTaken)
				}
			}
		}
		done := c.answer == verdict{}

		w, b := aCall(t)
		w.open(hoursAfter(0, 1, 2, 3, 4, 5)...)
		ask(w, b, moveTo(hourAfter(3)), map[int]bool{0: done, 3: !done, 5: true})

		w, b = aCall(t)
		w.open(hoursAfter(0, 1, 2, 3, 4, 5)...)
		w.did(w.engine.SetLength(t.Context(), b.ID, 90))
		ask(w, b, moveTo(hourAfter(3)), map[int]bool{0: done, 1: done, 2: true, 3: !done, 4: !done})

		w, b = aCall(t)
		w.open(hoursAfter(0, 1, 2)...)
		ask(w, b, lengthOf(90), map[int]bool{0: false, 1: !done, 2: true})

		if c.op == opPatch { // the calendar is not read for it
			w, b = aCall(t)
			w.open(hoursAfter(0, 1, 2)...)
			w.did(w.engine.SetLength(t.Context(), b.ID, 90))
			ask(w, b, lengthOf(60), map[int]bool{0: false, 1: done, 2: true})
		}
	})

	t.Run("who is the call's own", func(t *testing.T) {
		for _, answer := range []verdict{{}, {status: 400}} {
			bubble(t, func(t *testing.T) {
				w, b := aCall(t)
				w.open(hourAfter(6))
				n := len(w.google.messages())
				gate := w.google.first(t, opPatch, answer)
				moving := begin(func(ctx context.Context) (store.Booking, error) { return w.engine.Move(ctx, b.ID, hourAfter(3)) })
				gate.wait(t)
				asking := begin(func(context.Context) (store.Booking, error) { return w.request(hourAfter(6), b.Email, "") })
				synctest.Wait()
				gate.release()
				_, err := moving.wait(t)
				wantEqual(t, "moved", err == nil, answer == verdict{})
				_, err = asking.wait(t)
				wantErr(t, err, store.ErrAlready)
				synctest.Wait()
				b = w.booking(b.ID)
				want := []string{w.built(store.MailAlready, b)}
				if answer == (verdict{}) {
					want = append(want, w.built(store.MailMoved, b))
				}
				w.wantSent(n, want...)
			})
		}
	})

	eachIn(t, map[string]verdict{"who confirms, the change taken": {}, "who confirms, the change refused": {status: 400}}, func(t *testing.T, answer verdict) {
		w, b := aCall(t)
		ended := w.held(hourAfter(3), "eve@example.com")
		w.clock.advance(time.Hour)
		stands := w.held(hourAfter(5), "kim@example.com")
		w.clock.advance(time.Hour)
		gate := w.google.first(t, opPatch, answer)
		moving := begin(func(ctx context.Context) (store.Booking, error) { return w.engine.Move(ctx, b.ID, ended.Start) })
		gate.wait(t)
		late := begin(func(ctx context.Context) (store.Booking, error) { return w.engine.Confirm(ctx, ended.Link) })
		good := begin(func(ctx context.Context) (store.Booking, error) { return w.engine.Confirm(ctx, stands.Link) })
		synctest.Wait()
		gate.release()
		_, err := moving.wait(t)
		wantEqual(t, "moved", err == nil, answer == verdict{})
		_, _ = late.wait(t)
		w.did(good.wait(t))
		synctest.Wait()
		wantEqual(t, "states", []string{w.booking(ended.ID).State, w.booking(stands.ID).State}, []string{store.Expired, store.Scheduled})
		start := thursday
		if answer == (verdict{}) {
			start = ended.Start
		}
		wantEqual(t, "the call's hours", w.taken(b.ID), hoursFrom(start, 1))
		wantEqual(t, "the other's hours", w.taken(stands.ID), hoursFrom(hourAfter(5), 1))
		wantEqual(t, "calls told of", len(w.recorded(trail.BookingScheduled)), 2)
	})

	t.Run("who confirms the hold of an hour the call is to have", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w, b := aCall(t)
			hold := w.held(hourAfter(3), "eve@example.com")
			w.clock.advance(store.HoldFor - time.Second)
			gate := w.google.first(t, opInsert, verdict{})
			confirming := begin(func(ctx context.Context) (store.Booking, error) { return w.engine.Confirm(ctx, hold.Link) })
			gate.wait(t)
			w.clock.advance(time.Minute) // past the two hours of the hold
			_, err := w.engine.Move(t.Context(), b.ID, hold.Start)
			wantErr(t, err, store.ErrTaken)
			gate.release()
			w.did(confirming.wait(t))
			wantEqual(t, "state", w.booking(hold.ID).State, store.Scheduled)
			wantEqual(t, "the call", w.booking(b.ID), b)
		})
	})
}
