package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/candidates/internal/sources"
	"github.com/ikigenba/ikigenba/candidates/internal/store"
)

func trackingVisits(t *testing.T, f *contractFixture, id string) []store.TrackingVisit {
	t.Helper()
	vs, err := f.s.TrackingVisits(context.Background(), id)
	contractOK(t, err)
	if vs == nil {
		t.Fatal("nil tracking visits")
	}
	return vs
}
func mergedIDs(t *testing.T, f *contractFixture, id string) ([]string, bool) {
	t.Helper()
	ids, more, err := f.s.MergedIDs(context.Background(), id)
	contractOK(t, err)
	if ids == nil {
		t.Fatal("nil merged ids")
	}
	return ids, more
}
func trackingMerge(t *testing.T, f *contractFixture, survivor, other string) {
	t.Helper()
	_, _, err := f.s.Decide(context.Background(), store.Ruling{Kind: store.KindMerge, Candidate: survivor, Other: other, Why: "same business", UserID: "owner"})
	contractOK(t, err)
}
func trackingSeed(t *testing.T, f *contractFixture, names ...string) []string {
	t.Helper()
	out := []string{}
	for _, name := range names {
		out = append(out, contractAttach(t, f, "tracking-run", contractObservation("tracking-"+name, "Tracking "+name, f.now))...)
	}
	_, err := f.s.Judge(context.Background(), out)
	contractOK(t, err)
	return out
}

// R-320U-U8ED R-338R-8052 R-34GN-LRVR
func TestTrackingVisitDeclarations(t *testing.T) {
	_ = store.TrackingVisit{"candidate", "tracking-id", time.Time{}}
	var _ interface {
		RecordTrackingVisit(ctx context.Context, candidate, trackingID string, at time.Time) error
		TrackingVisits(ctx context.Context, candidate string) ([]store.TrackingVisit, error)
		MergedIDs(ctx context.Context, candidate string) ([]string, bool, error)
	} = (*store.Store)(nil)
	const limit = store.MergedIDsMax
	contractEqual(t, limit, 500)
}

// R-35OJ-ZJMG R-320U-U8ED R-384C-R33U R-39C9-4UUJ
func TestTrackingVisitKeepsEarliestInAnyOrder(t *testing.T) {
	at := time.Date(2027, 1, 4, 9, 30, 15, 987654321, time.FixedZone("input", -5*3600))
	times := []time.Time{at, at.Add(time.Hour), at.Add(-time.Hour)}
	for _, order := range [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			f := contractDB(t)
			ctx := context.Background()
			id := contractSeed(t, f)
			other := trackingSeed(t, f, "other")[0]
			before := contractState(t, f)
			var least time.Time
			for _, i := range order {
				for range 2 {
					contractOK(t, f.s.RecordTrackingVisit(ctx, id, "trk_a", times[i]))
					if least.IsZero() || times[i].Before(least) {
						least = times[i]
					}
					contractEqual(t, trackingVisits(t, f, id), []store.TrackingVisit{{Candidate: id, TrackingID: "trk_a", Opened: least.UTC().Truncate(time.Second)}})
				}
			}
			// A tracking id stays on the candidate first recorded, even as its time moves.
			contractOK(t, f.s.RecordTrackingVisit(ctx, other, "trk_a", at))
			contractOK(t, f.s.RecordTrackingVisit(ctx, other, "trk_a", at.Add(-2*time.Hour)))
			first := at.Add(-2 * time.Hour).UTC().Truncate(time.Second)
			contractOK(t, f.s.RecordTrackingVisit(ctx, id, "trk_c", first))
			contractOK(t, f.s.RecordTrackingVisit(ctx, id, "trk_b", first))
			contractOK(t, f.s.RecordTrackingVisit(ctx, id, "trk_d", at))
			want := []store.TrackingVisit{{Candidate: id, TrackingID: "trk_d", Opened: at.UTC().Truncate(time.Second)}, {Candidate: id, TrackingID: "trk_a", Opened: first}, {Candidate: id, TrackingID: "trk_b", Opened: first}, {Candidate: id, TrackingID: "trk_c", Opened: first}}
			contractEqual(t, trackingVisits(t, f, id), want)
			contractEqual(t, trackingVisits(t, f, other), []store.TrackingVisit{})
			contractEqual(t, contractState(t, f), before)
			f.reopen()
			contractEqual(t, trackingVisits(t, f, id), want)
			contractEqual(t, trackingVisits(t, f, other), []store.TrackingVisit{})
		})
	}
}

