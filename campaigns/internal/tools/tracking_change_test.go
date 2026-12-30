package tools

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

func (f *fixture) make(in ...NewTrackingID) []TrackingID {
	f.t.Helper()
	return decode[TrackingIDsMade](f.t, f.ok("create_tracking_ids", CreateTrackingIDsArgs{in})).TrackingIDs
}

// asked names each request, and its caller when that is not the tool call's own.
func asked(s *sibling) []string {
	out := []string{}
	for _, c := range s.calls() {
		request := c.Tool + " " + c.Args["candidate"]
		if c.User != testCaller.UserID || c.Email != testCaller.Email {
			request += fmt.Sprintf(" as %q %q", c.User, c.Email)
		}
		out = append(out, request)
	}
	return out
}

// R-017W-ZS67
func TestCreateTrackingIDsMakesEach(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1), id(2): business(9)}}
	s.businesses[id(2)]["status"], s.businesses[id(2)]["merged_into"] = "merged", id(9)
	f.sibling(s, "candidates")
	f.start()
	one, two := homepage+"one/", homepage+"two/"
	early := false
	f.site.before = func() { early = early || len(s.calls()) != 2 }
	in := []NewTrackingID{{id(2), "", two}, {id(1), "letter", one}, {id(1), "", ""}, {"", "ad", two}, {id(2), "ad", one}}
	made := f.make(in...)
	f.site.before = nil
	equal(t, len(made), len(in))
	links := map[string]bool{}
	for i, x := range made {
		equal(t, []string{x.Candidate, x.Label, x.Page}, []string{in[i].Candidate, in[i].Label, in[i].Page})
		equal(t, []string{x.CreatedBy, x.CreatedEmail}, []string{testCaller.UserID, testCaller.Email})
		leads := x.Page
		if leads == "" {
			leads = homepage
		}
		equal(t, x, expectedTracking(f, f.row(x.ID), leads))
		links[x.Link] = true
	}
	equal(t, len(links), len(in))
	equal(t, asked(s), []string{"candidate " + id(2), "candidate " + id(1)})
	equal(t, f.site.take(), []string{two, one})
	equal(t, early, false)

	calls := len(s.calls())
	same := f.make(NewTrackingID{Label: "ad"}, NewTrackingID{Label: "ad"}, NewTrackingID{Label: "ad"})
	links = map[string]bool{}
	for _, x := range same {
		equal(t, x.Label, "ad")
		links[x.Link] = true
	}
	equal(t, len(links), 3)
	equal(t, len(s.calls()), calls)
	equal(t, len(f.site.take()), 0)

	// As many as one call takes, over as many pages as it checks.
	full, pages := []NewTrackingID{}, []string{}
	for n := range store.MaxCreate {
		page := fmt.Sprint(homepage, "page-", n%5, "/")
		if n < 5 {
			pages = append(pages, page)
		}
		full = append(full, NewTrackingID{Label: fmt.Sprint("ad ", n), Page: page})
	}
	for i, x := range f.make(full...) {
		equal(t, x.Label, full[i].Label)
	}
	equal(t, f.site.take(), pages)
}

