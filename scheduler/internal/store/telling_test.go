package store_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// Two made-up tracking codes, as they are kept.
const (
	codeOne = "madeupcodemadeupcodemade22"
	codeTwo = "zzyyxxwwvvuuttssrrqqpp7766"
)

// from holds an hour it opens for somebody who brings that code, correcting the
// hold of fix unless that is empty.
func (f *fixture) from(email string, start time.Time, code, fix string) store.Booking {
	f.t.Helper()
	f.opened(start)
	r := request(email, start)
	r.Tracking, r.Fix = code, fix
	return must(f.s.Hold(ctx, r))(f.t)
}

// tracked is a call that came with codeOne.
func (f *fixture) tracked(email string, start time.Time) store.Booking {
	f.t.Helper()
	return must(f.s.Schedule(ctx, f.from(email, start, codeOne, "").ID, ""))(f.t)
}

// untold checks that these are the tellings NextTelling gives one after another,
// and gives again.
func (f *fixture) untold(want ...store.Telling) {
	f.t.Helper()
	slices.SortFunc(want, func(a, b store.Telling) int { return strings.Compare(a.Booking, b.Booking) })
	for range 2 {
		got := []store.Telling{}
		for after := ""; len(got) <= len(want); after = got[len(got)-1].Booking {
			next, found, err := f.s.NextTelling(ctx, after)
			ok(f.t, err)
			if !found {
				eq(f.t, next, store.Telling{})
				break
			}
			got = append(got, next)
		}
		eq(f.t, got, append([]store.Telling{}, want...))
	}
}

// R-HH1P-9683
func TestTrackingOfAHold(t *testing.T) {
	// One request for each code, each over a store of its own whose random
	// source gives the same, so that nothing but the code differs.
	hold := func(code string) (b store.Booking, mails []queued) {
		f := newFixture(t)
		b = f.from("dana@example.com", noon, code, "")
		eq(t, f.byID(b.ID), b)
		return b, f.drain()
	}
	want, mails := hold("")
	eq(t, want.Tracking, "")
	for code, kept := range map[string]string{
		codeOne: codeOne, codeTwo: codeTwo, strings.ToUpper(codeOne): codeOne, "MadeUp" + codeOne[6:]: codeOne,
		codeOne[:25]: "", codeOne + "a": "", codeOne[:25] + "1": "", codeOne[:25] + "8": "", codeOne[:25] + "\n": "", codeOne + "\n": "", " " + codeOne[1:]: "",
		strings.Repeat("a", 60000): "", "@[`{" + codeOne[4:]: "", strings.Repeat("\u212a", 26): "",
		// Lowered, this one is 26 letters long and all of them are fit.
		codeOne[:25] + "\u212a": "", codeOne[:23] + "\u212a": "", codeOne[:25] + "\x00": "",
	} {
		got, sent := hold(code)
		want.Tracking = kept
		eq(t, got, want)
		eq(t, sent, mails)
	}
}

// R-HH1P-9683
func TestTrackingOfACorrection(t *testing.T) {
	f := newFixture(t)
	for i, code := range []string{codeTwo, "", "no code", codeOne} {
		first := f.from("dana@example.com", noon, codeOne, "")
		second := f.from("dora@example.com", noon.Add(time.Hour), code, first.Fix)
		eq(t, second.Tracking, codeOne)
		eq(t, f.byID(first.ID).Tracking, codeOne)
		must(f.s.Cancel(ctx, second.ID, false))(t)

		bare := f.from("kim@example.com", noon.Add(2*time.Hour), []string{"", "no code"}[i%2], "")
		eq(t, bare.Tracking, "")
		later := f.from("kim@example.com", noon.Add(2*time.Hour), strings.ToUpper(codeTwo), bare.Fix)
		eq(t, later.Tracking, codeTwo)
		eq(t, f.byID(bare.ID).Tracking, "")
		must(f.s.Cancel(ctx, later.ID, false))(t)
	}

	ended := f.from("dana@example.com", noon, codeOne, "")
	f.set(ended.HoldEnds)
	eq(t, f.from("dana@example.com", noon, codeTwo, ended.Fix).Tracking, codeTwo)
	eq(t, f.from("dora@example.com", noon.Add(time.Hour), "", ended.Fix).Tracking, "")
	eq(t, f.byID(ended.ID).Tracking, codeOne)
}

