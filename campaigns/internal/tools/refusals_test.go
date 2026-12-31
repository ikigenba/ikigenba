package tools

import (
	"testing"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

// R-WN9Y-QQ0R R-03NP-RBNL
func TestCreateCampaignDestination(t *testing.T) {
	f := setup(t)
	f.start()
	args := CreateArgs{Name: "fixture", Channels: []string{"mail"}}
	f.site.set(homepage, siteAnswer{failed: true})
	absent := decode[Campaign](t, f.ok("create_campaign", map[string]any{"name": "fixture", "channels": []string{"mail"}}))
	empty := decode[Campaign](t, f.ok("create_campaign", args))
	equal(t, []string{absent.Destination, empty.Destination}, []string{homepage, homepage})
	equal(t, len(f.site.take()), 0)
	args.Destination = homepage + "landing/"
	made, again := decode[Campaign](t, f.ok("create_campaign", args)), decode[Campaign](t, f.ok("create_campaign", args))
	if made.ID == again.ID {
		t.Fatal("two calls made one campaign")
	}
	equal(t, made.Destination, args.Destination)
	equal(t, f.site.take(), []string{args.Destination, args.Destination})
	before := f.records()
	for _, c := range []CreateArgs{{Name: " ", Channels: []string{"mail"}}, {Name: "x", Channels: []string{}}, {Name: "x", Channels: []string{"mail", "mail"}}, {Name: "x", Channels: []string{"sms"}}} {
		for _, destination := range []string{args.Destination, homepage + "c/"} {
			c.Destination = destination
			f.refuse("create_campaign", c, RefusalInvalid, RefuseInvalid)
		}
	}
	equal(t, len(f.site.take()), 0)
	for _, b := range f.badPages() {
		args.Destination = b.page
		f.refuse("create_campaign", args, RefusalInvalid, b.text)
		equal(t, f.site.take(), b.requests())
	}
	f.unchanged(t, before, "create_campaign")
}

// R-WOHV-4HRG R-03NP-RBNL
func TestEditCampaignDestination(t *testing.T) {
	f := setup(t)
	f.start()
	k := f.create("mail")
	f.site.take()
	blank, name, empty, next, outside := " ", "new", "", homepage+"next/", "https://example.test/"
	before := f.records()
	for _, b := range f.badPages() {
		f.refuse("edit_campaign", EditArgs{Campaign: k.ID, Name: &name, Destination: &b.page}, RefusalInvalid, b.text)
		equal(t, f.site.take(), b.requests())
		f.refuse("edit_campaign", EditArgs{Campaign: "bad", Name: &blank, Destination: &b.page}, RefusalInvalid, RefuseInvalid)
		for _, campaign := range []string{"bad", "camp_ffffffffffffffff"} {
			f.refuse("edit_campaign", EditArgs{Campaign: campaign, Destination: &b.page}, RefusalNotFound, RefuseNotFound)
		}
		equal(t, len(f.site.take()), 0)
	}
	f.unchanged(t, before, "edit_campaign")
	equal(t, decode[CampaignChange](t, f.ok("edit_campaign", EditArgs{Campaign: k.ID, Name: &k.Name, Description: &k.Description, Destination: &k.Destination})), CampaignChange{k, false})
	equal(t, len(f.site.take()), 0)
	f.unchanged(t, before, "edit_campaign")
	k.Destination = next
	equal(t, decode[CampaignChange](t, f.ok("edit_campaign", EditArgs{Campaign: k.ID, Destination: &next})), CampaignChange{k, true})
	equal(t, f.site.take(), []string{next})
	f.site.set(homepage, siteAnswer{failed: true})
	k.Destination = homepage
	equal(t, decode[CampaignChange](t, f.ok("edit_campaign", EditArgs{Campaign: k.ID, Destination: &empty})), CampaignChange{k, true})
	equal(t, decode[CampaignChange](t, f.ok("edit_campaign", EditArgs{Campaign: k.ID, Destination: &empty})), CampaignChange{k, false})
	// One an earlier release accepted is still the one held.
	old := f.campaignAt(outside)
	equal(t, decode[CampaignChange](t, f.ok("edit_campaign", EditArgs{Campaign: old.ID, Name: &name, Destination: &outside})).Changed, true)
	equal(t, len(f.site.take()), 0)
}

// R-NP0N-NGVK R-JDKR-DMFF R-JESN-RE64
func TestRefusalsOfEveryToolChangeNothing(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1), id(2): business(2)}}
	art := &sibling{artifact: "file-id"}
	f.sibling(s, "candidates")
	f.sibling(art, "artifacts")
	f.start()
	k := f.create("mail")
	kept := decode[AddedMember](t, f.ok("add_member", MemberArgs{k.ID, id(1)})).Member.Pieces[0]
	planned := decode[AddedMember](t, f.ok("add_member", MemberArgs{k.ID, id(2)})).Member.Pieces[0]
	f.ok("deliver", PieceArgs{kept.ID})
	list := "pl_1111111111111111"
	f.flush()
	told, traced := len(f.bus.Events()), len(changeTrail(f.log.Events()))
	nothing, away, other := "", homepage+"c/", id(1)
	before := f.records()
	for _, c := range []struct {
		name       string
		args       any
		word, text string
	}{
		{"campaign", CampaignArgs{Campaign: "bad"}, RefusalNotFound, RefuseNotFound},
		{"create_campaign", CreateArgs{Name: "x", Channels: []string{"mail"}, Destination: away}, RefusalInvalid, RefusePageOutside},
		{"edit_campaign", EditArgs{Campaign: k.ID, Name: &nothing}, RefusalInvalid, RefuseInvalid},
		{"delete_campaign", DeleteArgs{k.ID}, RefusalInvalid, RefuseState},
		{"add_prospect_list", ProspectListArgs{k.ID, "bad"}, RefusalNotFound, RefuseNoProspectList},
		{"add_member", MemberArgs{k.ID, id(8)}, RefusalNotFound, RefuseNoCandidate},
		{"add_members", MembersArgs{"bad", []string{id(1)}}, RefusalNotFound, RefuseNotFound},
		{"reject", RejectArgs{k.ID, id(1), " "}, RefusalInvalid, RefuseInvalid},
		{"drop", PieceArgs{kept.ID}, RefusalInvalid, RefuseState},
		{"deliver", PieceArgs{"bad"}, RefusalNotFound, RefuseNotFound},
		{"deliver_channel", ChannelArgs{k.ID, "email"}, RefusalInvalid, RefuseInvalid},
		{"add_material", MaterialArgs{k.ID, "path", " "}, RefusalInvalid, RefuseInvalid},
		{"remove_material", RemoveArgs{k.ID, ""}, RefusalInvalid, RefuseInvalid},
		{"merge_list", MergeArgs{Campaign: k.ID, Channel: "email"}, RefusalInvalid, RefuseInvalid},
		{"engagement", EngagementArgs{}, RefusalInvalid, RefuseInvalid},
		{"tracking_ids", TrackingIDsArgs{Candidate: "bad"}, RefusalNotFound, RefuseNoCandidate},
		{"tracking_id", TrackingIDArgs{"bad"}, RefusalNotFound, RefuseNotFound},
		{"create_tracking_ids", CreateTrackingIDsArgs{make([]NewTrackingID, store.MaxCreate+1)}, RefusalInvalid, RefuseTooMany},
		{"edit_tracking_id", EditTrackingIDArgs{TrackingID: planned.TrackingID, Candidate: &other}, RefusalInvalid, RefuseState},
		{"tracking_visits", TrackingListArgs{TrackingID: "bad"}, RefusalNotFound, RefuseNotFound},
		{"tracking_calls", TrackingListArgs{TrackingID: "bad"}, RefusalNotFound, RefuseNotFound},
		{"send_email", SendEmailArgs{kept.ID, recipient, "subject", "body"}, RefusalInvalid, RefuseNotEmail},
	} {
		f.refuse(c.name, c.args, c.word, c.text)
		f.unchanged(t, before, c.name)
	}
	art.mu.Lock()
	art.head = 404
	art.mu.Unlock()
	f.refuse("add_material", MaterialArgs{k.ID, "path", "label"}, RefusalNotFound, RefuseNoArtifact)
	art.mu.Lock()
	art.head = 503
	art.mu.Unlock()
	f.refuse("add_material", MaterialArgs{k.ID, "path", "label"}, RefusalUnavailable, RefuseArtifacts)
	s.mu.Lock()
	s.failure = "unavailable: failed"
	s.mu.Unlock()
	for name, args := range map[string]any{"add_member": MemberArgs{k.ID, id(8)}, "add_members": MembersArgs{k.ID, []string{id(8)}}, "add_prospect_list": ProspectListArgs{k.ID, list}, "merge_list": MergeArgs{Campaign: k.ID, Channel: "mail"}} {
		f.refuse(name, args, RefusalUnavailable, RefuseCandidates)
	}
	f.unchanged(t, before, "a failing sibling")

	calls := map[string]any{
		"campaigns": CampaignsArgs{}, "campaign": CampaignArgs{Campaign: k.ID}, "create_campaign": CreateArgs{Name: "x", Channels: []string{"mail"}},
		"edit_campaign": EditArgs{Campaign: k.ID}, "delete_campaign": DeleteArgs{k.ID}, "add_prospect_list": ProspectListArgs{k.ID, list},
		"add_member": MemberArgs{k.ID, id(1)}, "add_members": MembersArgs{k.ID, []string{id(1)}}, "reject": RejectArgs{k.ID, id(1), "why"},
		"drop": PieceArgs{planned.ID}, "deliver": PieceArgs{planned.ID}, "deliver_channel": ChannelArgs{k.ID, "mail"},
		"add_material": MaterialArgs{k.ID, "path", "label"}, "remove_material": RemoveArgs{k.ID, "path"},
		"merge_list": MergeArgs{Campaign: k.ID, Channel: "mail"}, "engagement": EngagementArgs{Piece: kept.ID},
		"tracking_ids": TrackingIDsArgs{}, "tracking_id": TrackingIDArgs{kept.TrackingID},
		"create_tracking_ids": CreateTrackingIDsArgs{[]NewTrackingID{{Label: "ad"}}}, "edit_tracking_id": EditTrackingIDArgs{TrackingID: kept.TrackingID},
		"tracking_visits": TrackingListArgs{TrackingID: kept.TrackingID}, "tracking_calls": TrackingListArgs{TrackingID: kept.TrackingID}, "unknown_codes": UnknownCodesArgs{},
		"send_email": SendEmailArgs{planned.ID, recipient, "subject", "body"}, "unsubscribed": UnsubscribedArgs{},
	}
	f.d.SetFailing(true)
	for _, entry := range Catalog() {
		args, ok := calls[entry.Name]
		if !ok {
			t.Fatal("no call of", entry.Name)
		}
		f.refuse(entry.Name, args, RefusalUnavailable, store.Unreachable)
	}
	f.refuse("create_campaign", CreateArgs{Name: "x", Channels: []string{"mail"}, Destination: homepage + "x/"}, RefusalUnavailable, store.Unreachable)
	f.refuse("send_email", SendEmailArgs{"bad", recipient, "subject", "body"}, RefusalUnavailable, store.Unreachable)
	f.d.SetFailing(false)
	f.unchanged(t, before, "a failing database")
	f.flush()
	equal(t, len(f.bus.Events()), told)
	equal(t, len(changeTrail(f.log.Events())), traced)
}

