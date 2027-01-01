package cli_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// booked records a call, before the run starts.
func (r *rig) booked(t *testing.T, start time.Time, email, code string) store.Booking {
	t.Helper()
	var b store.Booking
	r.records(t, func(ctx context.Context, s *store.Store) error {
		_, opened := s.Open(ctx, []time.Time{start})
		held, err := s.Hold(ctx, store.Request{Start: start, Name: visitor.name, Email: email, Zone: "America/Chicago", Tracking: code})
		_, marked := s.Mark(ctx, held.ID)
		var scheduled error
		b, scheduled = s.Schedule(ctx, held.ID, ownMeetURL, store.Sent)
		return errors.Join(opened, err, marked, scheduled)
	})
	r.google.put(b.ID, start)
	return b
}

// R-3L0C-JP6E R-3M88-XGX3
func TestRunTellsTheBusOfEveryCall(t *testing.T) {
	r := newRig(t)
	// Every request comes from somebody, has an id, and was brought about by an
	// event of its own, which no call event is to tell.
	base := r.http.Transport
	r.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("X-User-Id") == "" {
			req.Header.Set("X-User-Id", "user-visitor")
		}
		req.Header.Set("X-Request-Id", "made-up-request")
		req.Header.Set(events.CauseHeader, "evt_0123456789abcdef")
		req.Header.Set(events.DepthHeader, "1")
		return base.RoundTrip(req)
	})
	r.start(t)
	r.open(t, "2027-01-07", "2027-01-07", 9, 17)

	var want []events.Event
	// told is what is still to come: the event of a change just made.
	told := func(name, id, code string, start time.Time, confirmed, cancelled string) {
		t.Helper()
		want = append(want, events.Event{Service: "scheduler", Name: name, Attrs: events.Attrs{"call": id, "code": code, "start": when.ID(start), "confirmed": confirmed, "cancelled": cancelled}})
		r.bell.wait(t, name, func() bool { return len(r.bus.events()) >= len(want) })
	}
	// now is the time of the next change, unlike that of any before.
	now := func() string {
		at := r.p.Now().Add(time.Minute + 300*time.Millisecond)
		r.clock(at)
		return at.Format(time.RFC3339)
	}
	ask := func(path, origin string, body map[string]string) {
		t.Helper()
		r.ask(t, path, origin, body)
	}
	// schedule has somebody hold an hour and confirm it.
	schedule := func(start time.Time, email, code string) (id, link, confirmed string) {
		t.Helper()
		body := details(start, typedAs(email))
		body["tracking"] = code
		ask("/visitor/hold", siteOrigin, body)
		link = r.linkTo(t, email)
		id = r.times(t)[when.ID(start)].Call.ID
		confirmed = now()
		ask("/visitor/confirm", siteOrigin, map[string]string{"secret": link})
		told(trail.CallScheduled, id, code, start, confirmed, "")
		ask("/visitor/confirm", siteOrigin, map[string]string{"secret": link})
		return id, link, confirmed
	}
	screen := func(path string, form url.Values) {
		t.Helper()
		if status, body, _ := r.do(t, http.MethodPost, path, form, owner); status != http.StatusSeeOther {
			t.Fatalf("%s is answered %d, %s", path, status, body)
		}
	}

	first, link, confirmed := schedule(callStart, "first@visitor.example", visitor.tracking)
	now()
	r.call(t, "set_call_length", map[string]any{"call": first, "minutes": 30})
	r.call(t, "move_call", map[string]any{"call": first, "time": when.ID(callStart)})
	screen("/owner/move?call="+first, url.Values{"date": {"2027-01-07"}, "hour": {"11"}})
	told(trail.CallMoved, first, visitor.tracking, callStart.Add(time.Hour), confirmed, "")
	now()
	r.call(t, "move_call", map[string]any{"call": first, "time": when.ID(callStart.Add(2 * time.Hour))})
	told(trail.CallMoved, first, visitor.tracking, callStart.Add(2*time.Hour), confirmed, "")
	cancelled := now()
	ask("/visitor/cancel", siteOrigin, map[string]string{"secret": link})
	told(trail.CallCancelled, first, visitor.tracking, callStart.Add(2*time.Hour), confirmed, cancelled)
	ask("/visitor/cancel", siteOrigin, map[string]string{"secret": link})

	second, _, confirmed := schedule(callStart, "second@visitor.example", "")
	cancelled = now()
	screen("/owner/cancel?call="+second, nil)
	told(trail.CallCancelled, second, "", callStart, confirmed, cancelled)

	third, _, confirmed := schedule(callStart, "third@visitor.example", "")
	cancelled = now()
	r.call(t, "cancel_call", map[string]string{"call": third})
	told(trail.CallCancelled, third, "", callStart, confirmed, cancelled)

	// A hold that is given up is no call.
	r.hold(t, callStart, typed())
	ask("/visitor/cancel", siteOrigin, map[string]string{"secret": r.linkTo(t, visitor.email)})
	if code := r.stop(t); code != cli.ExitSuccess {
		t.Fatalf("Run = %d, %q", code, r.errout.String())
	}
	ids := map[string]bool{}
	got := r.bus.events()
	for i := range got {
		ids[got[i].ID] = true
		got[i].ID, got[i].Time = "", time.Time{}
	}
	if !reflect.DeepEqual(got, want) || len(ids) != len(want) || len(r.bus.attempts()) != len(want) {
		t.Fatalf("the bus is told, with %d ids in %d attempts,\n%+v\nwant\n%+v", len(ids), len(r.bus.attempts()), got, want)
	}
}