// R-HH1P-9683
func TestTrackingStays(t *testing.T) {
	f := newFixture(t)
	b, bare := f.from("dana@example.com", noon, codeOne, ""), f.from("kim@example.com", noon.Add(time.Hour), "", "")
	free := noon.Add(5 * time.Hour)
	f.opened(free)
	stays := func() {
		t.Helper()
		eq(t, f.byID(b.ID).Tracking, codeOne)
		eq(t, f.byID(bare.ID).Tracking, "")
	}
	// refused has each address ask for another hour, and correct the other's.
	refused := func(want error) {
		t.Helper()
		for _, x := range []struct{ email, fix string }{{b.Email, ""}, {bare.Email, ""}, {b.Email, bare.Fix}, {bare.Email, b.Fix}} {
			r := request(x.email, free)
			r.Fix, r.Tracking = x.fix, codeTwo
			_, err := f.s.Hold(ctx, r)
			errIs(t, err, want)
		}
		stays()
	}
	refused(store.ErrHeld)
	for _, id := range []string{b.ID, bare.ID} {
		eq(t, must(f.s.Mark(ctx, id))(t), f.byID(id))
		eq(t, must(f.s.Schedule(ctx, id, ownLink))(t), f.byID(id))
	}
	stays()
	refused(store.ErrAlready)
	for _, id := range []string{b.ID, bare.ID} {
		ok(t, f.s.Move(ctx, id, free))
		ok(t, f.s.Told(ctx, store.Telling{Booking: id, Code: codeTwo, Start: free}, true))
	}
	f.reopen()
	stays()
	eq(t, f.occupies(noon).Tracking, codeOne)
	eq(t, must(f.s.Marked(ctx))(t)[0].Tracking, codeOne)
	for _, id := range []string{b.ID, bare.ID} {
		eq(t, must(f.s.Cancel(ctx, id, true))(t), f.byID(id))
		ok(t, f.s.Unmark(ctx, id))
	}
	f.reopen()
	stays()
	eq(t, must(f.s.ByLink(ctx, b.Link))(t).Tracking, codeOne)
	eq(t, must(f.s.ByFix(ctx, b.Fix))(t).Tracking, codeOne)
	taken := f.from("tess@example.com", noon.Add(2*time.Hour), codeTwo, "")
	eq(t, must(f.s.MarkTaken(ctx, taken.ID))(t).Tracking, codeTwo)
}

// R-6JM7-19JI
func TestOnlyCallsWithACodeAreTold(t *testing.T) {
	f := newFixture(t)
	hour := func(n int) time.Time { return noon.Add(time.Duration(n) * time.Hour) }
	first := f.from("replaced@example.com", hour(0), codeOne, "")
	f.from("held@example.com", hour(0), codeOne, first.Fix)
	given := f.from("given@example.com", hour(1), codeOne, "")
	must(f.s.Cancel(ctx, given.ID, false))(t)
	must(f.s.MarkTaken(ctx, f.from("taken@example.com", hour(2), codeOne, "").ID))(t)
	bare := f.call("bare@example.com", hour(3))
	ok(t, f.s.Move(ctx, bare.ID, hour(4)))
	f.untold()
	must(f.s.Cancel(ctx, bare.ID, true))(t)
	f.untold()
	f.set(hour(5)) // and what was held has ended
	f.untold()
	f.hold("next@example.com", hour(100)) // which puts it away
	f.untold()
}

// R-6JM7-19JI
func TestTellings(t *testing.T) {
	f := newFixture(t)
	hour := func(n int) time.Time { return noon.Add(time.Duration(n) * time.Hour) }
	// Each is confirmed at a time of its own.
	var all []store.Telling
	for i, email := range []string{"a@example.com", "b@example.com", "c@example.com"} {
		b := f.from(email, hour(i), codeOne, "")
		f.advance(time.Minute)
		must(f.s.Schedule(ctx, b.ID, ""))(t)
		all = append(all, store.Telling{Booking: b.ID, Code: codeOne, Start: b.Start, Confirmed: f.clock()})
		f.advance(time.Minute)
		must(f.s.Schedule(ctx, b.ID, ""))(t) // which changes nothing
	}
	f.untold(all...)
	f.reopen()
	f.untold(all...)
	a, b, c := &all[0], &all[1], &all[2]

	// Told, each is gone, but for a while only.
	ok(t, f.s.Told(ctx, *a, true))
	f.untold(*b, *c)
	ok(t, f.s.Told(ctx, *a, true))
	ok(t, f.s.Told(ctx, *b, true))
	f.reopen()
	f.untold(*c)
	ok(t, f.s.Told(ctx, *c, true))
	f.untold()
	ok(t, f.s.Told(ctx, store.Telling{Booking: "unknown", Code: codeOne, Start: noon}, false))
	f.untold()

	// Moved it is told again, and once more when it is moved back.
	before := *a
	ok(t, f.s.Move(ctx, a.Booking, hour(9)))
	a.Start = hour(9)
	f.untold(*a)
	ok(t, f.s.Told(ctx, before, true)) // of before the move
	f.untold(*a)
	ok(t, f.s.Told(ctx, *a, true))
	ok(t, f.s.Move(ctx, a.Booking, hour(9)))
	f.untold()
	ok(t, f.s.Move(ctx, a.Booking, before.Start))
	a.Start = before.Start
	f.untold(*a)
	ok(t, f.s.Told(ctx, *a, true))
	f.untold()

	// Cancelled it is told where it was, with when.
	ok(t, f.s.Move(ctx, b.Booking, hour(8)))
	b.Start = hour(8)
	seen, _, err := f.s.NextTelling(ctx, "")
	ok(t, err)
	eq(t, seen, *b)
	for i, x := range []*store.Telling{a, b} {
		f.advance(time.Minute)
		must(f.s.Cancel(ctx, x.Booking, i == 0))(t)
		x.Cancelled = f.clock()
	}
	f.untold(*a, *b)
	ok(t, f.s.Told(ctx, seen, true)) // of before the cancellation
	f.untold(*a, *b)
	ok(t, f.s.Told(ctx, *b, true))
	f.untold(*a)

	// However long ago it was.
	f.set(noon.Add(1000 * 24 * time.Hour))
	f.reopen()
	f.untold(*a)
	ok(t, f.s.Told(ctx, *a, true))
	f.reopen()
	f.untold()
}

