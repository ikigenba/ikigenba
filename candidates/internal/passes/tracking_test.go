package passes_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/prompts"
	"github.com/ikigenba/ikigenba/appkit/scrapes"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/candidates/internal/passes"
	"github.com/ikigenba/ikigenba/candidates/internal/places"
	"github.com/ikigenba/ikigenba/candidates/internal/routes"
	"github.com/ikigenba/ikigenba/candidates/internal/sources"
	"github.com/ikigenba/ikigenba/candidates/internal/store"
	"github.com/ikigenba/ikigenba/candidates/internal/trail"
	"github.com/ikigenba/ikigenba/candidates/internal/website"
)

// R-2VXC-XDOW
func TestEngineDeclarations(t *testing.T) {
	_ = struct {
		Store     *store.Store
		Sources   *sources.Registry
		Scrapes   *scrapes.Client
		Prompts   *prompts.Client
		Telemetry *telemetry.Writer
		Events    *events.Emitter
		Website   *website.Checker
		Routes    *routes.Client
		Places    *places.Client
		After     func(d time.Duration) <-chan time.Time
		Stderr    io.Writer
	}(passes.Config{})
	var e interface {
		Ingest(ctx context.Context, c identity.Caller, scraper string) (store.Pass, error)
		Judge(ctx context.Context, c identity.Caller) (store.Pass, error)
		Enrich(ctx context.Context, c identity.Caller, kind string) (store.Pass, error)
		EnrichTarget(ctx context.Context, c identity.Caller, kind string, t passes.Target, force bool) (store.Pass, error)
		EditParkRules(ctx context.Context, c identity.Caller, e store.ParkRulesEdit) (store.Pass, error)
		Walk(ctx context.Context, c identity.Caller, parks []string, again bool) (store.Pass, error)
		Deliver(ctx context.Context, d events.Delivery) events.Outcome
		DeliverCampaign(ctx context.Context, d events.Delivery) events.Outcome
		DeliverTracking(ctx context.Context, d events.Delivery) events.Outcome
		Handlers() events.Handlers
		Recover(ctx context.Context) error
		StartFill(ctx context.Context) <-chan struct{}
		StartRefetch(ctx context.Context) <-chan struct{}
		StartParks(ctx context.Context, requestID string) (store.Pass, bool)
		Drain(ctx context.Context)
	} = passes.New(passes.Config{})
	for _, h := range []events.Handler{e.Deliver, e.DeliverCampaign, e.DeliverTracking} {
		if h == nil {
			t.Fatal("nil handler")
		}
	}
}

func trackingDelivery(candidate, trackingID string, at any, stamp time.Time) events.Delivery {
	d := events.Delivery{Event: events.Event{ID: "evt_0202020202020202", Name: trail.AcceptedTracking, Time: stamp, Attrs: events.Attrs{"tracking_id": trackingID, "candidate": candidate, "at": at}}, Attempt: 1}
	if at == nil {
		delete(d.Event.Attrs, "at")
	}
	return d
}
func trackingVisits(t *testing.T, f *fixture, id string) []store.TrackingVisit {
	t.Helper()
	vs, err := f.st.TrackingVisits(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return vs
}
func wantVisits(t *testing.T, f *fixture, id string, want ...store.TrackingVisit) {
	t.Helper()
	if got := trackingVisits(t, f, id); !reflect.DeepEqual(got, append([]store.TrackingVisit{}, want...)) {
		t.Fatalf("got %v want %v", got, want)
	}
}
func deliverTracking(t *testing.T, h events.Handler, d events.Delivery, want events.Outcome) {
	t.Helper()
	if out := h(t.Context(), d); out != want {
		t.Fatalf("%v: %v want %v", d, out, want)
	}
}

// R-3J3G-70S3 R-3NZ1-Q3QV
func TestTrackingOpenedTime(t *testing.T) {
	busTime := time.Date(2027, 1, 5, 3, 4, 5, 987, time.FixedZone("bus-offset", 7200))
	visit := time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name string
		at   any
		time time.Time
		want time.Time
	}{
		{"offset", "2027-01-04T07:00:00-05:00", busTime, visit},
		{"fraction", "2027-01-04T12:00:00.9Z", busTime, visit},
		{"without event time", "2027-01-04T12:00:00Z", time.Time{}, visit},
		{"empty", "", busTime, busTime},
		{"invalid", "yesterday", busTime, busTime},
		{"number", 17, busTime, busTime},
		{"absent", nil, busTime, busTime},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, nil, false)
			id, other := campaignCandidate(t, f, "business"), campaignCandidate(t, f, "untouched")
			d := trackingDelivery(id, "trk_fixture", tt.at, tt.time)
			d.Event.ID = ""
			d.Event.Attrs["campaign"] = 7
			deliverTracking(t, f.eng.DeliverTracking, d, events.OK())
			wantVisits(t, f, id, store.TrackingVisit{Candidate: id, TrackingID: "trk_fixture", Opened: tt.want.UTC().Truncate(time.Second)})
			wantVisits(t, f, other)
		})
	}
}

