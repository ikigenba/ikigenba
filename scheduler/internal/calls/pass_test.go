package calls_test

import (
	"context"
	"database/sql"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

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

// running says whether a goroutine is in the engine's code.
func running() bool {
	stacks := make([]byte, 1<<22)
	return strings.Contains(string(stacks[:runtime.Stack(stacks, true)]), "internal/calls.(*Engine)")
}

// wantGone checks that no goroutine of an engine is left. One that has done
// all it does may still be returning.
func wantGone(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for running() {
		if time.Now().After(deadline) {
			t.Fatal("a goroutine of the engine is left")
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

func wantOpenStill(t *testing.T, stopped <-chan struct{}) {
	t.Helper()
	select {
	case <-stopped:
		t.Fatal("Stop returned while work was under way")
	default:
	}
}

func TestStartAndStop(t *testing.T) {
	// R-JIWK-5OTS
	t.Run("passes", func(t *testing.T) {
		w := newWorld(t)
		gate := w.google.hold(t, opList)
		ctx, cancel := context.WithCancel(context.Background())
		w.engine.Start(ctx) // returns though the pass cannot
		gate.wait(t)
		wantEqual(t, "timers before the pass has ended", len(w.ended), 0)
		gate.release()
		w.passed()
		wantEqual(t, "passes", len(w.google.log(opList)), 1)
		w.pass()
		w.pass()
		wantEqual(t, "passes", len(w.google.log(opList)), 3)
		cancel()
		wantGone(t)
		w.engine.Stop(context.Background())
		wantEqual(t, "passes", len(w.google.log(opList)), 3)
	})
	t.Run("Start with a context that is done", func(t *testing.T) {
		w := newWorld(t)
		w.engine.Start(over())
		w.engine.Stop(context.Background())
		wantEqual(t, "contacts", len(w.google.log()), 0)
	})
	t.Run("nothing after Stop", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.start()
		w.engine.Stop(context.Background())
		wantGone(t)
		w.google.forget()
		w.engine.Start(context.Background())
		_, err := w.engine.Confirm(t.Context(), b.Link)
		wantErr(t, err, calls.ErrUnavailable)
		_, err = w.engine.Request(t.Context(), client, ask(thursday, "eve@example.com"))
		wantErr(t, err, calls.ErrUnavailable)
		_, err = w.engine.CancelLink(t.Context(), b.Link)
		wantErr(t, err, calls.ErrUnavailable)
		w.engine.Stop(context.Background())
		wantGone(t)
		wantEqual(t, "requests", len(w.google.log()), 0)
		wantEqual(t, "booking", w.booking(b.ID), b)
	})
	t.Run("a pass in progress", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday)
		gone := w.scheduled(thursday.Add(time.Hour), "a@example.com")
		w.google.remove(gone.ID)
		w.google.put("theirs", thursday, thursday.Add(time.Hour))
		gate := w.google.hold(t, opList)
		w.engine.Start(context.Background())
		gate.wait(t)
		stopped := stop(context.Background(), t, w.engine)
		wantOpenStill(t, stopped)
		gate.release()
		receive(t, stopped, "Stop")
		wantGone(t)
		// The list came to its end and is kept, and nothing followed it.
		wantEqual(t, "state", w.state(thursday), calls.Blocked)
		wantEqual(t, "requests", w.google.ops(), []string{opToken, opList})
	})
	t.Run("a call in progress", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.drain()
		gate := w.google.hold(t, opList)
		result := make(chan error, 1)
		go func() { _, err := w.engine.Confirm(t.Context(), b.Link); result <- err }()
		gate.wait(t)
		stopped := stop(context.Background(), t, w.engine)
		wantOpenStill(t, stopped)
		gate.release()
		receive(t, stopped, "Stop")
		w.must(receive(t, result, "Confirm"))
		wantEqual(t, "state", w.booking(b.ID).State, store.Scheduled)
		wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
		wantEqual(t, "emails sent", len(w.google.log(opSend)), 0)
		wantEqual(t, "emails left", w.drain(), []string{store.MailScheduled, store.MailOwnerScheduled})
	})
	t.Run("an errand in progress", func(t *testing.T) {
		w := newWorld(t)
		w.held(thursday, "a@example.com")
		w.held(thursday.Add(time.Hour), "b@example.com")
		gate := w.google.hold(t, opSend)
		w.engine.Start(context.Background())
		gate.wait(t)
		stopped := stop(context.Background(), t, w.engine)
		wantOpenStill(t, stopped)
		gate.release()
		receive(t, stopped, "Stop")
		wantGone(t)
		wantEqual(t, "emails sent", w.google.recipients(t), []string{"a@example.com"})
		w.clock.advance(time.Hour) // whatever was put off is due again
		wantEqual(t, "emails left", w.drain(), []string{store.MailConfirm})
	})
	t.Run("a removal in progress", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		gate := w.google.hold(t, opDelete)
		_, err := w.engine.CancelCall(t.Context(), b.ID)
		w.must(err)
		gate.wait(t)
		stopped := stop(context.Background(), t, w.engine)
		gate.release()
		receive(t, stopped, "Stop")
		wantEqual(t, "mark", w.booking(b.ID).Event, false)
	})
	t.Run("errands not begun", func(t *testing.T) {
		w := newWorld(t)
		for n := range 2 {
			b := w.scheduled(thursday.Add(time.Duration(n)*time.Hour), []string{"a@example.com", "b@example.com"}[n])
			_, err := w.store.Cancel(t.Context(), b.ID, false)
			w.must(err)
		}
		call := w.scheduled(thursday.Add(2*time.Hour), "c@example.com")
		w.drain()
		w.clock.set(thursday.Add(-20 * time.Hour))
		gate := w.google.hold(t, opDelete)
		w.engine.Start(context.Background())
		gate.wait(t)
		stopped := stop(context.Background(), t, w.engine)
		gate.release()
		receive(t, stopped, "Stop")
		wantEqual(t, "removals", len(deleted(w)), 1)
		queued, err := w.store.Remind(t.Context(), call.ID)
		w.must(err)
		wantEqual(t, "the reminder was left to queue", queued, true)
	})
	t.Run("abandoned changes of times", func(t *testing.T) {
		for _, name := range []string{"Open", "Close"} {
			w := newWorld(t)
			change := map[string]func(context.Context, []time.Time) (int, error){"Open": w.engine.OpenTimes, "Close": w.engine.CloseTimes}[name]
			w.holdWriter()
			result := make(chan error, 1)
			go func() { _, err := change(context.Background(), []time.Time{thursday}); result <- err }()
			awaitStack(t, []string{"store.(*Store)." + name})
			stopped := make(chan struct{})
			go func() { defer close(stopped); w.engine.Stop(over()) }()
			receive(t, stopped, "Stop")
			wantErr(t, receive(t, result, name+"Times"), store.ErrUnreachable)
		}
	})
	for _, op := range []string{opList, opDelete, opSend} {
		t.Run("abandoned "+op, func(t *testing.T) {
			w := newWorld(t)
			b := w.scheduled(thursday, "a@example.com")
			_, err := w.store.Cancel(t.Context(), b.ID, true)
			w.must(err)
			w.google.hold(t, op)
			w.engine.Start(context.Background())
			w.google.await(t, op, 1)
			ctx, cancel := context.WithCancel(context.Background())
			stopped := stop(ctx, t, w.engine)
			wantOpenStill(t, stopped)
			cancel()
			receive(t, stopped, "Stop")
			wantGone(t)
			w.wantRecorded("account.changed")
			w.wantRecorded("work.failed")
		})
	}
}