// R-36WG-DBD5 R-384C-R33U R-MPM1-S0IW R-OD8H-2EDG
func TestTrackingVisitErrorsChangeNothing(t *testing.T) {
	f := contractDB(t)
	ctx := context.Background()
	id := contractSeed(t, f)
	contractOK(t, f.s.RecordTrackingVisit(ctx, id, "trk_kept", f.now))
	kept, state := trackingVisits(t, f, id), contractState(t, f)
	check := func() {
		t.Helper()
		contractEqual(t, trackingVisits(t, f, id), kept)
		contractEqual(t, contractState(t, f), state)
	}
	for _, tc := range []struct {
		candidate, tracking string
		at                  time.Time
		want, not           error
	}{
		{"", "trk_new", f.now, store.ErrUnreachable, store.ErrInvalid},
		{id, "", f.now, store.ErrUnreachable, store.ErrInvalid},
		{id, "trk_new", time.Time{}, store.ErrUnreachable, store.ErrInvalid},
		{"missing", "", f.now, store.ErrUnreachable, store.ErrNotFound},
		{"missing", "trk_new", time.Time{}, store.ErrUnreachable, store.ErrNotFound},
		{"missing", "trk_new", f.now, store.ErrNotFound, store.ErrUnreachable},
		{"missing", "trk_kept", f.now.Add(-time.Hour), store.ErrNotFound, store.ErrUnreachable},
	} {
		err := f.s.RecordTrackingVisit(ctx, tc.candidate, tc.tracking, tc.at)
		contractError(t, err, tc.want)
		contractNotError(t, err, tc.not)
		check()
	}
	read := func(ctx context.Context, id string, want error) {
		t.Helper()
		vs, err := f.s.TrackingVisits(ctx, id)
		contractError(t, err, want)
		contractEqual(t, vs, []store.TrackingVisit(nil))
		ids, more, err := f.s.MergedIDs(ctx, id)
		contractError(t, err, want)
		contractEqual(t, ids, []string(nil))
		contractEqual(t, more, false)
	}
	read(ctx, "missing", store.ErrNotFound)
	read(ctx, "", store.ErrNotFound)
	f.d.SetFailing(true)
	read(ctx, id, store.ErrUnreachable)
	contractError(t, f.s.RecordTrackingVisit(ctx, id, "trk_new", f.now), store.ErrUnreachable)
	f.d.SetFailing(false)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	read(canceled, id, context.Canceled)
	contractError(t, f.s.RecordTrackingVisit(canceled, id, "trk_new", f.now), context.Canceled)
	check()
}

func contractNotError(t *testing.T, err, not error) {
	t.Helper()
	if errors.Is(err, not) {
		t.Fatalf("got %v; want no %v", err, not)
	}
}

// R-3FFR-1PK0 R-35OJ-ZJMG R-39C9-4UUJ R-MPM1-S0IW
func TestTrackingVisitsAndIDsFollowMerges(t *testing.T) {
	f := contractDB(t)
	ctx := context.Background()
	ids := trackingSeed(t, f, "s", "o", "next", "bystander")
	s, o, next, bystander := ids[0], ids[1], ids[2], ids[3]
	at := f.now.UTC().Truncate(time.Second)
	record := func(id, tracking string, at time.Time) {
		t.Helper()
		contractOK(t, f.s.RecordTrackingVisit(ctx, id, tracking, at))
	}
	record(s, "x", at.Add(time.Hour))
	record(o, "y", at.Add(2*time.Hour))
	record(o, "w", at)
	record(bystander, "b", at)
	trackingMerge(t, f, s, o)
	visit := func(id, tracking string, hours int) store.TrackingVisit {
		return store.TrackingVisit{Candidate: id, TrackingID: tracking, Opened: at.Add(time.Duration(hours) * time.Hour)}
	}
	check := func(id string, want ...store.TrackingVisit) {
		t.Helper()
		contractEqual(t, trackingVisits(t, f, id), append([]store.TrackingVisit{}, want...))
	}
	merged := []store.TrackingVisit{visit(s, "y", 2), visit(s, "x", 1), visit(s, "w", 0)}
	check(s, merged...)
	check(o)
	check(bystander, visit(bystander, "b", 0))
	f.reopen()
	check(s, merged...)
	check(o)
	record(o, "z", at.Add(3*time.Hour))
	check(s, append([]store.TrackingVisit{visit(s, "z", 3)}, merged...)...)
	check(o)
	trackingMerge(t, f, next, s)
	record(o, "y", at.Add(-time.Hour))
	record(o, "chain", at.Add(4*time.Hour))
	check(next, visit(next, "chain", 4), visit(next, "z", 3), visit(next, "x", 1), visit(next, "w", 0), visit(next, "y", -1))
	check(s)
	check(o)
	check(bystander, visit(bystander, "b", 0))
}

