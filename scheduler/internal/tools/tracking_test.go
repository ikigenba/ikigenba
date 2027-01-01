package tools_test

import (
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
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// Made-up tracking codes.
const (
	byLetter = "aletteraletteraletteralett"
	byAd     = "anadanadanadanadanadanadan"
	byNobody = "nobodynobodynobodynobodyno"
)

// known is what the fake campaigns says of the codes it knows.
const known = `{"tracking":[{"code":"` + byLetter + `","id":"T-1","candidate":"made-up-candidate","label":""},` +
	`{"code":"` + byAd + `","id":"T-2","candidate":"","label":"A made-up ad"}]}`

// fakeCampaigns is campaigns' socket. It answers what is asked of codes by
// answer, and not at all after silent.
type fakeCampaigns struct {
	mu     sync.Mutex
	answer reply
	// late ends every wait for an answer begun until then. It is closed once
	// all of unasked has been asked about.
	late    chan time.Time
	unasked []string
	over    bool // whether late is closed
	again   int  // the waits begun after that
}

// silent has it answer nothing from now on, and the waits for an answer end once
// it was asked about each of codes.
func (c *fakeCampaigns) silent(codes ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answer, c.late, c.unasked, c.over, c.again = reply{}, make(chan time.Time), codes, false, 0
}

// wait begins a wait for an answer.
func (c *fakeCampaigns) wait() <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.over {
		c.again++
	}
	return c.late
}

// asked notes a request that gets no answer.
func (c *fakeCampaigns) asked(codes []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unasked = slices.DeleteFunc(c.unasked, func(code string) bool { return slices.Contains(codes, code) })
	if len(c.unasked) == 0 && !c.over {
		c.over = true
		close(c.late)
	}
}

// waitedOnce proves that since silent every code was asked about, and that nothing
// waited for an answer again once the time for them all was over.
func (c *fakeCampaigns) waitedOnce(t *testing.T, tool string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.unasked) != 0 || c.again != 0 {
		t.Errorf("%s left %q unasked and waited %d times more", tool, c.unasked, c.again)
	}
}

func (c *fakeCampaigns) set(answer reply) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answer = answer
}

func (c *fakeCampaigns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct{ Codes []string }
	_ = json.NewDecoder(r.Body).Decode(&body)
	_, _ = io.Copy(io.Discard, r.Body)
	c.mu.Lock()
	out := c.answer
	c.mu.Unlock()
	switch {
	case r.URL.Path != "/tracking":
		w.WriteHeader(http.StatusServiceUnavailable)
	case out.status == 0:
		c.asked(body.Codes)
		<-r.Context().Done()
	default:
		w.WriteHeader(out.status)
		_, _ = io.WriteString(w, out.body)
	}
}

// newTracked builds a rig with a campaigns that knows its codes.
func newTracked(t *testing.T) (*rig, *fakeCampaigns) {
	t.Helper()
	c := &fakeCampaigns{answer: reply{http.StatusOK, known}, late: make(chan time.Time)}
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
			// Any other wait never ends.
			if d != campaigns.FindWithin {
				return nil
			}
			return c.wait()
		}})
	}), c
}

// trackings returns the tracking answers of list_times by the person's name.
func (r *rig) trackings(t *testing.T) map[string]*tools.Tracking {
	t.Helper()
	all := map[string]*tools.Tracking{}
	for _, x := range r.list(t).Times {
		if x.Call != nil {
			all[x.Call.Name] = x.Call.Tracking
		}
	}
	return all
}

