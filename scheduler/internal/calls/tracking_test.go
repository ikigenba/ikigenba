package calls_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

const tracking = "madeupcodemadeupcodemade22" // a made-up code

// told is what one request to campaigns told of a call.
type told struct {
	Call, Code, Start, Confirmed string
	Cancelled                    *string
}

// reply is how the fake campaigns treats a request: with that status and body,
// or, when hang, with nothing until the client gives it up.
type reply struct {
	status int
	body   string
	hang   bool
}

var (
	knows    = reply{status: 200, body: `{"known":true}`}
	knowsNot = reply{status: 200, body: `{"known":false}`}
	fails    = reply{status: 503}
	hangs    = reply{hang: true}
)

// fakeCampaigns is campaigns' socket.
type fakeCampaigns struct {
	t *testing.T

	mu      sync.Mutex
	changed chan struct{} // closed at each change
	rule    func(call string) reply
	calls   []told
	paths   []string
	headers []http.Header
	busy    int
	most    int
}

// withCampaigns gives the world a campaigns that answers by rule, and an engine
// that knows it.
func (w *world) withCampaigns(rule func(call string) reply) *fakeCampaigns {
	w.t.Helper()
	c := &fakeCampaigns{t: w.t, rule: rule, changed: make(chan struct{})}
	dir, err := os.MkdirTemp("", "sc")
	w.must(err)
	w.t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket, services := filepath.Join(dir, "campaigns"), filepath.Join(dir, "services.json")
	ln, err := net.Listen("unix", socket)
	w.must(err)
	srv := &http.Server{Handler: c, ReadHeaderTimeout: time.Minute}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ln) }()
	w.t.Cleanup(func() { _ = srv.Close(); <-done })
	raw, err := json.Marshal(event{"services": []event{{"name": "campaigns", "url": "https://campaigns.example.com", "socket": socket, "description": "fixture", "enabled": true, "mcp": false}}})
	w.must(err)
	w.must(os.WriteFile(services, raw, 0600))
	w.cfg.Campaigns = campaigns.New(campaigns.Config{ServicesPath: services, Telemetry: w.writer, After: w.after})
	w.engine = w.newEngine()
	return c
}

func always(r reply) func(string) reply { return func(string) reply { return r } }

func (c *fakeCampaigns) change(do func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	do()
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *fakeCampaigns) answers(rule func(call string) reply) { c.change(func() { c.rule = rule }) }

func (c *fakeCampaigns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body told
	if r.URL.Path == "/calls" {
		_ = json.Unmarshal(raw, &body)
	}
	var rule func(string) reply
	c.change(func() {
		c.paths = append(c.paths, r.URL.Path)
		c.headers = append(c.headers, r.Header.Clone())
		if r.URL.Path == "/calls" {
			c.calls = append(c.calls, body)
		}
		c.busy++
		c.most = max(c.most, c.busy)
		rule = c.rule
	})
	defer c.change(func() { c.busy-- })
	answer := rule(body.Call)
	if answer.hang {
		<-r.Context().Done()
		return
	}
	w.WriteHeader(answer.status)
	_, _ = io.WriteString(w, answer.body)
}

func (c *fakeCampaigns) until(what string, done func() bool) {
	c.t.Helper()
	deadline := time.After(patience)
	for {
		c.mu.Lock()
		ok, changed, seen := done(), c.changed, len(c.calls)
		c.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			c.t.Fatalf("campaigns never saw %s, but %d requests", what, seen)
		}
	}
}

// await waits until n calls were told and returns the ids of them all.
func (c *fakeCampaigns) await(n int) []string {
	c.t.Helper()
	c.until("the calls waited for", func() bool { return len(c.calls) >= n })
	var ids []string
	for _, one := range c.seen() {
		ids = append(ids, one.Call)
	}
	return ids
}

func (c *fakeCampaigns) seen() []told {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}

// settled waits until no telling run is there any more, nor any errands that
// were asked for: again begins the goroutines of both.
func (w *world) settled() {
	w.t.Helper()
	deadline := time.Now().Add(patience)
	for again() {
		if time.Now().After(deadline) {
			w.t.Fatal("a telling run does not end")
		}
		runtime.Gosched()
	}
}