// R-MPM1-S0IW
func TestMergedIDsFollowChains(t *testing.T) {
	f := contractDB(t)
	ids := trackingSeed(t, f, "a", "b", "c", "d", "e")
	a, b, c, d, e := ids[0], ids[1], ids[2], ids[3], ids[4]
	check := func(id string, want ...string) {
		t.Helper()
		slices.Sort(want)
		got, more := mergedIDs(t, f, id)
		contractEqual(t, got, append([]string{}, want...))
		contractEqual(t, more, false)
	}
	for _, id := range ids {
		check(id)
	}
	trackingMerge(t, f, b, a)
	trackingMerge(t, f, c, b)
	trackingMerge(t, f, c, d)
	rows := func() []store.Candidate {
		t.Helper()
		out := []store.Candidate{}
		for _, id := range ids {
			row, err := f.s.GetCandidate(context.Background(), id)
			contractOK(t, err)
			out = append(out, row)
		}
		return out
	}
	before := rows()
	check(c, a, b, d)
	check(b, a)
	check(a)
	check(d)
	check(e)
	contractEqual(t, rows(), before)
	f.reopen()
	check(c, a, b, d)
}

// R-MPM1-S0IW R-34GN-LRVR
func TestMergedIDsAreCapped(t *testing.T) {
	f := contractDB(t)
	ctx := context.Background()
	survivor := trackingSeed(t, f, "survivor")[0]
	all := map[string]bool{}
	previous := survivor
	add := func(i int) {
		t.Helper()
		id := fmt.Sprintf("cand_f%015x", i*7919%10007)
		into := survivor
		// Every fifth hangs from the one before it, so the cap counts chains too.
		if i%5 == 4 {
			into = previous
		}
		contractOK(t, f.d.Write(ctx, func(tx *sql.Tx) error {
			if err := writePriorCandidate(ctx, tx, id); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE candidates SET status='merged',merged_into=? WHERE id=?", into, id)
			return err
		}))
		all[id], previous = true, id
	}
	for i := range store.MergedIDsMax {
		add(i)
	}
	got, more := mergedIDs(t, f, survivor)
	want := []string{}
	for id := range all {
		want = append(want, id)
	}
	slices.Sort(want)
	contractEqual(t, got, want)
	contractEqual(t, more, false)
	for i := range 3 {
		add(store.MergedIDsMax + i)
		got, more = mergedIDs(t, f, survivor)
		contractEqual(t, more, true)
		contractEqual(t, len(got), store.MergedIDsMax)
		contractEqual(t, len(slices.Compact(slices.Clone(got))), store.MergedIDsMax)
		contractEqual(t, slices.IsSorted(got), true)
		for _, id := range got {
			if !all[id] {
				t.Fatal("not merged into the candidate", id)
			}
		}
	}
}

