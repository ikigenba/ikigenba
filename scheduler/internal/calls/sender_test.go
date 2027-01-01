package calls_test

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// senderDelays are those after the first tries of an email, in minutes.
var senderDelays = []time.Duration{2, 4, 8, 16, 32, 60, 60}

// due hands an email of each kind over that is due at once, and returns its
// booking. None else waits, but the owner's when he cancels the call himself.
var due = map[string]func(w *world) store.Booking{
	store.MailConfirm: func(w *world) store.Booking { return w.held(thursday, "dana@example.com") },
	store.MailAlready: func(w *world) store.Booking {
		b := w.settled()
		_, err := w.store.Hold(w.t.Context(), ask(hourAfter(1), b.Email))
		wantErr(w.t, err, store.ErrAlready)
		return b
	},
	store.MailMoved: func(w *world) store.Booking {
		b, err := w.store.Change(w.t.Context(), w.settled().ID, hourAfter(3), 60)
		w.must(err)
		return b
	},
	store.MailReminder: func(w *world) store.Booking { return w.triggered(store.RemindBefore) },
	store.MailStarting: func(w *world) store.Booking { return w.triggered(store.StartingBefore) },
	store.MailCancelled: func(w *world) store.Booking {
		b, err := w.store.Cancel(w.t.Context(), w.settled().ID, true)
		w.must(err)
		return b
	},
	store.MailOwnerScheduled: func(w *world) store.Booking { return w.justScheduled(store.Sent) },
	store.MailOwnerCancelled: func(w *world) store.Booking {
		b, err := w.store.Cancel(w.t.Context(), w.settled().ID, false)
		w.must(err)
		return b
	},
}

// justScheduled is a call whose scheduled email had that result when its
// confirmation tried it. That email and the owner's may wait, and no other.
func (w *world) justScheduled(r store.Result) store.Booking {
	w.t.Helper()
	b := w.held(thursday, "dana@example.com")
	w.drain()
	_, err := w.store.Mark(w.t.Context(), b.ID)
	w.must(err)
	b, err = w.store.Schedule(w.t.Context(), b.ID, "", r)
	w.must(err)
	w.google.put(b.ID, b.Start, b.End())
	return b
}

// triggered is a call so near that the email due then is handed over.
func (w *world) triggered(before time.Duration) store.Booking {
	w.t.Helper()
	b := w.settled()
	w.clock.set(thursday.Add(-before))
	_, err := w.store.Trigger(w.t.Context())
	w.must(err)
	return b
}

// answering has Gmail give these answers in turn and take every email after them.
func (g *fakeGoogle) answering(answers ...verdict) {
	var mu sync.Mutex
	g.on(opSend, func(context.Context, request) verdict {
		mu.Lock()
		defer mu.Unlock()
		if len(answers) == 0 {
			return verdict{}
		}
		answer := answers[0]
		answers = answers[1:]
		return answer
	})
}

// wantTries checks how often Gmail was asked to send that message.
func (w *world) wantTries(when, text string, want int) {
	w.t.Helper()
	if got := w.tries(text); got != want {
		w.t.Fatalf("%d tries %s, want %d", got, when, want)
	}
}

