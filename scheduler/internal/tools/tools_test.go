package tools_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// at is an hour in the owner's zone in January 2027, six hours behind UTC.
func at(day, hour int) time.Time { return time.Date(2027, 1, day, hour+6, 0, 0, 0, time.UTC) }

var week = []tools.Day{"monday", "tuesday", "wednesday", "thursday", "friday"}

// R-ADWR-G085 R-AF4N-TRYU
func TestRegisteredTools(t *testing.T) {
	func(func(*mcp.Server, tools.Config)) {}(tools.Register)
	same(t, fields[tools.Config](), []string{"Calls *calls.Engine", "Settings settings.Settings", "Now func() time.Time"})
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
		{"move_call", tools.DescribeMoveCall, mcp.Destructive},
		{"set_call_length", tools.DescribeSetCallLength, mcp.Destructive},
	}
	var got []tool
	for _, i := range infos {
		got = append(got, tool{i.Name, i.Description, i.Effect()})
	}
	same(t, got, want)
}

// R-AF4N-TRYU
func TestCopy(t *testing.T) {
	const _ string = tools.DescribeListTimes + tools.DescribeOpenTimes + tools.DescribeCloseTimes + tools.DescribeCancelCall + tools.DescribeMoveCall + tools.DescribeSetCallLength +
		tools.ArgFrom + tools.ArgTo + tools.ArgDays + tools.ArgStartHour + tools.ArgEndHour + tools.ArgCall + tools.ArgTime + tools.ArgMinutes +
		tools.RefuseBusy + tools.RefuseTaken + tools.RefusePast + tools.RefuseBegun + tools.RefuseGone + tools.RefuseLength + tools.RefuseUnread + tools.RefuseGoogle + tools.RefuseUnsure
	for _, text := range []string{
		tools.DescribeListTimes, tools.DescribeOpenTimes, tools.DescribeCloseTimes, tools.DescribeCancelCall, tools.DescribeMoveCall, tools.DescribeSetCallLength,
		tools.ArgFrom, tools.ArgTo, tools.ArgDays, tools.ArgStartHour, tools.ArgEndHour, tools.ArgCall, tools.ArgTime, tools.ArgMinutes,
	} {
		if text == "" {
			t.Error("an empty description")
		}
	}
	for _, text := range []string{
		tools.RefuseBusy, tools.RefuseTaken, tools.RefusePast, tools.RefuseBegun, tools.RefuseGone, tools.RefuseLength, tools.RefuseUnread, tools.RefuseGoogle, tools.RefuseUnsure,
	} {
		if text == "" || strings.Contains(text, "\n") {
			t.Errorf("refusal text %q", text)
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

// R-MJWK-JS4O
func TestArguments(t *testing.T) {
	same(t, map[string][]string{
		"no": fields[tools.NoArgs](), "times": fields[tools.TimesArgs](), "call": fields[tools.CallArgs](), "move": fields[tools.MoveArgs](), "length": fields[tools.LengthArgs](),
	}, map[string][]string{
		"no": nil, "times": {"From string", "To string", "Days []tools.Day", "StartHour int", "EndHour int"},
		"call": {"Call string"}, "move": {"Call string", "Time string"}, "length": {"Call string", "Minutes int"},
	})
	same(t, tools.Day("").Enum(), []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"})

	r := newRig(t, morning)
	infos, err := r.client.ListTools(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	// The description of each property a tool takes, all of them required.
	times := map[string]string{"from": tools.ArgFrom, "to": tools.ArgTo, "days": tools.ArgDays, "start_hour": tools.ArgStartHour, "end_hour": tools.ArgEndHour}
	want := map[string]map[string]string{
		"list_times": {}, "open_times": times, "close_times": times, "cancel_call": {"call": tools.ArgCall},
		"move_call": {"call": tools.ArgCall, "time": tools.ArgTime}, "set_call_length": {"call": tools.ArgCall, "minutes": tools.ArgMinutes},
	}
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

// R-ML4G-XJVD
func TestAnswerFields(t *testing.T) {
	for _, x := range []struct {
		got  []string
		want string
	}{
		{fields[tools.Person](), "ID string, Name string, Email string, Phone string, Note string, Zone string, Time string, Date string, Hours string, Minutes int, LinkNotSent bool, HoldEnds *string, Tracking *tools.Tracking"},
		{fields[tools.Tracking](), "State string, Code string, ID *string, Candidate *string, Label *string"},
		{fields[tools.Time](), "Time string, Date string, Hours string, State string, Opened bool, Busy bool, Call *tools.Person"},
		{fields[tools.Refusal](), "Operation string, Status int, Error string, Description string"},
		{fields[tools.Contact](), "State string, Refusal *tools.Refusal"},
		{fields[tools.TimesResult](), "Zone string, Times []tools.Time, Calendar tools.Contact, Gmail tools.Contact"},
		{fields[tools.OpenResult](), "Zone string, Times []string, Changed int, Refused []string"},
		{fields[tools.ChangeResult](), "Zone string, Times []string, Changed int"},
		{fields[tools.CancelResult](), "Call string, Time string, Date string, Hours string, Tracking *tools.Tracking"},
		{fields[tools.CallResult](), "Zone string, Call tools.Person"},
	} {
		same(t, strings.Join(x.got, ", "), x.want)
	}
}

// R-ML4G-XJVD
func TestAnswersAsTheyAreSpelled(t *testing.T) {
	r, _ := newTracked(t)
	hours := tools.TimesArgs{From: "2027-01-07", To: "2027-01-07", Days: week, StartHour: 10, EndHour: 12}
	r.google.add("dentist", at(7, 11), at(7, 12))
	same(t, raw(t, r, "open_times", hours),
		`{"zone":"America/Chicago","times":["2027-01-07T16:00:00Z","2027-01-07T17:00:00Z"],"changed":1,"refused":["2027-01-07T17:00:00Z"]}`)
	ad, letter, bare := r.hold(t, at(8, 11), "ad", byAd), r.schedule(t, at(11, 9), "letter", byLetter), r.schedule(t, at(11, 10), "bare", "")
	person := func(b store.Booking, when, rest string) string {
		return `{"id":"` + b.ID + `","name":"` + b.Name + `","email":"` + b.Name + `@visitor.example.com","phone":"218-555-0142","note":"about ` + b.Name + `","zone":"America/Denver",` + when + `,"link_not_sent":false` + rest + `}`
	}
	const (
		ofLetter = `,"tracking":{"state":"known","code":"` + byLetter + `","tracking_id":"T-1","candidate":"made-up-candidate"}`
		atTen    = `"time":"2027-01-07T16:00:00Z","date":"Thursday, January 7","hours":"10:00–11:00 AM"`
		atEleven = `"time":"2027-01-07T17:00:00Z","date":"Thursday, January 7","hours":"11:00 AM–12:00 PM"`
		adAt     = `"time":"2027-01-08T17:00:00Z","date":"Friday, January 8","hours":"11:00 AM–12:00 PM"`
		letterAt = `"time":"2027-01-11T15:00:00Z","date":"Monday, January 11","hours":"9:00–10:00 AM"`
		bareAt   = `"time":"2027-01-11T16:00:00Z","date":"Monday, January 11","hours":"10:00–11:00 AM"`
	)
	same(t, raw(t, r, "list_times", tools.NoArgs{}), `{"zone":"America/Chicago","times":[`+
		`{`+atTen+`,"state":"open","opened":true,"busy":false},`+
		`{`+atEleven+`,"state":"empty","opened":false,"busy":true},`+
		`{`+adAt+`,"state":"held","opened":true,"busy":false,"call":`+
		person(ad, adAt+`,"minutes":60`, `,"hold_ends":"2027-01-04T16:00:00Z","tracking":{"state":"known","code":"`+byAd+`","tracking_id":"T-2","label":"A made-up ad"}`)+`},`+
		`{`+letterAt+`,"state":"scheduled","opened":true,"busy":false,"call":`+person(letter, letterAt+`,"minutes":60`, ofLetter)+`},`+
		`{`+bareAt+`,"state":"scheduled","opened":true,"busy":false,"call":`+person(bare, bareAt+`,"minutes":60`, "")+`}],`+
		`"calendar":{"state":"working"},"gmail":{"state":"unknown"}}`)
	r.google.fail(opList, refusing)
	r.google.fail(opSend, refusing)
	if _, err := r.engine.Confirm(context.Background(), ad.Link); err == nil {
		t.Fatal("confirmed without an email")
	}
	const refusal = `"refusal":{"operation":"events.list","status":403,"error":"madeUpReason","description":"made-up words"}`
	if got, want := raw(t, r, "list_times", tools.NoArgs{}), `,"calendar":{"state":"refusing",`+refusal+`},"gmail":{"state":"refusing",`+strings.Replace(refusal, "events.list", "messages.send", 1)+`}}`; !strings.HasSuffix(got, want) {
		t.Errorf("list_times answered %s, which does not end in %s", got, want)
	}
	r.google.works()

	same(t, raw(t, r, "close_times", hours), `{"zone":"America/Chicago","times":["2027-01-07T16:00:00Z","2027-01-07T17:00:00Z"],"changed":1}`)
	const movedAt = `"time":"2027-01-12T16:00:00Z","date":"Tuesday, January 12","hours":"10:00–11:00 AM"`
	same(t, raw(t, r, "move_call", tools.MoveArgs{Call: letter.ID, Time: "2027-01-12T16:00:00Z"}),
		`{"zone":"America/Chicago","call":`+person(letter, movedAt+`,"minutes":60`, ofLetter)+`}`)
	same(t, raw(t, r, "set_call_length", tools.LengthArgs{Call: bare.ID, Minutes: 30}),
		`{"zone":"America/Chicago","call":`+person(bare, strings.Replace(bareAt, "11:00", "10:30", 1)+`,"minutes":30`, "")+`}`)
	same(t, raw(t, r, "cancel_call", tools.CallArgs{Call: letter.ID}), `{"call":"`+letter.ID+`",`+movedAt+ofLetter+`}`)
	same(t, raw(t, r, "cancel_call", tools.CallArgs{Call: bare.ID}), `{"call":"`+bare.ID+`",`+strings.Replace(bareAt, "11:00", "10:30", 1)+`}`)
}

// R-AMG2-4EF0 R-KQU6-FHFI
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
		{"move_call", tools.MoveArgs{Call: booking.ID, Time: "2027-01-12T16:00:00Z"}},
		{"move_call", tools.MoveArgs{Call: "unknown"}},
		{"set_call_length", tools.LengthArgs{Call: booking.ID, Minutes: 90}},
		{"set_call_length", tools.LengthArgs{Call: "unknown"}},
	} {
		r.refused(t, acted, x.name, x.args, tools.RefusalNotOwner, tools.RefuseNotOwner)
	}
	same(t, r.list(t), before)
	r.stands(t, booking.ID, at(11, 9), 60)
}

// stands checks that a call and its event have that start and length.
func (r *rig) stands(t *testing.T, id string, start time.Time, minutes int) {
	t.Helper()
	b, err := r.store.ByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if e := r.google.event(id); b.State != store.Scheduled || !b.Start.Equal(start) || b.Minutes != minutes || !e.start.Equal(start) || !e.end.Equal(b.End()) {
		t.Fatalf("the call is %s at %v for %d minutes and its event from %v to %v, want one at %v for %d", b.State, b.Start, b.Minutes, e.start, e.end, start, minutes)
	}
}

// R-ANNY-I65P R-KQU6-FHFI
func TestWhatTheEngineRefuses(t *testing.T) {
	const call = "the call's id" // stands for it in the arguments
	opening := tools.TimesArgs{From: "2027-01-12", To: "2027-01-12", Days: week, StartHour: 9, EndHour: 10}
	move, long := tools.MoveArgs{Call: call, Time: when.ID(at(12, 9))}, tools.LengthArgs{Call: call, Minutes: 120}
	nothing := func(*testing.T, *rig, store.Booking) {}
	fails := func(operation string, status int) func(*testing.T, *rig, store.Booking) {
		return func(_ *testing.T, r *rig, _ store.Booking) { r.google.fail(operation, reply{status: status}) }
	}
	busy := func(_ *testing.T, r *rig, _ store.Booking) {
		r.google.add("dentist", at(11, 10), at(11, 11))
		r.google.add("train", at(12, 9), at(12, 10))
	}
	taken := func(t *testing.T, r *rig, _ store.Booking) {
		r.schedule(t, at(11, 10), "stig", "")
		r.hold(t, at(12, 9), "hana", "")
	}
	begun := func(_ *testing.T, r *rig, b store.Booking) { r.clock.set(b.Start) }
	cancelled := func(t *testing.T, r *rig, b store.Booking) {
		if _, err := r.store.Cancel(context.Background(), b.ID, false); err != nil {
			t.Fatal(err)
		}
	}
	for name, x := range map[string]struct {
		before     func(*testing.T, *rig, store.Booking)
		calls      map[string]any
		word, text string
	}{
		"busy":            {busy, map[string]any{"move_call": move, "set_call_length": long}, tools.RefusalInvalid, tools.RefuseBusy},
		"taken":           {taken, map[string]any{"move_call": move, "set_call_length": long}, tools.RefusalInvalid, tools.RefuseTaken},
		"past":            {nothing, map[string]any{"move_call": tools.MoveArgs{Call: call, Time: when.ID(morning)}}, tools.RefusalInvalid, tools.RefusePast},
		"half past":       {nothing, map[string]any{"move_call": tools.MoveArgs{Call: call, Time: when.ID(at(12, 9).Add(30 * time.Minute))}}, tools.RefusalInvalid, tools.RefusePast},
		"begun":           {begun, map[string]any{"move_call": move, "set_call_length": long}, tools.RefusalInvalid, tools.RefuseBegun},
		"begun already":   {begun, map[string]any{"cancel_call": tools.CallArgs{Call: call}}, tools.RefusalInvalid, tools.RefuseNotCancellable},
		"gone":            {cancelled, map[string]any{"move_call": move, "set_call_length": long}, tools.RefusalInvalid, tools.RefuseGone},
		"cancelled":       {cancelled, map[string]any{"cancel_call": tools.CallArgs{Call: call}}, tools.RefusalInvalid, tools.RefuseNotCancellable},
		"unknown":         {nothing, map[string]any{"cancel_call": tools.CallArgs{Call: "unknown"}, "move_call": tools.MoveArgs{Call: "unknown", Time: move.Time}, "set_call_length": tools.LengthArgs{Call: "unknown", Minutes: 120}}, tools.RefusalNotFound, tools.RefuseCall},
		"unread":          {fails(opList, http.StatusServiceUnavailable), map[string]any{"open_times": opening, "move_call": move, "set_call_length": long}, tools.RefusalUnavailable, tools.RefuseUnread},
		"refused reading": {fails(opList, http.StatusForbidden), map[string]any{"open_times": opening, "move_call": move, "set_call_length": long}, tools.RefusalUnavailable, tools.RefuseUnread},
		"refused":         {fails(opPatch, http.StatusBadRequest), map[string]any{"move_call": move, "set_call_length": long}, tools.RefusalUnavailable, tools.RefuseGoogle},
		"unsure":          {fails(opPatch, http.StatusServiceUnavailable), map[string]any{"move_call": move, "set_call_length": long}, tools.RefusalUnavailable, tools.RefuseUnsure},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, morning)
			booking := r.schedule(t, at(11, 9), "sven", "")
			x.before(t, r, booking)
			for tool, args := range x.calls {
				args := json.RawMessage(strings.ReplaceAll(encode(t, args), call, booking.ID))
				r.refused(t, owner, tool, args, x.word, x.text)
			}
		})
	}
}

// R-ANNY-I65P R-KQU6-FHFI
func TestStoreFailure(t *testing.T) {
	r := newRig(t, morning)
	booking := r.schedule(t, at(11, 9), "sven", "")
	valid := tools.TimesArgs{From: "2027-01-07", To: "2027-01-08", Days: week, StartHour: 9, EndHour: 17}
	changes := map[string]any{
		"cancel_call": tools.CallArgs{Call: booking.ID}, "move_call": tools.MoveArgs{Call: booking.ID, Time: when.ID(at(12, 9))}, "set_call_length": tools.LengthArgs{Call: booking.ID, Minutes: 90},
	}
	// The booking can be read and no change of it written.
	if err := r.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), "CREATE TRIGGER refuse BEFORE UPDATE ON bookings BEGIN SELECT RAISE(ABORT, 'refused'); END")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for name, args := range changes {
		r.refused(t, owner, name, args, tools.RefusalUnavailable, store.Unreachable)
	}
	r.db.SetFailing(true)
	changes["list_times"], changes["open_times"], changes["close_times"] = tools.NoArgs{}, valid, valid
	for name, args := range changes {
		r.refused(t, owner, name, args, tools.RefusalUnavailable, store.Unreachable)
	}
}

