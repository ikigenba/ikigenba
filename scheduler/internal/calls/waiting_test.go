package calls_test

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// unsent is a call whose scheduled email waits and is due, and so is the owner's.
func (w *world) unsent(start time.Time, email string) store.Booking {
	w.t.Helper()
	b := w.held(start, email)
	_, err := w.store.Mark(w.t.Context(), b.ID)
	w.must(err)
	b, err = w.store.Schedule(w.t.Context(), b.ID, "", false)
	w.must(err)
	w.google.put(b.ID, start, start.Add(time.Hour))
	w.clock.advance(2 * time.Minute)
	return b
}

// settled is a call none of whose emails wait.
func (w *world) settled(start time.Time, email string) store.Booking {
	w.t.Helper()
	b := w.scheduled(start, email)
	w.drain()
	return b
}

// causes are the ways an email of each kind that can wait comes to be due, its
// booking being of one address and of an hour on thursday.
var causes = map[string]func(w *world) store.Booking{
	store.MailConfirm:        func(w *world) store.Booking { return w.held(thursday, "dana@example.com") },
	store.MailScheduled:      func(w *world) store.Booking { return w.unsent(thursday, "dana@example.com") },
	store.MailOwnerScheduled: func(w *world) store.Booking { return w.unsent(thursday, "dana@example.com") },
	store.MailAlready: func(w *world) store.Booking {
		b := w.settled(thursday, "dana@example.com")
		w.asksAgain(b)
		return b
	},
	store.MailReminder: func(w *world) store.Booking {
		b := w.settled(thursday, "dana@example.com")
		w.clock.set(hourAfter(-20))
		return b
	},
	store.MailMoved: func(w *world) store.Booking {
		return w.follows(w.settled(thursday, "dana@example.com"), hourAfter(3))
	},
	store.MailCancelled:      aCancelledCall,
	store.MailOwnerCancelled: aCancelledCall,
}

func aCancelledCall(w *world) store.Booking {
	b := w.settled(thursday, "dana@example.com")
	w.cancelled(b)
	return b
}

func TestAWaitingEmailIsTriedAgain(t *testing.T) {
	// R-M33H-EAAE
	for kind, cause := range causes {
		for name, failure := range map[string]verdict{
			"refuses it for what it is": {status: 400}, "fails": {status: 503}, "gives no answer": {lost: true},
		} {
			if kind != store.MailMoved && failure.status != 503 {
				continue // one kind shows that every failure counts alike
			}
			t.Run(kind+" when Gmail "+name, func(t *testing.T) {
				w := newWorld(t)
				to := cause(w).Email
				if kind == store.MailOwnerScheduled || kind == store.MailOwnerCancelled {
					to = w.settings.OwnerEmail
				}
				tries := func() int {
					n := 0
					for _, r := range w.google.log(opSend) {
						if addressee(t, message(r.body)) == to {
							n++
						}
					}
					return n
				}
				others := func() []string {
					return slices.DeleteFunc(w.google.recipients(t), func(address string) bool { return address == to })
				}
				w.sentTo(to, failure)
				w.start()
				wantEqual(t, "tries", tries(), 1)
				sent := others()
				delays := []time.Duration{2, 4, 8, 16, 32, 60, 60}
				if kind == store.MailConfirm {
					delays = delays[:5] // after which its hold ends
				}
				if kind == store.MailScheduled {
					delays = delays[1:] // since it waits only after it failed once
				}
				for n, minutes := range delays {
					w.clock.advance(minutes*time.Minute - time.Second)
					w.restart()
					wantEqual(t, "tries before the delay is over", tries(), n+1)
					w.clock.advance(time.Second)
					other := string(rune('a'+n)) + "@example.com"
					w.held(hourAfter(20+n), other)
					if n == len(delays)-1 {
						w.google.on(opSend, nil)
					}
					w.pass()
					wantEqual(t, "tries after it", tries(), n+2)
					sent = append(sent, other)
					wantEqual(t, "the other emails sent", others(), sent)
				}
				for range 2 {
					w.clock.advance(time.Hour)
					w.pass()
				}
				wantEqual(t, "tries once it was sent", tries(), len(delays)+1)
			})
		}
	}
	t.Run("every hour until the call, however often it failed", func(t *testing.T) {
		w := newWorld(t)
		b := w.unsent(thursday, "dana@example.com")
		tries := 0
		w.google.on(opSend, func(_ context.Context, r request) verdict {
			if addressee(t, message(r.body)) != b.Email {
				return verdict{}
			}
			if tries++; tries > 200 {
				return verdict{} // or a pass that never lets it wait would not end
			}
			return verdict{status: 503}
		})
		w.start()
		for want := 1; ; want++ {
			if tries != want {
				t.Fatalf("%v before the call: %d tries, want %d", b.Start.Sub(w.clock.Now()), tries, want)
			}
			if !w.clock.Now().Before(b.Start.Add(-time.Hour)) {
				break
			}
			w.passAfter(time.Hour)
		}
	})
}

