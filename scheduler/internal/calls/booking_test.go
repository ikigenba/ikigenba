package calls_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/standin"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

const client = "192.0.2.1"

func TestConflicts(t *testing.T) {
	// R-IWZL-RVE0
	w := newWorld(t)
	hour := func(h, m int) time.Time {
		return time.Date(2027, 1, 7, h, m, 0, 0, chicago())
	}
	nine, ten, eleven := hour(9, 0), hour(10, 0), hour(11, 0)
	w.open(nine, ten, eleven)
	w.start()
	taken := func(what string, want ...time.Time) {
		t.Helper()
		w.pass()
		for _, h := range []time.Time{nine, ten, eleven} {
			state := calls.Open
			if slices.Contains(want, h) {
				state = calls.Blocked
			}
			wantEqual(t, what+" at "+h.Format(time.Kitchen), w.state(h), state)
		}
	}
	taken("nothing")
	for _, c := range []struct {
		what     string
		from, to time.Time
		want     []time.Time
	}{
		{"an event 10:00 to 11:00", ten, eleven, []time.Time{ten}},
		{"an event 10:30 to 10:45", hour(10, 30), hour(10, 45), []time.Time{ten}},
		{"an event 9:59 to 11:01", hour(9, 59), hour(11, 1), []time.Time{nine, ten, eleven}},
		{"an event over the day", hour(0, 0), hour(23, 0), []time.Time{nine, ten, eleven}},
		{"an event 10:59 to 11:00", hour(10, 59), eleven, []time.Time{ten}},
	} {
		w.google.put("theirs", c.from, c.to)
		taken(c.what, c.want...)
		for _, h := range []time.Time{nine, ten, eleven} {
			if slices.Contains(c.want, h) {
				_, err := w.engine.Request(t.Context(), c.what+h.String(), ask(h, "dana@example.com"))
				wantErr(t, err, store.ErrTaken)
			} else {
				b, err := w.engine.Request(t.Context(), c.what+h.String(), ask(h, "dana@example.com"))
				w.must(err)
				_, err = w.engine.CancelLink(t.Context(), b.Link)
				w.must(err)
			}
		}
	}
	w.google.remove("theirs")

	// The scheduler's own events take nothing, wherever the owner put them:
	// a call's, moved over 10:00, while its booking is marked.
	call := w.scheduled(thursday.Add(24*time.Hour), "eve@example.com")
	w.google.put(call.ID, ten, eleven)
	taken("a marked booking's event")
	b, err := w.engine.Request(t.Context(), "own", ask(ten, "dana@example.com"))
	w.must(err)

	// Nor does that of the booking being confirmed, though it is not marked.
	w.google.put(b.ID, ten, eleven)
	b, err = w.engine.Confirm(t.Context(), b.Link)
	w.must(err)
	wantEqual(t, "state", b.State, store.Scheduled)

	// An event of a booking that is not marked takes its hour from others.
	finn := w.held(thursday.Add(25*time.Hour), "finn@example.com")
	w.google.put(finn.ID, nine, ten)
	_, err = w.engine.Request(t.Context(), "unmarked", ask(nine, "gina@example.com"))
	wantErr(t, err, store.ErrTaken)

	// And one marked only once the list was asked for is not known as ours.
	w.google.on(opList, func(context.Context, request) verdict {
		_, err := w.store.Mark(context.Background(), finn.ID)
		if err != nil {
			t.Error(err)
		}
		return verdict{}
	})
	w.pass()
	wantEqual(t, "marked too late", w.state(nine), calls.Blocked)
	w.pass()
	wantEqual(t, "marked in time", w.state(nine), calls.Open)
}

