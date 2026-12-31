package calls_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// request asks the engine for an hour, as a client that never met its limit.
func (w *world) request(start time.Time, email, fix string) (store.Booking, error) {
	w.t.Helper()
	r := ask(start, email)
	r.Fix = fix
	return w.engine.Request(w.t.Context(), email+start.String(), r)
}

// wantSent checks which emails were sent after the first n, in any order.
func (w *world) wantSent(n int, want ...string) {
	w.t.Helper()
	got := w.google.messages()[n:]
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		w.t.Errorf("emails sent:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// linkless has a Confirm of a hold put its event on the calendar and fail for
// want of a Meet link, which Google makes again from then on.
func (w *world) linkless(b store.Booking) {
	w.t.Helper()
	w.google.meets(meetNone)
	_, _ = w.engine.Confirm(w.t.Context(), b.Link)
	w.google.meets(meetMade)
	wantEqual(w.t, "calendar after a try", w.google.ids(), []string{b.ID})
}

func TestHold(t *testing.T) {
	// R-Z9O7-O422
	w := newWorld(t)
	w.open(thursday)
	w.start()
	typed := visitor.Fields{Name: " Dana \t Visitor ", Email: " dana@example.com ", Phone: "218-555-0142 ", Note: " a made-up\r\nnote "}
	body, err := json.Marshal(map[string]string{
		"time": when.ID(thursday), "zone": "Asia/Tokyo",
		"name": typed.Name, "email": typed.Email, "phone": typed.Phone, "note": typed.Note,
	})
	w.must(err)
	visitor.New(visitor.Config{Calls: w.engine, Settings: w.settings, Now: w.clock.Now}).ServeHTTP(httptest.NewRecorder(),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/visitor/hold", strings.NewReader(string(body))))
	w.pass()

	hours, err := w.engine.Hours(t.Context(), thursday)
	w.must(err)
	if len(hours) != 1 || hours[0].State != calls.Held {
		t.Fatalf("hours %+v, want the one held", hours)
	}
	b := *hours[0].Booking
	wantEqual(t, "details", visitor.Fields{Name: b.Name, Email: b.Email, Phone: b.Phone, Note: b.Note}, visitor.Clean(typed))
	wantEqual(t, "zone", b.Zone, "Asia/Tokyo")
	w.wantSent(0, w.built(store.MailConfirm, b))
	wantEqual(t, "calendar", w.google.ids(), []string{})
}

func TestTheOwnerIsNotToldOfAHold(t *testing.T) {
	// R-ZAW4-1VSR
	for name, end := range map[string]func(w *world, b store.Booking){
		"given up": func(w *world, b store.Booking) {
			_, err := w.engine.CancelLink(w.t.Context(), b.Link)
			w.must(err)
		},
		"corrected": func(w *world, b store.Booking) {
			_, err := w.request(thursday, "eve@example.com", b.Fix)
			w.must(err)
		},
		"never confirmed": func(w *world, _ store.Booking) {
			w.clock.advance(store.HoldFor)
		},
		"its hour taken": func(w *world, b store.Booking) {
			w.google.put("theirs", thursday, hourAfter(1))
			_, err := w.engine.Confirm(w.t.Context(), b.Link)
			w.must(err)
		},
		"its event deleted": func(w *world, b store.Booking) {
			w.linkless(b)
			w.google.remove(b.ID)
			_, err := w.engine.Confirm(w.t.Context(), b.Link)
			w.must(err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.open(thursday) // the only opened time there is
			w.start()
			b, err := w.request(thursday, "dana@example.com", "")
			w.must(err)
			w.pass()
			end(w, b)
			w.pass()
			if state := w.booking(b.ID).State; state != store.Cancelled && state != store.Expired {
				t.Errorf("the hold is %s, want it ended", state)
			}
			to := w.google.recipients(t)
			if len(to) == 0 || slices.Contains(to, w.settings.OwnerEmail) {
				t.Errorf("emails to %v, want some and none to the owner", to)
			}
		})
	}
}

func TestAnAddressThatHasABooking(t *testing.T) {
	// R-ZC40-FNJG
	for kind, book := range map[string]func(w *world) store.Booking{
		store.MailConfirm: func(w *world) store.Booking { return w.held(thursday, "dana@example.com") },
		// Its event covers the hour that is asked for as well.
		store.MailAlready: func(w *world) store.Booking {
			b := w.scheduled(thursday, "dana@example.com")
			w.google.span(b.ID, thursday, hourAfter(2))
			return b
		},
	} {
		t.Run(kind, func(t *testing.T) {
			w := newWorld(t)
			b := book(w)
			w.open(hourAfter(1))
			w.start()
			w.clock.advance(time.Hour)
			n := len(w.google.messages())
			if _, err := w.request(hourAfter(1), "Dana@Example.com", ""); err == nil {
				t.Error("a second hour was held")
			}
			w.pass()
			w.wantSent(n, w.built(kind, b))
			wantEqual(t, "the booking", w.booking(b.ID), b)
		})
	}
}

func TestCorrection(t *testing.T) {
	// R-ZDBW-TFA5
	for name, start := range map[string]time.Time{"at its hour": thursday, "to another hour": hourAfter(1)} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.open(thursday, hourAfter(1), hourAfter(3))
			w.held(hourAfter(2), "eve@example.com")
			w.google.put("theirs", hourAfter(3), hourAfter(4))
			old, err := w.request(thursday, "dana@exmple.com", "")
			w.must(err)
			w.clock.advance(time.Hour)
			for _, none := range []time.Time{hourAfter(2), hourAfter(3)} {
				if _, err := w.request(none, "dana@example.com", old.Fix); err == nil {
					t.Error("a taken hour was held")
				}
				wantEqual(t, "the hold", w.booking(old.ID), old)
			}

			b, err := w.request(start, "dana@example.com", old.Fix)
			w.must(err)
			wantEqual(t, "the new hold", []string{b.State, b.Email, when.ID(b.Start)}, []string{store.Held, "dana@example.com", when.ID(start)})
			wantEqual(t, "its end", b.HoldEnds.UTC(), w.clock.Now().Add(store.HoldFor))
			if b.Link == old.Link || b.Fix == old.Fix {
				t.Error("the new hold has a secret of the old one")
			}
			found, err := w.engine.Find(t.Context(), old.Link)
			w.must(err)
			wantEqual(t, "by the old link", []string{found.ID, found.State}, []string{old.ID, store.Cancelled})
			_, _ = w.engine.Confirm(t.Context(), old.Link)
			wantEqual(t, "states after the old link's Confirm", []string{w.booking(old.ID).State, w.booking(b.ID).State}, []string{store.Cancelled, store.Held})
			wantEqual(t, "calendar", w.google.ids(), []string{"theirs"})
			w.confirm(b)
		})
	}
}

