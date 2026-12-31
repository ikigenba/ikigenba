package calls_test

import (
	"context"
	"database/sql"
	"errors"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

func execAll(statements ...string) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		for _, s := range statements {
			if _, err := tx.Exec(s); err != nil {
				return err
			}
		}
		return nil
	}
}

// stopping waits until e refuses new calls, which it does from the moment
// Stop is called.
func stopping(t *testing.T, e *calls.Engine) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for {
		if _, err := e.CancelCall(context.Background(), "unknown"); errors.Is(err, calls.ErrUnavailable) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("Stop was not seen")
		}
		runtime.Gosched()
	}
}

// stop calls Stop in the background and waits until it has taken effect.
func stop(ctx context.Context, t *testing.T, e *calls.Engine) <-chan struct{} {
	t.Helper()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		e.Stop(ctx)
	}()
	stopping(t, e)
	return stopped
}

// newYorkMidnight begins the day of thursday in New York, the visitor's zone.
var newYorkMidnight = time.Date(2027, 1, 7, 5, 0, 0, 0, time.UTC)

// sentTo has rule decide what becomes of each email to that address, and Gmail
// take every other.
func (w *world) sentTo(address string, rule verdict) {
	w.google.on(opSend, func(_ context.Context, r request) verdict {
		if addressee(w.t, message(r.body)) == address {
			return rule
		}
		return verdict{}
	})
}

// cancelled cancels a call as the owner, with none of the engine's doing.
func (w *world) cancelled(b store.Booking) {
	w.t.Helper()
	_, err := w.store.Cancel(w.t.Context(), b.ID, true)
	w.must(err)
}

// follows has a call follow its event to another start, with none of the engine's
// doing, and returns it.
func (w *world) follows(b store.Booking, start time.Time) store.Booking {
	w.t.Helper()
	w.google.move(b.ID, start)
	w.must(w.store.Move(w.t.Context(), b.ID, start))
	followed, _, err := w.store.Follow(w.t.Context(), b.ID)
	w.must(err)
	wantEqual(w.t, "followed", followed, true)
	return w.booking(b.ID)
}

// asksAgain has the address of a call ask for another hour, which queues its
// scheduled email once more.
func (w *world) asksAgain(b store.Booking) {
	w.t.Helper()
	w.open(hourAfter(9))
	_, err := w.store.Hold(w.t.Context(), ask(hourAfter(9), b.Email))
	wantErr(w.t, err, store.ErrAlready)
}

func TestPasses(t *testing.T) {
	// R-JDSN-V3RB R-ZYIG-ELJJ
	for name, answer := range map[string]verdict{
		"answers": {}, "refuses": {status: 403}, "fails": {status: 503}, "gives no answer": {lost: true},
	} {
		t.Run("Google "+name, func(t *testing.T) {
			w := newWorld(t)
			// Late on 2027-03-01 in Chicago, where the day 21 days later is in
			// summer time.
			w.clock.set(time.Date(2027, 3, 2, 5, 30, 0, 0, time.UTC))
			end := time.Date(2027, 3, 23, 5, 0, 0, 0, time.UTC)
			w.held(time.Date(2027, 3, 5, 16, 0, 0, 0, time.UTC), "dana@example.com")
			w.google.on(opList, func(context.Context, request) verdict { return answer })
			gate := w.google.hold(t, opSend)
			w.engine.Start(context.Background())
			gate.wait(t)
			wantEqual(t, "timers asked for during a pass", len(w.ended), 0)
			gate.release()
			w.passed() // which checks that the timer is asked for Every
			for n := range 3 {
				read := w.google.log(opList)
				if len(read) != n+1 {
					t.Fatalf("%d readings by pass %d", len(read), n+1)
				}
				wantEqual(t, "from", parse(t, read[n].query["timeMin"][0]), w.clock.Now())
				wantEqual(t, "to", parse(t, read[n].query["timeMax"][0]), end)
				w.clock.advance(calls.Every)
				w.pass()
			}

			// The next one, begun when a count is old, forgets it before Google
			// has answered: with the clock set back it would still tell.
			for range w.settings.RequestsPerHour {
				w.must(w.store.Admit(t.Context(), client))
			}
			wantErr(t, w.store.Admit(t.Context(), client), store.ErrLimit)
			w.clock.advance(store.RequestWindow)
			gate = w.google.hold(t, opList)
			w.begin()
			gate.wait(t)
			w.clock.advance(-store.RequestWindow)
			w.must(w.store.Admit(t.Context(), client))
		})
	}
}

