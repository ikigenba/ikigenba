package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// visitor is a made-up person every value of whom would be seen where it does
// not belong, with a tracking code and what it stands for.
var visitor = struct{ name, email, phone, digits, note, tracking, candidate, label string }{
	"Zebulon Quackenbush", "zebulon.q@visitor.example", "(612) 555-0177", "6125550177", "Bring the lighthouse ledger",
	"madeupcodemadeupcodemade22", "nightingale-tools-of-duluth", "The marmalade letter",
}

// typed is what the visitor types into the form.
func typed() map[string]string { return typedAs(visitor.email) }

// typedAs is it with another address.
func typedAs(email string) map[string]string {
	return map[string]string{"name": visitor.name, "email": email, "phone": visitor.phone, "note": visitor.note}
}

// fakeSibling is the socket of an entry for another service, campaigns or the
// events app. It answers with what answer returns, and holds a request until the
// client gives it up when that is no status, though no longer than patience.
type fakeSibling struct {
	bell   *bell
	answer func(path, body string) (int, string)

	mu       sync.Mutex
	requests []string // their paths
	outlived bool     // a request was held for all of patience, and none is any more
}

func (c *fakeSibling) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.requests = append(c.requests, r.URL.Path)
	c.mu.Unlock()
	c.bell.ring()
	status, text := c.answer(r.URL.Path, string(body))
	if status == 0 {
		if c.outlasted() {
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(patience):
			c.mu.Lock()
			defer c.mu.Unlock()
			c.outlived = true
		}
		return
	}
	if status == http.StatusFound {
		w.Header().Set("Location", "/elsewhere?"+visitor.tracking)
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text)
}

// outlasted says whether somebody waited for an answer longer than patience.
func (c *fakeSibling) outlasted() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.outlived }

// seen counts the requests to a path.
func (c *fakeSibling) seen(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, one := range c.requests {
		if one == path {
			n++
		}
	}
	return n
}

// knowing answers as campaigns does when it knows the visitor's code.
func knowing(string, string) (int, string) {
	text, err := json.Marshal(map[string]any{"tracking": []map[string]string{{"code": visitor.tracking, "id": "marmalade-77", "candidate": visitor.candidate, "label": visitor.label}}})
	if err != nil {
		panic(err)
	}
	return http.StatusOK, string(text)
}

// withCampaigns gives the run's services file an entry for a campaigns.
func (r *rig) withCampaigns(t *testing.T, answer func(path, body string) (int, string)) *fakeSibling {
	t.Helper()
	c := &fakeSibling{bell: r.bell, answer: answer}
	r.findCampaigns(t, serveSocket(t, "campaigns", c))
	return c
}

// findCampaigns has the run's services file name a campaigns at that socket.
func (r *rig) findCampaigns(t *testing.T, socket string) {
	t.Helper()
	r.env[services.Variable] = servicesFile(t, entry("connections", "https://connections.example.test", r.connections.name),
		entry("scheduler", ownBase, ""), entry("campaigns", "https://campaigns.example.test", socket))
}

// withEventsSocket has the run tell the bus by the socket of an events app.
func (r *rig) withEventsSocket(t *testing.T, answer func(path, body string) (int, string)) *fakeSibling {
	t.Helper()
	c := &fakeSibling{bell: r.bell, answer: answer}
	t.Setenv(services.Variable, servicesFile(t, entry(events.ServiceName, "", serveSocket(t, "events", c))))
	r.p.EventSink = nil
	return c
}