func TestRequest(t *testing.T) {
	// R-OLR4-KA59
	t.Run("held", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		r := ask(thursday, "dana@example.com")
		got, err := w.engine.Request(t.Context(), client, r)
		w.must(err)
		wantEqual(t, "booking", got, w.booking(got.ID))
		wantEqual(t, "request", store.Request{Start: got.Start, Name: got.Name, Email: got.Email, Phone: got.Phone, Note: got.Note, Zone: got.Zone}, r)
		wantEqual(t, "state", got.State, store.Held)
		listed := w.google.log(opList)[0].query
		wantEqual(t, "from", parse(t, listed["timeMin"][0]), thursday)
		wantEqual(t, "to", parse(t, listed["timeMax"][0]), thursday.Add(time.Hour))
	})
	t.Run("limit", func(t *testing.T) {
		w := newWorld(t)
		for range 5 {
			w.must(w.store.Admit(t.Context(), client))
		}
		// The limit is told before the hour, which is not even opened.
		_, err := w.engine.Request(t.Context(), client, ask(thursday, "dana@example.com"))
		wantErr(t, err, store.ErrLimit)
		wantEqual(t, "contacts", len(w.google.log()), 0)
	})
	t.Run("counted", func(t *testing.T) {
		w := newWorld(t)
		for range 5 {
			_, err := w.engine.Request(t.Context(), client, ask(thursday, "dana@example.com"))
			wantErr(t, err, store.ErrTaken)
		}
		_, err := w.engine.Request(t.Context(), client, ask(thursday, "dana@example.com"))
		wantErr(t, err, store.ErrLimit)
	})
	t.Run("not offered", func(t *testing.T) {
		w := newWorld(t)
		near := time.Date(2027, 1, 5, 23, 0, 0, 0, chicago()) // the last hour of tomorrow
		w.open(near, thursday.Add(time.Hour))
		for _, start := range []time.Time{near, thursday, thursday.Add(30 * time.Minute)} {
			_, err := w.engine.Request(t.Context(), client, ask(start, "dana@example.com"))
			wantErr(t, err, store.ErrTaken)
		}
		// Occupied, but closed.
		w.held(thursday, "eve@example.com")
		w.must(closeHour(w, thursday))
		_, err := w.engine.Request(t.Context(), client, ask(thursday, "dana@example.com"))
		wantErr(t, err, store.ErrTaken)
		wantEqual(t, "contacts", len(w.google.log()), 0)
	})
	t.Run("too soon by now", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday.Add(2 * time.Hour))
		midnight := time.Date(2027, 1, 6, 0, 0, 0, 0, chicago())
		request := func(start time.Time, fix string) (store.Booking, error) {
			r := ask(start, "finn@example.com")
			r.Fix = fix
			return w.engine.Request(t.Context(), start.String()+fix, r)
		}
		refused := func(what string, start time.Time, fix string) {
			t.Helper()
			_, err := request(start, fix)
			wantErr(t, err, store.ErrTaken)
			wantEqual(t, "contacts for "+what, len(w.google.log()), 0)
		}
		w.clock.set(midnight.Add(-3 * time.Hour))
		ended := w.held(thursday, "dana@example.com")
		w.clock.set(midnight)
		refused("an ended hold's hour", thursday, ended.Fix)
		w.clock.set(midnight.Add(-time.Hour))
		b, other := w.held(thursday, "dana@example.com"), w.held(thursday.Add(time.Hour), "eve@example.com")
		call := w.scheduled(thursday.Add(3*time.Hour), "gina@example.com")
		cancelled := w.held(thursday.Add(4*time.Hour), "hugo@example.com")
		_, err := w.store.Cancel(t.Context(), cancelled.ID, false)
		w.must(err)
		w.clock.set(midnight)
		refused("a call's own hour", call.Start, call.Fix)
		refused("a cancelled hold's hour", cancelled.Start, cancelled.Fix)
		refused("another hour", thursday.Add(2*time.Hour), b.Fix)
		refused("the hour of another's hold", other.Start, b.Fix)
		refused("its hour without its fix", thursday, "")
		refused("its hour by its link", thursday, b.Link)
		w.must(closeHour(w, thursday))
		refused("its hour, closed", thursday, b.Fix)
		w.open(thursday)
		got, err := request(thursday, b.Fix)
		w.must(err)
		wantEqual(t, "state and hour", []any{got.State, got.Start}, []any{store.Held, thursday})
		wantEqual(t, "lists", len(w.google.log(opList)), 1)
	})
	t.Run("Google failing", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		w.google.put("theirs", thursday, thursday.Add(time.Hour))
		w.google.fail(opList, 500)
		_, err := w.engine.Request(t.Context(), client, ask(thursday, "dana@example.com"))
		wantErr(t, err, calls.ErrUnavailable)
		wantEqual(t, "state", w.state(thursday), calls.Open)
		wantEqual(t, "emails", w.drain(), []string{})
	})
	t.Run("while Gmail refuses", func(t *testing.T) {
		w := newWorld(t)
		w.held(thursday, "eve@example.com") // whose email finds the refusal
		free := thursday.Add(time.Hour)
		w.open(free)
		w.google.fail(opSend, 403)
		w.start()
		w.google.forget()
		// The hour is told first, and the limit before it.
		_, err := w.engine.Request(t.Context(), client, ask(monday, "dana@example.com"))
		wantErr(t, err, store.ErrTaken)
		for range 4 {
			_, err = w.engine.Request(t.Context(), client, ask(free, "dana@example.com"))
			wantErr(t, err, calls.ErrUnavailable)
		}
		_, err = w.engine.Request(t.Context(), client, ask(free, "dana@example.com"))
		wantErr(t, err, store.ErrLimit)
		wantEqual(t, "contacts", w.google.ops(), nil)
		wantEqual(t, "state", w.state(free), calls.Open)
		w.google.on(opSend, nil)
		w.pass()
		_, err = w.engine.Request(t.Context(), "192.0.2.2", ask(free, "dana@example.com"))
		w.must(err)
	})
	t.Run("blocked since the last pass", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		w.start()
		w.google.put("theirs", thursday, thursday.Add(time.Hour))
		wantEqual(t, "state", w.state(thursday), calls.Open)
		_, err := w.engine.Request(t.Context(), client, ask(thursday, "dana@example.com"))
		wantErr(t, err, store.ErrTaken)
	})
	t.Run("what Hold returns", func(t *testing.T) {
		w := newWorld(t)
		w.held(thursday, "dana@example.com")
		w.open(thursday.Add(time.Hour))
		// The hour is taken as well: Hold tells the visitor the first.
		got, err := w.engine.Request(t.Context(), client, ask(thursday, "dana@example.com"))
		wantErr(t, err, store.ErrHeld)
		wantEqual(t, "booking", got, store.Booking{})
		_, err = w.engine.Request(t.Context(), client, ask(thursday, "eve@example.com"))
		wantErr(t, err, store.ErrTaken)
		w.scheduled(thursday.Add(2*time.Hour), "finn@example.com")
		got, err = w.engine.Request(t.Context(), client, ask(thursday.Add(time.Hour), "finn@example.com"))
		wantErr(t, err, store.ErrAlready)
		wantEqual(t, "booking", got, store.Booking{})
	})
	t.Run("two at once", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		errs := together(2, func(i int) error {
			_, err := w.engine.Request(t.Context(), client, ask(thursday, []string{"dana@example.com", "eve@example.com"}[i]))
			return err
		})
		if (errs[0] == nil) == (errs[1] == nil) || !errors.Is(errors.Join(errs...), store.ErrTaken) {
			t.Errorf("errors %v, want one hold and one refusal", errs)
		}
	})
}

// beforeMidnight has a visitor hold 9 AM of the Thursday at 11:30 PM of the
// Tuesday, 10 AM being open too, and then makes it 12:30 AM of the Wednesday.
func beforeMidnight(t *testing.T) (*world, store.Booking) {
	t.Helper()
	w := newWorld(t)
	nine := thursday.Add(-time.Hour)
	w.open(nine, thursday)
	w.clock.set(time.Date(2027, 1, 5, 23, 30, 0, 0, chicago()))
	b, err := w.engine.Request(t.Context(), client, ask(nine, "dana@exmple.com"))
	w.must(err)
	w.clock.set(time.Date(2027, 1, 6, 0, 30, 0, 0, chicago()))
	return w, b
}

func TestRequestCorrectsAfterMidnight(t *testing.T) {
	// R-FIZQ-V5PW
	w, first := beforeMidnight(t)
	r := ask(thursday, "dana@example.com")
	r.Fix = first.Fix
	_, err := w.engine.Request(t.Context(), client, r)
	wantErr(t, err, store.ErrTaken)
	wantEqual(t, "the hold", w.booking(first.ID), first)
	r.Start = first.Start
	got, err := w.engine.Request(t.Context(), client, r)
	w.must(err)
	wantEqual(t, "the new hold", got, w.booking(got.ID))
	wantEqual(t, "its state, hour and address", []any{got.State, got.Start, got.Email}, []any{store.Held, first.Start, r.Email})
	wantEqual(t, "the old hold", w.booking(first.ID).State, store.Cancelled)
}