func TestPassRemovesOldCounts(t *testing.T) {
	// R-5NO4-ABDW
	// used has the client reach its limit and the hour of it go by.
	used := func(w *world) {
		w.t.Helper()
		for range w.settings.RequestsPerHour {
			w.must(w.store.Admit(w.t.Context(), client))
		}
		wantErr(w.t, w.store.Admit(w.t.Context(), client), store.ErrLimit)
		w.clock.advance(store.RequestWindow)
	}
	// wantForgotten sets the clock back to when the counts would still tell.
	wantForgotten := func(w *world) {
		w.t.Helper()
		w.clock.advance(-store.RequestWindow)
		w.must(w.store.Admit(w.t.Context(), client))
	}
	t.Run("before any contact", func(t *testing.T) {
		w := newWorld(t)
		used(w)
		asked := w.google.hold(t, opToken)
		w.engine.Start(context.Background())
		asked.wait(t)
		wantForgotten(w)
	})
	t.Run("in a later pass", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		used(w)
		w.pass()
		wantForgotten(w)
	})
	for name, breaks := range map[string]func(w *world){
		"no token given":  func(w *world) { w.google.fail(opToken, 400) },
		"Google refusing": func(w *world) { w.google.fail(opList, 403) },
		"Google failing":  func(w *world) { w.google.fail(opList, 503) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			breaks(w)
			used(w)
			w.start()
			wantForgotten(w)
		})
	}
	t.Run("a failure keeps nothing else from being done", func(t *testing.T) {
		w := newWorld(t)
		used(w)
		w.held(thursday, "dana@example.com")
		w.must(w.db.Write(t.Context(), execAll("CREATE TRIGGER refuse BEFORE DELETE ON counted BEGIN SELECT RAISE(ABORT, 'refused'); END")))
		w.start()
		wantEqual(t, "ready", w.engine.Ready(), true)
		wantEqual(t, "sent", w.google.recipients(t), []string{"dana@example.com"})
	})
}

func TestPassReadsTheCalendar(t *testing.T) {
	// R-IY7I-5N4P
	w := newWorld(t)
	w.open(thursday)
	w.start()
	wantEqual(t, "first", w.state(thursday), calls.Open)
	w.google.put("theirs", thursday, thursday.Add(time.Hour))
	wantEqual(t, "before the next pass", w.state(thursday), calls.Open)
	w.pass()
	wantEqual(t, "after it", w.state(thursday), calls.Blocked)
	w.google.remove("theirs")
	w.google.fail(opList, 500)
	w.pass()
	wantEqual(t, "after a pass that could not read", w.state(thursday), calls.Blocked)
	w.google.on(opList, nil)
	w.pass()
	wantEqual(t, "after the conflict is gone", w.state(thursday), calls.Open)

	// An event of whole days takes them in the owner's zone.
	friday := time.Date(2027, 1, 8, 0, 0, 0, 0, chicago())
	w.open(friday.Add(-time.Hour), friday, friday.Add(23*time.Hour), friday.Add(24*time.Hour))
	w.google.mu.Lock()
	w.google.events["day off"] = event{"id": "dayoff", "status": "confirmed",
		"start": map[string]any{"date": "2027-01-08"}, "end": map[string]any{"date": "2027-01-09"}}
	w.google.mu.Unlock()
	w.pass()
	wantEqual(t, "around a day off",
		[]string{w.state(friday.Add(-time.Hour)), w.state(friday), w.state(friday.Add(23 * time.Hour)), w.state(friday.Add(24 * time.Hour))},
		[]string{calls.Open, calls.Blocked, calls.Blocked, calls.Open})

	// The days are counted by the owner's calendar, not in UTC or in hours:
	// late on 2027-03-01 in Chicago the last one is 2027-03-22, in summer time.
	w.clock.set(time.Date(2027, 3, 2, 5, 30, 0, 0, time.UTC))
	w.google.forget()
	w.pass()
	q := w.google.log(opList)[0].query
	wantEqual(t, "from", parse(t, q["timeMin"][0]), w.clock.Now())
	wantEqual(t, "to", parse(t, q["timeMax"][0]), time.Date(2027, 3, 23, 5, 0, 0, 0, time.UTC))
}

