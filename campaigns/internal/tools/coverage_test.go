package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/paging"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

func equal[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}
func timeText(v time.Time) string {
	if v.IsZero() {
		return ""
	}
	return v.UTC().Format(time.RFC3339)
}
func expectedCampaign(c store.Campaign) Campaign {
	return Campaign{c.ID, c.Name, c.Description, c.Channels, c.Destination, timeText(c.Created), c.CreatedUserID, c.CreatedUserEmail, c.Deleted}
}
func expectedRecord(p store.Piece) PieceRecord {
	return PieceRecord{p.ID, p.Campaign, p.Candidate, p.Channel, p.State, p.TrackingID, timeText(p.Created), timeText(p.Delivered), p.DeliveredUserID, p.DeliveredUserEmail, p.How, timeText(p.Dropped), p.DroppedUserID, p.DroppedUserEmail}
}
func expectedMember(r store.MemberRow) Member {
	ps := []Piece{}
	for _, r := range r.Pieces {
		p := r.Piece
		e := r.Engagement
		ps = append(ps, Piece{p.ID, p.Campaign, p.Candidate, p.Channel, p.State, p.TrackingID, timeText(p.Created), timeText(p.Delivered), p.DeliveredUserID, p.DeliveredUserEmail, p.How, timeText(p.Dropped), p.DroppedUserID, p.DroppedUserEmail, e.Opens, timeText(e.First), timeText(e.Last)})
	}
	m := r.Member
	e := r.Engagement
	return Member{m.Campaign, m.Candidate, m.ProspectList, timeText(m.Added), m.AddedUserID, m.AddedUserEmail, m.Rejected, m.RejectedUserID, m.RejectedUserEmail, timeText(m.RejectedAt), m.Why, e.Opened, e.Opens, timeText(e.First), timeText(e.Last), ps}
}
func memberRow(t *testing.T, f *fixture, c, m string) store.MemberRow {
	t.Helper()
	r, e := f.cfg.Store.GetMember(context.Background(), c, m)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func pieceRow(t *testing.T, f *fixture, p string) store.PieceRow {
	t.Helper()
	r, e := f.cfg.Store.GetPiece(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func expectBusiness(n int) Business {
	return Business{fmt.Sprintf("business %d", n), []string{"alias"}, "street", "city", "state", "zip", "county", "phone", "mgreenly+fake01@gmail.com", []Person{{"person", "owner"}}}
}

// R-T621-QVNT R-WKU5-Z6JD R-WM22-CYA2 R-T8HU-IF57 R-XE3R-5OC1
// R-41BQ-OQYV R-42JN-2IPK R-WS5K-9SZJ R-XNUY-7U9L R-XP2U-LM0A R-XQAQ-ZDQZ
func TestCompleteAnswersVisitsAndTrail(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1), id(2): business(2)}}
	art := &sibling{artifact: "file-id"}
	f.sibling(s, "candidates")
	f.sibling(art, "artifacts")
	f.start()
	k := f.create("mail", "email")
	stored, storedErr := f.cfg.Store.GetCampaign(context.Background(), k.ID)
	if storedErr != nil {
		t.Fatal(storedErr)
	}
	equal(t, k, expectedCampaign(stored))
	a := decode[AddedMember](t, f.ok("add_member", MemberArgs{k.ID, id(1)}))
	equal(t, a.Member, expectedMember(memberRow(t, f, k.ID, id(1))))
	mail, email := a.Member.Pieces[0].ID, a.Member.Pieces[1].ID
	*f.at = fixtureTime().Add(time.Second)
	delivery := f.ok("deliver", PieceArgs{mail})
	equal(t, decode[PieceChange](t, delivery), PieceChange{expectedRecord(pieceRow(t, f, mail).Piece), true})
	var recordFields map[string]json.RawMessage
	if e := json.Unmarshal(delivery["piece"], &recordFields); e != nil {
		t.Fatal(e)
	}
	for _, key := range []string{"opens", "first", "last"} {
		if _, ok := recordFields[key]; ok {
			t.Fatal("change engagement", key)
		}
	}
	*f.at = fixtureTime().Add(2 * time.Second)
	equal(t, decode[PieceChange](t, f.ok("drop", PieceArgs{email})), PieceChange{expectedRecord(pieceRow(t, f, email).Piece), true})
	*f.at = fixtureTime().Add(3 * time.Second)
	f.ok("reject", RejectArgs{k.ID, id(1), "fixture why"})
	*f.at = fixtureTime().Add(4 * time.Second)
	f.ok("add_member", MemberArgs{k.ID, id(2)})
	visits := []struct {
		piece   string
		seconds int
		input   store.VisitInput
	}{{mail, 8, store.VisitInput{UserAgent: "ua-one", Referrer: "ref-one", Address: "address-one", Page: "/page-one"}}, {mail, 5, store.VisitInput{UserAgent: "ua-two", Referrer: "ref-two", Address: "address-two", Page: "/page-two"}}, {email, 12, store.VisitInput{UserAgent: "ua-three", Referrer: "ref-three", Address: "address-three", Page: "/page-three"}}}
	for _, v := range visits {
		*f.at = fixtureTime().Add(time.Duration(v.seconds) * time.Second)
		p := pieceRow(t, f, v.piece).Piece
		if _, e := f.cfg.Store.Visit(context.Background(), p.Token, v.input); e != nil {
			t.Fatal(e)
		}
	}
	first, last := timeText(fixtureTime().Add(5*time.Second)), timeText(fixtureTime().Add(8*time.Second))
	limit := 1
	e := decode[Engagement](t, f.ok("engagement", EngagementArgs{Piece: mail, Limit: &limit}))
	wantVisits := []Visit{{first, "ua-two", "ref-two", "address-two", "/page-two"}}
	if e.Next == nil {
		t.Fatal("no continuation")
	}
	nextPage := *e.Next
	var seq int64
	if err := (paging.Token{Tool: "engagement"}).Decode(nextPage, &seq); err != nil || seq != 2 {
		t.Fatalf("visit token %d %v", seq, err)
	}
	e.Next = nil
	equal(t, e, Engagement{k.ID, id(1), mail, true, 2, first, last, &wantVisits, nil})
	e = decode[Engagement](t, f.ok("engagement", EngagementArgs{Piece: mail, Page: &nextPage, Limit: &limit}))
	wantVisits = []Visit{{last, "ua-one", "ref-one", "address-one", "/page-one"}}
	equal(t, e, Engagement{k.ID, id(1), mail, true, 2, first, last, &wantVisits, nil})
	me := decode[Engagement](t, f.ok("engagement", EngagementArgs{Campaign: k.ID, Candidate: id(1)}))
	equal(t, me, Engagement{Campaign: k.ID, Candidate: id(1), Opened: true, Opens: 3, First: first, Last: timeText(fixtureTime().Add(12 * time.Second))})
	untouched := memberRow(t, f, k.ID, id(2)).Pieces[0].Piece.ID
	empty := []Visit{}
	equal(t, decode[Engagement](t, f.ok("engagement", EngagementArgs{Piece: untouched})), Engagement{Campaign: k.ID, Candidate: id(2), Piece: untouched, Visits: &empty})
	r1, r2 := memberRow(t, f, k.ID, id(1)), memberRow(t, f, k.ID, id(2))
	read := decode[CampaignRead](t, f.ok("campaign", CampaignArgs{Campaign: k.ID, Limit: &limit}))
	wantNext := (paging.Token{Tool: "campaign"}).Encode(timeText(r1.Member.Added), id(1))
	equal(t, read, CampaignRead{k, Counts{2, 1, 1}, []Material{}, []Member{expectedMember(r1)}, &wantNext})
	equal(t, decode[CampaignRead](t, f.ok("campaign", CampaignArgs{Campaign: k.ID, Limit: &limit, Page: read.Next})), CampaignRead{k, Counts{2, 1, 1}, []Material{}, []Member{expectedMember(r2)}, nil})
	before := len(s.calls())
	rows := decode[MergeList](t, f.ok("merge_list", MergeArgs{Campaign: k.ID, Channel: "mail", All: true, Limit: &limit}))
	p := r1.Pieces[0].Piece
	wantNext = (paging.Token{Tool: "merge_list"}).Encode(timeText(p.Created), id(1))
	equal(t, rows, MergeList{[]MergeRow{{p.ID, id(1), "mail", "delivered", true, f.cfg.LinkPrefix + p.Token, p.TrackingID, expectBusiness(1), MergeValues{p.Token}}}, &wantNext})
	calls := s.calls()[before:]
	equal(t, len(calls), 1)
	equal(t, calls[0].Args, map[string]string{"candidate": id(1)})
	before = len(s.calls())
	rows = decode[MergeList](t, f.ok("merge_list", MergeArgs{Campaign: k.ID, Channel: "mail", All: true, Limit: &limit, Page: rows.Next}))
	p = r2.Pieces[0].Piece
	equal(t, rows, MergeList{Rows: []MergeRow{{p.ID, id(2), "mail", "planned", false, f.cfg.LinkPrefix + p.Token, p.TrackingID, expectBusiness(2), MergeValues{p.Token}}}})
	calls = s.calls()[before:]
	equal(t, len(calls), 1)
	equal(t, calls[0].Args, map[string]string{"candidate": id(2)})
	s.mu.Lock()
	delete(s.businesses, id(2))
	s.mu.Unlock()
	missingRows := decode[MergeList](t, f.ok("merge_list", MergeArgs{Campaign: k.ID, Channel: "mail", All: true, Limit: &limit, Page: &wantNext}))
	equal(t, missingRows, MergeList{Rows: []MergeRow{{p.ID, id(2), "mail", "planned", false, f.cfg.LinkPrefix + p.Token, p.TrackingID, Business{Names: []string{}, People: []Person{}}, MergeValues{p.Token}}}})

	f.flush()
	expected := setup(t)
	ctx := identity.NewContext(context.Background(), testCaller)
	ctx = events.NewContext(ctx, events.Cause{ID: "evt_8c3f1a6e2d9b4075", Depth: 1})
	trail.MemberAdded(ctx, expected.cfg.Telemetry, expected.cfg.Events, k.ID, id(1), "")
	trail.PieceDelivered(ctx, expected.cfg.Telemetry, expected.cfg.Events, k.ID, id(1), mail, "mail", "hand")
	trail.MemberRejected(ctx, expected.cfg.Telemetry, expected.cfg.Events, k.ID, id(1), "fixture why")
	trail.MemberAdded(ctx, expected.cfg.Telemetry, expected.cfg.Events, k.ID, id(2), "")
	expected.flush()
	equal(t, f.bus.Events(), expected.bus.Events())
	equal(t, changeTrail(f.log.Events()), changeTrail(expected.log.Events()))
}