// tour takes a visitor who came with a code through everything the scheduler
// shows anyone, an email of each kind among it, and stops the run. It returns
// the answers, whole but for their date, each with the time gone by since the
// start, then the emails and what was asked of the calendar, and the secrets among
// them. Nothing goes on before the emails and the calendar are as they should be,
// so a wait for one of them shows in the time of the next answer. scheduled runs
// once the call is.
func tour(t *testing.T, r *rig, code string, scheduled func()) (shown, minted []string) {
	t.Helper()
	began := time.Now()
	base := r.http.Transport
	r.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/mcp" {
			return base.RoundTrip(req)
		}
		// Whatever the run still does is done first: work that stood in line behind
		// a request would keep the bubble's clock from moving.
		synctest.Wait()
		resp, err := base.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(resp.Body)
		if err := errors.Join(err, resp.Body.Close()); err != nil {
			return nil, err
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		header := resp.Header.Clone()
		header.Del("Date")
		// A calendar file's long lines are folded, which could hide a value.
		shown = append(shown, fmt.Sprintln(req.Method, req.URL.RequestURI(), resp.StatusCode, header, strings.ReplaceAll(string(body), "\r\n ", ""), "after", time.Since(began)))
		return resp, nil
	})
	visit := func(path string, body map[string]string) string {
		t.Helper()
		fix, _ := r.ask(t, path, siteOrigin, body)["fix"].(string)
		return fix
	}
	open := func(method, path string, form url.Values, c identity.Caller, want int) {
		t.Helper()
		if status, body, header := r.do(t, method, path, form, c); status != want {
			t.Fatalf("%s is answered %d, %v, %s", path, status, header, body)
		}
	}
	send := func(start time.Time, address, fix string) string {
		t.Helper()
		body := details(start, typedAs(address))
		body["tracking"], body["fix"] = code, fix
		visit("/visitor/details", body)
		return visit("/visitor/hold", body)
	}
	r.launch()
	r.open(t, "2027-01-07", "2027-01-07", 10, 13)
	open(http.MethodGet, "/visitor/calendar", nil, identity.Caller{}, http.StatusOK)
	wrong := send(callStart, "wrong."+visitor.email, "")
	dead := r.linkTo(t, "wrong."+visitor.email)
	fix := send(callStart, visitor.email, wrong)
	link := r.linkTo(t, visitor.email)
	r.bell.wait(t, "the holds in the trail", func() bool { return len(r.sink.named(trail.BookingHeld)) == 2 })
	id := fmt.Sprint(r.sink.named(trail.BookingHeld)[1].Attrs["booking"])
	look := func() {
		t.Helper()
		open(http.MethodGet, "/visitor/calendar", nil, identity.Caller{}, http.StatusOK)
		open(http.MethodGet, "/owner", nil, owner, http.StatusOK)
		open(http.MethodGet, "/owner?call="+id, nil, owner, http.StatusOK)
	}
	look() // at the hold
	secret := map[string]string{"secret": link}
	visit("/visitor/booking", secret)
	visit("/visitor/confirm", secret)
	r.sentTo(t, 4)
	scheduled()
	send(callStart, visitor.email, "")
	r.sentTo(t, 5)
	for _, path := range []string{"/confirm?k=", "/cancel?k=", "/video-call.ics?k="} {
		open(http.MethodGet, path+link, nil, identity.Caller{}, http.StatusFound)
	}
	open(http.MethodGet, "/visitor/video-call.ics?k="+link, nil, identity.Caller{}, http.StatusOK)
	look() // at the call

	// Another call is cancelled by its visitor.
	otherFix := send(callStart.Add(2*time.Hour), "other."+visitor.email, "")
	other := r.linkTo(t, "other."+visitor.email)
	minted = []string{wrong, fix, link, dead, otherFix, other}
	visit("/visitor/confirm", map[string]string{"secret": other})
	r.sentTo(t, 8)
	visit("/visitor/cancel", map[string]string{"secret": other})
	r.sentTo(t, 9)
	r.bell.wait(t, "the removal of the other event", func() bool { return r.google.held() == 1 })

	moved := callStart.Add(time.Hour)
	open(http.MethodPost, "/owner/length?call="+id, url.Values{"minutes": {"60"}}, owner, http.StatusSeeOther)
	open(http.MethodPost, "/owner/move?call="+id, url.Values{"date": {"2027-01-07"}, "hour": {"11"}}, owner, http.StatusSeeOther)
	open(http.MethodGet, "/owner?action=move&result=done&call="+id, nil, owner, http.StatusOK)
	r.sentTo(t, 10)
	r.clock(moved.Add(-store.RemindBefore))
	r.sentTo(t, 11)
	r.clock(moved.Add(-store.StartingBefore))
	r.sentTo(t, 12)
	open(http.MethodPost, "/owner/cancel?call="+id, nil, owner, http.StatusSeeOther)
	emails := r.sentTo(t, 14)
	r.bell.wait(t, "the event's removal", func() bool { return r.google.held() == 0 })
	visit("/visitor/booking", secret)
	if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q", code, r.errout.String())
	}
	kinds := map[any]bool{}
	for _, e := range r.sink.named(trail.MailFinished) {
		kinds[e.Attrs["kind"]] = true
	}
	if len(emails) != 14 || len(kinds) != 9 {
		t.Fatalf("%d emails of the kinds %v; want 14 of all nine", len(emails), kinds)
	}
	// Emails go out side by side, so they are told in an order of their own.
	var told []string
	for _, raw := range emails {
		head, _, _ := strings.Cut(string(raw), "\r\n\r\n")
		told = append(told, head+"\n"+strings.Join(partsOf(t, raw), "\n"))
	}
	slices.Sort(told)
	shown = append(shown, told...)
	for _, request := range r.google.seen(func(s seenRequest) bool {
		return s.Method != http.MethodGet && strings.HasPrefix(s.URL, google.CalendarURL)
	}) {
		shown = append(shown, request.Method+" "+request.URL+" "+string(request.Body))
	}
	return shown, minted
}

