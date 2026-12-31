package calls_test

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// aCall is a call none of whose emails wait, in a world whose engine runs.
func aCall(t *testing.T) (*world, store.Booking) {
	t.Helper()
	w := newWorld(t)
	b := w.scheduled(thursday, "dana@example.com")
	w.drain()
	w.start()
	return w, b
}

// passAfter runs a pass that long from now.
func (w *world) passAfter(d time.Duration) {
	w.t.Helper()
	w.clock.advance(d)
	w.pass()
}

func (w *world) wantStart(what string, b store.Booking, want time.Time) {
	w.t.Helper()
	wantEqual(w.t, "its start "+what, w.booking(b.ID).Start, want)
}

func TestAMoveIsFollowed(t *testing.T) {
	// R-N3OG-VEJ8
	const short = calls.MoveAfter - time.Second
	for where, to := range map[string]time.Time{
		"later":                        hourAfter(5),
		"earlier":                      hourAfter(-5),
		"off the hour":                 hourAfter(5).Add(10 * time.Minute),
		"to midnight":                  time.Date(2027, 1, 9, 0, 0, 0, 0, chicago()).UTC(),
		"beyond the days a pass reads": hourAfter(24 * 60),
		"to an hour or two later":      hourAfter(2),
	} {
		t.Run(where, func(t *testing.T) {
			w, b := aCall(t)
			w.google.move(b.ID, to)
			w.pass()
			w.passAfter(time.Minute)
			w.passAfter(short - time.Minute)
			w.wantStart("just before the wait is over", b, thursday)
			w.passAfter(time.Second)
			w.wantStart("after the wait", b, to)
		})
	}
	t.Run("marked free", func(t *testing.T) {
		w, b := aCall(t)
		w.google.move(b.ID, hourAfter(5))
		w.google.free(b.ID)
		w.pass()
		w.passAfter(calls.MoveAfter)
		w.wantStart("after the wait", b, hourAfter(5))
	})
	t.Run("a restart in between", func(t *testing.T) {
		w, b := aCall(t)
		w.google.move(b.ID, hourAfter(5))
		w.pass()
		w.clock.advance(short)
		w.restart()
		w.wantStart("just before the wait is over", b, thursday)
		w.clock.advance(time.Second)
		w.restart()
		w.wantStart("after the wait", b, hourAfter(5))
	})
	for where, elsewhere := range map[string]func(w *world, id string){
		"at another start":      func(w *world, id string) { w.google.move(id, hourAfter(7)) },
		"at the call's own":     func(w *world, id string) { w.google.move(id, thursday) },
		"at a start gone by":    func(w *world, id string) { w.google.move(id, monday.Add(-time.Hour)) },
		"all day":               func(w *world, id string) { w.google.allDay(id, hourAfter(5)) },
		"all day, and far away": func(w *world, id string) { w.google.allDay(id, hourAfter(24*60)) },
	} {
		t.Run("found "+where+" in between", func(t *testing.T) {
			w, b := aCall(t)
			w.google.move(b.ID, hourAfter(5))
			w.pass()
			elsewhere(w, b.ID)
			w.passAfter(10 * time.Minute)
			w.google.move(b.ID, hourAfter(5))
			w.passAfter(time.Minute)
			w.passAfter(short)
			w.wantStart("just before the new wait is over", b, thursday)
			w.passAfter(time.Second)
			w.wantStart("after the new wait", b, hourAfter(5))
		})
	}
	t.Run("moved on in between", func(t *testing.T) {
		w, b := aCall(t)
		w.google.move(b.ID, hourAfter(5))
		w.pass()
		w.google.move(b.ID, hourAfter(6))
		w.passAfter(10 * time.Minute)
		w.passAfter(short)
		w.wantStart("just before the wait is over", b, thursday)
		w.passAfter(time.Second)
		w.wantStart("after the wait", b, hourAfter(6))
	})
}

