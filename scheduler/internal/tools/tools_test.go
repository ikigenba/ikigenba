package tools_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/mcp"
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

// monday is 10 AM in the owner's zone on Monday 2027-03-08. The clocks there
// change on Sunday the 14th.
var monday = march(8, 16)

// march is an hour of March 2027 in UTC.
func march(day, hour int) time.Time { return time.Date(2027, 3, day, hour, 0, 0, 0, time.UTC) }

// fortnight names the hours from 10 and from 11 on three days of the week, of
// which the settings leave Saturday out, and one twice. Of monday itself the
// hour from 10 has begun.
var fortnight = tools.TimesArgs{From: "2027-03-08", To: "2027-03-19", Days: []tools.Day{"friday", "saturday", "monday", "monday"}, StartHour: 10, EndHour: 12}

// ofFortnight are the hours it covers at monday.
func ofFortnight() []time.Time {
	return []time.Time{march(8, 17), march(12, 16), march(12, 17), march(15, 15), march(15, 16), march(19, 15), march(19, 16)}
}

// month is every hour of March 2027, those gone by and those the settings leave
// out among them.
func month() []time.Time {
	var all []time.Time
	for start := march(1, 0); start.Month() == time.March; start = start.Add(time.Hour) {
		all = append(all, start)
	}
	return all
}

// opened returns every hour that is open, those gone by too.
func (r *rig) opened(t *testing.T) []time.Time {
	t.Helper()
	hours, err := r.store.Hours(context.Background(), time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	open := []time.Time{}
	for _, hour := range hours {
		if hour.Opened {
			open = append(open, hour.Start)
		}
	}
	return open
}

// without returns the hours of all that are not among some.
func without(all, some []time.Time) []time.Time {
	return slices.DeleteFunc(slices.Clone(all), func(start time.Time) bool { return slices.ContainsFunc(some, start.Equal) })
}

func ids(starts []time.Time) []string {
	out := []string{}
	for _, start := range starts {
		out = append(out, when.ID(start))
	}
	return out
}

// weekends has the owner in Tokyo, where monday is Tuesday the 9th already, and
// his hours in the evenings of the weekend.
func weekends(_ *rig, cfg *calls.Config) {
	cfg.Settings.TimeZone = "Asia/Tokyo"
	cfg.Settings.OpenHour, cfg.Settings.CloseHour = 20, 23
	cfg.Settings.FirstDay, cfg.Settings.LastDay = time.Saturday, time.Sunday
}

// allHours has the owner open any hour of any day.
func allHours(_ *rig, cfg *calls.Config) {
	cfg.Settings.OpenHour, cfg.Settings.CloseHour = 0, 24
	cfg.Settings.FirstDay, cfg.Settings.LastDay = time.Monday, time.Sunday
}

// covering are calls with the hours each covers at monday.
func covering() map[string]struct {
	args   tools.TimesArgs
	option func(*rig, *calls.Config)
	hours  []time.Time
} {
	asSet := func(*rig, *calls.Config) {}
	middle := fortnight
	middle.From, middle.To = "2027-03-12", "2027-03-15"
	return map[string]struct {
		args   tools.TimesArgs
		option func(*rig, *calls.Config)
		hours  []time.Time
	}{
		"two weeks":              {fortnight, asSet, ofFortnight()},
		"days on both sides":     {middle, asSet, ofFortnight()[1:5]},
		"one whole day":          {tools.TimesArgs{From: "2027-03-12", To: "2027-03-12", Days: week, StartHour: 9, EndHour: 17}, asSet, []time.Time{march(12, 15), march(12, 16), march(12, 17), march(12, 18), march(12, 19), march(12, 20), march(12, 21), march(12, 22)}},
		"the last hour there is": {tools.TimesArgs{From: "2027-03-29", To: "2027-03-29", Days: week, StartHour: 16, EndHour: 17}, asSet, []time.Time{march(29, 21)}},
		"other settings":         {tools.TimesArgs{From: "2027-03-09", To: "2027-03-15", Days: []tools.Day{"monday", "saturday", "sunday"}, StartHour: 20, EndHour: 22}, weekends, []time.Time{march(13, 11), march(13, 12), march(14, 11), march(14, 12)}},
		// The clocks go from 2 to 3, so there is no hour from 2.
		"an hour the clocks skip": {tools.TimesArgs{From: "2027-03-14", To: "2027-03-14", Days: []tools.Day{"sunday"}, StartHour: 2, EndHour: 4}, allHours, []time.Time{march(14, 8)}},
	}
}

// R-HRF2-9ET4
func TestOpenTimesOpensTheHoursItCovers(t *testing.T) {
	for name, x := range covering() {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, monday, x.option)
			answer[tools.ChangeResult](t, r, "open_times", x.args)
			same(t, r.opened(t), x.hours)
		})
	}
}