func TestTheTriesOfAWaitingEmail(t *testing.T) {
	// R-DT5Q-M45N R-HJ00-912Z
	t.Parallel()
	for kind, hand := range due {
		failures := map[string]verdict{"fails": {status: 503}}
		if kind == store.MailMoved { // one kind shows that every failure counts alike
			failures["refuses it"] = verdict{status: 400}
			failures["refuses the scheduler"] = verdict{status: 403}
			failures["has too many requests"] = verdict{status: 429}
		}
		for how, answer := range failures {
			t.Run("the "+kind+" email when Gmail "+how, func(t *testing.T) {
				t.Parallel()
				bubble(t, func(t *testing.T) {
					w := newWorld(t)
					b := hand(w)
					text := w.built(kind, b)
					w.google.on(opSend, func(context.Context, request) verdict { return answer })
					w.start()
					w.wantTries("at once", text, 1)
					for n, minutes := range senderDelays {
						w.clock.advance(minutes*time.Minute - time.Second)
						if n%2 == 1 {
							w.restart()
						}
						w.wantTries("before a delay is over", text, n+1)
						w.clock.advance(time.Second)
						w.wantTries("after a delay", text, n+2)
						if b = w.booking(b.ID); b.State == store.Scheduled && b.Start.After(w.clock.Now()) {
							switch n { // a call that changes changes none of its emails
							case 1:
								w.did(w.engine.Move(t.Context(), b.ID, hourAfter(6)))
							case 3:
								w.did(w.engine.CancelLink(t.Context(), b.Link))
							}
						}
					}
					w.google.on(opSend, nil)
					w.clock.advance(time.Hour)
					w.wantTries("once it was sent", text, len(senderDelays)+2)
					wantEqual(t, "times it arrived", count(w.google.messages(), text), 1)
					w.clock.advance(24 * time.Hour)
					w.wantTries("a day later", text, len(senderDelays)+2)
				})
			})
		}
	}

	t.Run("one whose answer was lost", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			text := w.built(store.MailOwnerScheduled, due[store.MailOwnerScheduled](w))
			w.google.answering(verdict{lost: true})
			w.start()
			w.clock.advance(2*time.Minute - time.Second)
			w.wantTries("before the delay is over", text, 1)
			w.clock.advance(time.Second)
			w.wantTries("after the delay", text, 2)
		})
	})

	t.Run("one a confirmation tried first", func(t *testing.T) {
		for name, answer := range map[string]verdict{"a failure": {status: 503}, "no answer": {lost: true}} {
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				w.start()
				b := w.held(thursday, "dana@example.com")
				w.drain()
				first := w.google.first(t, opSend, answer)
				first.release()
				w.confirm(b)
				w.google.fail(opSend, 503)
				b = w.booking(b.ID)
				text := w.built(store.MailScheduled, b)
				synctest.Wait()
				for n, minutes := range senderDelays[:4] {
					w.clock.advance(minutes*time.Minute - time.Second)
					w.wantTries(name+", before a delay is over", text, n+1)
					w.restart()
					w.clock.advance(time.Second)
					w.wantTries(name+", after a delay", text, n+2)
					if n == 1 {
						w.did(w.engine.Move(t.Context(), b.ID, hourAfter(6)))
					}
				}
				w.google.on(opSend, nil)
				w.clock.advance(time.Hour)
				w.wantTries(name+", once it was sent", text, 6)
			})
		}
	})
}

func count(all []string, one string) int {
	n := 0
	for _, each := range all {
		if each == one {
			n++
		}
	}
	return n
}