func TestMidnight(t *testing.T) {
	// R-ZEJT-770U
	w := newWorld(t)
	w.open(thursday, hourAfter(1), hourAfter(2))
	w.clock.set(time.Date(2027, 1, 5, 23, 30, 0, 0, chicago()))
	confirmed, err := w.request(thursday, "dana@example.com", "")
	w.must(err)
	corrected, err := w.request(hourAfter(1), "eve@exmple.com", "")
	w.must(err)
	w.clock.set(time.Date(2027, 1, 6, 0, 30, 0, 0, chicago()))
	w.confirm(confirmed)
	wantEqual(t, "another hour", w.state(hourAfter(2)), calls.Soon)
	if _, err := w.request(hourAfter(2), "eve@example.com", corrected.Fix); err == nil {
		t.Error("another hour was held that is too soon")
	}
	b, err := w.request(hourAfter(1), "eve@example.com", corrected.Fix)
	w.must(err)
	wantEqual(t, "the corrected hold", []string{b.State, b.Email}, []string{store.Held, "eve@example.com"})
}

func TestConfirm(t *testing.T) {
	// R-ZFRP-KYRJ R-VJDE-I66Q
	w := newWorld(t)
	w.open(thursday, hourAfter(1))
	w.start()
	links := map[string]bool{}
	for start, email := range map[time.Time]string{thursday: "dana@example.com", hourAfter(1): "eve@example.com"} {
		b, err := w.request(start, email, "")
		w.must(err)
		// The last reading had the hour blocked, which it no longer is.
		w.google.put("theirs", start, start.Add(time.Hour))
		w.pass()
		w.google.remove("theirs")
		wantEqual(t, "links made while it was held", len(w.google.made(b.ID)), 0)

		w.confirm(b)
		w.google.mu.Lock()
		from, to := w.google.events[b.ID].span()
		said := []any{w.google.events[b.ID]["summary"], w.google.events[b.ID]["description"]}
		w.google.mu.Unlock()
		title, description := mails.Event(b)
		wantEqual(t, "the event's words", said, []any{title, description})
		wantEqual(t, "the event's hour", []time.Time{from.UTC(), to.UTC()}, []time.Time{start, start.Add(time.Hour)})
		link := w.booking(b.ID).MeetURL
		wantEqual(t, "links made for its event", w.google.made(b.ID), []string{link})
		links[link] = true
	}
	wantEqual(t, "calendar", len(w.google.ids()), 2)
	wantEqual(t, "different links", len(links), 2)
}

