package calls_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// aCall is a call on thursday that the engine confirmed, in a world where it
// runs and nothing is left to do for now.
func aCall(t *testing.T) (*world, store.Booking) {
	t.Helper()
	w := newWorld(t)
	w.start()
	return w, w.called(thursday, "dana@example.com")
}

// called is a call the engine confirmed.
func (w *world) called(start time.Time, email string) store.Booking {
	w.t.Helper()
	b := w.held(start, email)
	w.confirm(b)
	synctest.Wait()
	return w.booking(b.ID)
}

// shortNotice has the world take a hold of any hour to come.
func (w *world) shortNotice() {
	w.settings.NoticeDays = 0
	w.store = store.New(w.db, store.Config{Now: w.clock.Now, Rand: &source{}, Notice: w.settings.Notice(), RequestsPerHour: 5, MaxHolds: 10, EmailsPerDay: 20,
		Write: func(kind string, b store.Booking, now time.Time) ([]byte, error) {
			return mails.Build(w.settings, kind, b, now)
		}})
	w.cfg.Store, w.cfg.Settings = w.store, w.settings
	w.engine = w.newEngine()
}

// cut ends the engine in the middle of what it does and builds another, which
// does nothing yet.
func (w *world) cut() {
	w.t.Helper()
	w.engine.Stop(over())
	w.engine = w.newEngine()
}

// taken returns the hours that booking takes.
func (w *world) taken(id string) []string {
	w.t.Helper()
	hours, err := w.engine.Hours(w.t.Context(), monday.Add(-24*time.Hour))
	w.must(err)
	var out []string
	for _, h := range hours {
		if h.Booking != nil && h.Booking.ID == id {
			out = append(out, when.ID(h.Start))
		}
	}
	return out
}

// hoursFrom spells n hours from that start.
func hoursFrom(start time.Time, n int) []string {
	var out []string
	for i := range n {
		out = append(out, when.ID(start.Add(time.Duration(i)*time.Hour)))
	}
	return out
}

// shown is the event with that id as Google answers it, empty for none.
func (g *fakeGoogle) shown(id string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	raw, err := json.Marshal(g.events[id])
	if err != nil {
		return err.Error()
	}
	return string(raw)
}

// wantEvent checks that the event of a call stands as the call says.
func (w *world) wantEvent(b store.Booking) {
	w.t.Helper()
	w.google.mu.Lock()
	defer w.google.mu.Unlock()
	e := w.google.events[b.ID]
	start, end := e.span()
	title, description := mails.Event(b)
	wantEqual(w.t, "the event",
		[]any{e["status"], when.ID(start), when.ID(end), e["summary"], e["description"], e["hangoutLink"]},
		[]any{"confirmed", when.ID(b.Start), when.ID(b.End()), title, description, b.MeetURL})
}

// tries is how often Gmail was asked to send that very message.
func (w *world) tries(text string) int {
	n := 0
	for _, r := range w.google.log(opSend) {
		if message(r.body) == text {
			n++
		}
	}
	return n
}

// outcomes returns the kind of each email of a booking whose try ended so, in
// order.
func (w *world) outcomes(id string, result store.Result) []string {
	w.t.Helper()
	kinds := []string{}
	for _, e := range w.recorded(trail.MailFinished) {
		if e.Attrs["booking"] == id && e.Attrs["result"] == string(result) {
			kind, _ := e.Attrs["kind"].(string)
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// sentTimes is how many emails of that kind were sent for a booking.
func (w *world) sentTimes(id, kind string) int {
	w.t.Helper()
	return len(slices.DeleteFunc(w.outcomes(id, store.Sent), func(k string) bool { return k != kind }))
}

// brings checks that the moment at, and none before it, brings that one email.
func (w *world) brings(at time.Time, kind string, b store.Booking) {
	w.t.Helper()
	w.clock.set(at.Add(-time.Second))
	n := len(w.google.messages())
	w.clock.set(at)
	w.wantSent(n, w.built(kind, b))
}

// changing is a change to a call that runs while the test goes on.
type changing struct {
	done chan struct{}
	b    store.Booking
	err  error
}

func begin(change func(ctx context.Context) (store.Booking, error)) *changing {
	c := &changing{done: make(chan struct{})}
	go func() {
		defer close(c.done)
		c.b, c.err = change(context.Background())
	}()
	return c
}

func (c *changing) wait(t *testing.T) (store.Booking, error) {
	t.Helper()
	receive(t, c.done, "a change to end")
	return c.b, c.err
}

// A way is one of the two that change a call.
type way func(ctx context.Context, e *calls.Engine, id string) (store.Booking, error)

func moveTo(start time.Time) way {
	return func(ctx context.Context, e *calls.Engine, id string) (store.Booking, error) {
		return e.Move(ctx, id, start)
	}
}

func lengthOf(minutes int) way {
	return func(ctx context.Context, e *calls.Engine, id string) (store.Booking, error) {
		return e.SetLength(ctx, id, minutes)
	}
}
