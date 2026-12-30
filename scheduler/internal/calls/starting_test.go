package calls_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// The triggers that keep the store from recording that a starting email was
// sent, and that it was not, while it still gives the emails out.
const (
	sentRefused   = "CREATE TRIGGER refuse BEFORE UPDATE OF starting_sent ON bookings BEGIN SELECT RAISE(ABORT, 'refused'); END"
	unsentRefused = "CREATE TRIGGER refuse BEFORE UPDATE OF starting_unknown ON bookings WHEN NEW.starting_unknown < OLD.starting_unknown BEGIN SELECT RAISE(ABORT, 'refused'); END"
	mended        = "DROP TRIGGER refuse"
)

// soon is a call as Confirm leaves it, with none of its other emails queued and
// its starting email due from now on.
func (w *world) soon(start time.Time, email string) store.Booking {
	w.t.Helper()
	b := w.scheduled(start, email)
	w.drain()
	w.clock.set(start.Add(-store.StartingBefore))
	return b
}

// isTo says whether a send request carries an email to that visitor.
func isTo(r request, email string) bool {
	return strings.Contains(message(r.body), "<"+email+">\r\n")
}

// answering has Gmail treat each email by the next of those verdicts, and take
// all after them.
func (w *world) answering(verdicts ...verdict) {
	n := 0
	w.google.on(opSend, func(context.Context, request) verdict {
		if n++; n > len(verdicts) {
			return verdict{}
		}
		return verdicts[n-1]
	})
}

// tries is how many emails Gmail was asked to take.
func (w *world) tries() int { return len(w.google.log(opSend)) }

// restart stops the engine as an ordinary stop does and starts another.
func (w *world) restart() {
	w.t.Helper()
	w.engine.Stop(context.Background())
	w.engine = w.newEngine()
	w.start()
}

// startings returns the attempts at starting emails as the trail tells them.
func (w *world) startings() []telemetry.Attrs {
	w.t.Helper()
	out := []telemetry.Attrs{}
	for _, e := range w.recorded("mail.finished") {
		if e.Attrs["kind"] == store.MailStarting {
			wantEqual(w.t, "user", e.User, "")
			out = append(out, e.Attrs)
		}
	}
	return out
}