// R-3NZ1-Q3QV R-3HVJ-T91E
func TestTrackingDeliveriesRecordTheEarliestVisit(t *testing.T) {
	stamp := time.Date(2027, 1, 4, 15, 2, 41, 0, time.UTC)
	at := func(hours int) string {
		return stamp.Add(time.Duration(hours) * time.Hour).Format(time.RFC3339)
	}
	for _, throughHandler := range []bool{false, true} {
		f := newFixture(t, nil, false)
		deliver := events.Handler(f.eng.DeliverTracking)
		if throughHandler {
			deliver = f.eng.Handlers()[trail.AcceptedTracking]
		}
		id, survivor := campaignCandidate(t, f, "first"), campaignCandidate(t, f, "second")
		visit := func(id, tracking string, hours int) store.TrackingVisit {
			return store.TrackingVisit{Candidate: id, TrackingID: tracking, Opened: stamp.Add(time.Duration(hours) * time.Hour)}
		}
		for _, step := range []struct{ hours, want int }{{0, 0}, {0, 0}, {5, 0}, {-1, -1}, {0, -1}} {
			deliverTracking(t, deliver, trackingDelivery(id, "trk_one", at(step.hours), stamp.Add(99*time.Hour)), events.OK())
			wantVisits(t, f, id, visit(id, "trk_one", step.want))
		}
		deliverTracking(t, deliver, trackingDelivery(id, "trk_two", at(2), stamp), events.OK())
		third := trackingDelivery(id, "trk_three", at(3), stamp)
		third.Event.ID = "evt_0303030303030303"
		deliverTracking(t, deliver, third, events.OK())
		wantVisits(t, f, id, visit(id, "trk_three", 3), visit(id, "trk_two", 2), visit(id, "trk_one", -1))
		wantVisits(t, f, survivor)
		if _, _, err := f.st.Decide(t.Context(), store.Ruling{Kind: store.KindMerge, Candidate: survivor, Other: id, Why: "same business", UserID: "owner"}); err != nil {
			t.Fatal(err)
		}
		deliverTracking(t, deliver, trackingDelivery(id, "trk_four", at(4), stamp), events.OK())
		wantVisits(t, f, survivor, visit(survivor, "trk_four", 4), visit(survivor, "trk_three", 3), visit(survivor, "trk_two", 2), visit(survivor, "trk_one", -1))
		wantVisits(t, f, id)
	}
}

// R-3LJ8-YK9H R-3MR5-CC06 R-3P6Y-3VHK R-3KBC-KSIS R-3J3G-70S3
func TestTrackingSkipsFailuresAndDrain(t *testing.T) {
	f := newFixture(t, nil, false)
	id, other := campaignCandidate(t, f, "business"), campaignCandidate(t, f, "other")
	stamp := time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)
	at := stamp.Format(time.RFC3339)
	valid := trackingDelivery(id, "trk_valid", at, stamp)
	deliverTracking(t, f.eng.DeliverTracking, trackingDelivery(other, "trk_held", at, stamp), events.OK())
	held := trackingVisits(t, f, other)
	unchanged := func() {
		t.Helper()
		wantVisits(t, f, id)
		wantVisits(t, f, other, held...)
	}
	skipped := []events.Delivery{
		trackingDelivery(id, "trk_valid", "0001-01-01T00:00:00Z", stamp),
		trackingDelivery(id, "trk_valid", nil, time.Time{}),
		trackingDelivery(id, "trk_valid", "yesterday", time.Time{}),
		trackingDelivery("missing", "trk_valid", at, stamp),
		trackingDelivery("missing", "trk_held", stamp.Add(-time.Hour).Format(time.RFC3339), stamp),
		{Event: events.Event{Name: trail.AcceptedTracking, Time: stamp}},
	}
	for _, key := range []string{"tracking_id", "candidate"} {
		for _, v := range []any{"", 42, nil} {
			d := trackingDelivery(id, "trk_valid", at, stamp)
			d.Event.Attrs[key] = v
			skipped = append(skipped, d)
		}
		d := trackingDelivery(id, "trk_valid", at, stamp)
		delete(d.Event.Attrs, key)
		skipped = append(skipped, d)
	}
	for _, name := range []string{trail.AcceptedOpened, trail.Accepted, "tracking_id.closed", ""} {
		d := trackingDelivery(id, "trk_valid", at, stamp)
		d.Event.Name = name
		d.Event.Attrs["campaign"] = "campaign_fixture"
		skipped = append(skipped, d)
	}
	for _, d := range skipped {
		deliverTracking(t, f.eng.DeliverTracking, d, events.Skip())
		unchanged()
	}
	f.d.SetFailing(true)
	deliverTracking(t, f.eng.DeliverTracking, valid, events.Fail(store.Unreachable))
	deliverTracking(t, f.eng.DeliverTracking, trackingDelivery("missing", "trk_valid", at, stamp), events.Fail(store.Unreachable))
	f.d.SetFailing(false)
	unchanged()
	f.eng.Drain(t.Context())
	for _, d := range append(skipped, valid) {
		deliverTracking(t, f.eng.DeliverTracking, d, events.Fail(passes.Stopping))
	}
	unchanged()
}