// R-JESN-RE64
func TestOtherToolsEmitNothing(t *testing.T) {
	f := setup(t)
	s := &sibling{businesses: map[string]map[string]any{id(1): business(1)}, merged: map[string][]string{id(1): {}}}
	art := &sibling{artifact: "file-id"}
	f.sibling(s, "candidates")
	f.sibling(art, "artifacts")
	f.start()
	k := f.campaignAt(homepage)
	piece := f.pieceID(k, id(1))
	f.visit(piece.Token, store.VisitInput{})
	ad := f.madeID(store.TrackingInput{Candidate: id(1)})
	f.visit(ad.Code, store.VisitInput{})
	if _, _, e := f.cfg.Store.DeliverPiece(t.Context(), store.PieceAction{Piece: piece.ID, UserID: "u_adder"}); e != nil {
		t.Fatal(e)
	}
	if _, _, e := f.cfg.Store.RejectMember(t.Context(), store.Rejection{Campaign: k.ID, Candidate: id(1), Why: "why", UserID: "u_adder"}); e != nil {
		t.Fatal(e)
	}
	gone := f.campaignAt(homepage)
	unsent := f.campaignAt(homepage)
	dropped := f.pieceID(unsent, id(1))
	name := "new"
	for _, c := range []struct {
		name string
		args any
	}{
		{"campaigns", CampaignsArgs{}}, {"campaign", CampaignArgs{Campaign: k.ID}}, {"create_campaign", CreateArgs{Name: "x", Channels: []string{"mail"}}},
		{"edit_campaign", EditArgs{Campaign: k.ID, Name: &name}}, {"delete_campaign", DeleteArgs{gone.ID}}, {"drop", PieceArgs{dropped.ID}},
		{"add_material", MaterialArgs{k.ID, "path", "label"}}, {"remove_material", RemoveArgs{k.ID, "path"}},
		{"merge_list", MergeArgs{Campaign: k.ID, Channel: "mail", All: true}}, {"engagement", EngagementArgs{Piece: piece.ID}}, {"engagement", EngagementArgs{Campaign: k.ID, Candidate: id(1)}},
		{"add_member", MemberArgs{k.ID, id(1)}}, {"add_members", MembersArgs{k.ID, []string{id(1), "bad", id(8)}}}, {"reject", RejectArgs{k.ID, id(1), "again"}},
		{"deliver", PieceArgs{piece.ID}}, {"deliver_channel", ChannelArgs{k.ID, "mail"}},
		{"tracking_ids", TrackingIDsArgs{Candidate: id(1)}}, {"tracking_id", TrackingIDArgs{ad.ID}}, {"tracking_visits", TrackingListArgs{TrackingID: ad.ID}}, {"unsubscribed", UnsubscribedArgs{}},
	} {
		f.ok(c.name, c.args)
	}
	f.flush()
	equal(t, len(f.bus.Events()), 0)
	for _, e := range f.log.Events() {
		switch e.Name {
		case trail.EventMemberAdded, trail.EventMemberRejected, trail.EventPieceDelivered, trail.EventMemberOpened, trail.EventTrackingOpened:
			t.Fatal("recorded", e.Name)
		}
	}
}