func TestRemovals(t *testing.T) {
	// R-6E9Y-L5R9
	t.Run("cancelled and expired", func(t *testing.T) {
		w := newWorld(t)
		hour := func(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }
		cancelled := w.scheduled(hour(0), "a@example.com")
		_, err := w.store.Cancel(t.Context(), cancelled.ID, true)
		w.must(err)
		expired := w.held(hour(1), "b@example.com")
		_, err = w.store.Mark(t.Context(), expired.ID)
		w.must(err)
		w.google.put(expired.ID, hour(1), hour(2))
		w.clock.advance(store.HoldFor)
		stands := w.scheduled(hour(2), "c@example.com")
		held := w.held(hour(3), "d@example.com")
		_, err = w.store.Mark(t.Context(), held.ID)
		w.must(err)
		w.google.put(held.ID, hour(3), hour(4))

		w.google.fail(opDelete, 500)
		w.start()
		wantEqual(t, "states after a failure", []string{w.state(hour(0)), w.state(hour(1))}, []string{calls.Blocked, calls.Blocked})
		wantEqual(t, "removals tried", deleted(w), []string{cancelled.ID, expired.ID})
		w.google.on(opDelete, nil)
		w.google.forget()
		w.pass()
		wantEqual(t, "states", []string{w.state(hour(0)), w.state(hour(1))}, []string{calls.Open, calls.Open})
		wantEqual(t, "removals", deleted(w), []string{cancelled.ID, expired.ID})
		kept := []string{stands.ID, held.ID}
		slices.Sort(kept)
		wantEqual(t, "calendar", w.google.ids(), kept)
		w.google.forget()
		w.pass()
		wantEqual(t, "removals once they are gone", deleted(w), []string(nil))
	})
	t.Run("whom Google tells", func(t *testing.T) {
		tells := func(w *world, what string, want ...string) {
			t.Helper()
			w.google.forget()
			w.pass()
			got := []string{}
			for _, r := range w.google.log(opDelete) {
				got = append(got, r.id+" "+strings.Join(r.query["sendUpdates"], ","))
			}
			wantEqual(t, what, got, append([]string{}, want...))
		}
		w := newWorld(t)
		w.start()
		call := w.scheduled(thursday.Add(-time.Hour), "a@example.com") // takes place
		b := w.scheduled(thursday, "b@example.com")
		b, err := w.store.Cancel(t.Context(), b.ID, true)
		w.must(err)
		w.google.fail(opDelete, 500)
		tells(w, "days before", b.ID+" all")
		w.clock.set(thursday.Add(-time.Second))
		tells(w, "a second before", b.ID+" all")
		w.clock.set(thursday)
		tells(w, "as it begins", b.ID+" none")
		w.clock.set(thursday.Add(48 * time.Hour))
		tells(w, "days after", b.ID+" none")
		w.google.on(opDelete, nil)
		tells(w, "once Google answers", b.ID+" none")
		tells(w, "once it is gone")
		wantEqual(t, "calendar", w.google.ids(), []string{call.ID})
		wantEqual(t, "marks", []bool{w.booking(call.ID).Event, w.booking(b.ID).Event}, []bool{true, false})
	})
	t.Run("never while a Confirm waits for its link", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "a@example.com")
		w.google.meets(meetPending)
		wait := w.waiting()
		result := make(chan store.Booking, 1)
		go func() {
			got, _ := w.engine.Confirm(t.Context(), b.Link)
			result <- got
		}()
		wait.wait(t)
		w.google.on(opDelete, func(context.Context, request) verdict {
			select {
			case <-wait.open:
			default:
				t.Error("an event was removed during a Confirm")
			}
			return verdict{}
		})
		_, err := w.engine.CancelLink(t.Context(), b.Link)
		w.must(err)
		// The errands have nothing to wait for but the Confirm.
		awaitStack(t, []string{"sync.runtime_SemacquireMutex", "calls.(*Engine).removeEvent"})
		w.google.meets(meetMade)
		wait.release()
		wantEqual(t, "state", receive(t, result, "Confirm").State, store.Cancelled)
		w.start()
		wantEqual(t, "calendar", w.google.ids(), []string{})
		wantEqual(t, "mark", w.booking(b.ID).Event, false)
	})
	t.Run("never during a Confirm", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "a@example.com")
		other := w.scheduled(thursday.Add(time.Hour), "b@example.com")
		insert := w.google.hold(t, opInsert)
		result := make(chan store.Booking, 1)
		go func() {
			got, _ := w.engine.Confirm(t.Context(), b.Link)
			result <- got
		}()
		insert.wait(t)
		// Both bookings end while the event is on its way; the errands that
		// follow at once must wait for it.
		w.google.on(opDelete, func(context.Context, request) verdict {
			select {
			case <-insert.open:
			default:
				t.Error("an event was removed during a Confirm")
			}
			return verdict{}
		})
		for _, link := range []string{b.Link, other.Link} {
			_, err := w.engine.CancelLink(t.Context(), link)
			w.must(err)
		}
		w.engine.Start(context.Background())
		w.google.await(t, opList, 2)
		insert.release()
		wantEqual(t, "state", receive(t, result, "Confirm").State, store.Cancelled)
		w.passed()
		wantEqual(t, "calendar", w.google.ids(), []string{})
		wantEqual(t, "marks", []bool{w.booking(b.ID).Event, w.booking(other.ID).Event}, []bool{false, false})
	})
	t.Run("mail keeps no Confirm waiting", func(t *testing.T) {
		// The calendar is locked for a removal, not for all the errands.
		w := newWorld(t)
		b := w.held(thursday, "a@example.com")
		send := w.google.hold(t, opSend)
		w.engine.Start(context.Background())
		send.wait(t)
		result := make(chan error, 1)
		go func() { _, err := w.engine.Confirm(t.Context(), b.Link); result <- err }()
		w.must(receive(t, result, "Confirm"))
	})
	t.Run("no Confirm during a removal", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "a@example.com")
		other := w.scheduled(thursday.Add(time.Hour), "b@example.com")
		remove := w.google.hold(t, opDelete)
		_, err := w.engine.CancelLink(t.Context(), other.Link)
		w.must(err)
		remove.wait(t)
		w.google.on(opList, func(context.Context, request) verdict {
			select {
			case <-remove.open:
			default:
				t.Error("a Confirm went on during a removal")
			}
			return verdict{}
		})
		begun, result := make(chan struct{}), make(chan error, 1)
		go func() {
			close(begun)
			_, err := w.engine.Confirm(t.Context(), b.Link)
			result <- err
		}()
		<-begun
		for range 1000 {
			runtime.Gosched()
		}
		remove.release()
		w.must(receive(t, result, "Confirm"))
	})
}

func TestRemovalOfEventsWithoutACall(t *testing.T) {
	// R-L5GY-2ZWZ
	later := thursday.Add(time.Hour)
	for name, end := range map[string]struct {
		how   func(w *world, b store.Booking)
		state string
	}{
		"ended": {func(w *world, _ store.Booking) { w.clock.advance(store.HoldFor) }, store.Expired},
		"cancelled": {func(w *world, b store.Booking) {
			_, err := w.engine.CancelLink(w.t.Context(), b.Link)
			w.must(err)
		}, store.Cancelled},
		"corrected": {func(w *world, b store.Booking) {
			r := ask(later, "dana2@example.com")
			r.Fix = b.Fix
			_, err := w.engine.Request(w.t.Context(), client, r)
			w.must(err)
		}, store.Cancelled},
		"taken": {func(w *world, b store.Booking) {
			w.google.put("theirs", thursday, later)
			got, err := w.engine.Confirm(w.t.Context(), b.Link)
			w.must(err)
			wantEqual(w.t, "taken", got.Taken, true)
			w.google.remove("theirs")
		}, store.Cancelled},
	} {
		for answer, status := range map[string]int{"removed": 0, "404": 404, "410": 410} {
			t.Run(name+", then "+answer, func(t *testing.T) {
				w := newWorld(t)
				w.open(later)
				w.start()
				b := w.held(thursday, "dana@example.com")
				w.google.meets(meetNone)
				_, err := w.engine.Confirm(t.Context(), b.Link)
				wantErr(t, err, calls.ErrUnavailable)
				wantEqual(t, "calendar", w.google.ids(), []string{b.ID})

				w.google.fail(opDelete, 503)
				end.how(w, b)
				wantEqual(t, "state", w.booking(b.ID).State, end.state)
				for _, now := range []time.Time{w.clock.Now(), thursday.Add(-time.Minute), thursday, thursday.Add(72 * time.Hour)} {
					w.clock.set(now)
					w.google.forget()
					w.pass()
					if !slices.Contains(deleted(w), b.ID) {
						t.Errorf("no removal was tried at %v", now)
					}
					wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
				}
				w.google.on(opDelete, func(context.Context, request) verdict { return verdict{status: status} })
				w.pass()
				if status == 0 {
					wantEqual(t, "calendar once Google answers", w.google.ids(), []string{})
				}
				wantEqual(t, "mark", w.booking(b.ID).Event, false)
				w.google.forget()
				w.pass()
				wantEqual(t, "removals once it is gone", deleted(w), []string(nil))
			})
		}
	}
}

func deleted(w *world) []string {
	var ids []string
	for _, r := range w.google.log(opDelete) {
		ids = append(ids, r.id)
	}
	return ids
}

