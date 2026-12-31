package calls_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// blocked is a world whose calendar blocks the one hour that is opened, so that
// a visit makes one calendar contact and nothing else.
func blocked(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.open(thursday)
	w.google.put("theirs", thursday, thursday.Add(time.Hour))
	return w
}

// visit has a visitor ask for the hour that is blocked.
func (w *world) visit() {
	w.t.Helper()
	if _, err := w.request(thursday, "dana@example.com", ""); !errors.Is(err, store.ErrTaken) && !errors.Is(err, calls.ErrUnavailable) {
		w.t.Fatalf("a visit ended with %v", err)
	}
}

// contacts are the ways the engine asks something of the calendar but its list.
// Each prepares one after a pass and returns what makes it, which can be
// repeated until Google answers.
var contacts = map[string]func(w *world) (contact func()){
	opInsert: func(w *world) func() {
		b := w.held(thursday, "dana@example.com")
		return func() { _, _ = w.engine.Confirm(w.t.Context(), b.Link) }
	},
	opPatch: func(w *world) func() {
		b := w.held(thursday, "dana@example.com")
		w.linkless(b)
		return func() { _, _ = w.engine.Confirm(w.t.Context(), b.Link) }
	},
	opGet: func(w *world) func() {
		w.google.remove(w.scheduled(thursday, "dana@example.com").ID)
		return w.pass
	},
	opDelete: func(w *world) func() {
		w.cancelled(w.scheduled(thursday, "dana@example.com"))
		return w.pass
	},
}

func TestGoogleRefusingTheCalendar(t *testing.T) {
	// R-MRHH-1P4A R-N00R-Q3B5
	for op, refusal := range map[string]verdict{
		opList:  {status: 401, reason: "authError"},
		opToken: {status: 400, reason: "invalid_grant"},
	} {
		t.Run(op+" before a pass has read the calendar", func(t *testing.T) {
			w := blocked(t)
			w.google.refuse(op, refusal.status, refusal.reason)
			w.visit()
			w.wantDenied("after a visit", op, refusal.status, refusal.reason)
			w.engine = w.newEngine()
			w.start()
			w.wantDenied("after a pass", op, refusal.status, refusal.reason)
		})
	}
	t.Run("the list and then a token", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.google.refuse(opList, 403, "accessNotConfigured")
		w.pass()
		w.wantDenied("while the list is refused", opList, 403, "accessNotConfigured")
		w.clock.advance(calls.Fresh + time.Second)
		w.wantDenied("with the reading stale", opList, 403, "accessNotConfigured")
		w.google.refuse(opToken, 400, "invalid_grant")
		w.google.fail(opList, 401) // which has the token thrown away
		w.pass()
		w.pass()
		w.wantDenied("while a token is refused", opToken, 400, "invalid_grant")
		w.google.on(opToken, nil)
		w.google.on(opList, nil)
		w.pass()
		w.wantGoogle("once it answers", calls.GoogleWorking)
	})
	for op, prepare := range contacts {
		t.Run(op, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			contact := prepare(w)
			w.google.refuse(op, 403, "forbidden")
			contact()
			w.wantDenied("while it is refused", op, 403, "forbidden")
			w.google.on(op, nil)
			contact()
			w.pass()
			w.wantGoogle("once it answers", calls.GoogleWorking)
		})
	}
}

