package tools_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
)

// Made-up tracking codes.
const (
	byLetter  = "aletteraletteraletteralett"
	byAd      = "anadanadanadanadanadanadan"
	byNeither = "plainplainplainplainplainp"
	byNobody  = "nobodynobodynobodynobodyno"
)

// known is what the fake campaigns says of the codes it knows.
const known = `{"tracking":[{"code":"` + byLetter + `","id":"T-1","candidate":"made-up-candidate","label":""},` +
	`{"code":"` + byAd + `","id":"T-2","candidate":"","label":"A made-up ad"},{"code":"` + byNeither + `","id":"T-3"}]}`

// fakeCampaigns is campaigns' socket. It takes no call it is told of, and
// answers what is asked of codes by answer, nil for not at all.
type fakeCampaigns struct {
	answer func(w http.ResponseWriter)
	// before, when set, is run at each such request.
	before func()
	// asking receives the codes of each request about some.
	asking chan []string
	// late ends a wait for an answer about codes, once the request that is to
	// have none is there.
	late chan time.Time

	mu    sync.Mutex
	waits []time.Duration // for such answers
}

func (c *fakeCampaigns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.URL.Path != "/tracking" {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	var asked struct{ Codes []string }
	_ = json.Unmarshal(body, &asked)
	slices.Sort(asked.Codes)
	c.asking <- asked.Codes
	if c.before != nil {
		c.before()
	}
	if c.answer == nil {
		c.late <- time.Time{}
		<-r.Context().Done()
		return
	}
	c.answer(w)
}

// asked returns the codes of each request so far, and forgets them.
func (c *fakeCampaigns) asked() [][]string {
	all := [][]string{}
	for len(c.asking) > 0 {
		all = append(all, <-c.asking)
	}
	return all
}

func answers(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func newTracked(t *testing.T, answer func(http.ResponseWriter)) (*rig, *fakeCampaigns) {
	t.Helper()
	c := &fakeCampaigns{answer: answer, asking: make(chan []string, 100), late: make(chan time.Time, 1)}
	dir, err := os.MkdirTemp("", "sc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket, services := filepath.Join(dir, "campaigns"), filepath.Join(dir, "services.json")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: c, ReadHeaderTimeout: time.Minute}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); <-done })
	entry := map[string]any{"name": "campaigns", "url": "https://campaigns.example.com", "socket": socket, "description": "fixture", "enabled": true, "mcp": false}
	if err := os.WriteFile(services, []byte(encode(t, map[string]any{"services": []any{entry}})), 0600); err != nil {
		t.Fatal(err)
	}
	return newRig(t, morning, func(r *rig, cfg *calls.Config) {
		cfg.Campaigns = campaigns.New(campaigns.Config{ServicesPath: services, Telemetry: r.writer, After: func(d time.Duration) <-chan time.Time {
			if d != campaigns.FindWithin {
				return nil
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			c.waits = append(c.waits, d)
			return c.late
		}})
	}), c
}

// from holds an hour for somebody who came with that code.
func (r *rig) from(t *testing.T, start time.Time, name, code string) store.Booking {
	t.Helper()
	r.open(t, start)
	b, err := r.store.Hold(context.Background(), store.Request{Start: start, Name: name, Email: name + "@visitor.example.com", Zone: "America/Denver", Tracking: code})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (r *rig) callFrom(t *testing.T, start time.Time, name, code string) store.Booking {
	t.Helper()
	b, err := r.store.Schedule(context.Background(), r.from(t, start, name, code).ID, "")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// peopled is one booking of each kind of code, by name.
func (r *rig) peopled(t *testing.T) map[string]store.Booking {
	t.Helper()
	r.open(t, at(12, 9)) // which nobody has
	return map[string]store.Booking{
		"letter": r.callFrom(t, at(7, 9), "letter", byLetter), "ad": r.from(t, at(7, 10), "ad", byAd), "neither": r.callFrom(t, at(7, 11), "neither", byNeither),
		"nobody": r.callFrom(t, at(8, 9), "nobody", byNobody), "again": r.callFrom(t, at(8, 10), "again", byLetter), "bare": r.callFrom(t, at(8, 11), "bare", ""),
	}
}

// tracked returns the tracking answers of list_times by name, as they are
// spelled, empty for none.
func (r *rig) tracked(t *testing.T) map[string]string {
	t.Helper()
	var list struct {
		Times []struct {
			Call *struct {
				Name     string
				Tracking json.RawMessage
			}
		}
	}
	if err := json.Unmarshal([]byte(r.answered(t, "list_times", tools.NoArgs{})), &list); err != nil {
		t.Fatal(err)
	}
	same(t, len(list.Times), 7)
	all := map[string]string{}
	for _, x := range list.Times {
		if x.Call != nil {
			all[x.Call.Name] = string(x.Call.Tracking)
		}
	}
	return all
}

const (
	ofLetter  = `{"state":"known","code":"` + byLetter + `","tracking_id":"T-1","candidate":"made-up-candidate"}`
	ofAd      = `{"state":"known","code":"` + byAd + `","tracking_id":"T-2","label":"A made-up ad"}`
	ofNeither = `{"state":"known","code":"` + byNeither + `","tracking_id":"T-3"}`
	ofNobody  = `{"state":"unknown","code":"` + byNobody + `"}`
)

func unavailable(code string) string { return `{"state":"unavailable","code":"` + code + `"}` }

// R-HT8P-2VN1 R-HS0S-P3WC R-6EQL-I6KQ
func TestListTimesTellsWhereACallCameFrom(t *testing.T) {
	const knownWord, unknownWord, unavailableWord string = tools.TrackingKnown, tools.TrackingUnknown, tools.TrackingUnavailable
	same(t, []string{knownWord, unknownWord, unavailableWord}, []string{"known", "unknown", "unavailable"})
	r, c := newTracked(t, answers(http.StatusOK, known))
	r.peopled(t)
	same(t, r.tracked(t), map[string]string{"letter": ofLetter, "ad": ofAd, "neither": ofNeither, "nobody": ofNobody, "again": ofLetter, "bare": ""})
	same(t, c.asked(), [][]string{{byLetter, byAd, byNobody, byNeither}})
}

// R-6EQL-I6KQ R-HT8P-2VN1
func TestListTimesWithoutCampaigns(t *testing.T) {
	want := map[string]string{
		"letter": unavailable(byLetter), "ad": unavailable(byAd), "neither": unavailable(byNeither),
		"nobody": unavailable(byNobody), "again": unavailable(byLetter), "bare": "",
	}
	for name, answer := range map[string]func(http.ResponseWriter){"failing": answers(http.StatusServiceUnavailable, ""), "no answer": answers(http.StatusOK, "<html>"), "hanging": nil} {
		t.Run(name, func(t *testing.T) {
			r, c := newTracked(t, answer)
			people := r.peopled(t)
			same(t, r.tracked(t), want)
			same(t, c.waits, []time.Duration{campaigns.FindWithin})
			// All the rest is as ever.
			var got []tools.Person
			for _, x := range r.list(t).Times {
				if x.Call != nil {
					person := *x.Call
					person.Tracking = nil
					got = append(got, person)
				}
			}
			var all []tools.Person
			for _, name := range []string{"letter", "ad", "neither", "nobody", "again", "bare"} {
				b := people[name]
				person := tools.Person{ID: b.ID, Name: b.Name, Email: b.Email, Zone: b.Zone}
				if b.State == store.Held {
					ends := b.HoldEnds.UTC().Format(time.RFC3339)
					person.HoldEnds = &ends
				}
				all = append(all, person)
			}
			same(t, got, all)
		})
	}
	r := newRig(t, morning)
	r.peopled(t)
	same(t, r.tracked(t), want)
}

// R-6EQL-I6KQ
func TestListTimesAsksAboutNoCode(t *testing.T) {
	r, c := newTracked(t, answers(http.StatusOK, known))
	r.callFrom(t, at(7, 9), "bare", "")
	r.hold(t, at(7, 10), "hana")
	r.open(t, at(8, 9))
	for _, x := range r.list(t).Times {
		if x.Call != nil && x.Call.Tracking != nil {
			t.Fatalf("tracking %+v", x.Call.Tracking)
		}
	}
	same(t, c.asked(), [][]string{})
	same(t, len(c.waits), 0)
}

// R-HWWE-86V4 R-HS0S-P3WC R-HT8P-2VN1
func TestCancelCallTellsWhereItCameFrom(t *testing.T) {
	cancelled := func(r *rig, id string) bool {
		b, err := r.store.ByID(context.Background(), id)
		return err == nil && b.State == store.Cancelled
	}
	for _, x := range []struct {
		name, code, want string
		answer           func(http.ResponseWriter)
	}{
		{"by a letter", byLetter, `,"tracking":` + ofLetter, answers(http.StatusOK, known)},
		{"unknown", byNobody, `,"tracking":` + ofNobody, answers(http.StatusOK, known)},
		{"failing", byAd, `,"tracking":` + unavailable(byAd), answers(http.StatusInternalServerError, "")},
		{"hanging", byAd, `,"tracking":` + unavailable(byAd), nil},
		{"no code", "", "", answers(http.StatusOK, known)},
	} {
		t.Run(x.name, func(t *testing.T) {
			r, c := newTracked(t, x.answer)
			b := r.callFrom(t, at(11, 9), "sven", x.code)
			c.before = func() {
				if !cancelled(r, b.ID) {
					t.Error("campaigns was asked before the call was cancelled")
				}
			}
			same(t, r.answered(t, "cancel_call", tools.CallArgs{Call: b.ID}),
				`{"call":"`+b.ID+`","time":"2027-01-11T15:00:00Z","date":"Monday, January 11","hours":"9:00–10:00 AM"`+x.want+`}`)
			same(t, cancelled(r, b.ID), true)
			want := [][]string{}
			if x.code != "" {
				want = append(want, []string{x.code})
			}
			same(t, c.asked(), want)
		})
	}
	// One that cancels nothing asks nothing.
	r, c := newTracked(t, answers(http.StatusOK, known))
	held := r.from(t, at(11, 9), "hana", byLetter)
	r.refused(t, owner, "cancel_call", tools.CallArgs{Call: held.ID}, tools.RefusalInvalid, tools.RefuseNotCancellable)
	same(t, c.asked(), [][]string{})
}