func TestEmailsGoOutAtOnce(t *testing.T) {
	// R-ZI7I-CI8X
	w := newWorld(t) // whose engine is never started, so that there is no pass
	w.open(thursday, hourAfter(1))
	call := w.scheduled(hourAfter(2), "eve@example.com")
	w.drain()
	owner := w.settings.OwnerEmail
	brings := func(what string, act func() error, want ...string) {
		t.Helper()
		n := len(w.google.messages())
		w.must(act())
		w.google.awaitSent(t, n+len(want))
		got := w.google.recipients(t)[n:]
		slices.Sort(got)
		wantEqual(t, "emails of "+what, got, want)
	}
	var b store.Booking
	another := func(want error) func() error {
		return func() error {
			if _, err := w.request(hourAfter(1), "dana@example.com", ""); !errors.Is(err, want) {
				return errors.Join(errors.New("a second hour was asked for"), err)
			}
			return nil
		}
	}
	brings("a hold", func() (err error) {
		b, err = w.request(thursday, "dana@example.com", "")
		return err
	}, "dana@example.com")
	brings("a request beside a hold", another(store.ErrHeld), "dana@example.com")
	brings("a confirmation", func() error {
		_, err := w.engine.Confirm(t.Context(), b.Link)
		return err
	}, "dana@example.com", owner)
	brings("a request beside a call", another(store.ErrAlready), "dana@example.com")
	brings("the owner's cancellation", func() error {
		_, err := w.engine.CancelCall(t.Context(), b.ID)
		return err
	}, "dana@example.com", owner)
	brings("the visitor's cancellation", func() error {
		_, err := w.engine.CancelLink(t.Context(), call.Link)
		return err
	}, owner)

	// One caused while another is being sent waits for that one alone.
	gate := w.google.hold(t, opSend)
	brings("two holds", func() error {
		_, first := w.request(thursday, "a@example.com", "")
		gate.wait(t)
		_, second := w.request(hourAfter(1), "b@example.com", "")
		gate.release()
		return errors.Join(first, second)
	}, "a@example.com", "b@example.com")
}

func TestRefusalUndoesNothing(t *testing.T) {
	// R-ZKNB-41QB
	for name, c := range map[string]struct {
		ops    []string
		status int
	}{
		"a token":    {[]string{opToken}, 400},
		"every call": {[]string{opList, opGet, opInsert, opPatch, opDelete, opSend}, 403},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			call, gone := w.scheduled(thursday, "a@example.com"), w.scheduled(hourAfter(1), "b@example.com")
			w.drain()
			_, err := w.store.Cancel(t.Context(), gone.ID, true)
			w.must(err)
			w.held(hourAfter(2), "c@example.com")
			for _, op := range c.ops {
				w.google.fail(op, c.status)
			}
			w.start()
			for range 5 {
				w.clock.advance(calls.Every)
				w.pass()
			}
			wantEqual(t, "Google", w.engine.Google().State, calls.GoogleRefusing)
			for _, op := range c.ops {
				w.google.on(op, nil)
			}
			w.pass()
			wantEqual(t, "the call", w.booking(call.ID), call)
			sent := w.google.recipients(t)
			slices.Sort(sent)
			wantEqual(t, "emails", sent, []string{"b@example.com", "c@example.com", w.settings.OwnerEmail})
			wantEqual(t, "calendar", w.google.ids(), []string{call.ID})
		})
	}
}

func TestWorkTheStoreFails(t *testing.T) {
	// R-IO06-VT0H
	steps := []string{"calendar", "counts", "mail", "reminder", "removal", "starting", "tracking"}
	w := newWorld(t)
	w.db.SetFailing(true)
	w.start()
	for n := 1; n <= 2; n++ {
		if n > 1 {
			w.pass()
			w.run()
		}
		// Telling campaigns is beside the pass, which does not wait for it.
		failed := w.recorded("work.failed")
		for deadline := time.Now().Add(patience); len(failed) < n*len(steps) && time.Now().Before(deadline); {
			runtime.Gosched()
			failed = w.recorded("work.failed")
		}
		if n == 2 {
			w.engine.Stop(context.Background()) // after which nothing more is recorded
			failed = w.recorded("work.failed")
		}
		told := map[string]int{}
		for _, e := range failed {
			wantEqual(t, "attributes", len(e.Attrs), 1)
			step, _ := e.Attrs["step"].(string)
			told[step]++
		}
		want := map[string]int{}
		for _, step := range steps {
			want[step] = n
		}
		wantEqual(t, "failures told of each step", told, want)
	}
}