func TestConfirmAfterMidnight(t *testing.T) {
	// R-FLFJ-MP7A
	w, b := beforeMidnight(t)
	got, err := w.engine.Confirm(t.Context(), b.Link)
	w.must(err)
	wantEqual(t, "id and state", []string{got.ID, got.State}, []string{b.ID, store.Scheduled})
}

func parse(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return at.UTC()
}

// together runs n calls started at the same moment and returns their errors.
func together(n int, call func(i int) error) []error {
	errs := make([]error, n)
	begin := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-begin
			errs[i] = call(i)
		})
	}
	close(begin)
	wg.Wait()
	return errs
}

func TestConfirm(t *testing.T) {
	// R-FK7N-8XGL
	confirm := func(w *world, b store.Booking) (store.Booking, error) { return w.engine.Confirm(w.t.Context(), b.Link) }
	t.Run("not held", func(t *testing.T) {
		w := newWorld(t)
		_, err := w.engine.Confirm(t.Context(), "unknown")
		wantErr(t, err, store.ErrNotFound)
		call := w.scheduled(thursday, "a@example.com")
		cancelled := w.scheduled(thursday.Add(time.Hour), "b@example.com")
		_, err = w.store.Cancel(t.Context(), cancelled.ID, false)
		w.must(err)
		taken := w.held(thursday.Add(2*time.Hour), "c@example.com")
		_, err = w.store.MarkTaken(t.Context(), taken.ID)
		w.must(err)
		ended := w.held(thursday.Add(3*time.Hour), "d@example.com")
		w.clock.advance(store.HoldFor)
		for _, c := range []struct {
			b     store.Booking
			state string
		}{{call, store.Scheduled}, {cancelled, store.Cancelled}, {taken, store.Cancelled}, {ended, store.Expired}} {
			got, err := confirm(w, c.b)
			w.must(err)
			wantEqual(t, "booking", got, w.booking(c.b.ID))
			wantEqual(t, "state and taken", []any{got.State, got.Taken}, []any{c.state, c.b.ID == taken.ID})
		}
		wantEqual(t, "contacts", len(w.google.log()), 0)
	})
	t.Run("held", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		got, err := confirm(w, b)
		w.must(err)
		want := w.booking(b.ID)
		wantEqual(t, "booking", got, want)
		wantEqual(t, "state and mark", []any{got.State, got.Event}, []any{store.Scheduled, true})
		listed := w.google.log(opList)[0].query
		wantEqual(t, "from", parse(t, listed["timeMin"][0]), thursday)
		wantEqual(t, "to", parse(t, listed["timeMax"][0]), thursday.Add(time.Hour))
		wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
	})
	t.Run("held, its event there already", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.google.put(b.ID, thursday, thursday.Add(time.Hour))
		w.google.tell(b.ID, event{"hangoutLink": ownLink})
		got, err := confirm(w, b)
		w.must(err)
		wantEqual(t, "booking", got, w.booking(b.ID))
		wantEqual(t, "state and link", []string{got.State, got.MeetURL}, []string{store.Scheduled, ownLink})
	})
	t.Run("blocked", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.open(thursday.Add(time.Hour))
		w.google.put("theirs", thursday, thursday.Add(time.Hour))
		got, err := confirm(w, b)
		w.must(err)
		wantEqual(t, "booking", got, w.booking(b.ID))
		wantEqual(t, "state and taken", []any{got.State, got.Taken}, []any{store.Cancelled, true})
		wantEqual(t, "inserts", len(w.google.log(opInsert)), 0)
		_, err = w.engine.Request(t.Context(), client, ask(thursday.Add(time.Hour), "dana@example.com"))
		w.must(err)
	})
	t.Run("blocked once it has ended", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.google.put("theirs", thursday, thursday.Add(time.Hour))
		w.google.on(opList, func(context.Context, request) verdict {
			w.clock.advance(store.HoldFor)
			return verdict{}
		})
		got, err := confirm(w, b)
		w.must(err)
		wantEqual(t, "booking", got, w.booking(b.ID))
		wantEqual(t, "state and taken", []any{got.State, got.Taken}, []any{store.Expired, false})
		wantEqual(t, "inserts", len(w.google.log(opInsert)), 0)
	})
	t.Run("Google failing", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.google.fail(opList, 500)
		got, err := confirm(w, b)
		wantErr(t, err, calls.ErrUnavailable)
		wantEqual(t, "booking", got, b)
		wantEqual(t, "kept", w.booking(b.ID), b)
		w.google.on(opList, nil)
		for _, status := range []int{500, 403, 400} {
			w.google.fail(opInsert, status)
			got, err = confirm(w, b)
			wantErr(t, err, calls.ErrUnavailable)
			marked := b
			marked.Event = true
			wantEqual(t, "booking", got, marked)
			wantEqual(t, "kept", w.booking(b.ID), marked)
		}
		w.google.on(opInsert, nil)
		got, err = confirm(w, b)
		w.must(err)
		wantEqual(t, "state", got.State, store.Scheduled)
	})
	for name, end := range map[string]func(w *world, b store.Booking) string{
		"cancelled while Google is asked": func(w *world, b store.Booking) string {
			_, err := w.engine.CancelLink(w.t.Context(), b.Link)
			w.must(err)
			return store.Cancelled
		},
		"ended while Google is asked": func(w *world, _ store.Booking) string {
			w.clock.advance(store.HoldFor)
			return store.Expired
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			b := w.held(thursday, "dana@example.com")
			gate := w.google.hold(t, opList)
			var got store.Booking
			var err error
			done := make(chan struct{})
			go func() {
				defer close(done)
				got, err = confirm(w, b)
			}()
			gate.wait(t)
			state := end(w, b)
			gate.release()
			receive(t, done, "Confirm")
			w.must(err)
			wantEqual(t, "state and mark", []any{got.State, got.Event}, []any{state, false})
			wantEqual(t, "inserts", len(w.google.log(opInsert)), 0)
		})
	}
	t.Run("ended while the event is inserted", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.google.on(opInsert, func(context.Context, request) verdict {
			w.clock.advance(store.HoldFor)
			return verdict{}
		})
		got, err := confirm(w, b)
		w.must(err)
		wantEqual(t, "state", got.State, store.Expired)
		wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
		w.start()
		wantEqual(t, "calendar after a pass", w.google.ids(), []string{})
	})
}