func TestConfirmOfATakenHour(t *testing.T) {
	// R-G282-9N43
	for name, take := range map[string]func(w *world, b store.Booking){
		"an event blocks it": func(w *world, _ store.Booking) { w.google.put("theirs", thursday, hourAfter(1)) },
		"its event was deleted": func(w *world, b store.Booking) {
			w.linkless(b)
			w.google.remove(b.ID)
		},
		"its event was deleted after a refusal that left it": func(w *world, b store.Booking) {
			w.google.fail(opDelete, 503)
			w.refuses(b, verdict{status: 400})
			w.google.on(opDelete, nil)
			w.google.remove(b.ID)
		},
		"its event was deleted once it was put back": func(w *world, b store.Booking) {
			w.refuses(b, verdict{status: 400})
			w.google.on(opSend, func(context.Context, request) verdict {
				w.db.SetFailing(true) // so that no call is recorded
				return verdict{status: 503}
			})
			_, err := w.engine.Confirm(w.t.Context(), b.Link)
			wantErr(w.t, err, store.ErrUnreachable)
			w.db.SetFailing(false)
			w.google.on(opSend, nil)
			w.google.remove(b.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			w.open(hourAfter(1))
			w.drain()
			take(w, b)
			_, err := w.engine.Confirm(t.Context(), b.Link)
			w.must(err)
			wantTaken := func(when string) {
				t.Helper()
				found, err := w.engine.Find(t.Context(), b.Link)
				w.must(err)
				wantEqual(t, "state and taken "+when, []any{found.State, found.Taken}, []any{store.Cancelled, true})
			}
			wantTaken("at once")
			if slices.Contains(w.google.ids(), b.ID) {
				t.Error("its event is on the calendar")
			}
			next, err := w.request(hourAfter(1), "dana@example.com", "")
			w.must(err)
			w.pass()
			w.wantSent(0, w.built(store.MailConfirm, next))
			w.clock.set(hourAfter(48))
			wantTaken("after the hour")
			w.restart()
			wantTaken("after a restart")
		})
	}
}

func TestConfirmWhileGoogleFails(t *testing.T) {
	// R-JTNC-U4EC
	for name, fail := range map[string]func(g *fakeGoogle){
		"the list refused":    func(g *fakeGoogle) { g.fail(opList, 403) },
		"the list failing":    func(g *fakeGoogle) { g.fail(opList, 503) },
		"the event refused":   func(g *fakeGoogle) { g.fail(opInsert, 403) },
		"the event not taken": func(g *fakeGoogle) { g.fail(opInsert, 400) },
		"the event failing":   func(g *fakeGoogle) { g.fail(opInsert, 503) },
		"the event's answer lost": func(g *fakeGoogle) {
			g.on(opInsert, func(context.Context, request) verdict { return verdict{lost: true} })
		},
		"no link":            func(g *fakeGoogle) { g.meets(meetNone) },
		"a link that fails":  func(g *fakeGoogle) { g.meets(meetFailed) },
		"a link never ready": func(g *fakeGoogle) { g.meets(meetPending) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			w.drain()
			fail(w.google)
			_, _ = w.engine.Confirm(t.Context(), b.Link)
			w.pass()
			now := w.booking(b.ID)
			now.Event = b.Event // that there may be an event is not the hold's
			wantEqual(t, "the hold", now, b)
			w.wantSent(0)

			w.google.on(opList, nil)
			w.google.on(opInsert, nil)
			w.google.meets(meetMade)
			w.confirm(b)
			link := w.google.link(b.ID)
			wantEqual(t, "its link", w.booking(b.ID).MeetURL, link)
			if link == "" {
				t.Error("the event has no link")
			}
		})
	}
}

// refusals are the ways Gmail clearly refuses an email.
var refusals = map[string]verdict{
	"the message": {status: 400}, "the scheduler": {status: 403, reason: "accessNotConfigured"}, "the token": {status: 401},
}

// refuses has a Confirm of a hold fail because Gmail answers so, which it no
// longer does afterwards.
func (w *world) refuses(b store.Booking, answer verdict) {
	w.t.Helper()
	w.google.refuse(opSend, answer.status, answer.reason)
	_, err := w.engine.Confirm(w.t.Context(), b.Link)
	wantErr(w.t, err, calls.ErrUnavailable)
	w.google.on(opSend, nil)
}

func TestConfirmThatGmailRefuses(t *testing.T) {
	// R-N18O-3V1U
	for name, refusal := range refusals {
		t.Run("for "+name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			w.drain()
			w.refuses(b, refusal)
			wantEqual(t, "emails tried", w.tries(), 1)
			wantEqual(t, "calendar", w.google.ids(), []string{})
			wantEqual(t, "the hold", w.booking(b.ID), b)
			w.pass()
			w.passAfter(time.Hour)
			wantEqual(t, "the hold later", w.booking(b.ID), b)
			w.wantSent(0)
			wantEqual(t, "calls told of", len(w.recorded(trail.BookingScheduled)), 0)
		})
	}
}

func TestAnEventThatStaysAfterARefusal(t *testing.T) {
	// R-JA6W-JJBA
	for name, failure := range map[string]verdict{"refused": {status: 403}, "failing": {status: 503}} {
		t.Run("its removal "+name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			w.drain()
			w.google.fail(opDelete, failure.status)
			w.refuses(b, verdict{status: 400})
			w.google.on(opDelete, nil)
			w.clock.advance(store.HoldFor)
			wantEqual(t, "its hour until the event is gone", w.state(thursday), calls.Blocked)
			w.pass()
			wantEqual(t, "calendar", w.google.ids(), []string{})
		})
	}
}