// R-017W-ZS67 R-03NP-RBNL
func TestCreateTrackingIDsFirstRefusal(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1), id(2): business(2)}, candidateFailures: map[string]string{id(5): "unavailable: failed", id(6): "arbitrary: failed"}, candidateStatuses: map[string]int{id(7): 503}}
	f.sibling(s, "candidates")
	f.start()
	f.create("mail")
	f.site.take()
	good := homepage + "good/"
	many, pages := []NewTrackingID{}, []NewTrackingID{{}}
	for range store.MaxCreate + 1 {
		many = append(many, NewTrackingID{Label: "ad"})
	}
	for n := range 6 {
		pages = append(pages, NewTrackingID{Label: " ", Page: fmt.Sprint(homepage, "page-", n, "/")})
	}
	tooMany := [2]string{RefusalInvalid, RefuseTooMany}
	bad := [2]string{RefusalInvalid, RefuseInvalid}
	unknown := [2]string{RefusalNotFound, RefuseNoCandidate}
	unavailable := [2]string{RefusalUnavailable, RefuseCandidates}
	find := func(ns ...int) []string {
		out := []string{}
		for _, n := range ns {
			out = append(out, "candidate "+id(n))
		}
		return out
	}
	outside := homepage + "c/"
	for name, c := range map[string]struct {
		in    []NewTrackingID
		want  [2]string
		asked []string
	}{
		"101 ids":                       {many, tooMany, find()},
		"six pages among invalid ids":   {pages, tooMany, find()},
		"none":                          {[]NewTrackingID{}, bad, find()},
		"neither candidate nor label":   {[]NewTrackingID{{id(1), "", good}, {"", "", good}}, bad, find()},
		"blank label, malformed other":  {[]NewTrackingID{{"bad", "", ""}, {id(1), " ", ""}}, bad, find()},
		"malformed after a good one":    {[]NewTrackingID{{id(1), "", good}, {"bad", "ad", ""}}, unknown, find()},
		"unknown, and a page outside":   {[]NewTrackingID{{id(1), "", outside}, {id(8), "", ""}}, unknown, find(1, 8)},
		"unknown after one not asked":   {[]NewTrackingID{{id(5), "", good}, {id(8), "", ""}}, unknown, find(5, 8)},
		"unavailable, and page outside": {[]NewTrackingID{{id(1), "", outside}, {id(5), "", ""}}, unavailable, find(1, 5)},
		"another refusal":               {[]NewTrackingID{{id(6), "", good}}, unavailable, find(6)},
		"an HTTP failure":               {[]NewTrackingID{{id(7), "", good}}, unavailable, find(7)},
	} {
		t.Run(name, func(t *testing.T) {
			before, calls := f.records(), len(s.calls())
			f.refuse("create_tracking_ids", CreateTrackingIDsArgs{c.in}, c.want[0], c.want[1])
			f.unchanged(t, before, name)
			equal(t, asked(s)[calls:], c.asked)
			equal(t, f.site.take(), []string{})
		})
	}
	for _, b := range f.badPages() {
		before, calls := f.records(), len(s.calls())
		f.refuse("create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{{id(2), "", good}, {id(1), "", b.page}, {id(2), "", b.page}}}, RefusalInvalid, b.text)
		f.unchanged(t, before, b.page)
		equal(t, asked(s)[calls:], find(2, 1))
		equal(t, f.site.take(), append([]string{good}, b.requests()...))
	}
	alone := setup(t)
	alone.start()
	alone.refuse("create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{{id(1), "", good}}}, RefusalUnavailable, RefuseCandidates)
	alone.refuse("create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{{"bad", "", good}}}, RefusalNotFound, RefuseNoCandidate)
	equal(t, alone.site.take(), []string{})
	equal(t, len(alone.make(NewTrackingID{Label: "ad"})), 1)
}

// R-7J0N-KBYC
func TestEditTrackingIDChanges(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1), id(2): business(2)}}
	f.sibling(s, "candidates")
	f.start()
	landing, own, later := homepage+"landing/", homepage+"own/", homepage+"later/"
	empty, blankPage := "", ""
	first, second, label, relabel := id(1), id(2), "ad", "new ad"
	ad := f.madeID(store.TrackingInput{Candidate: first, Label: label, Page: own})
	edit := func(e EditTrackingIDArgs, changed bool, candidates, pages []string) TrackingID {
		t.Helper()
		calls := len(s.calls())
		got := decode[TrackingIDChange](t, f.ok("edit_tracking_id", e))
		equal(t, got.Changed, changed)
		equal(t, got.TrackingID, f.tracking(e.TrackingID))
		equal(t, asked(s)[calls:], candidates)
		equal(t, f.site.take(), pages)
		return got.TrackingID
	}
	none := []string{}
	before := f.records()
	edit(EditTrackingIDArgs{TrackingID: ad.ID}, false, none, none)
	edit(EditTrackingIDArgs{ad.ID, &first, &label, &own}, false, none, none)
	equal(t, f.records(), before)
	got := edit(EditTrackingIDArgs{ad.ID, &second, &relabel, &later}, true, []string{"candidate " + second}, []string{later})
	equal(t, []string{got.Candidate, got.Label, got.Page, got.LeadsTo, got.Code}, []string{second, relabel, later, later, ad.Code})
	got = edit(EditTrackingIDArgs{TrackingID: ad.ID, Candidate: &empty, Page: &blankPage}, true, none, none)
	equal(t, []string{got.Candidate, got.Label, got.Page, got.LeadsTo}, []string{"", relabel, "", homepage})
	got = edit(EditTrackingIDArgs{TrackingID: ad.ID, Candidate: &first, Label: &empty}, true, []string{"candidate " + first}, none)
	equal(t, []string{got.Candidate, got.Label}, []string{first, ""})

	// A visit fixes the candidate and nothing else, and what is held may be given again.
	f.visit(ad.Code, store.VisitInput{})
	got = edit(EditTrackingIDArgs{ad.ID, &first, &label, &own}, true, none, []string{own})
	equal(t, []string{got.Candidate, got.Label, got.Page}, []string{first, label, own})

	piece := f.pieceID(f.campaignAt(landing), first)
	got = edit(EditTrackingIDArgs{TrackingID: piece.TrackingID, Candidate: &first, Page: &own}, true, none, []string{own})
	equal(t, got.LeadsTo, own)
	got = edit(EditTrackingIDArgs{TrackingID: piece.TrackingID, Page: &blankPage}, true, none, none)
	equal(t, got.LeadsTo, landing)
}

