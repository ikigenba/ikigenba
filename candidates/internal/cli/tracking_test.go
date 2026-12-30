package cli_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/candidates/internal/sources"
	"github.com/ikigenba/ikigenba/candidates/internal/store"
)

// R-3U2J-MYGC
func TestRunRecordsATrackingVisit(t *testing.T) {
	dir := t.TempDir()
	h := newRunHarness(t, dir, runServices(t, map[string]string{}))
	d, st := runStore(t, dir, h.p.Now)
	_, ids, err := st.Attach(t.Context(), "tracking_seed", false, []store.Observation{{Scraper: "fmcsa", SourceID: "business", Digest: "business", Reading: sources.Reading{Name: "Supplied Company", NameKey: "supplied company"}}})
	if err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	if err = d.Close(); err != nil {
		t.Fatal(err)
	}
	h.start()
	told := h.p.Now().UTC().Truncate(time.Second)
	opened := told.Add(-26 * time.Hour)
	b, err := json.Marshal(events.Event{ID: "evt_1313131313131313", Time: told, Service: "campaigns", Name: "tracking_id.opened", Attrs: events.Attrs{"tracking_id": "trk_supplied", "candidate": ids[0], "at": opened.Format(time.RFC3339)}, Seq: 1, Received: h.p.Now()})
	if err != nil {
		t.Fatal(err)
	}
	var env map[string]any
	if err = json.Unmarshal(b, &env); err != nil {
		t.Fatal(err)
	}
	env["attempt"] = 1
	if b, err = json.Marshal(env); err != nil {
		t.Fatal(err)
	}
	code, answer := h.request("POST", "/events", "tracking-request", b)
	var out map[string]string
	if code != 200 || json.Unmarshal(answer, &out) != nil || out["outcome"] != events.OutcomeOK {
		t.Fatal(code, string(answer))
	}
	h.stop()
	_, st = runStore(t, dir, h.p.Now)
	visits, err := st.TrackingVisits(t.Context(), ids[0])
	if err != nil || len(visits) != 1 || visits[0].TrackingID != "trk_supplied" || !visits[0].Opened.Equal(opened) {
		t.Fatal(visits, err)
	}
	if len(h.bus.Events()) != 0 {
		t.Fatal("tracking delivery told an event")
	}
	counts := map[string]int{}
	for _, e := range h.telemetry.Events() {
		if e.RequestID == "tracking-request" {
			counts[e.Name]++
		}
	}
	if len(counts) != 2 || counts["request.started"] != 1 || counts["request.finished"] != 1 {
		t.Fatal(counts)
	}
}