// R-0NO2-50OW
func TestRunTellsTheBusNothingByItself(t *testing.T) {
	first := newRig(t)
	s, _ := first.seed(t)
	first.booked(t, callStart.AddDate(0, 0, 7), "later@visitor.example", "") // for which each run sets an alarm
	// Each run starts later, and the last long after everything was over.
	r := first
	for i, at := range []time.Time{runInstant, callStart.Add(time.Hour - store.RemindBefore), callStart.Add(time.Hour - store.StartingBefore), callStart.Add(48 * time.Hour)} {
		if i > 0 {
			r = newRig(t)
			r.p.Dir = first.p.Dir
		}
		r.clock(at)
		r.start(t)
		for range 2 { // what is due at the start, and a while later
			r.bell.wait(t, "the alarm set", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.alarm != nil })
			r.clock(r.p.Now().Add(10 * time.Minute))
		}
		if code := r.stop(t); code != cli.ExitSuccess {
			t.Fatalf("Run = %d, %q", code, r.errout.String())
		}
		if tried := r.bus.attempts(); len(tried) != 0 {
			t.Errorf("run %d tells the bus %+v", i, tried)
		}
		if i == 0 && r.google.count(anyRequest) == 0 {
			t.Error("the first run did nothing")
		}
	}
	r.records(t, func(ctx context.Context, records *store.Store) error {
		held, err := records.ByID(ctx, s.held.ID)
		if held.State != store.Expired {
			t.Errorf("the hold is %s", held.State)
		}
		return err
	})
}

// assertLost proves that the trail says once of each of these events that it was
// lost, in order, and that a later run does not emit them.
func (r *rig) assertLost(t *testing.T, want []events.Event) {
	t.Helper()
	var lost []recorded
	for _, e := range want {
		lost = append(lost, recorded{"event.lost", telemetry.Attrs{"event": e.ID, "cause": ""}})
	}
	r.assertRecorded(t, lost, "event.lost")
	if r.errout.String() != "" {
		t.Errorf("Stderr has %q", r.errout.String())
	}
	later := newRig(t)
	later.p.Dir = r.p.Dir
	later.start(t)
	later.list(t)
	later.stop(t)
	if tried := later.bus.attempts(); len(tried) != 0 || len(later.sink.named("event.lost")) != 0 {
		t.Errorf("a later run tells the bus %+v", tried)
	}
}