func TestAMoveAnEarlierReleaseNoted(t *testing.T) {
	// R-IOP2-E8QC
	for name, before := range map[string]func(w *world, b store.Booking){
		"before an upgrade": func(*world, store.Booking) {},
		"after going back, this one having found another": func(w *world, b store.Booking) {
			w.google.move(b.ID, hourAfter(3))
			w.pass()
			w.clock.advance(time.Hour)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, b := aCall(t)
			before(w, b)
			// An earlier release keeps no record of when it found the move.
			w.must(w.db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.Exec("UPDATE bookings SET moved = ?, told_start = NULL", hourAfter(5).UnixMilli())
				return err
			}))
			w.google.move(b.ID, hourAfter(5))
			w.pass()
			w.passAfter(calls.MoveAfter - time.Second)
			w.wantStart("just before the wait is over", b, thursday)
			w.passAfter(time.Second)
			w.wantStart("after the wait", b, hourAfter(5))
		})
	}
}

func TestAMoveTooNearToWait(t *testing.T) {
	// R-J179-J1RR
	near := calls.MoveAfter
	for name, c := range map[string]struct {
		now, to  time.Time
		followed bool
	}{
		"the call's own start near":          {thursday.Add(-near), hourAfter(5), true},
		"the call's own start not so near":   {thursday.Add(-near - time.Second), hourAfter(5), false},
		"the event's near":                   {monday, monday.Add(near), true},
		"the event's not so near":            {monday, monday.Add(near + time.Second), false},
		"the call's own start in a second":   {thursday.Add(-time.Second), hourAfter(24 * 60), true},
		"the event's in a second":            {monday, monday.Add(time.Second), true},
		"both near, the event before":        {thursday.Add(-10 * time.Minute), thursday.Add(-5 * time.Minute), true},
		"both near, the event a little late": {thursday.Add(-10 * time.Minute), thursday.Add(2 * time.Minute), true},
	} {
		t.Run(name, func(t *testing.T) {
			w, b := aCall(t)
			w.clock.set(c.now)
			w.google.move(b.ID, c.to)
			w.pass()
			want := thursday
			if c.followed {
				want = c.to
			}
			w.wantStart("after the pass", b, want)
		})
	}
	t.Run("while it waits", func(t *testing.T) {
		w, b := aCall(t)
		w.clock.set(thursday.Add(-near - time.Minute))
		w.google.move(b.ID, hourAfter(5))
		w.pass()
		w.wantStart("when it is found", b, thursday)
		w.passAfter(time.Minute)
		w.wantStart("once the call is near", b, hourAfter(5))
	})
}

func TestACallKeepsItsStartUntilItFollows(t *testing.T) {
	// R-N649-MY0M
	w, b := aCall(t)
	w.clock.set(thursday.Add(-calls.RemindBefore - time.Minute))
	w.google.move(b.ID, hourAfter(5))
	w.pass()
	w.wantSent(0)
	w.wantStart("once the move is found", b, thursday)
	wantEqual(t, "its hour", w.state(thursday), calls.Scheduled)
	// The emails that go out meanwhile are those of a call never moved.
	w.asksAgain(b)
	w.passAfter(time.Minute)
	w.pass()
	want := []string{w.built(store.MailAlready, b), w.built(store.MailReminder, b)}
	w.wantSent(0, want...)
	cancels["by the owner"](w, b)
	w.pass()
	w.wantSent(2, w.built(store.MailCancelled, b), w.built(store.MailOwnerCancelled, b))

	t.Run("the email before the call", func(t *testing.T) {
		w, b := aCall(t)
		w.clock.set(thursday.Add(-store.StartingBefore - time.Second))
		w.google.move(b.ID, hourAfter(5))
		w.pass()
		w.clock.advance(time.Second)
		w.run()
		w.wantSent(0, w.built(store.MailStarting, b))
	})
}