// ownLink is a made-up Meet link of a call's own; ownCode and standingCode are
// what tells it and the owner's standing one apart, however they are spelled.
const (
	ownCode      = "own-link-xyz"
	ownLink      = "https://meet.example.com/" + ownCode
	standingCode = "abc-defg-hij"
)

func TestConfirmTakesTheEventsLink(t *testing.T) {
	// R-09M1-X5O6
	video := event{"entryPointType": "video", "uri": ownLink}
	for name, c := range map[string]struct {
		event event
		link  string
	}{
		"a link":                         {event{"hangoutLink": ownLink}, ownLink},
		"an entry point":                 {conference("success", video), ownLink},
		"no conference":                  {event{}, ""},
		"a conference that was not made": {conference("failure"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			w.open(thursday.Add(time.Hour))
			w.google.put(b.ID, thursday, thursday.Add(time.Hour))
			w.google.tell(b.ID, c.event)
			got, err := w.engine.Confirm(t.Context(), b.Link)
			w.must(err)
			wantEqual(t, "state and link", []string{got.State, got.MeetURL}, []string{store.Scheduled, c.link})
			wantEqual(t, "booking", got, w.booking(b.ID))
			w.pass()
			_, err = w.engine.Request(t.Context(), client, ask(thursday.Add(time.Hour), b.Email))
			wantErr(t, err, store.ErrAlready)
			w.pass()
			w.clock.set(thursday.Add(-calls.RemindBefore))
			w.pass()

			wantEqual(t, "emails", w.finished("sent"), []string{store.MailScheduled, store.MailOwnerScheduled, store.MailAlready, store.MailReminder})
			has, not := ownCode, standingCode
			if c.link == "" {
				has, not = not, has
			}
			sent := w.google.messages()
			for _, i := range []int{0, 2, 3} {
				if said := texts(t, sent[i]); !strings.Contains(said, "https://meet.example.com/"+has) || strings.Contains(said, not) {
					t.Errorf("email %d has the wrong link:\n%s", i, said)
				}
			}
		})
	}
}

func TestConfirmWhoseEventIsGone(t *testing.T) {
	// R-BKFJ-HWR7
	for name, gone := range map[string]func(w *world, b store.Booking){
		"404": func(w *world, _ store.Booking) { w.google.fail(opInsert, 409) },
		"410": func(w *world, _ store.Booking) {
			w.google.fail(opInsert, 409)
			w.google.fail(opGet, 410)
		},
		"cancelled": func(w *world, b store.Booking) {
			w.google.put(b.ID, thursday, thursday.Add(time.Hour))
			w.google.tell(b.ID, event{"status": "cancelled", "hangoutLink": ownLink})
		},
		"cancelled while its link was made": func(w *world, b store.Booking) {
			w.google.put(b.ID, thursday, thursday.Add(time.Hour))
			w.google.tell(b.ID, conference("pending"))
			w.google.tell(b.ID, event{"status": "cancelled"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			gone(w, b)
			got, err := w.engine.Confirm(t.Context(), b.Link)
			w.must(err)
			wantEqual(t, "state and link", []string{got.State, got.MeetURL}, []string{store.Scheduled, ""})
			wantEqual(t, "booking", got, w.booking(b.ID))
			w.pass()
			wantEqual(t, "state after a pass", w.booking(b.ID).State, store.Cancelled)
			w.wantRecorded("booking.cancelled", telemetry.Attrs{"booking": b.ID, "start": "2027-01-07T16:00:00Z", "by": "calendar"})
			told := slices.DeleteFunc(w.finished("sent"), func(kind string) bool { return kind != store.MailCancelled })
			wantEqual(t, "the visitor told", told, []string{store.MailCancelled})
			if sent := w.google.messages(); !slices.Contains(sent, w.built(store.MailCancelled, w.booking(b.ID))) {
				t.Errorf("sent %q", sent)
			}
		})
	}
}

func TestConfirmWhoseEventIsNotRead(t *testing.T) {
	// R-0ATY-AXEV
	failing := func(v verdict) func(w *world, id string) {
		return func(w *world, _ string) {
			w.google.on(opGet, func(context.Context, request) verdict { return v })
		}
	}
	pending := func(w *world, id string) { w.google.tell(id, conference("pending")) }
	for name, c := range map[string]struct {
		before func(w *world, id string)
		event  event // what the event tells once Google answers
		link   string
	}{
		"failed, then a link":                 {failing(verdict{status: 500}), event{"hangoutLink": ownLink}, ownLink},
		"denied, then a link":                 {failing(verdict{status: 403}), event{"hangoutLink": ownLink}, ownLink},
		"refused, then a link":                {failing(verdict{status: 400}), event{"hangoutLink": ownLink}, ownLink},
		"no answer, then no conference":       {failing(verdict{lost: true}), event{}, ""},
		"pending, then a link":                {pending, event{"hangoutLink": ownLink}, ownLink},
		"pending, then an entry point":        {pending, conference("success", event{"entryPointType": "video", "uri": ownLink}), ownLink},
		"pending, then one that was not made": {pending, conference("failure"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			b := w.held(thursday, "dana@example.com")
			w.drain()
			w.google.put(b.ID, thursday, thursday.Add(time.Hour))
			c.before(w, b.ID)
			for range 2 {
				_, err := w.engine.Confirm(t.Context(), b.Link)
				wantErr(t, err, calls.ErrUnavailable)
				held := b
				held.Event = true
				wantEqual(t, "the hold", w.booking(b.ID), held)
				wantEqual(t, "emails", w.drain(), []string{})
			}
			w.google.on(opGet, nil)
			w.google.tell(b.ID, c.event)
			got, err := w.engine.Confirm(t.Context(), b.Link)
			w.must(err)
			wantEqual(t, "state and link", []string{got.State, got.MeetURL}, []string{store.Scheduled, c.link})
			wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
		})
	}
}

func TestConfirmOverTheStandIn(t *testing.T) {
	// R-92VL-HQEX
	w := newWorld(t)
	dir := t.TempDir()
	w.cfg.Google = google.New(google.Config{
		HTTP: standin.Client(dir), Key: google.Key{Email: "signer@example.com", ID: "made-up-key", Private: private()},
		Account: account, Telemetry: w.writer, Now: w.clock.Now,
	})
	b := w.held(thursday, "dana@example.com")
	w.must(os.Mkdir(filepath.Join(dir, "events"), 0o700))
	w.must(os.WriteFile(filepath.Join(dir, "events", b.ID+".json"),
		[]byte(`{"start":{"dateTime":"2027-01-07T16:00:00Z"},"end":{"dateTime":"2027-01-07T17:00:00Z"},"hangoutLink":"https://meet.example.com/abc-defg-hij"}`), 0o600))
	got, err := w.newEngine().Confirm(t.Context(), b.Link)
	w.must(err)
	wantEqual(t, "state and link", []string{got.State, got.MeetURL}, []string{store.Scheduled, "https://meet.example.com/abc-defg-hij"})
}

func TestCorrection(t *testing.T) {
	// R-7K9S-EC6Z
	later := thursday.Add(time.Hour)
	for name, start := range map[string]time.Time{"at its hour": thursday, "to another hour": later} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.open(thursday, later)
			wrong, err := w.engine.Request(t.Context(), client, ask(thursday, "dana@exmple.com"))
			w.must(err)
			r := ask(start, "dana@example.com")
			r.Fix = wrong.Fix
			right, err := w.engine.Request(t.Context(), client, r)
			w.must(err)
			wantEqual(t, "the first hold", w.booking(wrong.ID).State, store.Cancelled)
			w.wantRecorded("booking.cancelled", telemetry.Attrs{"booking": wrong.ID, "start": "2027-01-07T16:00:00Z", "by": "correction"})
			for _, secret := range []string{right.Link, right.Fix} {
				if secret == wrong.Link || secret == wrong.Fix {
					t.Error("the new hold has a secret of the old one")
				}
			}

			got, err := w.engine.Confirm(t.Context(), wrong.Link)
			w.must(err)
			wantEqual(t, "confirmed by the first link", got.State, store.Cancelled)
			wantEqual(t, "the new hold", w.booking(right.ID).State, store.Held)
			wantEqual(t, "calendar", w.google.ids(), []string{})
			got, err = w.engine.Confirm(t.Context(), right.Link)
			w.must(err)
			wantEqual(t, "confirmed by the second", []string{got.ID, got.State}, []string{right.ID, store.Scheduled})
			wantEqual(t, "calendar", w.google.ids(), []string{right.ID})
		})
	}
}

