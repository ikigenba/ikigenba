package cli_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/campaigns/internal/cli"
	"github.com/ikigenba/ikigenba/campaigns/internal/tools"
)

// R-WY92-6NP0 R-X0OU-Y76E R-X1WR-BYX3 R-X34N-PQNS R-YEOQ-MSKV
func TestRunRecordsVisitsBetweenTheRequestPair(t *testing.T) {
	fake := newIntegrationFake(t, false)
	path := filepath.Join(t.TempDir(), "services")
	integrationServices(t, path, map[string]string{"candidates": fake.socket}, "")
	r := startIntegration(t, integrationOptions{path: path})
	c := r.create("trail")
	pieces, codes := map[string]string{}, map[string]string{}
	for _, candidate := range []string{"cand_0000000000000001", "cand_0000000000000002"} {
		r.call("add_member", map[string]any{"campaign": c.ID, "candidate": candidate}, nil)
	}
	var merge tools.MergeList
	r.call("merge_list", map[string]any{"campaign": c.ID, "channel": "mail"}, &merge)
	for _, row := range merge.Rows {
		pieces[row.Candidate], codes[row.Candidate] = row.Piece, integrationToken(t, row.Link)
	}
	var made tools.TrackingIDsMade
	r.call("create_tracking_ids", map[string]any{"tracking_ids": []map[string]any{{"label": "ad"}, {"candidate": "cand_0000000000000003"}}}, &made)
	ad, letter := made.TrackingIDs[0], made.TrackingIDs[1]

	at := integrationTime.UTC().Format(time.RFC3339)
	visited := func(candidate string) telemetry.Event {
		return telemetry.Event{Name: "campaign.visited", Attrs: telemetry.Attrs{"campaign": c.ID, "piece": pieces[candidate]}}
	}
	opened := func(candidate string) telemetry.Event {
		return telemetry.Event{Name: "campaign.member.opened", Attrs: telemetry.Attrs{"campaign": c.ID, "candidate": candidate, "at": at}}
	}
	trackingVisited := func(id string) telemetry.Event {
		return telemetry.Event{Name: "tracking_id.visited", Attrs: telemetry.Attrs{"tracking_id": id}}
	}
	trackingOpened := func(id, candidate string) telemetry.Event {
		return telemetry.Event{Name: "tracking_id.opened", Attrs: telemetry.Attrs{"tracking_id": id, "candidate": candidate, "at": at}}
	}
	const one, two = "cand_0000000000000001", "cand_0000000000000002"
	body := func(code string) string { return fmt.Sprintf(`{"code":%q}`, code) }
	steps := []struct {
		method, path, body string
		status             int64
		want               []telemetry.Event
	}{
		{"GET", "/t/" + codes[one] + "?r=private-query", "", 302, []telemetry.Event{visited(one), opened(one)}},
		{"GET", "/t/" + codes[one], "", 302, []telemetry.Event{visited(one)}},
		{"HEAD", "/t/" + strings.ToUpper(codes[one]), "", 302, []telemetry.Event{visited(one)}},
		{"GET", fmt.Sprintf("/t/%%%x%s", codes[one][0], codes[one][1:]), "", 302, []telemetry.Event{visited(one)}},
		{"POST", "/visitor/visit", body(codes[two]), 200, []telemetry.Event{visited(two), opened(two)}},
		{"POST", "/visitor/visit", body(strings.ToUpper(codes[two])), 200, []telemetry.Event{visited(two)}},
		{"GET", "/t/" + codes[two], "", 302, []telemetry.Event{visited(two)}},
		{"GET", "/t/" + ad.Code, "", 302, []telemetry.Event{trackingVisited(ad.ID)}},
		{"HEAD", "/t/" + ad.Code, "", 302, []telemetry.Event{trackingVisited(ad.ID)}},
		{"POST", "/visitor/visit", body(ad.Code), 200, []telemetry.Event{trackingVisited(ad.ID)}},
		{"POST", "/visitor/visit", body(letter.Code), 200, []telemetry.Event{trackingVisited(letter.ID), trackingOpened(letter.ID, "cand_0000000000000003")}},
		{"GET", "/t/" + strings.Repeat("a", 26), "", 302, nil},
		{"GET", "/t/" + codes[one] + "/x", "", 302, nil},
		{"POST", "/t/" + codes[one], "", 302, nil},
		{"DELETE", "/t/" + ad.Code, "", 302, nil},
		{"POST", "/visitor/visit", body("unknown"), 200, nil},
		{"POST", "/visitor/visit", "{", 400, nil},
		{"GET", "/visitor/visit", "", 405, nil},
		{"POST", "/visitor/other", body(ad.Code), 404, nil},
		{"POST", "/tracking", `{"codes":["` + ad.Code + `"]}`, 200, nil},
		{"POST", "/calls", "{", 400, nil},
		{"GET", "/calls", "", 405, nil},
	}
	for i, step := range steps {
		user := ""
		if i%2 == 1 {
			user = "owner"
		}
		if status, _, _ := r.send(step.method, step.path, step.body, user, fmt.Sprintf("step-%d", i), nil); int64(status) != step.status {
			t.Errorf("%s %s: %d", step.method, step.path, status)
		}
	}
	if code := r.stop(); code != cli.ExitSuccess {
		t.Fatal(code)
	}
	for i, step := range steps {
		q, user := fmt.Sprintf("step-%d", i), ""
		if i%2 == 1 {
			user = "owner"
		}
		recorded, _, _ := strings.Cut(step.path, "?")
		if strings.HasPrefix(recorded, "/t/") {
			recorded = "/t/"
		}
		var got []telemetry.Event
		for _, e := range r.capture.Events() {
			if e.RequestID == q {
				got = append(got, telemetry.Event{Name: e.Name, User: e.User, Attrs: e.Attrs})
			}
		}
		if len(got) != len(step.want)+2 {
			t.Errorf("%s %s recorded %+v", step.method, step.path, got)
			continue
		}
		last := got[len(got)-1]
		if last.Name != "request.finished" || last.User != user || last.Attrs["status"] != step.status {
			t.Errorf("%s %s finished %+v", step.method, step.path, last)
		}
		want := append([]telemetry.Event{{Name: "request.started", User: user, Attrs: telemetry.Attrs{"method": step.method, "path": recorded}}}, step.want...)
		if !reflect.DeepEqual(got[:len(got)-1], want) {
			t.Errorf("%s %s recorded %+v, want %+v", step.method, step.path, got[:len(got)-1], want)
		}
	}
}