// again says whether a goroutine of a telling run or of errands is there.
func again() bool {
	stacks := make([]byte, 1<<22)
	return strings.Contains(string(stacks[:runtime.Stack(stacks, true)]), "calls.(*Engine).again")
}

// with holds an hour for somebody who came with the code, all by the engine.
func (w *world) with(start time.Time, email, code, fix string) store.Booking {
	w.t.Helper()
	w.open(start)
	r := ask(start, email)
	r.Tracking, r.Fix = code, fix
	b, err := w.engine.Request(w.t.Context(), email, r)
	w.must(err)
	return b
}

// call is a call with the code, or with none, that the engine had no part in.
func (w *world) call(start time.Time, email, code string) store.Booking {
	w.t.Helper()
	w.open(start)
	r := ask(start, email)
	r.Tracking = code
	b, err := w.store.Hold(w.t.Context(), r)
	w.must(err)
	_, err = w.store.Mark(w.t.Context(), b.ID)
	w.must(err)
	b, err = w.store.Schedule(w.t.Context(), b.ID, "")
	w.must(err)
	w.google.put(b.ID, start, start.Add(time.Hour))
	return b
}

func (w *world) confirm(b store.Booking) {
	w.t.Helper()
	b, err := w.engine.Confirm(w.t.Context(), b.Link)
	w.must(err)
	wantEqual(w.t, "state", b.State, store.Scheduled)
}

// untold returns the ids of the bookings campaigns is still to be told of.
func (w *world) untold() []string {
	w.t.Helper()
	ids := []string{}
	for after := ""; ; after = ids[len(ids)-1] {
		t, found, err := w.store.NextTelling(w.t.Context(), after)
		w.must(err)
		if !found {
			return ids
		}
		ids = append(ids, t.Booking)
	}
}

func spelled(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func hourAfter(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }

func TestTellingACall(t *testing.T) {
	// R-6FYH-VYBF
	w := newWorld(t)
	c := w.withCampaigns(always(knows))
	w.start()
	b := w.with(thursday, "dana@example.com", tracking, "")
	b = w.with(hourAfter(1), "dora@example.com", "", b.Fix)
	w.pass()
	w.clock.advance(time.Minute)
	confirmed := w.clock.Now()
	wantEqual(t, "told of a hold", len(c.seen()), 0)

	w.confirm(b)
	c.await(1)
	w.settled()
	w.confirm(b)
	want := told{Call: b.ID, Code: tracking, Start: spelled(hourAfter(1)), Confirmed: spelled(confirmed)}
	wantEqual(t, "told", c.seen(), []told{want})

	w.clock.advance(time.Minute)
	w.google.move(b.ID, hourAfter(3))
	w.pass()
	c.await(2)
	w.settled()
	w.pass()
	w.settled()
	want.Start = spelled(hourAfter(3))
	wantEqual(t, "told once it moved", c.seen()[1:], []told{want})

	w.clock.advance(time.Minute)
	_, err := w.engine.CancelLink(t.Context(), b.Link)
	w.must(err)
	c.await(3)
	cancelled := spelled(w.clock.Now())
	want.Cancelled = &cancelled
	w.settled()
	w.pass()
	w.settled()
	wantEqual(t, "told once it was cancelled", c.seen()[2:], []told{want})

	// A hold that is given up is nothing to it, nor is a call without a code.
	given := w.with(thursday, "kim@example.com", tracking, "")
	_, err = w.engine.CancelLink(t.Context(), given.Link)
	w.must(err)
	bare := w.with(hourAfter(2), "lee@example.com", "no code", "")
	w.confirm(bare)
	_, err = w.engine.CancelCall(t.Context(), bare.ID)
	w.must(err)
	w.pass()
	w.settled()
	wantEqual(t, "requests", len(c.seen()), 3)
	wantEqual(t, "requests at once", c.most, 1)
}

func TestEachWayACallIsCancelledIsTold(t *testing.T) {
	// R-6FYH-VYBF
	for name, cancel := range map[string]func(w *world, b store.Booking){
		"by the visitor": func(w *world, b store.Booking) {
			_, err := w.engine.CancelLink(w.t.Context(), b.Link)
			w.must(err)
		},
		"by the owner": func(w *world, b store.Booking) {
			// Whoever asks is in the context, and is not campaigns' to know.
			ctx := identity.NewContext(w.t.Context(), identity.Caller{UserID: "user-owner", Email: "owner@example.com", RequestID: "request"})
			_, err := w.engine.CancelCall(ctx, b.ID)
			w.must(err)
		},
		"on the calendar": func(w *world, b store.Booking) {
			w.google.remove(b.ID)
			w.pass()
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c := w.withCampaigns(always(knows))
			b := w.call(thursday, "dana@example.com", tracking)
			w.start()
			c.await(1)
			w.settled()
			cancel(w, b)
			c.await(2)
			w.settled()
			seen := c.seen()
			if len(seen) != 2 || seen[0].Cancelled != nil || seen[1].Cancelled == nil || *seen[1].Cancelled != spelled(w.clock.Now()) {
				t.Fatalf("told %+v", seen)
			}
			for _, h := range c.headers {
				if len(h.Values("X-User-Id"))+len(h.Values("X-User-Email")) != 0 {
					t.Errorf("headers %v", h)
				}
			}
		})
	}
}