// R-0MG5-R8Y7
func TestRunLosesAnEventTheBusDoesNotTake(t *testing.T) {
	for name, fails := range map[string]func(context.Context) error{"refused": busRefuses, "failed for too long": busFails} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			b := r.booked(t, callStart, visitor.email, visitor.tracking)
			other := r.booked(t, callStart.Add(2*time.Hour), "other@visitor.example", "")
			r.bus.set(fails)
			// The time goes by only as the run pauses.
			r.p.Sleep = func(_ context.Context, d time.Duration) { r.mu.Lock(); defer r.mu.Unlock(); r.now = r.now.Add(d) }
			r.start(t)
			r.press(t, "/visitor/cancel", b.Link)
			r.bell.wait(t, "the event's loss", func() bool { return len(r.sink.named("event.lost")) == 1 })
			tried := r.bus.attempts()
			for _, e := range tried {
				if !reflect.DeepEqual(e, tried[0]) || e.Name != trail.CallCancelled || e.Attrs["call"] != b.ID {
					t.Fatalf("the bus is told %+v", tried)
				}
			}

			// The next event comes through, and the lost one not again.
			r.bus.set(nil)
			r.press(t, "/visitor/cancel", other.Link)
			r.stop(t)
			if all := r.bus.attempts(); len(all) != len(tried)+1 || all[len(tried)].Attrs["call"] != other.ID || len(r.bus.events()) != 1 {
				t.Errorf("the bus is told %+v after the loss", all[len(tried):])
			}
			r.assertLost(t, tried[:1])
		})
	}
}

// R-0MG5-R8Y7 R-38TC-PZRG
func TestRunGivesEventsUpAtTheEndOfItsStop(t *testing.T) {
	for name, fails := range map[string]func(context.Context) error{"fails": busFails, "never answers": busSilent} {
		t.Run("an events app that "+name, func(t *testing.T) {
			r := newRig(t)
			r.env["DRAIN_SECONDS"], r.p.Sleep = "1", noEnd
			r.bus.set(fails)
			var ids []any
			var links []string
			for n := range 2 {
				b := r.booked(t, callStart.Add(time.Duration(2*n)*time.Hour), fmt.Sprintf("visitor%d@visitor.example", n), "")
				ids, links = append(ids, b.ID), append(links, b.Link)
			}
			r.start(t)
			for _, link := range links {
				r.press(t, "/visitor/cancel", link)
			}
			r.bell.wait(t, "an attempt", func() bool { return len(r.bus.attempts()) == 1 })
			if n := len(r.sink.named("event.lost")); n != 0 {
				t.Fatalf("%d events are lost before the stop", n)
			}
			asked := time.Now()
			code := r.stop(t)
			if took := time.Since(asked); took < time.Second || took >= unsetDrain {
				t.Errorf("the stop took %s; DRAIN_SECONDS is 1", took)
			}
			if code != cli.ExitSuccess || r.out.String() != "" || r.errout.String() != "" {
				t.Errorf("Run = %d, %q, %q", code, r.out.String(), r.errout.String())
			}
			if reason := assertTrailEnds(t, r); reason != stopReason {
				t.Errorf("the trail's reason is %v", reason)
			}
			// The second was never tried, so the trail alone has its id.
			tried, lost := r.bus.attempts(), r.sink.named("event.lost")
			if len(tried) != 1 || tried[0].Attrs["call"] != ids[0] || len(lost) != 2 {
				t.Fatalf("the bus is told %+v, and %d are lost", tried, len(lost))
			}
			second, _ := lost[1].Attrs["event"].(string)
			if second == "" || second == tried[0].ID {
				t.Errorf("the second lost is %q", second)
			}
			r.assertLost(t, []events.Event{tried[0], {ID: second}})
		})
	}
}