func TestGivingAnEmailUp(t *testing.T) {
	// R-DVLJ-DNN1
	t.Parallel()
	// What comes of an email whose tries all fail: the last is the one whose next
	// would be due more than a day after it was handed over.
	offsets := []time.Duration{0}
	for n := 0; ; n++ {
		delay := time.Hour
		if n < len(senderDelays) {
			delay = senderDelays[n] * time.Minute
		}
		next := offsets[len(offsets)-1] + delay
		if next > store.SendFor {
			break
		}
		offsets = append(offsets, next)
	}
	eachIn(t, map[string]verdict{"Gmail fails": {status: 503}, "Gmail refuses it": {status: 400}, "Gmail refuses the scheduler": {status: 401}}, func(t *testing.T, answer verdict) {
		w := newWorld(t)
		b := due[store.MailOwnerScheduled](w)
		text, handed := w.built(store.MailOwnerScheduled, b), w.clock.Now()
		var mu sync.Mutex
		var tried []time.Duration
		w.google.on(opSend, func(_ context.Context, r request) verdict {
			if message(r.body) != text {
				return verdict{}
			}
			mu.Lock()
			defer mu.Unlock()
			tried = append(tried, w.clock.Now().Sub(handed))
			return answer
		})
		w.start()
		w.clock.advance(3 * 24 * time.Hour)
		mu.Lock()
		wantEqual(t, "when it was tried", tried, offsets)
		mu.Unlock()
		w.google.on(opSend, nil)
		w.restart()
		w.clock.advance(3 * 24 * time.Hour)
		w.wantTries("once it was given up", text, len(offsets))
	})

	type stop struct {
		tried   bool // before the stop
		start   time.Duration
		further int // tries after the start, with Gmail failing all along
	}
	const day = store.SendFor
	eachIn(t, map[string]stop{
		"never tried before a stop of three days":  {false, 3 * day, 1},
		"tried before a stop of three days":        {true, 3 * day, 1},
		"never tried, and the next a day after":    {false, day - 2*time.Minute, 2},
		"never tried, and the next a little later": {false, day - 2*time.Minute + time.Second, 1},
		"tried once, and the next a day after":     {true, day - 4*time.Minute, 2},
		"tried once, and the next a little later":  {true, day - 4*time.Minute + time.Second, 1},
	}, func(t *testing.T, c stop) {
		for _, recovers := range []bool{false, true} {
			w := newWorld(t)
			b := due[store.MailOwnerScheduled](w)
			text, handed := w.built(store.MailOwnerScheduled, b), w.clock.Now()
			w.google.fail(opSend, 503)
			before := 0
			if c.tried {
				w.start()
				before = 1
			}
			w.engine.Stop(t.Context())
			w.engine = w.newEngine()
			w.clock.set(handed.Add(c.start))
			want := before + c.further
			if recovers { // and so the first try is good
				w.google.on(opSend, nil)
				want = before + 1
			}
			w.start()
			w.wantTries("at the start", text, before+1)
			w.clock.advance(3 * day)
			w.restart()
			w.clock.advance(3 * day)
			w.wantTries("in all", text, want)
		}
	})
}

// A doubt is a try at an email that leaves unknown whether it went out. Each has
// the engine running before it and after it.
var doubts = map[string]func(w *world){
	"its answer lost":    func(w *world) { w.google.answering(verdict{lost: true}) },
	"a gateway's answer": func(w *world) { w.google.answering(verdict{status: 502}) },
	"a crash just after": func(w *world) {
		// Gmail takes the email, and from then on the scheduler records nothing.
		w.google.on(opSend, func(context.Context, request) verdict {
			w.db.SetFailing(true)
			return verdict{}
		})
	},
	"the end of a stop": func(w *world) { w.google.hold(w.t, opSend) },
}

// doubt has the one try that next brings be such a one, and goes on from it.
func (w *world) doubt(kind string, next func()) {
	w.t.Helper()
	n := len(w.google.log(opSend))
	doubts[kind](w)
	next()
	synctest.Wait()
	wantEqual(w.t, "tries of one doubt", len(w.google.log(opSend))-n, 1)
	if kind == "a crash just after" || kind == "the end of a stop" {
		w.cut()
		w.db.SetFailing(false)
		w.google.on(opSend, nil)
		w.start()
	}
	w.google.on(opSend, nil)
}

func TestAnEmailThatMayHaveGoneOut(t *testing.T) {
	// R-HK7W-MSTO
	t.Parallel()
	for first := range doubts {
		for second := range doubts {
			t.Run(first+", then "+second, func(t *testing.T) {
				t.Parallel()
				bubble(t, func(t *testing.T) {
					w := newWorld(t)
					text := w.built(store.MailMoved, due[store.MailMoved](w))
					w.doubt(first, func() { w.engine.Start(context.Background()) })
					w.wantTries("after one doubt", text, 1)
					w.doubt(second, func() { w.clock.advance(2 * time.Minute) })
					w.wantTries("after two", text, 2)
					w.clock.advance(2 * 24 * time.Hour)
					w.restart()
					w.clock.advance(time.Hour)
					w.wantTries("later", text, 2)
				})
			})
		}
		t.Run(first+", and tries that sent nothing around it", func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				text := w.built(store.MailMoved, due[store.MailMoved](w))
				w.google.answering(verdict{status: 503})
				w.start()
				w.doubt(first, func() { w.clock.advance(2 * time.Minute) })
				w.google.answering(verdict{status: 400}, verdict{status: 503}, verdict{lost: true})
				w.clock.advance(4*time.Minute + 8*time.Minute + 16*time.Minute)
				w.wantTries("after the second doubt", text, 5)
				w.clock.advance(2 * 24 * time.Hour)
				w.wantTries("later", text, 5)
			})
		})
		t.Run("a confirmation's own, then "+first, func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				w.start()
				b := w.held(thursday, "dana@example.com")
				w.drain()
				w.google.answering(verdict{lost: true})
				w.confirm(b)
				text := w.built(store.MailScheduled, w.booking(b.ID))
				synctest.Wait()
				w.wantTries("by the confirmation", text, 1)
				w.doubt(first, func() { w.clock.advance(2 * time.Minute) })
				w.wantTries("after two doubts", text, 2)
				w.clock.advance(2 * 24 * time.Hour)
				w.restart()
				w.wantTries("later", text, 2)
			})
		})
	}
}

