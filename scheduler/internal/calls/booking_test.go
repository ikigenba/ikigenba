package calls_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// request asks the engine for an hour, as a client that never met its limit.
func (w *world) request(start time.Time, email, fix string) (store.Booking, error) {
	w.t.Helper()
	r := ask(start, email)
	r.Fix = fix
	return w.engine.Request(w.t.Context(), email+start.String(), r)
}

// wantSent checks which emails were sent after the first n, in any order.
func (w *world) wantSent(n int, want ...string) {
	w.t.Helper()
	got := w.google.messages()[n:]
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		w.t.Errorf("emails sent:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestHold(t *testing.T) {
	// R-Z9O7-O422
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		w.start()
		typed := visitor.Fields{Name: " Dana \t Visitor ", Email: " dana@example.com ", Phone: "218-555-0142 ", Note: " a made-up\r\nnote "}
		body, err := json.Marshal(map[string]string{
			"time": when.ID(thursday), "zone": "Asia/Tokyo",
			"name": typed.Name, "email": typed.Email, "phone": typed.Phone, "note": typed.Note,
		})
		w.must(err)
		visitor.New(visitor.Config{Calls: w.engine, Settings: w.settings, Now: w.clock.Now}).ServeHTTP(httptest.NewRecorder(),
			httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/visitor/hold", strings.NewReader(string(body))))
		synctest.Wait()

		hours, err := w.engine.Hours(t.Context(), thursday)
		w.must(err)
		if len(hours) != 1 || hours[0].State != calls.Held {
			t.Fatalf("hours %+v, want the one held", hours)
		}
		b := *hours[0].Booking
		wantEqual(t, "details", visitor.Fields{Name: b.Name, Email: b.Email, Phone: b.Phone, Note: b.Note}, visitor.Clean(typed))
		wantEqual(t, "zone", b.Zone, "Asia/Tokyo")
		w.wantSent(0, w.built(store.MailConfirm, b))
		wantEqual(t, "calendar", w.google.ids(), []string{})
	})
}

// eachIn runs a test in a bubble of its own for each of cases.
func eachIn[T any](t *testing.T, cases map[string]T, test func(t *testing.T, c T)) {
	t.Helper()
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) { test(t, c) })
		})
	}
}

func TestAnAddressThatHasABooking(t *testing.T) {
	// R-ZC40-FNJG
	t.Parallel()
	eachIn(t, map[string]struct {
		kind string
		book func(w *world, start time.Time, email string) store.Booking
	}{
		"a hold": {store.MailConfirm, (*world).held},
		"a call": {store.MailAlready, (*world).scheduled},
	}, func(t *testing.T, c struct {
		kind string
		book func(w *world, start time.Time, email string) store.Booking
	}) {
		w := newWorld(t)
		b := c.book(w, thursday, "dana@example.com")
		w.open(hourAfter(1))
		w.start()
		w.clock.advance(time.Hour)
		n := len(w.google.messages())
		if _, err := w.request(hourAfter(1), "Dana@Example.com", ""); err == nil {
			t.Error("a second hour was held")
		}
		synctest.Wait()
		w.wantSent(n, w.built(c.kind, b))
		wantEqual(t, "the booking", w.booking(b.ID), b)
	})
}

func TestCorrection(t *testing.T) {
	// R-ZDBW-TFA5
	t.Parallel()
	eachIn(t, map[string]time.Time{"at its hour": thursday, "to another hour": hourAfter(1)}, func(t *testing.T, start time.Time) {
		w := newWorld(t)
		w.open(thursday, hourAfter(1))
		w.held(hourAfter(2), "eve@example.com")
		old, err := w.request(thursday, "dana@exmple.com", "")
		w.must(err)
		w.clock.advance(time.Hour)
		for _, none := range []time.Time{hourAfter(2), hourAfter(3)} { // one is held, the other not open
			if _, err := w.request(none, "dana@example.com", old.Fix); err == nil {
				t.Error("an hour that is not free was held")
			}
			wantEqual(t, "the hold", w.booking(old.ID), old)
		}

		b, err := w.request(start, "dana@example.com", old.Fix)
		w.must(err)
		wantEqual(t, "the new hold", []string{b.State, b.Email, when.ID(b.Start)}, []string{store.Held, "dana@example.com", when.ID(start)})
		wantEqual(t, "its end", b.HoldEnds.UTC(), w.clock.Now().Add(store.HoldFor))
		if b.Link == old.Link || b.Fix == old.Fix {
			t.Error("the new hold has a secret of the old one")
		}
		found, err := w.engine.Find(t.Context(), old.Link)
		w.must(err)
		wantEqual(t, "by the old link", []string{found.ID, found.State}, []string{old.ID, store.Cancelled})
		_, _ = w.engine.Confirm(t.Context(), old.Link)
		wantEqual(t, "states after the old link's Confirm", []string{w.booking(old.ID).State, w.booking(b.ID).State}, []string{store.Cancelled, store.Held})
		wantEqual(t, "calendar", w.google.ids(), []string{})
		w.confirm(b)
	})
}