func TestStartingRunsBeginAndStop(t *testing.T) {
	// R-JIWK-5OTS
	t.Run("one after another", func(t *testing.T) {
		w := newWorld(t)
		w.scheduled(hourAfter(1), "b@example.com")
		w.scheduled(hourAfter(2), "c@example.com")
		w.soon(thursday, "a@example.com")
		gate := w.google.hold(t, opSend)
		ctx, cancel := context.WithCancel(context.Background())
		w.engine.Start(ctx) // returns though the run cannot
		gate.wait(t)
		w.passed()
		wantEqual(t, "timers before the run has ended", len(w.runEnded), 0)
		gate.release()
		w.ran()
		w.clock.set(hourAfter(1).Add(-store.StartingBefore))
		wantEqual(t, "tried before the timer delivers", w.tries(), 1)
		w.run()
		w.clock.set(hourAfter(2).Add(-store.StartingBefore))
		w.run()
		wantEqual(t, "sent", w.google.recipients(t), []string{"a@example.com", "b@example.com", "c@example.com"})
		cancel()
		wantGone(t)
	})
	t.Run("none with a context that is done, nor after Stop", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday, "a@example.com")
		w.engine.Start(over())
		w.engine.Stop(context.Background())
		w.engine.Start(context.Background())
		wantGone(t)
		wantEqual(t, "requests", len(w.google.log()), 0)
	})
	t.Run("one in progress", func(t *testing.T) {
		w := newWorld(t)
		w.scheduled(thursday, "a@example.com")
		w.soon(thursday.Add(5*time.Minute), "b@example.com")
		gate := w.google.hold(t, opSend)
		w.engine.Start(context.Background())
		gate.wait(t)
		w.passed()
		stopped := stop(context.Background(), t, w.engine)
		wantOpenStill(t, stopped)
		gate.release()
		receive(t, stopped, "Stop")
		wantGone(t)
		// The email taken was sent, and no further one was taken.
		wantEqual(t, "sent", w.google.recipients(t), []string{"a@example.com"})
		w.ran()
		w.engine = w.newEngine()
		w.start()
		w.run()
		wantEqual(t, "sent after a restart", w.google.recipients(t), []string{"a@example.com", "b@example.com"})
	})
	t.Run("one abandoned", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday, "a@example.com")
		gate := w.google.hold(t, opSend)
		w.engine.Start(context.Background())
		gate.wait(t)
		w.passed()
		ctx, cancel := context.WithCancel(context.Background())
		stopped := stop(ctx, t, w.engine)
		wantOpenStill(t, stopped)
		cancel()
		receive(t, stopped, "Stop")
		wantGone(t)
		w.wantRecorded("work.failed")
	})
	for name, c := range map[string]struct {
		trigger string
		answers verdict
		tries   int // in all, when every later answer is lost
	}{
		"sent":     {sentRefused, verdict{}, 1},
		"not sent": {unsentRefused, verdict{status: 503}, 3},
	} {
		t.Run("the store failed as it was to be told of one "+name, func(t *testing.T) {
			w := newWorld(t)
			w.soon(thursday, "a@example.com")
			w.must(w.db.Write(t.Context(), execAll(c.trigger)))
			w.answering(c.answers, verdict{lost: true}, verdict{lost: true})
			w.start()
			w.must(w.db.Write(t.Context(), execAll(mended)))
			w.restart() // whose Stop tells it
			for range 3 {
				w.run()
			}
			wantEqual(t, "tried", w.tries(), c.tries)
		})
	}
	t.Run("the store fails to record one while Stop waits", func(t *testing.T) {
		w := newWorld(t)
		// The store reads a clock of its own, which holds a write under way once
		// the test has armed it.
		var armed atomic.Pointer[gate]
		w.store = store.New(w.db, store.Config{Now: func() time.Time {
			if h := armed.Load(); h != nil {
				h.arrived <- struct{}{}
				<-h.open
			}
			return w.clock.Now()
		}, Rand: &source{}, Notice: w.settings.Notice(), RequestsPerHour: 5, MaxHolds: 10, EmailsPerDay: 20})
		w.cfg.Store = w.store
		w.engine = w.newEngine()
		w.soon(thursday, "a@example.com")
		w.must(w.db.Write(t.Context(), execAll(sentRefused)))
		sending := w.google.hold(t, opSend)
		w.engine.Start(context.Background())
		sending.wait(t)
		w.passed()
		stopped := stop(context.Background(), t, w.engine)

		// The store is mended right after the write that fails, so that the next
		// one succeeds.
		recording, repaired := newGate(t), make(chan error, 1)
		armed.Store(recording)
		sending.release()
		recording.wait(t)
		go func() { repaired <- w.db.Write(context.Background(), execAll(mended)) }()
		awaitStack(t, []string{"sql.(*DB).conn"})
		wantOpenStill(t, stopped)
		recording.release()
		w.must(receive(t, repaired, "the store to be mended"))
		receive(t, stopped, "Stop")
		wantGone(t)
		w.wantRecorded("work.failed", telemetry.Attrs{"step": "starting"})

		w.ran()
		w.engine = w.newEngine()
		w.start()
		w.run()
		wantEqual(t, "tried", w.tries(), 1)
	})
	t.Run("the store goes on failing", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday, "a@example.com")
		w.must(w.db.Write(t.Context(), execAll(sentRefused)))
		w.start()
		w.engine.Stop(context.Background())
		wantGone(t)
	})
}