func TestDeletedEvents(t *testing.T) {
	// R-E8W6-FH5G
	w := newWorld(t)
	hour := func(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }
	listed := w.scheduled(hour(0), "a@example.com")
	gone := w.scheduled(hour(1), "b@example.com")
	w.google.remove(gone.ID)
	moved := w.scheduled(hour(2), "c@example.com")
	w.google.put(moved.ID, hour(5), hour(6))
	away := w.scheduled(hour(3), "d@example.com") // moved out of the days read
	w.google.put(away.ID, hour(24*60), hour(24*60+1))
	unknown := w.scheduled(hour(4), "e@example.com")
	w.google.remove(unknown.ID)
	free := w.scheduled(hour(6), "g@example.com") // moved, and marked free
	w.google.put(free.ID, hour(7), hour(8))
	w.google.free(free.ID)
	held := w.held(hour(5), "f@example.com")
	_, err := w.store.Mark(t.Context(), held.ID)
	w.must(err)
	w.drain()
	w.google.on(opGet, func(_ context.Context, r request) verdict {
		if r.id == unknown.ID {
			return verdict{status: 503}
		}
		return verdict{}
	})
	w.start()
	var asked []string
	for _, r := range w.google.log(opGet) {
		asked = append(asked, r.id)
	}
	wantEqual(t, "asked about", asked, []string{gone.ID, away.ID, unknown.ID, free.ID})
	for _, b := range []store.Booking{listed, moved, away, unknown, free} {
		got := w.booking(b.ID)
		wantEqual(t, "a call that stands", []any{got.State, got.Event, got.Start}, []any{store.Scheduled, true, b.Start})
	}
	got := w.booking(gone.ID)
	wantEqual(t, "the call deleted", []any{got.State, got.Event}, []any{store.Cancelled, false})
	wantEqual(t, "its hour", w.state(hour(1)), calls.Open)
	wantEqual(t, "removals", deleted(w), []string(nil))
	sent := w.google.recipients(t)
	slices.Sort(sent)
	owner := w.settings.OwnerEmail
	wantEqual(t, "emails", sent, []string{"b@example.com", owner, owner, owner, owner})
	kinds := w.finished("sent")
	slices.Sort(kinds)
	wantEqual(t, "kinds", kinds, []string{store.MailCancelled, store.MailOwnerCancelled, store.MailOwnerMoved, store.MailOwnerMoved, store.MailOwnerMoved})
	for b, to := range map[string]time.Time{listed.ID: {}, moved.ID: hour(5), away.ID: hour(24 * 60), unknown.ID: {}, free.ID: hour(7)} {
		wantEqual(t, "moved to", w.booking(b).Moved, to)
	}
	w.pass()
	wantEqual(t, "emails after another pass", len(w.google.messages()), 5)

	t.Run("an event of a whole day", func(t *testing.T) {
		// Asked about by id, for it is free, its date is one of the owner's zone.
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		w.drain()
		w.google.mu.Lock()
		w.google.events[b.ID] = event{"id": b.ID, "status": "confirmed", "transparency": "transparent",
			"start": map[string]any{"date": "2027-01-08"}, "end": map[string]any{"date": "2027-01-09"}}
		w.google.mu.Unlock()
		w.start()
		wantEqual(t, "moved to", w.booking(b.ID).Moved, time.Date(2027, 1, 8, 6, 0, 0, 0, time.UTC))
	})
	t.Run("moved again and again", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		w.drain()
		var want []string
		// found has two passes find the event at one time, and checks that the
		// owner is told of the time told, or of nothing when that is zero.
		found := func(what string, at, told time.Time) {
			t.Helper()
			w.google.put(b.ID, at, at.Add(time.Hour))
			w.pass()
			w.pass()
			if !told.IsZero() {
				about := b
				about.Moved = told
				want = append(want, w.built(store.MailOwnerMoved, about))
			}
			wantEqual(t, what, w.google.messages(), want)
			wantEqual(t, what+", the call", []any{w.booking(b.ID).State, w.booking(b.ID).Start}, []any{store.Scheduled, thursday})
		}
		w.start()
		found("moved", hour(5), hour(5))
		found("moved again", hour(6), hour(6))
		found("moved back", hour(0), time.Time{})
		found("moved once more", hour(6), hour(6))
		w.google.fail(opSend, 500)
		found("while Gmail does not answer", hour(7), time.Time{})
		found("moved while an email waits", hour(8), time.Time{})
		w.google.on(opSend, nil)
		w.clock.advance(2 * time.Minute)
		found("once it is sent", hour(8), hour(8))
	})
	t.Run("cancelled while the list is read", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		w.google.remove(b.ID)
		gate := w.google.hold(t, opList)
		w.engine.Start(context.Background())
		gate.wait(t)
		_, err := w.engine.CancelLink(t.Context(), b.Link)
		w.must(err)
		gate.release()
		w.passed()
		wantEqual(t, "asked about", len(w.google.log(opGet)), 0)
		wantEqual(t, "cancellations", len(w.recorded("booking.cancelled")), 1)
	})
	t.Run("scheduled once the list was asked for", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "a@example.com")
		w.start()
		w.google.on(opList, func(context.Context, request) verdict {
			w.google.on(opList, nil) // for the Confirm's own
			_, err := w.engine.Confirm(context.Background(), b.Link)
			if err != nil {
				t.Error(err)
			}
			// The answer is the one of before the event was added.
			w.google.remove(b.ID)
			return verdict{}
		})
		w.pass()
		wantEqual(t, "state", w.booking(b.ID).State, store.Scheduled)
		wantEqual(t, "asked about", len(w.google.log(opGet)), 0)
	})
}

func TestAMovedCallKeepsItsLink(t *testing.T) {
	// R-L6OU-GRNO
	w := newWorld(t)
	w.start()
	b := w.held(thursday, "dana@example.com")
	b, err := w.engine.Confirm(t.Context(), b.Link)
	w.must(err)
	w.pass()
	w.google.forget()
	w.google.move(b.ID, thursday.Add(3*time.Hour))
	moved := w.google.shown(t, b.ID)
	w.pass()
	w.pass()
	wantEqual(t, "moved to", w.booking(b.ID).Moved, thursday.Add(3*time.Hour))
	w.clock.set(thursday.Add(-calls.RemindBefore))
	w.pass()
	kinds := w.finished("sent")
	wantEqual(t, "the last email", kinds[len(kinds)-1], store.MailReminder)
	sent := w.google.messages()
	if said := texts(t, sent[len(sent)-1]); b.MeetURL == "" || !strings.Contains(said, w.google.link(b.ID)) || strings.Contains(said, standingCode) {
		t.Errorf("the reminder has the wrong link:\n%s", said)
	}
	w.clock.set(thursday.Add(time.Minute)) // the call has begun
	w.pass()
	now := w.booking(b.ID)
	wantEqual(t, "state and link", []string{now.State, now.MeetURL}, []string{store.Scheduled, b.MeetURL})
	wantEqual(t, "the event", w.google.shown(t, b.ID), moved)
	wantEqual(t, "changes asked of Google", len(w.google.log(opInsert, opPatch, opDelete)), 0)
}

