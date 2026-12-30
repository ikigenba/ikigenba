package store_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

func (f *fixture) told(code string, c store.Call) {
	f.t.Helper()
	b, e := f.s.RecordCall(ctx, code, c)
	eq(f.t, must(f.t, b, e), true)
}

func (f *fixture) callsOf(id string) []store.Call {
	f.t.Helper()
	cs, e := f.s.ListCalls(ctx, id, "", "", 100)
	return must(f.t, cs, e)
}

// R-YY74-R4FZ
func TestRecordCall(t *testing.T) {
	f := newFixture(t)
	rows := f.track(store.TrackingInput{Label: "ad"}, store.TrackingInput{Label: "other"})
	ad, other := rows[0].TrackingID, rows[1].TrackingID
	east := time.FixedZone("east", 9*3600)
	start := time.Date(2030, 3, 4, 1, 30, 7, 999_999_999, east)
	confirmed := time.Date(2030, 2, 28, 23, 59, 59, 500, east)
	utc := func(at time.Time) time.Time { return at.UTC().Truncate(time.Second) }

	// The id named in the call is not believed.
	c := store.Call{Call: "booking", TrackingID: other.ID, Start: start, Confirmed: confirmed}
	want := store.Call{Call: "booking", TrackingID: ad.ID, Start: utc(start), Confirmed: utc(confirmed)}
	for range 2 {
		f.told(ad.Code, c)
		eq(t, f.callsOf(ad.ID), []store.Call{want})
		f.now = f.now.Add(time.Hour)
	}
	c.Start = start.Add(48 * time.Hour)
	want.Start = utc(c.Start)
	f.told(ad.Code, c)
	eq(t, f.callsOf(ad.ID), []store.Call{want})
	c.Start = start.Add(-48 * time.Hour)
	want.Start = utc(c.Start)
	f.told(ad.Code, c)
	eq(t, f.callsOf(ad.ID), []store.Call{want})

	// The first cancellation stands, whatever is told after it; the start still moves.
	cancelled := time.Date(2030, 3, 1, 8, 0, 0, 1, east)
	want.Cancelled = utc(cancelled)
	for i, at := range []time.Time{cancelled, {}, cancelled.Add(time.Hour), cancelled.Add(-time.Hour), {}} {
		c.Cancelled = at
		c.Start = start.Add(time.Duration(i) * time.Hour)
		want.Start = utc(c.Start)
		f.told(ad.Code, c)
		f.reopen()
		eq(t, f.callsOf(ad.ID), []store.Call{want})
	}

	// It stays with the id and the confirmation first told.
	c.Confirmed = confirmed.Add(24 * time.Hour)
	f.told(other.Code, c)
	eq(t, f.callsOf(ad.ID), []store.Call{want})
	eq(t, f.callsOf(other.ID), []store.Call{})

	// One first told cancelled is held so.
	late := store.Call{Call: "late", Start: start, Confirmed: confirmed, Cancelled: cancelled}
	f.told(other.Code, late)
	late.Cancelled = time.Time{}
	f.told(other.Code, late)
	eq(t, f.callsOf(other.ID), []store.Call{{Call: "late", TrackingID: other.ID, Start: utc(start), Confirmed: utc(confirmed), Cancelled: utc(cancelled)}})

	unchanged := func() {
		t.Helper()
		eq(t, f.callsOf(ad.ID), []store.Call{want})
		eq(t, len(f.callsOf(other.ID)), 1)
		eq(t, []int{f.row(ad.ID).Calls, f.row(ad.ID).Cancelled, f.row(other.ID).Calls}, []int{1, 1, 1})
	}
	unchanged()
	// A code no id has changes neither a call held nor adds one.
	for _, code := range []string{"", "unknown", strings.ToUpper(ad.Code), ad.ID} {
		for _, name := range []string{"booking", "new"} {
			b, e := f.s.RecordCall(ctx, code, store.Call{Call: name, TrackingID: ad.ID, Start: f.now, Confirmed: f.now})
			eq(t, must(t, b, e), false)
			unchanged()
		}
	}
	for _, code := range []string{ad.Code, "unknown"} {
		for _, bad := range []store.Call{
			{Start: f.now, Confirmed: f.now},
			{Call: "booking", Confirmed: f.now},
			{Call: "booking", Start: f.now},
			{Call: "new", Confirmed: f.now, Cancelled: f.now},
		} {
			b, e := f.s.RecordCall(ctx, code, bad)
			errIs(t, e, store.ErrInvalid)
			eq(t, b, false)
			unchanged()
		}
	}
}

// R-YY74-R4FZ
func TestCallsOfADeletedCampaign(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	p := f.member(c, 1, "mail").Pieces[0].Piece
	f.deleteCampaign(c.ID)
	f.told(p.Token, store.Call{Call: "booking", Start: f.now, Confirmed: f.now})
	eq(t, f.callsOf(p.TrackingID), []store.Call{{Call: "booking", TrackingID: p.TrackingID, Start: stamp(f), Confirmed: stamp(f)}})
}

// R-YZF1-4W6O
func TestListCalls(t *testing.T) {
	f := newFixture(t)
	rows := f.track(store.TrackingInput{Label: "ad"}, store.TrackingInput{Label: "other"}, store.TrackingInput{Label: "quiet"})
	ad, other, quiet := rows[0].TrackingID, rows[1].TrackingID, rows[2].TrackingID
	base := stamp(f)
	// Told in no order, the starts against it, three confirmed in one second.
	for i, c := range []struct {
		name string
		at   time.Duration
	}{{"b", 0}, {"d", -time.Hour}, {"a", 0}, {"e", time.Hour}, {"c", 999 * time.Millisecond}, {"B", 0}} {
		call := store.Call{Call: c.name, Start: base.Add(-time.Duration(i) * time.Hour), Confirmed: base.Add(c.at)}
		f.told(ad.Code, call)
		call.Call = "other " + c.name
		f.told(other.Code, call)
	}
	want := "[e c b a B d]"
	for _, n := range []int{1, 2, 3, 6, 100} {
		got := []string{}
		confirmed, call := "ignored", ""
		for range 8 {
			cs, e := f.s.ListCalls(ctx, ad.ID, confirmed, call, n)
			if must(t, cs, e) == nil || len(cs) > n {
				t.Fatal(n, cs)
			}
			for _, c := range cs {
				eq(t, c.TrackingID, ad.ID)
				got = append(got, c.Call)
				confirmed, call = c.Confirmed.Format(time.RFC3339), c.Call
			}
			if len(cs) == 0 {
				break
			}
		}
		eq(t, fmt.Sprint(got), want)
	}
	// A position needs no call at it.
	cs, e := f.s.ListCalls(ctx, ad.ID, base.Format(time.RFC3339), "aa", 1)
	eq(t, must(t, cs, e)[0].Call, "a")
	eq(t, f.callsOf(quiet.ID), []store.Call{})
	for _, id := range []string{"", "trk_00000000000000ff", ad.Code} {
		cs, e := f.s.ListCalls(ctx, id, "", "", 5)
		errIs(t, e, store.ErrNotFound)
		eq(t, cs, []store.Call(nil))
	}
}
