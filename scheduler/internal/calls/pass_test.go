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

func TestAnEmailIsTriedAgain(t *testing.T) {
	// R-ZJFE-Q9ZM
	for name, failure := range map[string]verdict{
		"refuses it for what it is": {status: 400}, "fails": {status: 503}, "gives no answer": {lost: true},
	} {
		t.Run("Gmail "+name, func(t *testing.T) {
			w := newWorld(t)
			w.scheduled(thursday, "dana@example.com")
			tries := func() int {
				n := 0
				for _, r := range w.google.log(opSend) {
					if addressee(t, message(r.body)) == "dana@example.com" {
						n++
					}
				}
				return n
			}
			w.sentTo("dana@example.com", failure)
			w.start()
			wantEqual(t, "tries", tries(), 1)
			others := []string{w.settings.OwnerEmail}
			for n, minutes := range []time.Duration{2, 4, 8, 16, 32, 60, 60} {
				w.clock.advance(minutes*time.Minute - time.Second)
				w.restart()
				wantEqual(t, "tries before the delay is over", tries(), n+1)
				w.clock.advance(time.Second)
				other := string(rune('a'+n)) + "@example.com"
				w.held(hourAfter(n+1), other)
				w.pass()
				wantEqual(t, "tries after it", tries(), n+2)
				others = append(others, other)
				got := slices.DeleteFunc(w.google.recipients(t), func(to string) bool { return to == "dana@example.com" })
				wantEqual(t, "the other emails sent", got, others)
			}
			w.google.on(opSend, nil)
			for range 3 {
				w.clock.advance(time.Hour)
				w.pass()
			}
			wantEqual(t, "tries in the end", tries(), 9)
		})
	}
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

func TestEmailsThatLoseTheirPoint(t *testing.T) {
	// R-ZLV7-HTH0
	// call stores one none of whose emails wait.
	call := func(w *world) store.Booking {
		b := w.scheduled(thursday, "dana@example.com")
		w.drain()
		return b
	}
	scheduled := func(w *world) store.Booking { return w.scheduled(thursday, "dana@example.com") }
	cancelled := func(w *world) store.Booking {
		b := call(w)
		w.cancelled(b)
		return b
	}
	causes := map[string]func(w *world) store.Booking{
		store.MailConfirm:        func(w *world) store.Booking { return w.held(thursday, "dana@example.com") },
		store.MailScheduled:      scheduled,
		store.MailOwnerScheduled: scheduled,
		store.MailAlready: func(w *world) store.Booking {
			b := call(w)
			w.asksAgain(b)
			return b
		},
		store.MailReminder: func(w *world) store.Booking {
			b := call(w)
			w.clock.set(hourAfter(-20))
			return b
		},
		store.MailOwnerMoved: func(w *world) store.Booking {
			b := call(w)
			w.google.move(b.ID, hourAfter(3))
			return b
		},
		store.MailCancelled:      cancelled,
		store.MailOwnerCancelled: cancelled,
	}
	for name, c := range map[string]struct {
		kinds []string
		lose  func(w *world, b store.Booking)
	}{
		"its hour has begun": {
			[]string{
				store.MailConfirm, store.MailScheduled, store.MailOwnerScheduled, store.MailAlready,
				store.MailReminder, store.MailOwnerMoved, store.MailCancelled, store.MailOwnerCancelled,
			},
			func(w *world, _ store.Booking) { w.clock.set(thursday) },
		},
		"its hold has ended": {
			[]string{store.MailConfirm},
			func(w *world, _ store.Booking) { w.clock.advance(store.HoldFor) },
		},
		"its call is cancelled": {
			[]string{store.MailScheduled, store.MailAlready, store.MailReminder, store.MailOwnerMoved},
			func(w *world, b store.Booking) {
				w.cancelled(b)
				w.clock.advance(2 * time.Minute) // when the email is due again
			},
		},
		"the call is today for the visitor": {
			[]string{store.MailReminder},
			func(w *world, _ store.Booking) { w.clock.set(newYorkMidnight) },
		},
		"the event is back": {
			[]string{store.MailOwnerMoved},
			func(w *world, b store.Booking) {
				w.google.move(b.ID, thursday)
				w.clock.advance(2 * time.Minute) // when the email is due again
			},
		},
	} {
		for _, kind := range c.kinds {
			t.Run(kind+" once "+name, func(t *testing.T) {
				w := newWorld(t)
				b := causes[kind](w)
				w.google.fail(opSend, 503)
				w.start()
				if !slices.Contains(w.finished("failed"), kind) {
					t.Fatal("the email does not wait")
				}
				c.lose(w, b)
				w.google.on(opSend, nil)
				w.pass()
				if slices.Contains(w.finished("sent"), kind) {
					t.Error("the email was sent")
				}
				w.clock.advance(time.Hour)
				wantEqual(t, "emails that wait", w.drain(), []string{})
			})
		}
	}
}

func TestReminder(t *testing.T) {
	// R-ZOB0-9CYE
	t.Run("a day before", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "dana@example.com")
		w.drain()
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
		now  time.Time
		want []string
	}{
		"the evening before":     {newYorkMidnight.Add(-time.Minute), []string{store.MailReminder}},
		"on the day of the call": {newYorkMidnight, []string{}},
	} {
		t.Run("found "+name, func(t *testing.T) {
			w := newWorld(t)
			w.scheduled(thursday, "dana@example.com")
			w.drain()
			w.clock.set(c.now)
			w.start()
			wantEqual(t, "emails", w.finished("sent"), c.want)
		})
	}
	for name, c := range map[string]struct {
		status int
		want   [][]string // what each pass sends once Gmail takes emails
	}{
		"waits":                      {503, [][]string{{}, {store.MailScheduled, store.MailOwnerScheduled}, {store.MailReminder}}},
		"was refused for what it is": {400, [][]string{{store.MailReminder}}},
	} {
		t.Run("while the scheduled email "+name, func(t *testing.T) {
			w := newWorld(t)
			w.scheduled(thursday, "dana@example.com")
			w.clock.set(hourAfter(-20))
			w.google.fail(opSend, c.status)
			w.start()
			w.google.on(opSend, nil)
			for _, want := range c.want {
				n := len(w.finished("sent"))
				w.pass()
				wantEqual(t, "emails of a pass", w.finished("sent")[n:], want)
				w.clock.advance(calls.Every)
			}
		})
	}
}