func TestEventsAreRemoved(t *testing.T) {
	// R-JA6W-JJBA
	// tried is a hold whose event a Confirm put on the calendar in vain.
	tried := func(w *world) store.Booking {
		b := w.held(thursday, "dana@example.com")
		w.linkless(b)
		return b
	}
	call := func(w *world) store.Booking { return w.scheduled(thursday, "dana@example.com") }
	for name, c := range map[string]struct {
		book   func(w *world) store.Booking
		end    func(w *world, b store.Booking)
		cancel bool // it is a cancellation
	}{
		"a call the visitor cancels": {call, cancels["by the visitor"], true},
		"a call the owner cancels":   {call, cancels["by the owner"], true},
		"a hold given up":            {tried, cancels["by the visitor"], true},
		"a hold corrected": {tried, func(w *world, b store.Booking) {
			w.open(hourAfter(1))
			_, err := w.request(hourAfter(1), "dora@example.com", b.Fix)
			w.must(err)
		}, false},
		"a hold never confirmed": {tried, func(w *world, _ store.Booking) { w.clock.advance(store.HoldFor) }, false},
		"a hold whose hour was taken": {tried, func(w *world, b store.Booking) {
			w.google.put("theirs", thursday, hourAfter(1))
			_, err := w.engine.Confirm(w.t.Context(), b.Link)
			w.must(err)
			w.google.remove("theirs")
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			b := c.book(w)
			c.end(w, b)
			if c.cancel {
				w.google.until(t, "removal", func() bool { return w.google.events[b.ID]["status"] == "cancelled" })
			}
			w.start()
			wantEqual(t, "calendar after a pass", w.google.ids(), []string{})
		})
		for _, late := range []bool{false, true} {
			when := map[bool]string{false: " before its hour", true: " after its hour"}[late]
			t.Run(name+", removed only"+when, func(t *testing.T) {
				w := newWorld(t)
				b := c.book(w)
				w.google.fail(opDelete, 503)
				c.end(w, b)
				w.start()
				for range 3 {
					wantEqual(t, "its hour", w.state(thursday), calls.Blocked)
					n := len(w.google.log(opDelete))
					w.pass()
					if len(w.google.log(opDelete)) == n {
						t.Error("a pass did not try the removal")
					}
				}
				if late {
					w.clock.set(hourAfter(1))
					w.pass()
				}
				w.google.on(opDelete, nil)
				w.pass()
				wantEqual(t, "calendar", w.google.ids(), []string{})
				if !late {
					wantEqual(t, "its hour once the event is gone", w.state(thursday), calls.Open)
				}
				n := len(w.google.log(opDelete))
				w.pass()
				wantEqual(t, "removals tried", len(w.google.log(opDelete)), n)
			})
		}
	}
	t.Run("a hold given up during its Confirm", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		gate, done := w.google.hold(t, opInsert), make(chan error, 1)
		go func() { _, err := w.engine.Confirm(context.Background(), b.Link); done <- err }()
		gate.wait(t)
		cancels["by the visitor"](w, b)
		gate.release()
		w.must(receive(t, done, "Confirm"))
		w.start()
		wantEqual(t, "calendar", w.google.ids(), []string{})
		w.wantSent(0) // R-KD5Q-YG9G
	})
}