func TestMovesAndMail(t *testing.T) {
	// R-EDRR-YK48 R-XO29-UBKF
	hour := func(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }
	about := func(w *world, b store.Booking, moved time.Time) string {
		w.t.Helper()
		b.Moved = moved
		return w.built(store.MailOwnerMoved, b)
	}
	t.Run("moved while Google takes the email", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		other := w.held(hour(1), "b@example.com")
		w.drain()
		w.google.put(b.ID, hour(5), hour(6))
		w.google.fail(opSend, 500)
		w.start()
		w.clock.advance(2 * time.Minute)

		// The errands of a cancellation try the email again.
		gate := w.google.hold(t, opSend)
		_, err := w.engine.CancelLink(t.Context(), other.Link)
		w.must(err)
		gate.wait(t)
		w.google.put(b.ID, hour(7), hour(8))
		w.begin()
		// The pass has nothing to wait for but the errands.
		awaitStack(t, []string{"sync.runtime_SemacquireMutex", "calls.(*Engine).pass"})
		gate.release()
		w.passed()
		wantEqual(t, "emails", w.google.messages(), []string{about(w, b, hour(5)), about(w, b, hour(7))})
	})
	t.Run("moved while a sent email cannot be removed", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		w.drain()
		w.google.put(b.ID, hour(5), hour(6))
		w.must(w.db.Write(t.Context(), execAll("CREATE TRIGGER keep BEFORE DELETE ON mails BEGIN SELECT RAISE(ABORT, 'refused'); END")))
		failure := telemetry.Attrs{"step": "mail"}
		w.start()
		w.wantRecorded("work.failed", failure)
		first := about(w, b, hour(5))
		w.google.put(b.ID, hour(7), hour(8))
		w.pass()
		// The pass meets the failure before it tells of the move, and its
		// errands meet it again.
		w.wantRecorded("work.failed", failure, failure, failure)
		wantEqual(t, "emails while it stays", w.google.messages(), []string{first})
		wantEqual(t, "moved to, as told", w.booking(b.ID).Moved, hour(5))
		w.must(w.db.Write(t.Context(), execAll("DROP TRIGGER keep")))
		w.pass()
		w.pass()
		wantEqual(t, "emails once it is gone", w.google.messages(), []string{first, about(w, b, hour(7))})
		wantEqual(t, "emails finished", w.finished("sent"), []string{store.MailOwnerMoved, store.MailOwnerMoved})
		w.wantRecorded("work.failed", failure, failure, failure)
		wantEqual(t, "left", w.drain(), []string{})
	})
}

func TestReminders(t *testing.T) {
	// R-XQI2-LV1T
	reminders := func(w *world) int {
		n := 0
		for _, e := range w.recorded("mail.finished") {
			if e.Attrs["kind"] == store.MailReminder {
				n++
			}
		}
		return n
	}
	t.Run("a day before", func(t *testing.T) {
		w := newWorld(t)
		w.scheduled(thursday, "dana@example.com")
		w.held(thursday.Add(time.Hour), "eve@example.com")
		w.start()
		w.clock.set(thursday.Add(-24*time.Hour - time.Second))
		w.pass()
		wantEqual(t, "over 24 hours before", reminders(w), 0)
		w.clock.advance(time.Second)
		w.pass()
		wantEqual(t, "24 hours before", reminders(w), 1)
		w.pass()
		w.clock.advance(time.Hour)
		w.pass()
		wantEqual(t, "later", reminders(w), 1)
		wantEqual(t, "the last email", w.google.recipients(t)[len(w.google.recipients(t))-1], "dana@example.com")
	})
	t.Run("each one of tomorrow, whatever comes before it", func(t *testing.T) {
		w := newWorldWith(t, 0)
		w.clock.set(thursday.Add(-24 * time.Hour))
		w.open(thursday.Add(-22 * time.Hour))
		w.held(thursday.Add(-21*time.Hour), "held@example.com")
		w.scheduled(thursday.Add(-20*time.Hour), "today@example.com")
		w.scheduled(thursday.Add(-time.Hour), "first@example.com")
		w.scheduled(thursday, "second@example.com")
		w.drain()
		w.start()
		wantEqual(t, "emails", w.finished("sent"), []string{store.MailReminder, store.MailReminder})
		wantEqual(t, "recipients", w.google.recipients(t), []string{"first@example.com", "second@example.com"})
	})
	// The visitor's zone is New York: its midnight is 05:00 UTC.
	midnight := time.Date(2027, 1, 7, 5, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		now  time.Time
		want []string
	}{
		"the evening before":     {midnight.Add(-time.Minute), []string{store.MailReminder}},
		"on the day of the call": {midnight, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.scheduled(thursday, "dana@example.com")
			w.drain()
			w.clock.set(c.now)
			w.google.fail(opSend, 500) // so that a reminder queued stays
			w.start()
			// One queued and then dropped as unwanted would count here too.
			wantEqual(t, "reminders", reminders(w), len(c.want))
			w.clock.advance(time.Hour) // what was put off is due again
			wantEqual(t, "emails", w.drain(), c.want)
		})
	}
	// late confirms a call of tomorrow 20 hours ahead and waits until its errands
	// have tried both emails, which Gmail answers with status, or takes for 0.
	late := func(t *testing.T, status int) (*world, store.Booking) {
		w := newWorldWith(t, 0)
		w.start()
		w.clock.set(thursday.Add(-20 * time.Hour))
		b := w.held(thursday, "dana@example.com")
		w.drain()
		if status != 0 {
			w.google.fail(opSend, status)
		}
		_, err := w.engine.Confirm(t.Context(), b.Link)
		w.must(err)
		w.google.await(t, opSend, 2) // the visitor's and the owner's
		return w, b
	}
	t.Run("after the scheduled email", func(t *testing.T) {
		w, b := late(t, 0)
		wantEqual(t, "reminders by Confirm's errands", reminders(w), 0)
		w.pass()
		wantEqual(t, "emails", w.finished("sent"), []string{store.MailScheduled, store.MailOwnerScheduled, store.MailReminder})
		wantEqual(t, "recipients", w.google.recipients(t), []string{b.Email, w.settings.OwnerEmail, b.Email})
		w.pass()
		wantEqual(t, "reminders after another pass", reminders(w), 1)
	})
	t.Run("never before a scheduled email that waits", func(t *testing.T) {
		w, _ := late(t, 500)
		w.pass()
		wantEqual(t, "reminders while it waits", reminders(w), 0)
		w.google.on(opSend, nil)
		w.clock.advance(2 * time.Minute)
		w.pass()
		wantEqual(t, "reminders when it is sent", reminders(w), 0)
		w.pass()
		wantEqual(t, "emails", w.finished("sent"), []string{store.MailScheduled, store.MailOwnerScheduled, store.MailReminder})
	})
	t.Run("after a scheduled email refused for what it is", func(t *testing.T) {
		w, _ := late(t, 400)
		w.google.on(opSend, nil)
		w.pass()
		wantEqual(t, "emails", w.finished("sent"), []string{store.MailReminder})
	})
	t.Run("not a call cancelled", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "dana@example.com")
		w.clock.set(thursday.Add(-20 * time.Hour))
		_, err := w.store.Cancel(t.Context(), b.ID, false)
		w.must(err)
		w.google.fail(opDelete, 500) // the booking keeps its hour
		w.start()
		wantEqual(t, "reminders", reminders(w), 0)
	})
}