// loses has an email of that kind wait and then lose its point, and checks that
// it is dropped unsent.
func loses(t *testing.T, kind string, lose func(w *world, b store.Booking)) {
	t.Helper()
	w := newWorld(t)
	w.losing(kind, causes[kind](w), lose)
}

func (w *world) losing(kind string, b store.Booking, lose func(w *world, b store.Booking)) {
	w.t.Helper()
	w.google.fail(opSend, 503)
	w.start()
	if !slices.Contains(w.finished("failed"), kind) {
		w.t.Fatal("the email does not wait")
	}
	before := w.clock.Now()
	lose(w, b)
	if w.clock.Now().Equal(before) {
		w.clock.advance(time.Hour) // when the email is due again
	}
	w.google.on(opSend, nil)
	w.pass()
	for _, e := range w.recorded("mail.finished") {
		if e.Attrs["booking"] == b.ID && e.Attrs["kind"] == kind && e.Attrs["result"] == "sent" {
			w.t.Error("the email was sent")
		}
	}
	w.clock.advance(time.Hour)
	wantEqual(w.t, "emails that wait", w.drain(), []string{})
}

func TestWaitingEmailsOnceTheHourHasBegun(t *testing.T) {
	// R-M4BD-S213
	for kind := range causes {
		t.Run(kind, func(t *testing.T) {
			loses(t, kind, func(w *world, b store.Booking) { w.clock.set(b.Start) })
		})
	}
}

func TestAWaitingConfirmEmailOnceTheHoldHasEnded(t *testing.T) {
	// R-M5JA-5TRS
	for name, end := range map[string]func(w *world, b store.Booking){
		"by the clock": func(w *world, _ store.Booking) { w.clock.advance(store.HoldFor) },
		"given up": func(w *world, b store.Booking) {
			_, err := w.store.Cancel(w.t.Context(), b.ID, false)
			w.must(err)
		},
		"corrected": func(w *world, b store.Booking) {
			w.open(hourAfter(1))
			r := ask(hourAfter(1), "dora@example.com")
			r.Fix = b.Fix
			_, err := w.store.Hold(w.t.Context(), r)
			w.must(err)
		},
		"its hour taken": func(w *world, b store.Booking) {
			_, err := w.store.MarkTaken(w.t.Context(), b.ID)
			w.must(err)
		},
		"as a call": func(w *world, b store.Booking) {
			_, err := w.store.Schedule(w.t.Context(), b.ID, "", true)
			w.must(err)
		},
	} {
		t.Run(name, func(t *testing.T) { loses(t, store.MailConfirm, end) })
	}
}

func TestWaitingEmailsOfACancelledCall(t *testing.T) {
	// R-M6R6-JLIH
	for _, kind := range []string{store.MailScheduled, store.MailMoved, store.MailAlready, store.MailReminder} {
		for who, byOwner := range map[string]bool{"the owner": true, "the visitor": false} {
			t.Run(kind+" when "+who+" cancelled it", func(t *testing.T) {
				loses(t, kind, func(w *world, b store.Booking) {
					_, err := w.store.Cancel(w.t.Context(), b.ID, byOwner)
					w.must(err)
				})
			})
		}
	}
}

func TestAWaitingReminderOnceTheCallIsToday(t *testing.T) {
	// R-M7Z2-XD96
	// At the first midnight it is still the day before in the owner's zone, and at
	// the second in UTC as well.
	for zone, midnight := range map[string]time.Time{
		"America/New_York": newYorkMidnight, "Europe/Berlin": time.Date(2027, 1, 6, 23, 0, 0, 0, time.UTC),
	} {
		t.Run(zone, func(t *testing.T) {
			w := newWorld(t)
			w.zone = zone
			w.losing(store.MailReminder, causes[store.MailReminder](w), func(w *world, _ store.Booking) { w.clock.set(midnight) })
		})
	}
}

func TestAWaitingEmailOfAnUnknownKind(t *testing.T) {
	// R-M96Z-B4ZV
	w := newWorld(t)
	b := w.settled(thursday, "dana@example.com")
	w.must(w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO mails (kind, booking, attempts, due) VALUES ('owner-moved', ?, 0, ?), ('of-a-later-release', ?, 3, ?)",
			b.ID, w.clock.Now().UnixMilli(), b.ID, w.clock.Now().UnixMilli())
		return err
	}))
	w.start()
	w.clock.advance(time.Hour)
	wantEqual(t, "emails that wait", w.drain(), []string{})
	wantEqual(t, "tries", w.tries(), 0)
}

