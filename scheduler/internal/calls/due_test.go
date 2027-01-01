package calls_test

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// settled is a call on thursday none of whose emails wait.
func (w *world) settled() store.Booking {
	w.t.Helper()
	return w.settledAt(thursday)
}

// settledAt is a call from that start none of whose emails wait.
func (w *world) settledAt(start time.Time) store.Booking {
	w.t.Helper()
	b := w.scheduled(start, "dana@example.com")
	w.drain()
	return b
}

func TestWhomARemovalTells(t *testing.T) {
	// R-KFLJ-PZQU
	t.Parallel()
	call := func(w *world) {
		w.did(w.engine.CancelCall(w.t.Context(), w.settled().ID))
	}
	// tried ends a hold whose event a Confirm put on the calendar in vain.
	tried := func(end func(w *world, b store.Booking)) func(w *world) {
		return func(w *world) { end(w, w.triedInVain()) }
	}
	type ending struct {
		end func(w *world)
		now time.Time
		to  string
	}
	cases := map[string]ending{}
	for name, end := range map[string]func(w *world){
		"a call's": call,
		"a call's whose event the owner moved ahead": func(w *world) {
			b := w.settled()
			w.google.move(b.ID, hourAfter(-60))
			w.did(w.engine.CancelCall(w.t.Context(), b.ID))
		},
		"a call's whose event the owner moved back": func(w *world) {
			b := w.settled()
			w.google.move(b.ID, hourAfter(60))
			w.did(w.engine.CancelCall(w.t.Context(), b.ID))
		},
		"a hold's never confirmed": tried(func(w *world, _ store.Booking) { w.clock.advance(store.HoldFor) }),
		"a hold's given up":        tried(func(w *world, b store.Booking) { w.did(w.engine.CancelLink(w.t.Context(), b.Link)) }),
	} {
		cases[name+", before its hour"] = ending{end, thursday.Add(-time.Second), "all"}
		cases[name+", at its hour"] = ending{end, thursday, "none"}
		cases[name+", after its hour"] = ending{end, hourAfter(1), "none"}
	}
	eachIn(t, cases, func(t *testing.T, c ending) {
		w := newWorld(t)
		c.end(w) // while nothing runs that would remove it
		w.clock.set(c.now)
		w.start()
		asked := w.google.log(opDelete)
		if len(asked) != 1 {
			t.Fatalf("%d removals asked for, want 1", len(asked))
		}
		wantEqual(t, "whom to tell", asked[0].query["sendUpdates"], []string{c.to})
	})
}

// triedInVain is a hold whose event a Confirm left on the calendar.
func (w *world) triedInVain() store.Booking {
	w.t.Helper()
	b := w.held(thursday, "dana@example.com")
	w.google.meets(meetNone)
	_, err := w.engine.Confirm(w.t.Context(), b.Link)
	wantErr(w.t, err, calls.ErrUnavailable)
	w.google.meets(meetMade)
	wantEqual(w.t, "calendar after a try", w.google.ids(), []string{b.ID})
	return b
}

// endings are the ways a booking ends that leaves an event to take off. Each
// returns the booking and has it end at once.
var endings = map[string]func(w *world) store.Booking{
	"a call the visitor cancels": func(w *world) store.Booking {
		b := w.called(thursday, "dana@example.com")
		w.did(w.engine.CancelLink(w.t.Context(), b.Link))
		return b
	},
	"a call the owner cancels": func(w *world) store.Booking {
		b := w.called(thursday, "dana@example.com")
		w.did(w.engine.CancelCall(w.t.Context(), b.ID))
		return b
	},
	"a hold given up": func(w *world) store.Booking {
		b := w.triedInVain()
		w.did(w.engine.CancelLink(w.t.Context(), b.Link))
		return b
	},
	"a hold corrected": func(w *world) store.Booking {
		b := w.triedInVain()
		w.open(hourAfter(1))
		w.did(w.request(hourAfter(1), "dora@example.com", b.Fix))
		return b
	},
	"a hold whose time is over": func(w *world) store.Booking {
		b := w.triedInVain()
		w.clock.set(b.HoldEnds.Add(-time.Second))
		wantEqual(w.t, "calendar while it stands", w.google.ids(), []string{b.ID})
		w.clock.set(b.HoldEnds)
		return b
	},
}

