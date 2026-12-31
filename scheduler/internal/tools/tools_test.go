package tools_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// at is an hour in the owner's zone in January 2027, six hours behind UTC.
func at(day, hour int) time.Time { return time.Date(2027, 1, day, hour+6, 0, 0, 0, time.UTC) }

var week = []tools.Day{"monday", "tuesday", "wednesday", "thursday", "friday"}

// R-KOED-NXY4 R-KPMA-1POT
func TestRegisteredTools(t *testing.T) {
	const _ string = tools.DescribeListTimes + tools.DescribeOpenTimes + tools.DescribeCloseTimes + tools.DescribeCancelCall +
		tools.ArgFrom + tools.ArgTo + tools.ArgDays + tools.ArgStartHour + tools.ArgEndHour + tools.ArgCall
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
		Name, Description string
		Effect            mcp.Effect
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
	const _ string = tools.RefusalNotOwner + tools.RefusalInvalid + tools.RefusalNotFound + tools.RefusalUnavailable +
		tools.RefuseNotOwner + tools.RefuseDates + tools.RefuseDays + tools.RefuseHours + tools.RefuseCall + tools.RefuseNotCancellable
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
	same(t, tools.Day("").Enum(), []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"})

	r := newRig(t, morning)
	infos, err := r.client.ListTools(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	// The description of each property a tool takes, all of them required.
	times := map[string]string{"from": tools.ArgFrom, "to": tools.ArgTo, "days": tools.ArgDays, "start_hour": tools.ArgStartHour, "end_hour": tools.ArgEndHour}
	want := map[string]map[string]string{"list_times": {}, "open_times": times, "close_times": times, "cancel_call": {"call": tools.ArgCall}}
	got := map[string]map[string]string{}
	for _, i := range infos {
		var schema struct {
			Properties map[string]struct{ Description string }
			Required   []string
		}
		if err := json.Unmarshal(i.InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		got[i.Name] = map[string]string{}
		for _, name := range schema.Required {
			got[i.Name][name] = schema.Properties[name].Description
		}
		same(t, len(schema.Properties), len(schema.Required))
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

	r, _ := newTracked(t)
	same(t, raw(t, r, "open_times", tools.TimesArgs{From: "2027-01-07", To: "2027-01-07", Days: week, StartHour: 10, EndHour: 11}),
		`{"zone":"America/Chicago","times":["2027-01-07T16:00:00Z"],"changed":1}`)
	ad, letter, bare := r.hold(t, at(8, 11), "ad", byAd), r.schedule(t, at(11, 9), "letter", byLetter), r.schedule(t, at(11, 10), "bare", "")
	person := func(b store.Booking, rest string) string {
		return `{"id":"` + b.ID + `","name":"` + b.Name + `","email":"` + b.Name + `@visitor.example.com","phone":"218-555-0142","note":"about ` + b.Name + `","zone":"America/Denver","link_not_sent":false` + rest + `}`
	}
	const ofLetter = `,"tracking":{"state":"known","code":"` + byLetter + `","tracking_id":"T-1","candidate":"made-up-candidate"}`
	times := `{"zone":"America/Chicago","times":[` +
		`{"time":"2027-01-07T16:00:00Z","date":"Thursday, January 7","hours":"10:00–11:00 AM","state":"open","opened":true},` +
		`{"time":"2027-01-08T17:00:00Z","date":"Friday, January 8","hours":"11:00 AM–12:00 PM","state":"held","opened":true,"call":` +
		person(ad, `,"hold_ends":"2027-01-04T16:00:00Z","tracking":{"state":"known","code":"`+byAd+`","tracking_id":"T-2","label":"A made-up ad"}`) + `},` +
		`{"time":"2027-01-11T15:00:00Z","date":"Monday, January 11","hours":"9:00–10:00 AM","state":"scheduled","opened":true,"call":` + person(letter, ofLetter) + `},` +
		`{"time":"2027-01-11T16:00:00Z","date":"Monday, January 11","hours":"10:00–11:00 AM","state":"scheduled","opened":true,"call":` + person(bare, "") + `}],`
	same(t, raw(t, r, "list_times", tools.NoArgs{}), times+`"google":{"state":"unknown"}}`)
	r.pass(t, refusing)
	same(t, raw(t, r, "list_times", tools.NoArgs{}), times+`"google":{"state":"refusing","refusal":{"operation":"events.list","status":403,"error":"madeUpReason","description":"made-up words"}}}`)
	same(t, raw(t, r, "cancel_call", tools.CallArgs{Call: letter.ID}),
		`{"call":"`+letter.ID+`","time":"2027-01-11T15:00:00Z","date":"Monday, January 11","hours":"9:00–10:00 AM"`+ofLetter+`}`)
	same(t, raw(t, r, "cancel_call", tools.CallArgs{Call: bare.ID}),
		`{"call":"`+bare.ID+`","time":"2027-01-11T16:00:00Z","date":"Monday, January 11","hours":"10:00–11:00 AM"}`)
}

// R-UH25-EZQT R-KQU6-FHFI
func TestOnlyTheOwner(t *testing.T) {
	r := newRig(t, morning)
	booking := r.schedule(t, at(11, 9), "sven", "")
	valid := tools.TimesArgs{From: "2027-01-11", To: "2027-01-11", Days: week, StartHour: 9, EndHour: 17}
	before := r.list(t)
	for _, x := range []struct {
		name string
		args any
	}{
		{"list_times", tools.NoArgs{}},
		{"open_times", valid},
		{"open_times", tools.TimesArgs{Days: []tools.Day{}}},
		{"close_times", valid},
		{"close_times", tools.TimesArgs{Days: []tools.Day{}}},
		{"cancel_call", tools.CallArgs{Call: booking.ID}},
		{"cancel_call", tools.CallArgs{Call: "unknown"}},
	} {
		r.refused(t, acted, x.name, x.args, tools.RefusalNotOwner, tools.RefuseNotOwner)
	}
	same(t, r.list(t), before)
}

// R-NFLR-RUZ3 R-KQU6-FHFI
func TestStoreFailure(t *testing.T) {
	r := newRig(t, morning)
	booking := r.schedule(t, at(11, 9), "sven", "")
	valid := tools.TimesArgs{From: "2027-01-07", To: "2027-01-08", Days: week, StartHour: 9, EndHour: 17}
	cancel := tools.CallArgs{Call: booking.ID}
	// The booking can be read and its cancellation not written.
	if err := r.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), "CREATE TRIGGER refuse BEFORE UPDATE OF state ON bookings BEGIN SELECT RAISE(ABORT, 'refused'); END")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r.refused(t, owner, "cancel_call", cancel, tools.RefusalUnavailable, store.Unreachable)
	r.db.SetFailing(true)
	r.refused(t, owner, "list_times", tools.NoArgs{}, tools.RefusalUnavailable, store.Unreachable)
	r.refused(t, owner, "open_times", valid, tools.RefusalUnavailable, store.Unreachable)
	r.refused(t, owner, "close_times", valid, tools.RefusalUnavailable, store.Unreachable)
	r.refused(t, owner, "cancel_call", cancel, tools.RefusalUnavailable, store.Unreachable)
}

// R-UEMC-NG9F
func TestListTimes(t *testing.T) {
	r := newRig(t, morning)
	r.schedule(t, at(7, 9), "past", "")
	sven := r.schedule(t, at(7, 10), "sven", "")
	r.unsent(t, sven)
	stig := r.schedule(t, at(7, 11), "stig", "")
	r.clock.set(at(7, 9).Add(30 * time.Minute))
	r.open(t, at(8, 9), at(12, 16))
	hana := r.hold(t, at(11, 9), "hana", "")
	lena := r.hold(t, at(13, 9), "lena", "")
	if _, err := r.store.Close(context.Background(), []time.Time{at(13, 9)}); err != nil {
		t.Fatal(err)
	}
	// A cancelled booking whose event is still on the calendar blocks its hour.
	gone := r.hold(t, at(14, 9), "gone", "")
	if _, err := r.store.Mark(context.Background(), gone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.Cancel(context.Background(), gone.ID, false); err != nil {
		t.Fatal(err)
	}

	person := func(b store.Booking, name string) *tools.Person {
		return &tools.Person{ID: b.ID, Name: name, Email: name + "@visitor.example.com", Phone: "218-555-0142", Note: "about " + name, Zone: "America/Denver"}
	}
	held := func(b store.Booking, name string) *tools.Person {
		p, ends := person(b, name), "2027-01-07T17:30:00Z"
		p.HoldEnds = &ends
		return p
	}
	notSent := person(sven, "sven")
	notSent.LinkNotSent = true
	same(t, r.list(t), tools.TimesResult{Zone: "America/Chicago", Google: tools.Google{State: calls.GoogleUnknown}, Times: []tools.Time{
		{Time: "2027-01-07T16:00:00Z", Date: "Thursday, January 7", Hours: "10:00–11:00 AM", State: calls.Scheduled, Opened: true, Call: notSent},
		{Time: "2027-01-07T17:00:00Z", Date: "Thursday, January 7", Hours: "11:00 AM–12:00 PM", State: calls.Scheduled, Opened: true, Call: person(stig, "stig")},
		{Time: "2027-01-08T15:00:00Z", Date: "Friday, January 8", Hours: "9:00–10:00 AM", State: calls.Soon, Opened: true},
		{Time: "2027-01-11T15:00:00Z", Date: "Monday, January 11", Hours: "9:00–10:00 AM", State: calls.Held, Opened: true, Call: held(hana, "hana")},
		{Time: "2027-01-12T22:00:00Z", Date: "Tuesday, January 12", Hours: "4:00–5:00 PM", State: calls.Open, Opened: true},
		{Time: "2027-01-13T15:00:00Z", Date: "Wednesday, January 13", Hours: "9:00–10:00 AM", State: calls.Held, Call: held(lena, "lena")},
		{Time: "2027-01-14T15:00:00Z", Date: "Thursday, January 14", Hours: "9:00–10:00 AM", State: calls.Blocked, Opened: true},
	}})
}

// R-UFU9-1804
func TestListTimesTellsHowGoogleAnswers(t *testing.T) {
	for _, x := range []struct {
		calendar reply
		want     tools.Google
	}{
		{reply{200, `{"items":[]}`}, tools.Google{State: calls.GoogleWorking}},
		{refusing,
			tools.Google{State: calls.GoogleRefusing, Refusal: &tools.Refusal{Operation: "events.list", Status: 403, Error: "madeUpReason", Description: "made-up words"}}},
		{reply{503, ""}, tools.Google{State: calls.GoogleUnavailable}},
	} {
		t.Run(x.want.State, func(t *testing.T) {
			r := newRig(t, morning)
			same(t, r.list(t).Google, tools.Google{State: calls.GoogleUnknown})
			r.pass(t, x.calendar)
			same(t, r.list(t).Google, x.want)
		})
	}
}

// R-KY5K-Q3VO R-KQU6-FHFI
func TestChangesRefuse(t *testing.T) {
	// Tuesday already in UTC, still Monday evening in the owner's zone.
	r := newRig(t, time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC))
	r.open(t, at(11, 9))
	before := r.list(t)
	args := func(from, to string, days []tools.Day, start, end int) tools.TimesArgs {
		return tools.TimesArgs{From: from, To: to, Days: days, StartHour: start, EndHour: end}
	}
	none := []tools.Day{}
	for _, name := range []string{"open_times", "close_times"} {
		for _, x := range []struct {
			args tools.TimesArgs
			text string
		}{
			{args("2027-1-11", "2027-01-11", week, 9, 10), tools.RefuseDates},
			{args("2027-01-11", "2027-01-32", week, 9, 10), tools.RefuseDates},
			{args("2027-01-12", "2027-01-11", week, 9, 10), tools.RefuseDates},
			{args("2027-01-03", "2027-01-11", week, 9, 10), tools.RefuseDates},
			{args("2027-01-11", "2027-01-26", week, 9, 10), tools.RefuseDates},
			{args("2027-01-03", "2027-01-11", none, 0, 0), tools.RefuseDates},
			{args("2027-01-11", "2027-01-11", none, 0, 0), tools.RefuseDays},
			{args("2027-01-11", "2027-01-11", week, 8, 10), tools.RefuseHours},
			{args("2027-01-11", "2027-01-11", week, 9, 18), tools.RefuseHours},
			{args("2027-01-11", "2027-01-11", week, 9, 9), tools.RefuseHours},
			{args("2027-01-11", "2027-01-11", week, 12, 10), tools.RefuseHours},
		} {
			r.refused(t, owner, name, x.args, tools.RefusalInvalid, x.text)
		}
	}
	same(t, r.list(t), before)
	// The widest range and hours are not refused.
	for _, name := range []string{"open_times", "close_times"} {
		same(t, len(answer[tools.ChangeResult](t, r, name, args("2027-01-04", "2027-01-25", week, 9, 17)).Times), 15*8)
	}
}

// R-UJHY-6J87
func TestOpenAndClose(t *testing.T) {
	// Monday, 10 AM in the owner's zone; the clocks change on Sunday 2027-03-14.
	r := newRig(t, time.Date(2027, 3, 8, 16, 0, 0, 0, time.UTC))
	hour := func(day, hour int) time.Time { return time.Date(2027, 3, day, hour, 0, 0, 0, time.UTC) }
	listed := func() []string {
		var all []string
		for _, x := range r.list(t).Times {
			all = append(all, x.Time)
		}
		return all
	}
	// The first is covered below. The rest is not: 9 AM, noon, a Saturday, which
	// the settings leave out, and a Tuesday.
	r.open(t, hour(12, 16), hour(12, 15), hour(12, 18), hour(13, 16), hour(16, 15))
	args := tools.TimesArgs{From: "2027-03-08", To: "2027-03-19", Days: []tools.Day{"friday", "saturday", "monday", "monday"}, StartHour: 10, EndHour: 12}
	covered := []string{
		"2027-03-08T17:00:00Z", "2027-03-12T16:00:00Z", "2027-03-12T17:00:00Z",
		"2027-03-15T15:00:00Z", "2027-03-15T16:00:00Z", "2027-03-19T15:00:00Z", "2027-03-19T16:00:00Z",
	}
	// The range in the middle has covered days before it and after it.
	middle := args
	middle.From, middle.To = "2027-03-12", "2027-03-15"
	same(t, answer[tools.ChangeResult](t, r, "open_times", middle), tools.ChangeResult{Zone: "America/Chicago", Times: covered[1:5], Changed: 3})
	same(t, listed(), []string{
		"2027-03-12T15:00:00Z", "2027-03-12T16:00:00Z", "2027-03-12T17:00:00Z", "2027-03-12T18:00:00Z", "2027-03-13T16:00:00Z",
		"2027-03-15T15:00:00Z", "2027-03-15T16:00:00Z", "2027-03-16T15:00:00Z",
	})
	same(t, answer[tools.ChangeResult](t, r, "open_times", args), tools.ChangeResult{Zone: "America/Chicago", Times: covered, Changed: 3})
	same(t, listed(), []string{
		"2027-03-08T17:00:00Z", "2027-03-12T15:00:00Z", "2027-03-12T16:00:00Z", "2027-03-12T17:00:00Z", "2027-03-12T18:00:00Z", "2027-03-13T16:00:00Z",
		"2027-03-15T15:00:00Z", "2027-03-15T16:00:00Z", "2027-03-16T15:00:00Z", "2027-03-19T15:00:00Z", "2027-03-19T16:00:00Z",
	})
	if _, err := r.store.Close(context.Background(), []time.Time{hour(15, 15)}); err != nil {
		t.Fatal(err)
	}
	same(t, answer[tools.ChangeResult](t, r, "close_times", middle), tools.ChangeResult{Zone: "America/Chicago", Times: covered[1:5], Changed: 3})
	same(t, listed(), []string{
		"2027-03-08T17:00:00Z", "2027-03-12T15:00:00Z", "2027-03-12T18:00:00Z", "2027-03-13T16:00:00Z",
		"2027-03-16T15:00:00Z", "2027-03-19T15:00:00Z", "2027-03-19T16:00:00Z",
	})
	same(t, answer[tools.ChangeResult](t, r, "close_times", args), tools.ChangeResult{Zone: "America/Chicago", Times: covered, Changed: 3})
	same(t, listed(), []string{"2027-03-12T15:00:00Z", "2027-03-12T18:00:00Z", "2027-03-13T16:00:00Z", "2027-03-16T15:00:00Z"})
}

// R-UKPU-KAYW R-KQU6-FHFI
func TestCancelCall(t *testing.T) {
	r := newRig(t, morning)
	started := r.schedule(t, at(7, 9), "stig", "")
	booking := r.schedule(t, at(11, 12), "sven", "")
	r.clock.set(at(7, 9))
	held := r.hold(t, at(12, 9), "hana", "")
	same(t, answer[tools.CancelResult](t, r, "cancel_call", tools.CallArgs{Call: booking.ID}),
		tools.CancelResult{Call: booking.ID, Time: "2027-01-11T18:00:00Z", Date: "Monday, January 11", Hours: "12:00–1:00 PM"})
	same(t, r.state(t, booking), store.Cancelled)
	if err := r.writer.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	var by []any
	for _, e := range r.capture.Events() {
		if e.Name == trail.BookingCancelled {
			by = append(by, e.Attrs["by"])
		}
	}
	same(t, by, []string{"owner"})

	r.refused(t, owner, "cancel_call", tools.CallArgs{Call: "unknown"}, tools.RefusalNotFound, tools.RefuseCall)
	for _, b := range []store.Booking{held, started, booking} {
		r.refused(t, owner, "cancel_call", tools.CallArgs{Call: b.ID}, tools.RefusalInvalid, tools.RefuseNotCancellable)
	}
	same(t, []string{r.state(t, held), r.state(t, started)}, []string{store.Held, store.Scheduled})
}