// R-68TR-8ZU3
func TestMergeRowsCarryTheirPiecesCode(t *testing.T) {
	f := setup(t)
	f.sibling(&sibling{businesses: map[string]map[string]any{id(1): business(1), id(2): business(2), id(3): business(3)}}, "candidates")
	f.start()
	k := f.create("mail", "email")
	for n := range 3 {
		f.ok("add_member", MemberArgs{k.ID, id(n + 1)})
	}
	f.ok("deliver", PieceArgs{memberRow(t, f, k.ID, id(1)).Pieces[0].Piece.ID})
	f.ok("reject", RejectArgs{k.ID, id(2), "why"})
	limit, codes := 2, map[string]bool{}
	for _, channel := range []string{"mail", "email"} {
		args := MergeArgs{Campaign: k.ID, Channel: channel, All: true, Limit: &limit}
		for {
			list := decode[MergeList](t, f.ok("merge_list", args))
			for _, row := range list.Rows {
				equal(t, row.Values.TrackingCode, pieceRow(t, f, row.Piece).Piece.Token)
				codes[row.Values.TrackingCode] = true
			}
			if list.Next == nil {
				break
			}
			args.Page = list.Next
		}
	}
	equal(t, len(codes), 6)
}

// R-67LU-V83E
func TestEngagementVisitsCarryTheirPage(t *testing.T) {
	f := setup(t)
	f.start()
	piece := f.pieceID(f.campaignAt(homepage), id(1))
	told := []string{"/schedule/", "", "/#youtube", " /A?b=<c>&d=\u00e9 "}
	for _, page := range told {
		f.visit(piece.Token, store.VisitInput{Page: page})
	}
	limit, got := 3, []string{}
	args := EngagementArgs{Piece: piece.ID, Limit: &limit}
	for {
		e := decode[Engagement](t, f.ok("engagement", args))
		for _, v := range *e.Visits {
			got = append(got, v.Page)
		}
		if e.Next == nil {
			break
		}
		args.Page = e.Next
	}
	slices.Reverse(got)
	equal(t, got, told)
}

