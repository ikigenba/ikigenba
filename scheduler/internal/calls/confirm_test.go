package calls_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// answer is what a Confirm returned.
type answer struct {
	booking store.Booking
	err     error
}

// pressing has a Confirm of a hold begin, and returns once it waits for something
// or is over.
func (w *world) pressing(b store.Booking) <-chan answer {
	w.t.Helper()
	done := make(chan answer, 1)
	go func() {
		b, err := w.engine.Confirm(context.Background(), b.Link)
		done <- answer{b, err}
	}()
	synctest.Wait()
	return done
}

// waiting stores a hold on thursday whose own email has gone.
func (w *world) waiting() store.Booking {
	w.t.Helper()
	b := w.held(thursday, "dana@example.com")
	w.drain()
	return b
}

// wantHold checks that a hold is as it was. That there may be an event is no part
// of it.
func (w *world) wantHold(when string, b store.Booking) {
	w.t.Helper()
	now := w.booking(b.ID)
	now.Event = b.Event
	wantEqual(w.t, "the hold "+when, now, b)
}

// wantOneCall checks that a hold became one call, and everything there is of it.
func (w *world) wantOneCall(b store.Booking) {
	w.t.Helper()
	b = w.booking(b.ID)
	wantEqual(w.t, "state", b.State, store.Scheduled)
	wantEqual(w.t, "calendar", w.google.ids(), []string{b.ID})
	wantEqual(w.t, "links made for its event", w.google.made(b.ID), []string{b.MeetURL})
	wantEqual(w.t, "the event's link", w.google.link(b.ID), b.MeetURL)
	wantEqual(w.t, "calls told of", len(w.recorded(trail.BookingScheduled)), 1)
	sent := map[string]int{}
	for _, e := range w.recorded(trail.MailFinished) {
		if e.Attrs["booking"] == b.ID && e.Attrs["result"] == string(store.Sent) {
			kind, _ := e.Attrs["kind"].(string)
			sent[kind]++
		}
	}
	wantEqual(w.t, "emails Gmail took", sent, map[string]int{store.MailScheduled: 1, store.MailOwnerScheduled: 1})
}

func TestConfirm(t *testing.T) {
	// R-30V9-MY86
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday, hourAfter(1))
		w.start()
		links := map[string]bool{}
		for start, email := range map[time.Time]string{thursday: "dana@example.com", hourAfter(1): "eve@example.com"} {
			hold, err := w.request(start, email, "")
			w.must(err)
			w.clock.advance(time.Minute)
			wantEqual(t, "links made while it was held", len(w.google.made(hold.ID)), 0)

			b, err := w.engine.Confirm(t.Context(), hold.Link)
			w.must(err)
			wantEqual(t, "state", b.State, store.Scheduled)
			wantEqual(t, "the call returned", b, w.booking(hold.ID))
			w.google.mu.Lock()
			from, to := w.google.events[b.ID].span()
			w.google.mu.Unlock()
			wantEqual(t, "the event's time", []time.Time{from.UTC(), to.UTC()}, []time.Time{start, start.Add(time.Hour)})
			wantEqual(t, "links made for its event", w.google.made(b.ID), []string{b.MeetURL})
			links[b.MeetURL] = true
		}
		wantEqual(t, "calendar", len(w.google.ids()), 2)
		wantEqual(t, "different links", len(links), 2)
	})
}

func TestAConfirmOutlastsItsHold(t *testing.T) {
	// R-30V9-MY86 R-RELS-JGK8
	t.Parallel()
	type trial struct {
		op     string // that waits as the hold's two hours run out
		behind bool   // another Confirm of it, which makes it
		first  verdict
	}
	eachIn(t, map[string]trial{
		"while its event is put there":                {op: opInsert},
		"while Gmail has its email":                   {op: opSend},
		"while Gmail has its email, giving no answer": {op: opSend, first: verdict{status: 503}},
		"behind another whose event fails":            {op: opInsert, behind: true, first: verdict{status: 503}},
		"behind another that Gmail refuses":           {op: opSend, behind: true, first: verdict{status: 400}},
	}, func(t *testing.T, c trial) {
		w := newWorld(t)
		w.start()
		b := w.waiting()
		w.clock.set(b.HoldEnds.Add(-time.Second))
		gate := w.google.first(t, c.op, c.first)
		done := w.pressing(b)
		if c.behind {
			done = w.pressing(b)
		}
		w.clock.set(b.HoldEnds.Add(20 * time.Second))
		wantEqual(t, "state past its two hours", w.booking(b.ID).State, store.Held)
		_, err := w.request(thursday, "sam@example.com", "")
		wantErr(t, err, store.ErrTaken)
		gate.release()

		got := receive(t, done, "Confirm")
		w.must(got.err)
		wantEqual(t, "the answer", got.booking.State, store.Scheduled)
		w.clock.advance(2 * time.Minute) // when an email that failed once is due
		w.wantOneCall(b)
	})
}