func TestAnEmailThatWasSent(t *testing.T) {
	// R-HLFT-0KKD
	t.Parallel()
	later := func(w *world) {
		w.t.Helper()
		w.start()
		w.clock.advance(2 * 24 * time.Hour)
	}
	eachIn(t, due, func(t *testing.T, hand func(w *world) store.Booking) {
		w := newWorld(t)
		hand(w)
		w.start()
		sent := w.google.messages()
		if len(sent) == 0 {
			t.Fatal("no email was sent")
		}
		w.engine.Stop(t.Context())
		w.engine = w.newEngine()
		later(w)
		for _, text := range sent {
			w.wantTries("after a new start", text, 1)
		}
	})
	t.Run("while a stop waits", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			text := w.built(store.MailMoved, due[store.MailMoved](w))
			gate := w.google.first(t, opSend, verdict{})
			w.start()
			gate.wait(t)
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(w.settings.DrainSeconds)*time.Second)
				defer cancel()
				w.engine.Stop(ctx)
			}()
			w.clock.advance(time.Duration(w.settings.DrainSeconds)*time.Second - time.Millisecond)
			gate.release()
			receive(t, stopped, "Stop")
			wantEqual(t, "times it arrived", count(w.google.messages(), text), 1)
			w.engine = w.newEngine()
			later(w)
			w.wantTries("after a new start", text, 1)
		})
	})
	t.Run("by a confirmation while a stop waits", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			b := w.held(thursday, "dana@example.com")
			w.drain()
			w.start()
			gate := w.google.first(t, opSend, verdict{})
			confirming := begin(func(ctx context.Context) (store.Booking, error) { return w.engine.Confirm(ctx, b.Link) })
			gate.wait(t)
			stopped := make(chan struct{})
			go func() { defer close(stopped); w.engine.Stop(context.Background()) }()
			synctest.Wait()
			gate.release()
			receive(t, stopped, "Stop")
			w.did(confirming.wait(t))
			b = w.booking(b.ID)
			wantEqual(t, "state", b.State, store.Scheduled)
			text := w.built(store.MailScheduled, b)
			w.engine = w.newEngine()
			later(w)
			w.wantTries("after a new start", text, 1)
		})
	})
	// The store fails as Gmail has taken the email, and is back before the stop.
	eachIn(t, map[string]time.Duration{"as the store fails until just before the stop": 0, "as the store fails for a while": 5 * time.Minute}, func(t *testing.T, back time.Duration) {
		w := newWorld(t)
		text := w.built(store.MailMoved, due[store.MailMoved](w))
		doubts["a crash just after"](w)
		w.start()
		w.wantTries("at once", text, 1)
		w.clock.advance(5 * time.Minute)
		w.google.on(opSend, nil)
		w.db.SetFailing(false)
		w.clock.advance(back)
		w.wantTries("before the stop", text, 1)
		w.engine.Stop(t.Context())
		w.engine = w.newEngine()
		later(w)
		w.wantTries("after a new start", text, 1)
	})
}