func changeTrail(in []telemetry.Event) []telemetry.Event {
	out := []telemetry.Event{}
	for _, e := range in {
		if e.Name == trail.EventMemberAdded || e.Name == trail.EventMemberRejected || e.Name == trail.EventPieceDelivered {
			out = append(out, e)
		}
	}
	return out
}

// R-3LH1-PQBU R-3MOY-3I2J
func TestAllPagingForms(t *testing.T) {
	f := setup(t)
	f.start()
	k := f.create("mail")
	f.d.SetFailing(true)
	for _, name := range []string{"campaigns", "campaign", "merge_list", "engagement"} {
		args := map[string]any{"limit": paging.MaxLimit + 1, "page": "bad"}
		if name == "campaign" || name == "merge_list" {
			args["campaign"] = k.ID
		}
		if name == "merge_list" {
			args["channel"] = "mail"
		}
		_, e := paging.Window(new(paging.MaxLimit + 1))
		f.refuse(name, args, "", e.Error())
		args["limit"] = 1
		f.refuse(name, args, "", paging.BadPage)
	}
	other := (paging.Token{Tool: "campaign"}).Encode("time", "id")
	f.refuse("merge_list", MergeArgs{Campaign: k.ID, Channel: "mail", Page: &other}, "", paging.BadPage)
	wrong := (paging.Token{Tool: "engagement"}).Encode("time", "id")
	f.refuse("engagement", EngagementArgs{Page: &wrong}, "", paging.BadPage)
	f.d.SetFailing(false)
	for _, args := range []map[string]any{{"page": nil, "limit": nil}, {"page": ""}, {}} {
		equal(t, len(decode[CampaignList](t, f.ok("campaigns", args)).Campaigns), 1)
	}
	f.ok("campaign", map[string]any{"campaign": k.ID, "page": nil, "limit": nil})
	for _, args := range []map[string]any{{"campaign": k.ID, "candidate": id(1), "page": nil, "limit": nil}, {"campaign": k.ID, "candidate": id(1), "page": ""}} {
		f.refuse("engagement", args, RefusalNotFound, RefuseNotFound)
	}
}