func TestMail(t *testing.T) {
	// R-LMDS-T38Q
	hour := func(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }
	t.Run("in turn", func(t *testing.T) {
		w := newWorld(t)
		a := w.held(hour(0), "a@example.com")
		b := w.scheduled(hour(1), "b@example.com") // its confirmation is not wanted any more
		c := w.held(hour(2), "c@example.com")
		w.start()
		wantEqual(t, "sent", w.google.messages(), []string{
			w.built(store.MailConfirm, a), w.built(store.MailScheduled, b), w.built(store.MailOwnerScheduled, b), w.built(store.MailConfirm, c),
		})
		w.clock.advance(time.Hour)
		wantEqual(t, "left", w.drain(), []string{})
	})
	for name, failure := range map[string]verdict{"refused for what it is": {status: 400}, "failed": {status: 503}, "with no answer": {lost: true}} {
		t.Run("one "+name, func(t *testing.T) {
			w := newWorld(t)
			a, b := w.held(hour(0), "a@example.com"), w.held(hour(1), "b@example.com")
			tried := 0
			w.google.on(opSend, func(context.Context, request) verdict {
				if tried++; tried == 1 {
					return failure
				}
				return verdict{}
			})
			w.start()
			// R-XO29-UBKF: one that may have been sent has failed like any other.
			w.wantRecorded("mail.finished",
				telemetry.Attrs{"booking": a.ID, "kind": "confirm", "result": "failed", "attempts": int64(1)},
				telemetry.Attrs{"booking": b.ID, "kind": "confirm", "result": "sent", "attempts": int64(1)})
			wantEqual(t, "tried", tried, 2)
			w.pass()
			wantEqual(t, "tried at once", tried, 2)
			w.clock.advance(time.Hour) // so that the email must say less than two hours
			w.pass()
			wantEqual(t, "tried", tried, 3)
			sent := w.google.recipients(t)
			wantEqual(t, "the last two sent", sent[len(sent)-2:], []string{"b@example.com", "a@example.com"})
			// R-CLYD-WG50: it says how long is left now, not when the hold was made.
			messages := w.google.messages()
			wantEqual(t, "the email sent again", messages[len(messages)-1], w.built(store.MailConfirm, a))
		})
	}
	t.Run("which of them Gmail refused", func(t *testing.T) {
		for status, refused := range map[int]bool{400: true, 503: false, 403: false} {
			w := newWorld(t)
			call := w.scheduled(hour(0), "a@example.com")
			w.google.fail(opSend, status)
			w.start()
			wantEqual(t, "not sent", w.booking(call.ID).NotSent, refused)
			w.google.on(opSend, nil)
			w.clock.advance(2 * time.Minute)
			w.pass()
			wantEqual(t, "not sent once Gmail took it", w.booking(call.ID).NotSent, false)
		}
	})
	t.Run("one dropped is none sent", func(t *testing.T) {
		w := newWorld(t)
		call := w.scheduled(hour(0), "a@example.com")
		w.clock.set(hour(0).Add(-20 * time.Hour))
		w.google.fail(opSend, 400)
		w.start()
		w.pass() // which tries the reminder
		w.clock.set(hour(0).Add(-time.Hour))
		// On the day of the call the reminder is not wanted any more.
		w.pass()
		wantEqual(t, "dropped", w.finished("dropped"), []string{store.MailConfirm, store.MailReminder})
		wantEqual(t, "not sent", w.booking(call.ID).NotSent, true)
	})
	t.Run("a call cancelled before its email is sent", func(t *testing.T) {
		w := newWorld(t)
		call := w.scheduled(hour(0), "a@example.com")
		w.google.fail(opSend, 503)
		w.start()
		_, err := w.store.Cancel(t.Context(), call.ID, false)
		w.must(err)
		w.google.on(opSend, nil)
		w.clock.advance(2 * time.Minute)
		w.pass()
		sent := w.finished("sent")
		slices.Sort(sent)
		wantEqual(t, "sent", sent, []string{store.MailOwnerCancelled, store.MailOwnerScheduled})
	})
	t.Run("one at a time", func(t *testing.T) {
		w := newWorld(t)
		for n := range 4 {
			w.open(hour(n))
		}
		w.engine.Start(context.Background())
		errs := together(4, func(i int) error {
			who := []string{"a", "b", "c", "d"}[i]
			b, err := w.engine.Request(t.Context(), who, ask(hour(i), who+"@example.com"))
			if err != nil {
				return err
			}
			if _, err = w.engine.Confirm(t.Context(), b.Link); err != nil {
				return err
			}
			_, err = w.engine.CancelCall(t.Context(), b.ID)
			return err
		})
		w.must(errors.Join(errs...))
		w.passed()
		w.pass()
		wantEqual(t, "most at once", w.google.mostAtOnce(opSend), 1)
		told := map[string]int{}
		for _, to := range w.google.recipients(t) {
			told[to]++
		}
		for _, who := range []string{"a", "b", "c", "d"} {
			if told[who+"@example.com"] < 1 {
				t.Errorf("%s was not told of the cancellation", who)
			}
		}
	})
	t.Run("a pass beside a prompted errand", func(t *testing.T) {
		w := newWorld(t)
		w.open(hour(0))
		gate := w.google.hold(t, opSend)
		_, err := w.engine.Request(t.Context(), client, ask(hour(0), "a@example.com"))
		w.must(err)
		gate.wait(t)
		w.engine.Start(context.Background())
		w.google.await(t, opList, 2) // the Request's and the pass's
		for range 10000 {
			runtime.Gosched() // room for a pass that would not wait
		}
		gate.release()
		w.passed()
		wantEqual(t, "sent", w.google.recipients(t), []string{"a@example.com"})
		wantEqual(t, "most at once", w.google.mostAtOnce(opSend), 1)
	})
	t.Run("not sent again when its row cannot be removed", func(t *testing.T) {
		w := newWorld(t)
		w.held(hour(0), "a@example.com")
		w.must(w.db.Write(t.Context(), execAll("CREATE TRIGGER keep BEFORE DELETE ON mails BEGIN SELECT RAISE(ABORT, 'refused'); END")))
		w.start()
		w.pass()
		wantEqual(t, "sent", len(w.google.log(opSend)), 1)
		w.must(w.db.Write(t.Context(), execAll("DROP TRIGGER keep")))
		w.pass()
		wantEqual(t, "sent", len(w.google.log(opSend)), 1)
		wantEqual(t, "left", w.drain(), []string{})
	})
}