func TestALinkCorrectsNothing(t *testing.T) {
	// R-7K9S-EC6Z
	later := thursday.Add(time.Hour)
	for name, c := range map[string]struct {
		start time.Time
		email string
		want  error
	}{
		"another address and hour":     {later, "eve@example.com", nil},
		"another address, its hour":    {thursday, "eve@example.com", store.ErrTaken},
		"its address, another hour":    {later, "dana@example.com", store.ErrHeld},
		"its address and hour as well": {thursday, "dana@example.com", store.ErrHeld},
	} {
		t.Run(name, func(t *testing.T) {
			// Two worlds alike, so that what both return is the same whole.
			request := func(fix func(store.Booking) string) (store.Booking, []string) {
				w := newWorld(t)
				first := w.held(thursday, "dana@example.com")
				w.open(later)
				w.drain()
				r := ask(c.start, c.email)
				r.Fix = fix(first)
				got, err := w.engine.Request(t.Context(), client, r)
				if !errors.Is(err, c.want) {
					t.Fatalf("error %v, want %v", err, c.want)
				}
				w.start() // whose errands send what is queued
				wantEqual(t, "the first hold", w.booking(first.ID), first)
				if c.want == nil {
					wantEqual(t, "the new hold", w.booking(got.ID).State, store.Held)
				}
				w.wantRecorded("booking.cancelled")
				return got, w.finished("sent")
			}
			got, sent := request(func(b store.Booking) string { return b.Link })
			want, wantSent := request(func(store.Booking) string { return "" })
			wantEqual(t, "returned", got, want)
			wantEqual(t, "emails", sent, wantSent)
		})
	}
}

func TestSecrets(t *testing.T) {
	// R-XJFP-PIY4
	w := newWorld(t)
	hour := func(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }
	ended := w.held(thursday, "a@example.com")
	w.clock.advance(store.HoldFor)
	cancelled := w.held(hour(1), "b@example.com")
	_, err := w.store.Cancel(t.Context(), cancelled.ID, false)
	w.must(err)
	hold, call := w.held(hour(2), "c@example.com"), w.scheduled(hour(3), "d@example.com")
	w.drain()
	for _, b := range []store.Booking{hold, call, w.booking(ended.ID), w.booking(cancelled.ID)} {
		got, err := w.engine.Find(t.Context(), b.Link)
		w.must(err)
		wantEqual(t, "by its link", got, b)
		got, err = w.engine.FindFix(t.Context(), b.Fix)
		w.must(err)
		wantEqual(t, "to be corrected", got, b)
		_, err = w.engine.FindFix(t.Context(), b.Link)
		wantErr(t, err, store.ErrNotFound)
		_, err = w.engine.Find(t.Context(), b.Fix)
		wantErr(t, err, store.ErrNotFound)
		_, err = w.engine.Confirm(t.Context(), b.Fix)
		wantErr(t, err, store.ErrNotFound)
		_, err = w.engine.CancelLink(t.Context(), b.Fix)
		wantErr(t, err, store.ErrNotFound)
		wantEqual(t, "afterwards", w.booking(b.ID), b)
	}
	for _, unknown := range []string{"", "unknown", hold.ID} {
		_, err := w.engine.Find(t.Context(), unknown)
		wantErr(t, err, store.ErrNotFound)
		_, err = w.engine.FindFix(t.Context(), unknown)
		wantErr(t, err, store.ErrNotFound)
	}
	wantEqual(t, "emails", w.drain(), []string{})
	wantEqual(t, "contacts", len(w.google.log()), 0)
}