func TestConfirmAgainAfterARefusal(t *testing.T) {
	// R-N2GK-HMSJ
	again := func(w *world, b store.Booking) { _, _ = w.engine.Confirm(w.t.Context(), b.Link) }
	for name, between := range map[string]func(w *world, b store.Booking){
		"at once":         func(*world, store.Booking) {},
		"after a pass":    func(w *world, _ store.Booking) { w.pass() },
		"after a restart": func(w *world, _ store.Booking) { w.restart() },
		"after another":   func(w *world, b store.Booking) { w.refuses(b, verdict{status: 400}) },
		"after the calendar failed": func(w *world, b store.Booking) {
			w.google.fail(opPatch, 503)
			again(w, b)
			w.google.on(opPatch, nil)
		},
		"after the calendar's answer was lost": func(w *world, b store.Booking) {
			w.google.on(opPatch, func(context.Context, request) verdict { return verdict{lost: true} })
			again(w, b)
			w.google.on(opPatch, nil)
		},
		"after one whose event could not be taken off": func(w *world, b store.Booking) {
			w.google.fail(opDelete, 503)
			w.refuses(b, verdict{status: 400})
			w.google.on(opDelete, nil)
		},
		"after the store failed as the event was taken off": func(w *world, b store.Booking) {
			w.google.on(opDelete, func(context.Context, request) verdict {
				w.db.SetFailing(true)
				return verdict{}
			})
			w.refuses(b, verdict{status: 400})
			w.db.SetFailing(false)
			w.google.on(opDelete, nil)
		},
	} {
		for how, refusal := range refusals {
			t.Run(name+", "+how+" refused", func(t *testing.T) {
				w := newWorld(t)
				w.start()
				b := w.held(thursday, "dana@example.com")
				w.drain()
				w.refuses(b, refusal)
				between(w, b)
				w.confirm(b)
				w.pass()
				b = w.booking(b.ID)
				wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
				wantEqual(t, "links made", w.google.made(b.ID), []string{b.MeetURL})
				w.wantSent(0, w.built(store.MailScheduled, b), w.built(store.MailOwnerScheduled, b))
			})
		}
	}
	t.Run("pressed twice at once", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.drain()
		w.answering(verdict{status: 400})
		together(2, func() { _, _ = w.engine.Confirm(context.Background(), b.Link) })
		w.start()
		b = w.booking(b.ID)
		wantEqual(t, "state", b.State, store.Scheduled)
		wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
		wantEqual(t, "links made", w.google.made(b.ID), []string{b.MeetURL})
		w.wantSent(0, w.built(store.MailScheduled, b), w.built(store.MailOwnerScheduled, b))
	})
}

func TestConfirmWithoutAnAnswerOfGmail(t *testing.T) {
	// R-J3N2-AL95
	for name, failure := range map[string]verdict{"fails": {status: 503}, "does not know": {status: 502}, "gives no answer": {lost: true}} {
		t.Run("Gmail "+name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			w.drain()
			w.sentTo(b.Email, failure)
			w.confirm(b)
			w.pass()
			b = w.booking(b.ID)
			wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
			tries := func() int {
				return len(slices.DeleteFunc(w.google.log(opSend), func(r request) bool { return addressee(t, message(r.body)) != b.Email }))
			}
			for n, minutes := range []time.Duration{2, 4} {
				w.passAfter(minutes*time.Minute - time.Second)
				wantEqual(t, "tries before the delay is over", tries(), n+1)
				w.passAfter(time.Second)
				wantEqual(t, "tries after it", tries(), n+2)
			}
			w.google.on(opSend, nil)
			n := len(w.google.messages())
			w.passAfter(8 * time.Minute)
			w.wantSent(n, w.built(store.MailScheduled, b))
		})
	}
}

func TestGmailHasUntilConfirmWithin(t *testing.T) {
	// R-M1VL-0IJP
	for name, asked := range map[string]bool{"while Gmail is asked": true, "before it is": false} {
		t.Run("run out "+name, func(t *testing.T) {
			w := newWorld(t)
			b := w.held(thursday, "dana@example.com")
			w.drain()
			list, send := w.google.hold(t, opList), newGate(t)
			w.google.on(opSend, func(ctx context.Context, _ request) verdict {
				if !asked {
					return verdict{}
				}
				send.arrived <- struct{}{}
				select {
				case <-send.open:
				case <-ctx.Done():
				}
				return verdict{}
			})
			done := make(chan error, 1)
			go func() { _, err := w.engine.Confirm(context.Background(), b.Link); done <- err }()
			list.wait(t)
			receive(t, w.begun, "the timer to begin with the confirmation")
			if !asked {
				w.late <- w.clock.Now()
			}
			list.release()
			if asked {
				send.wait(t)
				wantEqual(t, "state while Gmail has time", w.booking(b.ID).State, store.Held)
				w.late <- w.clock.Now()
			}
			w.must(receive(t, done, "Confirm"))
			b = w.booking(b.ID)
			wantEqual(t, "state", b.State, store.Scheduled)
			send.release()
			w.start()
			w.wantSent(0, w.built(store.MailOwnerScheduled, b))
			w.passAfter(2 * time.Minute)
			w.wantSent(1, w.built(store.MailScheduled, b))
		})
	}
	t.Run("counted while another confirmation is under way", func(t *testing.T) {
		w := newWorld(t)
		holds := []store.Booking{w.held(thursday, "dana@example.com"), w.held(hourAfter(1), "eve@example.com")}
		w.drain()
		list, done := w.google.hold(t, opList), make(chan error, len(holds))
		for _, b := range holds {
			go func() { _, err := w.engine.Confirm(context.Background(), b.Link); done <- err }()
		}
		for range holds {
			receive(t, w.begun, "the timer to begin with each confirmation")
		}
		list.release()
		for range holds {
			w.must(receive(t, done, "Confirm"))
		}
	})
}