func TestTellingRunsAreAskedFor(t *testing.T) {
	// R-6FYH-VYBF: a call campaigns never takes shows each run by one request.
	w := newWorld(t)
	c := w.withCampaigns(always(fails))
	stuck := w.call(thursday, "dana@example.com", tracking)
	bare := func(n int, email string) store.Booking { return w.call(hourAfter(n), email, "") }
	byVisitor, byOwner, byCalendar, moved := bare(1, "a@example.com"), bare(2, "b@example.com"), bare(3, "c@example.com"), bare(4, "d@example.com")
	runs := 0
	ran := func(what string, n int) {
		t.Helper()
		runs += n
		c.await(runs)
		w.settled()
		wantEqual(t, "runs after "+what, len(c.seen()), runs)
	}
	w.start()
	ran("the first pass", 1)
	w.pass()
	ran("another pass", 1)

	held, given := w.held(hourAfter(5), "e@example.com"), w.held(hourAfter(6), "f@example.com")
	w.confirm(held)
	ran("a confirmation", 1)
	w.confirm(held)
	ran("one that scheduled nothing", 0)
	_, err := w.engine.CancelLink(t.Context(), given.Link)
	w.must(err)
	ran("the end of a hold", 0)
	_, err = w.engine.CancelLink(t.Context(), byVisitor.Link)
	w.must(err)
	ran("a cancellation", 1)
	_, err = w.engine.CancelLink(t.Context(), byVisitor.Link)
	wantErr(t, err, store.ErrNotCancellable)
	ran("one of a call cancelled before", 0)
	_, err = w.engine.CancelCall(t.Context(), byOwner.ID)
	w.must(err)
	ran("the owner's cancellation", 1)

	// These two come of a pass, which has a run of its own: it is let end first.
	for what, change := range map[string]func(){
		"a deleted event": func() { w.google.remove(byCalendar.ID) },
		"a moved event":   func() { w.google.move(moved.ID, hourAfter(7)) },
	} {
		change()
		gate := w.google.hold(t, opList)
		w.begin()
		gate.wait(t)
		ran("the beginning of a pass", 1)
		w.google.on(opList, nil)
		gate.release()
		w.passed()
		ran(what, 1)
		w.pass()
		ran("a pass after "+what, 1)
	}
	wantEqual(t, "untold", w.untold(), []string{stuck.ID})
}

func TestOneRunFollowsAnother(t *testing.T) {
	// R-6FYH-VYBF
	w := newWorld(t)
	gate, first := newGate(t), true
	c := w.withCampaigns(func(string) reply {
		if first {
			first = false
			gate.arrived <- struct{}{}
			<-gate.open
		}
		return fails
	})
	w.call(thursday, "dana@example.com", tracking)
	w.start()
	gate.wait(t)
	if !again() {
		t.Fatal("settled does not see a telling run")
	}
	for n := range 3 {
		b := w.call(hourAfter(n+1), []string{"a@example.com", "b@example.com", "c@example.com"}[n], "")
		_, err := w.engine.CancelCall(t.Context(), b.ID)
		w.must(err)
	}
	w.pass()
	wantEqual(t, "requests", len(c.seen()), 1)
	gate.release()
	c.await(2)
	w.settled()
	wantEqual(t, "requests", len(c.seen()), 2)
	wantEqual(t, "requests at once", c.most, 1)
}

