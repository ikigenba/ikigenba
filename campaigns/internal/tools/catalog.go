package tools

import (
	"strings"
	"sync/atomic"

	"github.com/ikigenba/ikigenba/appkit/artifacts"
	"github.com/ikigenba/ikigenba/appkit/candidates"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/campaigns/internal/checks"
	"github.com/ikigenba/ikigenba/campaigns/internal/email"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

// Config supplies the tool dependencies.
type Config struct {
	Store                          *store.Store
	Telemetry                      *telemetry.Writer
	Events                         *events.Emitter
	Candidates                     *candidates.Client
	Artifacts                      *artifacts.Client
	LinkPrefix, DefaultDestination string
	Pages                          *checks.Checker
	Email                          *email.Sender
}

// Refusal categories are stable machine words.
const (
	RefusalNotFound    = "not_found"
	RefusalInvalid     = "invalid"
	RefusalUnavailable = "unavailable"
)

// Refusal sentences never contain supplied values.
const (
	RefuseNotFound       string = "The campaign, member, piece or tracking id was not found."
	RefuseNoCandidate    string = "The candidate was not found."
	RefuseNoProspectList string = "The prospect list was not found."
	RefuseNoArtifact     string = "The artifact was not found."
	RefuseInvalid        string = "A supplied value is invalid."
	RefuseState          string = "The record does not permit this change."
	RefuseCandidates     string = "Candidates is unavailable."
	RefuseArtifacts      string = "Artifacts is unavailable."

	RefusePageOutside     string = "The page must be on the homepage's site, and not its tracking page."
	RefusePageUnreachable string = "The page could not be reached."
	RefusePageStatus      string = "The page did not answer with a 200."
	RefusePageRedirect    string = "The page redirects too often, or to an address a link may not lead to."
	RefusePageNotHTML     string = "The page is empty or is not HTML."
	RefuseTooMany         string = "The call takes more ids, pages or merged businesses than one call may."

	RefuseUnsubscribed string = "The address has unsubscribed."
	RefuseDelivered    string = "The piece is already delivered."
	RefuseNotEmail     string = "The piece is not an email piece."
	RefuseDenied       string = "Google does not let campaigns send email."
	RefuseEmail        string = "Google refused this email."
	RefuseGoogle       string = "Google is unavailable, and the email was not sent."
	RefuseMaybeSent    string = "The email may have been sent, and the piece was not marked delivered."
)

// Skip reasons explain why a channel has no piece.
const (
	SkipNoAddress = "no_address"
	SkipNoEmail   = "no_email"
)

// Member addition outcomes are stable machine words.
const (
	ResultAdded   = "added"
	ResultMember  = "member"
	ResultUnknown = "unknown"
)

// Tool descriptions are centralized copy.
const (
	DescribeCampaigns       string = "Lists campaigns."
	DescribeCampaign        string = "Reads a campaign."
	DescribeCreateCampaign  string = "Creates a campaign.\n\nIts links lead to destination, a page of the homepage's site that is checked first, or to the homepage when it is left out."
	DescribeEditCampaign    string = "Edits a campaign.\n\nA new destination is checked first; an empty one is the homepage."
	DescribeDeleteCampaign  string = "Deletes a campaign."
	DescribeAddProspectList string = "Adds a prospect list to a campaign."
	DescribeAddMember       string = "Adds one member to a campaign."
	DescribeAddMembers      string = "Adds chosen members to a campaign."
	DescribeReject          string = "Rejects a member."
	DescribeDrop            string = "Drops a planned piece."
	DescribeDeliver         string = "Marks a piece delivered by hand."
	DescribeDeliverChannel  string = "Marks a channel delivered by hand."
	DescribeAddMaterial     string = "Adds a material reference."
	DescribeRemoveMaterial  string = "Removes a material reference."
	DescribeMergeList       string = "Reads a channel merge list.\n\nEach row carries values.tracking_code, the piece's tracking code, which is written into a link as ?t=<code>."
	DescribeEngagement      string = "Reads recorded engagement."

	DescribeTrackingIDs       string = "Lists tracking ids, newest first.\n\nNarrow by candidate, which finds the businesses merged into it too, by campaign, and by label, every word of which must be there. Each comes with its link, where it leads, and its visits and calls counted."
	DescribeTrackingID        string = "Reads one tracking id."
	DescribeCreateTrackingIDs string = "Creates tracking ids, each with a link of its own.\n\nGive each of up to 100 a candidate, a label or both, and a page of the homepage's site to lead to instead of the homepage if it needs one. At most 5 different pages, each checked first. All are made or none."
	DescribeEditTrackingID    string = "Changes a tracking id's label, page or candidate.\n\nAn empty text takes the value away. The candidate is fixed from the first visit or call, and always for a campaign piece's id. A new page is checked first."
	DescribeTrackingVisits    string = "Lists a tracking id's visits, newest first.\n\nThe page of each is the page the visit landed on, empty where none was told."
	DescribeTrackingCalls     string = "Lists the calls scheduled from a tracking id, newest first."
	DescribeUnknownCodes      string = "Lists the codes visited that match no tracking id, the last seen first."

	DescribeSendEmail    string = "Sends one campaign email, for one email piece, to one address.\n\nCall it only once the owner has approved this very email: its address, subject and body. Approval of another email, or of the campaign, isn't approval of this one. The body is plain text: blank lines part its paragraphs, and a link is written [words](https://...). campaigns adds the unsubscribe line itself. An address that has unsubscribed is refused. A success marks the piece delivered. If the answer says the email may have been sent, ask the owner before sending it again."
	DescribeUnsubscribed string = "Lists the addresses that have unsubscribed, the last added first."
)

// Catalog returns an independent ordered catalog.
func Catalog() []Entry {
	return []Entry{
		{"campaigns", DescribeCampaigns},
		{"campaign", DescribeCampaign},
		{"create_campaign", DescribeCreateCampaign},
		{"edit_campaign", DescribeEditCampaign},
		{"delete_campaign", DescribeDeleteCampaign},
		{"add_prospect_list", DescribeAddProspectList},
		{"add_member", DescribeAddMember},
		{"add_members", DescribeAddMembers},
		{"reject", DescribeReject},
		{"drop", DescribeDrop},
		{"deliver", DescribeDeliver},
		{"deliver_channel", DescribeDeliverChannel},
		{"add_material", DescribeAddMaterial},
		{"remove_material", DescribeRemoveMaterial},
		{"merge_list", DescribeMergeList},
		{"engagement", DescribeEngagement},
		{"tracking_ids", DescribeTrackingIDs},
		{"tracking_id", DescribeTrackingID},
		{"create_tracking_ids", DescribeCreateTrackingIDs},
		{"edit_tracking_id", DescribeEditTrackingID},
		{"tracking_visits", DescribeTrackingVisits},
		{"tracking_calls", DescribeTrackingCalls},
		{"unknown_codes", DescribeUnknownCodes},
		{"send_email", DescribeSendEmail},
		{"unsubscribed", DescribeUnsubscribed},
	}
}

// FirstLine returns the summary of a description.
func FirstLine(description string) string { line, _, _ := strings.Cut(description, "\n"); return line }

// Register installs the tools in catalog order.
func Register(srv *mcp.Server, cfg Config) {
	h := newHandlers(cfg)
	mcp.AddTool(srv, mcp.Tool[CampaignsArgs, CampaignList]{Name: "campaigns", Description: DescribeCampaigns, Effect: mcp.Read, Handler: h.campaigns})
	mcp.AddTool(srv, mcp.Tool[CampaignArgs, CampaignRead]{Name: "campaign", Description: DescribeCampaign, Effect: mcp.Read, Handler: h.campaign})
	mcp.AddTool(srv, mcp.Tool[CreateArgs, Campaign]{Name: "create_campaign", Description: DescribeCreateCampaign, Effect: mcp.Additive, Handler: h.createCampaign})
	mcp.AddTool(srv, mcp.Tool[EditArgs, CampaignChange]{Name: "edit_campaign", Description: DescribeEditCampaign, Effect: mcp.Additive, Handler: h.editCampaign})
	mcp.AddTool(srv, mcp.Tool[DeleteArgs, CampaignChange]{Name: "delete_campaign", Description: DescribeDeleteCampaign, Effect: mcp.Destructive, Handler: h.deleteCampaign})
	mcp.AddTool(srv, mcp.Tool[ProspectListArgs, ProspectListAdd]{Name: "add_prospect_list", Description: DescribeAddProspectList, Effect: mcp.Additive, Handler: h.addProspectList})
	mcp.AddTool(srv, mcp.Tool[MemberArgs, AddedMember]{Name: "add_member", Description: DescribeAddMember, Effect: mcp.Additive, Handler: h.addMember})
	mcp.AddTool(srv, mcp.Tool[MembersArgs, MembersAdd]{Name: "add_members", Description: DescribeAddMembers, Effect: mcp.Additive, Handler: h.addMembers})
	mcp.AddTool(srv, mcp.Tool[RejectArgs, MemberChange]{Name: "reject", Description: DescribeReject, Effect: mcp.Additive, Handler: h.reject})
	mcp.AddTool(srv, mcp.Tool[PieceArgs, PieceChange]{Name: "drop", Description: DescribeDrop, Effect: mcp.Additive, Handler: h.drop})
	mcp.AddTool(srv, mcp.Tool[PieceArgs, PieceChange]{Name: "deliver", Description: DescribeDeliver, Effect: mcp.Additive, Handler: h.deliver})
	mcp.AddTool(srv, mcp.Tool[ChannelArgs, Delivered]{Name: "deliver_channel", Description: DescribeDeliverChannel, Effect: mcp.Additive, Handler: h.deliverChannel})
	mcp.AddTool(srv, mcp.Tool[MaterialArgs, MaterialChange]{Name: "add_material", Description: DescribeAddMaterial, Effect: mcp.Additive, Handler: h.addMaterial})
	mcp.AddTool(srv, mcp.Tool[RemoveArgs, Removed]{Name: "remove_material", Description: DescribeRemoveMaterial, Effect: mcp.Destructive, Handler: h.removeMaterial})
	mcp.AddTool(srv, mcp.Tool[MergeArgs, MergeList]{Name: "merge_list", Description: DescribeMergeList, Effect: mcp.Read, Handler: h.mergeList})
	mcp.AddTool(srv, mcp.Tool[EngagementArgs, Engagement]{Name: "engagement", Description: DescribeEngagement, Effect: mcp.Read, Handler: h.engagement})
	mcp.AddTool(srv, mcp.Tool[TrackingIDsArgs, TrackingIDList]{Name: "tracking_ids", Description: DescribeTrackingIDs, Effect: mcp.Read, Handler: h.trackingIDs})
	mcp.AddTool(srv, mcp.Tool[TrackingIDArgs, TrackingID]{Name: "tracking_id", Description: DescribeTrackingID, Effect: mcp.Read, Handler: h.trackingID})
	mcp.AddTool(srv, mcp.Tool[CreateTrackingIDsArgs, TrackingIDsMade]{Name: "create_tracking_ids", Description: DescribeCreateTrackingIDs, Effect: mcp.Additive, Handler: h.createTrackingIDs})
	mcp.AddTool(srv, mcp.Tool[EditTrackingIDArgs, TrackingIDChange]{Name: "edit_tracking_id", Description: DescribeEditTrackingID, Effect: mcp.Additive, Handler: h.editTrackingID})
	mcp.AddTool(srv, mcp.Tool[TrackingListArgs, TrackingVisits]{Name: "tracking_visits", Description: DescribeTrackingVisits, Effect: mcp.Read, Handler: h.trackingVisits})
	mcp.AddTool(srv, mcp.Tool[TrackingListArgs, TrackingCalls]{Name: "tracking_calls", Description: DescribeTrackingCalls, Effect: mcp.Read, Handler: h.trackingCalls})
	mcp.AddTool(srv, mcp.Tool[UnknownCodesArgs, UnknownCodes]{Name: "unknown_codes", Description: DescribeUnknownCodes, Effect: mcp.Read, Handler: h.unknownCodes})
	mcp.AddTool(srv, mcp.Tool[SendEmailArgs, PieceChange]{Name: "send_email", Description: DescribeSendEmail, Effect: mcp.Destructive, Handler: h.sendEmail})
	mcp.AddTool(srv, mcp.Tool[UnsubscribedArgs, UnsubscribedList]{Name: "unsubscribed", Description: DescribeUnsubscribed, Effect: mcp.Read, Handler: h.unsubscribed})
}

type handlers struct {
	Config
	sending chan struct{} // full while an email is sent, so they go one at a time
	latest  *atomic.Pointer[unmarked]
}

func newHandlers(cfg Config) handlers {
	h := handlers{cfg, make(chan struct{}, 1), &atomic.Pointer[unmarked]{}}
	h.latest.Store(&unmarked{})
	return h
}