// R-38TC-PZRG
func TestRunGivesItsEventsNoDrainOfTheirOwn(t *testing.T) {
	r := newRig(t)
	delete(r.env, "NOTIFY_SOCKET")
	r.env["DRAIN_SECONDS"] = "1"
	b := r.booked(t, callStart, visitor.email, "")
	r.bus.set(busSilent)
	// The removal of the call's event goes on until the run gives it up.
	r.google.set(func(req *http.Request, _ []byte) (*http.Response, error) {
		if req.Method != http.MethodDelete {
			return nil, nil
		}
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	// The bubble's clock tells to the instant how long the stop takes.
	synctest.Test(t, func(t *testing.T) {
		ln := &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
		r.p.Inherit = func(uintptr) (net.Listener, error) { return ln, nil }
		r.p.After, r.p.Sleep = time.After, noEnd
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		done := make(chan int, 1)
		go func() { done <- cli.Run(ctx, r.p) }()
		client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: ln.dial}}
		resp, err := client.Post("http://scheduler.example.test/visitor/cancel", "application/json", strings.NewReader(`{"secret":"`+b.Link+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		synctest.Wait()
		removals := r.google.count(func(s seenRequest) bool { return s.Method == http.MethodDelete })
		if resp.StatusCode != http.StatusOK || removals != 1 || len(r.bus.attempts()) != 1 {
			t.Fatalf("the cancellation is answered %d; %d removals and %d events are under way", resp.StatusCode, removals, len(r.bus.attempts()))
		}
		asked := time.Now()
		cancel(errors.New(stopReason))
		code := <-done
		if took := time.Since(asked); code != cli.ExitSuccess || took != time.Second {
			t.Errorf("Run = %d, %q, %s after it was stopped; DRAIN_SECONDS is 1", code, r.errout.String(), took)
		}
	})
	if reason := assertTrailEnds(t, r); reason != stopReason || len(r.sink.named("event.lost")) != 1 || len(r.bus.attempts()) != 1 {
		t.Errorf("the trail ends with %v, %d events are lost after %d attempts", reason, len(r.sink.named("event.lost")), len(r.bus.attempts()))
	}
}

// R-38TC-PZRG
func TestRunDeliversItsEventsBeforeItReturns(t *testing.T) {
	r := newRig(t)
	waiting := []store.Booking{r.booked(t, callStart, "first@visitor.example", ""), r.booked(t, callStart.Add(2*time.Hour), "second@visitor.example", "")}
	// Nothing gets on until the stop, neither the bus nor the emails.
	let := make(chan struct{})
	letGo := sync.OnceFunc(func() { close(let) })
	defer letGo()
	held := func(ctx context.Context) error {
		select {
		case <-let:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var once sync.Once
	r.bus.set(func(ctx context.Context) error {
		err := held(ctx)
		once.Do(func() { err = errors.New("not now") }) // and then it is tried again
		return err
	})
	stopping := r.stopping()
	r.start(t)
	r.open(t, "2027-01-07", "2027-01-07", 14, 15)
	start := callStart.Add(4 * time.Hour)
	r.hold(t, start, typed())
	link := r.linkTo(t, visitor.email)
	r.google.set(func(req *http.Request, _ []byte) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/messages/send") {
			return nil, held(req.Context())
		}
		return nil, nil
	})
	for _, b := range waiting {
		r.press(t, "/visitor/cancel", b.Link)
	}
	confirmed := make(chan error, 1)
	go func() {
		answer, err := r.tryAsk("/visitor/confirm", siteOrigin, map[string]string{"secret": link}, identity.Caller{})
		if err == nil && answer["state"] != store.Scheduled {
			err = fmt.Errorf("the confirmation is answered %v", answer)
		}
		confirmed <- err
	}()
	// Once its event is there, the confirmation waits for Gmail.
	r.bell.wait(t, "the confirmation", func() bool {
		return r.google.count(func(s seenRequest) bool {
			return s.Method == http.MethodPost && strings.HasPrefix(s.URL, google.CalendarURL)
		}) == 1
	})
	r.cancel(errors.New(stopReason))
	select {
	case <-stopping:
	case <-time.After(patience):
		t.Fatal("Run went on accepting")
	}
	if n := len(r.bus.events()); n != 0 {
		t.Fatalf("%d events were delivered before the stop", n)
	}
	letGo()
	code := r.wait(t)
	got := r.bus.events()
	if err := <-confirmed; err != nil {
		t.Fatal(err)
	}
	if code != cli.ExitSuccess || r.errout.String() != "" || len(r.sink.named("event.lost")) != 0 {
		t.Fatalf("Run = %d, %q, and %d events are lost", code, r.errout.String(), len(r.sink.named("event.lost")))
	}
	var names []string
	for _, e := range got {
		names = append(names, e.Name)
	}
	if want := []string{trail.CallCancelled, trail.CallCancelled, trail.CallScheduled}; !slices.Equal(names, want) ||
		got[0].Attrs["call"] != waiting[0].ID || got[1].Attrs["call"] != waiting[1].ID || got[2].Attrs["start"] != when.ID(start) {
		t.Fatalf("the bus was told %+v by the time Run returned", got)
	}
}