func TestOneReminderForEachStart(t *testing.T) {
	// R-MAEV-OWQK
	t.Run("a day before", func(t *testing.T) {
		w := newWorld(t)
		b := w.settled(thursday, "dana@example.com")
		w.clock.set(thursday.Add(-calls.RemindBefore - time.Second))
		w.start()
		w.wantSent(0)
		w.clock.advance(time.Second)
		w.pass()
		want := w.built(store.MailReminder, b)
		w.wantSent(0, want)
		w.pass()
		w.clock.advance(time.Hour)
		w.restart()
		w.wantSent(0, want)
	})
	for name, c := range map[string]struct {
		zone string
		now  time.Time
		want []string
	}{
		"the evening before":     {"America/New_York", newYorkMidnight.Add(-time.Minute), []string{store.MailReminder}},
		"on the day of the call": {"America/New_York", newYorkMidnight, []string{}},
		// It is the day of the call in the owner's zone already.
		"the evening before, west of the owner": {"America/Los_Angeles", newYorkMidnight.Add(90 * time.Minute), []string{store.MailReminder}},
	} {
		t.Run("found "+name, func(t *testing.T) {
			w := newWorld(t)
			w.zone = c.zone
			w.settled(thursday, "dana@example.com")
			w.clock.set(c.now)
			w.start()
			wantEqual(t, "emails", w.finished("sent"), c.want)
		})
	}

	// Each call has an email of that kind wait on the day before.
	for kind, c := range map[string]struct {
		cause func(w *world)
		also  []string // sent with it
	}{
		store.MailScheduled: {func(w *world) {
			w.unsent(thursday, "dana@example.com")
			w.clock.set(hourAfter(-20))
		}, []string{store.MailOwnerScheduled}},
		store.MailMoved: {func(w *world) {
			b := w.settled(thursday, "dana@example.com")
			w.clock.set(hourAfter(-20))
			w.follows(b, hourAfter(2))
		}, nil},
	} {
		first := append(slices.Clone(c.also), kind) // tried less, the others are due sooner
		for name, failure := range map[string]struct {
			verdict
			want [][]string // what each pass sends once Gmail takes emails
		}{
			"fails":                     {verdict{status: 503}, [][]string{{}, first, {store.MailReminder}, {}}},
			"gives no answer":           {verdict{lost: true}, [][]string{{}, first, {store.MailReminder}, {}}},
			"refuses it for what it is": {verdict{status: 400}, [][]string{{store.MailReminder}, c.also, {}}},
		} {
			t.Run("while the "+kind+" email waits as Gmail "+name, func(t *testing.T) {
				w := newWorld(t)
				c.cause(w)
				w.google.on(opSend, func(context.Context, request) verdict { return failure.verdict })
				w.start()
				w.google.on(opSend, nil)
				for n, want := range failure.want {
					before := len(w.finished("sent"))
					w.pass()
					if got := w.finished("sent")[before:]; !slices.Equal(got, want) {
						t.Errorf("pass %d sent %v, want %v", n+1, got, want)
					}
					w.clock.advance(time.Hour)
				}
			})
		}
	}
	t.Run("while the scheduled email waits that was refused before an outage", func(t *testing.T) {
		w := newWorld(t)
		b := w.unsent(thursday, "dana@example.com")
		w.sentTo(b.Email, verdict{status: 400})
		w.start()
		w.sentTo(b.Email, verdict{status: 503})
		w.passAfter(time.Hour)
		w.google.on(opSend, nil)
		w.clock.set(hourAfter(-20))
		w.pass()
		if !slices.Contains(w.finished("sent"), store.MailReminder) {
			t.Error("no reminder was sent")
		}
	})

	// Of a scheduled email and one with a new time, both waiting, one was refused.
	for name, answers := range map[string]struct{ scheduled, moved verdict }{
		"the scheduled email was refused and the one with a new time failed": {verdict{status: 400}, verdict{status: 503}},
		"the scheduled email failed and the one with a new time was refused": {verdict{status: 503}, verdict{status: 400}},
	} {
		t.Run("while both wait, as "+name, func(t *testing.T) {
			w := newWorld(t)
			b := w.unsent(thursday, "dana@example.com")
			w.clock.set(thursday.Add(-calls.RemindBefore - time.Minute))
			w.sentTo(b.Email, answers.scheduled)
			w.start()
			w.follows(b, hourAfter(-2)) // which is less than a day ahead
			w.sentTo(b.Email, answers.moved)
			w.passAfter(time.Minute)
			w.passAfter(time.Minute)
			// Neither was due again yet.
			wantEqual(t, "emails that failed", w.finished("failed"), []string{store.MailScheduled, store.MailMoved})
			w.google.on(opSend, nil)
			before := len(w.finished("sent"))
			w.passAfter(time.Hour)
			sent := w.finished("sent")[before:]
			slices.Sort(sent)
			wantEqual(t, "emails sent first", sent, []string{store.MailMoved, store.MailScheduled})
			w.pass()
			wantEqual(t, "emails sent then", w.finished("sent")[before+2:], []string{store.MailReminder})
		})
	}

	// No other email holds it back.
	for name, cause := range map[string]func(w *world, b store.Booking) (id, kind string){
		"the scheduled email sent again": func(w *world, b store.Booking) (id, kind string) {
			w.asksAgain(b)
			return b.ID, store.MailAlready
		},
		"another call's scheduled email": func(w *world, _ store.Booking) (id, kind string) {
			return w.unsent(hourAfter(48), "eve@example.com").ID, store.MailScheduled
		},
	} {
		t.Run("while "+name+" waits", func(t *testing.T) {
			w := newWorld(t)
			b := w.settled(thursday, "dana@example.com")
			id, kind := cause(w, b)
			w.google.fail(opSend, 503)
			w.start()
			wantEqual(t, "tried and waiting", w.outcomes(id, kind, "failed"), 1)
			w.clock.set(hourAfter(-20))
			w.pass()
			wantEqual(t, "reminders tried", w.outcomes(b.ID, store.MailReminder, "failed"), 1)
		})
	}
	t.Run("while the owner's notice waits", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "dana@example.com")
		w.google.fail(opSend, 503)
		w.start()
		wantEqual(t, "tried and waiting", w.outcomes(b.ID, store.MailOwnerScheduled, "failed"), 1)
		w.clock.set(hourAfter(-20))
		w.pass()
		wantEqual(t, "reminders tried", w.outcomes(b.ID, store.MailReminder, "failed"), 1)
	})

	reminded := func(t *testing.T) (*world, store.Booking) {
		t.Helper()
		w := newWorld(t)
		b := w.settled(thursday, "dana@example.com")
		w.clock.set(hourAfter(-20))
		w.start()
		wantEqual(t, "emails for the first start", w.finished("sent"), []string{store.MailReminder})
		return w, b
	}
	t.Run("a start a day later", func(t *testing.T) {
		w, b := reminded(t)
		b = w.follows(b, hourAfter(26))
		w.pass()
		w.wantSent(1, w.built(store.MailMoved, b))
		w.clock.set(b.Start.Add(-calls.RemindBefore - time.Second))
		w.pass()
		n := len(w.google.messages())
		wantEqual(t, "emails until a day before", n, 2)
		w.passAfter(time.Second)
		want := w.built(store.MailReminder, b)
		w.wantSent(n, want)
		w.passAfter(time.Minute)
		w.restart()
		w.wantSent(n, want)
	})
	t.Run("another start tomorrow, and then the first again", func(t *testing.T) {
		w, b := reminded(t)
		for n, start := range []time.Time{hourAfter(2), thursday} {
			b = w.follows(b, start)
			for range 3 {
				w.pass()
			}
			wantEqual(t, "emails for a new start", w.finished("sent")[1+2*n:], []string{store.MailMoved, store.MailReminder})
		}
	})
	t.Run("a new start while the reminder for the old waits", func(t *testing.T) {
		w := newWorld(t)
		b := w.settled(thursday, "dana@example.com")
		w.clock.set(hourAfter(-20))
		w.google.fail(opSend, 503)
		w.start()
		wantEqual(t, "emails that failed", w.finished("failed"), []string{store.MailReminder})
		w.google.on(opSend, nil)
		w.follows(b, hourAfter(2))
		for range 3 {
			w.passAfter(time.Hour)
		}
		wantEqual(t, "emails", w.finished("sent"), []string{store.MailMoved, store.MailReminder})
	})
	t.Run("a new start after the email shortly before the old", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.soon(thursday)
		w.run()
		w.follows(w.on(thursday), hourAfter(24))
		w.pass()
		w.clock.set(thursday)
		w.pass()
		w.pass()
		wantEqual(t, "emails", w.finished("sent"), []string{store.MailStarting, store.MailMoved, store.MailReminder})
	})
	t.Run("a new start while the email shortly before the old is sent", func(t *testing.T) {
		w, b, finish := startingMeanwhile(t, hourAfter(24), verdict{status: 503})
		finish()
		w.google.on(opSend, nil)
		w.clock.set(b.Start.Add(-calls.RemindBefore))
		w.pass()
		w.pass()
		wantEqual(t, "emails", w.finished("sent"), []string{store.MailStarting, store.MailMoved, store.MailReminder})
	})
}