func TestCancelledContexts(t *testing.T) {
	// R-BJTH-LTXT
	t.Run("cancelled before", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		b, err := w.engine.Request(over(), client, ask(thursday, "dana@example.com"))
		w.must(err)
		b, err = w.engine.Confirm(over(), b.Link)
		w.must(err)
		wantEqual(t, "state", b.State, store.Scheduled)
		b, err = w.engine.CancelLink(over(), b.Link)
		w.must(err)
		wantEqual(t, "state", b.State, store.Cancelled)
		call := w.scheduled(thursday.Add(time.Hour), "eve@example.com")
		b, err = w.engine.CancelCall(over(), call.ID)
		w.must(err)
		wantEqual(t, "state", b.State, store.Cancelled)
	})
	t.Run("cancelled while Google is asked", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		w.start()
		during := func(op string, call func(ctx context.Context) error) {
			t.Helper()
			ctx, leave := context.WithCancel(context.Background())
			defer leave()
			w.google.on(op, func(context.Context, request) verdict {
				leave()
				return verdict{}
			})
			w.must(call(ctx))
			wantErr(t, ctx.Err(), context.Canceled)
			w.google.on(op, nil)
			w.wantGoogle("after "+op, calls.GoogleWorking)
		}
		var b store.Booking
		during(opList, func(ctx context.Context) (err error) {
			b, err = w.engine.Request(ctx, client, ask(thursday, "dana@example.com"))
			return err
		})
		during(opInsert, func(ctx context.Context) (err error) {
			b, err = w.engine.Confirm(ctx, b.Link)
			return err
		})
		wantEqual(t, "state", b.State, store.Scheduled)
		wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
	})
	t.Run("a pass abandoned by Stop", func(t *testing.T) {
		w := newWorld(t)
		gate := w.google.hold(t, opToken)
		w.engine.Start(context.Background())
		gate.wait(t)
		w.engine.Stop(over())
		w.wantGoogle("after Stop", calls.GoogleUnknown)
		w.wantRecorded("account.changed")
	})
	t.Run("abandoned by Stop", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.start()
		w.google.hold(t, opInsert)
		result := make(chan error, 1)
		go func() {
			_, err := w.engine.Confirm(t.Context(), b.Link)
			result <- err
		}()
		w.google.await(t, opInsert, 1)
		w.engine.Stop(over())
		wantErr(t, receive(t, result, "Confirm"), calls.ErrUnavailable)
		w.wantGoogle("after Stop", calls.GoogleWorking)
		w.wantRecorded("account.changed")
	})
}

func TestConfirmTwice(t *testing.T) {
	// R-D5VE-6TF8
	settled := func(w *world, b store.Booking) {
		t := w.t
		t.Helper()
		w.start()
		wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
		wantEqual(t, "state", w.booking(b.ID).State, store.Scheduled)
		// The hold's own email is no longer wanted.
		wantEqual(t, "emails", w.finished("sent"), []string{store.MailScheduled, store.MailOwnerScheduled})
		wantEqual(t, "recipients", w.google.recipients(t), []string{b.Email, w.settings.OwnerEmail})
	}
	t.Run("at once", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		for _, err := range together(8, func(int) error {
			got, err := w.engine.Confirm(t.Context(), b.Link)
			if err == nil && got.State != store.Scheduled {
				err = errors.New(got.State)
			}
			return err
		}) {
			w.must(err)
		}
		settled(w, b)
	})
	t.Run("one after the other", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		for range 2 {
			_, err := w.engine.Confirm(t.Context(), b.Link)
			w.must(err)
		}
		settled(w, b)
	})
	lose := func(w *world) {
		var once sync.Once
		w.google.on(opInsert, func(context.Context, request) verdict {
			var v verdict
			once.Do(func() { v.lost = true })
			return v
		})
	}
	t.Run("after a lost answer", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		lose(w)
		got, err := w.engine.Confirm(t.Context(), b.Link)
		wantErr(t, err, calls.ErrUnavailable)
		wantEqual(t, "state", got.State, store.Held)
		wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
		_, err = w.engine.Confirm(t.Context(), b.Link)
		w.must(err)
		wantEqual(t, "inserts", len(w.google.log(opInsert)), 2)
		settled(w, b)
	})
	t.Run("at once with a lost answer", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		lose(w)
		lost := 0
		for _, err := range together(2, func(int) error { _, err := w.engine.Confirm(t.Context(), b.Link); return err }) {
			if err != nil {
				wantErr(t, err, calls.ErrUnavailable)
				lost++
			}
		}
		wantEqual(t, "answers lost", lost, 1)
		settled(w, b)
	})
}

func TestEvent(t *testing.T) {
	// R-D73A-KL5X
	w := newWorld(t)
	b := w.held(thursday, "dana@example.com")
	_, err := w.engine.Confirm(t.Context(), b.Link)
	w.must(err)
	title, description := mails.Event(w.settings, b)
	var inserted struct {
		ID, Summary, Description, Location string
		Start, End                         struct{ DateTime time.Time }
	}
	w.must(json.Unmarshal(w.google.log(opInsert)[0].body, &inserted))
	wantEqual(t, "words", []string{inserted.ID, inserted.Summary, inserted.Description, inserted.Location},
		[]string{b.ID, title, description, w.settings.MeetURL})
	if !inserted.Start.DateTime.Equal(thursday) || !inserted.End.DateTime.Equal(thursday.Add(time.Hour)) {
		t.Errorf("event from %v to %v", inserted.Start.DateTime, inserted.End.DateTime)
	}
}

