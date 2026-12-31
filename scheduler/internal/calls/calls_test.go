package calls_test

import (
	"context"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

func TestConstantsAndErrors(t *testing.T) {
	// R-LUK6-PW3J
	const (
		every, starting, fresh, remind          time.Duration = calls.Every, calls.StartingEvery, calls.Fresh, calls.RemindBefore
		move, confirm                           time.Duration = calls.MoveAfter, calls.ConfirmWithin
		open, soon, held, scheduled, blocked    string        = calls.Open, calls.Soon, calls.Held, calls.Scheduled, calls.Blocked
		unknown, working, refusing, unavailable string        = calls.GoogleUnknown, calls.GoogleWorking, calls.GoogleRefusing, calls.GoogleUnavailable
	)
	wantEqual(t, "durations", []time.Duration{every, starting, fresh, remind, move, confirm},
		[]time.Duration{2 * time.Minute, 30 * time.Second, 10 * time.Minute, 24 * time.Hour, 15 * time.Minute, 45 * time.Second})
	wantEqual(t, "states", []string{open, soon, held, scheduled, blocked}, []string{"open", "soon", "held", "scheduled", "blocked"})
	wantEqual(t, "states of Google", []string{unknown, working, refusing, unavailable}, []string{"unknown", "working", "refusing", "unavailable"})
	if calls.ErrUnavailable == nil {
		t.Error("ErrUnavailable is nil")
	}
}

func TestTypes(t *testing.T) {
	// R-HOD3-JSO9
	// Assigning to these unnamed structs checks the exact fields and order.
	var cfg struct {
		Store     *store.Store
		Google    *google.Client
		Campaigns *campaigns.Client
		Settings  settings.Settings
		Telemetry *telemetry.Writer
		Now       func() time.Time
		After     func(d time.Duration) <-chan time.Time
	} = newWorld(t).cfg
	var _ struct {
		Start   time.Time
		State   string
		Opened  bool
		Booking *store.Booking
	} = calls.Hour{}
	build := func(f func(calls.Config) *calls.Engine) *calls.Engine { return f(cfg) }
	if build(calls.New) == nil {
		t.Error("New returned nil")
	}
}

func TestMethods(t *testing.T) {
	// R-HPKZ-XKEY
	var _ struct {
		State  string
		Denied *google.DeniedError
	} = calls.Google{}
	var e any = newWorld(t).engine
	if _, ok := e.(interface {
		Start(ctx context.Context)
		Stop(ctx context.Context)
		Ready() bool
		Google() calls.Google
		Hours(ctx context.Context, from time.Time) ([]calls.Hour, error)
		OpenTimes(ctx context.Context, starts []time.Time) (int, error)
		CloseTimes(ctx context.Context, starts []time.Time) (int, error)
		Request(ctx context.Context, address string, r store.Request) (store.Booking, error)
		Find(ctx context.Context, link string) (store.Booking, error)
		FindFix(ctx context.Context, secret string) (store.Booking, error)
		Confirm(ctx context.Context, link string) (store.Booking, error)
		CancelLink(ctx context.Context, link string) (store.Booking, error)
		CancelCall(ctx context.Context, id string) (store.Booking, error)
		Trackings(ctx context.Context, codes []string) (map[string]campaigns.Tracking, error)
	}); !ok {
		t.Error("the engine lacks a method")
	}
}

// toldHour is an hour with its booking in place of a pointer to it.
type toldHour struct {
	start, state string
	booking      store.Booking
}

func TestHours(t *testing.T) {
	// R-Z4SM-513A
	w := newWorld(t)
	// Hours are counted from the midnight that begins the Thursday.
	hour := func(n int) time.Time { return time.Date(2027, 1, 7, n, 0, 0, 0, chicago()) }
	ended := w.held(hour(-3), "a@example.com") // whose event may still stand
	tried, answered := context.WithCancel(t.Context())
	_, err := w.store.Mark(tried, ended.ID)
	answered()
	w.must(err)
	w.open(hour(-2))
	started := w.scheduled(hour(0), "b@example.com")
	nearCall := w.scheduled(hour(30), "c@example.com")
	w.held(hour(49), "d@example.com") // ends unconfirmed, as does the next
	w.held(hour(54), "e@example.com")
	_, err = w.store.Close(t.Context(), []time.Time{hour(54)})
	w.must(err)

	w.clock.set(hour(-1))
	nearHold := w.held(hour(29), "f@example.com")

	w.clock.set(hour(0).Add(30 * time.Minute))
	w.open(hour(28), hour(47), hour(48), hour(50))
	hold := w.held(hour(51), "g@example.com")
	_, err = w.store.Close(t.Context(), []time.Time{hour(51)})
	w.must(err)
	cancelled := w.scheduled(hour(52), "h@example.com")
	_, err = w.store.Cancel(t.Context(), cancelled.ID, true)
	w.must(err)
	call := w.scheduled(hour(53), "i@example.com")
	w.google.put("early", hour(28), hour(31))
	w.google.put("late", hour(50), hour(52))
	w.google.put("later", hour(53), hour(54))
	w.google.fail(opDelete, 500) // so that the cancelled call's event stays
	w.start()

	want := []toldHour{
		{hour(0).String(), calls.Scheduled, w.booking(started.ID)},
		{hour(28).String(), calls.Blocked, store.Booking{}},
		{hour(29).String(), calls.Held, w.booking(nearHold.ID)},
		{hour(30).String(), calls.Scheduled, w.booking(nearCall.ID)},
		{hour(47).String(), calls.Soon, store.Booking{}},
		{hour(48).String(), calls.Open, store.Booking{}},
		{hour(49).String(), calls.Open, store.Booking{}},
		{hour(50).String(), calls.Blocked, store.Booking{}},
		{hour(51).String(), calls.Held, w.booking(hold.ID)},
		{hour(52).String(), calls.Blocked, store.Booking{}},
		{hour(53).String(), calls.Scheduled, w.booking(call.ID)},
	}
	from := func(start time.Time) []toldHour {
		hours, err := w.engine.Hours(t.Context(), start)
		w.must(err)
		var got []toldHour
		for _, h := range hours {
			one := toldHour{start: h.Start.In(chicago()).String(), state: h.State}
			if h.Booking != nil {
				one.booking = *h.Booking
			}
			got = append(got, one)
		}
		return got
	}
	wantEqual(t, "all hours", from(hour(-3)), want)
	wantEqual(t, "hours from later on", from(hour(51)), want[8:])
}

func TestClosingAnHour(t *testing.T) {
	// R-Z8GB-ACBD
	w := newWorld(t)
	hold, call := w.held(thursday, "dana@example.com"), w.scheduled(hourAfter(1), "eve@example.com")
	_, err := w.engine.CloseTimes(t.Context(), []time.Time{hold.Start, call.Start})
	w.must(err)
	wantEqual(t, "the hold", w.booking(hold.ID), hold)
	wantEqual(t, "the call", w.booking(call.ID), call)
	wantEqual(t, "their hours", []string{w.state(hold.Start), w.state(call.Start)}, []string{calls.Held, calls.Scheduled})
	w.confirm(hold)
}