func TestStartingRun(t *testing.T) {
	// R-CEMZ-LTOU
	t.Run("each once, in turn", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		third := w.scheduled(thursday.Add(10*time.Minute), "c@example.com")
		first := w.scheduled(thursday, "a@example.com")
		second := w.scheduled(thursday.Add(5*time.Minute), "b@example.com")
		w.drain()
		w.clock.set(thursday.Add(-time.Minute))
		w.answering(verdict{status: 503}, verdict{lost: true})
		w.run()
		messages := []string{}
		for _, r := range w.google.log(opSend) {
			messages = append(messages, message(r.body))
		}
		wantEqual(t, "handed to Gmail", messages,
			[]string{w.built(store.MailStarting, first), w.built(store.MailStarting, second), w.built(store.MailStarting, third)})
		wantEqual(t, "at once", w.google.mostAtOnce(opSend), 1)
		w.clock.advance(calls.StartingEvery)
		w.run()
		// The second went out in the first run too, which nobody knew.
		wantEqual(t, "sent", w.google.messages()[2:], []string{w.built(store.MailStarting, first), w.built(store.MailStarting, second)})
		w.run()
		wantEqual(t, "tried", w.tries(), 5)
	})
	t.Run("the store is told before the next", func(t *testing.T) {
		w := newWorld(t)
		first := w.scheduled(thursday, "a@example.com")
		w.google.fail(opSend, 400)
		w.start()
		wantEqual(t, "not sent", w.booking(first.ID).NotSent, true)
		w.soon(thursday.Add(5*time.Minute), "b@example.com")
		var marks []bool // of the first call, as each email is sent
		w.google.on(opSend, func(context.Context, request) verdict {
			b, err := w.store.ByID(context.Background(), first.ID)
			if err != nil {
				t.Error(err)
			}
			marks = append(marks, b.NotSent)
			return verdict{}
		})
		w.run()
		wantEqual(t, "marks", marks, []bool{true, false})
	})
	t.Run("the first run in time", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.soon(thursday, "a@example.com")
		w.clock.advance(-time.Second)
		w.run()
		wantEqual(t, "tried too early", w.tries(), 0)
		w.clock.advance(time.Second)
		w.run()
		wantEqual(t, "sent", w.google.recipients(t), []string{"a@example.com"})
		for range 5 {
			w.clock.advance(calls.StartingEvery)
			w.run()
		}
		w.restart()
		wantEqual(t, "tried", w.tries(), 1)
	})
	for name, breaks := range map[string]struct {
		op     string
		status int
	}{
		"400": {opSend, 400}, "401": {opSend, 401}, "403": {opSend, 403}, "429": {opSend, 429}, "500": {opSend, 500}, "503": {opSend, 503},
		"no token, 400": {opToken, 400}, "no token, 502": {opToken, 502},
	} {
		for _, started := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", then sent", true: ", then started"}[started], func(t *testing.T) {
				w := newWorld(t)
				b := w.soon(thursday, "a@example.com")
				w.google.fail(breaks.op, breaks.status)
				w.start()
				for range 9 {
					w.clock.advance(calls.StartingEvery)
					w.run()
				}
				wantEqual(t, "attempts", len(w.startings()), 10)
				wantEqual(t, "sent while it fails", w.google.messages(), nil)
				w.google.on(breaks.op, nil)
				var want []string
				if started {
					w.clock.set(thursday)
				} else {
					w.clock.advance(calls.StartingEvery)
					want = []string{w.built(store.MailStarting, b)}
				}
				w.run()
				wantEqual(t, "sent by the next run", w.google.messages(), want)
				w.run()
				wantEqual(t, "sent in the end", w.google.messages(), want)
			})
		}
	}
	for name, unknown := range map[string]verdict{"a lost answer": {lost: true}, "a 502": {status: 502}} {
		t.Run(name+" every time", func(t *testing.T) {
			w := newWorld(t)
			w.start()
			w.soon(thursday, "a@example.com")
			refused := []verdict{{status: 503}, {status: 403}, {status: 400}}
			w.answering(slices.Concat(refused, []verdict{unknown}, refused, []verdict{unknown})...)
			for range 12 {
				w.clock.advance(calls.StartingEvery)
				w.run()
			}
			wantEqual(t, "tried", w.tries(), 8)
			w.restart()
			wantEqual(t, "tried after a restart", w.tries(), 8)
		})
	}
	for name, c := range map[string]struct {
		trigger string
		answer  verdict
	}{
		"sent":     {sentRefused, verdict{}},
		"not sent": {unsentRefused, verdict{status: 503}},
	} {
		t.Run("the store fails to record one "+name, func(t *testing.T) {
			w := newWorld(t)
			w.start()
			w.scheduled(thursday, "a@example.com")
			w.soon(thursday.Add(5*time.Minute), "b@example.com")
			w.clock.set(thursday.Add(-5 * time.Minute))
			w.must(w.db.Write(t.Context(), execAll(c.trigger)))
			w.answering(c.answer)
			for range 3 {
				w.run()
				wantEqual(t, "tried while it fails", w.tries(), 1)
			}
			w.must(w.db.Write(t.Context(), execAll(mended)))
			w.run()
			want := []string{"a@example.com", "b@example.com"}
			wantEqual(t, "sent once it is mended", w.google.recipients(t), want)
			w.run()
			w.restart()
			wantEqual(t, "sent in the end", w.google.recipients(t), want)
		})
	}
	t.Run("an outcome told late counts", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.soon(thursday, "a@example.com")
		w.must(w.db.Write(t.Context(), execAll(unsentRefused)))
		w.answering(verdict{status: 503}, verdict{lost: true}, verdict{lost: true})
		w.run()
		w.must(w.db.Write(t.Context(), execAll(mended)))
		for range 4 {
			w.run()
		}
		wantEqual(t, "tried", w.tries(), 3) // one known not sent, and two unknown
	})
	t.Run("the store fails to give one", func(t *testing.T) {
		w := newWorld(t)
		w.start()
		w.soon(thursday, "a@example.com")
		w.db.SetFailing(true)
		w.run()
		wantEqual(t, "tried", w.tries(), 0)
		w.db.SetFailing(false)
		w.run()
		wantEqual(t, "sent", w.google.recipients(t), []string{"a@example.com"})
	})
}

