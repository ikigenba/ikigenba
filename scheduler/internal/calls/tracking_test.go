package calls_test

import (
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"

	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// Two made-up tracking codes.
const (
	tracking = "madeupcodemadeupcodemade22"
	another  = "zzyyxxwwvvuuttssrrqqpp7766"
)

// told is what one request to campaigns told of a call.
type told struct {
	Call, Code, Start, Confirmed string
	Cancelled                    *string
}

// reply is a status and a body campaigns answers with.
type reply struct {
	status int
	body   string
}

var (
	knows    = reply{200, `{"known":true}`}
	knowsNot = reply{200, `{"known":false}`}
	cut      = reply{200, `{"known":tr`} // an answer lost on its way
	fails    = reply{503, ""}
)

// fakeCampaigns is campaigns' socket. It never takes the call stuck, which so
// shows each time the scheduler goes through the calls to be told.
type fakeCampaigns struct {
	t     *testing.T
	stuck string
	late  chan time.Time // ends the wait for the answer under way

	mu       sync.Mutex
	changed  chan struct{} // closed at each request
	rule     func() reply
	calls    []told
	requests []string // as they came, headers and all
}

// withCampaigns gives the world a campaigns that answers so, and an engine that
// knows it.
func (w *world) withCampaigns(answer reply) *fakeCampaigns {
	w.t.Helper()
	c := &fakeCampaigns{t: w.t, changed: make(chan struct{}), late: make(chan time.Time), stuck: w.call(hourAfter(30), "stuck@example.com").ID}
	c.answers(answer)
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
	w.cfg.Campaigns = campaigns.New(campaigns.Config{ServicesPath: services, Telemetry: w.writer, After: func(time.Duration) <-chan time.Time { return c.late }})
	w.engine = w.newEngine()
	return c
}

func (c *fakeCampaigns) answers(r reply) { c.by(func() reply { return r }) }

// by has rule give every answer from now on.
func (c *fakeCampaigns) by(rule func() reply) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rule = rule
}

// expire ends the wait for the answer that campaigns holds.
func (c *fakeCampaigns) expire() {
	c.t.Helper()
	select {
	case c.late <- time.Time{}:
	case <-time.After(patience):
		c.t.Fatal("nothing waits for an answer of campaigns'")
	}
}

// holds has every answer from now on wait at a gate, and then be r.
func (c *fakeCampaigns) holds(r reply) *gate {
	c.t.Helper()
	gate := newGate(c.t)
	c.by(func() reply {
		gate.arrived <- struct{}{}
		<-gate.open
		return r
	})
	return gate
}

func (c *fakeCampaigns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := httputil.DumpRequest(r, true)
	var one told
	_ = json.NewDecoder(r.Body).Decode(&one)
	c.mu.Lock()
	c.calls = append(c.calls, one)
	c.requests = append(c.requests, string(raw))
	rule := c.rule
	close(c.changed)
	c.changed = make(chan struct{})
	c.mu.Unlock()
	answer := fails
	if one.Call != c.stuck {
		answer = rule()
	}
	w.WriteHeader(answer.status)
	_, _ = io.WriteString(w, answer.body)
}

// of returns what was told of the call with that id, in order.
func (c *fakeCampaigns) of(id string) []told {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(c.calls), func(one told) bool { return one.Call != id })
}

// await waits until the call with that id was told n times and returns them.
func (c *fakeCampaigns) await(id string, n int) []told {
	c.t.Helper()
	deadline := time.After(patience)
	for {
		c.mu.Lock()
		changed := c.changed
		c.mu.Unlock()
		if seen := c.of(id); len(seen) >= n {
			return seen
		}
		select {
		case <-changed:
		case <-deadline:
			c.t.Fatalf("campaigns was told %v, and not %d times", c.of(id), n)
		}
	}
}