func TestCancel(t *testing.T) {
	// R-J96L-LKSY
	w := newWorld(t)
	theirs := w.scheduled(thursday, "a@example.com")
	his := w.scheduled(thursday.Add(time.Hour), "b@example.com")
	hold := w.held(thursday.Add(2*time.Hour), "c@example.com")
	w.drain()
	// Google answers nothing until the test lets it, yet each call returns.
	removals, emails := w.google.hold(t, opDelete), w.google.hold(t, opSend)
	got, err := w.engine.CancelLink(t.Context(), theirs.Link)
	w.must(err)
	wantEqual(t, "by link", got, w.booking(theirs.ID))
	wantEqual(t, "state", got.State, store.Cancelled)
	got, err = w.engine.CancelCall(t.Context(), hold.ID)
	wantErr(t, err, store.ErrNotCancellable)
	wantEqual(t, "a hold, by the owner", got, hold)
	got, err = w.engine.CancelCall(t.Context(), his.ID)
	w.must(err)
	wantEqual(t, "by id", got, w.booking(his.ID))
	wantEqual(t, "state", got.State, store.Cancelled)
	got, err = w.engine.CancelLink(t.Context(), hold.Link)
	w.must(err)
	wantEqual(t, "a hold, by its visitor", got.State, store.Cancelled)
	got, err = w.engine.CancelLink(t.Context(), hold.Link)
	wantErr(t, err, store.ErrNotCancellable)
	wantEqual(t, "a second time", got, w.booking(hold.ID))

	removals.release()
	emails.release()
	w.start()
	sent := w.google.recipients(t)
	slices.Sort(sent)
	// The owner hears of both calls, the visitor only of the one he cancelled.
	wantEqual(t, "emails", sent, []string{"b@example.com", w.settings.OwnerEmail, w.settings.OwnerEmail})

	t.Run("with Google out of reach", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		w.google.fail(opToken, 500)
		_, err := w.engine.CancelLink(t.Context(), b.Link)
		w.must(err)
		w.start()
		wantEqual(t, "state", w.booking(b.ID).State, store.Cancelled)
	})
	t.Run("no contact while it cancels", func(t *testing.T) {
		// A Confirm holds the calendar; cancelling does not wait for it.
		w := newWorld(t)
		b, other := w.held(thursday, "a@example.com"), w.scheduled(thursday.Add(time.Hour), "b@example.com")
		gate := w.google.hold(t, opList)
		done := make(chan error, 1)
		go func() { _, err := w.engine.Confirm(t.Context(), b.Link); done <- err }()
		gate.wait(t)
		_, err := w.engine.CancelLink(t.Context(), other.Link)
		w.must(err)
		wantEqual(t, "state", w.booking(other.ID).State, store.Cancelled)
		gate.release()
		w.must(receive(t, done, "Confirm"))
	})
}