func TestStartingRunsWaitForNothing(t *testing.T) {
	// R-CFUV-ZLFJ
	t.Run("nor for anything else", func(t *testing.T) {
		w := newWorld(t)
		c := w.withCampaigns(always(hangs))
		w.start()
		w.call(thursday, "a@example.com", tracking)
		held := w.held(hourAfter(24), "b@example.com")
		w.open(hourAfter(25))
		w.drain()

		// The errands wait for Gmail, a Confirm and a pass for the calendar,
		// and a telling run for campaigns.
		queued := newGate(t)
		w.google.on(opSend, func(ctx context.Context, r request) verdict {
			if !isTo(r, "a@example.com") {
				queued.arrived <- struct{}{}
				select {
				case <-queued.open:
				case <-ctx.Done():
				}
			}
			return verdict{}
		})
		_, err := w.engine.Request(t.Context(), client, ask(hourAfter(25), "c@example.com"))
		w.must(err)
		queued.wait(t)
		insert, result := w.google.hold(t, opInsert), make(chan error, 1)
		go func() { _, err := w.engine.Confirm(context.Background(), held.Link); result <- err }()
		insert.wait(t)
		list := w.google.hold(t, opList)
		w.begin()
		list.wait(t)
		c.await(1)

		w.clock.set(thursday.Add(-store.StartingBefore))
		w.run()
		wantEqual(t, "sent", w.google.recipients(t), []string{"a@example.com"})
		wantEqual(t, "a pass that has ended", len(w.ended), 0)
		for _, gate := range []*gate{queued, insert, list} {
			gate.release()
		}
		w.must(receive(t, result, "Confirm"))
		w.passed()
	})
	t.Run("nor anything else for them", func(t *testing.T) {
		w := newWorld(t)
		c := w.withCampaigns(always(knows))
		w.start()
		w.soon(thursday, "a@example.com")
		gate := newGate(t)
		w.google.on(opSend, func(ctx context.Context, r request) verdict {
			if isTo(r, "a@example.com") {
				gate.arrived <- struct{}{}
				select {
				case <-gate.open:
				case <-ctx.Done():
				}
			}
			return verdict{}
		})
		w.beginRun()
		gate.wait(t)

		blocked := hourAfter(73)
		w.open(blocked)
		w.google.put("theirs", blocked, blocked.Add(time.Hour))
		w.pass()
		wantEqual(t, "an hour taken since", w.state(blocked), calls.Blocked)
		b := w.with(hourAfter(72), "b@example.com", tracking, "")
		w.google.awaitSent(t, 1)
		w.confirm(b)
		w.google.awaitSent(t, 3)
		c.await(1)
		_, err := w.engine.CancelLink(t.Context(), b.Link)
		w.must(err)
		w.google.awaitSent(t, 4)
		w.pass()
		wantEqual(t, "sent", w.finished("sent"), []string{store.MailConfirm, store.MailScheduled, store.MailOwnerScheduled, store.MailOwnerCancelled})
		wantEqual(t, "a run that has ended", len(w.runEnded), 0)
		gate.release()
		w.ran()
	})
	t.Run("and ask Google for nothing else", func(t *testing.T) {
		w := newWorld(t)
		w.soon(thursday, "a@example.com")
		w.clock.advance(-time.Second)
		w.start()
		w.google.forget()
		w.run()
		wantEqual(t, "requests with none due", w.google.ops(), nil)
		w.clock.advance(time.Second)
		w.run()
		wantEqual(t, "requests with one due", w.google.ops(), []string{opSend})
	})
}

