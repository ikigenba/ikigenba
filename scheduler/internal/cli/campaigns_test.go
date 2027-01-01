package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/services"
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

// fakeCampaigns is the socket of a run's campaigns entry. It answers with what
// answer returns, and holds a request until the client gives it up when that
// is no status.
type fakeCampaigns struct {
	bell   *bell
	answer func(path, body string) (int, string)

	mu       sync.Mutex
	requests []string // their paths
}

func (c *fakeCampaigns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.requests = append(c.requests, r.URL.Path)
	c.mu.Unlock()
	c.bell.ring()
	status, text := c.answer(r.URL.Path, string(body))
	if status == 0 {
		<-r.Context().Done()
		return
	}
	if status == http.StatusFound {
		w.Header().Set("Location", "/elsewhere?"+visitor.tracking)
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text)
}

// seen counts the requests to a path.
func (c *fakeCampaigns) seen(path string) int {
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

func (c *fakeCampaigns) told() int { return c.seen("/calls") }

// knowing answers as campaigns does when it knows the visitor's code.
func knowing(string, string) (int, string) {
	text, err := json.Marshal(map[string]any{"known": true, "tracking": []map[string]string{{"code": visitor.tracking, "id": "marmalade-77", "candidate": visitor.candidate, "label": visitor.label}}})
	if err != nil {
		panic(err)
	}
	return http.StatusOK, string(text)
}

// withCampaigns gives the run's services file an entry for a campaigns.
func (r *rig) withCampaigns(t *testing.T, answer func(path, body string) (int, string)) *fakeCampaigns {
	t.Helper()
	c := &fakeCampaigns{bell: r.bell, answer: answer}
	r.env[services.Variable] = servicesFile(t, entry("connections", "https://connections.example.test", r.connections.name),
		entry("scheduler", ownBase, ""), entry("campaigns", "https://campaigns.example.test", serveSocket(t, "campaigns", c)))
	return c
}

// tour takes a visitor who came with a code through everything the scheduler
// shows anyone, an email of each kind among it, and stops the run. It returns
// the answers, the pages, the emails and what was asked of the calendar, and the
// secrets among them. scheduled runs once the call is.
func tour(t *testing.T, r *rig, code string, scheduled func()) (shown, minted []string) {
	t.Helper()
	visit := func(path, origin string, body map[string]string) string {
		t.Helper()
		answer := r.ask(t, path, origin, body)
		text, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		shown = append(shown, path+" "+string(text))
		fix, _ := answer["fix"].(string)
		return fix
	}
	open := func(method, path string, c identity.Caller) {
		t.Helper()
		status, body, header := r.do(t, method, path, nil, c)
		header.Del("Date")
		// A calendar file's long lines are folded, which could hide a value.
		shown = append(shown, fmt.Sprintln(method, path, status, header, strings.ReplaceAll(body, "\r\n ", "")))
	}
	send := func(address, fix string) string {
		t.Helper()
		body := details(callStart, typedAs(address))
		body["tracking"], body["fix"] = code, fix
		visit("/visitor/details", siteOrigin, body)
		return visit("/visitor/hold", siteOrigin, body)
	}
	r.start(t)
	r.open(t, "2027-01-07", "2027-01-07", 10, 12)
	open(http.MethodGet, "/visitor/calendar", identity.Caller{})
	wrong := send("wrong."+visitor.email, "")
	dead := r.linkTo(t, "wrong."+visitor.email)
	fix := send(visitor.email, wrong)
	link := r.linkTo(t, visitor.email)
	minted = []string{wrong, fix, link, dead}
	secret := map[string]string{"secret": link}
	visit("/visitor/booking", siteOrigin, secret)
	visit("/visitor/confirm", siteOrigin, secret)
	r.sentTo(t, 4)
	scheduled()
	send(visitor.email, "")
	r.sentTo(t, 5)
	for _, path := range []string{"/confirm?k=", "/cancel?k=", "/video-call.ics?k=", "/visitor/video-call.ics?k="} {
		open(http.MethodGet, path+link, identity.Caller{})
	}
	r.bell.wait(t, "the booking in the trail", func() bool { return len(r.sink.named(trail.BookingScheduled)) == 1 })
	id := fmt.Sprint(r.sink.named(trail.BookingScheduled)[0].Attrs["booking"])
	open(http.MethodGet, "/owner", owner)
	open(http.MethodGet, "/owner?call="+id, owner)

	moved := callStart.Add(time.Hour)
	if status, body, _ := r.do(t, http.MethodPost, "/owner/move?call="+id, url.Values{"date": {"2027-01-07"}, "hour": {"11"}}, owner); status != http.StatusSeeOther {
		t.Fatalf("the move is answered %d, %s", status, body)
	}
	r.sentTo(t, 6)
	r.clock(moved.Add(-store.RemindBefore))
	r.sentTo(t, 7)
	r.clock(moved.Add(-store.StartingBefore))
	r.sentTo(t, 8)
	open(http.MethodPost, "/owner/cancel?call="+id, owner)
	emails := r.sentTo(t, 10)
	visit("/visitor/booking", siteOrigin, secret)
	r.bell.wait(t, "the event's removal", func() bool { return r.google.held() == 0 })
	if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q", code, r.errout.String())
	}
	kinds := map[any]bool{}
	for _, e := range r.sink.named(trail.MailFinished) {
		kinds[e.Attrs["kind"]] = true
	}
	if len(emails) != 10 || len(kinds) != 9 {
		t.Fatalf("%d emails of the kinds %v; want 10 of all nine", len(emails), kinds)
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

// R-2E4C-GUE1 R-XULW-SPIW R-RM89-FVSN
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
	}{
		{"no code", "", knowing},
		{"a malformed code", "marmalade", knowing},
		{"a known code", strings.ToUpper(visitor.tracking), knowing},
		{"an unknown code", visitor.tracking, answers(http.StatusOK, `{"known":false,"tracking":[]}`)},
		{"campaigns that fails", visitor.tracking, answers(http.StatusInternalServerError, known)},
		{"campaigns that never answers", visitor.tracking, answers(0, "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			c := r.withCampaigns(t, tc.answer)
			shown, minted := tour(t, r, tc.code, func() {
				if strings.EqualFold(tc.code, visitor.tracking) {
					r.bell.wait(t, "campaigns told", func() bool { return c.told() > 0 })
				}
				if tc.name == "a known code" {
					r.list(t)
				}
			})
			if tc.name == "a known code" {
				if c.seen("/tracking") == 0 {
					t.Fatal("campaigns was not asked about the code")
				}
				assertNothingShown(t, r, minted...)
			}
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
