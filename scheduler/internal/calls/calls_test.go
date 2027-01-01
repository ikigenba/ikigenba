package calls_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

func TestConstantsAndErrors(t *testing.T) {
	// R-X6CJ-WRK4
	t.Parallel()
	const (
		confirm                                 time.Duration = calls.ConfirmWithin
		step, most, atOnce                      int           = calls.LengthStep, calls.MaxLength, calls.SendAtOnce
		empty, open, soon, held, scheduled      string        = calls.Empty, calls.Open, calls.Soon, calls.Held, calls.Scheduled
		unknown, working, refusing, unavailable string        = calls.GoogleUnknown, calls.GoogleWorking, calls.GoogleRefusing, calls.GoogleUnavailable
	)
	wantEqual(t, "ConfirmWithin", confirm, 45*time.Second)
	wantEqual(t, "numbers", []int{step, most, atOnce}, []int{30, 1440, 4})
	wantEqual(t, "states", []string{empty, open, soon, held, scheduled}, []string{"empty", "open", "soon", "held", "scheduled"})
	wantEqual(t, "states of Google", []string{unknown, working, refusing, unavailable}, []string{"unknown", "working", "refusing", "unavailable"})

	all := []error{calls.ErrUnavailable, calls.ErrBusy, calls.ErrPast, calls.ErrBegun, calls.ErrGone, calls.ErrUnread, calls.ErrRefused, calls.ErrUnsure}
	for i, a := range all {
		if a == nil {
			t.Fatalf("error %d is nil", i)
		}
		for j, b := range all {
			if errors.Is(a, b) != (i == j) {
				t.Errorf("error %d is error %d: %v", i, j, i != j)
			}
		}
	}
}

// field is a field of a struct, embedded or not.
type field struct {
	name     string
	typ      reflect.Type
	embedded bool
}

func named[T any](name string) field { return field{name: name, typ: reflect.TypeFor[T]()} }

func TestTypes(t *testing.T) {
	// R-3CH1-VAZJ
	t.Parallel()
	for _, c := range []struct {
		typ  reflect.Type
		want []field
	}{
		{reflect.TypeFor[calls.Config](), []field{
			named[*store.Store]("Store"), named[*google.Client]("Google"), named[*campaigns.Client]("Campaigns"),
			named[settings.Settings]("Settings"), named[*telemetry.Writer]("Telemetry"), named[*events.Emitter]("Events"),
			named[func() time.Time]("Now"), named[func(time.Duration) <-chan time.Time]("After"),
		}},
		{reflect.TypeFor[calls.Hour](), []field{
			named[time.Time]("Start"), named[string]("State"), named[bool]("Opened"), named[bool]("Busy"), named[*store.Booking]("Booking"),
		}},
		{reflect.TypeFor[calls.Contact](), []field{named[string]("State"), named[*google.DeniedError]("Denied")}},
		{reflect.TypeFor[calls.Google](), []field{named[calls.Contact]("Calendar"), named[calls.Contact]("Gmail")}},
	} {
		var got []field
		for i := range c.typ.NumField() {
			f := c.typ.Field(i)
			got = append(got, field{f.Name, f.Type, f.Anonymous})
		}
		wantEqual(t, "fields of "+c.typ.String(), got, c.want)
	}
	bubble(t, func(t *testing.T) {
		build := func(f func(calls.Config) *calls.Engine) *calls.Engine { return f(newWorld(t).cfg) }
		if build(calls.New) == nil {
			t.Error("New returned nil")
		}
	})
}

