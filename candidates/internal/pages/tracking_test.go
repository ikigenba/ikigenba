package pages

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/candidates/internal/sources"
	"github.com/ikigenba/ikigenba/candidates/internal/store"
)

// R-3XQ8-S9OF
func TestTrackingVisitRowShape(_ *testing.T) {
	_ = struct{ TrackingID, Opened, OpenedText string }(TrackingVisitRow{})
}

// R-3YY5-61F4
func TestCandidatePageTrackingVisits(t *testing.T) {
	cfg, _ := pageFixture(t)
	ctx := t.Context()
	_, ids, err := cfg.Store.Attach(ctx, "tracking-fixture", false, []store.Observation{
		{Scraper: "fixture", SourceID: "one", Digest: "one", Reading: sources.Reading{Name: "chosen-first", NameKey: "one"}},
		{Scraper: "fixture", SourceID: "two", Digest: "two", Reading: sources.Reading{Name: "chosen-second", NameKey: "two"}},
	})
	if err != nil || len(ids) != 2 {
		t.Fatal(ids, err)
	}
	id, survivor := ids[0], ids[1]
	check := func(id string, want ...TrackingVisitRow) {
		t.Helper()
		if got := capturedCandidate(t, cfg, id).TrackingVisits; !reflect.DeepEqual(got, append([]TrackingVisitRow{}, want...)) {
			t.Fatalf("got %#v want %#v", got, want)
		}
	}
	check(id)
	x := time.Date(2027, 1, 4, 16, 2, 41, 0, time.FixedZone("offset", 3600))
	y := time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)
	if err := cfg.Store.RecordTrackingVisit(ctx, id, "chosen-x", x); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Store.RecordTrackingVisit(ctx, id, "chosen-y", y); err != nil {
		t.Fatal(err)
	}
	want := []TrackingVisitRow{{"chosen-y", "2027-01-05T09:00:00Z", "2027-01-05 09:00"}, {"chosen-x", "2027-01-04T15:02:41Z", "2027-01-04 15:02"}}
	check(id, want...)
	check(survivor)
	if _, _, err := cfg.Store.Decide(ctx, store.Ruling{Kind: store.KindMerge, Candidate: survivor, Other: id, UserID: "owner", Why: "chosen-merge"}); err != nil {
		t.Fatal(err)
	}
	check(id)
	check(survivor, want...)
}

// R-4061-JT5T
func TestCandidateTemplateTrackingVisits(t *testing.T) {
	set, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	visits := []TrackingVisitRow{{"chosen-tracking-one", "chosen-machine-one", "chosen-display-one"}, {"chosen-tracking-two", "chosen-machine-two", "chosen-display-two"}}
	for _, campaigns := range [][]CampaignRow{{}, {{Campaign: "other-campaign"}, {Campaign: "another-campaign"}}} {
		for _, rows := range [][]TrackingVisitRow{{}, visits} {
			var body bytes.Buffer
			if err := set.templates.ExecuteTemplate(&body, "candidate", CandidateData{Candidate: CandidateView{Status: store.StatusActive}, Campaigns: campaigns, TrackingVisits: rows}); err != nil {
				t.Fatal(err)
			}
			for _, r := range rows {
				for _, v := range []string{r.TrackingID, r.Opened, r.OpenedText} {
					if !strings.Contains(body.String(), v) {
						t.Fatal("missing", v)
					}
				}
			}
		}
	}
}