// R-4ZOR-CM5P
func TestListTimes(t *testing.T) {
	r := newRig(t, morning)
	r.schedule(t, at(7, 9), "past", "")
	sven := r.unsent(t, at(14, 9), at(7, 10), "sven")
	stig := r.lengthen(t, r.schedule(t, at(7, 11), "stig", ""), 90)
	r.clock.set(at(7, 9).Add(30 * time.Minute))
	r.open(t, at(7, 15), at(8, 9), at(8, 10), at(12, 16))
	hana := r.hold(t, at(11, 9), "hana", "")
	lena := r.hold(t, at(13, 9), "lena", "")
	if _, err := r.store.Close(context.Background(), []time.Time{at(13, 9), at(14, 9)}); err != nil {
		t.Fatal(err)
	}
	r.google.add("train", at(7, 12).Add(30*time.Minute), at(7, 13).Add(30*time.Minute))
	r.google.add("dentist", at(8, 10), at(8, 11))

	person := func(b store.Booking, name string, call tools.Person) *tools.Person {
		call.ID, call.Name, call.Email, call.Phone, call.Note, call.Zone = b.ID, name, name+"@visitor.example.com", "218-555-0142", "about "+name, "America/Denver"
		return &call
	}
	const thursday, ends = "Thursday, January 7", "2027-01-07T17:30:00Z"
	holdEnds := ends
	ofSven := person(sven, "sven", tools.Person{Time: "2027-01-07T16:00:00Z", Date: thursday, Hours: "10:00–11:00 AM", Minutes: 60, LinkNotSent: true})
	ofStig := person(stig, "stig", tools.Person{Time: "2027-01-07T17:00:00Z", Date: thursday, Hours: "11:00 AM–12:30 PM", Minutes: 90})
	ofHana := person(hana, "hana", tools.Person{Time: "2027-01-11T15:00:00Z", Date: "Monday, January 11", Hours: "9:00–10:00 AM", Minutes: 60, HoldEnds: &holdEnds})
	ofLena := person(lena, "lena", tools.Person{Time: "2027-01-13T15:00:00Z", Date: "Wednesday, January 13", Hours: "9:00–10:00 AM", Minutes: 60, HoldEnds: &holdEnds})
	want := []tools.Time{
		{Time: "2027-01-07T16:00:00Z", Date: thursday, Hours: "10:00–11:00 AM", State: calls.Scheduled, Call: ofSven},
		{Time: "2027-01-07T17:00:00Z", Date: thursday, Hours: "11:00 AM–12:00 PM", State: calls.Scheduled, Opened: true, Call: ofStig},
		{Time: "2027-01-07T18:00:00Z", Date: thursday, Hours: "12:00–1:00 PM", State: calls.Scheduled, Busy: true, Call: ofStig},
		{Time: "2027-01-07T19:00:00Z", Date: thursday, Hours: "1:00–2:00 PM", State: calls.Empty, Busy: true},
		{Time: "2027-01-07T21:00:00Z", Date: thursday, Hours: "3:00–4:00 PM", State: calls.Soon, Opened: true},
		{Time: "2027-01-08T15:00:00Z", Date: "Friday, January 8", Hours: "9:00–10:00 AM", State: calls.Soon, Opened: true},
		{Time: "2027-01-08T16:00:00Z", Date: "Friday, January 8", Hours: "10:00–11:00 AM", State: calls.Soon, Opened: true, Busy: true},
		{Time: "2027-01-11T15:00:00Z", Date: "Monday, January 11", Hours: "9:00–10:00 AM", State: calls.Held, Opened: true, Call: ofHana},
		{Time: "2027-01-12T22:00:00Z", Date: "Tuesday, January 12", Hours: "4:00–5:00 PM", State: calls.Open, Opened: true},
		{Time: "2027-01-13T15:00:00Z", Date: "Wednesday, January 13", Hours: "9:00–10:00 AM", State: calls.Held, Call: ofLena},
	}
	same(t, r.list(t).Times, want)
	// The hour that stig's call began in is over, and the rest of it is not.
	r.clock.set(at(7, 12))
	same(t, r.list(t).Times[0], want[2])
}