func TestMethods(t *testing.T) {
	// R-BAUR-MR47
	t.Parallel()
	var e any = (*calls.Engine)(nil)
	if _, ok := e.(interface {
		Start(ctx context.Context)
		Stop(ctx context.Context)
		Hours(ctx context.Context, from time.Time) ([]calls.Hour, error)
		Look(ctx context.Context, from time.Time) ([]calls.Hour, calls.Google, error)
		OpenTimes(ctx context.Context, starts []time.Time) (opened int, refused []time.Time, err error)
		CloseTimes(ctx context.Context, starts []time.Time) (int, error)
		Request(ctx context.Context, address string, r store.Request) (store.Booking, error)
		Find(ctx context.Context, link string) (store.Booking, error)
		FindFix(ctx context.Context, secret string) (store.Booking, error)
		FindID(ctx context.Context, id string) (store.Booking, error)
		Confirm(ctx context.Context, link string) (store.Booking, error)
		Move(ctx context.Context, id string, start time.Time) (store.Booking, error)
		SetLength(ctx context.Context, id string, minutes int) (store.Booking, error)
		CancelLink(ctx context.Context, link string) (store.Booking, error)
		CancelCall(ctx context.Context, id string) (store.Booking, error)
		Trackings(ctx context.Context, codes []string) (map[string]campaigns.Tracking, error)
	}); !ok {
		t.Error("the engine lacks a method")
	}
}

// shownHour is an hour with its booking in place of a pointer to it.
type shownHour struct {
	start, state string
	opened, busy bool
	booking      store.Booking
}

func shown(hours []calls.Hour) []shownHour {
	out := []shownHour{}
	for _, h := range hours {
		one := shownHour{start: h.Start.In(chicago()).String(), state: h.State, opened: h.Opened, busy: h.Busy}
		if h.Booking != nil {
			one.booking = *h.Booking
		}
		out = append(out, one)
	}
	return out
}

// lasting gives a call another length, in the records alone.
func (w *world) lasting(b store.Booking, minutes int) store.Booking {
	w.t.Helper()
	b, err := w.store.Change(w.t.Context(), b.ID, b.Start, minutes)
	w.must(err)
	return b
}

func TestHours(t *testing.T) {
	// R-BC2O-0IUW
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		// Hours are counted from the midnight that begins the Thursday.
		hour := func(n int) time.Time { return time.Date(2027, 1, 7, n, 0, 0, 0, chicago()) }
		w.open(hour(-2), hour(0))
		begun := w.lasting(w.scheduled(hour(-1), "a@example.com"), 120)
		nearCall := w.scheduled(hour(30), "b@example.com")
		w.held(hour(49), "c@example.com") // ends unconfirmed, as does the next
		w.held(hour(52), "d@example.com")
		closed := func(start time.Time) {
			_, err := w.store.Close(t.Context(), []time.Time{start})
			w.must(err)
		}
		closed(hour(52))

		w.clock.set(hour(-1).Add(-time.Minute)) // Friday can still be held
		nearHold := w.held(hour(29), "e@example.com")

		w.clock.set(hour(0).Add(30 * time.Minute))
		w.open(hour(1), hour(47), hour(48), hour(54))
		hold := w.held(hour(50), "f@example.com")
		closed(hour(50))
		given := w.scheduled(hour(51), "g@example.com")
		w.did(w.store.Cancel(t.Context(), given.ID, true))
		long := w.lasting(w.scheduled(hour(53), "h@example.com"), 90)
		closed(hour(53))
		w.google.put("theirs", hour(47), hour(55))

		want := []shownHour{
			{hour(-1).String(), calls.Scheduled, true, false, begun},
			{hour(0).String(), calls.Scheduled, true, false, begun},
			{hour(1).String(), calls.Soon, true, false, store.Booking{}},
			{hour(29).String(), calls.Held, true, false, w.booking(nearHold.ID)},
			{hour(30).String(), calls.Scheduled, true, false, nearCall},
			{hour(47).String(), calls.Soon, true, false, store.Booking{}},
			{hour(48).String(), calls.Open, true, false, store.Booking{}},
			{hour(49).String(), calls.Open, true, false, store.Booking{}},
			{hour(50).String(), calls.Held, false, false, hold},
			{hour(51).String(), calls.Open, true, false, store.Booking{}},
			{hour(53).String(), calls.Scheduled, false, false, long},
			{hour(54).String(), calls.Scheduled, true, false, long},
		}
		for from, rest := range map[time.Time][]shownHour{hour(-3): want, hour(0): want[1:], hour(54): want[11:], hour(55): {}} {
			hours, err := w.engine.Hours(t.Context(), from)
			w.must(err)
			wantEqual(t, "hours from "+from.String(), shown(hours), rest)
		}

		wantEqual(t, "an open hour before it begins", w.state(hour(1)), calls.Soon)
		w.clock.set(hour(1))
		wantEqual(t, "an open hour as it begins", w.state(hour(1)), "")
	})
}

