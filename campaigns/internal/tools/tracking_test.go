package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/paging"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

func expectedTracking(f *fixture, r store.TrackingRow, leads string) TrackingID {
	id := r.TrackingID
	return TrackingID{id.ID, id.Code, f.cfg.LinkPrefix + id.Code, id.Candidate, id.Label, id.Page, leads, r.Page.Failing, r.Page.Reason, timeText(r.Page.Checked), r.Campaign, r.Piece, r.Channel, r.CampaignDeleted, timeText(id.Created), id.CreatedUserID, id.CreatedUserEmail, r.Visits, timeText(r.First), timeText(r.Last), r.Calls, r.Cancelled}
}

func (f *fixture) tracking(id string) TrackingID {
	f.t.Helper()
	return decode[TrackingID](f.t, f.ok("tracking_id", TrackingIDArgs{id}))
}

func (f *fixture) campaignAt(destination string) store.Campaign {
	f.t.Helper()
	k, e := f.cfg.Store.CreateCampaign(context.Background(), store.Campaign{Name: "fixture", Channels: []string{"mail"}, Destination: destination, CreatedUserID: "u_maker"})
	if e != nil {
		f.t.Fatal(e)
	}
	return k
}

func (f *fixture) pieceID(k store.Campaign, candidate string) store.Piece {
	f.t.Helper()
	r, _, e := f.cfg.Store.AddMember(context.Background(), store.MemberInput{Campaign: k.ID, Candidate: candidate, Channels: []string{"mail"}, UserID: "u_adder", UserEmail: "mgreenly+fake03@gmail.com"})
	if e != nil {
		f.t.Fatal(e)
	}
	return r.Pieces[0].Piece
}

func (f *fixture) recordCall(code string, c store.Call) {
	f.t.Helper()
	known, e := f.cfg.Store.RecordCall(context.Background(), code, c)
	if e != nil || !known {
		f.t.Fatalf("call fixture %v %v", known, e)
	}
}

// R-83QY-2FK5 R-0000-M0FI
func TestTrackingAnswerOfEachState(t *testing.T) {
	f := setup(t)
	f.start()
	ctx := context.Background()
	own, landing := homepage+"own/", homepage+"landing/"

	busy := f.madeID(store.TrackingInput{Candidate: id(1), Label: "Spring ad", Page: own})
	if e := f.cfg.Store.PageChecked(ctx, own, ""); e != nil {
		t.Fatal(e)
	}
	*f.at = fixtureTime().Add(time.Minute)
	f.visit(busy.Code, store.VisitInput{})
	*f.at = fixtureTime().Add(2 * time.Minute)
	f.visit(busy.Code, store.VisitInput{})
	f.recordCall(busy.Code, store.Call{Call: "one", Start: fixtureTime(), Confirmed: fixtureTime()})
	f.recordCall(busy.Code, store.Call{Call: "two", Start: fixtureTime(), Confirmed: fixtureTime(), Cancelled: fixtureTime()})
	got := f.tracking(busy.ID)
	equal(t, got, TrackingID{
		ID: busy.ID, Code: busy.Code, Link: f.cfg.LinkPrefix + busy.Code, Candidate: id(1), Label: "Spring ad", Page: own, LeadsTo: own,
		PageChecked: "2026-02-03T03:05:06Z", Created: "2026-02-03T03:05:06Z", CreatedBy: "u_maker", CreatedEmail: "mgreenly+fake02@gmail.com",
		Visits: 2, First: "2026-02-03T03:06:06Z", Last: "2026-02-03T03:07:06Z", Calls: 2, Cancelled: 1,
	})
	equal(t, got, expectedTracking(f, f.row(busy.ID), own))

	plain := f.madeID(store.TrackingInput{Label: "plain"})
	equal(t, f.tracking(plain.ID), expectedTracking(f, f.row(plain.ID), homepage))

	k := f.campaignAt(landing)
	piece := f.pieceID(k, id(1))
	got = f.tracking(piece.TrackingID)
	equal(t, got, expectedTracking(f, f.row(piece.TrackingID), landing))
	equal(t, []string{got.Campaign, got.Piece, got.Channel, got.Code, got.CreatedBy, got.Page}, []string{k.ID, piece.ID, "mail", piece.Token, "u_adder", ""})

	// A failing page of its own leads to the homepage, not to the campaign's page.
	broken := homepage + "broken/"
	f.ok("edit_tracking_id", EditTrackingIDArgs{TrackingID: piece.TrackingID, Page: &broken})
	f.failPage(broken)
	got = f.tracking(piece.TrackingID)
	equal(t, got, expectedTracking(f, f.row(piece.TrackingID), homepage))
	equal(t, []any{got.Page, got.PageFailing, got.PageReason}, []any{broken, true, "status"})

	other := f.pieceID(k, id(2))
	f.ok("delete_campaign", DeleteArgs{k.ID})
	got = f.tracking(other.TrackingID)
	equal(t, got, expectedTracking(f, f.row(other.TrackingID), homepage))
	equal(t, []any{got.CampaignDeleted, got.Campaign, got.PageChecked}, []any{true, k.ID, ""})

	outside := f.pieceID(f.campaignAt("https://example.test/"), id(3))
	equal(t, f.tracking(outside.TrackingID), expectedTracking(f, f.row(outside.TrackingID), homepage))

	list := decode[TrackingIDList](t, f.ok("tracking_ids", TrackingIDsArgs{}))
	equal(t, len(list.TrackingIDs), 5)
	for _, x := range list.TrackingIDs {
		equal(t, x, f.tracking(x.ID))
	}
}