// R-7J0N-KBYC R-03NP-RBNL
func TestEditTrackingIDRefusals(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1), id(2): business(2)}, candidateFailures: map[string]string{id(5): "stopping: failed"}}
	f.sibling(s, "candidates")
	f.start()
	free := f.madeID(store.TrackingInput{Candidate: id(1)})
	visited := f.madeID(store.TrackingInput{Candidate: id(1), Label: "ad"})
	f.visit(visited.Code, store.VisitInput{})
	called := f.madeID(store.TrackingInput{Label: "ad"})
	f.recordCall(called.Code, store.Call{Call: "one", Start: fixtureTime(), Confirmed: fixtureTime(), Cancelled: fixtureTime()})
	piece := f.pieceID(f.campaignAt(homepage), id(1))
	gone := f.campaignAt(homepage)
	orphan := f.pieceID(gone, id(1))
	f.ok("delete_campaign", DeleteArgs{gone.ID})
	empty, blank, other, unknown, failing, malformed, page := "", " ", id(2), id(8), id(5), "bad", homepage+"new/"
	for name, c := range map[string]struct {
		args       EditTrackingIDArgs
		word, text string
		asked      []string
	}{
		"blank label":               {EditTrackingIDArgs{free.ID, &other, &blank, &page}, RefusalInvalid, RefuseInvalid, []string{}},
		"neither left":              {EditTrackingIDArgs{free.ID, &empty, nil, &page}, RefusalInvalid, RefuseInvalid, []string{}},
		"neither left at once":      {EditTrackingIDArgs{visited.ID, &empty, &empty, &page}, RefusalInvalid, RefuseInvalid, []string{}},
		"candidate, visited":        {EditTrackingIDArgs{visited.ID, &other, nil, &page}, RefusalInvalid, RefuseState, []string{}},
		"no candidate, visited":     {EditTrackingIDArgs{visited.ID, &empty, nil, nil}, RefusalInvalid, RefuseState, []string{}},
		"candidate, called":         {EditTrackingIDArgs{called.ID, &other, nil, &page}, RefusalInvalid, RefuseState, []string{}},
		"candidate of a piece":      {EditTrackingIDArgs{piece.TrackingID, &other, nil, &page}, RefusalInvalid, RefuseState, []string{}},
		"of a deleted campaign":     {EditTrackingIDArgs{orphan.TrackingID, &other, nil, &page}, RefusalInvalid, RefuseState, []string{}},
		"blank label, unknown id":   {EditTrackingIDArgs{"trk_ffffffffffffffff", &other, &blank, &page}, RefusalInvalid, RefuseInvalid, []string{}},
		"blank label, malformed id": {EditTrackingIDArgs{"bad", nil, &blank, nil}, RefusalInvalid, RefuseInvalid, []string{}},
		"malformed candidate":       {EditTrackingIDArgs{free.ID, &malformed, nil, &page}, RefusalNotFound, RefuseNoCandidate, []string{}},
		"unknown candidate":         {EditTrackingIDArgs{free.ID, &unknown, nil, &page}, RefusalNotFound, RefuseNoCandidate, []string{"candidate " + unknown}},
		"candidates failing":        {EditTrackingIDArgs{free.ID, &failing, nil, &page}, RefusalUnavailable, RefuseCandidates, []string{"candidate " + failing}},
	} {
		t.Run(name, func(t *testing.T) {
			before, calls := f.records(), len(s.calls())
			f.refuse("edit_tracking_id", c.args, c.word, c.text)
			f.unchanged(t, before, name)
			equal(t, asked(s)[calls:], c.asked)
			equal(t, f.site.take(), []string{})
		})
	}
	for _, b := range f.badPages() {
		before, calls := f.records(), len(s.calls())
		f.refuse("edit_tracking_id", EditTrackingIDArgs{free.ID, &other, nil, &b.page}, RefusalInvalid, b.text)
		f.unchanged(t, before, b.page)
		equal(t, asked(s)[calls:], []string{"candidate " + other})
		equal(t, f.site.take(), b.requests())
	}
	alone := setup(t)
	alone.start()
	ad := alone.madeID(store.TrackingInput{Label: "ad"})
	alone.refuse("edit_tracking_id", EditTrackingIDArgs{ad.ID, &other, nil, &page}, RefusalUnavailable, RefuseCandidates)
	equal(t, alone.site.take(), []string{})
}

