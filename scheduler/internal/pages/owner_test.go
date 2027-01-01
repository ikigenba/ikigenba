package pages_test

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// R-85ZS-AYIE
func TestOwnerOnly(t *testing.T) {
	f := newFixture(t, noon)
	call := f.schedule(at(2027, time.January, 4, 9), "Dana Green", ownerZ)
	opened := at(2027, time.January, 5, 9)
	f.open(opened)
	records := f.records()
	form := url.Values{"close": {when.ID(opened)}, "date": {"2027-01-06"}, "hour": {"9"}, "minutes": {"90"}}.Encode()
	for _, target := range []string{
		"/owner", "/owner/", "/owner/times", "/owner/move?call=" + call.ID, "/owner/length?call=" + call.ID, "/owner/cancel?call=" + call.ID, "/owner/nope",
	} {
		signIn := "https://auth.example.test/?return=" + url.QueryEscape(origin+target)
		f.wantRedirect(f.get(target), http.StatusFound, signIn)
		f.wantRedirect(f.do(http.MethodHead, target, ""), http.StatusFound, signIn)
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			f.wantRedirect(f.do(method, target, form), http.StatusSeeOther, "/owner")
		}
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
			f.want(f.do(method, target, form, another), "not-owner", data{"CalendarURL": siteURL})
		}
		w := f.do(http.MethodPost, target, form, asOwner, header("Origin", "https://elsewhere.example.test"))
		if w.Code != http.StatusForbidden || mediaType(w) != "text/plain" || strings.TrimSpace(w.Body.String()) != urls.CrossOrigin {
			t.Errorf("%s from elsewhere is answered %d %q", target, w.Code, w.Body)
		}
	}
	if after := f.records(); !reflect.DeepEqual(after, records) {
		t.Errorf("the records went from %+v to %+v", records, after)
	}
}

// screen is what the owner's page is to show. Every booking is on each hour it
// takes, and an hour that none of this names is empty or none.
type screen struct {
	calendar, gmail  string // working and unknown when empty
	weeks            []time.Time
	bookings         []store.Booking
	open, soon, busy []time.Time
	call             string // the id in the address
	week             string // the one that shows the details of that call, empty for none
	outcome          data   // on those details, and otherwise on the screen
}

// data is what the template is to be given for s.
func (f *fixture) data(s screen) data {
	set := f.settings
	grid := when.Grid{Open: set.OpenHour, Close: set.CloseHour, First: set.FirstDay, Last: set.LastDay, Zone: zoneOf(ownerZ)}
	among := func(hours []time.Time, start time.Time) bool { return slices.ContainsFunc(hours, start.Equal) }
	cellOf := func(start time.Time) data {
		c := data{"State": "none", "ID": when.ID(start), "When": when.At(start, start.Add(time.Hour), grid.Zone), "Busy": among(s.busy, start)}
		switch {
		case among(s.open, start):
			c["State"] = "open"
		case among(s.soon, start):
			c["State"] = "soon"
		case grid.CanOpen(start, f.now()):
			c["State"] = "empty"
		}
		for _, b := range s.bookings {
			if start.Before(b.End()) && start.Add(time.Hour).After(b.Start) {
				c["State"], c["Name"], c["URL"], c["NotSent"], c["Selected"] = b.State, b.Name, "/owner?call="+b.ID, b.NotSent, b.ID == s.call
			}
		}
		return c
	}
	weeks := []data{}
	for _, monday := range s.weeks {
		var dates []time.Time
		days, hours := []data{}, []data{}
		for i := range 7 {
			date := monday.AddDate(0, 0, i)
			if n := (int(set.FirstDay) + 6) % 7; i < n || i > (int(set.LastDay)+6)%7 {
				continue
			}
			dates = append(dates, date)
			days = append(days, data{"Weekday": date.Weekday().String(), "Month": date.Month().String(), "Day": date.Day()})
		}
		for hour := set.OpenHour; hour < set.CloseHour; hour++ {
			row := []data{}
			for _, date := range dates {
				if start, ok := grid.Hour(date, hour); ok {
					row = append(row, cellOf(start))
				} else {
					row = append(row, data{"State": "none"})
				}
			}
			hours = append(hours, data{"Hour": hourWords(hour), "Cells": row})
		}
		week := data{"ID": monday.Format(time.DateOnly), "Days": days, "Hours": hours, "Selected": nil}
		if week["ID"] == s.week {
			for _, b := range s.bookings {
				if b.ID == s.call {
					week["Selected"] = f.details(b, s.outcome)
				}
			}
		}
		weeks = append(weeks, week)
	}
	d := data{
		"Zone": when.CentralTime, "TimesURL": "/owner/times", "Weeks": weeks, "Outcome": nil,
		"Calendar": cmp.Or(s.calendar, calls.GoogleWorking), "Gmail": cmp.Or(s.gmail, calls.GoogleUnknown),
	}
	if s.week == "" && s.outcome != nil {
		d["Outcome"] = s.outcome
	}
	return d
}

