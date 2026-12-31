package calls_test

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// soon is a call as Confirm leaves it, with none of its other emails queued and
// its starting email due from now on.
func (w *world) soon(start time.Time) {
	w.t.Helper()
	w.scheduled(start, "a@example.com")
	w.drain()
	w.clock.set(start.Add(-store.StartingBefore))
}

// answering has Gmail treat each email by the next of those verdicts, and take
// all after them.
func (w *world) answering(verdicts ...verdict) {
	n := 0
	w.google.on(opSend, func(context.Context, request) verdict {
		if n++; n > len(verdicts) {
			return verdict{}
		}
		return verdicts[n-1]
	})
}

// tries is how many emails Gmail was asked to take.
func (w *world) tries() int { return len(w.google.log(opSend)) }

// restart stops the engine as an ordinary stop does and starts another.
func (w *world) restart() {
	w.t.Helper()
	w.engine.Stop(context.Background())
	w.engine = w.newEngine()
	w.start()
}

func TestStartingEmail(t *testing.T) {
	// R-ZPIW-N4P3
	for name, prepare := range map[string]func(w *world, b store.Booking){
		"": func(*world, store.Booking) {},
		" an earlier release scheduled": func(w *world, _ store.Booking) {
			w.must(w.db.Write(w.t.Context(), execAll("UPDATE bookings SET confirmed = NULL")))
		},
		" whose event is an all-day one":    func(w *world, b store.Booking) { w.google.allDay(b.ID, hourAfter(24)) },
		" whose other emails Gmail refuses": func(w *world, _ store.Booking) { w.google.fail(opSend, 400) },
	} {
		t.Run("a call"+name, func(t *testing.T) {
			w := newWorld(t)
			b := w.scheduled(thursday, "a@example.com")
			prepare(w, b)
			w.start()
			w.pass()
			w.google.on(opSend, nil)
			w.drain()
			// What the visitor is sent; the owner's notice may go out as well.
			sent := func() []string {
				return slices.DeleteFunc(w.google.messages(), func(raw string) bool { return !strings.Contains(raw, "To: \"Dana Visitor\" <"+b.Email+">") })
			}
			before := len(sent())
			w.clock.set(thursday.Add(-store.StartingBefore - time.Second))
			w.run()
			wantEqual(t, "sent before the moment", len(sent()), before)
			w.clock.advance(calls.StartingEvery)
			w.run()
			want := []string{w.built(store.MailStarting, w.booking(b.ID))}
			wantEqual(t, "sent after it", sent()[before:], want)
			w.clock.advance(calls.StartingEvery)
			w.run()
			w.restart()
			wantEqual(t, "sent in the end", sent()[before:], want)
		})
	}
	t.Run("a restart while it is sent", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday)
		gate := w.google.hold(t, opSend)
		w.engine.Start(context.Background())
		gate.wait(t)
		w.passed()
		stopped := stop(context.Background(), t, w.engine)
		gate.release()
		receive(t, stopped, "Stop")
		w.ran()
		w.engine = w.newEngine()
		w.start()
		wantEqual(t, "sent", w.google.recipients(t), []string{"a@example.com"})
	})
	t.Run("cancelled calls", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		var starts []time.Time
		for n, cancel := range slices.Sorted(maps.Keys(cancels)) {
			cancels[cancel](w, w.scheduled(hourAfter(n), "a@example.com"))
			w.pass()
			starts = append(starts, hourAfter(n))
		}
		w.drain()
		for _, start := range starts {
			before := w.tries()
			w.clock.set(start.Add(-store.StartingBefore))
			w.run()
			wantEqual(t, "tried for a cancelled call", w.tries(), before)
		}
	})
	for late, want := range map[time.Duration][]string{-time.Second: {store.MailStarting}, time.Second: {}} {
		t.Run("confirmed "+late.String()+" after the moment", func(t *testing.T) {
			w := newWorldWith(t, 0)
			w.clock.set(thursday.Add(late - store.StartingBefore))
			b := w.held(thursday, "a@example.com")
			w.drain()
			w.start()
			w.confirm(b)
			w.google.awaitSent(t, 2) // the scheduled email and the owner's
			w.pass()
			for range 3 {
				w.clock.advance(calls.StartingEvery)
				w.run()
			}
			wantEqual(t, "sent after those two", w.finished("sent")[2:], want)
		})
	}
}