// outcomes is how many attempts at an email of that kind for a booking ended so.
func (w *world) outcomes(id, kind, result string) int {
	w.t.Helper()
	n := 0
	for _, e := range w.recorded(trail.MailFinished) {
		if e.Attrs["booking"] == id && e.Attrs["kind"] == kind && e.Attrs["result"] == result {
			n++
		}
	}
	return n
}

// startingMeanwhile has a call follow its event to another start while Gmail is
// taking the email shortly before the old one, and answers the email with the new
// time so. finish has Gmail take the first.
func startingMeanwhile(t *testing.T, start time.Time, moved verdict) (w *world, b store.Booking, finish func()) {
	t.Helper()
	w, b = aCall(t)
	w.clock.set(thursday.Add(-store.StartingBefore))
	gate := newGate(t)
	var sends atomic.Int64
	w.google.on(opSend, func(context.Context, request) verdict {
		if sends.Add(1) > 1 {
			return moved
		}
		gate.arrived <- struct{}{}
		<-gate.open
		return verdict{}
	})
	w.beginRun()
	gate.wait(t)
	w.google.move(b.ID, start)
	w.pass()
	w.wantStart("while the email is sent", b, start)
	return w, w.booking(b.ID), func() {
		gate.release()
		w.ran()
	}
}