// details are those of a booking, as the template's comment defines them.
func (f *fixture) details(b store.Booking, outcome data) data {
	zone := zoneOf(ownerZ)
	first, _, _ := strings.Cut(b.Name, " ")
	d := data{
		"Name": b.Name, "FirstName": first, "When": when.At(b.Start, b.End(), zone), "Email": b.Email,
		"Phone": b.Phone, "PhoneDial": settings.Dial(b.Phone), "Note": b.Note, "NotSent": b.NotSent, "Until": nil, "Outcome": nil,
		"MoveURL": "", "LengthURL": "", "CancelURL": "",
		"MoveDate": b.Start.In(zone).Format(time.DateOnly), "MoveFirst": f.now().In(zone).Format(time.DateOnly),
	}
	if b.State == store.Held {
		d["Until"] = when.Ends(b.HoldEnds, f.now(), zone)
	} else if b.Start.After(f.now()) {
		d["MoveURL"], d["LengthURL"], d["CancelURL"] = "/owner/move?call="+b.ID, "/owner/length?call="+b.ID, "/owner/cancel?call="+b.ID
	}
	if outcome != nil {
		d["Outcome"] = outcome
	}
	hours, lengths := []data{}, []data{}
	for hour := range 24 {
		hours = append(hours, data{"Value": strconv.Itoa(hour), "Hour": hourWords(hour), "Selected": hour == b.Start.In(zone).Hour()})
	}
	for half := 1; half <= 48; half++ {
		lengths = append(lengths, data{"Value": half * 30, "Hours": half / 2, "Minutes": half % 2 * 30, "Selected": half*30 == b.Minutes})
	}
	d["MoveHours"], d["Lengths"] = hours, lengths
	return d
}

// hourWords is an hour of the day, such as 9 AM.
func hourWords(hour int) string {
	return time.Date(2027, time.January, 1, hour, 0, 0, 0, time.UTC).Format("3 PM")
}

// mondays is n Mondays, a week apart.
func mondays(year int, month time.Month, day, n int) []time.Time {
	var list []time.Time
	for i := range n {
		list = append(list, time.Date(year, month, day+7*i, 0, 0, 0, 0, time.UTC))
	}
	return list
}