func TestTellingUntilCampaignsAnswers(t *testing.T) {
	// R-6FYH-VYBF
	w := newWorld(t)
	c := w.withCampaigns(always(fails))
	var all []store.Booking
	for n, email := range []string{"a@example.com", "b@example.com", "c@example.com"} {
		all = append(all, w.call(hourAfter(n), email, tracking))
	}
	slices.SortFunc(all, func(a, b store.Booking) int { return strings.Compare(a.ID, b.ID) })
	ids := []string{all[0].ID, all[1].ID, all[2].ID}
	w.start()
	wantEqual(t, "told, in order", c.await(3), ids)
	w.settled()
	wantEqual(t, "untold", w.untold(), ids)

	// The first of them keeps no other waiting, and is tried again.
	c.answers(func(call string) reply {
		if call == ids[0] {
			return reply{status: 200, body: "<!doctype html>"}
		}
		return knows
	})
	w.pass()
	wantEqual(t, "told again", c.await(6)[3:], ids)
	w.settled()
	wantEqual(t, "untold", w.untold(), ids[:1])
	w.pass()
	wantEqual(t, "the one left", c.await(7)[6:], ids[:1])
	w.settled()

	// It is told after a restart, in the state it then has, which it came to
	// while nothing answered, and long after its hour.
	w.google.move(ids[0], hourAfter(9))
	w.pass()
	w.settled()
	_, err := w.engine.CancelCall(t.Context(), ids[0])
	w.must(err)
	cancelled := spelled(w.clock.Now())
	w.settled()
	w.engine.Stop(context.Background())
	w.clock.set(thursday.Add(48 * time.Hour))
	c.answers(always(knows))
	n := len(c.seen())
	w.engine = w.newEngine()
	w.start()
	c.await(n + 1)
	w.settled()
	w.pass()
	w.settled()
	wantEqual(t, "told in the end", c.seen()[n:], []told{{Call: ids[0], Code: tracking, Start: spelled(hourAfter(9)), Confirmed: spelled(monday), Cancelled: &cancelled}})
	wantEqual(t, "untold", w.untold(), []string{})
}

func TestTellingAfterALostAnswer(t *testing.T) {
	// R-6FYH-VYBF
	w := newWorld(t)
	c := w.withCampaigns(always(reply{status: 200, body: `{"known":tr`}))
	w.call(thursday, "dana@example.com", tracking)
	w.start()
	c.await(1)
	w.settled()
	c.answers(always(knows))
	w.pass()
	c.await(2)
	w.settled()
	w.pass()
	w.settled()
	seen := c.seen()
	wantEqual(t, "requests", len(seen), 2)
	wantEqual(t, "told again", seen[1], seen[0])
}

func TestTellingOfAnUnknownCode(t *testing.T) {
	// R-6FYH-VYBF
	w := newWorld(t)
	c := w.withCampaigns(always(knowsNot))
	b := w.call(thursday, "dana@example.com", tracking)
	w.start()
	c.await(1)
	w.settled()
	c.answers(always(knows))
	w.google.move(b.ID, hourAfter(2))
	w.pass()
	_, err := w.engine.CancelCall(t.Context(), b.ID)
	w.must(err)
	w.pass()
	w.settled()
	wantEqual(t, "requests", len(c.seen()), 1)
}

func TestTellingWaitsForNoGoogle(t *testing.T) {
	// R-6FYH-VYBF
	w := newWorld(t)
	c := w.withCampaigns(always(knows))
	w.call(thursday, "dana@example.com", tracking)
	gate := w.google.hold(t, opList)
	w.engine.Start(context.Background())
	gate.wait(t)
	c.await(1)
	w.settled()
	wantEqual(t, "untold", w.untold(), []string{})
	gate.release()
	w.passed()
}