func TestWhomARemovalTells(t *testing.T) {
	// R-KFLJ-PZQU
	moved := func(start time.Time) func(w *world) {
		return func(w *world) {
			b := w.scheduled(thursday, "dana@example.com")
			w.google.move(b.ID, start)
			w.pass() // which finds it there
			wantEqual(w.t, "where the event is", w.booking(b.ID).Moved.Equal(start), !start.Equal(thursday))
			w.cancelled(b)
		}
	}
	// tried ends a hold whose event a Confirm put on the calendar in vain.
	tried := func(end func(w *world, b store.Booking) error) func(w *world) {
		return func(w *world) {
			b := w.held(thursday, "dana@example.com")
			w.linkless(b)
			w.must(end(w, b))
		}
	}
	for name, end := range map[string]func(w *world){
		"a call's with a link of its own": func(w *world) {
			b := w.held(thursday, "dana@example.com")
			_, err := w.store.Mark(w.t.Context(), b.ID)
			w.must(err)
			_, err = w.store.Schedule(w.t.Context(), b.ID, "https://meet.example.com/own", false)
			w.must(err)
			w.google.put(b.ID, thursday, hourAfter(1))
			_, err = w.store.Cancel(w.t.Context(), b.ID, false)
			w.must(err)
		},
		"a call's at its time": moved(thursday),
		"a call's moved ahead": moved(hourAfter(-5)),
		"a call's moved back":  moved(hourAfter(48)),
		"a hold's never confirmed": tried(func(w *world, _ store.Booking) error {
			w.clock.advance(store.HoldFor)
			return nil
		}),
		"a hold's given up": tried(func(w *world, b store.Booking) error {
			_, err := w.store.Cancel(w.t.Context(), b.ID, false)
			return err
		}),
		"a hold's whose hour was taken": tried(func(w *world, b store.Booking) error {
			_, err := w.store.MarkTaken(w.t.Context(), b.ID)
			return err
		}),
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			w.google.fail(opDelete, 503)
			end(w)
			for _, at := range []struct {
				now  time.Time
				want string
			}{{w.clock.Now(), "all"}, {thursday.Add(-time.Second), "all"}, {thursday, "none"}, {hourAfter(1), "none"}} {
				w.clock.set(at.now)
				n := len(w.google.log(opDelete))
				w.pass()
				asked := w.google.log(opDelete)[n:]
				if len(asked) != 1 {
					t.Fatalf("%d removals asked for at %v, want 1", len(asked), at.now)
				}
				wantEqual(t, "whom to tell at "+at.now.String(), asked[0].query["sendUpdates"], []string{at.want})
			}
		})
	}
}

func TestTheOwnerDeletesAnEvent(t *testing.T) {
	// R-KGTG-3RHJ
	w := newWorld(t)
	b := w.scheduled(thursday, "dana@example.com")
	w.drain()
	w.start()
	w.google.remove(b.ID)
	w.google.fail(opList, 503)
	w.pass()
	w.google.on(opList, nil)
	w.pass()
	wantEqual(t, "state", w.booking(b.ID).State, store.Cancelled)
	w.wantSent(0, w.built(store.MailCancelled, b), w.built(store.MailOwnerCancelled, b))
}

func TestWhatCancelsNoCall(t *testing.T) {
	// R-KI1C-HJ88
	// asked has the event left out of what is listed, so that Google is asked
	// about it, and answer so.
	asked := func(answer verdict) func(w *world, b store.Booking) {
		return func(w *world, b store.Booking) {
			w.google.free(b.ID)
			w.google.on(opGet, func(context.Context, request) verdict { return answer })
		}
	}
	to := func(start time.Time) func(w *world, b store.Booking) {
		return func(w *world, b store.Booking) { w.google.move(b.ID, start) }
	}
	for name, change := range map[string]func(w *world, b store.Booking){
		"another event at its hour": func(w *world, _ store.Booking) { w.google.put("theirs", thursday, hourAfter(1)) },
		"no token":                  func(w *world, _ store.Booking) { w.google.fail(opToken, 400) },
		"the list refused":          func(w *world, _ store.Booking) { w.google.fail(opList, 403) },
		"the list failing":          func(w *world, _ store.Booking) { w.google.fail(opList, 503) },
		"its event refused":         asked(verdict{status: 403}),
		"its event not given":       asked(verdict{status: 400}),
		"its event failing":         asked(verdict{status: 503}),
		"no answer about its event": asked(verdict{lost: true}),
		"its event without a time": func(w *world, b store.Booking) {
			w.google.tell(b.ID, event{"start": event{}, "end": event{}})
		},
		"its event marked free":          asked(verdict{}),
		"its event moved":                to(hourAfter(3)),
		"its event moved far ahead":      to(hourAfter(24 * 60)),
		"its event moved to a time gone": to(monday.Add(-48 * time.Hour)),
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			b := w.scheduled(thursday, "dana@example.com")
			change(w, b)
			w.start()
			w.pass()
			wantEqual(t, "state", w.booking(b.ID).State, store.Scheduled)
		})
	}
}