// on is the booking that has the hour from start.
func (w *world) on(start time.Time) store.Booking {
	w.t.Helper()
	hours, err := w.store.Hours(w.t.Context(), start)
	w.must(err)
	if len(hours) == 0 || !hours[0].Start.Equal(start) || hours[0].Booking == nil {
		w.t.Fatalf("nobody has the hour from %v", start)
	}
	return *hours[0].Booking
}

// received returns the emails sent to that address.
func (w *world) received(address string) []string {
	w.t.Helper()
	return slices.DeleteFunc(w.google.messages(), func(raw string) bool { return addressee(w.t, raw) != address })
}

func TestOneStartingEmailForEachStart(t *testing.T) {
	// R-MBMS-2OH9
	// brings checks that the call's email goes out within a minute after the
	// moment before its start, once, and not before.
	brings := func(w *world, b store.Booking) {
		w.t.Helper()
		before := len(w.received(b.Email))
		w.clock.set(b.Start.Add(-store.StartingBefore - time.Second))
		w.run()
		wantEqual(w.t, "sent before the moment", len(w.received(b.Email)), before)
		w.clock.advance(calls.StartingEvery)
		w.run()
		want := []string{w.built(store.MailStarting, w.booking(b.ID))}
		wantEqual(w.t, "sent after it", w.received(b.Email)[before:], want)
		w.clock.advance(calls.StartingEvery)
		w.run()
		w.restart()
		wantEqual(w.t, "sent in the end", w.received(b.Email)[before:], want)
	}
	for name, prepare := range map[string]func(w *world, b store.Booking){
		"a call": func(*world, store.Booking) {},
		"a call an earlier release scheduled": func(w *world, _ store.Booking) {
			w.must(w.db.Write(w.t.Context(), execAll("UPDATE bookings SET confirmed = NULL")))
		},
		"a call whose event is an all-day one":    func(w *world, b store.Booking) { w.google.allDay(b.ID, hourAfter(24)) },
		"a call whose other emails Gmail refuses": func(w *world, _ store.Booking) { w.google.fail(opSend, 400) },
		"a call whose other emails fail":          func(w *world, _ store.Booking) { w.google.fail(opSend, 503) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			b := w.unsent(thursday, "dana@example.com")
			prepare(w, b)
			w.start()
			w.pass()
			w.google.on(opSend, nil)
			brings(w, b)
		})
	}
	t.Run("a call just after one whose email Gmail refuses", func(t *testing.T) {
		w := newWorld(t)
		first := w.settled(thursday, "eve@example.com")
		b := w.follows(w.settled(hourAfter(1), "dana@example.com"), thursday.Add(5*time.Minute))
		w.sentTo(first.Email, verdict{status: 400})
		w.start()
		brings(w, b)
		if w.outcomes(first.ID, store.MailStarting, "failed") == 0 {
			t.Error("the first call's email was not refused")
		}
	})
	t.Run("a restart while it is sent", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday)
		// Gmail has taken the email when the stop begins, and answers after that.
		gate := newGate(t)
		w.google.on(opSend, func(context.Context, request) verdict { return verdict{late: gate} })
		w.engine.Start(context.Background())
		gate.wait(t)
		w.passed()
		stopped := stop(context.Background(), t, w.engine)
		gate.release()
		receive(t, stopped, "Stop")
		w.ran()
		w.engine = w.newEngine()
		w.start()
		wantEqual(t, "sent", w.google.recipients(t), []string{"a@example.com"})
	})
	t.Run("cancelled calls", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		var starts []time.Time
		for n, cancel := range slices.Sorted(maps.Keys(cancels)) {
			cancels[cancel](w, w.scheduled(hourAfter(n), "a@example.com"))
			w.pass()
			starts = append(starts, hourAfter(n))
		}
		w.drain()
		for _, start := range starts {
			before := w.tries()
			w.clock.set(start.Add(-store.StartingBefore))
			w.run()
			wantEqual(t, "tried for a cancelled call", w.tries(), before)
		}
	})
	for late, want := range map[time.Duration][]string{-time.Second: {store.MailStarting}, time.Second: {}} {
		t.Run("confirmed "+late.String()+" after the moment", func(t *testing.T) {
			w := newWorldWith(t, 0)
			w.clock.set(thursday.Add(late - store.StartingBefore))
			b := w.held(thursday, "a@example.com")
			w.drain()
			w.start()
			w.confirm(b)
			w.google.awaitSent(t, 2) // the scheduled email and the owner's
			w.pass()
			for range 3 {
				w.clock.advance(calls.StartingEvery)
				w.run()
			}
			wantEqual(t, "sent after those two", w.finished("sent")[2:], want)
		})
	}

	t.Run("a start followed before the moment", func(t *testing.T) {
		w, b := aCall(t)
		b = w.follows(b, hourAfter(3))
		w.pass()
		n := len(w.received(b.Email))
		w.clock.set(thursday.Add(-store.StartingBefore))
		w.run()
		wantEqual(t, "sent for the start it had", len(w.received(b.Email)), n)
		brings(w, b)
	})
	t.Run("a start followed after the email for the one before", func(t *testing.T) {
		w, b := aCall(t)
		brings(w, b)
		for _, start := range []time.Time{hourAfter(3), hourAfter(5)} {
			b = w.follows(b, start)
			w.pass()
			brings(w, b)
		}
	})
	t.Run("a start followed later than its moment", func(t *testing.T) {
		w := newWorldWith(t, 0)
		// Confirmed in time for its own start, but not for the one it is given.
		w.clock.set(thursday.Add(-20 * time.Minute))
		b := w.settled(thursday, "dana@example.com")
		w.start()
		w.google.move(b.ID, thursday.Add(-10*time.Minute))
		w.passAfter(time.Minute)
		w.wantStart("after the move", b, thursday.Add(-10*time.Minute))
		n := len(w.google.messages())
		w.clock.advance(calls.StartingEvery)
		w.run()
		want := w.built(store.MailStarting, w.booking(b.ID))
		w.wantSent(n, want)
		w.clock.advance(calls.StartingEvery)
		w.run()
		w.wantSent(n, want)
	})
	t.Run("a start followed while the email for the one before is sent", func(t *testing.T) {
		w, b, finish := startingMeanwhile(t, hourAfter(3), verdict{})
		finish()
		brings(w, b)
	})
}