// R-AL85-QMOB
func TestListTimesTellsHowGoogleAnswers(t *testing.T) {
	refusal := func(operation string) *tools.Refusal {
		return &tools.Refusal{Operation: operation, Status: 403, Error: "madeUpReason", Description: "made-up words"}
	}
	for name, x := range map[string]struct {
		fails           map[string]reply
		calendar, gmail tools.Contact
	}{
		"working":        {nil, tools.Contact{State: calls.GoogleWorking}, tools.Contact{State: calls.GoogleWorking}},
		"calendar no":    {map[string]reply{opList: refusing}, tools.Contact{State: calls.GoogleRefusing, Refusal: refusal("events.list")}, tools.Contact{State: calls.GoogleWorking}},
		"gmail no":       {map[string]reply{opSend: refusing}, tools.Contact{State: calls.GoogleWorking}, tools.Contact{State: calls.GoogleRefusing, Refusal: refusal("messages.send")}},
		"calendar fails": {map[string]reply{opList: {status: 503}}, tools.Contact{State: calls.GoogleUnavailable}, tools.Contact{State: calls.GoogleWorking}},
		"gmail fails":    {map[string]reply{opSend: {status: 503}}, tools.Contact{State: calls.GoogleWorking}, tools.Contact{State: calls.GoogleUnavailable}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, morning)
			held := r.hold(t, at(11, 9), "hana", "")
			before := r.list(t)
			same(t, []tools.Contact{before.Calendar, before.Gmail}, []tools.Contact{{State: calls.GoogleWorking}, {State: calls.GoogleUnknown}})
			for operation, answer := range x.fails {
				r.google.fail(operation, answer)
			}
			_, _ = r.engine.Confirm(context.Background(), held.Link) // which has Gmail take an email
			got := r.list(t)
			same(t, []tools.Contact{got.Calendar, got.Gmail}, []tools.Contact{x.calendar, x.gmail})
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
		// Of today the hours from 9 and from 10 have begun, and the settings leave
		// the weekend out.
		"some that cannot be opened": {tools.TimesArgs{From: "2027-03-08", To: "2027-03-14", Days: []tools.Day{"monday", "saturday", "sunday"}, StartHour: 9, EndHour: 12}, asSet, []time.Time{march(8, 17)}},
		"all gone by":                {tools.TimesArgs{From: "2027-03-08", To: "2027-03-08", Days: week, StartHour: 9, EndHour: 11}, asSet, []time.Time{}},
		"all of a weekend":           {tools.TimesArgs{From: "2027-03-13", To: "2027-03-14", Days: []tools.Day{"saturday", "sunday"}, StartHour: 9, EndHour: 12}, asSet, []time.Time{}},
		// The clocks go from 2 to 3, so there is no hour from 2.
		"an hour the clocks skip": {tools.TimesArgs{From: "2027-03-14", To: "2027-03-14", Days: []tools.Day{"sunday"}, StartHour: 2, EndHour: 4}, allHours, []time.Time{march(14, 8)}},
	}
}