func TestTheEventOfABookingThatEnded(t *testing.T) {
	// R-35QV-616Y
	t.Parallel()
	eachIn(t, endings, func(t *testing.T, end func(w *world) store.Booking) {
		w := newWorld(t)
		w.start()
		end(w)
		synctest.Wait()
		wantEqual(t, "calendar", w.google.ids(), []string{})
	})
	t.Run("a hold whose hour begins", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			w.shortNotice()
			w.start()
			w.clock.set(thursday.Add(-time.Hour))
			b := w.triedInVain()
			w.clock.set(thursday.Add(-time.Second))
			wantEqual(t, "calendar while it stands", w.google.ids(), []string{b.ID})
			w.clock.set(thursday)
			wantEqual(t, "calendar", w.google.ids(), []string{})
		})
	})

	t.Run("a hold whose second Confirm puts back what the first took off", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.waiting()
			gate := w.google.first(t, opSend, verdict{status: 400})
			first := w.pressing(b)
			gate.wait(t)
			second := w.pressing(b)
			w.google.on(opPatch, func(context.Context, request) verdict { return verdict{lost: true} })
			gate.release()
			wantErr(t, receive(t, first, "the first Confirm").err, calls.ErrUnavailable)
			wantErr(t, receive(t, second, "the second Confirm").err, calls.ErrUnavailable)
			w.google.on(opPatch, nil)
			wantEqual(t, "removals", len(w.google.log(opDelete)), 1)
			wantEqual(t, "calendar while it stands", w.google.ids(), []string{b.ID})
			w.clock.set(b.HoldEnds)
			wantEqual(t, "calendar", w.google.ids(), []string{})
		})
	})

	for how, end := range endings {
		answers := map[string]verdict{how + " while Google fails": {status: 503}}
		if how == "a call the owner cancels" { // one ending shows that every failure counts alike
			answers[how+" while Google refuses it"] = verdict{status: 400}
			answers[how+" while Google refuses the scheduler"] = verdict{status: 403}
		}
		eachIn(t, answers, func(t *testing.T, answer verdict) {
			w := newWorld(t)
			w.start()
			w.google.on(opDelete, func(context.Context, request) verdict { return answer })
			b := end(w)
			synctest.Wait()
			wantEqual(t, "tries at once", len(w.google.log(opDelete)), 1)
			delays := []time.Duration{2, 4, 8, 16, 32, 60}
			if how == "a call the owner cancels" && answer.status == 503 {
				for range 7 * 24 { // long past its hour
					delays = append(delays, 60)
				}
			}
			for n, minutes := range delays {
				w.clock.advance(minutes*time.Minute - time.Second)
				if got := len(w.google.log(opDelete)); got != n+1 {
					t.Fatalf("%d tries before delay %d is over, want %d", got, n+1, n+1)
				}
				w.clock.advance(time.Second)
				if got := len(w.google.log(opDelete)); got != n+2 {
					t.Fatalf("%d tries after delay %d, want %d", got, n+1, n+2)
				}
			}
			wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
			w.google.on(opDelete, nil)
			w.clock.advance(time.Hour)
			wantEqual(t, "calendar once Google answers", w.google.ids(), []string{})
			n := len(w.google.log(opDelete))
			w.clock.advance(24 * time.Hour)
			w.restart()
			wantEqual(t, "tries once it is gone", len(w.google.log(opDelete)), n)
		})
		t.Run(how+", at each start", func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				w.start()
				w.google.fail(opDelete, http.StatusServiceUnavailable)
				end(w)
				w.clock.advance(20 * time.Minute) // some minutes before the next try
				for range 3 {
					n := len(w.google.log(opDelete))
					w.restart()
					wantEqual(t, "tries at a start", len(w.google.log(opDelete))-n, 1)
				}
				w.google.on(opDelete, nil)
				w.restart()
				wantEqual(t, "calendar", w.google.ids(), []string{})
			})
		})
		t.Run(how+", while a stop cuts its removal off", func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				w.start()
				gate := w.google.hold(t, opDelete)
				b := end(w)
				gate.wait(t)
				w.cut()
				wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
				gate.release()
				w.start()
				wantEqual(t, "calendar after a start", w.google.ids(), []string{})
			})
		})
		t.Run(how+", its removal's answer lost", func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				w.start()
				w.google.first(t, opDelete, verdict{lost: true}).release()
				end(w)
				w.clock.advance(2 * time.Minute)
				wantEqual(t, "tries", len(w.google.log(opDelete)), 2)
				w.clock.advance(24 * time.Hour)
				wantEqual(t, "tries once Google said it is gone", len(w.google.log(opDelete)), 2)
			})
		})
	}
}