func TestAStartingEmailThatMayHaveGoneOut(t *testing.T) {
	// R-MCUO-GG7Y
	lost, unsent := verdict{lost: true}, verdict{status: 503}
	t.Run("its answer lost", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.soon(thursday)
		w.answering(unsent, lost, unsent, unsent, lost)
		for range 8 {
			w.run()
		}
		w.restart()
		wantEqual(t, "tried", w.tries(), 5)
		wantEqual(t, "sent", len(w.google.messages()), 2)

		// Another start has two of its own.
		b := w.follows(w.on(thursday), hourAfter(3))
		w.pass()
		tried, sent := w.tries(), len(w.google.messages())
		w.clock.set(b.Start.Add(-store.StartingBefore))
		w.answering(lost, unsent, lost)
		for range 5 {
			w.run()
		}
		wantEqual(t, "tried for another start", w.tries()-tried, 3)
		wantEqual(t, "sent for another start", len(w.google.messages())-sent, 2)
	})
	t.Run("its answer lost just before the call", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.soon(thursday)
		w.clock.set(thursday.Add(-time.Second))
		w.answering(lost)
		w.run()
		w.clock.set(thursday)
		w.run()
		wantEqual(t, "tried", w.tries(), 1)
	})
	t.Run("the scheduler crashed", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday)
		// Gmail takes the email, and from then on the scheduler records nothing.
		w.google.on(opSend, func(context.Context, request) verdict {
			w.db.SetFailing(true)
			return verdict{}
		})
		for _, want := range []int{1, 2, 2} {
			w.start()
			w.engine.Stop(over())
			w.db.SetFailing(false)
			w.engine = w.newEngine()
			wantEqual(t, "sent", len(w.google.messages()), want)
		}
	})
}

