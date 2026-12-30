package cli_test

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/services"

	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
	visitorcalls "github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// asked is one request the fake campaigns received.
type asked struct {
	path, body string
	header     http.Header
}

// fakeCampaigns is the socket of a run's campaigns entry. It answers with what
// answer returns, and holds a request until the client gives it up when that
// is no status.
type fakeCampaigns struct {
	bell   *bell
	answer func(path, body string) (int, string)

	mu       sync.Mutex
	requests []asked
}

func (c *fakeCampaigns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.requests = append(c.requests, asked{r.URL.Path, string(body), r.Header.Clone()})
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

func (c *fakeCampaigns) seen(path string) []asked {
	c.mu.Lock()
	defer c.mu.Unlock()
	var found []asked
	for _, one := range c.requests {
		if one.path == path {
			found = append(found, one)
		}
	}
	return found
}

func (c *fakeCampaigns) told() []asked { return c.seen("/calls") }

// knowing answers as campaigns does when it knows the visitor's code.
func knowing(string, string) (int, string) {
	text, err := json.Marshal(map[string]any{"known": true, "tracking": []map[string]string{{"code": visitor.tracking, "id": "T-1", "candidate": visitor.candidate, "label": visitor.label}}})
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

var secretPattern = regexp.MustCompile(`[a-z2-7]{26}`)

// R-IGES-CIQ8 R-BTWP-3Q31
func TestRunTellsCampaigns(t *testing.T) {
	// visit has a visitor who came with the code ask for a call, confirm it and
	// cancel it, and returns the answers and the emails without their secrets.
	visit := func(t *testing.T, r *rig, scheduled, cancelled func(id string)) []string {
		var shown []string
		r.start(t)
		r.passed(t, 1)
		r.open(t, "2027-01-07", "2027-01-07", 10, 11)
		ask := func(path string, body map[string]string, state string) {
			t.Helper()
			answer := r.ask(t, path, siteOrigin, body)
			if answer["state"] != state {
				t.Fatalf("%s answers %v, want %s", path, answer, state)
			}
			text, err := json.Marshal(answer)
			if err != nil {
				t.Fatal(err)
			}
			shown = append(shown, string(text))
		}
		body := details(callStart, typed())
		body["tracking"] = strings.ToUpper(visitor.tracking)
		ask("/visitor/hold", body, visitorcalls.StateCheckEmail)
		held := r.sink.named("booking.held")
		secret := map[string]string{"secret": linkIn(t, r.sentTo(t, 1)[0])}
		ask("/visitor/confirm", secret, visitorcalls.StateScheduled)
		r.sentTo(t, 3)
		r.bell.wait(t, "the hold in the trail", func() bool { held = r.sink.named("booking.held"); return len(held) == 1 })
		id, _ := held[0].Attrs["booking"].(string)
		scheduled(id)
		ask("/visitor/cancel", secret, visitorcalls.StateCancelled)
		emails := r.sentTo(t, 4)
		cancelled(id)
		if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
			t.Fatalf("Run = %d, %q", code, r.errout.String())
		}
		for _, email := range emails {
			shown = append(shown, partsOf(t, email)...)
		}
		for i := range shown {
			shown[i] = secretPattern.ReplaceAllString(shown[i], "secret")
		}
		return shown
	}
	nothing := func(string) {}

	r := newRig(t)
	want := visit(t, r, nothing, nothing)
	if len(r.sink.named("sibling.called")) != 0 {
		t.Error("a run without campaigns called it")
	}

	t.Run("no services file", func(t *testing.T) {
		r := newRig(t)
		delete(r.env, services.Variable)
		if got := visit(t, r, nothing, nothing); !slices.Equal(got, want) {
			t.Errorf("shown\n%q\nwant\n%q", got, want)
		}
	})
	t.Run("campaigns", func(t *testing.T) {
		r := newRig(t)
		c := r.withCampaigns(t, knowing)
		var id string
		got := visit(t, r, func(booking string) {
			id = booking
			r.bell.wait(t, "the call told", func() bool { return len(c.told()) == 1 })
			if n := len(c.seen("/tracking")); n != 0 {
				t.Fatalf("%d requests about codes before list_times", n)
			}
			if from := r.times(t)[when.ID(callStart)].Call.Tracking; from == nil || from.State != tools.TrackingKnown {
				t.Fatalf("list_times tells of the call %+v", from)
			}
			if n := len(c.seen("/tracking")); n != 1 {
				t.Fatalf("%d requests about codes for one list_times", n)
			}
		}, func(string) {
			r.bell.wait(t, "the cancellation told", func() bool { return len(c.told()) == 2 })
		})
		if !slices.Equal(got, want) {
			t.Errorf("shown\n%q\nwant\n%q", got, want)
		}
		told := c.told()
		if len(told) != 2 {
			t.Fatalf("%d requests about the call", len(told))
		}
		for _, one := range told {
			var body map[string]any
			if err := json.Unmarshal([]byte(one.body), &body); err != nil || body["call"] != id || body["code"] != visitor.tracking {
				t.Errorf("told %s, %v; want of %s", one.body, err, id)
			}
			text := one.body
			for name, values := range one.header {
				text += "\n" + name + ": " + strings.Join(values, ", ")
			}
			for _, name := range []string{"X-User-Id", "X-User-Email"} {
				if len(one.header.Values(name)) != 0 {
					t.Errorf("a header %s", name)
				}
			}
			for _, private := range typed() {
				if strings.Contains(strings.ToLower(text), strings.ToLower(private)) {
					t.Errorf("campaigns is told %q", private)
				}
			}
		}
		for _, wait := range []time.Duration{campaigns.TellWithin, campaigns.FindWithin} {
			if !slices.Contains(r.asked, wait) {
				t.Errorf("After was asked for %v and not %v", r.asked, wait)
			}
		}
	})
	t.Run("campaigns that never answers", func(t *testing.T) {
		r := newRig(t)
		c := r.withCampaigns(t, func(string, string) (int, string) { return 0, "" })
		got := visit(t, r, func(string) {
			r.bell.wait(t, "the call told", func() bool { return len(c.told()) == 1 })
			if status, _, _ := r.do(t, http.MethodGet, "/owner", nil, owner); status != http.StatusOK {
				t.Fatalf("the owner's screen answers %d", status)
			}
			if status, _, _ := r.do(t, http.MethodGet, "/visitor/calendar", nil, identity.Caller{}); status != http.StatusOK {
				t.Fatalf("the calendar answers %d", status)
			}
			r.pass(t)
		}, nothing)
		if !slices.Equal(got, want) {
			t.Errorf("shown\n%q\nwant\n%q", got, want)
		}
	})
}