// R-IAX9-OGKM R-MFHU-FA7F R-IEKY-TRSP R-7RL6-OYN5
func TestOwnerScreen(t *testing.T) {
	now := at(2026, time.December, 30, 12) // a Wednesday
	f := newFixture(t, at(2026, time.December, 21, 12))
	passed := f.schedule(at(2026, time.December, 28, 9), "Pat Past", "Asia/Tokyo")
	f.open(at(2026, time.December, 28, 11)) // over, so nothing is on it
	f.setClock(now)
	soon, soonBusy := at(2026, time.December, 31, 9), at(2026, time.December, 31, 10)
	open, openBusy, emptyBusy := at(2027, time.January, 5, 9), at(2027, time.January, 5, 10), at(2027, time.January, 5, 11)
	f.open(soon, soonBusy, open, openBusy)
	shut := f.schedule(at(2027, time.January, 7, 16), "Cam Closed", ownerZ)
	if _, err := f.store.Cancel(context.Background(), shut.ID, true); err != nil {
		t.Fatal(err)
	}
	held := f.hold(at(2027, time.January, 11, 9), "Dana <Green> Jones", "Asia/Tokyo")
	// It was for another day, and the email with its new time was refused.
	unsent := f.schedule(at(2027, time.January, 13, 9), "Sam Reed", "Asia/Tokyo")
	f.change(unsent, at(2027, time.January, 12, 9), 90)
	f.waiting(store.Refused)
	unsent = f.booking(unsent.ID)
	plain := f.schedule(at(2027, time.January, 14, 9), "Kim Lee", ownerZ)
	hidden := f.change(f.schedule(at(2027, time.January, 15, 9), "Hal Hidden", ownerZ), at(2027, time.January, 16, 9), 60)
	if !unsent.NotSent || plain.NotSent {
		t.Fatalf("not sent: %t and %t", unsent.NotSent, plain.NotSent)
	}
	f.google.remove(shut.ID)
	f.google.add("dentist", openBusy, emptyBusy.Add(time.Hour))
	f.google.add("train", soonBusy, soonBusy.Add(time.Hour))
	f.google.add("lunch", held.Start, held.Start.Add(30*time.Minute))
	f.google.add("visit", at(2027, time.January, 12, 10), at(2027, time.January, 12, 11))

	base := screen{
		weeks: mondays(2026, time.December, 28, 4), bookings: []store.Booking{passed, held, unsent, plain},
		open: []time.Time{open, openBusy, shut.Start, at(2027, time.January, 13, 9), at(2027, time.January, 15, 9)}, soon: []time.Time{soon, soonBusy},
		busy: []time.Time{openBusy, emptyBusy, soonBusy, held.Start, at(2027, time.January, 12, 10)},
	}
	for _, target := range []string{"/owner", "/owner?call=nobody", "/owner?call=" + shut.ID, "/owner?call=" + hidden.ID} {
		f.want(f.get(target, asOwner), "owner", f.data(base))
	}
	for _, c := range []struct {
		b    store.Booking
		week string
	}{{held, "2027-01-11"}, {unsent, "2027-01-11"}, {plain, "2027-01-11"}, {passed, "2026-12-28"}} {
		s := base
		s.call, s.week = c.b.ID, c.week
		f.want(f.get("/owner?call="+c.b.ID, asOwner), "owner", f.data(s))
	}
	// Now the hold ends tomorrow, which is today in UTC already.
	f.setClock(at(2026, time.December, 30, 23))
	late := f.hold(at(2027, time.January, 6, 9), "Lee Late", ownerZ)
	s := screen{weeks: base.weeks, bookings: []store.Booking{passed, late, unsent, plain}, open: append(base.open, held.Start), soon: base.soon, busy: base.busy, call: late.ID, week: "2027-01-04"}
	f.want(f.get("/owner?call="+late.ID, asOwner), "owner", f.data(s))
	s.call, s.week = plain.ID, "2027-01-11"
	f.want(f.get("/owner?call="+plain.ID, asOwner), "owner", f.data(s))
}

// R-IAX9-OGKM R-MFHU-FA7F
func TestOwnerScreenTellsOfGoogle(t *testing.T) {
	f := newFixture(t, noon)
	held := f.hold(at(2027, time.January, 5, 9), "Dana Green", ownerZ)
	busy := at(2027, time.January, 6, 9)
	f.google.add("dentist", busy, busy.Add(time.Hour))
	s := screen{weeks: mondays(2026, time.December, 28, 4), bookings: []store.Booking{held}, busy: []time.Time{busy}}
	f.want(f.get("/owner", asOwner), "owner", f.data(s))

	// Confirming has Gmail take an email.
	for _, c := range []struct {
		status int
		gmail  string
	}{{http.StatusForbidden, calls.GoogleRefusing}, {http.StatusServiceUnavailable, calls.GoogleUnavailable}} {
		f.google.fail(opSend, c.status)
		_, _ = f.engine.Confirm(context.Background(), held.Link)
		s.gmail, s.bookings = c.gmail, []store.Booking{f.booking(held.ID)}
		f.want(f.get("/owner", asOwner), "owner", f.data(s))
	}
	// Without the calendar nothing is busy.
	s.busy = nil
	for status, calendar := range map[int]string{http.StatusForbidden: calls.GoogleRefusing, http.StatusServiceUnavailable: calls.GoogleUnavailable} {
		f.google.fail(opList, status)
		s.calendar = calendar
		f.want(f.get("/owner", asOwner), "owner", f.data(s))
	}
}