func TestWhatAStartingEmailMakesNeedless(t *testing.T) {
	// R-ME2K-U7YN
	// In New York, the visitor's zone, this call is just after midnight, so that
	// its reminder still has a point 15 minutes before.
	early := newYorkMidnight.Add(5 * time.Minute)
	for kind, cause := range map[string]func(w *world){
		store.MailScheduled: func(w *world) { w.unsent(early, "a@example.com") },
		store.MailMoved:     func(w *world) { w.follows(w.settled(thursday, "a@example.com"), early) },
		store.MailReminder: func(w *world) {
			w.settled(early, "a@example.com")
			w.clock.set(early.Add(-20 * time.Hour))
		},
	} {
		for _, first := range []bool{true, false} {
			name := kind + " that waits, with it sent"
			if !first {
				name = kind + " that waits, without it"
			}
			t.Run(name, func(t *testing.T) {
				w := newWorld(t)
				cause(w)
				w.google.fail(opSend, 503)
				w.start()
				if !slices.Contains(w.finished("failed"), kind) {
					t.Fatal("the email does not wait")
				}
				w.google.on(opSend, nil)
				w.clock.set(early.Add(-10 * time.Minute))
				if first {
					w.run()
				}
				w.pass()
				w.passAfter(9 * time.Minute)
				sent := w.finished("sent")
				wantEqual(t, "the email before the call sent", slices.Contains(sent, store.MailStarting), first)
				wantEqual(t, "the other sent", slices.Contains(sent, kind), !first)
			})
		}
	}
	t.Run("one that waits when the store failed to note it", func(t *testing.T) {
		w := newWorld(t)
		w.unsent(thursday, "a@example.com")
		w.google.fail(opSend, 503)
		w.start()
		w.clock.set(thursday.Add(-store.StartingBefore))
		w.google.on(opSend, func(context.Context, request) verdict {
			w.db.SetFailing(true)
			return verdict{}
		})
		w.run()
		w.db.SetFailing(false)
		w.google.on(opSend, nil)
		w.pass()
		wantEqual(t, "sent", w.finished("sent"), []string{store.MailStarting, store.MailOwnerScheduled})
	})
	t.Run("a reminder not yet due", func(t *testing.T) {
		for _, first := range []bool{true, false} {
			w := newWorld(t)
			w.start()
			w.soon(early)
			want := []string{store.MailReminder}
			if first {
				w.run()
				want = []string{store.MailStarting}
			}
			w.pass()
			w.pass()
			wantEqual(t, "sent", w.finished("sent"), want)
		}
	})
}