// bubble runs a test in a bubble of synctest. Time stands still in there while
// anything waits for a lock, so one that hangs is ended by the time outside.
func bubble(t *testing.T, test func(t *testing.T)) {
	t.Helper()
	defer time.AfterFunc(patience, func() { panic(t.Name() + " hangs") }).Stop()
	synctest.Test(t, test)
}

// confirming has a Confirm of a hold wait for Gmail to take its email until other
// has ended a booking or waits itself, then has Gmail answer so and both end. In a
// bubble time goes by only once everything waits.
func (w *world) confirming(b store.Booking, answer verdict, other func()) {
	w.t.Helper()
	gate, confirmed, ended := newGate(w.t), make(chan struct{}), make(chan struct{})
	w.google.on(opSend, func(context.Context, request) verdict {
		gate.arrived <- struct{}{}
		<-gate.open
		return answer
	})
	go func() { _, _ = w.engine.Confirm(context.Background(), b.Link); close(confirmed) }()
	gate.wait(w.t)
	go func() { other(); close(ended) }()
	select {
	case <-w.ending:
	case <-time.After(time.Second):
	}
	gate.release()
	receive(w.t, confirmed, "Confirm")
	receive(w.t, ended, "what came during Confirm")
	w.google.on(opSend, nil)
}

func TestAMoveOntoAHoldWhileItsEmailIsSent(t *testing.T) {
	// R-MP1O-A5MW
	bubble(t, func(t *testing.T) {
		w, b := aCall(t)
		hold := w.held(hourAfter(5), "eve@example.com")
		w.drain()
		w.confirming(hold, verdict{}, func() {
			w.google.move(b.ID, hold.Start)
			w.pass()
			w.passAfter(calls.MoveAfter)
		})
		w.pass()
		wantEqual(t, "state of the one confirmed", w.booking(hold.ID).State, store.Scheduled)
		w.wantStart("while another call has the start", b, thursday)
		wantEqual(t, "emails sent", w.finished("sent"), []string{store.MailScheduled, store.MailOwnerScheduled})
	})
}

func TestWhatGoesOnWhileAnothersEmailIsSent(t *testing.T) {
	// R-ZI7I-CI8X
	w, moving := aCall(t)
	hold := w.held(hourAfter(5), "eve@example.com")
	w.open(hourAfter(7))
	w.drain()
	w.google.move(moving.ID, hourAfter(3))
	w.pass()
	w.clock.advance(calls.MoveAfter)

	gate, confirmed := newGate(t), make(chan error, 1)
	var asked atomic.Bool
	w.google.on(opSend, func(context.Context, request) verdict {
		if !asked.Swap(true) {
			gate.arrived <- struct{}{}
			<-gate.open
		}
		return verdict{}
	})
	go func() { _, err := w.engine.Confirm(context.Background(), hold.Link); confirmed <- err }()
	gate.wait(t)
	w.pass()
	w.wantStart("while another's email is sent", moving, hourAfter(3))
	n := len(w.finished("sent"))
	_, err := w.request(hourAfter(7), "sam@example.com", "")
	w.must(err)
	w.pass()
	wantEqual(t, "emails sent meanwhile", w.finished("sent")[n:], []string{store.MailConfirm})
	gate.release()
	w.must(receive(t, confirmed, "Confirm"))
}

func TestACorrectionWhileTheEmailIsSent(t *testing.T) {
	// R-ZDBW-TFA5
	for name, c := range map[string]struct {
		answer     verdict
		err        error // the correction's
		old, other string
	}{
		"which Gmail takes":   {verdict{}, store.ErrAlready, store.Scheduled, calls.Open},
		"which Gmail refuses": {verdict{status: 400}, nil, store.Cancelled, calls.Held},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				b := w.held(thursday, "dana@example.com")
				w.open(hourAfter(1))
				w.drain()
				w.confirming(b, c.answer, func() {
					if _, err := w.request(hourAfter(1), b.Email, b.Fix); !errors.Is(err, c.err) {
						t.Errorf("the correction ended with %v, want %v", err, c.err)
					}
				})
				wantEqual(t, "state of the one corrected", w.booking(b.ID).State, c.old)
				wantEqual(t, "the other hour", w.state(hourAfter(1)), c.other)
			})
		})
	}
}