func TestAWaitingEmailOfAnUnknownKind(t *testing.T) {
	// R-M96Z-B4ZV
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		b := w.settled()
		w.left(b, "owner-moved", 0, 0)
		w.left(b, "of-a-later-release", 3, 0)
		w.start()
		w.clock.advance(time.Hour)
		wantEqual(t, "tries", len(w.google.log(opSend)), 0)
		_, next, due, err := w.store.TakeMail(context.Background(), nil)
		w.must(err)
		wantEqual(t, "an email that waits", due || !next.IsZero(), false)
	})
}

// left puts an email there as the release before leaves one waiting, tried so
// often and due so long from now.
func (w *world) left(b store.Booking, kind string, attempts int, wait time.Duration) {
	w.t.Helper()
	w.must(w.db.Write(w.t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO mails (kind, booking, attempts, due) VALUES (?, ?, ?, ?)", kind, b.ID, attempts, w.clock.Now().Add(wait).UnixMilli())
		return err
	}))
}

func TestAnEmailTheReleaseBeforeLeft(t *testing.T) {
	// R-DZ98-IYV4
	t.Parallel()
	kinds := []string{
		store.MailConfirm, store.MailAlready, store.MailScheduled, store.MailMoved, store.MailReminder,
		store.MailStarting, store.MailCancelled, store.MailOwnerScheduled, store.MailOwnerCancelled,
	}
	type left struct {
		attempts int
		wait     time.Duration
	}
	for _, kind := range kinds {
		ways := map[string]left{kind + " often tried": {40, time.Hour}}
		if kind == store.MailReminder { // one kind shows that what went before makes no difference
			ways[kind+" never tried"] = left{0, 0}
			ways[kind+" overdue for days"] = left{2, -5 * 24 * time.Hour}
		}
		eachIn(t, ways, func(t *testing.T, c left) {
			w := newWorld(t)
			b := w.settled()
			w.left(b, kind, c.attempts, c.wait)
			w.clock.advance(time.Minute)
			text := w.built(kind, b)
			w.google.fail(opSend, 503)
			w.start()
			w.wantTries("at the first start", text, 1)
			for n, minutes := range senderDelays[:4] {
				w.restart()
				w.clock.advance(minutes*time.Minute - time.Second)
				w.wantTries("before a delay is over", text, n+1)
				w.clock.advance(time.Second)
				w.wantTries("after a delay", text, n+2)
			}
			w.google.on(opSend, nil)
			w.clock.advance(time.Hour)
			w.clock.advance(24 * time.Hour)
			w.restart()
			wantEqual(t, "emails sent", w.google.messages(), []string{text})
		})
	}
	t.Run("more than are sent at once", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			b := w.settled()
			var want []string
			for _, kind := range kinds {
				w.left(b, kind, 1, time.Hour)
				want = append(want, w.built(kind, b))
			}
			gate := w.google.hold(t, opSend)
			w.start()
			w.did(w.store.Change(t.Context(), b.ID, hourAfter(3), 60))
			b = w.booking(b.ID)
			want = append(want, w.built(store.MailMoved, b))
			w.clock.advance(time.Hour)
			gate.release()
			synctest.Wait()
			w.wantSent(0, want...)
		})
	})
}

// mailbox is a Gmail that answers by the addressee and counts the emails it has in
// hand.
type mailbox struct {
	mu        sync.Mutex
	hangs     map[string]*gate
	fails     map[string]bool
	now, most int
	inHand    []string
}

func (w *world) mailbox() *mailbox {
	m := &mailbox{hangs: map[string]*gate{}, fails: map[string]bool{}}
	w.google.on(opSend, func(ctx context.Context, r request) verdict {
		to := addressee(r)
		m.mu.Lock()
		m.now++
		m.most = max(m.most, m.now)
		m.inHand = append(m.inHand, to)
		hang, fails := m.hangs[to], m.fails[to]
		m.mu.Unlock()
		defer func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.now--
		}()
		if hang != nil {
			select {
			case <-hang.open:
			case <-ctx.Done():
			}
		}
		if fails {
			return verdict{status: 503}
		}
		return verdict{}
	})
	return m
}