// R-IAX9-OGKM R-MFHU-FA7F
func TestOwnerScreenWeeks(t *testing.T) {
	// Both start on a Saturday, and 21 days on is one too.
	f := newFixture(t, at(2027, time.January, 9, 12))
	f.want(f.get("/owner", asOwner), "owner", f.data(screen{weeks: mondays(2027, time.January, 11, 3)}))

	// The clocks skip 2 AM on Sunday 2027-03-14.
	f = newFixture(t, at(2027, time.March, 6, 12), func(s *settings.Settings) {
		s.FirstDay, s.LastDay, s.OpenHour, s.CloseHour = time.Saturday, time.Sunday, 0, 24
	})
	f.want(f.get("/owner", asOwner), "owner", f.data(screen{weeks: mondays(2027, time.March, 1, 4)}))
}

// R-IEKY-TRSP R-MFHU-FA7F
func TestDetailsOfACallInTwoWeeks(t *testing.T) {
	f := newFixture(t, noon, func(s *settings.Settings) { s.LastDay, s.OpenHour, s.CloseHour = time.Sunday, 0, 24 })
	first := at(2027, time.January, 10, 23) // a Sunday in the owner's zone, a Monday in UTC
	call := f.change(f.schedule(first, "Dana Green", "Asia/Tokyo"), first, 120)
	f.want(f.get("/owner?call="+call.ID, asOwner), "owner", f.data(screen{
		weeks: mondays(2026, time.December, 28, 4), bookings: []store.Booking{call}, call: call.ID, week: "2027-01-04",
	}))
}

// opened are the hours that are open.
func (f *fixture) opened() []time.Time {
	f.t.Helper()
	var opened []time.Time
	for _, hour := range f.records() {
		if hour.Opened {
			opened = append(opened, hour.Start)
		}
	}
	return opened
}

// R-VSF0-4GSB R-6ILM-6CLB
func TestOwnerTimes(t *testing.T) {
	f := newFixture(t, noon)
	friday, saturday := at(2027, time.January, 8, 16), at(2027, time.January, 9, 10)
	sunday := at(2027, time.January, 10, 23) // a Monday in UTC
	busy := at(2027, time.January, 5, 9)
	f.open(sunday)
	f.google.add("dentist", busy.Add(30*time.Minute), busy.Add(time.Hour))
	post := func(field string, hour time.Time) *httptest.ResponseRecorder {
		return f.do(http.MethodPost, "/owner/times", url.Values{field: {when.ID(hour)}}.Encode(), asOwner)
	}
	opened := func(want ...time.Time) {
		t.Helper()
		if got := f.opened(); !slices.EqualFunc(got, want, time.Time.Equal) {
			t.Errorf("%v are open, want %v", got, want)
		}
	}
	shown := screen{weeks: mondays(2026, time.December, 28, 4), busy: []time.Time{busy}}
	outcome := func(w *httptest.ResponseRecorder, result string, hour time.Time) {
		t.Helper()
		shown.open = []time.Time{friday}
		shown.outcome = data{"Action": "open", "Result": result, "Hours": []when.Moment{when.At(hour, hour.Add(time.Hour), zoneOf(ownerZ))}}
		f.wantOutcome(w, shown)
	}

	f.wantRedirect(post("open", friday), http.StatusSeeOther, "/owner#week-2027-01-04")
	opened(friday, sunday)
	for _, hour := range []time.Time{saturday, noon} {
		f.wantRedirect(post("open", hour), http.StatusSeeOther, "/owner")
		opened(friday, sunday)
	}
	f.wantRedirect(f.do(http.MethodPost, "/owner/times", "open=tomorrow", asOwner), http.StatusSeeOther, "/owner")
	outcome(post("open", busy), "busy", busy)
	opened(friday, sunday)
	f.google.fail(opList, http.StatusServiceUnavailable)
	w := post("open", saturday.AddDate(0, 0, -2))
	f.google.fail(opList, 0)
	outcome(w, "unread", saturday.AddDate(0, 0, -2))
	opened(friday, sunday)

	f.wantRedirect(post("close", sunday), http.StatusSeeOther, "/owner#week-2027-01-04")
	opened(friday)
	f.wantRedirect(post("close", friday), http.StatusSeeOther, "/owner#week-2027-01-04")
	opened()
}