// R-3P4Q-V1JX
func TestThirtyCampaignsOrderedWithCounts(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1)}}
	f.sibling(s, "candidates")
	f.start()
	campaigns := []Campaign{}
	for n := range 30 {
		*f.at = fixtureTime().Add(time.Duration(n%3) * time.Second)
		campaigns = append(campaigns, f.create("mail"))
	}
	a := decode[AddedMember](t, f.ok("add_member", MemberArgs{campaigns[0].ID, id(1)}))
	f.ok("deliver", PieceArgs{a.Member.Pieces[0].ID})
	p := pieceRow(t, f, a.Member.Pieces[0].ID).Piece
	if _, e := f.cfg.Store.Visit(context.Background(), p.Token, store.VisitInput{}); e != nil {
		t.Fatal(e)
	}
	dead := f.create("mail")
	f.ok("delete_campaign", DeleteArgs{dead.ID})
	sort.Slice(campaigns, func(i, j int) bool {
		a, b := campaigns[i], campaigns[j]
		if a.Created != b.Created {
			return a.Created > b.Created
		}
		return a.ID > b.ID
	})
	want := []CampaignSummary{}
	for _, c := range campaigns {
		n := Counts{}
		if c.ID == a.Member.Campaign {
			n = Counts{1, 1, 1}
		}
		want = append(want, CampaignSummary{c.ID, c.Name, c.Channels, c.Created, n.Members, n.Delivered, n.Opened})
	}
	page := decode[CampaignList](t, f.ok("campaigns", CampaignsArgs{}))
	equal(t, page.Campaigns, want[:paging.DefaultLimit])
	if page.Next == nil {
		t.Fatal("missing next")
	}
	var created, id string
	if e := (paging.Token{Tool: "campaigns"}).Decode(*page.Next, &created, &id); e != nil {
		t.Fatal(e)
	}
	equal(t, []string{created, id}, []string{want[paging.DefaultLimit-1].Created, want[paging.DefaultLimit-1].ID})
	equal(t, decode[CampaignList](t, f.ok("campaigns", CampaignsArgs{Page: page.Next})), CampaignList{Campaigns: want[paging.DefaultLimit:]})
}