func TestNotSent(t *testing.T) {
	// R-ZT6L-SFX6
	for name, c := range map[string]struct {
		again   bool // it is the scheduled email sent again that fails
		failure verdict
		want    bool
	}{
		"refused for what it is": {false, verdict{status: 400}, true},
		"an outage":              {false, verdict{status: 503}, false},
		"no answer":              {false, verdict{lost: true}, false},
		"the scheduler refused":  {false, verdict{status: 403}, false},
		"one sent again refused": {true, verdict{status: 400}, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			b := w.scheduled(thursday, "dana@example.com")
			if c.again {
				w.drain()
				w.asksAgain(b)
			}
			w.sentTo(b.Email, c.failure)
			w.start()
			if w.tries() == 0 {
				t.Fatal("no email was tried")
			}
			wantEqual(t, "not sent", w.booking(b.ID).NotSent, c.want)
		})
	}
	for kind, send := range map[string]func(w *world, b store.Booking){
		store.MailScheduled: func(w *world, _ store.Booking) {
			w.google.on(opSend, nil)
			w.clock.advance(time.Hour)
			w.pass()
		},
		store.MailAlready: func(w *world, b store.Booking) {
			w.google.on(opSend, nil)
			w.asksAgain(b)
			w.pass()
		},
		store.MailReminder: func(w *world, _ store.Booking) {
			w.clock.set(hourAfter(-20))
			w.pass() // which has it refused as well, and due before the other
			w.google.on(opSend, nil)
			w.clock.advance(2 * time.Minute)
			w.pass()
		},
		store.MailStarting: func(w *world, _ store.Booking) {
			w.google.on(opSend, nil)
			w.clock.set(thursday.Add(-store.StartingBefore))
			w.run()
		},
	} {
		t.Run("until sent the "+kind+" email", func(t *testing.T) {
			w := newWorld(t)
			b := w.scheduled(thursday, "dana@example.com")
			w.sentTo(b.Email, verdict{status: 400})
			w.start()
			w.clock.advance(time.Hour)
			w.pass()
			wantEqual(t, "emails sent", w.finished("sent"), []string{store.MailOwnerScheduled})
			wantEqual(t, "not sent", w.booking(b.ID).NotSent, true)
			send(w, b)
			wantEqual(t, "emails sent", w.finished("sent"), []string{store.MailOwnerScheduled, kind})
			wantEqual(t, "not sent once one was", w.booking(b.ID).NotSent, false)
		})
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
	})
}

