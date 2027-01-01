package calls_test

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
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
)

// noAnswers are replies that are no usable answer.
var noAnswers = map[string]reply{"fails": {503, ""}, "has its answer cut": {200, `{"known":tr`}, "says something else": {200, `{"done":true}`}}

// fakeCampaigns is campaigns' socket. Its server is outside the bubble the
// scheduler runs in, so that the bubble is at rest once all was answered.
type fakeCampaigns struct {
	services string
	late     chan time.Time // ends the wait for an answer

	mu       sync.Mutex
	answer   reply
	gate     *gate // what answers wait for, nil for nothing
	calls    []told
	requests []string // as they came, headers and all
}

// newCampaigns serves one that knows every code. It is called outside a bubble.
func newCampaigns(t *testing.T) *fakeCampaigns {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.MkdirTemp("", "sc")
	must(err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	c := &fakeCampaigns{services: filepath.Join(dir, "services.json"), late: make(chan time.Time), answer: knows}
	socket := filepath.Join(dir, "campaigns")
	ln, err := net.Listen("unix", socket)
	must(err)
	srv := &http.Server{Handler: c, ReadHeaderTimeout: time.Minute}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); <-done })
	raw, err := json.Marshal(event{"services": []event{{"name": "campaigns", "url": "https://campaigns.example.com", "socket": socket, "description": "fixture", "enabled": true, "mcp": false}}})
	must(err)
	must(os.WriteFile(c.services, raw, 0600))
	return c
}

// withCampaigns runs a test in a bubble, in a world with a campaigns where the
// engine runs.
func withCampaigns(t *testing.T, test func(t *testing.T, w *world, c *fakeCampaigns)) {
	t.Helper()
	c := newCampaigns(t)
	// The gate belongs to no bubble either, since the server waits for it.
	gate := newGate(t)
	c.gate = gate
	gate.release()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		w.cfg.Campaigns = campaigns.New(campaigns.Config{ServicesPath: c.services, Telemetry: w.writer, After: func(time.Duration) <-chan time.Time { return c.late }})
		w.engine = w.newEngine()
		w.start()
		test(t, w, c)
	})
}

func (c *fakeCampaigns) answers(r reply) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answer = r
}

func (c *fakeCampaigns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := httputil.DumpRequest(r, true)
	var one told
	_ = json.NewDecoder(r.Body).Decode(&one)
	c.mu.Lock()
	c.calls = append(c.calls, one)
	c.requests = append(c.requests, string(raw))
	answer, gate := c.answer, c.gate
	c.mu.Unlock()
	gate.arrived <- struct{}{}
	<-gate.open
	w.WriteHeader(answer.status)
	_, _ = io.WriteString(w, answer.body)
}

// of returns what was told of the call with that id, in order.
func (c *fakeCampaigns) of(id string) []told {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(c.calls), func(one told) bool { return one.Call != id })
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
}

func hourAfter(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }

func TestTheCodeOfABooking(t *testing.T) {
	// R-TPAK-31O8
	t.Parallel()
	bubble(t, func(t *testing.T) {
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
	})
}

// wantTold checks what campaigns was told of a call since the first n tellings,
// once everything is at rest, and returns how many there are now.
func (c *fakeCampaigns) wantTold(t *testing.T, when, id string, n int, want ...told) int {
	t.Helper()
	synctest.Wait()
	all := c.of(id)
	if got := all[n:]; !reflect.DeepEqual(spelledOut(got), spelledOut(want)) {
		t.Errorf("told %s: %v, want %v", when, spelledOut(got), spelledOut(want))
	}
	return len(all)
}

// spelledOut has each telling show when its call was cancelled.
func spelledOut(all []told) []string {
	out := []string{}
	for _, one := range all {
		cancelled := "not cancelled"
		if one.Cancelled != nil {
			cancelled = *one.Cancelled
		}
		out = append(out, strings.Join([]string{one.Call, one.Code, one.Start, one.Confirmed, cancelled}, " "))
	}
	return out
}

