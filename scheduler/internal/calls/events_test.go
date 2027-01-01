package calls_test

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// emitted returns the events the bus was brought, without what differs from one to
// the next whatever it tells.
func (w *world) emitted() []events.Event {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	w.must(w.cfg.Events.Flush(ctx))
	out := w.bus.Events()
	for i := range out {
		out[i].ID, out[i].Time = "", time.Time{}
	}
	return out
}

// bringing checks that do brings the bus exactly those events.
func (w *world) bringing(what string, do func(), want ...events.Event) {
	w.t.Helper()
	before := len(w.emitted())
	do()
	got := w.emitted()[before:]
	if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		w.t.Errorf("%s brings %v, want %v", what, got, want)
	}
}

func spelled(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// told is the event of that name about a call, which names nobody.
func told(name string, b store.Booking, start time.Time, confirmed, cancelled string) events.Event {
	return events.Event{Service: "scheduler", Name: name, Attrs: events.Attrs{"call": b.ID, "code": b.Tracking, "start": spelled(start), "confirmed": confirmed, "cancelled": cancelled}}
}

func TestTheEventsOfACall(t *testing.T) {
	// R-3L0C-JP6E
	// R-3M88-XGX3
	t.Parallel()
	for name, cancel := range cancels {
		for _, code := range []string{tracking, ""} {
			t.Run(fmt.Sprintf("cancelled %s, with the code %q", name, code), func(t *testing.T) {
				t.Parallel()
				bubble(t, func(t *testing.T) {
					w := newWorld(t)
					w.clock.zone = chicago() // whatever it is, an event is in UTC
					w.start()
					var b store.Booking
					w.bringing("a hold", func() { b = w.with(thursday, "dana@example.com", code, "") })
					wantEqual(t, "code", b.Tracking, code)

					w.clock.advance(3*time.Minute + 700*time.Millisecond)
					confirmed := spelled(w.clock.Now())
					w.bringing("a Confirm", func() {
						_, err := w.engine.Confirm(w.byOwner(), b.Link)
						w.must(err)
					}, told(trail.CallScheduled, b, thursday, confirmed, ""))
					w.clock.advance(time.Hour)
					w.bringing("another Confirm", func() { w.confirm(b) })
					w.bringing("a new length", func() { w.did(w.engine.SetLength(w.byOwner(), b.ID, 90)) })
					w.bringing("a move to the start it has", func() { w.did(w.engine.Move(w.byOwner(), b.ID, thursday)) })
					for _, to := range []time.Time{hourAfter(3), hourAfter(5), thursday} {
						w.bringing("a move", func() { w.did(w.engine.Move(w.byOwner(), b.ID, to.In(chicago()))) }, told(trail.CallMoved, b, to, confirmed, ""))
					}
					w.clock.advance(time.Hour)
					w.bringing("a cancellation", func() { cancel(w, b) }, told(trail.CallCancelled, b, thursday, confirmed, spelled(w.clock.Now())))
					w.bringing("what follows one", func() {
						_, err := w.engine.CancelLink(t.Context(), b.Link)
						wantErr(t, err, store.ErrNotCancellable)
						_, err = w.engine.CancelCall(t.Context(), b.ID)
						wantErr(t, err, store.ErrNotCancellable)
						_, err = w.engine.Move(t.Context(), b.ID, hourAfter(3))
						wantErr(t, err, calls.ErrGone)
						w.did(w.engine.Confirm(t.Context(), b.Link))
					})
				})
			})
		}
	}
}

func TestACallWhoseScheduledEmailGmailDoesNotAnswerFor(t *testing.T) {
	// R-3L0C-JP6E
	t.Parallel()
	for name, answer := range map[string]verdict{"no usable answer": {status: 503}, "its answer lost": {lost: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				b := w.with(thursday, "dana@example.com", tracking, "")
				w.google.on(opSend, func(context.Context, request) verdict { return answer })
				w.bringing("a Confirm", func() { w.confirm(b) }, told(trail.CallScheduled, b, thursday, spelled(w.clock.Now()), ""))
			})
		})
	}
}