func TestTheNewStartIsTheCalls(t *testing.T) {
	// R-N7C6-0PRB
	w, b := aCall(t)
	w.open(thursday)
	to := hourAfter(5)
	w.google.move(b.ID, to)
	w.pass()
	w.passAfter(calls.MoveAfter)
	moved := b
	moved.Start = to
	found, err := w.engine.Find(t.Context(), b.Link)
	w.must(err)
	wantEqual(t, "the call", found, moved)
	wantEqual(t, "its new hour", w.state(to), calls.Scheduled)
	wantEqual(t, "the hour it had", w.state(thursday), calls.Open)
	other, err := w.request(thursday, "eve@example.com", "")
	w.must(err)
	w.confirm(other)
	w.pass()
	n := len(w.google.messages())

	w.restart()
	brings := func(kind string) {
		t.Helper()
		w.pass()
		w.run()
		w.wantSent(n, w.built(kind, moved))
		n = len(w.google.messages())
	}
	w.asksAgain(b)
	brings(store.MailAlready)
	_, err = w.engine.CancelCall(t.Context(), other.ID)
	w.must(err)
	w.pass()
	n = len(w.google.messages())
	w.clock.set(to.Add(-calls.RemindBefore))
	brings(store.MailReminder)
	w.clock.set(to.Add(-store.StartingBefore))
	brings(store.MailStarting)
	cancels["by the owner"](w, b)
	w.pass()
	w.wantSent(n, w.built(store.MailCancelled, moved), w.built(store.MailOwnerCancelled, moved))
}

func TestFollowingLeavesTheEventAndTheLink(t *testing.T) {
	// R-N8K2-EHI0
	w := newWorld(t)
	hold := w.held(thursday, "dana@example.com")
	w.start()
	w.confirm(hold)
	link := w.google.link(hold.ID)
	if link == "" {
		t.Fatal("the event has no link")
	}
	w.google.span(hold.ID, hourAfter(5), hourAfter(7))
	event := w.google.shown(t, hold.ID)
	w.pass()
	w.passAfter(calls.MoveAfter)
	w.wantStart("after the wait", hold, hourAfter(5))
	w.passAfter(calls.MoveAfter)
	wantEqual(t, "its link", w.booking(hold.ID).MeetURL, link)
	wantEqual(t, "the event", w.google.shown(t, hold.ID), event)
}

// unmoved has passes find what became of the call's event, for longer than a
// move waits, and checks that the call is as it was and nobody got an email.
func (w *world) unmoved(b store.Booking) {
	w.t.Helper()
	w.pass()
	w.passAfter(calls.MoveAfter)
	w.passAfter(calls.MoveAfter)
	wantEqual(w.t, "the call", w.booking(b.ID), b)
	w.wantSent(0)
}

func TestAMoveTakenBackInTime(t *testing.T) {
	// R-MLDZ-4UET
	w, b := aCall(t)
	w.google.move(b.ID, hourAfter(5))
	w.pass()
	w.google.move(b.ID, thursday)
	w.passAfter(calls.MoveAfter)
	w.unmoved(b)
}

func TestAnotherLengthIsNoMove(t *testing.T) {
	// R-PZOR-EKT8
	for name, end := range map[string]time.Time{"longer": hourAfter(3), "shorter": thursday.Add(20 * time.Minute)} {
		t.Run(name, func(t *testing.T) {
			w, b := aCall(t)
			w.google.span(b.ID, thursday, end)
			w.unmoved(b)
		})
	}
}

func TestAnAllDayEventIsNotFollowed(t *testing.T) {
	// R-Q0WN-SCJX
	for name, day := range map[string]time.Time{
		"of the call's day": thursday, "of another day": hourAfter(48), "of a day no pass reads": hourAfter(24 * 60), "of today": monday,
	} {
		t.Run(name, func(t *testing.T) {
			w, b := aCall(t)
			w.google.allDay(b.ID, day)
			w.unmoved(b)
		})
	}
	t.Run("marked free", func(t *testing.T) {
		w, b := aCall(t)
		w.google.allDay(b.ID, hourAfter(48))
		w.google.free(b.ID)
		w.unmoved(b)
	})
	t.Run("whose midnight is near", func(t *testing.T) {
		w, b := aCall(t)
		w.clock.set(time.Date(2027, 1, 5, 23, 50, 0, 0, chicago()))
		w.google.allDay(b.ID, hourAfter(-24))
		w.pass()
		wantEqual(t, "the call", w.booking(b.ID), b)
		w.wantSent(0)
	})
	t.Run("once it had been moved", func(t *testing.T) {
		w, b := aCall(t)
		w.google.move(b.ID, hourAfter(5))
		w.pass()
		w.google.allDay(b.ID, hourAfter(5))
		w.unmoved(b)
	})
}