// serveInMemory has the run serve connections in memory and pause by the time
// package, so that the clock of a bubble it runs in can move.
func (r *rig) serveInMemory() {
	ln := &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
	r.p.Inherit = func(uintptr) (net.Listener, error) { return ln, nil }
	r.http.Transport = &http.Transport{DisableKeepAlives: true, DialContext: ln.dial}
	r.p.Sleep = func(ctx context.Context, d time.Duration) {
		select {
		case <-time.After(d):
		case <-ctx.Done():
		}
	}
	r.env["DRAIN_SECONDS"] = "1"
	delete(r.env, "NOTIFY_SOCKET")
}

// R-3IKJ-S5P0 R-XULW-SPIW R-3EWU-MUGX
func TestRunShowsNothingOfACode(t *testing.T) {
	answers := func(status int, body string) func(string, string) (int, string) {
		return func(string, string) (int, string) { return status, body }
	}
	_, known := knowing("", "")
	// An id or a secret of a booking, the only text that differs between runs.
	random := regexp.MustCompile(`[a-z0-9]{26}`)
	var want []string
	for _, tc := range []struct {
		name, code string
		answer     func(path, body string) (int, string)
		bus        func(ctx context.Context) error // nil takes every event
	}{
		{"no code", "", knowing, nil},
		{"a malformed code", "marmalade", knowing, nil},
		{"a known code", strings.ToUpper(visitor.tracking), knowing, nil},
		{"an unknown code", visitor.tracking, answers(http.StatusOK, `{"tracking":[]}`), nil},
		{"campaigns that fails", visitor.tracking, answers(http.StatusInternalServerError, known), nil},
		{"campaigns that never answers", visitor.tracking, answers(0, ""), nil},
		{"an events app that refuses", visitor.tracking, knowing, busRefuses},
		{"an events app that fails", visitor.tracking, knowing, busFails},
		{"an events app that never answers", visitor.tracking, knowing, busSilent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The socket of campaigns is a real one, so it is served outside the bubble, where
			// waiting for a request does not hold up the bubble's clock.
			asked := make(chan struct{}, 1)
			c := &fakeSibling{bell: new(bell), answer: func(path, body string) (int, string) {
				select {
				case asked <- struct{}{}:
				default:
				}
				return tc.answer(path, body)
			}}
			socket := serveSocket(t, "campaigns", c)
			asks := strings.EqualFold(tc.code, visitor.tracking)
			var r *rig
			var shown, minted []string
			// The bubble's clock moves only when everything waits for it, so it tells
			// to the instant how long a timer held anything up. The clock of the run
			// stands still, so a wait on that never ends.
			synctest.Test(t, func(t *testing.T) {
				r = newRig(t)
				r.serveInMemory()
				r.findCampaigns(t, socket)
				r.bus.set(tc.bus)
				shown, minted = tour(t, r, tc.code, func() {
					r.bell.wait(t, "the bus told", func() bool { return len(r.bus.attempts()) > 0 })
					if !asks {
						return
					}
					listed := make(chan error, 1)
					go func() {
						_, err := r.mcp.CallTool(context.Background(), owner, "list_times", json.RawMessage(`{}`))
						listed <- err
					}()
					if status, _ := tc.answer("", ""); status == 0 {
						select {
						case <-asked:
							r.expire(t, campaigns.FindWithin)
						case err := <-listed:
							t.Fatalf("list_times did not wait for campaigns, %v", err)
						}
					}
					if err := <-listed; err != nil {
						t.Fatal(err)
					}
				})
			})
			if c.outlasted() {
				t.Error("something waits for campaigns")
			}
			if asks && c.seen("/tracking") == 0 {
				t.Error("list_times did not ask campaigns")
			}
			if took := len(r.bus.events()); tc.bus == nil && took != 5 || tc.bus != nil && took != 0 {
				t.Fatalf("the events app took %d events", took)
			}
			assertNothingShown(t, r, minted...)
			for i, text := range shown {
				for _, private := range []string{visitor.tracking, visitor.candidate, "marmalade"} {
					if strings.Contains(strings.ToLower(text), private) {
						t.Errorf("%q is shown in %s", private, text)
					}
				}
				shown[i] = random.ReplaceAllString(text, "random")
			}
			if want == nil {
				want = shown
			}
			if len(shown) != len(want) {
				t.Fatalf("%d things are shown; want %d", len(shown), len(want))
			}
			for i, text := range shown {
				if text != want[i] {
					t.Errorf("shown\n%q\nwant\n%q", text, want[i])
				}
			}
		})
	}
}