func TestMailWhileGmailRefuses(t *testing.T) {
	// R-LMDS-T38Q R-XO29-UBKF
	hour := func(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }
	// next is the email due now, none of the clock's doing.
	next := func(w *world) store.Mail {
		w.t.Helper()
		m, due, err := w.store.NextMail(w.t.Context())
		w.must(err)
		wantEqual(w.t, "an email is due", due, true)
		return m
	}
	results := func(w *world) []any {
		out := []any{}
		for _, e := range w.recorded("mail.finished") {
			out = append(out, e.Attrs["result"], e.Attrs["attempts"])
		}
		return out
	}
	t.Run("every email waits as it was", func(t *testing.T) {
		w := newWorld(t)
		w.held(hour(0), "a@example.com")
		w.google.fail(opSend, 500)
		w.start()
		w.held(hour(1), "b@example.com")
		w.clock.advance(2 * time.Minute)
		first := next(w)
		// Google refuses, then does not answer, then refuses again.
		for _, status := range []int{403, 503, 401} {
			w.google.fail(opSend, status)
			w.google.forget()
			w.pass()
			wantEqual(t, "tried", len(w.google.log(opSend)), 1)
			wantEqual(t, "the email due", next(w), first)
			wantEqual(t, "finished", results(w), []any{"failed", int64(1)})
		}
		w.google.on(opSend, nil)
		w.pass()
		wantEqual(t, "sent", w.google.recipients(t), []string{"b@example.com", "a@example.com"})
		wantEqual(t, "finished", results(w), []any{"failed", int64(1), "sent", int64(1), "sent", int64(2)})
	})
	t.Run("an email refused for what it is ends it", func(t *testing.T) {
		w := newWorld(t)
		w.held(hour(0), "a@example.com")
		w.held(hour(1), "b@example.com")
		w.google.fail(opSend, 403)
		w.start()
		tried := 0
		w.google.on(opSend, func(context.Context, request) verdict {
			if tried++; tried == 1 {
				return verdict{status: 400}
			}
			return verdict{status: 503}
		})
		w.pass()
		// No refusal stands for the second, so no answer is its own failure.
		wantEqual(t, "tried", tried, 2)
		wantEqual(t, "finished", results(w), []any{"failed", int64(1), "failed", int64(1)})
	})
	t.Run("one not wanted is dropped all the same", func(t *testing.T) {
		w := newWorld(t)
		w.held(hour(0), "a@example.com")
		w.google.fail(opSend, 403)
		w.start()
		w.scheduled(hour(1), "b@example.com")
		w.clock.advance(store.HoldFor)
		w.pass()
		// Neither confirmation is wanted any more, and the scheduled email is
		// refused, so the owner's is not tried.
		wantEqual(t, "finished", results(w), []any{"dropped", int64(0), "dropped", int64(0)})
		w.wantDenied("with emails waiting", opSend, 403, "")
		wantEqual(t, "tried", len(w.google.log(opSend)), 2)
		wantEqual(t, "left", w.drain(), []string{store.MailScheduled, store.MailOwnerScheduled})
	})
}

func TestRefusalUndoesNothing(t *testing.T) {
	// R-CJIL-4WNM
	calendarAndMail := []string{opList, opGet, opInsert, opPatch, opDelete, opSend}
	for name, c := range map[string]struct {
		ops    []string
		status int
		reason string
	}{
		"no token, 400":  {[]string{opToken}, 400, "invalid_grant"},
		"no token, 401":  {[]string{opToken}, 401, "invalid_client"},
		"every call 401": {calendarAndMail, 401, "authError"},
		"every call 403": {calendarAndMail, 403, "accessNotConfigured"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			call := w.scheduled(thursday, "a@example.com")
			gone := w.scheduled(thursday.Add(time.Hour), "b@example.com")
			w.drain()
			gone, err := w.store.Cancel(t.Context(), gone.ID, true)
			w.must(err)
			hold := w.held(thursday.Add(2*time.Hour), "c@example.com")
			for _, op := range c.ops {
				w.google.refuse(op, c.status, c.reason)
			}
			w.engine.Start(context.Background())
			for n := range 8 {
				if n > 0 {
					w.clock.advance(calls.Every)
					w.begin()
				}
				w.passed()
				got := w.engine.Google()
				wantEqual(t, "Google", got.State, calls.GoogleRefusing)
				wantEqual(t, "denied", []any{got.Denied.Status, got.Denied.Code}, []any{c.status, c.reason})
				wantEqual(t, "bookings", []store.Booking{w.booking(call.ID), w.booking(gone.ID), w.booking(hold.ID)}, []store.Booking{call, gone, hold})
			}
			wantEqual(t, "emails", w.google.recipients(t), []string{})
			for _, op := range c.ops {
				w.google.on(op, nil)
			}
			w.pass()
			w.wantGoogle("once it answers", calls.GoogleWorking)
			sent := w.google.recipients(t)
			slices.Sort(sent)
			wantEqual(t, "emails", sent, []string{"b@example.com", "c@example.com", w.settings.OwnerEmail})
			wantEqual(t, "calendar", w.google.ids(), []string{call.ID})
			wantEqual(t, "mark", w.booking(gone.ID).Event, false)
			wantEqual(t, "the call", w.booking(call.ID), call)
		})
	}
}

func TestErrandsFollowACall(t *testing.T) {
	// R-5UZI-KXU2
	t.Run("with no pass at all", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday, thursday.Add(time.Hour))
		b, err := w.engine.Request(t.Context(), client, ask(thursday, "dana@example.com"))
		w.must(err)
		w.google.awaitSent(t, 1) // the confirmation
		_, err = w.engine.Request(t.Context(), client, ask(thursday.Add(time.Hour), "dana@example.com"))
		wantErr(t, err, store.ErrHeld)
		w.google.awaitSent(t, 2) // the confirmation again
		_, err = w.engine.Confirm(t.Context(), b.Link)
		w.must(err)
		w.google.awaitSent(t, 4) // the visitor's and the owner's
		_, err = w.engine.Request(t.Context(), client, ask(thursday.Add(time.Hour), "dana@example.com"))
		wantErr(t, err, store.ErrAlready)
		w.google.awaitSent(t, 5) // the visitor's again
		_, err = w.engine.CancelLink(t.Context(), b.Link)
		w.must(err)
		w.google.await(t, opDelete, 1)
		w.google.awaitSent(t, 6) // the owner's again
		call := w.scheduled(thursday.Add(2*time.Hour), "eve@example.com")
		_, err = w.engine.CancelCall(t.Context(), call.ID)
		w.must(err)
		w.google.await(t, opDelete, 2)
		w.google.awaitSent(t, 9)
		wantEqual(t, "recipients", w.google.recipients(t)[:6],
			[]string{"dana@example.com", "dana@example.com", "dana@example.com", w.settings.OwnerEmail, "dana@example.com", w.settings.OwnerEmail})
	})
	t.Run("cancelled while an email is sent", func(t *testing.T) {
		w := newWorld(t)
		call := w.scheduled(thursday, "a@example.com")
		w.open(thursday.Add(time.Hour))
		gate := w.google.hold(t, opSend)
		_, err := w.engine.Request(t.Context(), client, ask(thursday.Add(time.Hour), "b@example.com"))
		w.must(err)
		gate.wait(t)
		_, err = w.engine.CancelCall(t.Context(), call.ID)
		w.must(err)
		gate.release()
		w.google.await(t, opDelete, 1)
	})
	t.Run("after a hold given up", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		lost := true
		w.google.on(opInsert, func(context.Context, request) verdict { return verdict{lost: lost} })
		_, err := w.engine.Confirm(t.Context(), b.Link)
		wantErr(t, err, calls.ErrUnavailable)
		w.google.put("theirs", thursday, thursday.Add(time.Hour))
		b, err = w.engine.Confirm(t.Context(), b.Link)
		w.must(err)
		wantEqual(t, "taken", b.Taken, true)
		w.google.await(t, opDelete, 1)
	})
	t.Run("while others run", func(t *testing.T) {
		w := newWorld(t)
		w.open(thursday, thursday.Add(time.Hour))
		gate := w.google.hold(t, opSend)
		_, err := w.engine.Request(t.Context(), client, ask(thursday, "a@example.com"))
		w.must(err)
		gate.wait(t)
		_, err = w.engine.Request(t.Context(), client, ask(thursday.Add(time.Hour), "b@example.com"))
		w.must(err)
		gate.release()
		w.google.awaitSent(t, 2)
	})
	t.Run("in a pass whose calendar did not answer", func(t *testing.T) {
		w := newWorld(t)
		w.held(thursday, "dana@example.com") // a due email, from before the start
		w.google.fail(opList, 500)
		w.start()
		wantEqual(t, "sent", w.google.recipients(t), []string{"dana@example.com"})

		b := w.scheduled(thursday.Add(time.Hour), "eve@example.com")
		_, err := w.store.Cancel(t.Context(), b.ID, false)
		w.must(err)
		w.drain()
		w.google.forget()
		w.pass()
		wantEqual(t, "removals", deleted(w), []string{b.ID})
		wantEqual(t, "order", w.google.ops(), []string{opList, opDelete})
	})
}