func TestBookingEvents(t *testing.T) {
	// R-EBBZ-70MU
	w := newWorld(t)
	hour := func(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }
	for n := range 8 {
		w.open(hour(n))
	}
	w.start()
	ctx := identity.NewContext(t.Context(), identity.Caller{UserID: "visitor-user", Email: "v@example.com", RequestID: "request-one"})
	book := func(n int, email, fix string) store.Booking {
		t.Helper()
		r := ask(hour(n), email)
		r.Fix = fix
		b, err := w.engine.Request(ctx, email+hour(n).String(), r)
		w.must(err)
		return b
	}
	confirm := func(b store.Booking) {
		t.Helper()
		_, err := w.engine.Confirm(ctx, b.Link)
		w.must(err)
	}
	attrs := func(b store.Booking, start string) telemetry.Attrs {
		return telemetry.Attrs{"booking": b.ID, "start": start}
	}
	by := func(b store.Booking, start, who string) telemetry.Attrs {
		a := attrs(b, start)
		a["by"] = who
		return a
	}
	const at0, at1, at2, at3, at4 = "2027-01-07T16:00:00Z", "2027-01-07T17:00:00Z", "2027-01-07T18:00:00Z", "2027-01-07T19:00:00Z", "2027-01-07T20:00:00Z"

	wrong := book(0, "a@exmple.com", "")
	first := book(1, "a@example.com", wrong.Fix) // a correction
	_, err := w.engine.Request(ctx, client, ask(hour(5), "a@example.com"))
	wantErr(t, err, store.ErrHeld)
	_, err = w.engine.Request(ctx, client, ask(hour(1), "b@example.com"))
	wantErr(t, err, store.ErrTaken)
	confirm(first)
	confirm(first)
	_, err = w.engine.Request(ctx, client, ask(hour(5), "a@example.com"))
	wantErr(t, err, store.ErrAlready)
	_, err = w.engine.CancelLink(ctx, first.Link)
	w.must(err)
	_, err = w.engine.CancelLink(ctx, first.Link)
	wantErr(t, err, store.ErrNotCancellable)

	second := book(2, "b@example.com", first.Fix) // names no hold that stands
	confirm(second)
	_, err = w.engine.CancelCall(ctx, second.ID)
	w.must(err)
	_, err = w.engine.CancelCall(ctx, second.ID)
	wantErr(t, err, store.ErrNotCancellable)

	third := book(3, "c@example.com", "")
	w.google.put("theirs", hour(3), hour(4))
	confirm(third)
	confirm(third)

	fourth := book(4, "d@example.com", "")
	confirm(fourth)
	w.google.remove(fourth.ID)
	w.pass()
	w.pass()

	w.wantRecorded("booking.held", attrs(wrong, at0), attrs(first, at1), attrs(second, at2), attrs(third, at3), attrs(fourth, at4))
	w.wantRecorded("booking.scheduled", attrs(first, at1), attrs(second, at2), attrs(fourth, at4))
	w.wantRecorded("booking.cancelled", by(wrong, at0, "correction"), by(first, at1, "visitor"), by(second, at2, "owner"),
		by(third, at3, "conflict"), by(fourth, at4, "calendar"))
	for _, e := range w.recorded("booking.held", "booking.scheduled", "booking.cancelled") {
		user := "visitor-user"
		if e.Attrs["by"] == "calendar" {
			user = "" // what the pass does, it does for nobody
		}
		wantEqual(t, e.Name+" user", e.User, user)
	}

	t.Run("at once", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.open(hour(1), hour(2))
		together(4, func(int) error { _, err := w.engine.Confirm(t.Context(), b.Link); return err })
		w.wantRecorded("booking.scheduled", attrs(b, at0))
		together(4, func(i int) error {
			if i%2 == 0 {
				_, err := w.engine.CancelCall(t.Context(), b.ID)
				return err
			}
			_, err := w.engine.CancelLink(t.Context(), b.Link)
			return err
		})
		wantEqual(t, "cancellations", len(w.recorded("booking.cancelled")), 1)

		// A correction and a cancellation of one hold leave one event of its end.
		hold := w.held(hour(1), "eve@example.com")
		together(2, func(i int) error {
			if i == 0 {
				_, err := w.engine.CancelLink(t.Context(), hold.Link)
				return err
			}
			r := ask(hour(2), "eve2@example.com")
			r.Fix = hold.Fix
			_, err := w.engine.Request(t.Context(), client, r)
			return err
		})
		ends := 0
		for _, e := range w.recorded("booking.cancelled") {
			if e.Attrs["booking"] == hold.ID {
				ends++
			}
		}
		wantEqual(t, "ends of the corrected hold", ends, 1)
	})
	for name, first := range map[string]struct {
		call   func(w *world, link string) error
		inside string
		want   []telemetry.Attrs // of booking.cancelled, but for the booking
	}{
		"a correction of a hold being scheduled": {
			func(w *world, link string) error { _, err := w.engine.Confirm(w.t.Context(), link); return err },
			"store.(*Store).Schedule", nil,
		},
		"a correction of a hold being cancelled": {
			func(w *world, link string) error { _, err := w.engine.CancelLink(w.t.Context(), link); return err },
			"store.(*Store).Cancel", []telemetry.Attrs{{"start": at0, "by": "visitor"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			b := w.held(thursday, "dana@example.com")
			w.open(hour(1))
			insert := w.google.hold(t, opInsert)
			ended, corrected := make(chan error, 1), make(chan error, 1)
			change := func() { ended <- first.call(w, b.Link) }
			scheduling := first.want == nil
			if scheduling {
				go change()
				insert.wait(t)
			}
			list := w.google.hold(t, opList)
			go func() {
				r := ask(hour(1), "dana2@example.com")
				r.Fix = b.Fix
				_, err := w.engine.Request(t.Context(), client, r)
				corrected <- err
			}()
			list.wait(t)
			// The change waits for the database first, and the correction
			// after it, for the database or for its turn.
			writer := w.holdWriter()
			if scheduling {
				insert.release()
			} else {
				go change()
			}
			awaitStack(t, []string{first.inside})
			list.release()
			awaitStack(t, []string{"store.(*Store).Hold"}, []string{"sync.(*Mutex).Lock", "calls.(*Engine).hold"})
			writer.release()
			w.must(receive(t, ended, "the change"))
			w.must(receive(t, corrected, "the correction"))
			for _, a := range first.want {
				a["booking"] = b.ID
			}
			w.wantRecorded("booking.cancelled", first.want...)
		})
	}
	t.Run("a hold that ends while its event is inserted", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.google.on(opInsert, func(context.Context, request) verdict {
			w.clock.advance(store.HoldFor)
			return verdict{}
		})
		_, err := w.engine.Confirm(t.Context(), b.Link)
		w.must(err)
		w.wantRecorded("booking.scheduled")
	})
	t.Run("cancelled while its conflict is read", func(t *testing.T) {
		// R-FK7N-8XGL
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.google.put("theirs", thursday, hour(1))
		gate := w.google.hold(t, opList)
		var got store.Booking
		done := make(chan error, 1)
		go func() {
			var err error
			got, err = w.engine.Confirm(t.Context(), b.Link)
			done <- err
		}()
		gate.wait(t)
		_, err := w.engine.CancelLink(t.Context(), b.Link)
		w.must(err)
		gate.release()
		w.must(receive(t, done, "Confirm"))
		wantEqual(t, "booking", got, w.booking(b.ID))
		wantEqual(t, "state and taken", []any{got.State, got.Taken}, []any{store.Cancelled, false})
		w.wantRecorded("booking.cancelled", by(b, at0, "visitor"))
	})
	t.Run("a conflict that several presses at once meet", func(t *testing.T) {
		// R-FK7N-8XGL
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.google.put("theirs", thursday, hour(1))
		for _, err := range together(8, func(int) error {
			got, err := w.engine.Confirm(t.Context(), b.Link)
			if err == nil && (got.State != store.Cancelled || !got.Taken) {
				err = errors.New(got.State + ", not taken")
			}
			return err
		}) {
			w.must(err)
		}
		w.wantRecorded("booking.cancelled", by(b, at0, "conflict"))
	})
	t.Run("a hold that ends before its conflict is found", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.google.put("theirs", thursday, hour(1))
		w.google.on(opList, func(context.Context, request) verdict {
			w.clock.advance(store.HoldFor)
			return verdict{}
		})
		_, err := w.engine.Confirm(t.Context(), b.Link)
		w.must(err)
		w.wantRecorded("booking.cancelled")
	})
	t.Run("a correction of an ended hold", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.open(hour(1))
		w.clock.advance(store.HoldFor)
		r := ask(hour(1), "dana@example.com")
		r.Fix = b.Fix
		_, err := w.engine.Request(t.Context(), client, r)
		w.must(err)
		w.wantRecorded("booking.cancelled")
	})
	t.Run("a correction of a hold that ends just before it, for a near hour", func(t *testing.T) {
		w := newWorldWith(t, 0)
		b := w.held(thursday, "dana@example.com")
		near := monday.Add(store.HoldFor + time.Hour)
		w.open(near)
		w.clock.advance(store.HoldFor - time.Second)
		list := w.google.hold(t, opList)
		corrected := make(chan error, 1)
		go func() {
			r := ask(near, "dana@example.com")
			r.Fix = b.Fix
			_, err := w.engine.Request(t.Context(), client, r)
			corrected <- err
		}()
		list.wait(t)
		// The hold still stands when the engine looks, and has ended when the
		// store takes the new one.
		writer := w.holdWriter()
		list.release()
		awaitStack(t, []string{"store.(*Store).Hold"})
		w.clock.advance(time.Second)
		writer.release()
		w.must(receive(t, corrected, "the correction"))
		wantEqual(t, "holds", len(w.recorded("booking.held")), 1)
		w.wantRecorded("booking.cancelled")
	})
	// The new hour starts before a whole hold would end, so the hold that
	// takes it is shorter.
	for name, c := range map[string]struct {
		after time.Duration
		want  []telemetry.Attrs // of booking.cancelled, but for the booking
	}{
		"a correction of an ended hold for a near hour":    {store.HoldFor, nil},
		"a correction of a standing hold for a near hour":  {store.HoldFor - time.Second, []telemetry.Attrs{{"start": at0, "by": "correction"}}},
		"a correction of a fresh hold for the nearest one": {0, []telemetry.Attrs{{"start": at0, "by": "correction"}}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorldWith(t, 0)
			b := w.held(thursday, "dana@example.com")
			w.clock.advance(c.after)
			near := w.clock.Now().Truncate(time.Hour).Add(time.Hour)
			w.open(near)
			r := ask(near, "dana@example.com")
			r.Fix = b.Fix
			held, err := w.engine.Request(t.Context(), client, r)
			w.must(err)
			w.wantRecorded("booking.held", attrs(held, near.Format(time.RFC3339)))
			for _, a := range c.want {
				a["booking"] = b.ID
			}
			w.wantRecorded("booking.cancelled", c.want...)
		})
	}
}