func TestGoogleRefusingGmail(t *testing.T) {
	// R-MSPD-FGUZ R-N00R-Q3B5
	const reason = "accessNotConfigured"
	t.Run("before a pass has read the calendar", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday)
		w.google.refuse(opSend, 403, reason)
		gate := w.google.hold(t, opList)
		w.engine.Start(context.Background())
		gate.wait(t)
		w.ran()
		w.wantDenied("while the first pass reads it", opSend, 403, reason)
		gate.release()
		w.passed()
	})
	t.Run("until Gmail takes an email", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.held(thursday, "dana@example.com")
		w.google.refuse(opSend, 403, reason)
		w.pass()
		w.wantDenied("while Gmail refuses", opSend, 403, reason)
		w.clock.advance(calls.Fresh + time.Second)
		w.wantDenied("with the reading stale", opSend, 403, reason)
		w.google.fail(opList, 500)
		w.pass()
		w.wantDenied("with the calendar out", opSend, 403, reason)
		w.google.on(opList, nil)
		w.google.fail(opSend, 503)
		w.pass()
		w.wantDenied("after an email that got no answer", opSend, 403, reason)
		w.google.on(opSend, nil)
		w.pass()
		w.wantGoogle("once Gmail takes an email", calls.GoogleWorking)
	})
	t.Run("the email of a Confirm", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		b := w.held(thursday, "dana@example.com")
		w.drain()
		w.refuses(b, verdict{status: 403, reason: reason})
		w.wantDenied("after the Confirm", opSend, 403, reason)
		w.google.fail(opList, 500)
		_, _ = w.engine.Confirm(t.Context(), b.Link)
		w.wantDenied("with the calendar out", opSend, 403, reason)
		w.google.on(opList, nil)
		w.confirm(b)
		w.wantGoogle("once Gmail takes the email", calls.GoogleWorking)
	})
	t.Run("until it refuses only the email", func(t *testing.T) {
		w := newWorld(t)
		w.held(thursday, "dana@example.com")
		w.google.refuse(opSend, 403, reason)
		w.start()
		w.wantDenied("while Gmail refuses", opSend, 403, reason)
		w.google.fail(opSend, 400)
		w.pass()
		w.wantGoogle("once it refuses only the email", calls.GoogleWorking)
	})
	// With no email left to find out by, a refusal ends within two passes.
	t.Run("until the refused email has lost its point", func(t *testing.T) {
		w := newWorld(t)
		w.held(thursday, "dana@example.com")
		w.google.refuse(opSend, 403, reason)
		w.start()
		w.wantDenied("while Gmail refuses", opSend, 403, reason)
		w.clock.advance(store.HoldFor)
		w.pass()
		w.pass()
		w.wantGoogle("once the hold has ended", calls.GoogleWorking)
	})
	t.Run("until Gmail takes the email before a call", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday)
		w.google.refuse(opSend, 403, reason)
		w.start()
		w.wantDenied("while Gmail refuses", opSend, 403, reason)
		w.google.on(opSend, nil)
		w.run()
		w.wantGoogle("once Gmail takes it", calls.GoogleWorking)
	})
	t.Run("until the call of a refused email starts", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday)
		w.google.refuse(opSend, 403, reason)
		w.start()
		w.pass()
		w.pass()
		w.wantDenied("until the call starts", opSend, 403, reason)
		w.clock.set(thursday)
		w.run()
		w.pass()
		w.pass()
		w.wantGoogle("once it has started", calls.GoogleWorking)
	})
}

func TestGoogleUnavailable(t *testing.T) {
	// R-MTX9-T8LO R-N00R-Q3B5
	outages := map[string]verdict{"fails": {status: 503}, "gives no answer": {lost: true}}
	for name, outage := range outages {
		for _, op := range []string{opList, opToken} {
			t.Run(op+" "+name+" before a pass has read the calendar", func(t *testing.T) {
				w := blocked(t)
				w.google.on(op, func(context.Context, request) verdict { return outage })
				w.visit()
				w.wantGoogle("after a visit", calls.GoogleUnavailable)
				w.engine = w.newEngine()
				w.start()
				w.wantGoogle("after a pass", calls.GoogleUnavailable)
			})
		}
		t.Run(opList+" "+name, func(t *testing.T) {
			w := blocked(t)
			w.start()
			for what, contact := range map[string]func(){"visit": w.visit, "pass": w.pass} {
				w.google.on(opList, func(context.Context, request) verdict { return outage })
				contact()
				w.wantGoogle("after a "+what, calls.GoogleUnavailable)
				w.google.on(opList, nil)
				w.pass()
				w.wantGoogle("once it answers", calls.GoogleWorking)
			}
		})
	}
	for op, prepare := range contacts {
		t.Run(op, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			contact := prepare(w)
			w.google.fail(op, 503)
			contact()
			w.wantGoogle("while it fails", calls.GoogleUnavailable)
			w.google.on(op, nil)
			contact()
			w.pass()
			w.wantGoogle("once it answers", calls.GoogleWorking)
		})
	}
}