// R-0000-M0FI
func TestTrackingReadsAndUnknownIDs(t *testing.T) {
	f := setup(t)
	f.start()
	ad := f.madeID(store.TrackingInput{Label: "ad"})
	quiet := f.madeID(store.TrackingInput{Label: "quiet"})
	visits := []Visit{}
	for n := range 3 {
		*f.at = fixtureTime().Add(time.Duration(n) * time.Second)
		in := store.VisitInput{UserAgent: fmt.Sprint("ua ", n), Referrer: fmt.Sprint("ref ", n), Address: fmt.Sprint("address ", n), Page: fmt.Sprint("/page ", n)}
		f.visit(ad.Code, in)
		visits = append([]Visit{{timeText(*f.at), in.UserAgent, in.Referrer, in.Address, in.Page}}, visits...)
	}
	f.recordCall(ad.Code, store.Call{Call: "first", Start: fixtureTime().Add(time.Hour), Confirmed: fixtureTime().Add(time.Minute)})
	f.recordCall(ad.Code, store.Call{Call: "second", Start: fixtureTime().Add(2 * time.Hour), Confirmed: fixtureTime().Add(2 * time.Minute), Cancelled: fixtureTime().Add(3 * time.Minute)})
	equal(t, decode[TrackingVisits](t, f.ok("tracking_visits", TrackingListArgs{TrackingID: ad.ID})), TrackingVisits{visits, nil})
	equal(t, decode[TrackingVisits](t, f.ok("tracking_visits", TrackingListArgs{TrackingID: quiet.ID})), TrackingVisits{[]Visit{}, nil})
	equal(t, decode[TrackingCalls](t, f.ok("tracking_calls", TrackingListArgs{TrackingID: ad.ID})), TrackingCalls{[]Call{
		{"second", "2026-02-03T05:05:06Z", "2026-02-03T03:07:06Z", "2026-02-03T03:08:06Z"},
		{"first", "2026-02-03T04:05:06Z", "2026-02-03T03:06:06Z", ""},
	}, nil})
	equal(t, decode[TrackingCalls](t, f.ok("tracking_calls", TrackingListArgs{TrackingID: quiet.ID})), TrackingCalls{[]Call{}, nil})

	equal(t, decode[UnknownCodes](t, f.ok("unknown_codes", UnknownCodesArgs{})), UnknownCodes{[]UnknownCode{}, nil})
	for n, code := range []string{"typo", "typo", strings.Repeat("a", 300)} {
		*f.at = fixtureTime().Add(time.Duration(n) * time.Second)
		if e := f.cfg.Store.RecordUnknown(context.Background(), code, store.VisitInput{UserAgent: fmt.Sprint("ua ", n), Referrer: "ref", Address: "address"}); e != nil {
			t.Fatal(e)
		}
	}
	equal(t, decode[UnknownCodes](t, f.ok("unknown_codes", UnknownCodesArgs{})), UnknownCodes{[]UnknownCode{
		{strings.Repeat("a", store.MaxCodeBytes), true, "2026-02-03T03:05:08Z", "2026-02-03T03:05:08Z", 1, "ua 2", "ref", "address"},
		{"typo", false, "2026-02-03T03:05:06Z", "2026-02-03T03:05:07Z", 2, "ua 1", "ref", "address"},
	}, nil})

	label := "new"
	for _, id := range []string{"bad", "", ad.Code, "trk_ffffffffffffffff"} {
		f.refuse("tracking_id", TrackingIDArgs{id}, RefusalNotFound, RefuseNotFound)
		f.refuse("tracking_visits", TrackingListArgs{TrackingID: id}, RefusalNotFound, RefuseNotFound)
		f.refuse("tracking_calls", TrackingListArgs{TrackingID: id}, RefusalNotFound, RefuseNotFound)
		f.refuse("edit_tracking_id", EditTrackingIDArgs{TrackingID: id, Label: &label}, RefusalNotFound, RefuseNotFound)
	}
}