func TestACancellationStandsAtOnce(t *testing.T) {
	// R-35QV-616Y
	t.Parallel()
	eachIn(t, map[string]struct {
		book   func(w *world) store.Booking
		cancel func(w *world, b store.Booking) (store.Booking, error)
	}{
		"a call, by the visitor": {(*world).aCallToCancel, (*world).byLink},
		"a call, by the owner":   {(*world).aCallToCancel, (*world).byID},
		"a hold, by the visitor": {(*world).triedInVain, (*world).byLink},
	}, func(t *testing.T, c struct {
		book   func(w *world) store.Booking
		cancel func(w *world, b store.Booking) (store.Booking, error)
	}) {
		w := newWorld(t)
		w.start()
		b := c.book(w)
		gate := w.google.hold(t, opDelete)
		now := w.clock.Now()
		cancelled, err := c.cancel(w, b)
		w.must(err)
		wantEqual(t, "the time it took", w.clock.Now().Sub(now), 0)
		wantEqual(t, "what it returns", cancelled.State, store.Cancelled)
		wantEqual(t, "state", w.booking(b.ID).State, store.Cancelled)
		gate.wait(t)
		w.clock.advance(time.Minute)
		_, err = w.request(thursday, "eve@example.com", "")
		w.must(err) // while Google has yet to answer
		gate.release()
		synctest.Wait()
		wantEqual(t, "calendar", w.google.ids(), []string{})
	})

	// Google is asked about a change to the call meanwhile.
	for how, change := range map[string]way{"a move": moveTo(hourAfter(3)), "a new length": lengthOf(90)} {
		for who, cancel := range cancels {
			for during, asked := range map[string]struct {
				op     string
				answer verdict
			}{
				"reads the calendar": {opList, verdict{}}, "takes the change": {opPatch, verdict{}},
				"refuses the change": {opPatch, verdict{status: 400}}, "loses its answer": {opPatch, verdict{lost: true}},
			} {
				t.Run("a call, "+who+", as Google "+during+" of "+how, func(t *testing.T) {
					t.Parallel()
					bubble(t, func(t *testing.T) {
						w, b := aCall(t)
						w.open(hourAfter(3))
						gate := w.google.first(t, asked.op, asked.answer)
						changing := begin(func(ctx context.Context) (store.Booking, error) { return change(ctx, w.engine, b.ID) })
						gate.wait(t)
						cancel(w, b)
						wantEqual(t, "state at once", w.booking(b.ID).State, store.Cancelled)
						synctest.Wait() // whatever the cancellation sets off comes before Google's answer
						gate.release()
						if _, err := changing.wait(t); err == nil {
							t.Error("the change of a cancelled call came about")
						}
						synctest.Wait()
						wantEqual(t, "state", w.booking(b.ID).State, store.Cancelled)
						wantEqual(t, "calendar", w.google.ids(), []string{})
						wantEqual(t, "emails with a new time", w.sentTimes(b.ID, store.MailMoved), 0)
						for _, start := range []time.Time{thursday, hourAfter(3)} {
							other, err := w.request(start, "eve@example.com", "")
							w.must(err)
							w.did(w.engine.CancelLink(t.Context(), other.Link))
						}
					})
				})
			}
		}
	}

	t.Run("a hold, while its Confirm puts the event there", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			gate := w.google.first(t, opInsert, verdict{})
			confirming := begin(func(ctx context.Context) (store.Booking, error) { return w.engine.Confirm(ctx, b.Link) })
			gate.wait(t)
			w.did(w.engine.CancelLink(t.Context(), b.Link))
			wantEqual(t, "state at once", w.booking(b.ID).State, store.Cancelled)
			gate.release()
			_, _ = confirming.wait(t)
			synctest.Wait()
			wantEqual(t, "state", w.booking(b.ID).State, store.Cancelled)
			wantEqual(t, "calendar", w.google.ids(), []string{})
		})
	})
}