func TestAHoldEndsWithItsConfirm(t *testing.T) {
	// R-RELS-JGK8
	t.Parallel()
	type trial struct {
		op    string
		fails verdict
	}
	eachIn(t, map[string]trial{
		"its event not taken": {opInsert, verdict{status: 503}},
		"its email refused":   {opSend, verdict{status: 400}},
	}, func(t *testing.T, c trial) {
		w := newWorld(t)
		w.start()
		b := w.waiting()
		w.clock.set(b.HoldEnds.Add(-time.Second))
		gate := w.google.first(t, c.op, c.fails)
		first := w.pressing(b)
		w.clock.set(b.HoldEnds)
		second := w.pressing(b) // too late to keep it
		wantEqual(t, "state while it is confirmed", w.booking(b.ID).State, store.Held)
		gate.release()
		wantErr(t, receive(t, first, "the first Confirm").err, calls.ErrUnavailable)
		got := receive(t, second, "the second Confirm")
		w.must(got.err)
		wantEqual(t, "the second's answer", got.booking.State, store.Expired)
		wantEqual(t, "state", w.booking(b.ID).State, store.Expired)
		next, err := w.request(thursday, "eve@example.com", "")
		w.must(err)
		w.confirm(next)
		synctest.Wait()
		wantEqual(t, "calendar", w.google.ids(), []string{next.ID})
	})
	t.Run("cut off by the scheduler's end", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			b := w.waiting()
			w.clock.set(b.HoldEnds.Add(-time.Second))
			w.google.hold(t, opSend)
			done := w.pressing(b)
			w.clock.set(b.HoldEnds)
			w.engine.Stop(over())
			receive(t, done, "Confirm")
			wantEqual(t, "state", w.booking(b.ID).State, store.Expired)
		})
	})
}

func TestConfirmWhileTheCalendarFails(t *testing.T) {
	// R-XG3Q-YXHO
	t.Parallel()
	type failing struct {
		there bool // whether an earlier try has put its event there
		op    string
		verdict
		meet string
	}
	eachIn(t, map[string]failing{
		"a token refused":             {op: opToken, verdict: noToken},
		"no token":                    {op: opToken, verdict: outOfOrder},
		"the scheduler refused":       {op: opInsert, verdict: shutOut},
		"the event refused":           {op: opInsert, verdict: verdict{status: 400}},
		"the event failing":           {op: opInsert, verdict: outOfOrder},
		"the event's answer lost":     {op: opInsert, verdict: verdict{lost: true}},
		"the event there not read":    {there: true, op: opGet, verdict: outOfOrder},
		"the event there not changed": {there: true, op: opPatch, verdict: shutOut},
		"no link":                     {meet: meetNone},
		"a link that fails":           {meet: meetFailed},
		"a link never ready":          {meet: meetPending},
	}, func(t *testing.T, c failing) {
		w := newWorld(t)
		b := w.waiting()
		if c.there {
			w.google.meets(meetNone)
			_, _ = w.engine.Confirm(t.Context(), b.Link)
			w.google.meets(meetMade)
			wantEqual(t, "calendar after an earlier try", w.google.ids(), []string{b.ID})
		}
		if c.meet != "" {
			w.google.meets(c.meet)
		} else {
			w.saying(c.op, c.verdict)
		}
		w.start()
		_, err := w.engine.Confirm(t.Context(), b.Link)
		wantErr(t, err, calls.ErrUnavailable)
		w.wantHold("at once", b)
		w.clock.advance(time.Hour)
		w.wantHold("later", b)
		wantEqual(t, "emails tried", len(w.google.log(opSend)), 0)
		wantEqual(t, "calls told of", len(w.recorded(trail.BookingScheduled)), 0)

		w.google.meets(meetMade)
		w.google.on(c.op, nil)
		w.confirm(b)
		synctest.Wait()
		w.wantOneCall(b)
	})
}

// refusals are the ways Gmail clearly refuses an email.
var refusals = map[string]verdict{
	"the message": {status: 400}, "the scheduler": {status: 403, reason: "accessNotConfigured"}, "the token": {status: 401},
}

