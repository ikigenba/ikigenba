package calls_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

func TestTheOwnersChangesChangeNothing(t *testing.T) {
	// R-XB85-FUIW
	t.Parallel()
	allDay := event{"start": event{"date": "2027-01-07"}, "end": event{"date": "2027-01-08"}}
	// life is what becomes of a call on thursday and two opened hours after it when
	// the owner does that to his calendar.
	life := func(t *testing.T, change func(w *world, id string)) []string {
		w := newWorld(t)
		w.start()
		w.open(thursday, hourAfter(1), hourAfter(2))
		call, err := w.request(thursday, "dana@example.com", "")
		w.must(err)
		w.confirm(call)
		synctest.Wait()
		change(w, call.ID)

		var told []string
		tell := func(when string) {
			hours, err := w.engine.Hours(t.Context(), monday)
			w.must(err)
			sent := w.google.messages()
			slices.Sort(sent)
			told = append(told, fmt.Sprintf("%s: %+v, emails %q", when, shown(hours), sent))
		}
		tell("at once")
		_, _, err = w.engine.Look(t.Context(), monday)
		w.must(err)
		synctest.Wait()
		tell("after a look")
		w.restart()
		tell("after a restart")
		next, err := w.request(hourAfter(1), "eve@example.com", "")
		w.must(err)
		w.confirm(next)
		synctest.Wait()
		tell("after another call")
		w.clock.set(thursday.Add(-store.RemindBefore))
		tell("at the reminder")
		w.clock.set(thursday.Add(-store.StartingBefore))
		tell("before the call")
		w.clock.set(hourAfter(3))
		tell("after both calls")
		w.engine.Stop(t.Context())
		return told
	}
	var want []string
	bubble(t, func(t *testing.T) { want = life(t, func(*world, string) {}) })
	eachIn(t, map[string]func(w *world, id string){
		"an event added over all":        func(w *world, _ string) { w.google.put("theirs", hourAfter(-1), hourAfter(4)) },
		"an event added over a day":      func(w *world, _ string) { w.google.put("theirs", thursday, thursday); w.google.tell("theirs", allDay) },
		"the call's moved over another":  func(w *world, id string) { w.google.move(id, hourAfter(1)) },
		"the call's moved ahead":         func(w *world, id string) { w.google.move(id, hourAfter(-24)) },
		"the call's moved far":           func(w *world, id string) { w.google.move(id, hourAfter(24*60)) },
		"the call's moved into the past": func(w *world, id string) { w.google.move(id, hourAfter(-24*7)) },
		"the call's made longer":         func(w *world, id string) { w.google.put(id, thursday, hourAfter(2)) },
		"the call's made an all-day one": func(w *world, id string) { w.google.tell(id, allDay) },
		"the call's given other words":   func(w *world, id string) { w.google.tell(id, event{"summary": "the owner's", "description": "his"}) },
		"the call's deleted":             func(w *world, id string) { w.google.remove(id) },
	}, func(t *testing.T, change func(w *world, id string)) {
		got := life(t, change)
		for i := range want {
			wantEqual(t, "what there is", got[i], want[i])
		}
	})
}

func TestWhoReadsTheCalendar(t *testing.T) {
	// R-BGY9-JLTO
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		w.open(hourAfter(1), hourAfter(2), hourAfter(3), hourAfter(4), hourAfter(5))
		call, next := w.scheduled(thursday, "dana@example.com"), w.scheduled(hourAfter(24), "eve@example.com")
		ctx := t.Context()
		done := func(_ any, err error) { t.Helper(); w.must(err) }
		var hold, failed store.Booking
		for _, c := range []struct {
			what string
			asks bool
			do   func()
		}{
			{"the start", false, w.start},
			{"Hours", false, func() { done(w.engine.Hours(ctx, monday)) }},
			{"Look", true, func() { _, _, err := w.engine.Look(ctx, monday); w.must(err) }},
			{"OpenTimes", true, func() { _, _, err := w.engine.OpenTimes(ctx, []time.Time{hourAfter(6)}); w.must(err) }},
			{"CloseTimes", false, func() { done(w.engine.CloseTimes(ctx, []time.Time{hourAfter(6)})) }},
			{"Request", false, func() { b, err := w.request(hourAfter(1), "kim@example.com", ""); w.must(err); hold = b }},
			{"a correction", false, func() { b, err := w.request(hourAfter(2), "lee@example.com", hold.Fix); w.must(err); hold = b }},
			{"Find", false, func() { done(w.engine.Find(ctx, hold.Link)) }},
			{"FindFix", false, func() { done(w.engine.FindFix(ctx, hold.Fix)) }},
			{"FindID", false, func() { done(w.engine.FindID(ctx, hold.ID)) }},
			{"Trackings", false, func() { _, _ = w.engine.Trackings(ctx, []string{tracking}) }},
			{"Confirm", false, func() { w.confirm(hold) }},
			{"another Confirm", false, func() { w.confirm(hold) }},
			{"a Confirm that fails", false, func() {
				b, err := w.request(hourAfter(3), "max@example.com", "")
				w.must(err)
				w.google.meets(meetNone)
				_, err = w.engine.Confirm(ctx, b.Link)
				wantErr(t, err, calls.ErrUnavailable)
				w.google.meets(meetMade)
				failed = b
			}},
			{"the end of a hold", false, func() {
				w.clock.set(failed.HoldEnds)
				wantEqual(t, "the event of the ended hold stands", slices.Contains(w.google.ids(), failed.ID), false)
			}},
			{"Move", true, func() { w.did(w.engine.Move(ctx, call.ID, hourAfter(4))) }},
			{"a longer SetLength", true, func() { w.did(w.engine.SetLength(ctx, call.ID, 90)) }},
			{"a shorter SetLength", false, func() { w.did(w.engine.SetLength(ctx, call.ID, 30)) }},
			{"a SetLength to the length there is", false, func() { w.did(w.engine.SetLength(ctx, call.ID, 30)) }},
			{"CancelLink", false, func() { w.did(w.engine.CancelLink(ctx, hold.Link)) }},
			{"CancelCall", false, func() { w.did(w.engine.CancelCall(ctx, next.ID)) }},
			{"a restart", false, w.restart},
			{"the call's emails coming due", false, func() {
				n := len(w.google.messages())
				w.clock.set(hourAfter(5))
				wantEqual(t, "emails that came due", len(w.google.messages())-n, 2)
			}},
		} {
			before := len(w.google.log(opList))
			c.do()
			synctest.Wait()
			if asked := len(w.google.log(opList)) - before; asked > 0 != c.asks {
				t.Errorf("%s asked %d times what is on the calendar, want some: %v", c.what, asked, c.asks)
			}
		}
	})
}