// R-HSMY-N6JT
func TestCloseTimesClosesTheHoursItCovers(t *testing.T) {
	for name, x := range covering() {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, monday, x.option)
			r.open(t, month()...)
			r.hold(t, x.hours[len(x.hours)-1], "hana", "") // an hour with a person on it is closed too
			answer[tools.ChangeResult](t, r, "close_times", x.args)
			same(t, r.opened(t), without(month(), x.hours))
		})
	}
}

// R-HTUV-0YAI
func TestHoursThatCannotBeOpenedAreLeftOut(t *testing.T) {
	// Of today the hours from 9 and from 10 have begun, and the settings leave
	// the weekend out.
	some := tools.TimesArgs{From: "2027-03-08", To: "2027-03-14", Days: []tools.Day{"monday", "saturday", "sunday"}, StartHour: 9, EndHour: 12}
	gone, weekend := some, some
	gone.To, gone.EndHour = "2027-03-08", 11
	weekend.From = "2027-03-13"
	for name, x := range map[string]struct {
		args tools.TimesArgs
		left []time.Time
	}{
		"some of them": {some, []time.Time{march(8, 17)}}, "all gone by": {gone, []time.Time{}}, "all of a weekend": {weekend, []time.Time{}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, monday)
			same(t, answer[tools.ChangeResult](t, r, "open_times", x.args).Times, ids(x.left))
			same(t, r.opened(t), x.left)
			r.open(t, month()...)
			same(t, answer[tools.ChangeResult](t, r, "close_times", x.args).Times, ids(x.left))
			same(t, r.opened(t), without(month(), x.left))
		})
	}
}

// R-HV2R-EQ17
func TestChangesAnswerEveryHourCovered(t *testing.T) {
	r := newRig(t, monday)
	r.open(t, march(12, 16), march(12, 18), march(19, 16))
	// The second time every hour is already so.
	for _, name := range []string{"open_times", "open_times", "close_times", "close_times"} {
		same(t, answer[tools.ChangeResult](t, r, name, fortnight).Times, ids(ofFortnight()))
	}
}

// R-HXIK-69IL
func TestChangesCountTheHoursChanged(t *testing.T) {
	r := newRig(t, monday)
	changed := func(name string, want int) {
		t.Helper()
		same(t, answer[tools.ChangeResult](t, r, name, fortnight).Changed, want)
	}
	covered := ofFortnight()
	r.open(t, covered[1], covered[6], march(12, 18), march(16, 15)) // the last two of which are not covered
	changed("open_times", 5)
	changed("open_times", 0)
	if _, err := r.store.Close(context.Background(), covered[2:5]); err != nil {
		t.Fatal(err)
	}
	changed("close_times", 4)
	changed("close_times", 0)
}

// R-HYQG-K19A
func TestChangesAnswerTheOwnersZone(t *testing.T) {
	nothing := tools.TimesArgs{From: "2027-03-10", To: "2027-03-10", Days: []tools.Day{"monday"}, StartHour: 20, EndHour: 21}
	for zone, option := range map[string]func(*rig, *calls.Config){
		"Asia/Tokyo":     weekends,
		"America/Denver": func(r *rig, cfg *calls.Config) { weekends(r, cfg); cfg.Settings.TimeZone = "America/Denver" },
	} {
		r := newRig(t, monday, option)
		covers := nothing
		covers.To, covers.Days = "2027-03-14", []tools.Day{"sunday"}
		for _, name := range []string{"open_times", "close_times"} {
			for _, args := range []tools.TimesArgs{covers, nothing} {
				same(t, answer[tools.ChangeResult](t, r, name, args).Zone, zone)
			}
		}
	}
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