func TestAStoreFailureEndsATellingRun(t *testing.T) {
	// R-6FYH-VYBF R-HZC6-ZQCI
	steps := func(w *world) (n int) {
		for _, e := range w.recorded("work.failed") {
			if e.Attrs["step"] == "tracking" {
				wantEqual(w.t, "attributes", e.Attrs, telemetry.Attrs{"step": "tracking"})
				wantEqual(w.t, "user", e.User, "")
				n++
			}
		}
		return n
	}
	w := newWorld(t)
	c := w.withCampaigns(func(string) reply {
		w.db.SetFailing(true)
		return knows
	})
	w.call(thursday, "a@example.com", tracking)
	w.call(hourAfter(1), "b@example.com", tracking)
	w.start()
	c.await(1)
	w.settled()
	wantEqual(t, "requests", len(c.seen()), 1)
	wantEqual(t, "failures told", steps(w), 1)
	w.pass() // which cannot even read what there is to tell
	w.settled()
	wantEqual(t, "requests", len(c.seen()), 1)
	wantEqual(t, "failures told", steps(w), 2)
	w.db.SetFailing(false)
	c.answers(always(knows))
	w.pass()
	c.await(3)
	w.settled()
	wantEqual(t, "untold", w.untold(), []string{})
	wantEqual(t, "failures told", steps(w), 2)
}

func TestStopAbandonsATell(t *testing.T) {
	// R-HQSW-BC5N R-IF6V-YQZJ R-6FYH-VYBF
	t.Run("alone", func(t *testing.T) {
		w := newWorld(t)
		c := w.withCampaigns(always(hangs))
		first, second := w.call(thursday, "a@example.com", tracking), w.call(hourAfter(1), "b@example.com", tracking)
		w.drain()
		w.start()
		c.await(1)
		receive(t, stop(context.Background(), t, w.engine), "Stop")
		wantGone(t)
		wantEqual(t, "requests", len(c.seen()), 1)
		wantEqual(t, "requests begun", len(w.recorded("sibling.called")), 1)
		wantEqual(t, "untold", w.untold(), slices.Sorted(slices.Values([]string{first.ID, second.ID})))
		wantEqual(t, "failures told", len(w.recorded("work.failed")), 0)
	})
	t.Run("while Google holds a call", func(t *testing.T) {
		w := newWorld(t)
		c := w.withCampaigns(always(hangs))
		w.call(thursday, "a@example.com", tracking)
		b := w.held(hourAfter(1), "b@example.com")
		w.drain()
		w.start()
		c.await(1)
		gate, result := w.google.hold(t, opInsert), make(chan error, 1)
		go func() { _, err := w.engine.Confirm(t.Context(), b.Link); result <- err }()
		gate.wait(t)
		stopped := stop(context.Background(), t, w.engine)
		c.until("the end of the request", func() bool { return c.busy == 0 })
		wantOpenStill(t, stopped)
		gate.release()
		receive(t, stopped, "Stop")
		w.must(receive(t, result, "Confirm"))
		wantEqual(t, "state", w.booking(b.ID).State, store.Scheduled)
		wantEqual(t, "requests", len(c.seen()), 1)
	})
}