func TestACallConfirmedAtNoKnownTime(t *testing.T) {
	// R-3M88-XGX3
	t.Parallel()
	changes := map[string]func(w *world, b store.Booking, confirmed string) events.Event{
		"moved": func(w *world, b store.Booking, confirmed string) events.Event {
			w.did(w.engine.Move(w.t.Context(), b.ID, hourAfter(3).In(chicago())))
			return told(trail.CallMoved, b, hourAfter(3), confirmed, "")
		},
	}
	for name, cancel := range cancels {
		changes["cancelled "+name] = func(w *world, b store.Booking, confirmed string) events.Event {
			cancel(w, b)
			return told(trail.CallCancelled, b, b.Start, confirmed, spelled(w.clock.Now()))
		}
	}
	for name, change := range changes {
		for _, c := range []struct {
			when string
			off  time.Duration // from the end of its hold to the change
		}{{"before its hold would have ended", -time.Minute}, {"after", time.Hour}} {
			t.Run(name+" "+c.when, func(t *testing.T) {
				t.Parallel()
				bubble(t, func(t *testing.T) {
					w := newWorld(t)
					w.clock.zone = chicago()
					b := w.scheduled(thursday, "dana@example.com")
					w.must(w.db.Write(t.Context(), func(tx *sql.Tx) error {
						_, err := tx.ExecContext(t.Context(), "UPDATE bookings SET confirmed = NULL")
						return err
					}))
					w.clock.set(b.HoldEnds.Add(c.off))
					confirmed := b.HoldEnds
					if c.off < 0 {
						confirmed = w.clock.Now()
					}
					want := change(w, b, spelled(confirmed))
					wantEqual(t, "events", w.emitted(), []events.Event{want})
				})
			})
		}
	}
}

func TestWhatBringsNoEvent(t *testing.T) {
	// R-3L0C-JP6E
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.bringing("a hold that ends", func() {
			b := w.with(thursday, "dana@example.com", tracking, "")
			w.clock.set(b.HoldEnds.Add(time.Minute))
			wantEqual(t, "state", w.booking(b.ID).State, store.Expired)
			w.did(w.engine.Confirm(t.Context(), b.Link))
			_, err := w.engine.CancelLink(t.Context(), b.Link)
			wantErr(t, err, store.ErrNotCancellable)
		})
		w.bringing("a hold given up", func() {
			b := w.with(thursday, "dana@example.com", tracking, "")
			_, err := w.engine.CancelCall(t.Context(), b.ID)
			wantErr(t, err, store.ErrNotCancellable)
			w.did(w.engine.CancelLink(t.Context(), b.Link))
		})
		var fixed store.Booking
		w.bringing("a hold corrected", func() {
			b := w.with(thursday, "dora@example.com", tracking, "")
			fixed = w.with(hourAfter(1), "dora@example.com", "", b.Fix)
			wantEqual(t, "state", w.booking(b.ID).State, store.Cancelled)
		})
		w.bringing("a Confirm Google does not do its part of", func() {
			w.google.fail(opInsert, 503)
			_, err := w.engine.Confirm(t.Context(), fixed.Link)
			wantErr(t, err, calls.ErrUnavailable)
			w.google.on(opInsert, nil)
			w.google.fail(opSend, 400)
			_, err = w.engine.Confirm(t.Context(), fixed.Link)
			wantErr(t, err, calls.ErrUnavailable)
			w.google.on(opSend, nil)
		})
		w.bringing("refused changes", func() {
			b := w.scheduled(hourAfter(3), "kim@example.com")
			w.scheduled(hourAfter(5), "lee@example.com")
			_, err := w.engine.Move(t.Context(), b.ID, hourAfter(5))
			wantErr(t, err, store.ErrTaken)
			_, err = w.engine.Move(t.Context(), b.ID, monday)
			wantErr(t, err, calls.ErrPast)
			w.google.fail(opPatch, 403)
			_, err = w.engine.Move(t.Context(), b.ID, hourAfter(7))
			wantErr(t, err, calls.ErrRefused)
			for _, unsure := range []verdict{{status: 503}, {lost: true}} {
				w.google.on(opPatch, func(context.Context, request) verdict { return unsure })
				_, err = w.engine.Move(t.Context(), b.ID, hourAfter(7))
				wantErr(t, err, calls.ErrUnsure)
			}
			w.google.on(opPatch, nil)
			w.google.put("lunch", hourAfter(8), hourAfter(9))
			_, err = w.engine.Move(t.Context(), b.ID, hourAfter(8))
			wantErr(t, err, calls.ErrBusy)
			w.clock.set(b.Start)
			_, err = w.engine.Move(t.Context(), b.ID, hourAfter(7))
			wantErr(t, err, calls.ErrBegun)
			_, err = w.engine.CancelCall(t.Context(), b.ID)
			wantErr(t, err, store.ErrNotCancellable)
		})
	})
}