func TestMidnight(t *testing.T) {
	// R-ZEJT-770U
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday, hourAfter(1), hourAfter(2))
		w.clock.set(time.Date(2027, 1, 5, 23, 30, 0, 0, chicago()))
		confirmed, err := w.request(thursday, "dana@example.com", "")
		w.must(err)
		corrected, err := w.request(hourAfter(1), "eve@exmple.com", "")
		w.must(err)
		w.clock.set(time.Date(2027, 1, 6, 0, 30, 0, 0, chicago()))
		w.confirm(confirmed)
		wantEqual(t, "another hour", w.state(hourAfter(2)), calls.Soon)
		if _, err := w.request(hourAfter(2), "eve@example.com", corrected.Fix); err == nil {
			t.Error("another hour was held that is too soon")
		}
		b, err := w.request(hourAfter(1), "eve@example.com", corrected.Fix)
		w.must(err)
		wantEqual(t, "the corrected hold", []string{b.State, b.Email}, []string{store.Held, "eve@example.com"})
	})
}

func TestTheWordsOfAnEvent(t *testing.T) {
	// R-VJDE-I66Q
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.confirm(b)
		w.google.mu.Lock()
		said := []any{w.google.events[b.ID]["summary"], w.google.events[b.ID]["description"]}
		w.google.mu.Unlock()
		title, description := mails.Event(b)
		wantEqual(t, "the event's words", said, []any{title, description})
	})
}

func TestAVisitorWhoLeaves(t *testing.T) {
	// R-EAB0-LJI4
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		// leaving has the visitor close the page while Google is asked that.
		leaving := func(op string) context.Context {
			ctx, leave := context.WithCancel(context.Background())
			t.Cleanup(leave)
			w.google.on(op, func(context.Context, request) verdict {
				leave()
				return verdict{}
			})
			return ctx
		}
		b, err := w.engine.Request(over(), client, ask(thursday, "dana@example.com"))
		w.must(err)
		wantEqual(t, "after the request", w.booking(b.ID).State, store.Held)
		_, err = w.engine.Confirm(leaving(opInsert), b.Link)
		w.must(err)
		wantEqual(t, "after Confirm", w.booking(b.ID).State, store.Scheduled)
		wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
		_, err = w.engine.CancelLink(over(), b.Link)
		w.must(err)
		wantEqual(t, "after Cancel", w.booking(b.ID).State, store.Cancelled)
	})
}

func TestEmailsOfACancellation(t *testing.T) {
	// R-RYD0-O4DK
	t.Parallel()
	byVisitor := func(w *world, b store.Booking) error {
		_, err := w.engine.CancelLink(w.t.Context(), b.Link)
		return err
	}
	byOwner := func(w *world, b store.Booking) error {
		_, err := w.engine.CancelCall(w.t.Context(), b.ID)
		return err
	}
	type ending struct {
		book   func(w *world, start time.Time, email string) store.Booking
		cancel func(w *world, b store.Booking) error
		want   []string
	}
	eachIn(t, map[string]ending{
		"a call, by the visitor": {(*world).scheduled, byVisitor, []string{store.MailOwnerCancelled}},
		"a call, by the owner":   {(*world).scheduled, byOwner, []string{store.MailOwnerCancelled, store.MailCancelled}},
		"a hold, by the visitor": {(*world).held, byVisitor, nil},
	}, func(t *testing.T, c ending) {
		w := newWorld(t)
		b := c.book(w, thursday, "dana@example.com")
		w.drain()
		w.start()
		w.must(c.cancel(w, b))
		_ = c.cancel(w, b)
		synctest.Wait()
		b = w.booking(b.ID)
		var want []string
		for _, kind := range c.want {
			want = append(want, w.built(kind, b))
		}
		w.wantSent(0, want...)
	})

	type confirmation struct {
		op     string // what Google is asked as the hold is given up
		answer verdict
		sent   bool
	}
	eachIn(t, map[string]confirmation{
		"a hold, while its event is inserted":           {opInsert, verdict{}, false},
		"a hold, while Gmail takes its scheduled email": {opSend, verdict{}, true},
		"a hold, while Gmail refuses it":                {opSend, verdict{status: 400}, false},
		"a hold, while Gmail gives no answer to it":     {opSend, verdict{status: 503}, false},
	}, func(t *testing.T, c confirmation) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.drain()
		w.start()
		gate := w.google.first(t, c.op, c.answer)
		confirmed := make(chan struct{})
		go func() { defer close(confirmed); _, _ = w.engine.Confirm(context.Background(), b.Link) }()
		gate.wait(t)
		w.must(byVisitor(w, b))
		gate.release()
		receive(t, confirmed, "Confirm")
		b.MeetURL = w.google.link(b.ID)
		var want []string
		if c.sent {
			want = []string{w.built(store.MailScheduled, b)}
		}
		w.clock.advance(time.Hour) // when an email that failed is due again
		w.wantSent(0, want...)
		wantEqual(t, "state", w.booking(b.ID).State, store.Cancelled)
		wantEqual(t, "calls told of", len(w.recorded(trail.BookingScheduled)), 0)
		wantEqual(t, "calendar", w.google.ids(), []string{})
	})
}

// first has the first request of op wait until the test lets it go and answered
// so then, and lets the others pass.
func (g *fakeGoogle) first(t *testing.T, op string, answer verdict) *gate {
	t.Helper()
	h := newGate(t)
	var asked atomic.Bool
	g.on(op, func(ctx context.Context, _ request) verdict {
		if asked.Swap(true) {
			return verdict{}
		}
		h.arrived <- struct{}{}
		select {
		case <-h.open:
		case <-ctx.Done():
		}
		return answer
	})
	return h
}