func TestMailFinishedAndWorkFailed(t *testing.T) {
	// R-XO29-UBKF
	w := newWorld(t)
	b := w.held(thursday, "a@example.com")
	finished := func(kind, result string, attempts int64) telemetry.Attrs {
		return telemetry.Attrs{"booking": b.ID, "kind": kind, "result": result, "attempts": attempts}
	}
	w.google.fail(opSend, 500)
	w.start()
	w.clock.advance(2 * time.Minute)
	w.pass()
	w.google.on(opSend, nil)
	w.clock.advance(4 * time.Minute)
	w.pass()
	wantMail := []telemetry.Attrs{
		finished("confirm", "failed", 1), finished("confirm", "failed", 2), finished("confirm", "sent", 3),
	}
	w.wantRecorded("mail.finished", wantMail...)
	w.wantRecorded("work.failed")

	// One that has failed once is no longer wanted when its hold has ended.
	w.google.fail(opSend, 500)
	b = w.held(thursday.Add(time.Hour), "b@example.com")
	w.pass()
	w.clock.advance(store.HoldFor)
	w.pass()
	w.wantRecorded("mail.finished", append(wantMail, finished("confirm", "failed", 1), finished("confirm", "dropped", 1))...)
	for _, e := range w.recorded("mail.finished") {
		wantEqual(t, "user", e.User, "")
	}

	t.Run("a refused scheduled email the reminder replaces", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		w.clock.set(thursday.Add(-20 * time.Hour))
		w.google.fail(opSend, 400)
		w.start()
		w.google.on(opSend, nil)
		w.pass()
		w.clock.advance(time.Hour) // what still waited would be due
		w.pass()
		of := func(kind, result string, attempts int64) telemetry.Attrs {
			return telemetry.Attrs{"booking": b.ID, "kind": kind, "result": result, "attempts": attempts}
		}
		w.wantRecorded("mail.finished", of("confirm", "dropped", 0), of("scheduled", "failed", 1), of("owner-scheduled", "failed", 1),
			of("reminder", "sent", 1), of("owner-scheduled", "sent", 2))
	})

	for name, status := range map[string]int{"failed": 500, "refused": 400} {
		t.Run("a "+name+" scheduled email that one sent again replaces", func(t *testing.T) {
			w := newWorld(t)
			b := w.scheduled(thursday, "a@example.com")
			w.open(thursday.Add(time.Hour))
			w.google.fail(opSend, status)
			w.start()
			w.google.on(opSend, nil)
			_, err := w.store.Hold(t.Context(), ask(thursday.Add(time.Hour), "a@example.com"))
			wantErr(t, err, store.ErrAlready)
			w.pass()
			w.clock.advance(time.Hour) // what still waited would be due
			w.pass()
			of := func(kind, result string, attempts int64) telemetry.Attrs {
				return telemetry.Attrs{"booking": b.ID, "kind": kind, "result": result, "attempts": attempts}
			}
			w.wantRecorded("mail.finished", of("confirm", "dropped", 0), of("scheduled", "failed", 1), of("owner-scheduled", "failed", 1),
				of("already-booked", "sent", 1), of("owner-scheduled", "sent", 2))
		})
	}

	steps := func(w *world) []string {
		steps := []string{}
		for _, e := range w.recorded("work.failed") {
			wantEqual(w.t, "attributes", len(e.Attrs), 1)
			step, _ := e.Attrs["step"].(string)
			steps = append(steps, step)
		}
		return steps
	}
	t.Run("the whole store", func(t *testing.T) {
		w := newWorld(t)
		w.db.SetFailing(true)
		w.start()
		w.settled()
		// A telling run and a starting run are beside the pass, so the step of
		// each is told at any point.
		told := steps(w)
		for _, step := range []string{"tracking", "starting"} {
			beside := slices.Index(told, step)
			if beside < 0 {
				t.Fatalf("steps %v", told)
			}
			told = slices.Delete(told, beside, beside+1)
		}
		wantEqual(t, "steps", told, []string{"counts", "calendar", "removal", "reminder", "mail"})
		w.wantGoogle("after no contact", calls.GoogleUnknown)
	})
	t.Run("one write of a move", func(t *testing.T) {
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		w.drain()
		w.google.put(b.ID, thursday.Add(time.Hour), thursday.Add(2*time.Hour))
		w.must(w.db.Write(t.Context(), execAll("CREATE TRIGGER refuse BEFORE UPDATE OF moved ON bookings BEGIN SELECT RAISE(ABORT, 'refused'); END")))
		w.start()
		wantEqual(t, "steps", steps(w), []string{"calendar"})
	})
	for step, c := range map[string]struct {
		prepare func(w *world)
		trigger string
	}{
		"counts": {
			func(w *world) {
				w.must(w.store.Admit(t.Context(), client))
				w.clock.advance(store.RequestWindow)
			},
			"DELETE ON counted",
		},
		"calendar": {
			func(w *world) { w.google.remove(w.scheduled(thursday, "a@example.com").ID) },
			"UPDATE OF state ON bookings",
		},
		"removal": {
			func(w *world) {
				_, err := w.store.Cancel(t.Context(), w.scheduled(thursday, "a@example.com").ID, false)
				w.must(err)
			},
			"UPDATE OF event ON bookings",
		},
		"reminder": {
			func(w *world) {
				w.scheduled(thursday, "a@example.com")
				w.clock.set(thursday.Add(-20 * time.Hour))
			},
			"UPDATE OF reminded ON bookings",
		},
		"mail": {
			func(w *world) { w.held(thursday, "a@example.com") },
			"DELETE ON mails",
		},
	} {
		t.Run("one write of "+step, func(t *testing.T) {
			w := newWorld(t)
			c.prepare(w)
			if step != "mail" {
				w.drain()
			}
			w.must(w.db.Write(t.Context(), execAll("CREATE TRIGGER refuse BEFORE "+c.trigger+" BEGIN SELECT RAISE(ABORT, 'refused'); END")))
			w.start()
			wantEqual(t, "steps", steps(w), []string{step})
			w.pass()
			wantEqual(t, "steps after another pass", steps(w), []string{step, step})
		})
	}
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