func TestAMoveToAStartGoneByOrTooLate(t *testing.T) {
	// R-Q24K-64AM
	for name, start := range map[string]time.Time{"gone by": monday.Add(-3 * time.Hour), "that is now": monday} {
		t.Run("to a start "+name, func(t *testing.T) {
			w, b := aCall(t)
			w.google.move(b.ID, start)
			w.unmoved(b)
		})
	}
	for name, now := range map[string]time.Time{"has begun": thursday, "is under way": thursday.Add(30 * time.Minute), "is over": hourAfter(2)} {
		t.Run("once the call "+name, func(t *testing.T) {
			w, b := aCall(t)
			w.clock.set(now)
			w.google.move(b.ID, hourAfter(5))
			w.unmoved(b)
		})
	}
}

func TestAMoveToTheStartOfAnotherCall(t *testing.T) {
	// R-SU5M-DBMJ
	to := hourAfter(5)
	// Each has the other call leave the start, by the next pass at the latest.
	leaves := map[string]func(w *world, other store.Booking){
		"moved away, followed by the same pass": func(w *world, other store.Booking) {
			w.google.move(other.ID, hourAfter(8))
			w.pass()
			w.clock.advance(calls.MoveAfter)
		},
	}
	for how, cancel := range cancels {
		if how != "on the calendar" {
			leaves["cancelled "+how] = cancel
		}
	}
	leaves["cancelled, its event still there"] = func(w *world, other store.Booking) {
		w.google.fail(opDelete, 503)
		cancels["by the owner"](w, other)
	}
	leaves["its event deleted"] = func(w *world, other store.Booking) { w.google.remove(other.ID) }
	for name, leave := range leaves {
		t.Run("the other "+name, func(t *testing.T) {
			w, b := aCall(t)
			other := w.scheduled(to, "eve@example.com")
			w.drain()
			w.google.move(b.ID, to)
			w.pass()
			w.passAfter(calls.MoveAfter)
			w.passAfter(24 * time.Hour)
			w.wantStart("while the other stands", b, thursday)
			w.wantStart("of the other", other, to)
			w.wantSent(0)
			leave(w, other)
			w.pass()
			w.wantStart("once the other is gone", b, to)
		})
	}
	t.Run("gone before the wait is over", func(t *testing.T) {
		w, b := aCall(t)
		other := w.scheduled(to, "eve@example.com")
		w.google.move(b.ID, to)
		w.pass()
		w.cancelled(other)
		w.passAfter(calls.MoveAfter - time.Second)
		w.wantStart("just before the wait is over", b, thursday)
		w.passAfter(time.Second)
		w.wantStart("after the wait", b, to)
	})
	t.Run("near", func(t *testing.T) {
		w, b := aCall(t)
		other := w.scheduled(to, "eve@example.com")
		w.clock.set(thursday.Add(-time.Minute))
		w.google.move(b.ID, to)
		w.pass()
		w.wantStart("while the other stands", b, thursday)
		w.wantStart("of the other", other, to)
	})
	t.Run("two swapped", func(t *testing.T) {
		w, b := aCall(t)
		other := w.scheduled(to, "eve@example.com")
		w.drain()
		w.google.move(b.ID, to)
		w.google.move(other.ID, thursday)
		w.pass()
		w.passAfter(calls.MoveAfter)
		w.pass()
		w.wantStart("of the one", b, thursday)
		w.wantStart("of the other", other, to)
		w.wantSent(0)
	})
}