// R-T8HU-IF57 R-XGJJ-X7TF R-XIZC-ORAT
func TestBusinessEligibilityMergedAndProspectListOrder(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{}}
	for n, key := range []string{"street", "city", "state", "zip"} {
		b := business(n + 1)
		b[key] = ""
		s.businesses[id(n+1)] = b
	}
	white := business(5)
	for _, key := range []string{"street", "city", "state", "zip", "email"} {
		white[key] = " "
	}
	s.businesses[id(5)] = white
	merged := business(6)
	merged["status"] = "merged"
	merged["merged_into"] = id(9)
	merged["id"] = id(9)
	merged["email"] = ""
	s.businesses[id(6)] = merged
	f.sibling(s, "candidates")
	f.start()
	k := f.create("mail", "email")
	for n := 1; n <= 4; n++ {
		a := decode[AddedMember](t, f.ok("add_member", MemberArgs{k.ID, id(n)}))
		equal(t, a.Skipped, []Skip{{"mail", SkipNoAddress}})
		equal(t, len(a.Member.Pieces), 1)
		equal(t, a.Member.Pieces[0].Channel, "email")
	}
	a := decode[AddedMember](t, f.ok("add_member", MemberArgs{k.ID, id(5)}))
	equal(t, len(a.Member.Pieces), 2)
	equal(t, len(a.Skipped), 0)
	a = decode[AddedMember](t, f.ok("add_member", MemberArgs{k.ID, id(6)}))
	equal(t, a.Member.Candidate, id(6))
	equal(t, a.Skipped, []Skip{{"email", SkipNoEmail}})
	equal(t, a.Member.Pieces[0].Channel, "mail")
	prospectList := "pl_1111111111111111"
	second := "pl_2222222222222222"
	k2 := f.create("mail", "email")
	b1, b2, b3 := business(1), business(2), business(3)
	b2["email"] = ""
	s.mu.Lock()
	s.members = []map[string]any{{"candidate": b3, "excluded": false}, {"candidate": b2, "excluded": false}, {"candidate": b1, "excluded": false}}
	s.mu.Unlock()
	out := decode[ProspectListAdd](t, f.ok("add_prospect_list", ProspectListArgs{k2.ID, prospectList}))
	equal(t, len(out.Added), 3)
	for i, a := range out.Added {
		equal(t, a.Member.Candidate, id(3-i))
		equal(t, a.Member.ProspectList, prospectList)
	}
	equal(t, out.Added[1].Skipped, []Skip{{"email", SkipNoEmail}})
	original := out.Added[1].Member
	s.mu.Lock()
	s.members = []map[string]any{{"candidate": b3, "excluded": true}, {"candidate": b2, "excluded": false}, {"candidate": b1, "excluded": false}}
	s.mu.Unlock()
	out = decode[ProspectListAdd](t, f.ok("add_prospect_list", ProspectListArgs{k2.ID, second}))
	equal(t, out, ProspectListAdd{Added: []AddedMember{}, Present: 2, Excluded: 1})
	equal(t, decode[AddedMember](t, f.ok("add_member", MemberArgs{k2.ID, id(2)})), AddedMember{Member: original, Skipped: []Skip{}})
}