func TestConfirmTwice(t *testing.T) {
	// R-CZMG-W6GR
	for _, lost := range []string{"no", opList, opInsert, opGet, opPatch} {
		for how, confirm := range map[string]func(w *world, press func()){
			"at once": func(w *world, press func()) {
				together(8, press)
				w.start()
			},
			"with restarts between": func(w *world, press func()) {
				for range 3 {
					press()
					w.restart()
				}
			},
		} {
			t.Run(lost+" answer lost, "+how, func(t *testing.T) {
				w := newWorld(t)
				b := w.held(thursday, "dana@example.com")
				w.drain()
				if lost == opGet || lost == opPatch { // asked only of an event that is there
					w.linkless(b)
				}
				var asked atomic.Int64
				w.google.on(lost, func(context.Context, request) verdict { return verdict{lost: asked.Add(1) == 1} })
				confirm(w, func() { _, _ = w.engine.Confirm(context.Background(), b.Link) })
				w.confirm(b)
				w.pass()
				b = w.booking(b.ID)
				wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
				wantEqual(t, "links made", w.google.made(b.ID), []string{b.MeetURL})
				want := []string{w.built(store.MailScheduled, b), w.built(store.MailOwnerScheduled, b)}
				w.wantSent(0, want...)
				w.passAfter(2 * time.Minute) // when an email that failed once is due
				w.wantSent(0, want...)
			})
		}
	}
}

func TestAVisitorWhoLeaves(t *testing.T) {
	// R-EAB0-LJI4
	w := newWorld(t)
	w.open(thursday)
	// leaving has the visitor close the page while Google is asked that.
	leaving := func(op string) context.Context {
		ctx, leave := context.WithCancel(context.Background())
		t.Cleanup(leave)
		w.google.on(op, func(context.Context, request) verdict {
			leave()
			return verdict{}
		})
		return ctx
	}
	b, err := w.engine.Request(leaving(opList), client, ask(thursday, "dana@example.com"))
	w.must(err)
	wantEqual(t, "after the request", w.booking(b.ID).State, store.Held)
	_, err = w.engine.Confirm(leaving(opInsert), b.Link)
	w.must(err)
	wantEqual(t, "after Confirm", w.booking(b.ID).State, store.Scheduled)
	wantEqual(t, "calendar", w.google.ids(), []string{b.ID})
	_, err = w.engine.CancelLink(over(), b.Link)
	w.must(err)
	wantEqual(t, "after Cancel", w.booking(b.ID).State, store.Cancelled)
}

func TestCancelStandsAtOnce(t *testing.T) {
	// R-G2S7-URCL
	for _, google := range []string{"answers", "fails", "does not answer"} {
		t.Run("Google "+google, func(t *testing.T) {
			w := newWorld(t)
			call, his := w.scheduled(thursday, "a@example.com"), w.scheduled(hourAfter(1), "b@example.com")
			hold, other := w.held(hourAfter(2), "c@example.com"), w.held(hourAfter(3), "d@example.com")
			answered := func() {}
			switch google {
			case "fails":
				w.google.fail(opToken, 500)
			case "does not answer":
				// Not even to a Confirm that is under way.
				gate, done := w.google.hold(t, opToken), make(chan error, 1)
				go func() { _, err := w.engine.Confirm(context.Background(), other.Link); done <- err }()
				gate.wait(t)
				answered = func() {
					gate.release()
					w.must(receive(t, done, "Confirm"))
				}
			}
			_, err := w.engine.CancelLink(t.Context(), call.Link)
			w.must(err)
			_, err = w.engine.CancelCall(t.Context(), his.ID)
			w.must(err)
			_, err = w.engine.CancelLink(t.Context(), hold.Link)
			w.must(err)
			wantCancelled := func(when string) {
				t.Helper()
				for _, b := range []store.Booking{call, his, hold} {
					wantEqual(t, "state "+when, w.booking(b.ID).State, store.Cancelled)
				}
			}
			wantCancelled("at once")
			answered()
			w.start()
			wantCancelled("after a pass")
		})
	}
}

func TestEmailsOfACancellation(t *testing.T) {
	// R-RYD0-O4DK
	byVisitor := func(w *world, b store.Booking) error {
		_, err := w.engine.CancelLink(w.t.Context(), b.Link)
		return err
	}
	byOwner := func(w *world, b store.Booking) error {
		_, err := w.engine.CancelCall(w.t.Context(), b.ID)
		return err
	}
	for name, c := range map[string]struct {
		book   func(w *world, start time.Time, email string) store.Booking
		cancel func(w *world, b store.Booking) error
		want   []string
	}{
		"a call, by the visitor": {(*world).scheduled, byVisitor, []string{store.MailOwnerCancelled}},
		"a call, by the owner":   {(*world).scheduled, byOwner, []string{store.MailOwnerCancelled, store.MailCancelled}},
		"a hold, by the visitor": {(*world).held, byVisitor, nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := c.book(w, thursday, "dana@example.com")
			w.drain()
			w.must(c.cancel(w, b))
			_ = c.cancel(w, b)
			w.pass()
			b = w.booking(b.ID)
			var want []string
			for _, kind := range c.want {
				want = append(want, w.built(kind, b))
			}
			w.wantSent(0, want...)
		})
	}

	for name, answer := range map[string]verdict{"takes": {}, "refuses": {status: 400}, "gives no answer to": {status: 503}} {
		t.Run("a hold, while Gmail "+name+" its scheduled email", func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			w.drain()
			gate := w.google.first(t, opSend, answer)
			confirmed := w.pressing(b)
			gate.wait(t)
			w.must(byVisitor(w, b))
			gate.release()
			receive(t, confirmed, "Confirm")
			b.MeetURL = w.google.link(b.ID)
			var want []string
			if answer == (verdict{}) {
				want = []string{w.built(store.MailScheduled, b)}
			}
			w.pass()
			w.passAfter(time.Hour) // when an email that failed is due again
			w.wantSent(0, want...)
			wantEqual(t, "state", w.booking(b.ID).State, store.Cancelled)
			wantEqual(t, "calls told of", len(w.recorded(trail.BookingScheduled)), 0)
			wantEqual(t, "calendar", w.google.ids(), []string{})
		})
	}
}

