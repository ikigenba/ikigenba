package links_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

func pageChecked(t *testing.T, f *fixture, page string, reasons ...string) {
	t.Helper()
	for _, reason := range reasons {
		if err := f.st.PageChecked(context.Background(), page, reason); err != nil {
			t.Fatal(err)
		}
	}
}

// R-XTYG-4OZ2
func TestWhereALinkLeads(t *testing.T) {
	const own = "https://site.example/own/"
	cases := []struct {
		name string
		// page is the id's own; reasons are how the last checks of checked went.
		page, checked string
		reasons       []string
		campaign      string
		deleted       bool
		want          string
	}{
		{name: "campaign's page", campaign: campaignPage, want: campaignPage},
		{name: "own page before the campaign's", page: own, campaign: campaignPage, want: own},
		{name: "one failed check", page: own, checked: own, reasons: []string{"status"}, campaign: campaignPage, want: own},
		{name: "failing own page", page: own, checked: own, reasons: []string{"status", "status"}, campaign: campaignPage, want: homepage},
		{name: "own page passing again", page: own, checked: own, reasons: []string{"status", "status", ""}, campaign: campaignPage, want: own},
		{name: "failing campaign page", checked: campaignPage, reasons: []string{"status", "status"}, campaign: campaignPage, want: homepage},
		{name: "own page of a deleted campaign", page: own, campaign: campaignPage, deleted: true, want: own},
		{name: "deleted campaign", campaign: campaignPage, deleted: true, want: homepage},
		{name: "campaign's page on another site", campaign: "https://other.example/", want: homepage},
		{name: "campaign's page on another scheme", campaign: "http://site.example/", want: homepage},
		{name: "campaign's page is the tracking page", campaign: "https://site.example/c/", want: homepage},
		{name: "campaign's page is the old tracking address", campaign: "https://site.example/t/x", want: homepage},
		{name: "own page on another site", page: "https://other.example/", campaign: campaignPage, want: homepage},
		{name: "own page is the tracking page", page: "https://site.example/a/../c/", campaign: campaignPage, want: homepage},
		{name: "no campaign and no page", want: homepage},
		{name: "no campaign and a page", page: own, want: own},
		{name: "no campaign and a failing page", page: own, checked: own, reasons: []string{"status", "unreachable"}, want: homepage},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			var code string
			if c.campaign == "" {
				code = tracking(t, f, store.TrackingInput{Label: "an ad", Page: c.page}).Code
			} else {
				code = f.piece.Token
				if _, _, err := f.st.EditCampaign(context.Background(), store.CampaignEdit{ID: f.campaign.ID, Destination: &c.campaign}); err != nil {
					t.Fatal(err)
				}
				if _, _, err := f.st.EditTrackingID(context.Background(), store.TrackingEdit{ID: f.piece.TrackingID, Page: &c.page}); err != nil {
					t.Fatal(err)
				}
				if c.deleted {
					if _, _, err := f.st.DeleteCampaign(context.Background(), f.campaign.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			pageChecked(t, f, c.checked, c.reasons...)
			answer(t, request(t, f, http.MethodGet, "/t/"+code, nil, nil), c.want)
			visitorAnswer(t, tell(f, callBody(t, strings.ToUpper(code), ""), nil), true, c.want)
		})
	}
}