// firstRefusedBus refuses the first opened event it is handed and takes the rest.
type firstRefusedBus struct {
	mu     sync.Mutex
	opened []events.Attrs
	first  chan struct{}
}

func (s *firstRefusedBus) Deliver(_ context.Context, e events.Event) error {
	if e.Name != "campaign.member.opened" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opened = append(s.opened, e.Attrs)
	if len(s.opened) == 1 {
		close(s.first)
		return fmt.Errorf("fixture: %w", events.ErrRejected)
	}
	return nil
}

func (s *firstRefusedBus) told() []events.Attrs {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]events.Attrs(nil), s.opened...)
}

// R-YB11-HHCS
func TestRunTellsARefusedFirstVisitAgain(t *testing.T) {
	dir := t.TempDir()
	token, _ := seedMember(t, dir)
	bus := &firstRefusedBus{first: make(chan struct{})}
	clock, timer := newIntegrationClock(), newIntegrationTimer(time.Hour)
	r := startIntegration(t, integrationOptions{dir: dir, bus: bus, now: clock.now, sweepAfter: timer.after})
	next := timer.next(t)
	r.leads(token, integrationPage)
	select {
	case <-bus.first:
	case <-time.After(5 * time.Second):
		t.Fatal("the first visit was not told")
	}
	for i := range 3 {
		clock.pass(time.Hour)
		next <- clock.now()
		next = timer.next(t)
		told := bus.told()
		if len(told) != 2 {
			t.Fatalf("sweep %d: told %v", i, told)
		}
		if !reflect.DeepEqual(told[0], told[1]) || told[1]["at"] != integrationTime.UTC().Format(time.RFC3339) {
			t.Fatalf("told again as another visit: %v", told)
		}
	}
	if code := r.stop(); code != cli.ExitSuccess {
		t.Fatal(code)
	}
}

// R-YB11-HHCS
func TestRunKeepsWhatTheSocketBusTook(t *testing.T) {
	dir := t.TempDir()
	token, _ := seedMember(t, dir)
	took := make(chan string, 10)
	bus := integrationServer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var e struct {
			Event string `json:"event"`
		}
		if err := json.NewDecoder(req.Body).Decode(&e); err != nil {
			t.Error(err)
		}
		took <- e.Event
		w.WriteHeader(http.StatusNoContent)
	}))
	trail := integrationServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	path := filepath.Join(t.TempDir(), "services")
	integrationServices(t, path, map[string]string{"events": bus, "telemetry": trail}, "")
	clock, timer := newIntegrationClock(), newIntegrationTimer(time.Hour)
	r := startIntegration(t, integrationOptions{dir: dir, path: path, nilSinks: true, now: clock.now, sweepAfter: timer.after})
	next := timer.next(t)
	r.leads(token, integrationPage)
	// A sweep ends only once the emitter has nothing left, so this one, too
	// soon to tell the visit again, leaves its delivery complete.
	for range 3 {
		next <- clock.now()
		next = timer.next(t)
		clock.pass(time.Hour)
	}
	if code := r.stop(); code != cli.ExitSuccess {
		t.Fatal(code)
	}
	close(took)
	var told []string
	for name := range took {
		told = append(told, name)
	}
	if !reflect.DeepEqual(told, []string{"campaign.member.opened"}) {
		t.Fatalf("the bus took %v", told)
	}
}