func (w *world) aCallToCancel() store.Booking { return w.called(thursday, "dana@example.com") }

func (w *world) byLink(b store.Booking) (store.Booking, error) {
	return w.engine.CancelLink(w.t.Context(), b.Link)
}

func (w *world) byID(b store.Booking) (store.Booking, error) {
	return w.engine.CancelCall(w.t.Context(), b.ID)
}

func TestTheReminder(t *testing.T) {
	// R-36YF-Q1XO
	t.Parallel()
	day := 24 * time.Hour
	eachIn(t, map[string]time.Time{
		"on the hour":  thursday,
		"off the hour": thursday.Add(10 * time.Minute),
		// 11:30 PM in New York on 2027-11-07, a day of 25 hours.
		"late on a long day": time.Date(2027, 11, 8, 4, 30, 0, 0, time.UTC),
	}, func(t *testing.T, start time.Time) {
		w := newWorld(t)
		w.clock.set(start.Add(-3 * day))
		b := w.settledAt(start)
		w.start()
		w.brings(start.Add(-store.RemindBefore), store.MailReminder, b)
		w.clock.set(start.Add(day))
		wantEqual(t, "reminders", w.sentTimes(b.ID, store.MailReminder), 1)
	})

	for name, confirmed := range map[string]time.Time{
		"less than a day ahead": hourAfter(-20),
		"on its own day":        hourAfter(-3),
		"just before its start": thursday.Add(-time.Minute),
	} {
		t.Run("of a call confirmed "+name, func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				w.shortNotice()
				w.start()
				w.clock.set(confirmed)
				b := w.called(thursday, "dana@example.com")
				wantEqual(t, "reminders at once", count(w.google.messages(), w.built(store.MailReminder, b)), 1)
				w.clock.set(hourAfter(1))
				wantEqual(t, "reminders", w.sentTimes(b.ID, store.MailReminder), 1)
			})
		})
	}
	t.Run("of a cancelled call and of a hold before it is confirmed", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			w.shortNotice()
			b := w.settled()
			w.did(w.engine.CancelCall(t.Context(), b.ID))
			w.start()
			w.clock.set(hourAfter(-25))
			hold, err := w.request(thursday, "eve@example.com", "")
			w.must(err)
			reminders := func() []int {
				return []int{w.sentTimes(b.ID, store.MailReminder), w.sentTimes(hold.ID, store.MailReminder)}
			}
			w.clock.set(hourAfter(-24).Add(30 * time.Minute))
			wantEqual(t, "reminders while it is held", reminders(), []int{0, 0})
			w.confirm(hold)
			synctest.Wait()
			wantEqual(t, "reminders once it is confirmed", reminders(), []int{0, 1})
			w.clock.set(hourAfter(1))
			wantEqual(t, "reminders", reminders(), []int{0, 1})
		})
	})
}