func TestWhomARemovalTells(t *testing.T) {
	// R-KFLJ-PZQU
	for name, moved := range map[string]time.Time{"at its time": thursday, "moved ahead": hourAfter(-5), "moved back": hourAfter(48)} {
		t.Run("an event "+name, func(t *testing.T) {
			w := newWorld(t)
			b := w.scheduled(thursday, "dana@example.com")
			w.google.move(b.ID, moved)
			w.cancelled(b)
			w.google.fail(opDelete, 503)
			w.start()
			for now, want := range map[time.Time]string{thursday.Add(-time.Second): "all", thursday: "none", hourAfter(1): "none"} {
				w.clock.set(now)
				w.pass()
				asked := w.google.log(opDelete)
				wantEqual(t, "whom to tell at "+now.String(), asked[len(asked)-1].query["sendUpdates"], []string{want})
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

func TestAMovedCallKeepsItsTimeAndLink(t *testing.T) {
	// R-ZVME-JZEK
	w := newWorld(t)
	hold := w.held(thursday, "dana@example.com")
	w.start()
	w.confirm(hold)
	w.pass()
	b := w.booking(hold.ID)
	link := w.google.link(b.ID)
	if link == "" {
		t.Fatal("the event has no link")
	}
	w.google.move(b.ID, hourAfter(3))
	event := w.google.shown(t, b.ID)

	n := len(w.google.messages())
	w.pass()
	for _, to := range w.google.recipients(t)[n:] {
		wantEqual(t, "who is told of the move", to, w.settings.OwnerEmail)
	}
	wantEqual(t, "its hour", w.state(thursday), calls.Scheduled)

	// brings checks that the visitor's email is the one of a call never moved.
	brings := func(kind string) {
		t.Helper()
		n := len(w.google.messages())
		w.pass()
		w.run()
		w.wantSent(n, w.built(kind, b))
	}
	w.asksAgain(b)
	brings(store.MailAlready)
	w.clock.set(hourAfter(-20))
	brings(store.MailReminder)
	w.clock.set(thursday.Add(-store.StartingBefore))
	brings(store.MailStarting)
	now := w.booking(b.ID)
	wantEqual(t, "its time", now.Start, thursday)
	wantEqual(t, "its link", now.MeetURL, link)
	wantEqual(t, "the event", w.google.shown(t, b.ID), event)

	n = len(w.google.messages())
	cancels["by the owner"](w, b)
	w.pass()
	if !slices.Contains(w.google.messages()[n:], w.built(store.MailCancelled, b)) {
		t.Error("the visitor was not told of the cancellation as of a call never moved")
	}
}

func TestTheOwnerIsToldOfMoves(t *testing.T) {
	// R-ZWUA-XR59
	w := newWorld(t)
	b := w.scheduled(thursday, "dana@example.com")
	w.drain()
	w.start()
	var want []string
	// found has more than one pass find the event at one time, and checks that
	// the owner is told of it once, or not at all.
	found := func(what string, at time.Time, told bool) {
		t.Helper()
		w.google.move(b.ID, at)
		w.pass()
		w.restart()
		if told {
			about := b
			about.Moved = at
			want = append(want, w.built(store.MailOwnerMoved, about))
		}
		wantEqual(t, what, w.google.messages(), want)
	}
	found("moved", hourAfter(5), true)
	found("moved again", hourAfter(6), true)
	found("moved back", thursday, false)
	found("moved away once more", hourAfter(6), true)
	w.google.fail(opSend, 503)
	found("moved while Gmail is out", hourAfter(7), false)
	w.google.on(opSend, nil)
	found("moved while an email waits", hourAfter(8), false)
	w.clock.advance(2 * time.Minute)
	found("once it is due again", hourAfter(8), true)
}

func TestEventsBlockHours(t *testing.T) {
	// R-Z78E-WKKO
	w := newWorld(t)
	at := func(h, m int) time.Time { return time.Date(2027, 1, 7, h, m, 0, 0, chicago()) }
	nine, ten, eleven := at(9, 0), at(10, 0), at(11, 0)
	w.open(nine, ten, eleven)
	w.start()
	wantBlocked := func(what string, want ...time.Time) {
		t.Helper()
		for _, h := range []time.Time{nine, ten, eleven} {
			state := calls.Open
			if slices.Contains(want, h) {
				state = calls.Blocked
			}
			wantEqual(t, what+" at "+h.Format(time.Kitchen), w.state(h), state)
		}
	}
	for what, c := range map[string]struct {
		from, to time.Time
		want     []time.Time
	}{
		"an event 10:00 to 11:00":   {ten, eleven, []time.Time{ten}},
		"an event 10:30 to 10:45":   {at(10, 30), at(10, 45), []time.Time{ten}},
		"an event 9:59 to 11:01":    {at(9, 59), at(11, 1), []time.Time{nine, ten, eleven}},
		"an event 10:59 to 11:00":   {at(10, 59), eleven, []time.Time{ten}},
		"an event all over the day": {at(0, 0), at(23, 0), []time.Time{nine, ten, eleven}},
	} {
		w.google.put("theirs", c.from, c.to)
		w.pass()
		wantBlocked(what, c.want...)
		w.google.remove("theirs")
		wantBlocked(what+", before a pass finds it gone", c.want...)
		w.pass()
		wantBlocked(what + ", once it is gone")
	}

	call := w.scheduled(hourAfter(24), "eve@example.com")
	w.google.move(call.ID, ten)
	w.pass()
	wantBlocked("a call's own event, moved there")

	// Once the call has begun, its event counts as any other.
	w.open(hourAfter(120))
	w.clock.set(call.Start)
	w.pass()
	wantEqual(t, "a later hour", w.state(hourAfter(120)), calls.Open)
	w.google.move(call.ID, hourAfter(120))
	w.pass()
	wantEqual(t, "a later hour the event of a call that has begun was moved to", w.state(hourAfter(120)), calls.Blocked)
}

func TestGoogle(t *testing.T) {
	// R-E934-7RRF
	// visit has a visitor ask for an hour that is blocked, so that it makes one
	// calendar contact and nothing else.
	visit := func(w *world) {
		w.t.Helper()
		if _, err := w.request(thursday, "dana@example.com", ""); err == nil {
			w.t.Error("a blocked hour was held")
		}
	}
	blocked := func(t *testing.T) *world {
		w := newWorld(t)
		w.open(thursday)
		w.google.put("theirs", thursday, thursday.Add(time.Hour))
		return w
	}
	t.Run("before a pass has read the calendar", func(t *testing.T) {
		w := blocked(t)
		w.wantGoogle("before any contact", calls.GoogleUnknown)
		visit(w)
		w.wantGoogle("after a contact", calls.GoogleUnknown)
		w.google.fail(opList, 503)
		visit(w)
		w.wantGoogle("after one that failed", calls.GoogleUnavailable)
		w.google.refuse(opList, 401, "authError")
		visit(w)
		w.wantDenied("after one refused", opList, 401, "authError")
	})
	t.Run("the calendar", func(t *testing.T) {
		w := blocked(t)
		w.start()
		w.wantGoogle("after a pass", calls.GoogleWorking)
		w.clock.advance(calls.Fresh - time.Second)
		w.wantGoogle("just before the reading is stale", calls.GoogleWorking)
		w.clock.advance(time.Second)
		w.wantGoogle("once it is", calls.GoogleUnavailable)
		w.pass()
		w.wantGoogle("after another pass", calls.GoogleWorking)
		w.google.fail(opList, 500)
		w.pass()
		w.wantGoogle("while the list fails", calls.GoogleUnavailable)
		w.google.refuse(opToken, 400, "invalid_grant")
		w.google.fail(opList, 401) // which has the token thrown away
		w.pass()
		w.pass()
		w.wantDenied("while a token is refused", opToken, 400, "invalid_grant")
		w.google.on(opToken, nil)
		w.google.on(opList, nil)
		w.pass()
		w.wantGoogle("once it answers", calls.GoogleWorking)
	})
	t.Run("Gmail", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.held(thursday, "dana@example.com")
		w.google.refuse(opSend, 403, "accessNotConfigured")
		w.pass()
		w.wantDenied("while Gmail refuses", opSend, 403, "accessNotConfigured")
		w.google.fail(opList, 500)
		w.pass()
		w.wantDenied("with the calendar out", opSend, 403, "accessNotConfigured")
		w.google.on(opList, nil)
		w.google.on(opSend, nil)
		w.pass()
		w.wantGoogle("once Gmail takes an email", calls.GoogleWorking)
	})
	t.Run("what concerns one email or event alone", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		for n, status := range []int{400, 503} {
			w.held(hourAfter(n), []string{"a@example.com", "b@example.com"}[n])
			w.google.fail(opSend, status)
			w.pass()
			w.wantGoogle("after an email that failed", calls.GoogleWorking)
		}
		w.google.on(opSend, nil)
		b := w.held(hourAfter(2), "c@example.com")
		w.google.fail(opInsert, 400)
		_, _ = w.engine.Confirm(t.Context(), b.Link)
		w.wantGoogle("after an event was not taken", calls.GoogleWorking)
		w.google.on(opInsert, nil)
		w.linkless(b)
		w.wantGoogle("after an event got no link", calls.GoogleWorking)
		w.google.remove(b.ID)
		_, _ = w.engine.Confirm(t.Context(), b.Link)
		w.wantGoogle("after an event was gone", calls.GoogleWorking)
		call := w.scheduled(hourAfter(3), "d@example.com")
		w.google.remove(call.ID)
		w.google.fail(opGet, 400)
		w.pass()
		w.wantGoogle("after no answer about an event", calls.GoogleWorking)
		w.google.fail(opDelete, 400)
		_, err := w.engine.CancelCall(t.Context(), call.ID)
		w.must(err)
		w.pass()
		w.wantGoogle("after a removal failed", calls.GoogleWorking)
	})
}
