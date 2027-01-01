package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// call makes a hold that is confirmed.
func (f *fixture) call(r store.Request) store.Booking {
	f.t.Helper()
	return must(f.Schedule(f.t.Context(), f.hold(r).ID, "", store.Sent))(f.t)
}

// takes returns the hours a booking takes.
func (f *fixture) takes(id string) []time.Time {
	f.t.Helper()
	var taken []time.Time
	for _, h := range must(f.Hours(f.t.Context(), time.Unix(0, 0)))(f.t) {
		if h.Booking != nil && h.Booking.ID == id {
			taken = append(taken, h.Start)
		}
	}
	return taken
}

// after is a time some minutes after noon.
func after(minutes int) time.Time { return noon.Add(time.Duration(minutes) * time.Minute) }

// R-RC5Z-RX2U
func TestLength(t *testing.T) {
	for _, minutes := range []int{0, 1, 30, 90, 1440} {
		eq(t, store.Booking{Start: noon, Minutes: minutes}.End(), after(minutes))
	}
	f := newFixture(t)
	hold := f.hold(request("dana@example.com", noon))
	eq(t, hold.Minutes, 60)
	eq(t, must(f.ByID(t.Context(), hold.ID))(t).Minutes, 60)
	call := must(f.Schedule(t.Context(), hold.ID, "", store.Sent))(t)
	eq(t, call.Minutes, 60)
	eq(t, must(f.ByID(t.Context(), call.ID))(t).Minutes, 60)
	eq(t, must(f.Change(t.Context(), call.ID, noon, 90))(t).Minutes, 90)
	eq(t, must(f.ByID(t.Context(), call.ID))(t).End(), after(90))
}

// R-RDDW-5OTJ
func TestTheHoursABookingTakes(t *testing.T) {
	f := newFixture(t)
	call := f.call(request("dana@example.com", noon))
	eq(t, f.takes(call.ID), []time.Time{noon})
	hours := func(first time.Time, n int) []time.Time {
		var all []time.Time
		for i := range n {
			all = append(all, first.Add(time.Duration(i)*time.Hour))
		}
		return all
	}
	for _, c := range []struct {
		start   time.Time
		minutes int
		want    []time.Time
	}{
		{noon, 30, hours(noon, 1)}, {noon, 60, hours(noon, 1)}, {noon, 90, hours(noon, 2)}, {noon, 120, hours(noon, 2)}, {noon, 150, hours(noon, 3)},
		{after(30), 30, hours(noon, 1)}, {after(30), 60, hours(noon, 2)},
	} {
		must(f.Change(t.Context(), call.ID, c.start, c.minutes))(t)
		eq(t, f.takes(call.ID), c.want)
	}

	// The whole hours of this zone begin at half past those of UTC.
	kolkata, known := when.Zone("Asia/Kolkata")
	eq(t, known, true)
	f.cfg.Notice.Zone = kolkata
	f.Store = store.New(f.d, f.cfg)
	must(f.Change(t.Context(), call.ID, after(30), 60))(t)
	eq(t, f.takes(call.ID), []time.Time{after(30)})
	must(f.Change(t.Context(), call.ID, noon, 60))(t)
	eq(t, f.takes(call.ID), []time.Time{after(-30), after(30)})
}