func TestStartingEmailNotSent(t *testing.T) {
	// R-FVGT-K4WF
	for name, failure := range map[string]struct {
		verdict
		state string
	}{
		"for what it is": {verdict{status: 400}, calls.GoogleWorking},
		"by an outage":   {verdict{status: 503}, calls.GoogleWorking},
		"by a refusal":   {verdict{status: 403, reason: "accessNotConfigured"}, calls.GoogleRefusing},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.scheduled(hourAfter(1), "b@example.com")
			w.soon(thursday)
			w.google.refuse(opSend, failure.status, failure.reason)
			w.start()
			failing := func(until time.Time) {
				t.Helper()
				for w.clock.Now().Before(until) {
					n := w.tries()
					w.run()
					w.clock.advance(calls.StartingEvery)
					w.run()
					w.clock.advance(calls.StartingEvery)
					if w.tries() == n {
						t.Fatalf("not tried in the minute before %v", w.clock.Now())
					}
				}
			}
			failing(thursday)
			w.pass()
			wantEqual(t, "Google", w.engine.Google().State, failure.state)
			n := w.tries()
			w.run()
			wantEqual(t, "tried once the call has started", w.tries(), n)

			// The other's is taken in its last minute.
			w.clock.set(hourAfter(1).Add(-store.StartingBefore))
			failing(hourAfter(1).Add(-time.Minute))
			w.google.on(opSend, nil)
			w.run()
			wantEqual(t, "sent", w.google.recipients(t), []string{"b@example.com"})
		})
	}
}

func TestStartingEmailOfUnknownFate(t *testing.T) {
	// R-ZQQT-0WFS
	t.Run("its answer lost", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.soon(thursday)
		lost, unsent := verdict{lost: true}, verdict{status: 503}
		w.answering(unsent, lost, unsent, unsent, lost)
		for range 8 {
			w.run()
		}
		w.restart()
		wantEqual(t, "tried", w.tries(), 5)
		wantEqual(t, "sent", len(w.google.messages()), 2)
	})
	t.Run("the scheduler crashed", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday)
		// Gmail takes the email, and from then on the scheduler records nothing.
		w.google.on(opSend, func(context.Context, request) verdict {
			w.db.SetFailing(true)
			return verdict{}
		})
		for _, want := range []int{1, 2, 2} {
			w.start()
			w.engine.Stop(over())
			w.db.SetFailing(false)
			w.engine = w.newEngine()
			wantEqual(t, "sent", len(w.google.messages()), want)
		}
	})
}

func TestStartingEmailReplacesTheOthers(t *testing.T) {
	// R-ZRYP-EO6H
	// In New York, the visitor's zone, this call is just after midnight, so that
	// its reminder still has a point 15 minutes before.
	early := time.Date(2027, 1, 7, 5, 5, 0, 0, time.UTC)
	t.Run("that wait", func(t *testing.T) {
		for _, first := range []bool{true, false} {
			w := newWorld(t)
			w.scheduled(early, "a@example.com")
			w.google.fail(opSend, 400)
			w.start()
			w.clock.set(early.Add(-20 * time.Hour))
			w.pass()
			for _, kind := range []string{store.MailScheduled, store.MailReminder} {
				if !slices.Contains(w.finished("failed"), kind) {
					t.Fatalf("no %s email waits", kind)
				}
			}
			w.google.on(opSend, nil)
			w.clock.set(early.Add(-10 * time.Minute))
			want := []string{store.MailOwnerScheduled, store.MailReminder}
			if first {
				w.run()
				want = []string{store.MailOwnerScheduled, store.MailStarting}
			}
			w.pass()
			w.clock.advance(9 * time.Minute)
			w.pass()
			sent := slices.DeleteFunc(w.finished("sent"), func(kind string) bool { return !first && kind == store.MailScheduled })
			slices.Sort(sent)
			wantEqual(t, "sent", sent, want)
		}
	})
	t.Run("a reminder not yet due", func(t *testing.T) {
		for _, first := range []bool{true, false} {
			w := newWorld(t)
			w.start()
			w.soon(early)
			want := []string{store.MailReminder}
			if first {
				w.run()
				want = []string{store.MailStarting}
			}
			w.pass()
			w.pass()
			wantEqual(t, "sent", w.finished("sent"), want)
		}
	})
}
