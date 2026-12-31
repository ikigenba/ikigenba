package calls_test

import (
	"context"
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