// R-3AK5-IML8
func TestOtherWritesLeaveTrackingVisits(t *testing.T) {
	f := contractDB(t)
	ctx := context.Background()
	id := contractSeed(t, f)
	other := trackingSeed(t, f, "other")[0]
	joined := trackingSeed(t, f, "joined")[0]
	trackingMerge(t, f, id, joined)
	contractOK(t, f.s.RecordTrackingVisit(ctx, id, "trk_one", f.now))
	contractOK(t, f.s.RecordTrackingVisit(ctx, id, "trk_two", f.now.Add(time.Hour)))
	contractOK(t, f.s.RecordTrackingVisit(ctx, other, "trk_three", f.now))
	held := map[string][]store.TrackingVisit{}
	for _, c := range []string{id, other, joined} {
		held[c] = trackingVisits(t, f, c)
	}
	step := func(name string, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(name, err)
		}
		for c, want := range held {
			if got := trackingVisits(t, f, c); !slices.Equal(got, want) {
				t.Fatalf("%s changed %s: %v want %v", name, c, got, want)
			}
		}
	}
	_, _, err := f.s.Attach(ctx, "next-run", false, []store.Observation{contractObservation("evidence", "Renamed business", f.now)})
	step("Attach", err)
	_, _, err = f.s.MarkGone(ctx, "fmcsa", "absent", "", 500)
	step("MarkGone", err)
	_, err = f.s.Judge(ctx, []string{id})
	step("Judge", err)
	_, _, err = f.s.JudgeAll(ctx, "", 500, f.now)
	step("JudgeAll", err)
	_, err = f.s.AddEnrichments(ctx, []store.Enrichment{websiteResult(id, sources.WebsiteHTTPS)})
	step("AddEnrichments", err)
	_, _, err = f.s.Derive(ctx, "link_facts", "", true, 100)
	step("Derive", err)
	_, err = f.s.DeriveAmong(ctx, "link_facts", []string{id}, true)
	step("DeriveAmong", err)
	_, err = f.s.FillFacts(ctx, "", 500)
	step("FillFacts", err)
	step("ReplaceZipDrive", f.s.ReplaceZipDrive(ctx, map[string]int64{"55072": 99}))
	page, err := f.s.AddPage(ctx, store.Page{Candidate: id, URL: "https://preserved.test/", Text: "preserved", UserID: "owner"})
	step("AddPage", err)
	contractOK(t, f.d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO page_refetches(seq) VALUES (?)", page.Number)
		return err
	}))
	step("SettleRefetch", f.s.SettleRefetch(ctx, page.Number, store.RefetchRead))
	_, _, err = f.s.AddOwnerRecord(ctx, store.OwnerRecord{Candidate: id, Note: "note", UserID: "owner", Set: store.OwnerValues{Name: new("Owner name")}})
	step("AddOwnerRecord", err)
	step("AddCampaignUse", f.s.AddCampaignUse(ctx, id, "campaign", "", f.now))
	step("RejectCampaignUse", f.s.RejectCampaignUse(ctx, id, "campaign", "reason", f.now))
	step("DeliverCampaignUse", f.s.DeliverCampaignUse(ctx, id, "campaign", f.now))
	step("MarkCampaignUseOpened", f.s.MarkCampaignUseOpened(ctx, id, "campaign", f.now))
	list := prospectListCreate(t, f, "preserving")
	step("CreateProspectList", nil)
	_, err = f.s.EditProspectList(ctx, store.ProspectListEdit{ID: list.ID, Name: new("renamed"), UserID: "owner"})
	step("EditProspectList", err)
	_, err = f.s.OpenProspectList(ctx, list.ID, "owner", "owner@example.test")
	step("OpenProspectList", err)
	for _, kind := range []string{store.KindReject, store.KindUnreject} {
		_, err = f.s.Reject(ctx, store.Reject{Kind: kind, ProspectList: list.ID, Candidate: id, Why: "owner", UserID: "owner"})
		step(kind, err)
	}
	_, err = f.s.DeleteProspectList(ctx, list.ID)
	step("DeleteProspectList", err)
	found := seedParks(t, f)
	step("ApplyParks", nil)
	rules, err := f.s.SetParkRules(ctx, store.ParkRulesEdit{Distance: i64(800)}, parkPass(store.OriginRules))
	step("SetParkRules", err)
	_, err = f.s.FailPass(ctx, rules.ID, store.ReasonStore)
	step("FailPass", err)
	for _, finished := range []bool{true, false} {
		w := walkPass(t, f)
		walkSweep(t, f, w, found[0], walkFound(fmt.Sprint("place-", finished), "Found business", "3205550101", ""))
		step("RecordSweep", nil)
		if finished {
			_, err = f.s.FinishWalk(ctx, w.ID, store.Counts{}, false)
		} else {
			_, err = f.s.FailWalk(ctx, w.ID, store.ReasonPlaces, store.Counts{})
		}
		step("end walk", err)
	}
	_, err = f.s.Rebuild(ctx, "", 500)
	step("Rebuild", err)
	for _, kind := range []string{store.KindExclude, store.KindInclude} {
		_, _, err = f.s.Decide(ctx, store.Ruling{Kind: kind, Candidate: id, Why: "owner", UserID: "owner"})
		step(kind, err)
	}
	_, _, err = f.s.Decide(ctx, store.Ruling{Kind: store.KindNotSame, Candidate: id, Other: other, Why: "distinct", UserID: "owner"})
	step(store.KindNotSame, err)
	split, _, err := f.s.Decide(ctx, store.Ruling{Kind: store.KindSplit, Candidate: id, Keys: []string{sources.SourceKey("fmcsa", "tracking-joined")}, Why: "distinct", UserID: "owner"})
	step(store.KindSplit, err)
	contractEqual(t, trackingVisits(t, f, split.Other), []store.TrackingVisit{})
	for _, finished := range []bool{false, true} {
		p := contractNewPass(t, f, fmt.Sprint("preserving-", finished))
		step("AddPass", nil)
		if finished {
			_, err = f.s.FinishPass(ctx, p.ID, store.Counts{})
		} else {
			_, err = f.s.FailPass(ctx, p.ID, store.ReasonStore)
		}
		step("end pass", err)
	}
	p, _, err := f.s.AddTargetPass(ctx, targetPassIDs(id), []string{id})
	step("AddTargetPass", err)
	_, err = f.s.StartPassKind(ctx, p.ID, "website_search")
	step("StartPassKind", err)
	_, err = f.s.EndPassKind(ctx, p.ID, store.KindEntry{Kind: "website_search"})
	step("EndPassKind", err)
	_, err = f.s.FinishPass(ctx, p.ID, store.Counts{})
	step("FinishPass", err)
	_, err = f.s.PrunePasses(ctx, 1, 500)
	step("PrunePasses", err)
}