func TestTheEmailShortlyBefore(t *testing.T) {
	// R-34IY-S9G9
	t.Parallel()
	eachIn(t, map[string]time.Time{"on the hour": thursday, "off the hour": thursday.Add(10 * time.Minute)}, func(t *testing.T, start time.Time) {
		w := newWorld(t)
		b := w.settledAt(start)
		w.start()
		w.brings(start.Add(-store.StartingBefore), store.MailStarting, b)
		w.clock.set(start.Add(24 * time.Hour))
		wantEqual(t, "emails shortly before", w.sentTimes(b.ID, store.MailStarting), 1)
	})
	t.Run("of a call confirmed just before the moment", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			w.shortNotice()
			w.start()
			at := thursday.Add(-store.StartingBefore)
			w.clock.set(at.Add(-time.Second))
			b := w.called(thursday, "dana@example.com")
			w.brings(at, store.MailStarting, b)
			w.clock.set(thursday)
			wantEqual(t, "emails shortly before", w.sentTimes(b.ID, store.MailStarting), 1)
		})
	})
	t.Run("of a cancelled call", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w, b := aCall(t)
			w.clock.set(thursday.Add(-store.StartingBefore - time.Second))
			w.did(w.engine.CancelLink(t.Context(), b.Link))
			w.clock.set(thursday)
			wantEqual(t, "emails shortly before", w.sentTimes(b.ID, store.MailStarting), 0)
		})
	})
}

func TestTheEmailsOfANewStart(t *testing.T) {
	// R-BZ8R-A5Y3
	t.Parallel()
	day := 24 * time.Hour
	type change struct {
		at, to time.Time
	}
	eachIn(t, map[string][]change{
		"before any went out, to a later one":        {{monday.Add(time.Hour), hourAfter(51)}},
		"before any went out, to an earlier one":     {{monday.Add(time.Hour), hourAfter(-20)}},
		"once the reminder went out":                 {{hourAfter(-20), hourAfter(51)}},
		"once both went out":                         {{thursday.Add(-10 * time.Minute), hourAfter(51)}},
		"and the first again":                        {{hourAfter(-20), hourAfter(51)}, {hourAfter(-19), thursday.Add(7 * day)}, {hourAfter(40), hourAfter(7 * 24)}},
		"at the moment of the reminder":              {{thursday.Add(-day), hourAfter(51)}},
		"at the moment of the email before the call": {{thursday.Add(-store.StartingBefore), hourAfter(51)}},
	}, func(t *testing.T, moves []change) {
		w, b := aCall(t)
		for _, m := range moves {
			w.clock.set(m.at)
			w.did(w.engine.Move(t.Context(), b.ID, m.to))
			synctest.Wait()
			b.Start = m.to
		}
		n := len(w.google.messages())
		w.brings(b.Start.Add(-day), store.MailReminder, b)
		wantEqual(t, "emails from the move to the reminder", len(w.google.messages())-n, 1)
		w.brings(b.Start.Add(-store.StartingBefore), store.MailStarting, b)
		w.clock.set(b.Start.Add(7 * day))
		wantEqual(t, "emails since the move", len(w.google.messages())-n, 2)
	})
	t.Run("as another back again after both went out", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w, b := aCall(t)
			w.clock.set(thursday.Add(-10 * time.Minute))
			w.did(w.engine.Move(t.Context(), b.ID, hourAfter(51)))
			w.clock.set(hourAfter(51).Add(-10 * time.Minute)) // after both for the second
			w.did(w.engine.Move(t.Context(), b.ID, hourAfter(99)))
			w.clock.set(hourAfter(52))
			n := len(w.google.messages())
			b.Start = hourAfter(99)
			w.brings(b.Start.Add(-day), store.MailReminder, b)
			w.brings(b.Start.Add(-store.StartingBefore), store.MailStarting, b)
			w.clock.set(b.Start)
			wantEqual(t, "emails since", len(w.google.messages())-n, 2)
			wantEqual(t, "emails of each kind", []int{w.sentTimes(b.ID, store.MailReminder), w.sentTimes(b.ID, store.MailStarting)}, []int{3, 3})
		})
	})
}