// wantOutcome follows w, the answer to something the owner pressed, to the screen
// it leads to, which is to be s.
func (f *fixture) wantOutcome(w *httptest.ResponseRecorder, s screen) {
	f.t.Helper()
	location, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		f.t.Fatal(err)
	}
	fragment := "outcome"
	if s.week != "" {
		fragment = "details"
	}
	if w.Code != http.StatusSeeOther || location.Host != "" || location.Path != "/owner" || location.Fragment != fragment {
		f.t.Fatalf("answered %d to %s, want the screen at %s", w.Code, location, fragment)
	}
	f.want(f.get(location.RequestURI(), asOwner), "owner", f.data(s))
}

// press posts one of the forms of a call's details.
func (f *fixture) press(action, call string, form url.Values) *httptest.ResponseRecorder {
	return f.do(http.MethodPost, "/owner/"+action+"?call="+call, form.Encode(), asOwner)
}

// wantCall fails unless a call and its event have that start and length.
func (f *fixture) wantCall(id string, start time.Time, minutes int) {
	f.t.Helper()
	b := f.booking(id)
	if !b.Start.Equal(start) || b.Minutes != minutes {
		f.t.Errorf("the call is at %v for %d minutes, want %v for %d", b.Start, b.Minutes, start, minutes)
	}
	if e := f.google.event(id); !e.start.Equal(start) || !e.end.Equal(b.End()) {
		f.t.Errorf("the event is from %v to %v, want %v to %v", e.start, e.end, start, b.End())
	}
}

// R-IFSV-7JJE
func TestOwnerChangesACall(t *testing.T) {
	f := newFixture(t, noon)
	first := at(2027, time.January, 4, 9)
	id := f.schedule(first, "Dana Green", "Asia/Tokyo").ID
	for _, c := range []struct {
		date, hour string
		start      time.Time
	}{
		{"2027-01-08", "16", at(2027, time.January, 8, 16)},
		{"2027-01-10", "0", at(2027, time.January, 10, 0)}, // a Sunday, outside the hours
		{"2027-01-10", "23", at(2027, time.January, 10, 23)},
		{"2027-11-07", "1", time.Date(2027, time.November, 7, 6, 0, 0, 0, time.UTC)}, // the first of two
	} {
		if w := f.press("move", id, url.Values{"date": {c.date}, "hour": {c.hour}}); w.Code != http.StatusSeeOther {
			t.Errorf("answered %d", w.Code)
		}
		f.wantCall(id, c.start, 60)
	}
	start := at(2027, time.January, 4, 9)
	f.press("move", id, url.Values{"date": {"2027-01-04"}, "hour": {"9"}})
	for _, minutes := range []int{90, 1440, 30} {
		f.press("length", id, url.Values{"minutes": {strconv.Itoa(minutes)}})
		f.wantCall(id, start, minutes)
	}

	// Fields that give no start.
	call := f.booking(id)
	gone := screen{
		weeks: mondays(2026, time.December, 28, 4), bookings: []store.Booking{call}, call: id, week: "2027-01-04",
		outcome: data{"Action": "move", "Result": "past", "Name": call.Name, "When": when.At(call.Start, call.End(), zoneOf(ownerZ)), "Hidden": false},
	}
	for _, form := range []url.Values{
		{}, {"date": {"2027-01-05"}}, {"hour": {"9"}}, {"date": {"2027-1-5"}, "hour": {"9"}}, {"date": {"2027-02-30"}, "hour": {"9"}},
		{"date": {"2027-01-05"}, "hour": {"24"}}, {"date": {"2027-01-05"}, "hour": {"-1"}}, {"date": {"2027-01-05"}, "hour": {"9 AM"}},
		{"date": {"2027-01-05"}, "hour": {"09"}}, {"date": {"2027-01-05"}, "hour": {"+9"}},
		{"date": {"2027-03-14"}, "hour": {"2"}}, // which the clocks skip
	} {
		f.wantOutcome(f.press("move", id, form), gone)
		f.wantCall(id, start, 30)
	}
	for _, minutes := range []string{"", "0", "-30", "45", "1470", "long", "090", "+90"} {
		f.wantRedirect(f.press("length", id, url.Values{"minutes": {minutes}}), http.StatusSeeOther, "/owner")
		f.wantCall(id, start, 30)
	}
	f.wantRedirect(f.press("move", "nobody", url.Values{"date": {"2027-01-05"}, "hour": {"9"}}), http.StatusSeeOther, "/owner")
	f.wantRedirect(f.press("move", "nobody", nil), http.StatusSeeOther, "/owner")
	f.wantRedirect(f.press("length", "nobody", url.Values{"minutes": {"90"}}), http.StatusSeeOther, "/owner")
}