// treats has the emails to an address wait at a gate, if there is one, and then
// fail or not.
func (m *mailbox) treats(to string, hang *gate, fails bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hangs[to], m.fails[to] = hang, fails
}

// peak is the most emails there were in hand.
func (m *mailbox) peak() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.most
}

// asked returns to whom Gmail was asked to send since last time, in order of
// address.
func (m *mailbox) asked() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	got := slices.Clone(m.inHand)
	m.inHand = nil
	slices.Sort(got)
	return got
}

func TestEmailsAtTheSameTime(t *testing.T) {
	// R-HHS3-V9CA
	t.Parallel()
	address := func(n int) string { return fmt.Sprintf("v%d@example.com", n) }
	t.Run("more than can be tried", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			box := w.mailbox()
			gates := map[string]*gate{}
			for n := range 9 {
				w.held(hourAfter(n), address(n))
				gates[address(n)] = newGate(t)
				box.treats(address(n), gates[address(n)], false)
			}
			now := w.clock.Now()
			w.start()
			var inHand []string
			for n := range 9 {
				inHand = append(inHand, box.asked()...)
				if want := min(calls.SendAtOnce, 9-n); len(inHand) != want {
					t.Fatalf("%d emails in hand once %d were sent, want %d", len(inHand), n, want)
				}
				gates[inHand[0]].release()
				inHand = inHand[1:]
				synctest.Wait()
			}
			wantEqual(t, "emails sent", len(w.google.messages()), 9)
			wantEqual(t, "the most in hand", box.peak(), calls.SendAtOnce)
			wantEqual(t, "the time it took", w.clock.Now().Sub(now), 0)
		})
	})
	t.Run("while all but one hang and others fail", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			box := w.mailbox()
			w.start()
			var want []string
			for n := range calls.SendAtOnce - 1 {
				box.treats(address(n), newGate(t), false)
				want = append(want, address(n))
				w.open(hourAfter(n))
				w.did(w.request(hourAfter(n), address(n), ""))
			}
			synctest.Wait()
			wantEqual(t, "emails that hang", box.asked(), want)
			for n := 4; n < 7; n++ {
				box.treats(address(n), nil, true)
				w.open(hourAfter(n))
				w.did(w.request(hourAfter(n), address(n), ""))
				synctest.Wait()
				wantEqual(t, "tried at once", box.asked(), []string{address(n)})
			}
			// One that is handed over while the others fail again.
			w.clock.advance(2 * time.Minute)
			wantEqual(t, "tried again", box.asked(), []string{address(4), address(5), address(6)})
			w.open(hourAfter(7))
			w.did(w.request(hourAfter(7), address(7), ""))
			synctest.Wait()
			wantEqual(t, "tried at once", box.asked(), []string{address(7)})
			wantEqual(t, "emails sent", len(w.google.messages()), 1)
			wantEqual(t, "the most in hand", box.peak(), calls.SendAtOnce)
		})
	})
	t.Run("due together, some failing", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			box := w.mailbox()
			var all []string
			for n := range 9 {
				w.held(hourAfter(n), address(n))
				box.treats(address(n), nil, n < 6)
				all = append(all, address(n))
			}
			w.start()
			wantEqual(t, "tried at once", box.asked(), all)
			if box.peak() > calls.SendAtOnce {
				t.Errorf("%d in hand at once, want at most %d", box.peak(), calls.SendAtOnce)
			}
		})
	})
}