func TestGoogleUnknown(t *testing.T) {
	// R-MV56-70CD R-N00R-Q3B5
	w := blocked(t)
	w.start()
	w.wantGoogle("in an earlier run", calls.GoogleWorking)
	w.engine.Stop(t.Context())
	w.engine = w.newEngine()
	w.wantGoogle("before any contact", calls.GoogleUnknown)
	w.visit()
	w.wantGoogle("after a visit", calls.GoogleUnknown)
	for _, verdict := range []verdict{{status: 503}, {status: 403, reason: "forbidden"}} {
		w.google.refuse(opList, verdict.status, verdict.reason)
		w.visit()
		w.google.on(opList, nil)
		w.visit()
		w.wantGoogle("after visits of which the last was answered", calls.GoogleUnknown)
	}

	// Gmail takes an email, and fails to take another, before the pass has read
	// the calendar.
	w.scheduled(hourAfter(1), "kim@example.com")
	w.soon(hourAfter(2))
	w.clock.set(hourAfter(1).Add(-time.Minute))
	w.answering(verdict{}, verdict{status: 503})
	gate := w.google.hold(t, opList)
	w.engine.Start(context.Background())
	gate.wait(t)
	w.ran()
	w.clock.set(hourAfter(2).Add(-time.Minute))
	w.run()
	wantEqual(t, "emails tried", w.tries(), 2)
	w.wantGoogle("while the first pass reads the calendar", calls.GoogleUnknown)
	gate.release()
	w.passed()
	w.wantGoogle("after it", calls.GoogleWorking)

	w = blocked(t)
	w.google.fail(opList, 503)
	w.start()
	w.google.on(opList, nil)
	w.visit()
	w.wantGoogle("after a pass that failed and a visit that was answered", calls.GoogleUnknown)
}

func TestGoogleReadTooLongAgo(t *testing.T) {
	// R-MWD2-KS32 R-N00R-Q3B5
	w := blocked(t)
	w.start()
	w.clock.advance(calls.Fresh + time.Second)
	w.wantGoogle("once the reading is stale", calls.GoogleUnavailable)
	w.visit()
	w.wantGoogle("after a visit the calendar answered", calls.GoogleUnavailable)
	w.google.fail(opList, 503)
	w.pass()
	w.google.on(opList, nil)
	w.visit()
	w.wantGoogle("after a pass that failed and a visit that was answered", calls.GoogleUnavailable)
	w.pass()
	w.wantGoogle("after another pass", calls.GoogleWorking)
}

func TestGoogleWorking(t *testing.T) {
	// R-MXKY-YJTR R-N00R-Q3B5
	t.Run("while the last reading is fresh", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		for range 3 {
			w.wantGoogle("after a pass", calls.GoogleWorking)
			w.clock.advance(calls.Fresh - time.Second)
			w.wantGoogle("just before the reading is stale", calls.GoogleWorking)
			w.pass()
		}
	})
	t.Run("whatever becomes of one email", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		for n, failure := range []verdict{{status: 400}, {status: 503}, {lost: true}} {
			address := string(rune('p'+n)) + "@example.com"
			w.held(hourAfter(n+4), address)
			w.sentTo(address, failure)
			tried := w.tries()
			w.pass()
			if w.tries() == tried {
				t.Fatal("no email was tried")
			}
			w.wantGoogle("after an email that failed", calls.GoogleWorking)
		}
	})
	t.Run("whatever becomes of the email before a call", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday)
		w.answering(verdict{status: 503}, verdict{status: 400}, verdict{lost: true})
		w.start()
		for n := range 3 {
			wantEqual(t, "emails tried", w.tries(), n+1)
			w.wantGoogle("after one that failed", calls.GoogleWorking)
			w.run()
		}
	})
	t.Run("whatever becomes of one event", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		b := w.held(hourAfter(2), "c@example.com")
		w.google.fail(opInsert, 400)
		_, _ = w.engine.Confirm(t.Context(), b.Link)
		w.wantGoogle("after an event was not taken", calls.GoogleWorking)
		w.google.on(opInsert, nil)
		w.linkless(b)
		w.wantGoogle("after an event got no link", calls.GoogleWorking)
		w.google.remove(b.ID)
		_, _ = w.engine.Confirm(t.Context(), b.Link)
		w.wantGoogle("after an event was gone", calls.GoogleWorking)
		call := w.scheduled(hourAfter(3), "d@example.com")
		w.google.remove(call.ID)
		w.google.fail(opGet, 400)
		w.pass()
		w.wantGoogle("after no answer about an event", calls.GoogleWorking)
		w.google.fail(opDelete, 400)
		_, err := w.engine.CancelCall(t.Context(), call.ID)
		w.must(err)
		w.pass()
		w.wantGoogle("after a removal failed", calls.GoogleWorking)
	})
}