// R-6ILM-6CLB
func TestOutcomes(t *testing.T) {
	first, busy, taken := at(2027, time.January, 4, 9), at(2027, time.January, 4, 11), at(2027, time.January, 4, 13)
	saturday, yesterday := at(2027, time.January, 9, 9), at(2026, time.December, 27, 20)
	to := func(date, hour string) url.Values { return url.Values{"date": {date}, "hour": {hour}} }
	long := func(minutes string) url.Values { return url.Values{"minutes": {minutes}} }
	for name, c := range map[string]struct {
		on      time.Time // where the call is, the first hour when zero
		before  func(f *fixture, id string)
		action  string
		form    url.Values
		fails   string // the operation Google fails then
		status  int
		result  string
		start   time.Time // that the outcome tells, the call's own when zero
		minutes int       // the same
		hidden  bool      // whether no cell is the call's then
		week    string    // the first that has one, that of the first hour when empty
	}{
		"moved":                     {action: "move", form: to("2027-01-05", "10"), result: "done"},
		"moved out of sight":        {action: "move", form: to("2027-01-09", "10"), result: "done", hidden: true},
		"moved out of the hours":    {action: "move", form: to("2027-01-05", "20"), result: "done", hidden: true},
		"moved past the last week":  {action: "move", form: to("2027-01-26", "10"), result: "done", hidden: true},
		"moved into the last week":  {action: "move", form: to("2027-01-20", "10"), result: "done", week: "2027-01-18"},
		"moved into sight":          {on: saturday, action: "move", form: to("2027-01-05", "10"), result: "done"},
		"longer":                    {action: "length", form: long("90"), result: "done"},
		"longer out of sight":       {on: saturday, action: "length", form: long("90"), result: "done", hidden: true},
		"longer out of the hours":   {on: at(2027, time.January, 5, 17), action: "length", form: long("90"), result: "done", hidden: true},
		"longer past the last week": {on: at(2027, time.January, 25, 9), action: "length", form: long("90"), result: "done", hidden: true},
		"longer into the hours":     {on: at(2027, time.January, 5, 8), action: "length", form: long("90"), result: "done"},
		"longer into the next day":  {on: at(2027, time.January, 5, 20), action: "length", form: long("1440"), result: "done"},
		"longer from a hidden day":  {on: at(2027, time.January, 10, 20), action: "length", form: long("1440"), result: "done", week: "2027-01-11"},
		"longer into a hidden day":  {on: at(2027, time.January, 8, 20), action: "length", form: long("1440"), result: "done", hidden: true},
		"longer from a shown hour":  {on: at(2027, time.January, 8, 12), action: "length", form: long("1440"), result: "done"},
		"longer until the morning":  {on: at(2027, time.January, 5, 20), action: "length", form: long("780"), result: "done", hidden: true},
		"longer out of the weeks":   {on: at(2027, time.January, 24, 20), action: "length", form: long("1440"), result: "done", hidden: true},
		"longer since yesterday":    {on: yesterday, before: func(f *fixture, id string) { f.change(f.booking(id), yesterday, 1440) }, action: "length", form: long("90"), result: "begun", week: "2026-12-28"},
		"longer up to the hours":    {on: at(2027, time.January, 5, 7), action: "length", form: long("120"), result: "done", hidden: true},
		"moved onto an appointment": {action: "move", form: to("2027-01-04", "11"), result: "busy", start: busy},
		"moved from out of sight":   {on: saturday, action: "move", form: to("2027-01-04", "11"), result: "busy", start: busy, hidden: true},
		"longer into one":           {action: "length", form: long("150"), result: "busy", minutes: 150},
		"moved onto a call":         {action: "move", form: to("2027-01-04", "13"), result: "taken", start: taken},
		"longer into a call":        {on: at(2027, time.January, 4, 12), action: "length", form: long("90"), result: "taken", minutes: 90},
		"moved once begun":          {before: func(f *fixture, _ string) { f.setClock(first) }, action: "move", form: to("2027-01-05", "10"), result: "begun"},
		"longer once over":          {before: func(f *fixture, _ string) { f.setClock(first.Add(90 * time.Minute)) }, action: "length", form: long("90"), result: "begun"},
		"moved two days later":      {before: func(f *fixture, _ string) { f.setClock(at(2027, time.January, 6, 12)) }, action: "move", form: to("2027-01-12", "10"), result: "begun"},
		"moved a week later":        {before: func(f *fixture, _ string) { f.setClock(first.AddDate(0, 0, 7)) }, action: "move", form: to("2027-01-12", "10"), result: "begun", hidden: true},
		"moved once cancelled":      {before: (*fixture).cancel, action: "move", form: to("2027-01-05", "10"), result: "gone", hidden: true},
		"longer once cancelled":     {before: (*fixture).cancel, action: "length", form: long("90"), result: "gone", hidden: true},
		"moved to the past":         {action: "move", form: to("2026-12-28", "9"), result: "past"},
		"moved unread":              {action: "move", form: to("2027-01-05", "10"), fails: opList, status: 503, result: "unread"},
		"longer unread":             {action: "length", form: long("90"), fails: opList, status: 403, result: "unread"},
		"moved and refused":         {action: "move", form: to("2027-01-05", "10"), fails: opPatch, status: 400, result: "refused"},
		"longer and refused":        {action: "length", form: long("90"), fails: opPatch, status: 403, result: "refused"},
		"moved with no answer":      {action: "move", form: to("2027-01-05", "10"), fails: opPatch, status: 503, result: "unsure"},
		"longer with no answer":     {action: "length", form: long("90"), fails: opPatch, status: 503, result: "unsure"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, noon)
			call := f.schedule(first, "Dana Green", "Asia/Tokyo")
			if !c.on.IsZero() {
				call = f.change(call, c.on, 60)
			}
			other := f.schedule(taken, "Sam Reed", ownerZ)
			f.google.add("dentist", busy, busy.Add(time.Hour))
			if c.before != nil {
				c.before(f, call.ID)
			}
			if c.fails != "" {
				f.google.fail(c.fails, c.status)
			}
			w := f.press(c.action, call.ID, c.form)
			f.google.fail(c.fails, 0)

			call = f.booking(call.ID)
			told := call
			if !c.start.IsZero() {
				told.Start = c.start
			}
			told.Minutes = cmp.Or(c.minutes, told.Minutes)
			s := screen{weeks: mondays(2026, time.December, 28, 4), bookings: []store.Booking{other}, busy: []time.Time{busy}, call: call.ID}
			switch {
			case !f.now().Before(first.AddDate(0, 0, 7)):
				s.weeks = mondays(2027, time.January, 11, 4)
			case !f.now().Before(first):
				s.weeks = mondays(2027, time.January, 4, 4)
			}
			if call.State == store.Scheduled {
				s.bookings = append(s.bookings, call)
			}
			if !c.hidden {
				s.week = cmp.Or(c.week, "2027-01-04")
			}
			if !call.Start.Equal(first) || c.hidden {
				s.open = []time.Time{first}
			}
			s.outcome = data{"Action": c.action, "Result": c.result, "Name": call.Name, "When": when.At(told.Start, told.End(), zoneOf(ownerZ)), "Hidden": c.hidden}
			f.wantOutcome(w, s)
		})
	}
}