// R-ZWCB-GP7F
func TestTrackingPagingRules(t *testing.T) {
	f := setup(t)
	s := &sibling{}
	f.sibling(s, "candidates")
	f.start()
	ad := f.madeID(store.TrackingInput{Label: "ad"})
	f.visit(ad.Code, store.VisitInput{})
	names := []string{"tracking_ids", "tracking_visits", "tracking_calls", "unknown_codes"}
	f.d.SetFailing(true)
	for _, name := range names {
		args := func(limit, page any) map[string]any {
			m := map[string]any{"limit": limit, "page": page}
			switch name {
			case "tracking_ids":
				m["candidate"], m["campaign"] = id(1), "bad"
			case "tracking_visits", "tracking_calls":
				m["tracking_id"] = "bad"
			}
			return m
		}
		for _, limit := range []int{0, -1, paging.MaxLimit + 1} {
			_, e := paging.Window(&limit)
			f.refuse(name, args(limit, "bogus"), "", e.Error())
		}
		f.refuse(name, args(1, "bogus"), "", paging.BadPage)
		f.refuse(name, args(nil, (paging.Token{Tool: "campaigns"}).Encode("time", "id")), "", paging.BadPage)
		// The tool's own name over another tool's kind of key.
		wrong := (paging.Token{Tool: name}).Encode(int64(1))
		if name == "tracking_visits" {
			wrong = (paging.Token{Tool: name}).Encode("time", "id")
		}
		f.refuse(name, args(nil, wrong), "", paging.BadPage)
	}
	equal(t, len(s.calls()), 0)
	f.d.SetFailing(false)
	for _, name := range names {
		args := map[string]any{}
		if name == "tracking_visits" || name == "tracking_calls" {
			args["tracking_id"] = ad.ID
		}
		want := f.ok(name, args)
		args["page"], args["limit"] = nil, nil
		equal(t, f.ok(name, args), want)
		args["page"], args["limit"] = "", paging.MaxLimit
		equal(t, f.ok(name, args), want)
	}
}

// walk follows next from the first page and returns every entry's name and each page's token.
func walk(t *testing.T, f *fixture, name string, args map[string]any, list, key string, limit int) (names []string, sizes []int, tokens []string) {
	t.Helper()
	args["limit"] = limit
	delete(args, "page")
	for range 100 {
		out := f.ok(name, args)
		var entries []map[string]any
		if e := json.Unmarshal(out[list], &entries); e != nil {
			t.Fatal(e)
		}
		for _, entry := range entries {
			names = append(names, fmt.Sprint(entry[key]))
		}
		sizes = append(sizes, len(entries))
		raw, more := out["next"]
		if !more {
			return names, sizes, tokens
		}
		var token string
		if e := json.Unmarshal(raw, &token); e != nil {
			t.Fatal(e)
		}
		tokens = append(tokens, token)
		args["page"] = token
	}
	t.Fatalf("%s never ends", name)
	return nil, nil, nil
}