// R-RDDW-5OTJ
func TestAnHourIsTakenOnce(t *testing.T) {
	// Dana's call begins at noon and has 90 minutes, and so takes two hours.
	setup := func(t *testing.T) (f *fixture, dana, other store.Booking, same func()) {
		f = newFixture(t)
		must(f.Open(t.Context(), []time.Time{after(-60), noon, after(60), after(120), after(180)}))(t)
		dana = f.call(request("dana@example.com", noon))
		dana = must(f.Change(t.Context(), dana.ID, noon, 90))(t)
		other = f.call(request("other@example.com", after(240)))
		before := must(f.Hours(t.Context(), time.Unix(0, 0)))(t)
		return f, dana, other, func() {
			t.Helper()
			eq(t, must(f.Hours(t.Context(), time.Unix(0, 0)))(t), before)
		}
	}
	change := func(f *fixture, b store.Booking, start time.Time, minutes int) error {
		_, err := f.Change(t.Context(), b.ID, start, minutes)
		return err
	}
	hold := func(f *fixture, r store.Request) error {
		_, err := f.Hold(t.Context(), r)
		return err
	}

	t.Run("by a call", func(t *testing.T) {
		f, dana, other, same := setup(t)
		for _, c := range []struct{ start, minutes int }{{0, 60}, {60, 30}, {90, 30}, {-60, 61}, {-60, 90}, {-120, 600}} {
			errIs(t, change(f, other, after(c.start), c.minutes), store.ErrTaken)
			same()
		}
		errIs(t, change(f, dana, noon, 241), store.ErrTaken)
		same()
		for _, start := range []time.Time{noon, after(60)} {
			errIs(t, hold(f, request("eve@example.com", start)), store.ErrTaken)
			same()
		}
		// What only touches it is free, and its own hours are not in its way.
		ok(t, change(f, other, after(120), 60))
		ok(t, change(f, other, after(-60), 60))
		ok(t, change(f, dana, after(60), 120))
		ok(t, hold(f, request("eve@example.com", noon)))
	})

	t.Run("by a hold", func(t *testing.T) {
		f, dana, other, _ := setup(t)
		eve := must(f.Hold(t.Context(), request("eve@example.com", after(120))))(t)
		before := must(f.Hours(t.Context(), time.Unix(0, 0)))(t)
		errIs(t, change(f, dana, noon, 150), store.ErrTaken)
		errIs(t, change(f, other, after(120), 60), store.ErrTaken)
		errIs(t, hold(f, request("finn@example.com", after(120))), store.ErrTaken)
		// Correcting a hold, its own hour is free and that of another is not.
		finn := must(f.Hold(t.Context(), request("finn@example.com", after(180))))(t)
		r := request("finn@example.com", after(120))
		r.Fix = finn.Fix
		errIs(t, hold(f, r), store.ErrTaken)
		eq(t, must(f.ByID(t.Context(), finn.ID))(t), finn)
		r.Start = finn.Start
		again := must(f.Hold(t.Context(), r))(t)
		must(f.Cancel(t.Context(), again.ID, false))(t)
		eq(t, must(f.Hours(t.Context(), time.Unix(0, 0)))(t), before)

		// The hour of one that has ended is free, though nothing has put it away.
		f.now = eve.HoldEnds
		ok(t, change(f, dana, noon, 180))
	})

	t.Run("by none that was cancelled", func(t *testing.T) {
		f, dana, other, _ := setup(t)
		must(f.Cancel(t.Context(), dana.ID, true))(t)
		ok(t, hold(f, request("eve@example.com", after(60))))
		ok(t, change(f, other, noon, 60))
	})

	t.Run("and any other reason comes first", func(t *testing.T) {
		f, _, _, same := setup(t)
		errIs(t, hold(f, request("other@example.com", noon)), store.ErrAlready)
		same()
		f.cfg.MaxHolds = 0
		f.Store = store.New(f.d, f.cfg)
		errIs(t, hold(f, request("eve@example.com", noon)), store.ErrLimit)
		same()
	})
}

// tried marks a hold as a Confirm does that has been answered since.
func (f *fixture) tried(b store.Booking) store.Booking {
	f.t.Helper()
	ctx, answered := context.WithCancel(f.t.Context())
	defer answered()
	return must(f.Mark(ctx, b.ID))(f.t)
}

// R-RELS-JGK8: every booking the store returns tells the state now, and nothing
// runs between the hold and its end but the clock.
func TestHoldEnds(t *testing.T) {
	for name, tc := range map[string]struct {
		start, lasts time.Duration
		tried        bool
	}{
		"after HoldFor":                     {store.HoldFor + time.Hour, store.HoldFor, false},
		"after HoldFor, with an event":      {store.HoldFor + time.Hour, store.HoldFor, true},
		"at the start of its hour":          {time.Hour, time.Hour, false},
		"at that start, and with one, also": {time.Hour, time.Hour, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			ctx := t.Context()
			made := f.now
			start := made.Add(tc.start)
			b := f.hold(request("dana@example.com", start))
			if tc.tried {
				b = f.tried(b)
			}
			eq(t, b.State, store.Held)
			reads := func(want string) {
				t.Helper()
				eq(t, must(f.ByID(ctx, b.ID))(t).State, want)
				eq(t, must(f.ByLink(ctx, b.Link))(t).State, want)
				eq(t, must(f.ByFix(ctx, b.Fix))(t).State, want)
				marked := must(f.Marked(ctx))(t)
				eq(t, len(marked) == 1, tc.tried)
				for _, one := range marked {
					eq(t, one.State, want)
				}
			}
			f.now = made.Add(tc.lasts - time.Millisecond)
			reads(store.Held)
			eq(t, f.takes(b.ID), []time.Time{start})
			f.now = made.Add(tc.lasts)
			reads(store.Expired)
			eq(t, must(f.Hours(ctx, start))(t), []store.Hour{{Start: start, Opened: true}})
			eq(t, f.tried(b).State, store.Expired)
			eq(t, must(f.Schedule(ctx, b.ID, "", store.Sent))(t).State, store.Expired)
			eq(t, must(f.Change(ctx, b.ID, start, 90))(t).State, store.Expired)
			refused, err := f.Cancel(ctx, b.ID, false)
			errIs(t, err, store.ErrNotCancellable)
			eq(t, refused.State, store.Expired)
			if tc.start > tc.lasts {
				eq(t, must(f.Hold(ctx, request("other@example.com", start)))(t).State, store.Held)
			}
			reads(store.Expired)
		})
	}
}