func TestTheMarkOfACallNotTold(t *testing.T) {
	// R-MFAH-7ZPC
	// Only the scheduled email or one with a new time, refused for what it is,
	// sets the mark, also after it failed otherwise.
	for kind, cause := range map[string]func(w *world, b store.Booking){
		store.MailScheduled:      func(*world, store.Booking) {},
		store.MailOwnerScheduled: func(*world, store.Booking) {},
		store.MailAlready: func(w *world, b store.Booking) {
			w.drain()
			w.asksAgain(b)
		},
		store.MailReminder: func(w *world, _ store.Booking) {
			w.drain()
			w.clock.set(hourAfter(-20))
		},
		store.MailStarting: func(w *world, _ store.Booking) {
			w.drain()
			w.clock.set(thursday.Add(-store.StartingBefore))
		},
		store.MailMoved: func(w *world, b store.Booking) {
			w.drain()
			w.follows(b, hourAfter(3))
		},
	} {
		marks := kind == store.MailScheduled || kind == store.MailMoved
		for name, failure := range map[string]verdict{
			"refused for what it is": {status: 400}, "failing": {status: 503}, "without an answer": {lost: true},
			"with the scheduler refused": {status: 403},
		} {
			t.Run("the "+kind+" email "+name, func(t *testing.T) {
				w := newWorld(t)
				before := w.unsent(hourAfter(1), "ann@example.com")
				b := w.unsent(thursday, "dana@example.com")
				after := w.unsent(hourAfter(2), "eve@example.com")
				cause(w, b)
				to := b.Email
				if kind == store.MailOwnerScheduled {
					to = w.settings.OwnerEmail
				}
				w.sentTo(to, failure)
				w.start()
				wantEqual(t, "not sent", w.booking(b.ID).NotSent, marks && failure.status == 400)
				w.sentTo(to, verdict{status: 400})
				w.passAfter(4 * time.Minute)
				w.run()
				if !slices.Contains(w.finished("failed"), kind) {
					t.Fatal("the email was not refused")
				}
				wantEqual(t, "not sent once refused", w.booking(b.ID).NotSent, marks)
				for _, other := range []store.Booking{before, after} { // whose emails Gmail takes
					wantEqual(t, "not sent of another call", w.booking(other.ID).NotSent, false)
				}
			})
		}
	}

	t.Run("a reminder dropped unsent", func(t *testing.T) {
		w := newWorld(t)
		b := w.unsent(thursday, "dana@example.com")
		w.google.fail(opSend, 400)
		w.start()
		w.clock.set(hourAfter(-20))
		w.google.fail(opSend, 503)
		w.pass()
		w.clock.set(newYorkMidnight)
		w.pass()
		wantEqual(t, "reminders dropped", w.outcomes(b.ID, store.MailReminder, "dropped"), 1)
		wantEqual(t, "not sent", w.booking(b.ID).NotSent, true)
	})
	t.Run("the owner's notice sent after the refusal", func(t *testing.T) {
		w := newWorld(t)
		b := w.unsent(thursday, "dana@example.com")
		w.google.fail(opSend, 400)
		w.start()
		wantEqual(t, "not sent", w.booking(b.ID).NotSent, true)
		w.google.on(opSend, nil)
		w.passAfter(2 * time.Minute) // when only the notice is due again
		wantEqual(t, "emails sent", w.finished("sent"), []string{store.MailOwnerScheduled})
		wantEqual(t, "not sent after it", w.booking(b.ID).NotSent, true)
	})
	t.Run("the email shortly before the start it had", func(t *testing.T) {
		w, b, finish := startingMeanwhile(t, hourAfter(3), verdict{status: 400})
		wantEqual(t, "not sent of the new time", b.NotSent, true)
		finish()
		wantEqual(t, "emails sent", w.finished("sent"), []string{store.MailStarting})
		wantEqual(t, "not sent after it", w.booking(b.ID).NotSent, true)
	})

	// Each has Gmail answer so to the next email of that kind, and to no other.
	again := func(w *world, b store.Booking, answer verdict) {
		w.sentTo(b.Email, answer)
		w.passAfter(time.Hour)
	}
	tries := map[string]func(w *world, b store.Booking, answer verdict){
		store.MailScheduled: again,
		store.MailMoved:     again,
		store.MailAlready: func(w *world, b store.Booking, answer verdict) {
			w.sentTo(b.Email, answer)
			w.asksAgain(b)
			w.pass()
		},
		store.MailReminder: func(w *world, b store.Booking, answer verdict) {
			w.clock.set(hourAfter(-20))
			w.pass() // which has it refused as well, and due before the other
			w.sentTo(b.Email, answer)
			w.passAfter(2 * time.Minute)
		},
		store.MailStarting: func(w *world, b store.Booking, answer verdict) {
			w.sentTo(b.Email, answer)
			w.clock.set(b.Start.Add(-store.StartingBefore))
			w.run()
		},
	}
	for refused, others := range map[string][]string{
		store.MailScheduled: {store.MailOwnerScheduled}, // sent meanwhile
		store.MailMoved:     {},
	} {
		for kind, try := range tries {
			switch {
			case refused == store.MailMoved && kind == store.MailScheduled:
				continue // it was sent before the move
			case refused == store.MailScheduled && kind == store.MailMoved:
				try = func(w *world, b store.Booking, answer verdict) {
					w.sentTo(b.Email, answer)
					w.follows(b, hourAfter(3))
					w.pass()
				}
			}
			for name, answer := range map[string]verdict{
				"takes": {}, "refuses": {status: 400}, "fails at": {status: 503}, "refuses the scheduler at": {status: 403},
			} {
				t.Run("the "+refused+" email refused, once Gmail "+name+" the "+kind+" email", func(t *testing.T) {
					w := newWorld(t)
					b := causes[refused](w)
					w.sentTo(b.Email, verdict{status: 400})
					w.start()
					w.passAfter(time.Hour)
					wantEqual(t, "emails sent", w.finished("sent"), others)
					wantEqual(t, "not sent", w.booking(b.ID).NotSent, true)
					try(w, b, answer)
					want := slices.Clone(others)
					if answer == (verdict{}) {
						want = append(want, kind)
					}
					wantEqual(t, "emails sent after it", w.finished("sent"), want)
					wantEqual(t, "not sent after it", w.booking(b.ID).NotSent, answer != verdict{})
				})
			}
		}
	}
}