// overtaken returns what comes of a change when another is made while Google is
// asked to do op for it.
func (w *world) overtaken(op string, change func(ctx context.Context) (store.Booking, error), other func()) (store.Booking, error) {
	w.t.Helper()
	gate := w.google.hold(w.t, op)
	under := begin(change)
	gate.wait(w.t)
	other()
	gate.release()
	return under.wait(w.t)
}

func TestTheEventsOfAChangeOvertaken(t *testing.T) {
	// R-3L0C-JP6E
	t.Parallel()
	for name, c := range map[string]struct {
		end   func(w *world, b store.Booking)
		state string
	}{
		"cancelled": {cancels["by the visitor"], store.Cancelled},
		"corrected": {func(w *world, b store.Booking) { w.with(hourAfter(1), b.Email, "", b.Fix) }, store.Cancelled},
		// The clock is set ahead to its hour, so that Google still has time to answer.
		"ended": {func(w *world, b store.Booking) { w.clock.ahead.Add(int64(b.Start.Sub(w.clock.Now()))) }, store.Expired},
	} {
		for what, op := range map[string]string{"its event is made": opInsert, "its scheduled email is sent": opSend} {
			t.Run("a hold "+name+" while "+what, func(t *testing.T) {
				t.Parallel()
				bubble(t, func(t *testing.T) {
					w := newWorld(t)
					b := w.with(thursday, "dana@example.com", tracking, "")
					w.start() // which sends the email that asks to confirm
					w.bringing("it", func() {
						got, err := w.overtaken(op, func(ctx context.Context) (store.Booking, error) { return w.engine.Confirm(ctx, b.Link) }, func() { c.end(w, b) })
						w.must(err)
						wantEqual(t, "state", got.State, c.state)
					})
				})
			})
		}
	}
	for name, cancel := range cancels {
		t.Run("a call cancelled "+name+" while its event is moved", func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				b := w.scheduled(thursday, "dana@example.com")
				w.start()
				at := spelled(w.clock.Now())
				w.bringing("it", func() {
					_, err := w.overtaken(opPatch, func(ctx context.Context) (store.Booking, error) { return w.engine.Move(ctx, b.ID, hourAfter(3)) }, func() { cancel(w, b) })
					wantErr(t, err, calls.ErrGone)
				}, told(trail.CallCancelled, b, thursday, at, at))
			})
		})
	}
}

func TestAChangeTheStoreFailsBringsNoEvent(t *testing.T) {
	// R-3L0C-JP6E
	t.Parallel()
	// What the store refuses: the change itself, or the email written after it.
	for what, refused := range map[string]string{"the change": "UPDATE OF start, confirmed, cancelled ON bookings", "its email": "INSERT ON mails"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				run := func(q string) {
					t.Helper()
					w.must(w.db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.ExecContext(t.Context(), q); return err }))
				}
				b := w.with(thursday, "dana@example.com", tracking, "")
				confirmed := spelled(w.clock.Now())
				for _, c := range []struct {
					name string
					do   func() (store.Booking, error)
					want events.Event
				}{
					{"a Confirm", func() (store.Booking, error) { return w.engine.Confirm(t.Context(), b.Link) }, told(trail.CallScheduled, b, thursday, confirmed, "")},
					{"a move", func() (store.Booking, error) { return w.engine.Move(t.Context(), b.ID, hourAfter(3)) }, told(trail.CallMoved, b, hourAfter(3), confirmed, "")},
					{"a cancellation", func() (store.Booking, error) { return w.engine.CancelLink(t.Context(), b.Link) }, told(trail.CallCancelled, b, hourAfter(3), confirmed, confirmed)},
				} {
					run("CREATE TRIGGER refuse BEFORE " + refused + " BEGIN SELECT RAISE(ABORT, 'refused'); END")
					w.bringing(c.name+" the store fails", func() {
						_, err := c.do()
						wantErr(t, err, store.ErrUnreachable)
					})
					run("DROP TRIGGER refuse")
					w.bringing(c.name+" made after all", func() { w.did(c.do()) }, c.want)
				}
			})
		})
	}
}