func spelled(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// fromLetter is a hold by somebody who came with tracking, and what campaigns is
// told of it once it is confirmed now.
func (w *world) fromLetter() (store.Booking, told) {
	w.t.Helper()
	b := w.with(thursday, "dana@example.com", tracking, "")
	return b, told{Call: b.ID, Code: tracking, Start: spelled(thursday), Confirmed: spelled(w.clock.Now())}
}

func (w *world) cancelled(want told) told {
	now := spelled(w.clock.Now())
	want.Cancelled = &now
	return want
}

func TestTellingCampaigns(t *testing.T) {
	// R-YGMP-R3C8
	t.Parallel()
	for name, cancel := range cancels {
		t.Run("cancelled "+name, func(t *testing.T) {
			t.Parallel()
			withCampaigns(t, func(t *testing.T, w *world, c *fakeCampaigns) {
				b, want := w.fromLetter()
				// again has campaigns be told of what it has not had an answer about.
				others := 0
				again := func() {
					t.Helper()
					other := w.held(w.clock.Now().Truncate(time.Hour).Add(time.Duration(200+others)*time.Hour), "eve@example.com")
					others++
					w.confirm(other)
					synctest.Wait()
					w.did(w.engine.CancelLink(t.Context(), other.Link))
					synctest.Wait()
					w.clock.advance(time.Minute)
					w.restart()
				}
				again()
				n := c.wantTold(t, "of a hold", b.ID, 0)

				want.Confirmed = spelled(w.clock.Now())
				w.confirm(b)
				n = c.wantTold(t, "once it is scheduled", b.ID, n, want)
				again()
				w.confirm(b)
				w.did(w.engine.SetLength(t.Context(), b.ID, 90))
				w.did(w.engine.Move(t.Context(), b.ID, thursday))
				again()
				n = c.wantTold(t, "until it changes", b.ID, n)

				for _, to := range []time.Time{hourAfter(3), hourAfter(5), thursday} {
					w.did(w.engine.Move(t.Context(), b.ID, to))
					want.Start = spelled(to)
					n = c.wantTold(t, "once it is moved", b.ID, n, want)
					again()
					n = c.wantTold(t, "after the move", b.ID, n)
				}

				cancel(w, b)
				n = c.wantTold(t, "once it is cancelled", b.ID, n, w.cancelled(want))
				again()
				w.clock.set(hourAfter(100))
				again()
				c.wantTold(t, "after that", b.ID, n)
			})
		})
	}

	t.Run("of none that is not to be told", func(t *testing.T) {
		t.Parallel()
		withCampaigns(t, func(t *testing.T, w *world, c *fakeCampaigns) {
			given, _ := w.fromLetter()
			w.did(w.engine.CancelLink(t.Context(), given.Link))
			bare := w.with(thursday, "kim@example.com", "", "")
			w.confirm(bare)
			w.did(w.engine.Move(t.Context(), bare.ID, hourAfter(3)))
			w.did(w.engine.CancelCall(t.Context(), bare.ID))
			synctest.Wait()
			w.restart()
			wantEqual(t, "tellings", len(c.calls), 0)
		})
	})

	t.Run("until it does not know the code", func(t *testing.T) {
		t.Parallel()
		withCampaigns(t, func(t *testing.T, w *world, c *fakeCampaigns) {
			c.answers(knowsNot)
			b, want := w.fromLetter()
			w.confirm(b)
			n := c.wantTold(t, "once it is scheduled", b.ID, 0, want)
			c.answers(knows)
			w.did(w.engine.Move(t.Context(), b.ID, hourAfter(3)))
			synctest.Wait()
			w.restart()
			w.did(w.engine.CancelCall(t.Context(), b.ID))
			synctest.Wait()
			w.restart()
			c.wantTold(t, "after that", b.ID, n)
			// Another call with the same code is one to be told of.
			other := w.with(hourAfter(1), "eve@example.com", tracking, "")
			w.confirm(other)
			c.wantTold(t, "of another call", other.ID, 0, told{Call: other.ID, Code: tracking, Start: spelled(hourAfter(1)), Confirmed: spelled(w.clock.Now())})
		})
	})
}

func TestAnAnswerAboutACallThatHasChanged(t *testing.T) {
	// R-YGMP-R3C8
	t.Parallel()
	moved := func(w *world, b store.Booking, want told) told {
		w.did(w.engine.Move(w.t.Context(), b.ID, hourAfter(3)))
		want.Start = spelled(hourAfter(3))
		return want
	}
	cancelled := func(w *world, b store.Booking, want told) told {
		w.did(w.engine.CancelCall(w.t.Context(), b.ID))
		return w.cancelled(want)
	}
	for name, change := range map[string]func(w *world, b store.Booking, want told) told{
		"moved": moved, "cancelled": cancelled,
		"moved, then cancelled": func(w *world, b store.Booking, want told) told { return cancelled(w, b, moved(w, b, want)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			held := newGate(t)
			withCampaigns(t, func(t *testing.T, w *world, c *fakeCampaigns) {
				c.holds(held)
				b, want := w.fromLetter()
				w.confirm(b)
				held.wait(t) // with the answer about the call as it was scheduled
				now := change(w, b, want)
				held.release()
				n := c.wantTold(t, "as it was and as it is", b.ID, 0, want, now)
				w.restart()
				c.wantTold(t, "after that", b.ID, n)
			})
		})
	}
	t.Run("moved back to the start campaigns last answered about", func(t *testing.T) {
		t.Parallel()
		withCampaigns(t, func(t *testing.T, w *world, c *fakeCampaigns) {
			b, want := w.fromLetter()
			w.confirm(b)
			n := c.wantTold(t, "once it is scheduled", b.ID, 0, want)
			c.answers(noAnswers["has its answer cut"])
			away := moved(w, b, want)
			n = c.wantTold(t, "once it is moved", b.ID, n, away)
			c.answers(knows)
			w.did(w.engine.Move(t.Context(), b.ID, thursday))
			c.wantTold(t, "once it is moved back", b.ID, n, want)
		})
	})
}

// holds has every answer from now on wait at a gate made outside the bubble.
func (c *fakeCampaigns) holds(g *gate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gate = g
}

func TestTellingWhatIsOwed(t *testing.T) {
	// R-ZV11-HPR1
	t.Parallel()
	// prompts are what has campaigns told again. Each is of a call with a code
	// where code is one.
	type prompt func(w *world, other store.Booking)
	prompts := map[string]prompt{
		"moved": func(w *world, other store.Booking) {
			w.did(w.engine.Move(w.t.Context(), other.ID, other.Start.Add(time.Hour)))
		},
		"cancelled by its visitor": func(w *world, other store.Booking) { w.did(w.engine.CancelLink(w.t.Context(), other.Link)) },
		"cancelled by the owner":   func(w *world, other store.Booking) { w.did(w.engine.CancelCall(w.t.Context(), other.ID)) },
	}
	changes := map[string]func(w *world, b store.Booking, want told) told{
		"scheduled": func(_ *world, _ store.Booking, want told) told { return want },
		"moved": func(w *world, b store.Booking, want told) told {
			w.did(w.engine.Move(w.t.Context(), b.ID, hourAfter(3)))
			want.Start = spelled(hourAfter(3))
			return want
		},
		"cancelled": func(w *world, b store.Booking, want told) told {
			w.did(w.engine.CancelLink(w.t.Context(), b.Link))
			return w.cancelled(want)
		},
	}
	for how, answer := range noAnswers {
		for what, change := range changes {
			if how != "fails" && what != "moved" {
				continue // one change shows that every answer that is none counts alike
			}
			t.Run("campaigns "+how+" about a call "+what, func(t *testing.T) {
				t.Parallel()
				withCampaigns(t, func(t *testing.T, w *world, c *fakeCampaigns) {
					b, want := w.fromLetter()
					if what != "scheduled" {
						w.confirm(b)
						synctest.Wait()
					}
					n := len(c.of(b.ID))
					c.answers(answer)
					if what == "scheduled" {
						w.confirm(b)
					}
					want = change(w, b, want)
					n = c.wantTold(t, "at once", b.ID, n, want)

					others := 0
					round := func(when string) {
						t.Helper()
						w.clock.advance(20 * time.Hour)
						n = c.wantTold(t, "as time passes "+when, b.ID, n)
						w.restart()
						n = c.wantTold(t, "at a start "+when, b.ID, n, want)
						for _, code := range []string{"", another} {
							for name, prompt := range prompts {
								others++
								start := w.clock.Now().Truncate(time.Hour).Add(time.Duration(100+2*others) * time.Hour)
								other := w.with(start, fmt.Sprintf("other%d@example.com", others), code, "")
								synctest.Wait()
								w.confirm(other)
								n = c.wantTold(t, "as another is scheduled "+when, b.ID, n, want)
								prompt(w, other)
								n = c.wantTold(t, "as another is "+name+" "+when, b.ID, n, want)
							}
						}
					}
					round("before the call")
					w.clock.set(hourAfter(4)) // which is past the call, moved or not
					round("after the call")
					c.answers(knows)
					w.restart()
					n = c.wantTold(t, "once more", b.ID, n, want)
					w.restart()
					c.wantTold(t, "once it was answered", b.ID, n)
				})
			})
		}
	}

	t.Run("campaigns never answers", func(t *testing.T) {
		t.Parallel()
		held := newGate(t)
		withCampaigns(t, func(t *testing.T, w *world, c *fakeCampaigns) {
			c.holds(held)
			b, want := w.fromLetter()
			w.confirm(b)
			held.wait(t)
			c.late <- time.Time{} // the wait for it is over
			n := c.wantTold(t, "at once", b.ID, 0, want)
			w.clock.advance(20 * time.Hour)
			n = c.wantTold(t, "as time passes", b.ID, n)
			w.engine.Stop(t.Context())
			w.engine = w.newEngine()
			w.engine.Start(t.Context())
			held.wait(t)
			held.release()
			n = c.wantTold(t, "at a start", b.ID, n, want)
			w.restart()
			c.wantTold(t, "once it was answered", b.ID, n)
		})
	})
	t.Run("a stop breaks the telling off", func(t *testing.T) {
		t.Parallel()
		held := newGate(t)
		withCampaigns(t, func(t *testing.T, w *world, c *fakeCampaigns) {
			c.holds(held)
			b, want := w.fromLetter()
			w.confirm(b)
			held.wait(t)
			w.engine.Stop(t.Context())
			held.release()
			w.engine = w.newEngine()
			w.start()
			c.wantTold(t, "twice", b.ID, 0, want, want)
		})
	})
}

func TestCampaignsIsNotToldWho(t *testing.T) {
	// R-2CWG-32NC
	t.Parallel()
	for name, cancel := range cancels {
		t.Run("cancelled "+name, func(t *testing.T) {
			t.Parallel()
			withCampaigns(t, func(t *testing.T, w *world, c *fakeCampaigns) {
				b := w.with(thursday, "dana@example.com", tracking, "")
				w.confirm(b)
				synctest.Wait()
				w.did(w.engine.Move(identity.NewContext(t.Context(), identity.Caller{UserID: "user-owner", Email: "owner@example.com", RequestID: "request"}), b.ID, hourAfter(3)))
				synctest.Wait()
				cancel(w, b)
				synctest.Wait()
				c.mu.Lock()
				defer c.mu.Unlock()
				wantEqual(t, "requests", len(c.requests), 3)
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
		})
	}
}