// R-IUTG-RX45 R-IW1D-5OUU
func TestOpenTimesOpensTheHoursItCovers(t *testing.T) {
	for name, x := range covering() {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, monday, x.option)
			got := answer[tools.OpenResult](t, r, "open_times", x.args)
			same(t, r.opened(t), x.hours)
			same(t, got.Times, ids(x.hours))
			same(t, got.Changed, len(x.hours))
			same(t, got.Refused, []string{})
		})
	}
}

// R-IUTG-RX45 R-IW1D-5OUU
func TestCloseTimesClosesTheHoursItCovers(t *testing.T) {
	for name, x := range covering() {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, monday, x.option)
			r.open(t, month()...)
			r.hold(t, march(19, 16), "hana", "") // an hour with a person on it is closed too
			got := answer[tools.ChangeResult](t, r, "close_times", x.args)
			same(t, r.opened(t), without(month(), x.hours))
			same(t, got.Times, ids(x.hours))
			same(t, got.Changed, len(x.hours))
		})
	}
}

// R-IUTG-RX45 R-IW1D-5OUU
func TestChangesOfSomeOfTheHours(t *testing.T) {
	r := newRig(t, monday)
	covered := ofFortnight()
	// A call, an appointment of the owner's and a hold are in the way of three. Of
	// the hours open before, one is busy and the last two are not covered.
	r.schedule(t, covered[2], "sven", "")
	r.hold(t, covered[5], "hana", "")
	r.google.add("dentist", covered[3].Add(30*time.Minute), covered[4].Add(time.Hour))
	if _, err := r.store.Close(context.Background(), []time.Time{covered[2], covered[5]}); err != nil {
		t.Fatal(err)
	}
	others := []time.Time{march(12, 18), march(16, 15)}
	r.open(t, covered[1], covered[3], others[0], others[1])
	refused := []time.Time{covered[2], covered[4], covered[5]}
	// The second time every hour is already so.
	for _, changed := range []int{2, 0} {
		same(t, answer[tools.OpenResult](t, r, "open_times", fortnight), tools.OpenResult{Zone: "America/Chicago", Times: ids(covered), Changed: changed, Refused: ids(refused)})
		same(t, r.opened(t), []time.Time{covered[0], covered[1], others[0], covered[3], others[1], covered[6]})
	}
	for _, changed := range []int{4, 0} {
		same(t, answer[tools.ChangeResult](t, r, "close_times", fortnight), tools.ChangeResult{Zone: "America/Chicago", Times: ids(covered), Changed: changed})
		same(t, r.opened(t), others)
	}
}