// R-7J0N-KBYC
func TestEditTrackingIDVisitedMeanwhile(t *testing.T) {
	for _, during := range []string{"candidate read", "page check"} {
		t.Run(during, func(t *testing.T) {
			f := setup(t)
			s := &sibling{businesses: map[string]map[string]any{id(2): business(2)}}
			f.sibling(s, "candidates")
			f.start()
			ad := f.madeID(store.TrackingInput{Candidate: id(1), Label: "ad"})
			visits := 0
			arrive := func() {
				if _, e := f.cfg.Store.Visit(context.Background(), ad.Code, store.VisitInput{}); e != nil {
					t.Error(e)
				}
				visits++
			}
			if during == "page check" {
				f.site.before = arrive
			} else {
				s.before = arrive
			}
			other, label, page := id(2), "new", homepage+"new/"
			f.refuse("edit_tracking_id", EditTrackingIDArgs{ad.ID, &other, &label, &page}, RefusalInvalid, RefuseState)
			equal(t, visits, 1)
			r := f.row(ad.ID)
			equal(t, r.TrackingID, ad)
			equal(t, r.Visits, 1)
		})
	}
}

// R-7J0N-KBYC
func TestEditTrackingIDEditedMeanwhile(t *testing.T) {
	empty, page := "", homepage+"new/"
	for name, c := range map[string]struct {
		first, second store.TrackingEdit
		visited       bool
	}{
		"label, then candidate":             {store.TrackingEdit{Label: &empty}, store.TrackingEdit{Candidate: &empty}, false},
		"candidate, then label":             {store.TrackingEdit{Candidate: &empty}, store.TrackingEdit{Label: &empty}, false},
		"label and a visit, then candidate": {store.TrackingEdit{Label: &empty}, store.TrackingEdit{Candidate: &empty}, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.start()
			ad := f.madeID(store.TrackingInput{Candidate: id(1), Label: "ad"})
			edits := 0
			f.site.before = func() {
				edits++
				c.first.ID = ad.ID
				if _, _, e := f.cfg.Store.EditTrackingID(context.Background(), c.first); e != nil {
					t.Error(e)
				}
				if c.visited {
					if _, e := f.cfg.Store.Visit(context.Background(), ad.Code, store.VisitInput{}); e != nil {
						t.Error(e)
					}
				}
			}
			f.refuse("edit_tracking_id", EditTrackingIDArgs{ad.ID, c.second.Candidate, c.second.Label, &page}, RefusalInvalid, RefuseInvalid)
			equal(t, edits, 1)
			want := ad
			if c.first.Label != nil {
				want.Label = ""
			} else {
				want.Candidate = ""
			}
			equal(t, f.row(ad.ID).TrackingID, want)
		})
	}
}