// R-3QEU-HN89
func TestTrackingDeliveryTouchesNothingElse(t *testing.T) {
	stamp := time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)
	at := stamp.Format(time.RFC3339)
	for _, full := range []bool{false, true} {
		f := newFixture(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }, full)
		var fake *promptFake
		ctx := context.Background()
		if full {
			f.eng.Drain(t.Context())
			client, pf := fakePrompts(t, f, func(string, map[string]json.RawMessage) (any, bool, int) { return nil, false, 500 })
			fake = pf
			f.eng = passes.New(passes.Config{Store: f.st, Telemetry: f.w, Events: f.em, Scrapes: f.sc, Prompts: client})
			ctx = events.NewContext(identity.NewContext(ctx, identity.Caller{UserID: "owner", RequestID: "request"}), events.Cause{ID: "evt_0101010101010101", Depth: 1})
		}
		id := campaignCandidate(t, f, "business")
		list, err := f.st.CreateProspectList(t.Context(), store.ProspectList{Name: "held", Size: 10, CreatedUserID: "owner"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.st.Reject(t.Context(), store.Reject{Kind: store.KindReject, ProspectList: list.ID, Candidate: id, Why: "held", UserID: "owner"}); err != nil {
			t.Fatal(err)
		}
		if err = f.st.AddCampaignUse(t.Context(), id, "campaign_fixture", list.ID, stamp); err != nil {
			t.Fatal(err)
		}
		uses := campaignUses(t, f, id)
		rejects, err := f.st.Rejects(t.Context(), id)
		if err != nil || len(rejects) != 1 || len(uses) != 1 {
			t.Fatal(rejects, uses, err)
		}
		deliver := func(d events.Delivery, want events.Outcome) {
			t.Helper()
			if out := f.eng.DeliverTracking(ctx, d); out != want {
				t.Fatal(out, want)
			}
		}
		deliver(trackingDelivery(id, "trk_fixture", at, stamp), events.OK())
		deliver(trackingDelivery(id, "trk_fixture", at, stamp), events.OK())
		deliver(trackingDelivery("missing", "trk_fixture", at, stamp), events.Skip())
		deliver(trackingDelivery(id, "", at, stamp), events.Skip())
		f.d.SetFailing(true)
		deliver(trackingDelivery(id, "trk_new", at, stamp), events.Fail(store.Unreachable))
		f.d.SetFailing(false)
		f.eng.Drain(t.Context())
		deliver(trackingDelivery(id, "trk_new", at, stamp), events.Fail(passes.Stopping))
		wantVisits(t, f, id, store.TrackingVisit{Candidate: id, TrackingID: "trk_fixture", Opened: stamp})
		after, err := f.st.Rejects(t.Context(), id)
		if err != nil || !reflect.DeepEqual(after, rejects) || !reflect.DeepEqual(campaignUses(t, f, id), uses) {
			t.Fatal(after, err)
		}
		f.flush()
		if len(f.list()) != 0 || len(f.requests()) != 0 || len(f.tc.Events()) != 0 || len(f.ec.Events()) != 0 {
			t.Fatal("tracking delivery did other work")
		}
		if fake != nil && len(fake.snapshot()) != 0 {
			t.Fatal("tracking delivery called prompts")
		}
	}
}

// R-MLYC-MPAT
func TestConcurrentTrackingDeliveries(t *testing.T) {
	entered := make(chan struct{}, 8)
	f := newFixture(t, func(_ http.ResponseWriter, r *http.Request) { entered <- struct{}{}; <-r.Context().Done() }, true)
	id := campaignCandidate(t, f, "business")
	stamp := time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)
	if _, err := f.eng.Ingest(t.Context(), identity.Caller{UserID: "owner"}, ""); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, entered)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 32 {
		at := stamp.Add(time.Duration((i*11)%32) * time.Hour).Format(time.RFC3339Nano)
		wg.Go(func() {
			<-start
			if out := f.eng.DeliverTracking(t.Context(), trackingDelivery(id, "trk_race", at, stamp)); out != events.OK() {
				t.Error(out)
			}
		})
	}
	close(start)
	wg.Wait()
	wantVisits(t, f, id, store.TrackingVisit{Candidate: id, TrackingID: "trk_race", Opened: stamp})
	for i := range 32 {
		wg.Go(func() {
			_ = f.eng.DeliverTracking(t.Context(), trackingDelivery(id, "trk_race", nil, stamp.Add(-time.Duration(i)*time.Hour)))
		})
		wg.Go(func() {
			_ = f.eng.DeliverCampaign(t.Context(), campaignDelivery(trail.AcceptedOpened, id, stamp))
		})
	}
	wg.Go(func() { _ = f.eng.Deliver(t.Context(), events.Delivery{}) })
	wg.Go(func() { _, _ = f.eng.Judge(t.Context(), identity.Caller{UserID: "owner"}) })
	wg.Go(func() { f.eng.Drain(t.Context()) })
	wg.Wait()
}