// R-IX99-JGLJ
func TestAnswersGiveTheOwnersZone(t *testing.T) {
	nothing := tools.TimesArgs{From: "2027-03-10", To: "2027-03-10", Days: []tools.Day{"monday"}, StartHour: 20, EndHour: 21}
	covers := nothing
	covers.To, covers.Days = "2027-03-14", []tools.Day{"sunday"}
	for _, zone := range []string{"Asia/Tokyo", "America/New_York"} {
		r := newRig(t, monday, func(r *rig, cfg *calls.Config) { weekends(r, cfg); cfg.Settings.TimeZone = zone })
		for _, args := range []tools.TimesArgs{covers, nothing} {
			same(t, answer[tools.OpenResult](t, r, "open_times", args).Zone, zone)
			same(t, answer[tools.ChangeResult](t, r, "close_times", args).Zone, zone)
		}
		call := r.schedule(t, march(16, 15), "sven", "")
		list := r.list(t)
		moved := answer[tools.CallResult](t, r, "move_call", tools.MoveArgs{Call: call.ID, Time: when.ID(march(17, 15))})
		long := answer[tools.CallResult](t, r, "set_call_length", tools.LengthArgs{Call: call.ID, Minutes: 90})
		same(t, []string{list.Zone, moved.Zone, long.Zone}, []string{zone, zone, zone})
		same(t, []string{list.Times[0].Call.Zone, moved.Call.Zone, long.Call.Zone}, []string{"America/Denver", "America/Denver", "America/Denver"})
	}
}