// R-MN69-0H1I R-5N3M-ADXX
func TestConcurrentTrackingVisitsLeaveTheEarliest(t *testing.T) {
	f := contractDB(t)
	ctx := context.Background()
	ids := trackingSeed(t, f, "one", "two")
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 24 {
		at := f.now.Add(time.Duration((i*7)%24) * time.Hour)
		for _, call := range []struct{ id, tracking string }{{ids[0], "own"}, {ids[i%2], "contested"}} {
			wg.Go(func() {
				<-start
				if err := f.s.RecordTrackingVisit(ctx, call.id, call.tracking, at); err != nil {
					t.Error(err)
				}
			})
		}
	}
	close(start)
	wg.Wait()
	earliest := f.now.UTC().Truncate(time.Second)
	count := map[string]int{}
	for _, id := range ids {
		for _, v := range trackingVisits(t, f, id) {
			count[v.TrackingID]++
			contractEqual(t, v, store.TrackingVisit{Candidate: id, TrackingID: v.TrackingID, Opened: earliest})
			if v.TrackingID == "own" {
				contractEqual(t, id, ids[0])
			}
		}
	}
	contractEqual(t, count, map[string]int{"own": 1, "contested": 1})
}

// R-3GNN-FHAP
func TestTrackingVisitsRaceAMergeWhole(t *testing.T) {
	f := contractDB(t)
	ctx := context.Background()
	ids := trackingSeed(t, f, "survivor", "other")
	s, o := ids[0], ids[1]
	contractOK(t, f.s.RecordTrackingVisit(ctx, o, "moved", f.now))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			<-start
			if err := f.s.RecordTrackingVisit(ctx, o, fmt.Sprint("racing-", i), f.now); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Go(func() {
		<-start
		if _, _, err := f.s.Decide(ctx, store.Ruling{Kind: store.KindMerge, Candidate: s, Other: o, Why: "same", UserID: "owner"}); err != nil {
			t.Error(err)
		}
	})
	holds := func(id string) bool {
		return slices.ContainsFunc(trackingVisits(t, f, id), func(v store.TrackingVisit) bool { return v.TrackingID == "moved" })
	}
	links := func(id string) int {
		t.Helper()
		ls, err := f.s.Links(ctx, id)
		contractOK(t, err)
		return len(ls)
	}
	close(start)
	for range 40 {
		if links(s) == 2 && !holds(s) {
			t.Fatal("links moved before the visits")
		}
		if holds(s) && links(o) != 0 {
			t.Fatal("visits moved before the links")
		}
		if !holds(o) && !holds(s) {
			t.Fatal("visit on neither candidate")
		}
	}
	wg.Wait()
	contractEqual(t, len(trackingVisits(t, f, s)), 21)
	contractEqual(t, trackingVisits(t, f, o), []store.TrackingVisit{})
}