// rounds runs a pass, which finds what the calendar has, then two more, and
// waits until the stuck call was told in both. Between the two every other call
// that is to be told had its turn, as it stood after the first pass: a telling
// run already under way when rounds is called may have read it before.
func (w *world) rounds(c *fakeCampaigns) {
	w.t.Helper()
	w.pass()
	for range 2 {
		n := len(c.of(c.stuck))
		w.pass()
		c.await(c.stuck, n+1)
	}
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

// call is a call that came with tracking and that the engine had no part in.
func (w *world) call(start time.Time, email string) store.Booking {
	w.t.Helper()
	w.open(start)
	r := ask(start, email)
	r.Tracking = tracking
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

// cancels are the ways a call is cancelled.
var cancels = map[string]func(w *world, b store.Booking){
	"by the visitor": func(w *world, b store.Booking) {
		_, err := w.engine.CancelLink(w.t.Context(), b.Link)
		w.must(err)
	},
	"by the owner": func(w *world, b store.Booking) {
		ctx := identity.NewContext(w.t.Context(), identity.Caller{UserID: "user-owner", Email: "owner@example.com", RequestID: "request"})
		_, err := w.engine.CancelCall(ctx, b.ID)
		w.must(err)
	},
	"on the calendar": func(w *world, b store.Booking) {
		w.google.remove(b.ID)
		w.pass()
	},
}

func spelled(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func hourAfter(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }

func TestTheCodeOfABooking(t *testing.T) {
	// R-TPAK-31O8
	w := newWorld(t)
	kept := func(what string, b store.Booking, email, code string) {
		t.Helper()
		wantEqual(t, "code of "+what, b.Tracking, code)
		typed := ask(b.Start, email)
		wantEqual(t, "details of "+what, []string{b.Name, b.Email, b.Phone, b.Note}, []string{typed.Name, typed.Email, typed.Phone, typed.Note})
	}
	for sent, code := range map[string]string{
		tracking: tracking, "MadeUp" + tracking[6:]: tracking, another: another, "": "",
		tracking[:25]: "", tracking + "a": "", tracking[:25] + "1": "", tracking[:25] + "8": "", " " + tracking[1:]: "",
		tracking[:25] + "\u212a": "", // which lower case would make a k
	} {
		b := w.with(thursday, "dana@example.com", sent, "")
		kept("one sent with "+sent, w.booking(b.ID), "dana@example.com", code)
		_, err := w.engine.CancelLink(t.Context(), b.Link)
		w.must(err)
		w.clock.advance(store.RequestWindow) // which lets the address ask again
	}

	first := w.with(thursday, "dana@example.com", tracking, "")
	kept("a correction", w.with(thursday, "dora@example.com", another, first.Fix), "dora@example.com", tracking)
	bare := w.with(hourAfter(1), "kim@example.com", "no code", "")
	kept("a correction of a hold with none", w.with(hourAfter(1), "lee@example.com", another, bare.Fix), "lee@example.com", another)
}

func TestTellingACall(t *testing.T) {
	// R-TQIG-GTEX
	for name, cancel := range cancels {
		t.Run("cancelled "+name, func(t *testing.T) {
			w := newWorld(t)
			c := w.withCampaigns(knows)
			w.start()
			b := w.with(thursday, "dana@example.com", tracking, "")
			w.rounds(c)
			wantEqual(t, "told of a hold", len(c.of(b.ID)), 0)

			w.clock.advance(time.Minute)
			want := told{Call: b.ID, Code: tracking, Start: spelled(thursday), Confirmed: spelled(w.clock.Now())}
			w.confirm(b)
			wantEqual(t, "told once confirmed", c.await(b.ID, 1), []told{want})

			w.google.move(b.ID, hourAfter(3))
			w.pass()
			want.Start = spelled(hourAfter(3))
			wantEqual(t, "told once moved", c.await(b.ID, 2)[1:], []told{want})

			w.clock.advance(time.Minute)
			cancel(w, b)
			cancelled := spelled(w.clock.Now())
			want.Cancelled = &cancelled
			wantEqual(t, "told once cancelled", c.await(b.ID, 3)[2:], []told{want})
		})
	}
}

func TestWhatCampaignsIsNotTold(t *testing.T) {
	// R-TQIG-GTEX
	w := newWorld(t)
	c := w.withCampaigns(knowsNot)
	w.start()
	given := w.with(thursday, "dana@example.com", tracking, "")
	cancels["by the visitor"](w, given)
	bare := w.with(thursday, "kim@example.com", "", "")
	w.confirm(bare)
	unknown := w.with(hourAfter(1), "lee@example.com", tracking, "")
	w.confirm(unknown)
	c.await(unknown.ID, 1)
	w.rounds(c)

	c.answers(knows)
	over := w.with(hourAfter(2), "tess@example.com", tracking, "")
	w.confirm(over)
	c.await(over.ID, 1)
	w.google.move(bare.ID, hourAfter(5))
	w.google.move(unknown.ID, hourAfter(6))
	w.rounds(c)
	cancels["by the owner"](w, bare)
	cancels["by the owner"](w, unknown)
	w.clock.set(hourAfter(2))
	w.google.move(over.ID, hourAfter(7))
	w.rounds(c)
	for what, one := range map[string]struct {
		id string
		n  int
	}{"a hold given up": {given.ID, 0}, "a call without a code": {bare.ID, 0}, "a call with an unknown code": {unknown.ID, 1}, "a call moved once its time had come": {over.ID, 1}} {
		wantEqual(t, "tellings of "+what, len(c.of(one.id)), one.n)
	}
}

func TestTellingUntilCampaignsAnswers(t *testing.T) {
	// R-2BOJ-PAWN
	// Campaigns gives answer until, in the end, it gives settles.
	for name, tc := range map[string]struct{ answer, settles reply }{
		"fails":               {fails, knows},
		"has its answer lost": {cut, knowsNot},
	} {
		for what, change := range map[string]func(w *world, b store.Booking, want *told){
			"scheduled": func(w *world, b store.Booking, _ *told) { w.confirm(b) },
			"moved": func(w *world, b store.Booking, want *told) {
				w.google.move(b.ID, hourAfter(3))
				w.pass()
				want.Start = spelled(hourAfter(3))
			},
			"cancelled": func(w *world, b store.Booking, want *told) {
				cancels["by the visitor"](w, b)
				cancelled := spelled(monday)
				want.Cancelled = &cancelled
			},
		} {
			t.Run("campaigns "+name+" about a call "+what, func(t *testing.T) {
				w := newWorld(t)
				c := w.withCampaigns(knows)
				w.start()
				b := w.with(thursday, "dana@example.com", tracking, "")
				if what != "scheduled" {
					w.confirm(b)
				}
				w.rounds(c)
				n := len(c.of(b.ID))
				want := told{Call: b.ID, Code: tracking, Start: spelled(thursday), Confirmed: spelled(monday)}
				// inHand has a pass tell of the call and campaigns hold its answer.
				inHand := func() *gate {
					t.Helper()
					gate := c.holds(tc.settles)
					w.pass()
					gate.wait(t)
					n = len(c.of(b.ID))
					return gate
				}
				// tried has three passes tell of the call, the first begun before.
				tried := func() {
					t.Helper()
					for i := range 3 {
						if i > 0 {
							w.pass()
						}
						n++
						wantEqual(t, "told at a pass", c.await(b.ID, n)[n-1], want)
					}
				}
				restart := func() {
					t.Helper()
					w.engine.Stop(t.Context())
					w.engine = w.newEngine()
					w.start()
				}
				c.answers(tc.answer)
				change(w, b, &want)
				tried()
				inHand()

				// It goes on after a restart and after the call. As campaigns has the
				// call in hand, the stop leaves no telling that is yet to reach it.
				w.clock.set(hourAfter(48))
				c.answers(tc.answer)
				restart()
				tried()

				// Whether the answer never comes or settles the call, the other is
				// told in the same telling run.
				inHand()
				others := len(c.of(c.stuck))
				c.expire()
				c.await(c.stuck, others+1)
				gate := inHand()
				others = len(c.of(c.stuck))
				gate.release()
				c.await(c.stuck, others+1)
				w.rounds(c)
				restart()
				w.rounds(c)
				wantEqual(t, "told until it was answered", c.of(b.ID)[n-1:], []told{want})
			})
		}
	}
}

func TestTellingOfAMoveTakenBack(t *testing.T) {
	// R-2BOJ-PAWN
	// Each case has campaigns answer about first, and then take the move to away
	// with an answer that never arrives whole. moves returns how many tellings
	// that took.
	away := hourAfter(4)
	for name, tc := range map[string]struct {
		first time.Time
		moves func(w *world, c *fakeCampaigns, id string) int
	}{
		"to the call's own time, answered about after the move": {thursday, func(w *world, c *fakeCampaigns, id string) int {
			gate := c.holds(knows)
			w.start()
			gate.wait(t)
			c.answers(cut) // but to the one that is held
			w.google.move(id, away)
			w.pass()
			gate.release()
			return 2
		}},
		"to an earlier move's, answered about before the next": {hourAfter(3), func(w *world, c *fakeCampaigns, id string) int {
			w.start()
			w.google.move(id, hourAfter(3))
			w.rounds(c)
			n := len(c.of(id))
			c.answers(cut)
			w.google.move(id, away)
			w.pass()
			return n + 1
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c := w.withCampaigns(knows)
			b := w.call(thursday, "dana@example.com")
			n := tc.moves(w, c, b.ID)
			seen := c.await(b.ID, n)
			want := told{Call: b.ID, Code: tracking, Start: spelled(tc.first), Confirmed: spelled(monday)}
			moved := want
			moved.Start = spelled(away)
			wantEqual(t, "told of first and away", seen[n-2:n], []told{want, moved})

			// The owner moves the event back before campaigns has answered.
			w.google.move(b.ID, tc.first)
			w.rounds(c)
			c.answers(knows)
			w.rounds(c)
			seen = c.of(b.ID)
			wantEqual(t, "told last", seen[len(seen)-1], want)
			w.rounds(c)
			wantEqual(t, "tellings once it was answered", len(c.of(b.ID)), len(seen))
		})
	}
}

func TestAnAnswerAboutACallThatHasChanged(t *testing.T) {
	// R-2BOJ-PAWN
	w := newWorld(t)
	c := w.withCampaigns(knows)
	gate := c.holds(knows)
	b := w.call(thursday, "dana@example.com")
	w.start()
	gate.wait(t)
	cancels["by the owner"](w, b)
	gate.release()
	w.rounds(c)
	seen := c.of(b.ID)
	if len(seen) != 2 || seen[0].Cancelled != nil || seen[1].Cancelled == nil {
		t.Errorf("told %+v, want the call and then its cancellation", seen)
	}
}

func TestCampaignsIsNotToldWho(t *testing.T) {
	// R-2CWG-32NC
	for name, cancel := range cancels {
		t.Run("cancelled "+name, func(t *testing.T) {
			w := newWorld(t)
			c := w.withCampaigns(knows)
			w.start()
			b := w.with(thursday, "dana@example.com", tracking, "")
			w.confirm(b)
			c.await(b.ID, 1)
			w.google.move(b.ID, hourAfter(3))
			w.pass()
			c.await(b.ID, 2)
			cancel(w, b)
			c.await(b.ID, 3)
			c.mu.Lock()
			defer c.mu.Unlock()
			for _, request := range c.requests {
				for _, who := range []string{b.Name, b.Email, b.Phone, b.Note, "user-owner", "owner@example.com", account} {
					if strings.Contains(request, who) {
						t.Errorf("a request tells %q:\n%s", who, request)
					}
				}
				_, body, _ := strings.Cut(request, "\r\n\r\n")
				var members map[string]any
				w.must(json.Unmarshal([]byte(body), &members))
				wantEqual(t, "members", slices.Sorted(maps.Keys(members)), []string{"call", "cancelled", "code", "confirmed", "start"})
			}
		})
	}
}