// R-WOHV-4HRG R-TI91-KL2R
func TestEditValuesAndDeletedDependents(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1)}}
	f.sibling(s, "candidates")
	f.start()
	k := f.create("mail")
	name, destination := "new name", "https://michaelgreenly.dev/changed"
	edited := decode[CampaignChange](t, f.ok("edit_campaign", EditArgs{Campaign: k.ID, Name: &name, Destination: &destination}))
	k.Name = name
	k.Destination = destination
	equal(t, edited, CampaignChange{k, true})
	equal(t, decode[CampaignChange](t, f.ok("edit_campaign", EditArgs{Campaign: k.ID, Name: &name, Destination: &destination})), CampaignChange{k, false})
	equal(t, decode[CampaignChange](t, f.ok("edit_campaign", map[string]any{"campaign": k.ID, "name": nil, "description": nil, "destination": nil})), CampaignChange{k, false})
	if _, err := f.call("edit_campaign", map[string]any{"campaign": k.ID, "channels": []string{"email"}}); err == "" {
		t.Fatal("channels edit accepted")
	}
	a := decode[AddedMember](t, f.ok("add_member", MemberArgs{k.ID, id(1)}))
	f.ok("delete_campaign", DeleteArgs{k.ID})
	for _, name := range []string{"drop", "deliver"} {
		f.refuse(name, PieceArgs{a.Member.Pieces[0].ID}, RefusalNotFound, RefuseNotFound)
	}
	f.refuse("engagement", EngagementArgs{Piece: a.Member.Pieces[0].ID}, RefusalNotFound, RefuseNotFound)
	f.refuse("engagement", EngagementArgs{Campaign: k.ID, Candidate: id(1)}, RefusalNotFound, RefuseNotFound)
	f.refuse("add_member", MemberArgs{k.ID, id(1)}, RefusalNotFound, RefuseNotFound)
	f.refuse("merge_list", MergeArgs{Campaign: k.ID, Channel: "mail"}, RefusalNotFound, RefuseNotFound)
}