func TestStartingEmailAndTheOthers(t *testing.T) {
	// The visitor's zone is New York, where this call is just after midnight, so
	// that its reminder still has a point 15 minutes before.
	early := time.Date(2027, 1, 7, 5, 5, 0, 0, time.UTC)
	const own = "https://meet.example.com/own-link-xyz"
	// linked is a call with a link of its own.
	linked := func(w *world, start time.Time) store.Booking {
		w.t.Helper()
		b := w.held(start, "a@example.com")
		_, err := w.store.Mark(w.t.Context(), b.ID)
		w.must(err)
		b, err = w.store.Schedule(w.t.Context(), b.ID, own)
		w.must(err)
		w.google.put(b.ID, start, start.Add(time.Hour))
		return b
	}
	t.Run("it takes the place of a refused one and of the reminder", func(t *testing.T) {
		// R-CH2S-DD68 R-XO29-UBKF R-XQI2-LV1T
		w := newWorld(t)
		b := linked(w, early)
		w.open(early.Add(time.Hour))
		w.google.fail(opSend, 400)
		w.start()
		w.clock.set(early.Add(-20 * time.Hour))
		w.pass() // which queues the reminder
		if !slices.Contains(w.finished("failed"), store.MailReminder) {
			t.Fatal("no reminder was queued")
		}
		_, err := w.store.Hold(t.Context(), ask(early.Add(time.Hour), "a@example.com"))
		wantErr(t, err, store.ErrAlready)
		notSent := func() bool {
			t.Helper()
			hours, err := w.engine.Hours(t.Context(), early)
			w.must(err)
			return hours[0].Booking.NotSent
		}
		wantEqual(t, "not sent", notSent(), true)

		w.google.on(opSend, nil)
		w.clock.set(early.Add(-10 * time.Minute))
		w.run()
		wantEqual(t, "sent", w.google.messages(), []string{w.built(store.MailStarting, w.booking(b.ID))})
		if said := texts(t, w.google.messages()[0]); !strings.Contains(said, own) || strings.Contains(said, standingCode) {
			t.Errorf("the email has the wrong link:\n%s", said)
		}
		wantEqual(t, "not sent once it was", notSent(), false)
		w.pass()
		w.clock.advance(9 * time.Minute)
		w.pass()
		sent := w.finished("sent")
		slices.Sort(sent)
		wantEqual(t, "sent in the end", sent, []string{store.MailAlready, store.MailOwnerScheduled, store.MailStarting})
		// What went with it left no trace of its own.
		wantEqual(t, "dropped", w.finished("dropped"), []string{store.MailConfirm})
	})
	t.Run("no reminder is queued once it was sent", func(t *testing.T) {
		// R-CH2S-DD68 R-XQI2-LV1T
		for _, sent := range []bool{true, false} {
			w := newWorld(t)
			w.start()
			w.soon(early, "a@example.com")
			want := []string{store.MailReminder}
			if sent {
				w.run()
				want = []string{store.MailStarting}
			}
			w.pass()
			w.pass()
			wantEqual(t, "sent", w.finished("sent"), want)
		}
	})
	t.Run("refused for what it is", func(t *testing.T) {
		// R-CH2S-DD68
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		w.start()
		wantEqual(t, "sent", w.finished("sent"), []string{store.MailScheduled, store.MailOwnerScheduled})
		w.clock.set(thursday.Add(-store.StartingBefore))
		w.google.fail(opSend, 400)
		for range 3 {
			w.run()
			w.pass()
			wantEqual(t, "not sent", w.booking(b.ID).NotSent, false)
		}
		wantEqual(t, "attempts", len(w.startings()), 3)
	})
	t.Run("a call whose event was moved", func(t *testing.T) {
		// R-CH2S-DD68
		w := newWorld(t)
		b := w.scheduled(thursday, "a@example.com")
		w.drain()
		w.start()
		w.google.move(b.ID, thursday.Add(24*time.Hour))
		w.pass()
		w.clock.set(thursday.Add(-store.StartingBefore))
		w.run()
		sent := w.google.messages()
		wantEqual(t, "sent before the visitor's time", sent[len(sent)-1], w.built(store.MailStarting, b))
		w.clock.set(thursday.Add(24*time.Hour - store.StartingBefore))
		w.run()
		wantEqual(t, "attempts", len(w.startings()), 1)
	})
	for name, cancel := range map[string]func(w *world, b store.Booking){
		"by the visitor": func(w *world, b store.Booking) {
			_, err := w.engine.CancelLink(w.t.Context(), b.Link)
			w.must(err)
		},
		"by the owner": func(w *world, b store.Booking) {
			_, err := w.engine.CancelCall(w.t.Context(), b.ID)
			w.must(err)
		},
		"on the calendar": func(w *world, b store.Booking) {
			w.google.remove(b.ID)
			w.pass()
		},
	} {
		t.Run("a call cancelled "+name, func(t *testing.T) {
			// R-CH2S-DD68
			w := newWorld(t)
			w.start()
			b := w.soon(thursday, "a@example.com")
			cancel(w, b)
			w.run()
			w.clock.advance(5 * time.Minute)
			w.run()
			wantEqual(t, "attempts", len(w.startings()), 0)
		})
	}
}