// R-ZWCB-GP7F
func TestTrackingWalksEveryEntryOnce(t *testing.T) {
	f := setup(t)
	f.start()
	ctx := context.Background()
	var ad store.TrackingID
	ids := []store.TrackingID{}
	for n := range 7 {
		// Several share a second, so the walk leans on the key's second part.
		*f.at = fixtureTime().Add(time.Duration(n/3) * time.Second)
		ad = f.madeID(store.TrackingInput{Label: fmt.Sprint("ad ", n)})
		ids = append(ids, ad)
	}
	// Each code is first seen in the reverse of the order it is last seen in.
	for n := range 7 {
		*f.at = fixtureTime().Add(-time.Duration(n+1) * time.Minute)
		if e := f.cfg.Store.RecordUnknown(ctx, fmt.Sprint("code ", n), store.VisitInput{}); e != nil {
			t.Fatal(e)
		}
	}
	for n := range 7 {
		*f.at = fixtureTime().Add(time.Duration(n/3) * time.Second)
		f.visit(ad.Code, store.VisitInput{UserAgent: fmt.Sprint("ua ", n)})
		f.recordCall(ad.Code, store.Call{Call: fmt.Sprint("call ", n), Start: fixtureTime(), Confirmed: *f.at})
		if e := f.cfg.Store.RecordUnknown(ctx, fmt.Sprint("code ", n), store.VisitInput{}); e != nil {
			t.Fatal(e)
		}
	}
	slices.SortFunc(ids, func(a, b store.TrackingID) int {
		return strings.Compare(timeText(b.Created)+b.ID, timeText(a.Created)+a.ID)
	})
	stamps := []string{"2026-02-03T03:05:08Z", "2026-02-03T03:05:07Z", "2026-02-03T03:05:07Z", "2026-02-03T03:05:07Z", "2026-02-03T03:05:06Z", "2026-02-03T03:05:06Z", "2026-02-03T03:05:06Z"}
	numbered := func(word string) []string {
		out := []string{}
		for n := range 7 {
			out = append(out, fmt.Sprint(word, " ", 6-n))
		}
		return out
	}
	idNames := []string{}
	for _, x := range ids {
		idNames = append(idNames, x.ID)
	}
	visits, e := f.cfg.Store.ListTrackingVisits(ctx, ad.ID, 0, 10)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		name, list, key string
		args            map[string]any
		want            []string
	}{
		{"tracking_ids", "tracking_ids", "id", map[string]any{}, idNames},
		{"tracking_visits", "visits", "user_agent", map[string]any{"tracking_id": ad.ID}, numbered("ua")},
		{"tracking_calls", "calls", "call", map[string]any{"tracking_id": ad.ID}, numbered("call")},
		{"unknown_codes", "codes", "code", map[string]any{}, numbered("code")},
	} {
		token := func(n int) string {
			if c.name == "tracking_visits" {
				return (paging.Token{Tool: c.name}).Encode(visits[n].Seq)
			}
			return (paging.Token{Tool: c.name}).Encode(stamps[n], c.want[n])
		}
		names, sizes, tokens := walk(t, f, c.name, c.args, c.list, c.key, 2)
		equal(t, names, c.want)
		equal(t, sizes, []int{2, 2, 2, 1})
		equal(t, tokens, []string{token(1), token(3), token(5)})
		// A page that ends with the last entry promises no more.
		names, sizes, tokens = walk(t, f, c.name, c.args, c.list, c.key, 7)
		equal(t, names, c.want)
		equal(t, sizes, []int{7})
		equal(t, len(tokens), 0)
	}
	for range 25 {
		f.madeID(store.TrackingInput{Label: "more"})
	}
	first := decode[TrackingIDList](t, f.ok("tracking_ids", TrackingIDsArgs{}))
	equal(t, len(first.TrackingIDs), paging.DefaultLimit)
	if first.Next == nil {
		t.Fatal("no continuation")
	}
}

func listed(t *testing.T, f *fixture, args TrackingIDsArgs) []string {
	t.Helper()
	out := []string{}
	for _, x := range decode[TrackingIDList](t, f.ok("tracking_ids", args)).TrackingIDs {
		out = append(out, x.ID)
	}
	return out
}