// R-6JM7-19JI
func TestAnUnknownCodeIsToldNoMore(t *testing.T) {
	f := newFixture(t)
	gone, other := f.tracked("dana@example.com", noon), f.tracked("kim@example.com", noon.Add(time.Hour))
	of := func(b store.Booking) store.Telling {
		return store.Telling{Booking: b.ID, Code: codeOne, Start: b.Start, Confirmed: f.clock()}
	}
	told, stays := of(gone), of(other)
	ok(t, f.s.Told(ctx, told, false))
	never := func() {
		t.Helper()
		f.untold(stays)
		f.reopen()
		f.untold(stays)
	}
	never()
	ok(t, f.s.Move(ctx, gone.ID, noon.Add(2*time.Hour)))
	never()
	// Not even when it is told once more, as known.
	ok(t, f.s.Told(ctx, told, true))
	never()
	must(f.s.Cancel(ctx, gone.ID, true))(t)
	never()
}

// R-HJHI-0PPH
func TestTellingsOfAnEarlierRelease(t *testing.T) {
	const (
		scheduled = "UPDATE bookings SET state = 'scheduled' WHERE id = ?"
		cancelled = "UPDATE bookings SET state = 'cancelled', live = 0, was_scheduled = 1 WHERE id = ?"
	)
	t.Run("seen while its hold would last", func(t *testing.T) {
		f := newFixture(t)
		b := f.from("dana@example.com", noon, codeOne, "")
		ok(t, f.write(scheduled, b.ID))
		f.advance(time.Minute)
		want := store.Telling{Booking: b.ID, Code: codeOne, Start: noon, Confirmed: f.clock()}
		f.untold(want)
		f.advance(time.Hour)
		f.reopen()
		f.untold(want)
		ok(t, f.s.Told(ctx, want, true))
		f.untold()

		ok(t, f.write(cancelled, b.ID))
		f.advance(time.Hour)
		want.Cancelled = f.clock()
		f.untold(want)
		f.advance(time.Hour)
		f.reopen()
		f.untold(want)
	})
	t.Run("seen after its hold", func(t *testing.T) {
		f := newFixture(t)
		b := f.from("dana@example.com", noon, codeOne, "")
		ok(t, f.write(scheduled, b.ID))
		f.set(b.HoldEnds.Add(time.Minute))
		f.untold(store.Telling{Booking: b.ID, Code: codeOne, Start: noon, Confirmed: b.HoldEnds})
	})
	t.Run("cancelled before it was seen", func(t *testing.T) {
		for _, wait := range []time.Duration{time.Minute, 3 * time.Hour} {
			f := newFixture(t)
			b := f.from("dana@example.com", noon, codeOne, "")
			ok(t, f.write(scheduled, b.ID))
			ok(t, f.write(cancelled, b.ID))
			f.advance(wait)
			want := store.Telling{Booking: b.ID, Code: codeOne, Start: noon, Confirmed: f.clock(), Cancelled: f.clock()}
			if b.HoldEnds.Before(want.Confirmed) {
				want.Confirmed = b.HoldEnds
			}
			f.untold(want)
			f.advance(time.Minute)
			f.untold(want)
		}
	})
	t.Run("cancelled by this one", func(t *testing.T) {
		f := newFixture(t)
		b := f.from("dana@example.com", noon, codeOne, "")
		ok(t, f.write(scheduled, b.ID))
		f.advance(time.Minute)
		must(f.s.Cancel(ctx, b.ID, true))(t)
		at := f.clock()
		f.advance(time.Minute)
		f.untold(store.Telling{Booking: b.ID, Code: codeOne, Start: noon, Confirmed: at, Cancelled: at})
	})
	t.Run("confirmed by this one", func(t *testing.T) {
		f := newFixture(t)
		b := f.tracked("dana@example.com", noon)
		at := f.clock()
		ok(t, f.write(cancelled, b.ID))
		f.advance(time.Minute)
		f.untold(store.Telling{Booking: b.ID, Code: codeOne, Start: noon, Confirmed: at, Cancelled: f.clock()})
	})
}
