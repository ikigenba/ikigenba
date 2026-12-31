package tools

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
)

func encoded(t *testing.T, v any) string {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

// R-ZP0X-62R9
func TestTrackingArgumentShapes(t *testing.T) {
	limit := 7
	word := func(s string) *string { return &s }
	for _, c := range []struct {
		args any
		want string
	}{
		{TrackingIDsArgs{"a", "b", "c", word("d"), &limit}, `{"candidate":"a","campaign":"b","label":"c","page":"d","limit":7}`},
		{TrackingIDArgs{"a"}, `{"tracking_id":"a"}`},
		{CreateTrackingIDsArgs{[]NewTrackingID{{"a", "b", "c"}}}, `{"tracking_ids":[{"candidate":"a","label":"b","page":"c"}]}`},
		{EditTrackingIDArgs{"a", word("b"), word("c"), word("d")}, `{"tracking_id":"a","candidate":"b","label":"c","page":"d"}`},
		{TrackingListArgs{"a", word("b"), &limit}, `{"tracking_id":"a","page":"b","limit":7}`},
		{UnknownCodesArgs{word("a"), &limit}, `{"page":"a","limit":7}`},
	} {
		equal(t, encoded(t, c.args), c.want)
	}
	f := setup(t)
	f.start()
	list, e := f.client.ListTools(context.Background(), testCaller)
	if e != nil {
		t.Fatal(e)
	}
	schemaCases(t, list)
	var schema struct {
		Properties map[string]struct {
			Type  string
			Items struct {
				Properties json.RawMessage
				Required   []string
			}
		}
	}
	if e = json.Unmarshal(list[18].InputSchema, &schema); e != nil {
		t.Fatal(e)
	}
	made := schema.Properties["tracking_ids"]
	equal(t, made.Type, "array")
	equal(t, objectKeys(t, made.Items.Properties), []string{"candidate", "label", "page"})
	equal(t, len(made.Items.Required), 0)
}

var trackingKeys = []string{"id", "code", "link", "candidate", "label", "page", "leads_to", "page_failing", "page_reason", "page_checked", "campaign", "piece", "channel", "campaign_deleted", "created", "created_by", "created_email", "visits", "first", "last", "calls", "cancelled"}

// R-ZQ8T-JUHY
func TestTrackingResultShapes(t *testing.T) {
	outputValue(t, TrackingID{}, trackingKeys)
	equal(t, encoded(t, TrackingID{"1", "2", "3", "4", "5", "6", "7", true, "8", "9", "10", "11", "12", true, "13", "14", "15", 16, "17", "18", 19, 20}),
		`{"id":"1","code":"2","link":"3","candidate":"4","label":"5","page":"6","leads_to":"7","page_failing":true,"page_reason":"8","page_checked":"9","campaign":"10","piece":"11","channel":"12","campaign_deleted":true,"created":"13","created_by":"14","created_email":"15","visits":16,"first":"17","last":"18","calls":19,"cancelled":20}`)
	for _, rows := range [][]TrackingID{nil, {}} {
		equal(t, string(outputValue(t, TrackingIDList{rows, nil}, []string{"tracking_ids"})["tracking_ids"]), "[]")
		equal(t, string(outputValue(t, TrackingIDsMade{rows}, []string{"tracking_ids"})["tracking_ids"]), "[]")
	}
	equal(t, objectKeys(t, outputValue(t, TrackingIDChange{TrackingID{}, true}, []string{"tracking_id", "changed"})["tracking_id"]), trackingKeys)
	for _, rows := range [][]Visit{nil, {}} {
		equal(t, string(outputValue(t, TrackingVisits{rows, nil}, []string{"visits"})["visits"]), "[]")
	}
	outputValue(t, Call{}, []string{"call", "start", "confirmed", "cancelled"})
	equal(t, encoded(t, Call{"1", "2", "3", "4"}), `{"call":"1","start":"2","confirmed":"3","cancelled":"4"}`)
	for _, rows := range [][]Call{nil, {}} {
		equal(t, string(outputValue(t, TrackingCalls{rows, nil}, []string{"calls"})["calls"]), "[]")
	}
	outputValue(t, UnknownCode{}, []string{"code", "cut", "first", "last", "count", "user_agent", "referrer", "address"})
	equal(t, encoded(t, UnknownCode{"1", true, "2", "3", 4, "5", "6", "7"}), `{"code":"1","cut":true,"first":"2","last":"3","count":4,"user_agent":"5","referrer":"6","address":"7"}`)
	for _, rows := range [][]UnknownCode{nil, {}} {
		equal(t, string(outputValue(t, UnknownCodes{rows, nil}, []string{"codes"})["codes"]), "[]")
	}
}

type derivation struct {
	name string
	add  func(*mcp.Server)
}

// derived registers a tool of the declared types alone, so that appkit derives their schemas.
func derived[A, R any](name string) derivation {
	return derivation{name, func(srv *mcp.Server) {
		mcp.AddTool(srv, mcp.Tool[A, R]{Name: name, Description: DescribeTrackingID, Effect: mcp.Read, Handler: func(context.Context, identity.Caller, A) (R, error) {
			var zero R
			return zero, nil
		}})
	}}
}

// R-ZRGP-XM8N R-K828-XVYS
func TestTrackingRegisteredTypes(t *testing.T) {
	f := setup(t)
	f.start()
	list, e := f.client.ListTools(context.Background(), testCaller)
	if e != nil {
		t.Fatal(e)
	}
	equal(t, list[15].Name, "engagement")
	want := []derivation{
		derived[TrackingIDsArgs, TrackingIDList]("tracking_ids"),
		derived[TrackingIDArgs, TrackingID]("tracking_id"),
		derived[CreateTrackingIDsArgs, TrackingIDsMade]("create_tracking_ids"),
		derived[EditTrackingIDArgs, TrackingIDChange]("edit_tracking_id"),
		derived[TrackingListArgs, TrackingVisits]("tracking_visits"),
		derived[TrackingListArgs, TrackingCalls]("tracking_calls"),
		derived[UnknownCodesArgs, UnknownCodes]("unknown_codes"),
		derived[SendEmailArgs, PieceChange]("send_email"),
		derived[UnsubscribedArgs, UnsubscribedList]("unsubscribed"),
	}
	srv := mcp.NewServer(mcp.ServerConfig{Name: "sample", Telemetry: f.cfg.Telemetry})
	for _, d := range want {
		d.add(srv)
	}
	hs := httptest.NewServer(events.Middleware(identity.Require(srv)))
	defer hs.Close()
	sample, e := mcp.NewClient(mcp.ClientConfig{Endpoint: hs.URL}).ListTools(context.Background(), testCaller)
	if e != nil {
		t.Fatal(e)
	}
	equal(t, len(list), 16+len(want))
	for i, d := range want {
		got := list[16+i]
		equal(t, got.Name, d.name)
		equal(t, string(got.InputSchema), string(sample[i].InputSchema))
		equal(t, string(got.OutputSchema), string(sample[i].OutputSchema))
	}
	// Each success and refusal below also passes call's check of the one text block and its structured content.
	made := decode[TrackingIDsMade](t, f.ok("create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{{Label: "ad"}}}))
	id := made.TrackingIDs[0].ID
	for _, c := range []struct {
		name string
		args any
	}{{"tracking_ids", TrackingIDsArgs{}}, {"tracking_id", TrackingIDArgs{id}}, {"edit_tracking_id", EditTrackingIDArgs{TrackingID: id}}, {"tracking_visits", TrackingListArgs{TrackingID: id}}, {"tracking_calls", TrackingListArgs{TrackingID: id}}, {"unknown_codes", UnknownCodesArgs{}}, {"send_email", SendEmailArgs{f.emailPiece().ID, recipient, "subject", "body"}}, {"unsubscribed", UnsubscribedArgs{}}} {
		f.ok(c.name, c.args)
	}
	f.refuse("tracking_id", TrackingIDArgs{"bad"}, RefusalNotFound, RefuseNotFound)
	f.refuse("send_email", SendEmailArgs{"bad", recipient, "subject", "body"}, RefusalNotFound, RefuseNotFound)
	f.refuse("create_tracking_ids", CreateTrackingIDsArgs{[]NewTrackingID{}}, RefusalInvalid, RefuseInvalid)
}