func TestConfirmThatGmailRefuses(t *testing.T) {
	// R-XHBN-CP8D
	t.Parallel()
	eachIn(t, refusals, func(t *testing.T, refusal verdict) {
		w := newWorld(t)
		b := w.waiting()
		w.saying(opSend, refusal)
		_, err := w.engine.Confirm(t.Context(), b.Link)
		wantErr(t, err, calls.ErrUnavailable)
		// Nothing runs yet that would take the event off later.
		wantEqual(t, "events put on the calendar", len(w.google.log(opInsert)), 1)
		wantEqual(t, "calendar", w.google.ids(), []string{})
		wantEqual(t, "the hold", w.booking(b.ID), b)

		w.saying(opSend, verdict{})
		w.start()
		w.clock.advance(time.Hour)
		wantEqual(t, "the hold later", w.booking(b.ID), b)
		w.wantSent(0)
		wantEqual(t, "emails tried", len(w.google.log(opSend)), 1)
		wantEqual(t, "calls told of", len(w.recorded(trail.BookingScheduled)), 0)
	})
}

func TestConfirmWithoutAnAnswerOfGmail(t *testing.T) {
	// R-BN1R-GGJ5
	t.Parallel()
	type silence struct {
		verdict
		maybe bool // whether the email may have gone out
	}
	eachIn(t, map[string]silence{
		"failing":                  {verdict{status: 503}, false},
		"with too much to do":      {verdict{status: 429}, false},
		"a gateway without answer": {verdict{status: 502}, true},
		"no answer":                {verdict{lost: true}, true},
	}, func(t *testing.T, c silence) {
		w := newWorld(t)
		w.start()
		b := w.waiting()
		w.google.on(opSend, func(_ context.Context, r request) verdict {
			if addressee(r) != b.Email {
				return verdict{}
			}
			return c.verdict
		})
		w.confirm(b)
		synctest.Wait()
		wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
		tries := func(when string, want int) {
			t.Helper()
			wantEqual(t, "tries "+when, w.google.triesTo(b.Email), want)
		}
		w.clock.advance(2*time.Minute - time.Millisecond)
		tries("before the first delay is over", 1)
		w.clock.advance(time.Millisecond)
		tries("after it", 2)
		// What it does next tells that the confirmation's own try counted.
		w.clock.advance(4*time.Minute - time.Millisecond)
		tries("before the second delay is over", 2)
		w.clock.advance(time.Millisecond)
		if c.maybe {
			tries("after two that may have sent it", 2)
		} else {
			tries("after it", 3)
		}
	})
}

func TestGmailHasUntilConfirmWithin(t *testing.T) {
	// R-BN1R-GGJ5
	t.Parallel()
	// wantLeft checks that the call stands and that its email goes out with the
	// sender's first delay, and not before.
	wantLeft := func(w *world, done <-chan answer, tried int) {
		w.t.Helper()
		got := receive(w.t, done, "Confirm")
		w.must(got.err)
		wantEqual(w.t, "state", got.booking.State, store.Scheduled)
		wantEqual(w.t, "emails tried", len(w.google.log(opSend)), tried)
		b := got.booking
		email, notice := w.built(store.MailScheduled, b), w.built(store.MailOwnerScheduled, b)
		w.google.on(opSend, nil)
		w.start()
		w.clock.advance(2*time.Minute - time.Millisecond)
		w.wantSent(0, notice)
		w.clock.advance(time.Millisecond)
		w.wantSent(0, notice, email)
	}
	eachIn(t, map[string]bool{"its own event": false, "another Confirm of it": true}, func(t *testing.T, behind bool) {
		w := newWorld(t)
		b := w.waiting()
		var first verdict
		if behind {
			first = outOfOrder
		}
		event := w.google.first(t, opInsert, first)
		w.google.hold(t, opSend)
		done := w.pressing(b)
		if behind {
			done = w.pressing(b)
		}
		w.clock.advance(30 * time.Second)
		event.release()
		w.clock.advance(calls.ConfirmWithin - 30*time.Second - time.Millisecond)
		wantEqual(t, "emails tried", len(w.google.log(opSend)), 1)
		wantEqual(t, "state while Gmail has time", w.booking(b.ID).State, store.Held)
		w.clock.advance(time.Millisecond)
		wantLeft(w, done, 1)
	})
	t.Run("run out before Gmail is asked", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			b := w.waiting()
			event := w.google.first(t, opInsert, verdict{})
			done := w.pressing(b)
			w.clock.advance(calls.ConfirmWithin + time.Second)
			event.release()
			wantLeft(w, done, 0)
		})
	})
	t.Run("timed by Config.After", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			late := make(chan time.Time)
			w.cfg.After = func(d time.Duration) <-chan time.Time {
				if d == calls.ConfirmWithin {
					return late
				}
				return time.After(d)
			}
			w.engine = w.newEngine()
			b := w.waiting()
			w.google.hold(t, opSend)
			done := w.pressing(b)
			w.clock.advance(2 * calls.ConfirmWithin)
			wantEqual(t, "state while the timer runs", w.booking(b.ID).State, store.Held)
			close(late)
			wantLeft(w, done, 1)
		})
	})
}