func TestTheMarkOfACallNotSent(t *testing.T) {
	// R-E0H4-WQLT
	t.Parallel()
	// waiting has an email of each kind about a call be the only one that waits.
	// The scheduled email is one its confirmation tried.
	waiting := map[string]func(w *world) store.Booking{
		store.MailScheduled: func(w *world) store.Booking {
			b := w.justScheduled(store.Failed)
			w.drain() // of the owner's, the other not being due yet
			return b
		},
	}
	for _, kind := range []string{store.MailMoved, store.MailAlready, store.MailReminder, store.MailStarting, store.MailOwnerScheduled} {
		waiting[kind] = due[kind]
	}
	answers := map[string]verdict{
		"refused": {status: 400}, "failing": {status: 503}, "lost": {lost: true}, "with the scheduler refused": {status: 403},
	}
	for kind, hand := range waiting {
		marks := kind == store.MailScheduled || kind == store.MailMoved
		for how, answer := range answers {
			if !marks && answer.status != 400 && !answer.lost {
				continue // a refusal and being given up are the two that could set it
			}
			t.Run("the "+kind+" email "+how, func(t *testing.T) {
				t.Parallel()
				bubble(t, func(t *testing.T) {
					w := newWorld(t)
					w.clock.set(monday.Add(-time.Hour))
					other := w.scheduled(hourAfter(48), "eve@example.com")
					w.drain()
					b := hand(w)
					w.google.on(opSend, func(context.Context, request) verdict { return answer })
					w.start()
					w.clock.advance(3 * time.Minute)
					if len(w.google.log(opSend)) == 0 {
						t.Fatal("the email was not tried")
					}
					gone := how == "lost" && kind != store.MailScheduled // tried twice by now
					wantEqual(t, "not sent, after a try", w.booking(b.ID).NotSent, marks && (how == "refused" || gone))
					w.clock.advance(store.SendFor)
					wantEqual(t, "not sent, once it is given up", w.booking(b.ID).NotSent, marks)
					wantEqual(t, "not sent, of another call", w.booking(other.ID).NotSent, false)
				})
			})
		}
	}
	t.Run("the email of a hold", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			b := w.held(thursday, "dana@example.com")
			w.google.answering(verdict{status: 400})
			w.start()
			w.confirm(b)
			w.clock.advance(time.Hour)
			wantEqual(t, "not sent", w.booking(b.ID).NotSent, false)
		})
	})

	// Each has an email of that kind be tried, and no other, for a call whose mark
	// is set as its email is given up.
	again := map[string]func(w *world, b store.Booking){
		store.MailMoved: func(w *world, b store.Booking) { w.did(w.engine.Move(w.t.Context(), b.ID, hourAfter(5))) },
		store.MailAlready: func(w *world, b store.Booking) {
			_, err := w.request(hourAfter(6), b.Email, "")
			wantErr(w.t, err, store.ErrAlready)
		},
		store.MailReminder: func(w *world, b store.Booking) { w.clock.set(b.Start.Add(-store.RemindBefore)) },
		store.MailStarting: func(w *world, b store.Booking) { w.clock.set(b.Start.Add(-store.StartingBefore)) },
	}
	for kind, try := range again {
		for how, answer := range map[string]verdict{"sent": {}, "refused": {status: 400}, "failing": {status: 503}} {
			t.Run("once the "+kind+" email is "+how, func(t *testing.T) {
				t.Parallel()
				bubble(t, func(t *testing.T) {
					w := newWorld(t)
					b := w.givenUp()
					if kind == store.MailStarting { // while its reminder waits
						w.google.fail(opSend, 503)
						w.clock.set(b.Start.Add(-store.StartingBefore - time.Second))
					}
					n := len(w.outcomes(b.ID, store.Sent))
					w.google.on(opSend, func(context.Context, request) verdict { return answer })
					try(w, b)
					synctest.Wait()
					sent := w.outcomes(b.ID, store.Sent)[n:]
					if answer == (verdict{}) && !slices.Contains(sent, kind) {
						t.Fatalf("sent %v, want %s", sent, kind)
					}
					wantEqual(t, "not sent", w.booking(b.ID).NotSent, answer != verdict{})
				})
			})
		}
	}
	t.Run("once the refused email itself is sent", func(t *testing.T) {
		for _, kind := range []string{store.MailScheduled, store.MailMoved} {
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				b := waiting[kind](w)
				w.google.answering(verdict{status: 400}, verdict{status: 503})
				w.start()
				w.clock.advance(6*time.Minute - time.Second)
				wantEqual(t, "not sent, as it waits", w.booking(b.ID).NotSent, true)
				w.clock.advance(9 * time.Minute)
				wantEqual(t, "not sent, once it was sent", w.booking(b.ID).NotSent, false)
			})
		}
	})
	// An email still waits as the call is moved, and those about a move are refused
	// at first. Each is tried again at a moment of its own.
	type stale struct {
		kind   string
		starts []time.Time
	}
	moves := map[string]stale{store.MailScheduled + " email from before a move away and back": {store.MailScheduled, []time.Time{hourAfter(5), thursday}}}
	for _, kind := range []string{store.MailScheduled, store.MailMoved, store.MailAlready, store.MailReminder, store.MailStarting} {
		moves[kind+" email from before a move"] = stale{kind, []time.Time{hourAfter(5)}}
	}
	for name, c := range moves {
		t.Run("once the "+name+" is sent", func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T) {
				w := newWorld(t)
				b := waiting[c.kind](w)
				old := w.built(c.kind, b)
				w.google.fail(opSend, 503)
				w.start()
				w.clock.advance(time.Minute)
				w.google.on(opSend, func(_ context.Context, r request) verdict {
					if message(r.body) == old {
						return verdict{}
					}
					return verdict{status: 400}
				})
				for _, start := range c.starts {
					w.did(w.engine.Move(t.Context(), b.ID, start))
					synctest.Wait()
				}
				text := w.built(store.MailMoved, w.booking(b.ID))
				wantEqual(t, "not sent, once the new one is refused", w.booking(b.ID).NotSent, true)
				w.clock.advance(time.Minute)
				wantEqual(t, "times the old one arrived", count(w.google.messages(), old), 1)
				w.wantTries("of the new one by then", text, 1)
				back := c.starts[len(c.starts)-1].Equal(b.Start)
				wantEqual(t, "not sent, once the old one is sent", w.booking(b.ID).NotSent, !back)
				w.google.on(opSend, nil)
				w.clock.advance(time.Minute)
				wantEqual(t, "times the new one arrived", count(w.google.messages(), text), 1)
				wantEqual(t, "not sent, once the new one is sent", w.booking(b.ID).NotSent, false)
			})
		})
	}
	t.Run("once the email that asked to confirm is sent", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			b := w.held(thursday, "dana@example.com")
			w.google.fail(opSend, 503)
			w.start()
			w.clock.advance(30 * time.Second) // so that its tries come before the scheduled email's
			w.confirm(b)
			w.google.fail(opSend, 400)
			w.clock.advance(2 * time.Minute)
			wantEqual(t, "not sent, once the scheduled email is refused", w.booking(b.ID).NotSent, true)
			w.google.on(opSend, nil)
			w.clock.advance(3*time.Minute + 30*time.Second)
			wantEqual(t, "emails sent of each kind", []int{w.sentTimes(b.ID, store.MailConfirm), w.sentTimes(b.ID, store.MailScheduled)}, []int{1, 0})
			wantEqual(t, "not sent", w.booking(b.ID).NotSent, true)
		})
	})
	t.Run("once the owner's notice is sent", func(t *testing.T) {
		t.Parallel()
		bubble(t, func(t *testing.T) {
			w := newWorld(t)
			b := w.givenUp()
			w.left(b, store.MailOwnerScheduled, 0, 0)
			w.restart()
			wantEqual(t, "owner's notices", w.sentTimes(b.ID, store.MailOwnerScheduled), 1)
			wantEqual(t, "not sent", w.booking(b.ID).NotSent, true)
		})
	})
}

// givenUp is a call whose email with a new time was given up, with none waiting.
func (w *world) givenUp() store.Booking {
	w.t.Helper()
	b := due[store.MailMoved](w)
	w.google.answering(verdict{lost: true}, verdict{lost: true})
	w.start()
	w.clock.advance(2 * time.Minute)
	b = w.booking(b.ID)
	wantEqual(w.t, "not sent, once it is given up", b.NotSent, true)
	return b
}