func TestAMoveOverAnotherCall(t *testing.T) {
	// R-SVDI-R3D8
	for name, away := range map[string]time.Duration{"before": -30 * time.Minute, "after": 30 * time.Minute} {
		t.Run(name+" its start", func(t *testing.T) {
			w, b := aCall(t)
			other := w.scheduled(hourAfter(5), "eve@example.com")
			to := other.Start.Add(away)
			w.google.move(b.ID, to)
			w.pass()
			w.wantStart("before the wait is over", b, thursday)
			w.passAfter(calls.MoveAfter)
			w.wantStart("after the wait", b, to)
			w.wantStart("of the other", other, other.Start)
		})
	}
}

func TestAMoveToTheStartOfAHold(t *testing.T) {
	// R-MP1O-A5MW
	for name, waits := range map[string]bool{"whose email was sent": false, "whose email waits": true} {
		t.Run(name, func(t *testing.T) {
			w, b := aCall(t)
			hold := w.held(hourAfter(5), "eve@example.com")
			if waits {
				w.google.fail(opSend, 503)
			}
			w.google.move(b.ID, hold.Start)
			w.pass()
			wantEqual(t, "the hold before the wait is over", w.booking(hold.ID), hold)
			n := len(w.google.messages())
			w.google.on(opSend, nil)
			w.passAfter(calls.MoveAfter)
			w.wantStart("after the wait", b, hold.Start)
			ended := w.booking(hold.ID)
			wantEqual(t, "the hold's state and that it was taken", []any{ended.State, ended.Taken}, []any{store.Cancelled, true})
			w.passAfter(time.Hour)
			wantEqual(t, "whom the emails are to", w.google.recipients(t)[n:], []string{b.Email})
		})
	}
	t.Run("that has ended by then", func(t *testing.T) {
		w, b := aCall(t)
		hold := w.held(hourAfter(5), "eve@example.com")
		w.clock.advance(store.HoldFor)
		w.google.move(b.ID, hold.Start)
		w.pass()
		w.passAfter(calls.MoveAfter)
		w.wantStart("after the wait", b, hold.Start)
		ended := w.booking(hold.ID)
		wantEqual(t, "the hold's state and that it was taken", []any{ended.State, ended.Taken}, []any{store.Expired, false})
	})
}

func TestTheTrailOfAHoldThatGaveWay(t *testing.T) {
	// R-RHCN-WSTV
	w, b := aCall(t)
	hold := w.held(hourAfter(5), "eve@example.com")
	w.google.move(b.ID, hold.Start)
	w.pass()
	wantEqual(t, "events before the wait is over", len(w.recorded(trail.BookingCancelled)), 0)
	w.passAfter(calls.MoveAfter)
	w.pass()
	told := w.recorded(trail.BookingCancelled)
	if len(told) != 1 {
		t.Fatalf("%d events of a cancellation, want 1", len(told))
	}
	wantEqual(t, "attributes", told[0].Attrs, telemetry.Attrs{"booking": hold.ID, "start": when.ID(hold.Start), "by": "conflict"})
}

func TestTheEmailOfANewTime(t *testing.T) {
	// R-Q3CG-JW1B
	w, b := aCall(t)
	other := w.settled(hourAfter(1), "eve@example.com")
	w.google.move(b.ID, hourAfter(5))
	w.google.move(other.ID, hourAfter(6))
	w.pass()
	w.wantSent(0)
	w.passAfter(calls.MoveAfter)
	first := []string{w.built(store.MailMoved, w.booking(b.ID)), w.built(store.MailMoved, w.booking(other.ID))}
	w.wantSent(0, first...)
	w.passAfter(calls.MoveAfter)
	w.restart()
	w.wantSent(0, first...)

	// A further move, back to where the call was, brings another.
	w.google.move(b.ID, thursday)
	w.pass()
	w.passAfter(calls.MoveAfter)
	w.pass()
	w.wantStart("after the second wait", b, thursday)
	w.wantSent(2, w.built(store.MailMoved, w.booking(b.ID)))

	t.Run("while the scheduled one waits", func(t *testing.T) {
		w := newWorld(t)
		b := w.unsent(thursday, "dana@example.com")
		w.google.fail(opSend, 503)
		w.start()
		w.google.move(b.ID, hourAfter(5))
		w.pass()
		w.passAfter(calls.MoveAfter)
		w.wantStart("after the wait", b, hourAfter(5))
		wantEqual(t, "attempts at the scheduled one that Gmail took", w.outcomes(b.ID, store.MailScheduled, "sent"), 0)
		w.google.on(opSend, nil)
		w.passAfter(time.Hour)
		w.passAfter(time.Hour)
		wantEqual(t, "emails with the new time", w.outcomes(b.ID, store.MailMoved, "sent"), 1)
	})
}