// first has the first request of op wait until the test lets it go and answered
// so then, and lets the others pass.
func (g *fakeGoogle) first(t *testing.T, op string, answer verdict) *gate {
	t.Helper()
	h := newGate(t)
	var asked atomic.Bool
	g.on(op, func(ctx context.Context, _ request) verdict {
		if asked.Swap(true) {
			return verdict{}
		}
		h.arrived <- struct{}{}
		select {
		case <-h.open:
		case <-ctx.Done():
		}
		return answer
	})
	return h
}

// answer is what a Confirm returned.
type answer struct {
	booking store.Booking
	err     error
}

// pressing has a Confirm of a hold begin, and returns once it has.
func (w *world) pressing(b store.Booking) <-chan answer {
	w.t.Helper()
	done := make(chan answer, 1)
	go func() {
		b, err := w.engine.Confirm(context.Background(), b.Link)
		done <- answer{b, err}
	}()
	receive(w.t, w.begun, "Confirm to begin")
	return done
}

func TestAConfirmOutlastsItsHold(t *testing.T) {
	// R-PYQA-AMGP
	for name, c := range map[string]struct {
		op     string // that waits as the hold's two hours run out
		behind string // whose Confirm it is that makes it
		first  verdict
	}{
		"while the calendar is listed":                         {op: opList},
		"while its event is put there":                         {op: opInsert},
		"while Gmail has its email":                            {op: opSend},
		"while Gmail has its email, giving no answer":          {op: opSend, first: verdict{status: 503}},
		"behind the Confirm of another":                        {op: opList, behind: "eve@example.com"},
		"behind another of its own that Gmail refuses":         {op: opSend, behind: "dana@example.com", first: verdict{status: 400}},
		"behind another of its own the calendar tells nothing": {op: opList, behind: "dana@example.com", first: verdict{status: 503}},
		"behind another of its own whose event fails":          {op: opInsert, behind: "dana@example.com", first: verdict{status: 503}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			before := b
			if c.behind != "" && c.behind != b.Email {
				before = w.held(hourAfter(1), c.behind)
			}
			w.drain()
			gate := w.google.first(t, c.op, c.first)
			done := w.pressing(before)
			gate.wait(t)
			if c.behind != "" {
				done = w.pressing(b)
			}
			w.clock.set(b.HoldEnds.Add(time.Minute))
			w.pass()
			if _, err := w.request(thursday, "sam@example.com", ""); !errors.Is(err, store.ErrTaken) {
				t.Errorf("another's request for its hour ended with %v, want %v", err, store.ErrTaken)
			}
			w.pass()
			gate.release()

			got := receive(t, done, "Confirm")
			w.must(got.err)
			wantEqual(t, "the answer", got.booking.State, store.Scheduled)
			w.pass()
			w.passAfter(2 * time.Minute) // when an email that failed once is due
			b = w.booking(b.ID)
			wantEqual(t, "state", b.State, store.Scheduled)
			wantEqual(t, "its event is on the calendar", slices.Contains(w.google.ids(), b.ID), true)
			wantEqual(t, "emails to its visitor", []int{len(w.received(b.Email)), w.outcomes(b.ID, store.MailScheduled, "sent")}, []int{1, 1})
		})
	}
}