// cancel cancels a call as its visitor, event and all.
func (f *fixture) cancel(id string) {
	f.t.Helper()
	if _, err := f.store.Cancel(context.Background(), id, false); err != nil {
		f.t.Fatal(err)
	}
	f.google.remove(id)
}

// R-6ILM-6CLB
func TestOutcomeOfAHold(t *testing.T) {
	f := newFixture(t, noon)
	held := f.hold(at(2027, time.January, 4, 9), "Dana Green", ownerZ)
	for action, form := range map[string]url.Values{"move": {"date": {"2027-01-05"}, "hour": {"9"}}, "length": {"minutes": {"90"}}} {
		f.wantOutcome(f.press(action, held.ID, form), screen{
			weeks: mondays(2026, time.December, 28, 4), bookings: []store.Booking{held}, call: held.ID, week: "2027-01-04",
			outcome: data{"Action": action, "Result": "gone", "Name": held.Name, "When": when.At(held.Start, held.End(), zoneOf(ownerZ)), "Hidden": false},
		})
	}
}

// R-JT2Y-5HLP
func TestOwnerCancel(t *testing.T) {
	f := newFixture(t, noon)
	started := f.schedule(at(2026, time.December, 31, 9), "Pat Past", ownerZ)
	f.setClock(started.Start)
	scheduled := f.schedule(at(2027, time.January, 10, 23), "Dana Green", "Asia/Tokyo") // a Monday in UTC
	held := f.hold(at(2027, time.January, 12, 9), "Sam Reed", ownerZ)
	f.waiting(store.Sent)
	for _, c := range []struct {
		b               store.Booking
		location, state string
		emails          []string
	}{
		// The visitor is written to only when it is the owner who cancels.
		{scheduled, "/owner#week-2027-01-04", store.Cancelled, []string{store.MailCancelled, store.MailOwnerCancelled}},
		{scheduled, "/owner#week-2027-01-04", store.Cancelled, nil},
		{held, "/owner#week-2027-01-11", store.Held, nil},
		{started, "/owner#week-2026-12-28", store.Scheduled, nil},
	} {
		f.wantRedirect(f.do(http.MethodPost, "/owner/cancel?call="+c.b.ID, "", asOwner), http.StatusSeeOther, c.location)
		if got := f.booking(c.b.ID).State; got != c.state {
			t.Errorf("%s is %s", c.b.Name, got)
		}
		if got := f.waiting(store.Sent); !slices.Equal(got, c.emails) {
			t.Errorf("the emails are %v, want %v", got, c.emails)
		}
	}
	f.wantRedirect(f.do(http.MethodPost, "/owner/cancel?call=nobody", "", asOwner), http.StatusSeeOther, "/owner")
}