func TestAFurtherMoveWhileTheEmailWaits(t *testing.T) {
	// R-Q5S9-BFIP
	for name, status := range map[string]int{"after an outage": 503, "refused for what it is": 400} {
		t.Run(name, func(t *testing.T) {
			w, b := aCall(t)
			w.google.fail(opSend, status)
			for _, start := range []time.Time{hourAfter(5), hourAfter(6), hourAfter(7)} {
				w.google.move(b.ID, start)
				w.pass()
				w.passAfter(calls.MoveAfter)
				w.wantStart("after the wait", b, start)
			}
			if !slices.Contains(w.finished("failed"), store.MailMoved) {
				t.Fatal("no email waits")
			}
			w.google.on(opSend, nil)
			w.passAfter(time.Hour)
			w.wantSent(0, w.built(store.MailMoved, w.booking(b.ID)))
			w.passAfter(time.Hour)
			wantEqual(t, "emails", len(w.google.messages()), 1)
		})
	}
}

func TestAFurtherMoveWhileTheEmailIsOnItsWay(t *testing.T) {
	// R-Q3CG-JW1B R-Q5S9-BFIP
	// received returns the emails to b's address, in the order they were sent.
	received := func(w *world, b store.Booking) []string {
		return slices.DeleteFunc(w.google.messages(), func(m string) bool { return addressee(w.t, m) != b.Email })
	}
	t.Run("to Gmail", func(t *testing.T) {
		w, b := aCall(t)
		w.open(hourAfter(8))
		w.google.fail(opSend, 503)
		w.google.move(b.ID, hourAfter(5))
		w.pass()
		w.passAfter(calls.MoveAfter)
		w.google.move(b.ID, hourAfter(6))
		w.pass()
		w.clock.advance(calls.MoveAfter)
		sending := w.google.hold(t, opSend)
		_, err := w.request(hourAfter(8), "eve@example.com", "") // which prompts the errands
		w.must(err)
		sending.wait(t)
		first := w.built(store.MailMoved, w.booking(b.ID))

		asking := w.google.hold(t, opGet)
		w.begin()
		asking.wait(t)
		asking.release()
		for range 50 { // which gives a pass that does not wait time to go on
			w.open(hourAfter(9))
		}
		w.wantStart("while the email is on its way", b, hourAfter(5))
		sending.release()
		w.passed()
		w.wantStart("once it was sent", b, hourAfter(6))
		wantEqual(t, "the visitor's emails", received(w, b), []string{first, w.built(store.MailMoved, w.booking(b.ID))})
	})
	t.Run("out of the store", func(t *testing.T) {
		w, b := aCall(t)
		w.google.move(b.ID, hourAfter(5))
		w.pass()
		w.must(w.db.Write(t.Context(), execAll("CREATE TRIGGER keep BEFORE DELETE ON mails BEGIN SELECT RAISE(ABORT, 'kept'); END")))
		w.passAfter(calls.MoveAfter)
		first := w.built(store.MailMoved, w.booking(b.ID))
		wantEqual(t, "the visitor's emails", received(w, b), []string{first})
		w.google.move(b.ID, hourAfter(6))
		w.pass()
		w.must(w.db.Write(t.Context(), execAll("DROP TRIGGER keep")))
		w.passAfter(calls.MoveAfter)
		w.wantStart("after the wait", b, hourAfter(6))
		wantEqual(t, "the visitor's emails", received(w, b), []string{first, w.built(store.MailMoved, w.booking(b.ID))})
	})
}