func TestAHoldEndsWithItsConfirm(t *testing.T) {
	// R-PZY6-OE7E
	for name, c := range map[string]struct {
		op    string
		fails verdict
		then  string // the state of its hour as the Confirm is answered
	}{
		"the calendar not listed": {opList, verdict{status: 503}, calls.Open},
		"its event not known of":  {opInsert, verdict{status: 503}, calls.Blocked},
		"its email refused":       {opSend, verdict{status: 400}, calls.Open},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			b := w.held(thursday, "dana@example.com")
			w.open(hourAfter(1))
			w.drain()
			gate := w.google.first(t, c.op, c.fails)
			done := w.pressing(b)
			gate.wait(t)
			w.clock.set(b.HoldEnds)

			stands := func(want string) {
				t.Helper()
				wantEqual(t, "by its id", w.booking(b.ID).State, want)
				found, err := w.engine.Find(t.Context(), b.Link)
				w.must(err)
				wantEqual(t, "by its link", found.State, want)
				found, err = w.engine.FindFix(t.Context(), b.Fix)
				w.must(err)
				wantEqual(t, "by its fix", found.State, want)
				marked, err := w.store.Marked(t.Context())
				w.must(err)
				for _, m := range marked {
					wantEqual(t, "among the marked", m.State, want)
				}
			}
			w.pass()
			stands(store.Held)
			wantEqual(t, "its hour", w.state(thursday), calls.Held)
			if _, err := w.request(hourAfter(1), b.Email, ""); !errors.Is(err, store.ErrHeld) {
				t.Errorf("a second request from its address ended with %v, want %v", err, store.ErrHeld)
			}
			// The others that can stand beside it are one less than the limit.
			for n := range w.settings.MaxHolds - 1 {
				w.held(hourAfter(24+n), fmt.Sprintf("%d@example.com", n))
			}
			last := hourAfter(48)
			w.open(last)
			_, err := w.store.Hold(t.Context(), ask(last, "last@example.com"))
			wantErr(t, err, store.ErrLimit)

			gate.release()
			wantErr(t, receive(t, done, "Confirm").err, calls.ErrUnavailable)
			stands(store.Expired)
			wantEqual(t, "its hour at once", w.state(thursday), c.then)
			w.held(last, "last@example.com")
			w.pass()
			wantEqual(t, "its hour after a pass", w.state(thursday), calls.Open)
			wantEqual(t, "calendar", w.google.ids(), []string{})
		})
	}

	t.Run("given to another at once", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		b := w.held(thursday, "dana@example.com")
		w.drain()
		gate := w.google.first(t, opList, verdict{status: 503})
		done := w.pressing(b)
		gate.wait(t)
		w.clock.set(b.HoldEnds)
		gate.release()
		wantErr(t, receive(t, done, "Confirm").err, calls.ErrUnavailable)
		next, err := w.request(thursday, "eve@example.com", "")
		w.must(err)
		w.confirm(next)
	})
	t.Run("its hour starting", func(t *testing.T) {
		for name, ahead := range map[string]time.Duration{"within its two hours": time.Hour, "after them": 3 * time.Hour} {
			t.Run(name, func(t *testing.T) {
				w := newWorldWith(t, 0)
				w.clock.set(thursday.Add(-ahead))
				w.start()
				b := w.held(thursday, "dana@example.com")
				w.drain()
				gate := w.google.first(t, opSend, verdict{})
				done := w.pressing(b)
				gate.wait(t)
				w.clock.set(thursday.Add(-time.Second))
				wantEqual(t, "state just before", w.booking(b.ID).State, store.Held)
				w.clock.set(thursday)
				wantEqual(t, "state at its start", w.booking(b.ID).State, store.Expired)
				gate.release()
				got := receive(t, done, "Confirm")
				w.must(got.err)
				wantEqual(t, "the answer", got.booking.State, store.Expired)
				w.pass()
				wantEqual(t, "calendar", w.google.ids(), []string{})
			})
		}
	})
	t.Run("a Confirm begun after its end", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		b := w.held(thursday, "dana@example.com")
		w.drain()
		gate := w.google.first(t, opSend, verdict{status: 400})
		first := w.pressing(b)
		gate.wait(t)
		w.clock.set(b.HoldEnds)
		second := w.pressing(b)
		gate.release()
		wantErr(t, receive(t, first, "the first Confirm").err, calls.ErrUnavailable)
		got := receive(t, second, "the second Confirm")
		w.must(got.err)
		wantEqual(t, "the second's answer", got.booking.State, store.Expired)
		wantEqual(t, "emails tried", w.tries(), 1)
	})
	t.Run("a Confirm the scheduler's end cuts off", func(t *testing.T) {
		w := newWorld(t)
		b := w.held(thursday, "dana@example.com")
		w.drain()
		gate := w.google.first(t, opSend, verdict{})
		done := w.pressing(b)
		gate.wait(t)
		w.clock.set(b.HoldEnds)
		w.engine.Stop(over())
		receive(t, done, "Confirm")
		w.engine = w.newEngine()
		wantEqual(t, "state", w.booking(b.ID).State, store.Expired)
		w.start()
		wantEqual(t, "its hour", w.state(thursday), calls.Open)
	})
}

func TestAMoveOntoAHoldThatItsConfirmKeeps(t *testing.T) {
	// R-PZY6-OE7E
	w, b := aCall(t)
	hold := w.held(hourAfter(5), "eve@example.com")
	w.drain()
	gate := w.google.first(t, opInsert, verdict{})
	done := w.pressing(hold)
	gate.wait(t)
	w.clock.set(hold.HoldEnds)
	w.google.move(b.ID, hold.Start)
	w.pass()
	w.clock.advance(calls.MoveAfter)
	w.begin()
	// It gives way as one that stands, not as one that has ended.
	receive(t, w.ending, "the hold to end")
	wantEqual(t, "state and taken", []any{w.booking(hold.ID).State, w.booking(hold.ID).Taken}, []any{store.Cancelled, true})
	w.wantStart("after the wait", b, hold.Start)
	gate.release()
	receive(t, done, "Confirm")
	w.passed()
}
