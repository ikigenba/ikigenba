package tools_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// at is an hour in the owner's zone in January 2027, six hours behind UTC.
func at(day, hour int) time.Time { return time.Date(2027, 1, day, hour+6, 0, 0, 0, time.UTC) }

var week = []tools.Day{"monday", "tuesday", "wednesday", "thursday", "friday"}

// R-KOED-NXY4 R-KPMA-1POT
func TestRegisteredTools(t *testing.T) {
	func(func(*mcp.Server, tools.Config)) {}(tools.Register)
	_ = tools.Config(struct {
		Calls    *calls.Engine
		Settings settings.Settings
		Now      func() time.Time
	}{})
	r := newRig(t, morning)
	infos, err := r.client.ListTools(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	type tool struct {
		name, description string
		effect            mcp.Effect
	}
	want := []tool{
		{"list_times", tools.DescribeListTimes, mcp.Read},
		{"open_times", tools.DescribeOpenTimes, mcp.Additive},
		{"close_times", tools.DescribeCloseTimes, mcp.Destructive},
		{"cancel_call", tools.DescribeCancelCall, mcp.Destructive},
	}
	var got []tool
	for _, i := range infos {
		got = append(got, tool{i.Name, i.Description, i.Effect()})
	}
	same(t, got, want)
	for _, text := range []string{
		tools.DescribeListTimes, tools.DescribeOpenTimes, tools.DescribeCloseTimes, tools.DescribeCancelCall,
		tools.ArgFrom, tools.ArgTo, tools.ArgDays, tools.ArgStartHour, tools.ArgEndHour, tools.ArgCall,
	} {
		if text == "" {
			t.Fatal("an empty description")
		}
	}
}

// R-KQU6-FHFI
func TestRefusalWords(t *testing.T) {
	same(t, []string{tools.RefusalNotOwner, tools.RefusalInvalid, tools.RefusalNotFound, tools.RefusalUnavailable},
		[]string{"not_owner", "invalid", "not_found", "unavailable"})
	for _, text := range []string{tools.RefuseNotOwner, tools.RefuseDates, tools.RefuseDays, tools.RefuseHours, tools.RefuseCall, tools.RefuseNotCancellable} {
		if text == "" || strings.Contains(text, "\n") {
			t.Fatalf("refusal text %q", text)
		}
	}
}

// R-DZ4Z-DB7W R-KPMA-1POT
func TestArguments(t *testing.T) {
	_ = tools.NoArgs(struct{}{})
	_ = tools.TimesArgs(struct {
		From, To           string
		Days               []tools.Day
		StartHour, EndHour int
	}{})
	_ = tools.CallArgs(struct{ Call string }{})
	same(t, tools.Day("monday").Enum(), []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"})

	r := newRig(t, morning)
	infos, err := r.client.ListTools(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	text := func(description string) string {
		return `{"type":"string","description":` + encode(t, description) + `}`
	}
	number := func(description string) string {
		return `{"type":"integer","description":` + encode(t, description) + `}`
	}
	times := `{"type":"object","properties":{"from":` + text(tools.ArgFrom) + `,"to":` + text(tools.ArgTo) +
		`,"days":{"type":"array","items":{"type":"string","enum":["monday","tuesday","wednesday","thursday","friday","saturday","sunday"]},"description":` + encode(t, tools.ArgDays) + `}` +
		`,"start_hour":` + number(tools.ArgStartHour) + `,"end_hour":` + number(tools.ArgEndHour) +
		`},"required":["from","to","days","start_hour","end_hour"],"additionalProperties":false}`
	want := map[string]string{
		"list_times":  `{"type":"object","additionalProperties":false}`,
		"open_times":  times,
		"close_times": times,
		"cancel_call": `{"type":"object","properties":{"call":` + text(tools.ArgCall) + `},"required":["call"],"additionalProperties":false}`,
	}
	got := map[string]string{}
	for _, i := range infos {
		got[i.Name] = string(i.InputSchema)
	}
	same(t, got, want)
}

// R-HS0S-P3WC
func TestAnswerShapes(t *testing.T) {
	_ = tools.Person(struct {
		ID, Name, Email, Phone, Note, Zone string
		LinkNotSent                        bool
		HoldEnds                           *string
		Tracking                           *tools.Tracking
	}{})
	_ = tools.Tracking(struct {
		State, Code          string
		ID, Candidate, Label *string
	}{})
	_ = tools.Time(struct {
		Time, Date, Hours, State string
		Opened                   bool
		Call                     *tools.Person
	}{})
	_ = tools.Refusal(struct {
		Operation          string
		Status             int
		Error, Description string
	}{})
	_ = tools.Google(struct {
		State   string
		Refusal *tools.Refusal
	}{})
	_ = tools.TimesResult(struct {
		Zone   string
		Times  []tools.Time
		Google tools.Google
	}{})
	_ = tools.ChangeResult(struct {
		Zone    string
		Times   []string
		Changed int
	}{})
	_ = tools.CancelResult(struct {
		Call, Time, Date, Hours string
		Tracking                *tools.Tracking
	}{})

	r := newRig(t, morning)
	same(t, r.answered(t, "open_times", tools.TimesArgs{From: "2027-01-07", To: "2027-01-07", Days: week, StartHour: 10, EndHour: 11}),
		`{"zone":"America/Chicago","times":["2027-01-07T16:00:00Z"],"changed":1}`)
	held := r.hold(t, at(8, 11), "hana")
	scheduled := r.schedule(t, at(11, 9), "sven")
	r.unsent(t, scheduled)
	person := func(b store.Booking, name, notSent string) string {
		return `{"id":"` + b.ID + `","name":"` + name + `","email":"` + name + `@visitor.example.com","phone":"218-555-0142","note":"about ` + name + `","zone":"America/Denver","link_not_sent":` + notSent
	}
	same(t, r.answered(t, "list_times", tools.NoArgs{}), `{"zone":"America/Chicago","times":[`+
		`{"time":"2027-01-07T16:00:00Z","date":"Thursday, January 7","hours":"10:00–11:00 AM","state":"open","opened":true},`+
		`{"time":"2027-01-08T17:00:00Z","date":"Friday, January 8","hours":"11:00 AM–12:00 PM","state":"held","opened":true,"call":`+person(held, "hana", "false")+`,"hold_ends":"2027-01-04T16:00:00Z"}},`+
		`{"time":"2027-01-11T15:00:00Z","date":"Monday, January 11","hours":"9:00–10:00 AM","state":"scheduled","opened":true,"call":`+person(scheduled, "sven", "true")+`}}`+
		`],"google":{"state":"unknown"}}`)
	same(t, r.answered(t, "cancel_call", tools.CallArgs{Call: scheduled.ID}),
		`{"call":"`+scheduled.ID+`","time":"2027-01-11T15:00:00Z","date":"Monday, January 11","hours":"9:00–10:00 AM"}`)
}

// R-KVPR-YKEA
func TestOnlyTheOwner(t *testing.T) {
	r := newRig(t, morning)
	booking := r.schedule(t, at(11, 9), "sven")
	valid := tools.TimesArgs{From: "2027-01-07", To: "2027-01-08", Days: week, StartHour: 9, EndHour: 17}
	callsOf := []struct {
		name string
		args any
	}{
		{"list_times", tools.NoArgs{}},
		{"open_times", valid},
		{"open_times", tools.TimesArgs{From: "never", Days: []tools.Day{}}},
		{"close_times", tools.TimesArgs{From: "2027-01-11", To: "2027-01-11", Days: week, StartHour: 9, EndHour: 10}},
		{"close_times", tools.TimesArgs{From: "never", Days: []tools.Day{}}},
		{"cancel_call", tools.CallArgs{Call: booking.ID}},
		{"cancel_call", tools.CallArgs{Call: "unknown"}},
	}
	before := r.answered(t, "list_times", tools.NoArgs{})
	strangers := []identity.Caller{acted, {UserID: "user-other", Email: "other@example.com"}, {UserID: "user-nobody"}}
	for _, failing := range []bool{false, true} {
		r.db.SetFailing(failing)
		for _, c := range strangers {
			for _, x := range callsOf {
				r.refused(t, c, x.name, x.args, tools.RefusalNotOwner, tools.RefuseNotOwner)
			}
		}
	}
	r.db.SetFailing(false)
	same(t, r.answered(t, "list_times", tools.NoArgs{}), before)

	// What appkit refuses for its arguments it refuses for everybody alike.
	for _, x := range []struct {
		name string
		args any
	}{
		{"list_times", map[string]any{"extra": 1}},
		{"open_times", map[string]any{}},
		{"close_times", map[string]any{"from": "2027-01-07", "to": "2027-01-07", "days": []string{"someday"}, "start_hour": 9, "end_hour": 10}},
		{"cancel_call", map[string]any{"call": 7}},
	} {
		mine, theirs := r.call(t, owner, x.name, x.args), r.call(t, acted, x.name, x.args)
		if !mine.IsError() || strings.Contains(encode(t, theirs), tools.RefuseNotOwner) {
			t.Fatalf("%s: %s", x.name, encode(t, theirs))
		}
		same(t, content(t, theirs), content(t, mine))
	}

	// The owner is his address in any case.
	loud := identity.Caller{UserID: "user-owner", Email: "OWNER@Example.com"}
	if r.call(t, loud, "list_times", tools.NoArgs{}).IsError() {
		t.Fatal("the owner was refused")
	}
}

// R-KVPR-YKEA
func TestStoreFailure(t *testing.T) {
	r := newRig(t, morning)
	booking := r.schedule(t, at(11, 9), "sven")
	valid := tools.TimesArgs{From: "2027-01-07", To: "2027-01-08", Days: week, StartHour: 9, EndHour: 17}
	before := r.answered(t, "list_times", tools.NoArgs{})
	r.db.SetFailing(true)
	r.refused(t, owner, "list_times", tools.NoArgs{}, tools.RefusalUnavailable, store.Unreachable)
	r.refused(t, owner, "open_times", valid, tools.RefusalUnavailable, store.Unreachable)
	r.refused(t, owner, "close_times", valid, tools.RefusalUnavailable, store.Unreachable)
	r.refused(t, owner, "cancel_call", tools.CallArgs{Call: booking.ID}, tools.RefusalUnavailable, store.Unreachable)
	r.db.SetFailing(false)
	same(t, r.answered(t, "list_times", tools.NoArgs{}), before)
}

// R-6EQL-I6KQ
func TestListTimes(t *testing.T) {
	r := newRig(t, at(4, 9).Add(30*time.Minute))
	r.schedule(t, at(7, 9), "past")
	r.unsent(t, r.schedule(t, at(7, 10), "sven"))
	r.schedule(t, at(7, 11), "stig")
	r.clock.set(at(7, 9).Add(30 * time.Minute))
	r.open(t, at(6, 9), at(7, 9), at(8, 9), at(12, 16))
	held := r.hold(t, at(11, 9), "hana")
	r.hold(t, at(13, 9), "lena")
	if _, err := r.store.Close(context.Background(), []time.Time{at(13, 9)}); err != nil {
		t.Fatal(err)
	}
	// A cancelled booking whose event is still on the calendar blocks its hour.
	gone := r.hold(t, at(14, 9), "gone")
	for _, step := range []func() error{
		func() error { _, err := r.store.Mark(context.Background(), gone.ID); return err },
		func() error { _, err := r.store.Schedule(context.Background(), gone.ID, ""); return err },
		func() error { _, err := r.store.Cancel(context.Background(), gone.ID, false); return err },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	got := r.list(t)
	hours, err := r.engine.Hours(context.Background(), r.clock.now())
	if err != nil {
		t.Fatal(err)
	}
	zone := r.settings.Location()
	want := tools.TimesResult{Zone: "America/Chicago", Google: tools.Google{State: calls.GoogleUnknown}}
	for _, h := range hours {
		moment := when.At(h.Start, zone)
		x := tools.Time{Time: when.ID(h.Start), Date: moment.Date, Hours: moment.Time, State: h.State, Opened: h.Opened}
		if h.State == calls.Held || h.State == calls.Scheduled {
			b := h.Booking
			x.Call = &tools.Person{ID: b.ID, Name: b.Name, Email: b.Email, Phone: b.Phone, Note: b.Note, Zone: b.Zone, LinkNotSent: b.NotSent}
			if h.State == calls.Held {
				ends := b.HoldEnds.UTC().Format(time.RFC3339)
				x.Call.HoldEnds = &ends
			}
		}
		want.Times = append(want.Times, x)
	}
	same(t, encode(t, got), encode(t, want))

	type row struct {
		time, state, name string
		opened, notSent   bool
	}
	var rows []row
	for _, x := range got.Times {
		name, notSent := "", false
		if x.Call != nil {
			name, notSent = x.Call.Name, x.Call.LinkNotSent
		}
		rows = append(rows, row{x.Time, x.State, name, x.Opened, notSent})
	}
	same(t, rows, []row{
		{when.ID(at(7, 10)), "scheduled", "sven", true, true},
		{when.ID(at(7, 11)), "scheduled", "stig", true, false},
		{when.ID(at(8, 9)), "soon", "", true, false},
		{when.ID(at(11, 9)), "held", "hana", true, false},
		{when.ID(at(12, 16)), "open", "", true, false},
		{when.ID(at(13, 9)), "held", "lena", false, false},
		{when.ID(at(14, 9)), "blocked", "", true, false},
	})
	if ends := got.Times[3].Call.HoldEnds; ends == nil || *ends != "2027-01-07T17:30:00Z" || !held.HoldEnds.Equal(at(7, 11).Add(30*time.Minute)) {
		t.Fatalf("hold ends %v", ends)
	}
}

// R-6EQL-I6KQ R-HS0S-P3WC
func TestListTimesTellsHowGoogleAnswers(t *testing.T) {
	for _, x := range []struct {
		name, want string
		told       map[string]reply
	}{
		{"working", `{"state":"working"}`, nil},
		{"token refused", `{"state":"refusing","refusal":{"operation":"token","status":400,"error":"made_up_code","description":"made-up words"}}`,
			map[string]reply{"token": {400, `{"error":"made_up_code","error_description":"made-up words"}`}}},
		{"calendar refused", `{"state":"refusing","refusal":{"operation":"events.list","status":403,"error":"madeUpReason","description":"other words"}}`,
			map[string]reply{"events.list": {403, `{"error":{"errors":[{"reason":"madeUpReason"}],"message":"other words"}}`}}},
		{"refused without a word", `{"state":"refusing","refusal":{"operation":"token","status":401,"error":"","description":""}}`,
			map[string]reply{"token": {401, ``}}},
		{"unavailable", `{"state":"unavailable"}`, map[string]reply{"events.list": {503, `{"error":{"message":"made-up words"}}`}}},
	} {
		t.Run(x.name, func(t *testing.T) {
			r := newRig(t, morning)
			same(t, r.answered(t, "list_times", tools.NoArgs{}), `{"zone":"America/Chicago","times":[],"google":{"state":"unknown"}}`)
			r.google.connect(x.told)
			r.engine.Start(context.Background())
			select {
			case <-r.passed:
			case <-time.After(10 * time.Second):
				t.Fatal("no pass ended")
			}
			same(t, r.answered(t, "list_times", tools.NoArgs{}), `{"zone":"America/Chicago","times":[],"google":`+x.want+`}`)
		})
	}
}

// R-KY5K-Q3VO
func TestChangesRefuse(t *testing.T) {
	// Tuesday already in UTC, still Monday evening in the owner's zone.
	r := newRig(t, time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC))
	r.open(t, at(11, 9))
	before := r.answered(t, "list_times", tools.NoArgs{})
	args := func(from, to string, days []tools.Day, start, end int) tools.TimesArgs {
		return tools.TimesArgs{From: from, To: to, Days: days, StartHour: start, EndHour: end}
	}
	none := []tools.Day{}
	for _, name := range []string{"open_times", "close_times"} {
		for _, x := range []struct {
			args tools.TimesArgs
			text string
		}{
			{args("", "2027-01-11", week, 9, 10), tools.RefuseDates},
			{args("2027-01-11", "", week, 9, 10), tools.RefuseDates},
			{args("2027-1-11", "2027-01-11", week, 9, 10), tools.RefuseDates},
			{args("2027-01-11", "2027-01-11T09:00:00Z", week, 9, 10), tools.RefuseDates},
			{args("2027-01-11", "2027-01-32", week, 9, 10), tools.RefuseDates},
			{args("2027-01-12", "2027-01-11", week, 9, 10), tools.RefuseDates},
			{args("2027-01-03", "2027-01-11", week, 9, 10), tools.RefuseDates},
			{args("2027-01-11", "2027-01-26", week, 9, 10), tools.RefuseDates},
			{args("2027-01-26", "2027-01-26", week, 9, 10), tools.RefuseDates},
			{args("2027-01-03", "2027-01-11", none, 0, 0), tools.RefuseDates},
			{args("2027-01-11", "2027-01-11", none, 0, 0), tools.RefuseDays},
			{args("2027-01-11", "2027-01-11", none, 9, 10), tools.RefuseDays},
			{args("2027-01-11", "2027-01-11", week, 8, 10), tools.RefuseHours},
			{args("2027-01-11", "2027-01-11", week, 9, 18), tools.RefuseHours},
			{args("2027-01-11", "2027-01-11", week, 9, 9), tools.RefuseHours},
			{args("2027-01-11", "2027-01-11", week, 12, 10), tools.RefuseHours},
			{args("2027-01-11", "2027-01-11", week, -1, 10), tools.RefuseHours},
		} {
			r.refused(t, owner, name, x.args, tools.RefusalInvalid, x.text)
		}
	}
	same(t, r.answered(t, "list_times", tools.NoArgs{}), before)
	// The widest range and hours there are, and today although it is over.
	got := answer[tools.ChangeResult](t, r, "open_times", args("2027-01-04", "2027-01-25", week, 9, 17))
	if got.Changed != 15*8-1 || len(got.Times) != 15*8 || got.Times[0] != when.ID(at(5, 9)) || got.Times[119] != when.ID(at(25, 16)) {
		t.Fatalf("widest range = %+v", got)
	}
}

// R-KZDH-3VMD
func TestOpenAndClose(t *testing.T) {
	args := tools.TimesArgs{From: "2027-01-04", To: "2027-01-17", Days: []tools.Day{"friday", "monday", "wednesday", "monday"}, StartHour: 10, EndHour: 11}
	six := []string{when.ID(at(4, 10)), when.ID(at(6, 10)), when.ID(at(8, 10)), when.ID(at(11, 10)), when.ID(at(13, 10)), when.ID(at(15, 10))}
	for _, x := range []struct {
		now   time.Time
		times []string
	}{
		{at(4, 10).Add(-time.Second), six},
		{at(4, 10), six[1:]},
		{at(4, 15), six[1:]},
	} {
		r := newRig(t, x.now)
		n := len(x.times)
		same(t, answer[tools.ChangeResult](t, r, "open_times", args), tools.ChangeResult{Zone: "America/Chicago", Times: x.times, Changed: n})
		var opened []string
		for _, listed := range r.list(t).Times {
			opened = append(opened, listed.Time)
		}
		same(t, opened, x.times)
		same(t, answer[tools.ChangeResult](t, r, "open_times", args), tools.ChangeResult{Zone: "America/Chicago", Times: x.times, Changed: 0})

		// Closing two of them, then all: only the others change.
		two := args
		two.From, two.Days = "2027-01-12", []tools.Day{"wednesday", "friday"}
		same(t, answer[tools.ChangeResult](t, r, "close_times", two), tools.ChangeResult{Zone: "America/Chicago", Times: x.times[n-2:], Changed: 2})
		same(t, len(r.list(t).Times), n-2)
		same(t, answer[tools.ChangeResult](t, r, "close_times", args), tools.ChangeResult{Zone: "America/Chicago", Times: x.times, Changed: n - 2})
		same(t, len(r.list(t).Times), 0)
		// Each change went through the engine once, whatever it covered.
		same(t, r.events(t, trail.TimesChanged), []telemetry.Attrs{
			{"change": "opened", "hours": int64(n)},
			{"change": "closed", "hours": int64(2)},
			{"change": "closed", "hours": int64(n - 2)},
		})
	}
}

// R-KZDH-3VMD
func TestChangesCoverEachHourInOrder(t *testing.T) {
	// The clocks change on Sunday 2027-03-14.
	r := newRig(t, time.Date(2027, 3, 11, 18, 0, 0, 0, time.UTC))
	args := tools.TimesArgs{From: "2027-03-12", To: "2027-03-15", Days: week, StartHour: 10, EndHour: 12}
	want := tools.ChangeResult{Zone: "America/Chicago", Changed: 4, Times: []string{
		"2027-03-12T16:00:00Z", "2027-03-12T17:00:00Z", "2027-03-15T15:00:00Z", "2027-03-15T16:00:00Z",
	}}
	same(t, answer[tools.ChangeResult](t, r, "open_times", args), want)
	same(t, answer[tools.ChangeResult](t, r, "close_times", args), want)
	// A range none of whose days is asked for covers nothing.
	args.Days = []tools.Day{"wednesday"}
	same(t, r.answered(t, "open_times", args), `{"zone":"America/Chicago","times":[],"changed":0}`)
}

// R-KZDH-3VMD
func TestClosingKeepsTheCall(t *testing.T) {
	r := newRig(t, morning)
	booking := r.schedule(t, at(11, 9), "sven")
	got := answer[tools.ChangeResult](t, r, "close_times", tools.TimesArgs{From: "2027-01-11", To: "2027-01-11", Days: week, StartHour: 9, EndHour: 10})
	same(t, got, tools.ChangeResult{Zone: "America/Chicago", Times: []string{when.ID(at(11, 9))}, Changed: 1})
	times := r.list(t).Times
	if len(times) != 1 || times[0].Opened || times[0].State != "scheduled" || times[0].Call == nil || times[0].Call.ID != booking.ID {
		t.Fatalf("after closing: %+v", times)
	}
}

// R-HWWE-86V4
func TestCancelCall(t *testing.T) {
	r := newRig(t, morning)
	booking := r.schedule(t, at(11, 12), "sven")
	started := r.schedule(t, at(7, 9), "early")
	held := r.hold(t, at(12, 9), "hana")
	cancelled := func(id string) string {
		t.Helper()
		b, err := r.store.ByID(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return b.State
	}
	same(t, answer[tools.CancelResult](t, r, "cancel_call", tools.CallArgs{Call: booking.ID}),
		tools.CancelResult{Call: booking.ID, Time: "2027-01-11T18:00:00Z", Date: "Monday, January 11", Hours: "12:00–1:00 PM"})
	same(t, cancelled(booking.ID), store.Cancelled)
	same(t, r.events(t, trail.BookingCancelled), []telemetry.Attrs{{"booking": booking.ID, "start": "2027-01-11T18:00:00Z", "by": "owner"}})

	for _, id := range []string{"", "unknown", booking.Link, strings.ToUpper(started.ID)} {
		r.refused(t, owner, "cancel_call", tools.CallArgs{Call: id}, tools.RefusalNotFound, tools.RefuseCall)
	}
	for _, id := range []string{booking.ID, held.ID} {
		r.refused(t, owner, "cancel_call", tools.CallArgs{Call: id}, tools.RefusalInvalid, tools.RefuseNotCancellable)
	}
	same(t, cancelled(held.ID), store.Held)
	r.clock.set(at(7, 9))
	for _, id := range []string{started.ID, held.ID} {
		r.refused(t, owner, "cancel_call", tools.CallArgs{Call: id}, tools.RefusalInvalid, tools.RefuseNotCancellable)
	}
	same(t, []string{cancelled(started.ID), cancelled(held.ID)}, []string{store.Scheduled, store.Expired})
}