// R-03NP-RBNL
func TestPageChecksEndAFailure(t *testing.T) {
	f := setup(t)
	f.start()
	page, other := homepage+"mended/", homepage+"other/"
	watch := f.madeID(store.TrackingInput{Label: "watch", Page: page})
	k := f.create("mail")
	ad := f.madeID(store.TrackingInput{Label: "ad"})
	bad := f.badPages()[3]
	for name, c := range map[string]struct {
		tool       string
		good, both any
	}{
		"create":          {"create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{{"", "x", other}, {"", "x", page}}}, CreateTrackingIDsArgs{[]NewTrackingID{{"", "x", page}, {"", "x", bad.page}}}},
		"edit":            {"edit_tracking_id", EditTrackingIDArgs{TrackingID: ad.ID, Page: &page}, nil},
		"create campaign": {"create_campaign", CreateArgs{Name: "x", Channels: []string{"mail"}, Destination: page}, nil},
		"edit campaign":   {"edit_campaign", EditArgs{Campaign: k.ID, Destination: &page}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f.failPage(page)
			equal(t, f.tracking(watch.ID).LeadsTo, homepage)
			f.site.take()
			if c.both != nil {
				// The page that passed is not recorded when another of the call does not.
				f.refuse(c.tool, c.both, RefusalInvalid, bad.text)
				equal(t, f.tracking(watch.ID).PageFailing, true)
				f.site.take()
			}
			*f.at = f.at.Add(time.Minute)
			f.ok(c.tool, c.good)
			got := f.tracking(watch.ID)
			equal(t, []any{got.LeadsTo, got.PageFailing, got.PageReason, got.PageChecked}, []any{page, false, "", timeText(*f.at)})
			pages := f.site.take()
			equal(t, pages[len(pages)-1], page)
		})
	}
	// The check runs in the call's context, which carries its caller.
	for _, user := range f.site.users {
		equal(t, user, testCaller.UserID)
	}

	// The passes are recorded before the ids are made, so they outlast a store that can't make them.
	limited := &boundedReader{}
	f.cfg.Store = store.New(f.d, store.Config{Now: func() time.Time { return *f.at }, Rand: limited})
	f.start()
	f.failPage(page)
	f.refuse("create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{{"", "x", page}}}, RefusalUnavailable, store.Unreachable)
	equal(t, f.tracking(watch.ID).PageFailing, false)
}

// R-04VM-53EA R-WULD-1CGX
func TestTrackingToolsTellNobody(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1), id(2): business(2)}}
	art := &sibling{artifact: "file-id"}
	f.sibling(s, "candidates")
	f.sibling(art, "artifacts")
	f.start()
	ad := f.madeID(store.TrackingInput{Label: "ad"})
	spare := f.madeID(store.TrackingInput{Label: "spare"})
	mine := f.madeID(store.TrackingInput{Candidate: id(1)})
	f.visit(mine.Code, store.VisitInput{})
	other, label, page, bad := id(2), "new", homepage+"new/", "bad"
	total, tools := 0, 0
	for _, c := range []struct {
		name     string
		args     any
		requests int
	}{
		{"tracking_ids", TrackingIDsArgs{}, 0},
		{"tracking_ids", TrackingIDsArgs{Label: "ad"}, 0},
		{"tracking_ids", TrackingIDsArgs{Candidate: id(1)}, 1},
		{"tracking_ids", TrackingIDsArgs{Candidate: bad}, 0},
		{"tracking_id", TrackingIDArgs{mine.ID}, 0},
		{"tracking_visits", TrackingListArgs{TrackingID: mine.ID}, 0},
		{"tracking_calls", TrackingListArgs{TrackingID: mine.ID}, 0},
		{"unknown_codes", UnknownCodesArgs{}, 0},
		{"create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{{"", "x", page}}}, 0},
		{"create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{{id(1), "", ""}, {id(1), "", page}}}, 1},
		{"create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{{id(8), "", ""}}}, 1},
		{"edit_tracking_id", EditTrackingIDArgs{ad.ID, nil, &label, &page}, 0},
		{"edit_tracking_id", EditTrackingIDArgs{TrackingID: spare.ID, Candidate: &other}, 1},
		{"edit_tracking_id", EditTrackingIDArgs{TrackingID: bad, Candidate: &other}, 0},
	} {
		f.call(c.name, c.args)
		tools++
		total += c.requests
		equal(t, len(s.calls()), total)
	}
	equal(t, len(art.calls()), 0)
	f.flush()
	equal(t, len(f.bus.Events()), 0)
	names := map[string]int{}
	for _, e := range f.log.Events() {
		names[e.Name]++
	}
	equal(t, names, map[string]int{"tool.called": tools, "sibling.called": total})
}
