package store_test

import (
	"slices"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

func (f *fixture) checked(url, reason string) {
	f.t.Helper()
	if e := f.s.PageChecked(ctx, url, reason); e != nil {
		f.t.Fatal(e)
	}
}

func (f *fixture) due(n int) []string {
	f.t.Helper()
	v, e := f.s.DuePages(ctx, n)
	return append([]string{}, must(f.t, v, e)...)
}

// R-7V7N-E1DA R-7TZR-09ML
func TestPageTimeline(t *testing.T) {
	f := newFixture(t)
	const page = "https://destination.invalid/page"
	id := f.track(store.TrackingInput{Label: "ad", Page: page})[0].TrackingID
	state := store.PageState{URL: page}
	shown := func() {
		t.Helper()
		eq(t, f.row(id.ID).Page, state)
		eq(t, f.see(id.Code).Page, state)
	}
	shown()
	eq(t, f.due(5), []string{page})
	// Being answered is not being checked.
	eq(t, f.due(5), []string{page})
	for i, step := range []struct {
		reason  string
		failing bool
		next    time.Duration
	}{
		{"first failure ever", false, store.RecheckFailed},
		{"second", true, store.RecheckFailing},
		{"third", true, store.RecheckFailing},
		{"fourth", true, store.RecheckFailing},
		{"", false, store.RecheckPassing},
		{"", false, store.RecheckPassing},
		{"one failure", false, store.RecheckFailed},
		{"", false, store.RecheckPassing},
		{"one again", false, store.RecheckFailed},
		{"two again", true, store.RecheckFailing},
		{"", false, store.RecheckPassing},
	} {
		f.checked(page, step.reason)
		checked := f.now
		state.Checked, state.Failing, state.Reason = stamp(f), step.failing, ""
		if step.failing {
			state.Reason = step.reason
		}
		shown()
		f.reopen()
		f.now = checked.Add(step.next - time.Second)
		if got := f.due(5); len(got) != 0 {
			t.Fatalf("step %d: %v due a second early", i, got)
		}
		shown()
		f.now = checked.Add(step.next)
		eq(t, f.due(5), []string{page})
		shown()
	}

	// The delay runs from the last check, not from when it was due.
	f.now = f.now.Add(100 * time.Hour)
	f.checked(page, "late")
	f.now = f.now.Add(store.RecheckFailed - time.Second)
	eq(t, f.due(5), []string{})
	// One made early starts its own delay.
	f.checked(page, "early")
	f.now = f.now.Add(store.RecheckFailing - time.Second)
	eq(t, f.due(5), []string{})
	f.now = f.now.Add(time.Second)
	eq(t, f.due(5), []string{page})
}

// R-7TZR-09ML
func TestDuePagesLongestDueFirst(t *testing.T) {
	f := newFixture(t)
	eq(t, f.due(5), []string{})
	const a, b, c, gone, later = "https://destination.invalid/a", "https://destination.invalid/b", "https://destination.invalid/c", "https://destination.invalid/gone", "https://destination.invalid/later"
	rows := f.track(store.TrackingInput{Label: "a", Page: a}, store.TrackingInput{Label: "b", Page: b}, store.TrackingInput{Label: "c", Page: c}, store.TrackingInput{Label: "gone", Page: gone}, store.TrackingInput{Label: "later", Page: later})
	base := f.now
	// Each check at the time that makes its page due where it stands in the order.
	for _, check := range []struct {
		url, reason string
		at          time.Duration
	}{
		{gone, "", 0},
		{c, "", time.Second},
		{a, "", 3 * time.Second},
		{b, "down", store.RecheckPassing + 2*time.Second - store.RecheckFailed},
		{later, "", store.RecheckPassing},
	} {
		f.now = base.Add(check.at)
		f.checked(check.url, check.reason)
	}
	f.setPage(rows[3].TrackingID.ID, "")
	eq(t, f.due(5), []string{})
	order := []string{c, b, a}
	for i := range order {
		f.now = base.Add(store.RecheckPassing + time.Duration(i+1)*time.Second)
		eq(t, f.due(5), order[:i+1])
	}
	for n := 1; n <= 4; n++ {
		eq(t, f.due(n), order[:min(n, 3)])
	}
}

// R-7TZR-09ML
func TestDuePagesNeverCheckedFirst(t *testing.T) {
	f := newFixture(t)
	// By address, the one long overdue would come first.
	const overdue, forgotten, late = "https://destination.invalid/a", "https://destination.invalid/b", "https://destination.invalid/c"
	rows := f.track(store.TrackingInput{Label: "overdue", Page: overdue}, store.TrackingInput{Label: "forgotten", Page: forgotten}, store.TrackingInput{Label: "late"})
	f.checked(overdue, "")
	f.checked(forgotten, "")
	f.setPage(rows[1].TrackingID.ID, "")
	f.now = f.now.Add(store.RecheckPassing + 100*time.Hour)
	eq(t, f.due(5), []string{overdue})
	f.setPage(rows[2].TrackingID.ID, late)
	eq(t, f.due(1), []string{late})
	eq(t, f.due(5), []string{late, overdue})
	f.checked(late, "")
	// Forgotten by the calls above, it counts as never checked.
	f.setPage(rows[1].TrackingID.ID, forgotten)
	eq(t, f.due(1), []string{forgotten})
	eq(t, f.due(5), []string{forgotten, overdue})
}

// R-7TZR-09ML
func TestSharedPageIsAnsweredWhileUsed(t *testing.T) {
	f := newFixture(t)
	const page, other = "https://destination.invalid/shared", "https://destination.invalid/other"
	c := f.campaignTo(page)
	twin := f.campaignTo(page)
	rows := f.track(store.TrackingInput{Label: "one", Page: page}, store.TrackingInput{Label: "two", Page: page})
	eq(t, f.due(5), []string{page})
	// The design orders no two pages never checked.
	both := func() {
		t.Helper()
		got := f.due(5)
		slices.Sort(got)
		eq(t, got, []string{other, page})
	}
	// Each lets go of it in turn; the last leaves it unanswered.
	f.setPage(rows[0].TrackingID.ID, "")
	eq(t, f.due(5), []string{page})
	f.deleteCampaign(twin.ID)
	eq(t, f.due(5), []string{page})
	moved := other
	_, _, e := f.s.EditCampaign(ctx, store.CampaignEdit{ID: c.ID, Destination: &moved})
	if e != nil {
		t.Fatal(e)
	}
	both()
	f.setPage(rows[1].TrackingID.ID, "")
	eq(t, f.due(5), []string{other})
	f.deleteCampaign(c.ID)
	eq(t, f.due(5), []string{})

	// An id a piece points at keeps its own page in use after its campaign is gone.
	d := f.campaignTo(other)
	p := f.member(d, 1, "mail").Pieces[0].Piece
	f.setPage(p.TrackingID, page)
	both()
	f.deleteCampaign(d.ID)
	eq(t, f.due(5), []string{page})
}

// R-7V7N-E1DA R-7TZR-09ML
func TestUnusedPageIsForgottenWhenDue(t *testing.T) {
	f := newFixture(t)
	// The unused ones come first in every order the table could have.
	const kept = "https://destination.invalid/z"
	gone := []string{"https://destination.invalid/a", "https://destination.invalid/b", "https://destination.invalid/c"}
	used := f.track(store.TrackingInput{Label: "used", Page: kept})[0].TrackingID
	id := f.track(store.TrackingInput{Label: "changing"})[0].TrackingID
	for _, url := range gone {
		f.setPage(id.ID, url)
		f.checked(url, "one")
		f.checked(url, "two")
	}
	failed := stamp(f)
	f.setPage(id.ID, "")
	f.now = f.now.Add(time.Second)
	f.checked(kept, "one")
	f.checked(kept, "two")
	keptState := f.row(used.ID).Page
	failing := func(url string) store.PageState {
		return store.PageState{URL: url, Failing: true, Reason: "two", Checked: failed}
	}
	// Unused and not due, they are remembered.
	f.now = failed.Add(store.RecheckFailing - time.Second)
	eq(t, f.due(5), []string{})
	for _, url := range gone {
		f.setPage(id.ID, url)
		eq(t, f.row(id.ID).Page, failing(url))
	}
	f.setPage(id.ID, "")
	// Due, all are forgotten by a call that asks for one, and the one used is answered.
	f.now = failed.Add(store.RecheckFailing + time.Second)
	eq(t, f.due(1), []string{kept})
	eq(t, f.row(used.ID).Page, keptState)
	for _, url := range gone {
		f.setPage(id.ID, url)
		eq(t, f.row(id.ID).Page, store.PageState{URL: url})
	}
	// Used again it is due at once, and its failures count from none.
	f.checked(kept, "")
	eq(t, f.due(5), []string{gone[2]})
	f.checked(gone[2], "one")
	eq(t, f.row(id.ID).Page, store.PageState{URL: gone[2], Checked: stamp(f)})
}

// R-7TZR-09ML
func TestTakingAPageKeepsItsNextCheck(t *testing.T) {
	const page, other = "https://destination.invalid/shared", "https://destination.invalid/other"
	for _, tc := range []struct {
		name string
		take func(*fixture)
	}{
		{"a second id", func(f *fixture) { f.track(store.TrackingInput{Label: "second", Page: page}) }},
		{"an edited id", func(f *fixture) {
			f.setPage(f.track(store.TrackingInput{Label: "second"})[0].TrackingID.ID, page)
		}},
		{"a campaign", func(f *fixture) { f.campaignTo(page) }},
		{"an edited campaign", func(f *fixture) {
			c, to := f.campaignTo(other), page
			_, _, e := f.s.EditCampaign(ctx, store.CampaignEdit{ID: c.ID, Destination: &to})
			if e != nil {
				f.t.Fatal(e)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			id := f.track(store.TrackingInput{Label: "first", Page: page})[0].TrackingID
			f.checked(page, "")
			state := f.row(id.ID).Page
			passed := f.now
			f.now = passed.Add(time.Hour)
			tc.take(f)
			eq(t, f.row(id.ID).Page, state)
			// The campaign's first page is due and unused, so this call forgets it.
			eq(t, f.due(5), []string{})
			f.now = passed.Add(store.RecheckPassing - time.Second)
			eq(t, f.due(5), []string{})
			f.now = passed.Add(store.RecheckPassing)
			eq(t, f.due(5), []string{page})
		})
	}
}