func TestStartingEmailWhileGmailRefuses(t *testing.T) {
	// R-CIAO-R4WX
	refused := func(t *testing.T) (*world, store.Booking) {
		w := newWorld(t)
		w.start()
		b := w.soon(thursday, "a@example.com")
		w.google.refuse(opSend, 403, "accessNotConfigured")
		w.run()
		return w, b
	}
	still := func(w *world, what string) {
		w.t.Helper()
		w.wantDenied(what, opSend, 403, "accessNotConfigured")
	}
	t.Run("until the call has started", func(t *testing.T) {
		w, _ := refused(t)
		for range 4 {
			w.pass()
			still(w, "after a pass")
			w.clock.advance(calls.Every)
			w.run()
		}
		w.google.fail(opSend, 503)
		w.run()
		w.pass()
		still(w, "after an outage")
		w.clock.set(thursday)
		w.pass()
		still(w, "before a starting run has found it started")
		w.run()
		still(w, "before the errands")
		w.pass()
		w.wantGoogle("after them", calls.GoogleWorking)
	})
	t.Run("until it is sent", func(t *testing.T) {
		w, _ := refused(t)
		w.pass()
		w.google.on(opSend, nil)
		w.run()
		w.wantGoogle("once Gmail takes it", calls.GoogleWorking)
	})
	t.Run("until it is refused for what it is", func(t *testing.T) {
		w, _ := refused(t)
		w.pass()
		w.google.fail(opSend, 400)
		w.run()
		w.wantGoogle("once Gmail refuses only it", calls.GoogleWorking)
	})
	t.Run("until a queued email is sent", func(t *testing.T) {
		w, _ := refused(t)
		w.pass()
		still(w, "with no other email")
		w.google.on(opSend, nil)
		w.held(hourAfter(72), "b@example.com")
		w.pass()
		wantEqual(t, "sent", w.google.recipients(t), []string{"b@example.com"})
		w.wantGoogle("once Gmail takes another", calls.GoogleWorking)
	})
	t.Run("begun by a queued email", func(t *testing.T) {
		// R-CEMZ-LTOU
		w := newWorld(t)
		w.start()
		w.soon(thursday, "a@example.com")
		w.held(hourAfter(72), "b@example.com")
		w.google.refuse(opSend, 403, "accessNotConfigured")
		w.pass()
		still(w, "after the errands")
		w.google.on(opSend, nil)
		w.run()
		wantEqual(t, "sent", w.google.recipients(t), []string{"a@example.com"})
		w.wantGoogle("once Gmail takes the starting email", calls.GoogleWorking)
	})
	for _, status := range []int{400, 503} {
		t.Run("one that failed with "+strconv.Itoa(status)+" is not left refused", func(t *testing.T) {
			w := newWorld(t)
			w.start()
			w.soon(thursday, "a@example.com")
			w.google.fail(opSend, status)
			w.run()
			wantEqual(t, "tried", w.tries(), 1)
			w.held(hourAfter(72), "b@example.com")
			w.google.refuse(opSend, 403, "accessNotConfigured")
			w.pass()
			still(w, "after a queued email was refused")
			w.drain()
			w.pass()
			w.wantGoogle("with no other email left", calls.GoogleWorking)
		})
	}
	t.Run("until the call is cancelled", func(t *testing.T) {
		w, b := refused(t)
		_, err := w.store.Cancel(t.Context(), b.ID, false)
		w.must(err)
		w.drain()
		w.run()
		w.pass()
		w.wantGoogle("after the errands", calls.GoogleWorking)
	})
	t.Run("a run that could not look finds nothing out", func(t *testing.T) {
		w, _ := refused(t)
		w.clock.set(thursday)
		w.db.SetFailing(true)
		w.run()
		w.db.SetFailing(false)
		w.pass()
		still(w, "after a run that failed")
	})
}