func TestClosingAnHour(t *testing.T) {
	// R-Z8GB-ACBD
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		hold, call := w.held(thursday, "dana@example.com"), w.scheduled(hourAfter(1), "eve@example.com")
		_, err := w.engine.CloseTimes(t.Context(), []time.Time{hold.Start, call.Start})
		w.must(err)
		wantEqual(t, "the hold", w.booking(hold.ID), hold)
		wantEqual(t, "the call", w.booking(call.ID), call)
		wantEqual(t, "their hours", []string{w.state(hold.Start), w.state(call.Start)}, []string{calls.Held, calls.Scheduled})
		w.confirm(hold)
	})
}

func TestOpenTimes(t *testing.T) {
	// R-X8SC-OB1I
	t.Parallel()
	// opened returns which of the hours from thursday on are opened.
	opened := func(w *world) []time.Time {
		hours, err := w.store.Hours(w.t.Context(), thursday)
		w.must(err)
		out := []time.Time{}
		for _, h := range hours {
			if h.Opened {
				out = append(out, h.Start.UTC())
			}
		}
		return out
	}
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		call, hold := w.lasting(w.scheduled(hourAfter(1), "dana@example.com"), 90), w.held(hourAfter(3), "eve@example.com")
		_, err := w.store.Close(t.Context(), []time.Time{call.Start, hold.Start})
		w.must(err)
		w.open(hourAfter(4), hourAfter(5))
		w.google.put("over an open hour", hourAfter(5), hourAfter(6))
		_, _, err = w.engine.Look(t.Context(), monday)
		w.must(err)
		// What comes after that look counts.
		w.google.put("within an hour", hourAfter(7).Add(10*time.Minute), hourAfter(7).Add(20*time.Minute))
		w.google.put("between two days", hourAfter(20), hourAfter(21))

		n, refused, err := w.engine.OpenTimes(t.Context(), []time.Time{
			hourAfter(24), hourAfter(7), hourAfter(5), hourAfter(8), hourAfter(3), hourAfter(4), hourAfter(2), hourAfter(1), hourAfter(6), thursday,
		})
		w.must(err)
		wantEqual(t, "how many were opened", n, 4)
		wantEqual(t, "refused", refused, []time.Time{hourAfter(1), hourAfter(2), hourAfter(3), hourAfter(7)})
		wantEqual(t, "opened hours", opened(w), []time.Time{thursday, hourAfter(4), hourAfter(5), hourAfter(6), hourAfter(8), hourAfter(24)})
	})
	eachIn(t, map[string]struct {
		op string
		verdict
	}{
		"refuses the scheduler": {opList, verdict{status: 403, reason: "forbidden"}},
		"refuses the request":   {opList, verdict{status: 400}},
		"refuses a token":       {opToken, verdict{status: 400, reason: "invalid_grant"}},
		"fails":                 {opList, verdict{status: 503}},
		"does not answer":       {opList, verdict{lost: true}},
	}, func(t *testing.T, c struct {
		op string
		verdict
	}) {
		w := newWorld(t)
		w.open(thursday)
		w.google.on(c.op, func(context.Context, request) verdict { return c.verdict })
		n, refused, err := w.engine.OpenTimes(t.Context(), []time.Time{thursday, hourAfter(1), hourAfter(2)})
		wantErr(t, err, calls.ErrUnread)
		wantEqual(t, "how many were opened and refused", []int{n, len(refused)}, []int{0, 0})
		wantEqual(t, "opened hours", opened(w), []time.Time{thursday})
	})
}