func TestConfirmAgain(t *testing.T) {
	// R-XEVU-L5QZ
	t.Parallel()
	// Each is a try that fails, after which Google does its part again.
	failing := func(op string, v verdict) func(w *world, b store.Booking) {
		return func(w *world, b store.Booking) {
			w.saying(op, v)
			_, err := w.engine.Confirm(w.t.Context(), b.Link)
			wantErr(w.t, err, calls.ErrUnavailable)
			w.saying(op, verdict{})
		}
	}
	tries := map[string]func(w *world, b store.Booking){
		"refused by Gmail":         failing(opSend, refusals["the scheduler"]),
		"the insert's answer lost": failing(opInsert, verdict{lost: true}),
		"no link": func(w *world, b store.Booking) {
			w.google.meets(meetNone)
			failing(opList, verdict{})(w, b)
			w.google.meets(meetMade)
		},
		"its event left after a refusal": func(w *world, b store.Booking) {
			w.saying(opDelete, outOfOrder)
			failing(opSend, refusals["the message"])(w, b)
			w.saying(opDelete, verdict{})
		},
		"cut off by the scheduler's end": func(w *world, b store.Booking) {
			cut := w.engine
			w.google.on(opInsert, func(context.Context, request) verdict {
				go cut.Stop(over())
				return verdict{lost: true}
			})
			_, _ = w.engine.Confirm(w.t.Context(), b.Link)
			w.google.on(opInsert, nil)
			w.restart()
		},
	}
	between := map[string]func(w *world, b store.Booking){
		"at once":                       func(*world, store.Booking) {},
		"after a restart":               func(w *world, _ store.Booking) { w.restart() },
		"after the owner deleted it":    func(w *world, b store.Booking) { w.google.remove(b.ID) },
		"after a refusal":               failing(opSend, refusals["the message"]),
		"after the calendar failed":     failing(opInsert, outOfOrder),
		"after no answer to the change": failing(opGet, outOfOrder),
	}
	type trial struct {
		try, between func(w *world, b store.Booking)
	}
	cases := map[string]trial{}
	for first, try := range tries {
		for then, between := range between {
			cases[first+", "+then] = trial{try, between}
		}
	}
	eachIn(t, cases, func(t *testing.T, c trial) {
		w := newWorld(t)
		w.start()
		b := w.waiting()
		c.try(w, b)
		c.between(w, b)
		w.confirm(b)
		w.confirm(b)
		w.restart()
		w.confirm(b)
		w.clock.advance(time.Hour) // when an email that failed would be due
		w.wantOneCall(b)
	})
}

func TestConfirmAtOnce(t *testing.T) {
	// R-XEVU-L5QZ
	t.Parallel()
	type trial struct {
		op    string
		first verdict // what becomes of the first request of op
	}
	eachIn(t, map[string]trial{
		"all well":                     {opInsert, verdict{}},
		"the event not taken":          {opInsert, outOfOrder},
		"the insert's answer lost":     {opInsert, verdict{lost: true}},
		"Gmail refusing the message":   {opSend, refusals["the message"]},
		"Gmail refusing the scheduler": {opSend, refusals["the scheduler"]},
	}, func(t *testing.T, c trial) {
		w := newWorld(t)
		w.start()
		b := w.waiting()
		var asked atomic.Bool
		w.google.on(c.op, func(context.Context, request) verdict {
			if asked.Swap(true) {
				return verdict{}
			}
			return c.first
		})
		begin := make(chan struct{})
		var presses sync.WaitGroup
		for range 8 {
			presses.Go(func() {
				<-begin
				_, _ = w.engine.Confirm(context.Background(), b.Link)
			})
		}
		close(begin)
		presses.Wait()
		w.clock.advance(time.Hour)
		w.wantOneCall(b)
	})
}

func TestACorrectionWhileItsHoldIsConfirmed(t *testing.T) {
	// R-ZDBW-TFA5
	t.Parallel()
	eachIn(t, map[string]verdict{"Gmail taking the email": {}, "Gmail refusing it": {status: 400}}, func(t *testing.T, answer verdict) {
		w := newWorld(t)
		w.start()
		b := w.waiting()
		gate := w.google.first(t, opSend, answer)
		done := w.pressing(b)
		next, err := w.request(thursday, "dora@example.com", b.Fix)
		w.must(err)
		gate.release()
		receive(t, done, "Confirm")
		synctest.Wait()
		wantEqual(t, "states", []string{w.booking(b.ID).State, w.booking(next.ID).State}, []string{store.Cancelled, store.Held})
		w.confirm(next)
		wantEqual(t, "calendar", w.google.ids(), []string{next.ID})
	})
}