// R-NZAS-UYLV R-4ZOR-CM5P R-4YGU-YUF0 R-ASJK-194H
func TestTrackingAnswers(t *testing.T) {
	const _ string = tools.TrackingKnown + tools.TrackingUnknown + tools.TrackingUnavailable
	same(t, []string{tools.TrackingKnown, tools.TrackingUnknown, tools.TrackingUnavailable}, []string{"known", "unknown", "unavailable"})
	r, c := newTracked(t)
	letter := r.schedule(t, at(7, 9), "letter", byLetter)
	r.hold(t, at(7, 10), "ad", byAd)
	nobody := r.schedule(t, at(7, 11), "nobody", byNobody)
	bare := r.schedule(t, at(8, 9), "bare", "")

	first, second, candidate, label := "T-1", "T-2", "made-up-candidate", "A made-up ad"
	ofLetter := &tools.Tracking{State: "known", Code: byLetter, ID: &first, Candidate: &candidate}
	same(t, r.trackings(t), map[string]*tools.Tracking{
		"letter": ofLetter,
		"ad":     {State: "known", Code: byAd, ID: &second, Label: &label},
		"nobody": {State: "unknown", Code: byNobody},
		"bare":   nil,
	})
	c.set(reply{http.StatusServiceUnavailable, ""})
	same(t, r.trackings(t), map[string]*tools.Tracking{
		"letter": {State: "unavailable", Code: byLetter},
		"ad":     {State: "unavailable", Code: byAd},
		"nobody": {State: "unavailable", Code: byNobody},
		"bare":   nil,
	})
	c.set(reply{http.StatusOK, known})
	change := func(b store.Booking, want *tools.Tracking) {
		t.Helper()
		same(t, answer[tools.CallResult](t, r, "move_call", tools.MoveArgs{Call: b.ID, Time: when.ID(b.Start.Add(5 * time.Hour))}).Call.Tracking, want)
		same(t, answer[tools.CallResult](t, r, "set_call_length", tools.LengthArgs{Call: b.ID, Minutes: 30}).Call.Tracking, want)
	}
	change(letter, ofLetter)
	change(nobody, &tools.Tracking{State: "unknown", Code: byNobody})
	change(bare, nil)
	same(t, answer[tools.CancelResult](t, r, "cancel_call", tools.CallArgs{Call: letter.ID}).Tracking, ofLetter)
	same(t, answer[tools.CancelResult](t, r, "cancel_call", tools.CallArgs{Call: nobody.ID}).Tracking, tools.Tracking{State: "unknown", Code: byNobody})
	same(t, answer[tools.CancelResult](t, r, "cancel_call", tools.CallArgs{Call: bare.ID}).Tracking, nil)
}

// R-AOVU-VXWE R-NZAS-UYLV
func TestCampaignsGivesNoAnswerInTime(t *testing.T) {
	r, c := newTracked(t)
	booking := r.schedule(t, at(7, 9), "sven", byLetter)
	r.hold(t, at(7, 10), "hana", "")
	r.hold(t, at(7, 11), "ad", byAd)
	r.schedule(t, at(7, 12), "nobody", byNobody)
	r.open(t, at(8, 9))
	want := r.list(t)
	unavailable := &tools.Tracking{State: tools.TrackingUnavailable, Code: byLetter}
	want.Times[0].Call.Tracking = unavailable
	want.Times[2].Call.Tracking = &tools.Tracking{State: tools.TrackingUnavailable, Code: byAd}
	want.Times[3].Call.Tracking = &tools.Tracking{State: tools.TrackingUnavailable, Code: byNobody}

	c.silent(byLetter, byAd, byNobody)
	same(t, r.list(t), want)
	c.waitedOnce(t, "list_times")
	person := *want.Times[0].Call
	person.Time, person.Hours = "2027-01-07T20:00:00Z", "2:00–3:00 PM"
	c.silent(byLetter)
	same(t, answer[tools.CallResult](t, r, "move_call", tools.MoveArgs{Call: booking.ID, Time: person.Time}), tools.CallResult{Zone: "America/Chicago", Call: person})
	c.waitedOnce(t, "move_call")
	c.silent(byLetter)
	person.Minutes, person.Hours = 90, "2:00–3:30 PM"
	same(t, answer[tools.CallResult](t, r, "set_call_length", tools.LengthArgs{Call: booking.ID, Minutes: 90}), tools.CallResult{Zone: "America/Chicago", Call: person})
	c.waitedOnce(t, "set_call_length")
	r.stands(t, booking.ID, at(7, 14), 90)
	c.silent(byLetter)
	same(t, answer[tools.CancelResult](t, r, "cancel_call", tools.CallArgs{Call: booking.ID}),
		tools.CancelResult{Call: booking.ID, Time: person.Time, Date: person.Date, Hours: person.Hours, Tracking: unavailable})
	c.waitedOnce(t, "cancel_call")
	same(t, r.state(t, booking), store.Cancelled)
}