// R-4YGU-YUF0 R-KQU6-FHFI
func TestCancelCall(t *testing.T) {
	r := newRig(t, morning)
	started := r.schedule(t, at(7, 9), "stig", "")
	booking := r.lengthen(t, r.schedule(t, at(11, 12), "sven", ""), 90)
	r.clock.set(at(7, 9))
	held := r.hold(t, at(12, 9), "hana", "")
	same(t, answer[tools.CancelResult](t, r, "cancel_call", tools.CallArgs{Call: booking.ID}),
		tools.CancelResult{Call: booking.ID, Time: "2027-01-11T18:00:00Z", Date: "Monday, January 11", Hours: "12:00–1:30 PM"})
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

// R-ASJK-194H
func TestMoveCall(t *testing.T) {
	r := newRig(t, morning)
	booking := r.unsent(t, at(12, 9), at(11, 9), "sven")
	booking = r.lengthen(t, booking, 90)
	details := *r.list(t).Times[0].Call
	same(t, details.LinkNotSent, true)
	for _, x := range []struct {
		start       time.Time
		date, hours string
	}{
		{at(11, 14), "Monday, January 11", "2:00–3:30 PM"},
		{at(16, 23), "Saturday, January 16", "11:00 PM–12:30 AM"}, // an hour he cannot open
		{at(16, 23), "Saturday, January 16", "11:00 PM–12:30 AM"}, // the one it has
	} {
		details.Time, details.Date, details.Hours = when.ID(x.start), x.date, x.hours
		same(t, answer[tools.CallResult](t, r, "move_call", tools.MoveArgs{Call: booking.ID, Time: details.Time}), tools.CallResult{Zone: "America/Chicago", Call: details})
		r.stands(t, booking.ID, x.start, 90)
	}
	for _, text := range []string{"", "tomorrow", "2027-01-12", "2027-01-12T09:00:00-06:00", "2027-01-12T15:00:00.0Z"} {
		r.refused(t, owner, "move_call", tools.MoveArgs{Call: booking.ID, Time: text}, tools.RefusalInvalid, tools.RefusePast)
	}
	r.stands(t, booking.ID, at(16, 23), 90)
}

// R-ASJK-194H
func TestSetCallLength(t *testing.T) {
	r := newRig(t, morning)
	booking := r.schedule(t, at(11, 9), "sven", "")
	details := *r.list(t).Times[0].Call
	for _, x := range []struct {
		minutes int
		hours   string
	}{{calls.LengthStep, "9:00–9:30 AM"}, {90, "9:00–10:30 AM"}, {calls.MaxLength, "9:00 AM–9:00 AM"}} {
		details.Minutes, details.Hours = x.minutes, x.hours
		same(t, answer[tools.CallResult](t, r, "set_call_length", tools.LengthArgs{Call: booking.ID, Minutes: x.minutes}), tools.CallResult{Zone: "America/Chicago", Call: details})
		r.stands(t, booking.ID, at(11, 9), x.minutes)
	}
	for _, minutes := range []int{-calls.LengthStep, 0, 1, calls.LengthStep - 1, calls.LengthStep + 15, calls.MaxLength + calls.LengthStep} {
		r.refused(t, owner, "set_call_length", tools.LengthArgs{Call: booking.ID, Minutes: minutes}, tools.RefusalInvalid, tools.RefuseLength)
	}
	r.stands(t, booking.ID, at(11, 9), calls.MaxLength)
}