// R-ZYS4-88OT
func TestTrackingIDsOfMergedBusinesses(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1), id(4): business(4)}, merged: map[string][]string{id(1): {id(2), id(3)}}}
	f.sibling(s, "candidates")
	f.start()
	made := map[int]string{}
	for _, n := range []int{1, 2, 3, 4, 9} {
		*f.at = fixtureTime().Add(time.Duration(n) * time.Second)
		made[n] = f.madeID(store.TrackingInput{Candidate: id(n)}).ID
	}
	// 2 was merged into 1, and 3 into 2.
	equal(t, listed(t, f, TrackingIDsArgs{Candidate: id(1)}), []string{made[3], made[2], made[1]})
	equal(t, s.calls(), []siblingCall{{Method: "POST", Path: "/mcp", Tool: "candidate", Args: map[string]string{"candidate": id(1)}, User: testCaller.UserID, Email: testCaller.Email}})
	names, sizes, _ := walk(t, f, "tracking_ids", map[string]any{"candidate": id(1)}, "tracking_ids", "id", 1)
	equal(t, names, []string{made[3], made[2], made[1]})
	equal(t, sizes, []int{1, 1, 1})
	// An older candidates answers no merged ids, and one that doesn't know the business none either.
	equal(t, listed(t, f, TrackingIDsArgs{Candidate: id(4)}), []string{made[4]})
	equal(t, listed(t, f, TrackingIDsArgs{Candidate: id(9)}), []string{made[9]})
	equal(t, listed(t, f, TrackingIDsArgs{Candidate: id(8)}), []string{})

	s.mu.Lock()
	s.mergedMore = true
	s.mu.Unlock()
	f.refuse("tracking_ids", TrackingIDsArgs{Candidate: id(1)}, RefusalInvalid, RefuseTooMany)
	for _, failure := range []string{"unavailable: failed", "stopping: failed", "arbitrary: failed"} {
		s.mu.Lock()
		s.failure = failure
		s.mu.Unlock()
		f.refuse("tracking_ids", TrackingIDsArgs{Candidate: id(1)}, RefusalUnavailable, RefuseCandidates)
	}
	s.mu.Lock()
	s.failure = ""
	s.candidateStatuses = map[string]int{id(1): 503}
	s.mu.Unlock()
	f.refuse("tracking_ids", TrackingIDsArgs{Candidate: id(1)}, RefusalUnavailable, RefuseCandidates)

	count := len(s.calls())
	deleted := f.campaignAt(homepage)
	f.ok("delete_campaign", DeleteArgs{deleted.ID})
	f.refuse("tracking_ids", TrackingIDsArgs{Candidate: "bad", Campaign: deleted.ID}, RefusalNotFound, RefuseNoCandidate)
	for _, campaign := range []string{"bad", "camp_ffffffffffffffff"} {
		f.refuse("tracking_ids", TrackingIDsArgs{Candidate: id(1), Campaign: campaign}, RefusalNotFound, RefuseNotFound)
		f.refuse("tracking_ids", TrackingIDsArgs{Campaign: campaign}, RefusalNotFound, RefuseNotFound)
	}
	equal(t, len(listed(t, f, TrackingIDsArgs{})), 5)
	equal(t, len(s.calls()), count)

	alone := setup(t)
	alone.start()
	alone.refuse("tracking_ids", TrackingIDsArgs{Candidate: id(1)}, RefusalUnavailable, RefuseCandidates)
	equal(t, listed(t, alone, TrackingIDsArgs{}), []string{})
}

// R-ZYS4-88OT
func TestTrackingIDsNarrowed(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1)}, merged: map[string][]string{id(1): {id(2)}}}
	f.sibling(s, "candidates")
	f.start()
	k := f.campaignAt(homepage)
	mine, merged, stranger := f.pieceID(k, id(1)).TrackingID, f.pieceID(k, id(2)).TrackingID, f.pieceID(k, id(3)).TrackingID
	*f.at = fixtureTime().Add(time.Second)
	spring := f.madeID(store.TrackingInput{Label: "Spring ad, Gazette"}).ID
	*f.at = fixtureTime().Add(2 * time.Second)
	may := f.madeID(store.TrackingInput{Candidate: id(1), Label: "Gazette, May"}).ID
	sorted := func(ids ...string) []string {
		slices.Sort(ids)
		slices.Reverse(ids)
		return ids
	}
	equal(t, listed(t, f, TrackingIDsArgs{Label: "gazette"}), []string{may, spring})
	equal(t, listed(t, f, TrackingIDsArgs{Label: " gazette\t\n spring "}), []string{spring})
	equal(t, listed(t, f, TrackingIDsArgs{Label: "  "}), append([]string{may, spring}, sorted(mine, merged, stranger)...))
	equal(t, listed(t, f, TrackingIDsArgs{Candidate: id(1), Label: "gazette"}), []string{may})
	equal(t, listed(t, f, TrackingIDsArgs{Campaign: k.ID}), sorted(mine, merged, stranger))
	equal(t, listed(t, f, TrackingIDsArgs{Campaign: k.ID, Candidate: id(1)}), sorted(mine, merged))
	equal(t, listed(t, f, TrackingIDsArgs{Campaign: k.ID, Candidate: id(1), Label: "gazette"}), []string{})
	f.ok("delete_campaign", DeleteArgs{k.ID})
	equal(t, listed(t, f, TrackingIDsArgs{Campaign: k.ID}), sorted(mine, merged, stranger))
	equal(t, listed(t, f, TrackingIDsArgs{Campaign: k.ID, Candidate: id(1)}), sorted(mine, merged))
}