// R-GXWG-L03K
func TestDatabaseFails(t *testing.T) {
	f := newFixture(t, noon)
	opened := at(2027, time.January, 5, 9)
	f.open(opened)
	call := f.schedule(at(2027, time.January, 6, 10), "Kim Lee", ownerZ)
	press := func() {
		t.Helper()
		for target, form := range map[string]string{
			"/owner/times": "open=2027-01-05T16:00:00Z", "/owner/times?": "close=" + when.ID(opened),
			"/owner/move?call=" + call.ID: "date=2027-01-07&hour=9", "/owner/length?call=" + call.ID: "minutes=90", "/owner/cancel?call=" + call.ID: "",
		} {
			f.want(f.do(http.MethodPost, target, form, asOwner), "went-wrong", nil)
		}
	}
	// The records can be read and no change written.
	if err := f.db.Write(context.Background(), func(tx *sql.Tx) error {
		for _, change := range []string{"INSERT ON times", "DELETE ON times", "UPDATE ON bookings"} {
			name := strings.ReplaceAll(change, " ", "_")
			if _, err := tx.ExecContext(context.Background(), "CREATE TRIGGER "+name+" BEFORE "+change+" BEGIN SELECT RAISE(ABORT, 'refused'); END"); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	press()
	f.db.SetFailing(true)
	press()
	f.want(f.get("/owner", asOwner), "went-wrong", nil)
}