func TestEventsInTheOrderOfTheChanges(t *testing.T) {
	// R-3L0C-JP6E
	t.Parallel()
	// One change after the other, each overtaken as its event is made, if it can be.
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		// The store notes each change as it makes it.
		w.must(w.db.Write(t.Context(), func(tx *sql.Tx) error {
			for _, q := range []string{
				"CREATE TABLE made (n INTEGER PRIMARY KEY, name TEXT, call TEXT)",
				"CREATE TRIGGER became AFTER UPDATE OF state ON bookings WHEN new.state <> old.state BEGIN INSERT INTO made (name, call) VALUES ('call.' || new.state, new.id); END",
				"CREATE TRIGGER went AFTER UPDATE OF start ON bookings WHEN new.start <> old.start BEGIN INSERT INTO made (name, call) VALUES ('call.moved', new.id); END",
			} {
				if _, err := tx.ExecContext(t.Context(), q); err != nil {
					return err
				}
			}
			return nil
		}))
		b := w.held(thursday, "dana@example.com")
		changes := []func() (store.Booking, error){
			func() (store.Booking, error) { return w.engine.Confirm(t.Context(), b.Link) },
			func() (store.Booking, error) { return w.engine.Move(t.Context(), b.ID, hourAfter(1)) },
			func() (store.Booking, error) { return w.engine.CancelLink(t.Context(), b.Link) },
		}
		for n, change := range changes {
			other := w.scheduled(hourAfter(3+2*n), fmt.Sprintf("other%d@example.com", n))
			overtaken := make(chan error, 1)
			// The other change has the time that several like it take in another world,
			// where nothing is in their way.
			aside := newWorld(t)
			var chances []store.Booking
			for n := range 7 {
				chances = append(chances, aside.scheduled(hourAfter(n), fmt.Sprintf("aside%d@example.com", n)))
			}
			// The first to ask the emitter's time is the one that makes the event of
			// the change. It goes on once the other change has been made or has had its
			// chance.
			var asked atomic.Bool
			w.cfg.Events = w.emitter(func() time.Time {
				if !asked.Swap(true) {
					go func() {
						_, err := w.engine.CancelLink(t.Context(), other.Link)
						overtaken <- err
					}()
					for _, b := range chances {
						if len(overtaken) > 0 {
							break
						}
						aside.did(aside.engine.CancelLink(t.Context(), b.Link))
					}
				}
				return w.clock.Now()
			})
			w.engine = w.newEngine()
			w.must(w.db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), "DELETE FROM made")
				return err
			}))
			before := len(w.bus.Events())
			w.did(change())
			w.must(<-overtaken)

			var made, brought []string
			w.must(w.db.Read(t.Context(), func(tx *sql.Tx) error {
				rows, err := tx.QueryContext(t.Context(), "SELECT name || ' ' || call FROM made ORDER BY n")
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					var one string
					if err := rows.Scan(&one); err != nil {
						return err
					}
					made = append(made, one)
				}
				return rows.Err()
			}))
			for _, e := range w.emitted()[before:] {
				brought = append(brought, fmt.Sprint(e.Name, " ", e.Attrs["call"]))
			}
			wantEqual(t, "changes", len(made), 2)
			wantEqual(t, "events", brought, made)
		}
	})
}

func TestTimeBringsNoEvent(t *testing.T) {
	// R-0NO2-50OW
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		w.scheduled(thursday, "dana@example.com")
		cancelled := w.scheduled(hourAfter(1), "kim@example.com")
		_, err := w.store.Cancel(t.Context(), cancelled.ID, true)
		w.must(err)
		w.with(hourAfter(3), "lee@example.com", tracking, "")
		w.start()
		// Past the end of the hold, the reminder, the last email and the call itself.
		for range 5 {
			w.clock.advance(24 * time.Hour)
			w.restart()
		}
		wantEqual(t, "events", len(w.emitted()), 0)
	})
}