// R-WULD-1CGX
func TestSiblingIsolationAndArtifactOrder(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1), id(2): business(2)}}
	art := &sibling{artifact: "file-id"}
	f.sibling(s, "candidates")
	f.sibling(art, "artifacts")
	f.start()
	k := f.create("mail", "email")
	a := decode[AddedMember](t, f.ok("add_member", MemberArgs{k.ID, id(1)}))
	b := decode[AddedMember](t, f.ok("add_member", MemberArgs{k.ID, id(2)}))
	empty := f.create("mail")
	cn, an := len(s.calls()), len(art.calls())
	cases := []struct {
		name string
		args any
	}{{"campaigns", CampaignsArgs{}}, {"campaign", CampaignArgs{Campaign: k.ID}}, {"create_campaign", CreateArgs{Name: "another", Channels: []string{"mail"}, Destination: "https://michaelgreenly.dev/"}}, {"edit_campaign", EditArgs{Campaign: k.ID}}, {"delete_campaign", DeleteArgs{empty.ID}}, {"reject", RejectArgs{k.ID, id(1), "why"}}, {"drop", PieceArgs{a.Member.Pieces[0].ID}}, {"deliver", PieceArgs{b.Member.Pieces[0].ID}}, {"send_email", SendEmailArgs{b.Member.Pieces[1].ID, recipient, "subject", "body"}}, {"unsubscribed", UnsubscribedArgs{}}, {"deliver_channel", ChannelArgs{k.ID, "email"}}, {"remove_material", RemoveArgs{k.ID, "path"}}, {"engagement", EngagementArgs{Campaign: k.ID, Candidate: id(1)}}, {"tracking_ids", TrackingIDsArgs{Campaign: k.ID}}, {"tracking_id", TrackingIDArgs{a.Member.Pieces[0].TrackingID}}, {"tracking_visits", TrackingListArgs{TrackingID: a.Member.Pieces[0].TrackingID}}, {"tracking_calls", TrackingListArgs{TrackingID: a.Member.Pieces[0].TrackingID}}, {"unknown_codes", UnknownCodesArgs{}}, {"create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{{Label: "ad"}}}}, {"edit_tracking_id", EditTrackingIDArgs{TrackingID: a.Member.Pieces[0].TrackingID}}}
	for _, c := range cases {
		f.ok(c.name, c.args)
		equal(t, len(s.calls()), cn)
		equal(t, len(art.calls()), an)
	}
	path := "folder/item.pdf"
	equal(t, decode[MaterialChange](t, f.ok("add_material", MaterialArgs{k.ID, path, "label"})), MaterialChange{Material{path, "label", "file-id", timeText(fixtureTime()), testCaller.UserID, testCaller.Email}, true})
	equal(t, len(s.calls()), cn)
	got := art.calls()[an:]
	want := []siblingCall{{Method: "HEAD", Path: "/files/" + path, User: testCaller.UserID, Email: testCaller.Email}, {Method: "POST", Path: "/mcp", Tool: "show", Args: map[string]string{"path": path}, User: testCaller.UserID, Email: testCaller.Email}}
	equal(t, got, want)
	for _, c := range s.calls() {
		equal(t, c.User, testCaller.UserID)
		equal(t, c.Email, testCaller.Email)
	}
}

// R-XNUY-7U9L R-XQAQ-ZDQZ
func TestProspectListAndBatchMatchTrailHelpers(t *testing.T) {
	f := setup(t)
	s := &sibling{}
	for _, n := range []int{3, 1, 2} {
		s.members = append(s.members, map[string]any{"candidate": business(n), "excluded": false})
	}
	f.sibling(s, "candidates")
	f.start()
	k := f.create("mail")
	prospectList := "pl_1111111111111111"
	added := decode[ProspectListAdd](t, f.ok("add_prospect_list", ProspectListArgs{k.ID, prospectList}))
	batch := decode[Delivered](t, f.ok("deliver_channel", ChannelArgs{k.ID, "mail"}))
	equal(t, len(batch.Pieces), 3)
	expected := setup(t)
	ctx := identity.NewContext(context.Background(), testCaller)
	ctx = events.NewContext(ctx, events.Cause{ID: "evt_8c3f1a6e2d9b4075", Depth: 1})
	for _, a := range added.Added {
		trail.MemberAdded(ctx, expected.cfg.Telemetry, expected.cfg.Events, k.ID, a.Member.Candidate, prospectList)
	}
	for _, p := range batch.Pieces {
		trail.PieceDelivered(ctx, expected.cfg.Telemetry, expected.cfg.Events, p.Campaign, p.Candidate, p.ID, p.Channel, p.How)
	}
	f.flush()
	expected.flush()
	equal(t, f.bus.Events(), expected.bus.Events())
	equal(t, changeTrail(f.log.Events()), changeTrail(expected.log.Events()))
	equal(t, len(s.calls()), 1)
	equal(t, s.calls()[0].Args, map[string]string{"prospect_list": prospectList})
}