func TestTrackings(t *testing.T) {
	// R-IBJ6-TFRG
	w := newWorld(t)
	nothing := func(e *calls.Engine) {
		t.Helper()
		found, err := e.Trackings(t.Context(), []string{tracking})
		if found != nil || !errors.Is(err, campaigns.ErrUnavailable) {
			t.Errorf("found %v, %v", found, err)
		}
		found, err = e.Trackings(t.Context(), []string{""})
		w.must(err)
		wantEqual(t, "found", found, map[string]campaigns.Tracking{})
	}
	nothing(w.engine) // it was given no client
	c := w.withCampaigns(always(fails))
	nothing(w.engine)
	c.answers(always(reply{status: 200, body: `{"tracking":[{"code":"` + tracking + `","id":"T-1","candidate":"c","label":"l"}]}`}))

	// Everything else of the engine's is held up by Google and by campaigns.
	b := w.held(thursday, "a@example.com")
	gate, result := w.google.hold(t, opList), make(chan error, 1)
	w.engine.Start(context.Background())
	gate.wait(t)
	go func() { _, err := w.engine.Confirm(context.Background(), b.Link); result <- err }()
	gate.wait(t)
	found, err := w.engine.Trackings(t.Context(), []string{tracking, "other"})
	w.must(err)
	wantEqual(t, "found", found, map[string]campaigns.Tracking{tracking: {ID: "T-1", Candidate: "c", Label: "l"}})
	gate.release()
	w.must(receive(t, result, "Confirm"))
	w.passed()

	c.answers(always(hangs))
	ctx, cancel := context.WithCancel(t.Context())
	n := len(c.paths)
	go func() { _, err := w.engine.Trackings(ctx, []string{tracking}); result <- err }()
	c.until("the request", func() bool { return len(c.paths) > n })
	cancel()
	wantErr(t, receive(t, result, "Trackings"), campaigns.ErrUnavailable)
}

func TestCampaignsChangesNothing(t *testing.T) {
	// R-IF6V-YQZJ
	type outcome struct {
		Bookings []store.Booking
		Returned []store.Booking
		Hours    []described
		Emails   []string
		Calendar []string
		Kinds    []string
	}
	run := func(t *testing.T, rule func(string) reply) outcome {
		w := newWorld(t)
		var c *fakeCampaigns
		if rule != nil {
			c = w.withCampaigns(rule)
		}
		var out outcome
		returned := func(b store.Booking, err error) store.Booking {
			t.Helper()
			w.must(err)
			out.Returned = append(out.Returned, b)
			return b
		}
		w.start()
		first := returned(w.with(thursday, "wrong@example.com", tracking, ""), nil)
		b := returned(w.with(thursday, "dana@example.com", "", first.Fix), nil)
		w.google.awaitSent(t, 2)
		returned(w.engine.Find(t.Context(), b.Link))
		returned(w.engine.FindFix(t.Context(), b.Fix))
		returned(w.engine.Confirm(t.Context(), b.Link))
		w.google.awaitSent(t, 4)
		if c != nil {
			c.await(1) // it has the request, and may never answer
		}
		other := returned(w.with(hourAfter(1), "kim@example.com", tracking, ""), nil)
		w.google.awaitSent(t, 5)
		returned(w.engine.Confirm(t.Context(), other.Link))
		w.google.awaitSent(t, 7)
		w.google.move(b.ID, hourAfter(4))
		w.pass()
		w.google.awaitSent(t, 8)
		hours, err := w.engine.Hours(t.Context(), monday)
		w.must(err)
		out.Hours = describe(hours)
		returned(w.engine.CancelLink(t.Context(), b.Link))
		w.google.awaitSent(t, 9)
		returned(w.engine.CancelCall(t.Context(), other.ID))
		w.google.awaitSent(t, 11)
		w.pass()
		w.pass()
		if c != nil {
			c.await(2 - map[bool]int{true: 1}[rule("").hang])
		}
		receive(t, stop(context.Background(), t, w.engine), "Stop")
		for _, id := range []string{first.ID, b.ID, other.ID} {
			out.Bookings = append(out.Bookings, w.booking(id))
		}
		// The two emails of one moment may go in either order.
		out.Emails, out.Calendar, out.Kinds = slices.Sorted(slices.Values(w.google.messages())), w.google.ids(), w.finished("sent")
		slices.Sort(out.Kinds)
		return out
	}
	want := run(t, nil)
	wantEqual(t, "emails", len(want.Emails), 11)
	wantEqual(t, "events left", want.Calendar, []string{})
	wantEqual(t, "states", []string{want.Bookings[1].State, want.Bookings[2].State}, []string{store.Cancelled, store.Cancelled})
	for name, rule := range map[string]func(string) reply{
		"knows": always(knows), "does not know": always(knowsNot), "fails": always(fails), "hangs": always(hangs), "is no campaigns": always(reply{status: 302, body: "<html>"}),
	} {
		t.Run(name, func(t *testing.T) { wantEqual(t, "outcome", run(t, rule), want) })
	}
}