func TestStartingEmailInTheTrail(t *testing.T) {
	// R-XO29-UBKF
	w := newWorld(t)
	w.start()
	w.scheduled(hourAfter(1), "b@example.com")
	b := w.soon(thursday, "a@example.com")
	ended := func(result string, attempts int64) telemetry.Attrs {
		return telemetry.Attrs{"booking": b.ID, "kind": "starting", "result": result, "attempts": attempts}
	}
	w.answering(verdict{status: 503}, verdict{status: 403}, verdict{lost: true}, verdict{status: 400})
	for range 6 {
		w.run()
	}
	w.wantRecorded("mail.finished", ended("failed", 1), ended("failed", 2), ended("unknown", 3), ended("failed", 4), ended("sent", 5))
	w.wantRecorded("work.failed")

	failure := telemetry.Attrs{"step": "starting"}
	w.db.SetFailing(true)
	w.run()
	w.wantRecorded("work.failed", failure)
	w.db.SetFailing(false)

	// One that cannot be recorded is one attempt, and each run's failure is told.
	w.clock.set(hourAfter(1).Add(-store.StartingBefore))
	w.must(w.db.Write(t.Context(), execAll(sentRefused)))
	w.run()
	w.run()
	w.wantRecorded("work.failed", failure, failure, failure)
	w.must(w.db.Write(t.Context(), execAll(mended)))
	w.run()
	w.wantRecorded("work.failed", failure, failure, failure)
	wantEqual(t, "attempts", len(w.startings()), 6)
}