func TestTheEmailsWhoseMomentPassed(t *testing.T) {
	// R-386C-3TOD
	t.Parallel()
	both := []string{store.MailReminder, store.MailStarting}
	type passed struct {
		now  time.Time
		want []string
	}
	cases := map[string]passed{
		"a little after the reminder's": {hourAfter(-23), both[:1]},
		"on the day of the call":        {hourAfter(-3), both[:1]},
		"at the other's":                {thursday.Add(-store.StartingBefore), both},
		"a second before the call":      {thursday.Add(-time.Second), both},
		"at the start of the call":      {thursday, nil},
		"after the call":                {hourAfter(1), nil},
	}
	for name, c := range cases {
		t.Run("stopped until "+name, func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				b := w.settled()
				w.clock.set(c.now)
				var want []string
				for _, kind := range c.want {
					want = append(want, w.built(kind, b))
				}
				w.start()
				w.wantSent(0, want...)
				w.restart()
				w.wantSent(0, want...)
			})
		})
		if !c.now.Before(thursday) {
			// The new start comes while Google is asked about the move.
			for _, op := range []string{opList, opPatch} {
				t.Run("moved, "+op+" answered "+name, func(t *testing.T) {
					t.Parallel()
					bubble(t, func(t *testing.T) {
						w := newWorld(t)
						b := w.settledAt(hourAfter(100))
						w.start()
						w.clock.set(thursday.Add(-time.Minute))
						gate := w.google.first(t, op, verdict{})
						moving := begin(func(ctx context.Context) (store.Booking, error) { return w.engine.Move(ctx, b.ID, thursday) })
						gate.wait(t)
						w.clock.set(c.now)
						gate.release()
						w.did(moving.wait(t))
						synctest.Wait()
						wantEqual(t, "moved", w.booking(b.ID).Start.Equal(thursday), true)
						b.Start = thursday
						want := w.built(store.MailMoved, b)
						w.wantSent(0, want)
						w.clock.advance(24 * time.Hour)
						w.restart()
						w.wantSent(0, want)
					})
				})
			}
			continue
		}
		for how, old := range map[string]struct {
			start time.Time
			sent  int // of its emails, before the move
		}{
			"before any went out": {hourAfter(100), 0},
			"once both went out":  {c.now.Add(10 * time.Minute), 2},
		} {
			t.Run("moved "+name+", "+how, func(t *testing.T) {
				t.Parallel()
				bubble(t, func(t *testing.T) {
					w := newWorld(t)
					b := w.settledAt(old.start)
					w.start()
					w.clock.set(c.now)
					wantEqual(t, "emails before the move", len(w.google.messages()), old.sent)
					w.did(w.engine.Move(t.Context(), b.ID, thursday))
					synctest.Wait()
					b.Start = thursday
					want := []string{w.built(store.MailMoved, b)}
					for _, kind := range c.want {
						want = append(want, w.built(kind, b))
					}
					w.wantSent(old.sent, want...)
					w.restart()
					w.wantSent(old.sent, want...)
				})
			})
		}
	}
	t.Run("moved to an hour that is nearer than when it was confirmed allows", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			w.clock.set(monday.Add(50 * time.Minute))
			b := w.called(thursday, "dana@example.com")
			w.clock.advance(2 * time.Minute)
			n := len(w.google.messages())
			b.Start = monday.Add(time.Hour)
			w.did(w.engine.Move(t.Context(), b.ID, b.Start))
			synctest.Wait()
			want := []string{w.built(store.MailMoved, b), w.built(store.MailReminder, b), w.built(store.MailStarting, b)}
			w.wantSent(n, want...)
			w.clock.set(hourAfter(1))
			w.wantSent(n, want...)
		})
	})
	t.Run("moved, confirmed in the last minutes before its start", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			w.shortNotice()
			w.start()
			w.clock.set(hourAfter(-1).Add(-5 * time.Minute))
			b := w.called(hourAfter(-1), "dana@example.com")
			wantEqual(t, "emails shortly before", w.sentTimes(b.ID, store.MailStarting), 0)
			n := len(w.google.messages())
			w.did(w.engine.Move(t.Context(), b.ID, thursday))
			synctest.Wait()
			b.Start = thursday
			w.wantSent(n, w.built(store.MailMoved, b), w.built(store.MailReminder, b))
			w.brings(thursday.Add(-store.StartingBefore), store.MailStarting, b)
			w.clock.set(thursday)
			wantEqual(t, "emails shortly before the new start", w.sentTimes(b.ID, store.MailStarting), 1)
		})
	})
}
