package store_test

import (
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// takes takes the first starting email due after a time, which must be that of
// b, with so many attempts at it.
func (f *fixture) takes(after time.Time, b store.Booking, attempts int) {
	f.t.Helper()
	want := store.Starting{Booking: f.byID(b.ID), Attempts: attempts}
	taken, found, err := f.s.TakeStarting(ctx, after)
	ok(f.t, err)
	eq(f.t, found, true)
	eq(f.t, taken, want)
}

func (f *fixture) takesNone(after time.Time) {
	f.t.Helper()
	taken, found, err := f.s.TakeStarting(ctx, after)
	ok(f.t, err)
	eq(f.t, found, false)
	eq(f.t, taken, store.Starting{})
}

// due takes every email due now off the queue, unsent, each as it was queued.
func (f *fixture) due() []store.Mail {
	f.t.Helper()
	out := []store.Mail{}
	for range 100 {
		m, found, err := f.s.NextMail(ctx)
		ok(f.t, err)
		if !found {
			return out
		}
		out = append(out, m)
		ok(f.t, f.s.MailDone(ctx, m, false))
	}
	f.t.Fatal("the queue never empties")
	return nil
}

// R-C2FZ-S49W
func TestStartingEmailIsDueBeforeTheCall(t *testing.T) {
	f := newFixture(t)
	b := f.call("dana@example.com", noon)
	attempts := 0
	// The time that counts is the visitor's, wherever the owner moved the event.
	for _, moved := range []time.Time{noon, noon.Add(3 * time.Hour), noon.Add(-3 * time.Hour)} {
		f.set(noon.Add(-24 * time.Hour))
		ok(t, f.s.Move(ctx, b.ID, moved))
		for _, tc := range []struct {
			before time.Duration
			due    bool
		}{
			{4 * time.Hour, false},
			{15*time.Minute + time.Second, false},
			{15*time.Minute + time.Millisecond, false},
			{15 * time.Minute, true},
			{time.Second, true},
			{time.Millisecond, true},
			{0, false},
			{-time.Minute, false},
		} {
			f.set(noon.Add(-tc.before))
			if !tc.due {
				f.takesNone(time.Time{})
				continue
			}
			attempts++ // none was counted when there was none
			f.takes(time.Time{}, b, attempts)
			ok(t, f.s.StartingDone(ctx, b.ID, false))
		}
	}
}

// R-C2FZ-S49W
func TestStartingEmailOfACallConfirmedLate(t *testing.T) {
	for _, tc := range []struct {
		before time.Duration
		due    bool
	}{
		{15*time.Minute + time.Second, true},
		{15 * time.Minute, true},
		{15*time.Minute - time.Millisecond, false},
		{15*time.Minute - time.Second, false},
	} {
		f := newFixture(t)
		f.notice(0)
		f.set(noon.Add(-time.Hour))
		b := f.hold("dana@example.com", noon)
		f.set(noon.Add(-tc.before))
		b = must(f.s.Schedule(ctx, b.ID, ""))(t)
		for _, now := range []time.Time{noon.Add(-tc.before), noon.Add(-time.Second)} {
			f.set(now)
			f.reopen()
			if !tc.due || now.Before(noon.Add(-store.StartingBefore)) {
				f.takesNone(time.Time{})
				continue
			}
			taken, found, err := f.s.TakeStarting(ctx, time.Time{})
			ok(t, err)
			eq(t, found, true)
			eq(t, taken.Booking, b)
		}
	}
}

// R-C2FZ-S49W: an earlier release stored no time of the confirmation. The one
// made up for campaigns counts, once NextTelling has returned it.
func TestStartingEmailOfACallAnEarlierReleaseConfirmed(t *testing.T) {
	for _, tc := range []struct {
		code   string
		before time.Duration // the call, when it is told
		due    bool
	}{
		{"", 10 * time.Minute, true},
		{codeOne, 15 * time.Minute, true},
		{codeOne, 10 * time.Minute, false},
	} {
		f := newFixture(t)
		f.notice(0)
		f.set(noon.Add(-time.Hour))
		b := f.from("dana@example.com", noon, tc.code, "")
		ok(t, f.write("UPDATE bookings SET state = 'scheduled' WHERE id = ?", b.ID))
		f.set(noon.Add(-tc.before))
		f.takes(time.Time{}, b, 1)
		ok(t, f.s.StartingDone(ctx, b.ID, false))
		told, found, err := f.s.NextTelling(ctx, "")
		ok(t, err)
		eq(t, found, tc.code != "")
		if found {
			eq(t, told.Confirmed, f.clock())
		}
		f.reopen()
		if tc.due {
			f.takes(time.Time{}, b, 2)
		} else {
			f.takesNone(time.Time{})
		}
	}
}

// R-C2FZ-S49W
func TestStartingEmailOfCallsOnly(t *testing.T) {
	f := newFixture(t)
	f.notice(0)
	f.set(noon.Add(-4 * time.Hour))
	putAway := f.hold("put-away@example.com", noon.Add(3*time.Minute))
	f.set(noon.Add(-10*time.Minute - store.HoldFor))
	ended := f.hold("ended@example.com", noon.Add(4*time.Minute))
	f.set(noon.Add(-time.Hour))
	f.hold("held@example.com", noon) // puts away the hold that has ended by now
	must(f.s.Cancel(ctx, f.call("cancelled@example.com", noon.Add(time.Minute)).ID, true))(t)
	must(f.s.Cancel(ctx, f.hold("given-up@example.com", noon.Add(2*time.Minute)).ID, false))(t)
	f.set(noon.Add(-10 * time.Minute))
	eq(t, f.byID(putAway.ID).State, store.Expired)
	eq(t, f.byID(ended.ID).State, store.Expired)
	f.takesNone(time.Time{})
}

// R-C2FZ-S49W
func TestStartingEmailsInOrder(t *testing.T) {
	f := newFixture(t)
	third := f.call("a@example.com", noon.Add(10*time.Minute))
	first := f.call("b@example.com", noon)
	second := f.call("c@example.com", noon.Add(5*time.Minute))
	later := f.call("d@example.com", noon.Add(15*time.Minute))
	f.set(noon.Add(-time.Minute))
	f.takes(noon.Add(-time.Millisecond), first, 1)
	f.takes(first.Start, second, 1)
	f.takes(second.Start, third, 1)
	f.takesNone(third.Start)
	f.takes(time.Time{}, first, 2)
	f.takes(time.Time{}, second, 2) // the first has had its last
	f.set(noon)
	f.takes(third.Start, later, 1)
}

// R-C2FZ-S49W
func TestStartingEmailTakenTwiceAtMost(t *testing.T) {
	f := newFixture(t)
	b := f.call("dana@example.com", noon)
	f.set(noon.Add(-store.StartingBefore))
	f.takes(time.Time{}, b, 1)
	f.reopen()
	f.takes(time.Time{}, b, 2)
	f.takesNone(time.Time{})
	f.reopen()
	f.set(noon.Add(-time.Second))
	f.takesNone(time.Time{})
}

// movedCall is a call that came with codeOne and has an event, which the owner
// moved.
func (f *fixture) movedCall(email string, start time.Time) store.Booking {
	f.t.Helper()
	b := must(f.s.Mark(ctx, f.from(email, start, codeOne, "").ID))(f.t)
	must(f.s.Schedule(ctx, b.ID, ownLink))(f.t)
	ok(f.t, f.s.Move(ctx, b.ID, start.Add(3*time.Hour)))
	b = f.byID(b.ID)
	eq(f.t, b.Event, true)
	eq(f.t, b.Moved, start.Add(3*time.Hour))
	return b
}

// telling is what campaigns is to be told of a movedCall scheduled just now.
func (f *fixture) telling(b store.Booking) store.Telling {
	return store.Telling{Booking: b.ID, Code: codeOne, Start: b.Moved, Confirmed: f.clock()}
}

// R-C3NW-5W0L
func TestStartingEmailNotSent(t *testing.T) {
	t.Run("twenty times", func(t *testing.T) {
		f := newFixture(t)
		b := f.call("dana@example.com", noon)
		f.set(noon.Add(-store.StartingBefore))
		for i := range 20 {
			f.takes(time.Time{}, b, i+1)
			ok(t, f.s.StartingDone(ctx, b.ID, false))
		}
		f.reopen()
		f.takes(time.Time{}, b, 21)
	})
	t.Run("with one that stayed unknown", func(t *testing.T) {
		f := newFixture(t)
		b := f.call("dana@example.com", noon)
		f.set(noon.Add(-store.StartingBefore))
		f.takes(time.Time{}, b, 1)
		for i := range 5 {
			f.takes(time.Time{}, b, i+2)
			ok(t, f.s.StartingDone(ctx, b.ID, false))
			f.reopen()
		}
		f.takes(time.Time{}, b, 7)
		f.takesNone(time.Time{})
	})
	t.Run("with none unknown", func(t *testing.T) {
		f := newFixture(t)
		b, other := f.call("dana@example.com", noon), f.call("other@example.com", noon.Add(time.Minute))
		f.drain()
		scheduled := f.queue(store.MailScheduled, b.ID)
		ok(t, f.s.MailFailed(ctx, scheduled, true))
		reminder := f.queue(store.MailReminder, b.ID)
		b = f.byID(b.ID)
		f.set(noon.Add(-store.StartingBefore + time.Minute))
		f.takes(b.Start, other, 1)
		for range 3 {
			ok(t, f.s.StartingDone(ctx, b.ID, false))
		}
		// It saves up nothing, and changes nothing else.
		f.takes(time.Time{}, b, 1)
		f.takes(b.Start, other, 2)
		f.takes(time.Time{}, b, 2)
		f.takesNone(time.Time{})
		eq(t, f.byID(b.ID), b)
		scheduled.Attempts = 1
		eq(t, f.due(), []store.Mail{reminder, scheduled})
		eq(t, must(f.s.Remind(ctx, b.ID))(t), true)
	})
	t.Run("with one unknown", func(t *testing.T) {
		f := newFixture(t)
		b, other := f.movedCall("dana@example.com", noon), f.movedCall("other@example.com", noon.Add(time.Minute))
		untold := f.telling(other)
		ok(t, f.s.Told(ctx, f.telling(b), true))
		f.untold(untold)
		f.drain()
		f.set(noon.Add(-store.StartingBefore + time.Minute))
		want := []store.Mail{}
		for _, x := range []store.Booking{b, other} {
			// Refused, so that the reminder does not wait for it.
			scheduled := f.queue(store.MailScheduled, x.ID)
			ok(t, f.s.MailFailed(ctx, scheduled, true))
			for _, kind := range []string{store.MailConfirm, store.MailScheduled, store.MailReminder, store.MailAlready, store.MailCancelled, store.MailOwnerScheduled, store.MailOwnerMoved, store.MailOwnerCancelled} {
				want = append([]store.Mail{f.queue(kind, x.ID)}, want...) // each goes ahead of the last
			}
			scheduled.Attempts = 1
			want = append(want, scheduled)
		}
		b, other = f.byID(b.ID), f.byID(other.ID)
		eq(t, b.NotSent, true)
		f.takes(time.Time{}, b, 1)
		f.takes(b.Start, other, 1)

		ok(t, f.s.StartingDone(ctx, b.ID, false))
		f.reopen()
		eq(t, f.byID(b.ID), b)
		eq(t, f.byID(other.ID), other)
		f.untold(untold)
		f.takes(b.Start, other, 2)
		f.takesNone(b.Start) // the other's first is still unknown
		f.advance(2 * time.Minute)
		eq(t, f.due(), want)
		eq(t, must(f.s.Remind(ctx, b.ID))(t), true)
		eq(t, must(f.s.Remind(ctx, other.ID))(t), true)
	})
}

// R-C3NW-5W0L
func TestStartingEmailSent(t *testing.T) {
	f := newFixture(t)
	f.notice(0)
	b, other := f.movedCall("dana@example.com", noon), f.movedCall("other@example.com", noon.Add(time.Hour))
	untold := f.telling(other)
	ok(t, f.s.Told(ctx, f.telling(b), true))
	f.untold(untold)
	f.drain()
	f.set(noon.Add(-store.StartingBefore))
	f.takes(time.Time{}, b, 1)

	// Both have the same emails, some put off and some due, and the mark.
	kept := map[string][]store.Mail{} // by booking, those put off first
	scheduled := map[string]store.Mail{}
	for _, x := range []store.Booking{b, other} {
		for _, kind := range []string{store.MailScheduled, store.MailReminder, store.MailAlready, store.MailOwnerMoved, store.MailCancelled, store.MailConfirm} {
			m := f.queue(kind, x.ID)
			ok(t, f.s.MailFailed(ctx, m, kind == store.MailScheduled))
			if kind == store.MailScheduled {
				scheduled[x.ID] = m
			}
			m.Attempts = 1
			if x.ID == other.ID || kind != store.MailScheduled && kind != store.MailReminder {
				kept[x.ID] = append(kept[x.ID], m)
			}
		}
	}
	due := []store.Mail{}
	for _, x := range []store.Booking{b, other} {
		for _, kind := range []string{store.MailScheduled, store.MailReminder, store.MailAlready, store.MailOwnerScheduled, store.MailOwnerCancelled, store.MailCancelled, store.MailConfirm} {
			m := f.queue(kind, x.ID)
			if x.ID == other.ID || kind != store.MailScheduled && kind != store.MailReminder {
				due = append([]store.Mail{m}, due...) // each goes ahead of the last
			}
		}
	}
	b, other = f.byID(b.ID), f.byID(other.ID)
	eq(t, b.NotSent, true)
	eq(t, other.NotSent, true)

	ok(t, f.s.StartingDone(ctx, b.ID, true))
	ok(t, f.s.MailFailed(ctx, scheduled[b.ID], true))
	f.reopen()
	b.NotSent = false
	eq(t, f.byID(b.ID), b)
	eq(t, f.byID(other.ID), other)
	f.untold(untold)
	f.takesNone(time.Time{})
	eq(t, must(f.s.Remind(ctx, b.ID))(t), false)
	eq(t, f.due(), due)
	f.advance(2*time.Minute - time.Millisecond)
	eq(t, f.due(), []store.Mail{})
	f.advance(time.Millisecond)
	eq(t, f.due(), append(kept[b.ID], kept[other.ID]...))
	f.takesNone(time.Time{})

	// The other call is as it was: not reminded, and its email not sent.
	eq(t, must(f.s.Remind(ctx, other.ID))(t), true)
	f.set(other.Start.Add(-store.StartingBefore))
	f.takes(time.Time{}, other, 1)
}

// R-C3NW-5W0L: the owner cancels the call while its email is being sent.
func TestStartingEmailOfACallCancelledMeanwhile(t *testing.T) {
	for _, sent := range []bool{false, true} {
		f := newFixture(t)
		b := f.movedCall("dana@example.com", noon)
		untold := f.telling(b)
		f.set(noon.Add(-store.StartingBefore))
		f.takes(time.Time{}, b, 1)
		b = must(f.s.Cancel(ctx, b.ID, true))(t)
		untold.Cancelled = f.clock()
		f.untold(untold)
		f.advance(time.Minute) // a time lost would be made up as another
		ok(t, f.s.StartingDone(ctx, b.ID, sent))
		f.reopen()
		eq(t, f.byID(b.ID), b)
		f.untold(untold)
		want := []queued{{store.MailConfirm, b.ID}}
		if !sent {
			want = append(want, queued{store.MailScheduled, b.ID})
		}
		eq(t, f.drain(), append(want, queued{store.MailOwnerScheduled, b.ID}, queued{store.MailOwnerMoved, b.ID},
			queued{store.MailOwnerCancelled, b.ID}, queued{store.MailCancelled, b.ID}))
	}
}

// R-C3NW-5W0L
func TestStartingEmailOfNoBooking(t *testing.T) {
	f := newFixture(t)
	b := f.call("dana@example.com", noon)
	f.drain()
	want := []store.Mail{}
	for _, m := range []queued{{store.MailScheduled, "unknown"}, {store.MailReminder, "unknown"}, {store.MailScheduled, b.ID}} {
		want = append([]store.Mail{f.queue(m.kind, m.booking)}, want...)
	}
	for _, sent := range []bool{false, true} {
		ok(t, f.s.StartingDone(ctx, "unknown", sent))
	}
	eq(t, f.byID(b.ID), b)
	eq(t, f.due(), want)
	eq(t, must(f.s.Remind(ctx, b.ID))(t), true)
	f.set(noon.Add(-store.StartingBefore))
	f.takes(time.Time{}, b, 1)
}