// waits keeps when each wait that was begun with it ends.
type waits struct {
	mu   sync.Mutex
	ends []time.Time
}

func (s *waits) after(now func() time.Time) func(time.Duration) <-chan time.Time {
	return func(d time.Duration) <-chan time.Time {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.ends = append(s.ends, now().Add(d))
		return time.After(d)
	}
}

func (s *waits) begun() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.ends)
}

func TestNothingRunsWithNothingDue(t *testing.T) {
	// R-XA09-22S7
	t.Parallel()
	const quiet = 12 * time.Hour
	type trial struct {
		due       time.Time // when the call's next email is
		restarted bool
	}
	eachIn(t, map[string]trial{
		"from a start before the reminder":   {thursday.Add(-store.RemindBefore), true},
		"from a start before the last email": {thursday.Add(-store.StartingBefore), true},
		"on the way to the reminder":         {thursday.Add(-store.RemindBefore), false},
		"on the way to the last email":       {thursday.Add(-store.StartingBefore), false},
	}, func(t *testing.T, c trial) {
		w := newWorld(t)
		begun := &waits{}
		w.cfg.After = begun.after(w.clock.Now)
		// Nobody listens at its socket, so that a request to it ends at once.
		dir := t.TempDir()
		services := filepath.Join(dir, "services.json")
		raw, err := json.Marshal(event{"services": []event{{"name": "campaigns", "url": "https://campaigns.example.com", "socket": filepath.Join(dir, "campaigns"), "description": "fixture", "enabled": true, "mcp": false}}})
		w.must(err)
		w.must(os.WriteFile(services, raw, 0600))
		w.cfg.Campaigns = campaigns.New(campaigns.Config{ServicesPath: services, Telemetry: w.writer, After: time.After})
		w.engine = w.newEngine()

		w.open(thursday, hourAfter(1))
		r := ask(thursday, "dana@example.com")
		r.Tracking = tracking
		b, err := w.store.Hold(t.Context(), r)
		w.must(err)
		w.did(w.store.Mark(t.Context(), b.ID))
		w.did(w.store.Schedule(t.Context(), b.ID, "", store.Sent))
		w.google.put(b.ID, b.Start, b.End())
		telling, owed, err := w.store.NextTelling(t.Context(), "")
		w.must(err)
		wantEqual(t, "campaigns is owed the call", owed, true)
		w.must(w.store.Told(t.Context(), telling, true))

		w.start()
		w.clock.set(c.due.Add(-quiet - time.Minute))
		waited, asked, sent := len(begun.begun()), w.google.asked(), len(w.google.messages())
		if c.restarted {
			w.restart()
		}
		from := w.clock.Now()
		w.clock.advance(quiet)
		for _, end := range begun.begun()[waited:] {
			if !end.After(from.Add(quiet)) {
				t.Errorf("a wait ends %v after all was quiet", end.Sub(from))
			}
		}
		wantEqual(t, "requests to Google", w.google.asked()-asked, 0)
		wantEqual(t, "requests to campaigns", len(w.recorded("sibling.called")), 0)
		w.clock.set(c.due)
		wantEqual(t, "emails once one is due", len(w.google.messages())-sent, 1)
	})
}