func TestLook(t *testing.T) {
	// R-BDAK-EALL
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		on := func(day, hour, minute int) time.Time { return time.Date(2027, 1, day, hour, minute, 0, 0, chicago()) }
		w.open(on(7, 10, 0), on(7, 11, 0), on(7, 12, 0))
		w.clock.set(on(1, 9, 0)) // when today's hour could still be held
		w.scheduled(on(4, 10, 0), "a@example.com")
		w.clock.set(monday)
		long := w.lasting(w.scheduled(on(7, 14, 0), "b@example.com"), 120)
		w.google.put(long.ID, long.Start, long.End())
		astray := w.scheduled(on(8, 10, 0), "c@example.com")
		w.held(on(7, 9, 0), "d@example.com")
		w.scheduled(on(25, 23, 0), "e@example.com")
		w.scheduled(on(26, 0, 0), "f@example.com")

		w.google.put("gone by", on(4, 10, 0), on(4, 10, 20))
		w.google.put("today", on(4, 13, 0), on(4, 15, 0))
		w.google.put("within an open hour", on(7, 10, 30), on(7, 10, 45))
		w.google.put(astray.ID, on(7, 12, 0), on(7, 13, 0)) // the owner moved it
		w.google.put("over a hold", on(7, 8, 0), on(7, 9, 30))
		w.google.put("over half a call", on(7, 15, 30), on(7, 17, 0))
		w.google.put("the weekend", on(9, 0, 0), on(11, 0, 0))
		w.google.put("a day", on(12, 0, 0), on(13, 0, 0))
		w.google.tell("a day", event{"start": event{"date": "2027-01-12"}, "end": event{"date": "2027-01-13"}})
		w.google.put("the last hours", on(25, 16, 0), on(26, 0, 0))
		w.google.put("the first too far ahead", on(26, 0, 0), on(26, 1, 0))
		w.google.put("too far ahead", on(26, 10, 0), on(26, 11, 0))

		busy := []time.Time{on(7, 9, 0), on(7, 10, 0), on(7, 12, 0), on(7, 15, 0), on(25, 23, 0)}
		empty := []time.Time{on(4, 13, 0), on(4, 14, 0), on(7, 16, 0), on(25, 16, 0)}
		for hour := 9; hour < 17; hour++ {
			empty = append(empty, on(12, hour, 0))
		}
		look := func(from time.Time) ([]calls.Hour, []calls.Hour) {
			t.Helper()
			recorded, err := w.engine.Hours(t.Context(), from)
			w.must(err)
			looked, _, err := w.engine.Look(t.Context(), from)
			w.must(err)
			return recorded, looked
		}
		for _, c := range []struct{ now, from time.Time }{
			{on(4, 10, 30), on(4, 0, 0)}, {on(4, 10, 30), on(7, 13, 0)}, {on(4, 13, 30), on(4, 13, 0)},
		} {
			from := c.from
			w.clock.set(c.now)
			want, got := look(from)
			for i := range want {
				want[i].Busy = slices.ContainsFunc(busy, want[i].Start.Equal)
			}
			for _, start := range empty {
				if !start.Before(from) && start.After(c.now) {
					want = append(want, calls.Hour{Start: start, State: calls.Empty, Busy: true})
				}
			}
			slices.SortFunc(want, func(a, b calls.Hour) int { return a.Start.Compare(b.Start) })
			wantEqual(t, fmt.Sprintf("hours looked at from %v, at %v", from, c.now), shown(got), shown(want))
		}

		for what, failure := range map[string]verdict{"refused": {status: 403}, "failing": {status: 503}, "not answering": {lost: true}} {
			w.google.on(opList, func(context.Context, request) verdict { return failure })
			want, got := look(on(4, 0, 0))
			wantEqual(t, "hours with the calendar "+what, shown(got), shown(want))
		}
	})
}
