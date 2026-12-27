package pages_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// R-KH2Z-DBHY
func TestOwnerOnly(t *testing.T) {
	f := newFixture(t, noon).start()
	call := f.schedule(at(ownerZ, 2027, time.January, 4, 9), "Dana Green", ownerZ)
	opened := at(ownerZ, 2027, time.January, 5, 9)
	f.open(opened)
	guest := func(*http.Request) {}
	nameless := header("X-User-Email", "owen@example.com") // no user id
	other := as("another", "another@example.com")
	badBody := header("Content-Type", "application/json")
	targets := []string{"/owner", "/owner?call=" + call.ID, "/owner/", "/owner/times", "/owner/cancel?call=" + call.ID, "/owner/nope/deeper"}
	for _, target := range targets {
		for _, who := range []edit{guest, nameless} {
			signIn := "https://auth.example.test/?return=" + url.QueryEscape(origin+target)
			f.wantRedirect(f.get(target, who), http.StatusFound, signIn)
			for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
				f.wantRedirect(f.do(method, target, "close=2027-01-05T15:00:00Z", who), http.StatusSeeOther, "/owner")
			}
			f.wantRedirect(f.do(http.MethodPost, target, "{}", who, badBody), http.StatusSeeOther, "/owner")
		}
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
			for _, from := range []string{origin, "https://elsewhere.example.test"} {
				w := f.do(method, target, "close=2027-01-05T15:00:00Z", other, header("Origin", from))
				f.want(w, "not-owner", data{"Email": "another@example.com", "CalendarURL": "/"})
			}
		}
		f.want(f.do(http.MethodPost, target, "{}", other, badBody), "not-owner", data{"Email": "another@example.com", "CalendarURL": "/"})
		for _, from := range [][]string{nil, {"null"}, {"https://auth.example.test"}, {"http://" + host}, {origin, origin}} {
			w := f.do(http.MethodPost, target, "close=2027-01-05T15:00:00Z", asOwner, header("Origin", from...))
			f.wantText(w, http.StatusForbidden, urls.CrossOrigin+"\n")
		}
		f.wantText(f.do(http.MethodPost, target, "{}", asOwner, badBody, header("Origin", "null")), http.StatusForbidden, urls.CrossOrigin+"\n")
	}
	if list := f.records(); len(list) != 2 || !list[1].Opened || list[0].Booking.State != store.Scheduled {
		t.Errorf("the records changed: %+v", list)
	}
	f.want(f.get("/ownership", other), "notfound", data{"CalendarURL": "/"})
}

// cells is what an expected owner's screen holds, by hour; every other cell is
// empty when it can be opened and none when not.
type cells map[time.Time]data

type ownerWeek struct {
	monday   time.Time // its date in UTC
	selected any
}

// screen is the data of the owner's page, its weeks of the days named and its
// hours from first to last.
func (f *fixture) screen(zoneName string, names []string, first, last int, weeks []ownerWeek, canOpen func(time.Time) bool, c cells) data {
	rows := []data{}
	clock := []string{"12 AM", "1 AM", "2 AM", "3 AM", "4 AM", "5 AM", "6 AM", "7 AM", "8 AM", "9 AM", "10 AM", "11 AM", "12 PM", "1 PM", "2 PM", "3 PM", "4 PM", "5 PM", "6 PM", "7 PM", "8 PM", "9 PM", "10 PM", "11 PM"}
	zone, monday := zoneOf(f.settings.TimeZone), slices.Index(wholeWeek, names[0])
	for _, week := range weeks {
		days, hours := []data{}, []data{}
		for i, name := range names {
			day := week.monday.AddDate(0, 0, monday+i)
			days = append(days, data{"Weekday": name, "Month": day.Month().String(), "Day": day.Day()})
		}
		for hour := first; hour < last; hour++ {
			row := []data{}
			for i := range names {
				day := week.monday.AddDate(0, 0, monday+i)
				start := time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, zone)
				cell := data{"State": "none", "ID": start.UTC().Format("2006-01-02T15:04:05Z"), "When": when.At(start, zone), "Name": "", "URL": "", "Selected": false, "NotSent": false}
				if canOpen(start) {
					cell["State"] = "empty"
				}
				for at, given := range c {
					if at.Equal(start) {
						for key, value := range given {
							cell[key] = value
						}
					}
				}
				row = append(row, cell)
			}
			hours = append(hours, data{"Hour": clock[hour], "Cells": row})
		}
		rows = append(rows, data{"ID": week.monday.Format("2006-01-02"), "Days": days, "Hours": hours, "Selected": week.selected})
	}
	return data{"Zone": zoneName, "TimesURL": "/owner/times", "Google": calls.GoogleWorking, "Weeks": rows}
}

func date(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// R-DVHA-7ZZT R-DWP6-LRQI R-DXX2-ZJH7
func TestOwnerScreen(t *testing.T) {
	now := at(ownerZ, 2026, time.December, 30, 12) // a Wednesday
	f := newFixture(t, at(ownerZ, 2026, time.December, 21, 12))
	passed := f.schedule(at(ownerZ, 2026, time.December, 28, 10), "Pat Past", "Asia/Tokyo")
	f.open(at(ownerZ, 2026, time.December, 28, 11), at(ownerZ, 2026, time.December, 29, 9))
	f.setClock(now)
	soon, open := at(ownerZ, 2026, time.December, 31, 9), at(ownerZ, 2027, time.January, 5, 9)
	blocked, closed := at(ownerZ, 2027, time.January, 5, 10), at(ownerZ, 2027, time.January, 5, 11)
	leaving := f.schedule(at(ownerZ, 2027, time.January, 6, 16), "Lee Leaving", ownerZ)
	shut := f.schedule(at(ownerZ, 2027, time.January, 7, 16), "Cam Closed", ownerZ)
	f.close(shut.Start) // blocked once cancelled, but not opened: an empty cell
	f.open(soon, open, blocked)
	f.google.add("dentist", blocked, blocked.Add(time.Hour))
	f.google.add("lunch", closed, closed.Add(time.Hour)) // on an hour never opened
	held := f.hold(at(ownerZ, 2027, time.January, 11, 9), "Dana <Green> Jones", "Asia/Tokyo")
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 12, 9), "Sam Reed", "Asia/Tokyo")
	f.close(scheduled.Start)
	scheduled = f.unsent(scheduled)
	f.start()
	for _, b := range []store.Booking{leaving, shut} { // whose events are still there
		if _, err := f.store.Cancel(context.Background(), b.ID, false); err != nil {
			t.Fatal(err)
		}
	}

	person := func(b store.Booking) data {
		return data{"State": b.State, "Name": b.Name, "URL": "/owner?call=" + b.ID, "NotSent": b.ID == scheduled.ID}
	}
	contents := func() cells {
		return cells{
			passed.Start: person(passed), soon: {"State": "soon"}, open: {"State": "open"}, blocked: {"State": "blocked"}, leaving.Start: {"State": "blocked"},
			held.Start: person(held), scheduled.Start: person(scheduled),
		}
	}
	// To 21 days ahead, Wednesday 2027-01-20.
	canOpen := func(start time.Time) bool {
		return start.After(now) && start.Before(at(ownerZ, 2027, time.January, 21, 0))
	}
	show := func(selected string, details any) data {
		weeks := []ownerWeek{{monday: date(2026, 12, 28)}, {monday: date(2027, 1, 4)}, {monday: date(2027, 1, 11)}, {monday: date(2027, 1, 18)}}
		c := contents()
		for start, cell := range c {
			if selected != "" && cell["URL"] == "/owner?call="+selected {
				cell["Selected"] = true
				for i := range weeks {
					if !start.Before(weeks[i].monday) && start.Before(weeks[i].monday.AddDate(0, 0, 7)) {
						weeks[i].selected = details
					}
				}
			}
		}
		return f.screen(when.CentralTime, workdays, 9, 17, weeks, canOpen, c)
	}
	f.want(f.get("/owner", asOwner), "owner", show("", nil))
	for _, call := range []string{"nobody", "", leaving.ID, held.Link} {
		f.want(f.get("/owner?call="+call, asOwner), "owner", show("", nil))
	}

	details := func(b store.Booking, first string, until any, cancel string) data {
		return data{
			"Name": b.Name, "FirstName": first, "When": when.At(b.Start, zoneOf(ownerZ)), "Email": b.Email,
			"Phone": "+44 20 7946 0000", "PhoneDial": "+442079460000", "Note": b.Note, "Until": until, "NotSent": b.ID == scheduled.ID, "CancelURL": cancel,
		}
	}
	f.want(f.get("/owner?call="+held.ID, asOwner), "owner", show(held.ID,
		details(held, "Dana", data{"Time": "2:00 PM", "Zone": when.CentralTime, "Date": "Wednesday, December 30", "Tomorrow": false}, "")))
	f.want(f.get("/owner?call="+scheduled.ID, asOwner), "owner", show(scheduled.ID, details(scheduled, "Sam", nil, "/owner/cancel?call="+scheduled.ID)))
	f.want(f.get("/owner?call="+passed.ID, asOwner), "owner", show(passed.ID, details(passed, "Pat", nil, "")))

	f.google.fail(http.StatusServiceUnavailable)
	f.pass()
	f.want(f.get("/owner", asOwner), "owner", show("", nil).with("Google", calls.GoogleUnavailable))
	f.google.fail(http.StatusUnauthorized)
	f.pass()
	f.want(f.get("/owner", asOwner), "owner", show("", nil).with("Google", calls.GoogleRefusing))
}

// R-DVHA-7ZZT
func TestOwnerScreenOfWholeDaysBeforeTheFirstPass(t *testing.T) {
	f := newFixture(t, at(ownerZ, 2027, time.January, 9, 12), hours(0, 24)) // a Saturday
	weeks := []ownerWeek{{monday: date(2027, 1, 11)}, {monday: date(2027, 1, 18)}, {monday: date(2027, 1, 25)}}
	always := func(time.Time) bool { return true }
	f.want(f.get("/owner", asOwner), "owner", f.screen(when.CentralTime, workdays, 0, 24, weeks, always, nil).with("Google", calls.GoogleUnknown))
}

// R-DVHA-7ZZT R-DWP6-LRQI R-DXX2-ZJH7
func TestOwnerScreenOfTheDaysHeCanOpen(t *testing.T) {
	now := at(ownerZ, 2027, time.January, 9, 12) // a Saturday
	thisWeek, second, third, fourth := date(2027, 1, 4), date(2027, 1, 11), date(2027, 1, 18), date(2027, 1, 25)
	for _, c := range []struct {
		name        string
		first, last time.Weekday
		days        []string
		weeks       []time.Time
		sunday      bool // whether the screen has the hour that is held
	}{
		{"every day", time.Monday, time.Sunday, wholeWeek, []time.Time{thisWeek, second, third, fourth}, true},
		{"to Saturday", time.Monday, time.Saturday, wholeWeek[:6], []time.Time{thisWeek, second, third, fourth}, false},
		{"the weekend", time.Saturday, time.Sunday, wholeWeek[5:], []time.Time{thisWeek, second, third, fourth}, true},
		{"Sundays", time.Sunday, time.Sunday, wholeWeek[6:], []time.Time{thisWeek, second, third}, true},
		{"to Friday", time.Monday, time.Friday, workdays, []time.Time{second, third, fourth}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, now, days(c.first, c.last))
			held := f.hold(at(ownerZ, 2027, time.January, 17, 10), "Dana Green", ownerZ)
			f.start()
			// To 21 days ahead, Saturday 2027-01-30.
			canOpen := func(start time.Time) bool {
				return start.After(now) && start.Before(at(ownerZ, 2027, time.January, 31, 0))
			}
			var details any
			contents := cells{}
			if c.sunday {
				contents[held.Start] = data{"State": store.Held, "Name": held.Name, "URL": "/owner?call=" + held.ID, "Selected": true}
				details = data{
					"Name": held.Name, "FirstName": "Dana", "When": when.At(held.Start, zoneOf(ownerZ)), "Email": held.Email,
					"Phone": held.Phone, "PhoneDial": "+442079460000", "Note": held.Note, "NotSent": false, "CancelURL": "",
					"Until": data{"Time": "2:00 PM", "Zone": when.CentralTime, "Date": "Saturday, January 9", "Tomorrow": false},
				}
			}
			var weeks []ownerWeek
			for _, m := range c.weeks {
				week := ownerWeek{monday: m}
				if m.Equal(second) {
					week.selected = details
				}
				weeks = append(weeks, week)
			}
			f.want(f.get("/owner?call="+held.ID, asOwner), "owner", f.screen(when.CentralTime, c.days, 9, 17, weeks, canOpen, contents))
		})
	}
}

// R-DWP6-LRQI
func TestOwnerScreenSkippedHour(t *testing.T) {
	// Cairo's clocks went from midnight to 1 AM on Friday 2027-04-30.
	const cairo = "Africa/Cairo"
	now := at(cairo, 2027, time.April, 26, 12)
	f := newFixture(t, now, inZone(cairo), hours(0, 3))
	skipped := date(2027, 4, 30)
	weeks := []ownerWeek{{monday: date(2027, 4, 26)}, {monday: date(2027, 5, 3)}, {monday: date(2027, 5, 10)}, {monday: date(2027, 5, 17)}}
	canOpen := func(start time.Time) bool {
		return start.After(now) && start.Before(at(cairo, 2027, time.May, 18, 0))
	}
	d := f.screen("Cairo"+when.CityTime, workdays, 0, 3, weeks, canOpen, nil)
	row := d["Weeks"].([]data)[0]["Hours"].([]data)[0]["Cells"].([]data)
	if _, offset := skipped.In(zoneOf(cairo)).Zone(); offset != 3*3600 {
		t.Fatalf("the zone data has Cairo at %d", offset)
	}
	row[4] = data{"State": "none", "ID": "", "When": when.Moment{}, "Name": "", "URL": "", "Selected": false, "NotSent": false}
	d["Zone"] = when.Name(zoneOf(cairo))
	f.want(f.get("/owner", asOwner), "owner", d)
}

// R-KLYK-WEGQ
func TestOwnerTimes(t *testing.T) {
	f := newFixture(t, noon).start()
	is := func(start time.Time, want bool) {
		t.Helper()
		got := false
		for _, hour := range f.records() {
			got = got || hour.Start.Equal(start) && hour.Opened
		}
		if got != want {
			t.Errorf("%s opened: %v", start, got)
		}
	}
	send := func(location string, form url.Values) {
		t.Helper()
		f.wantRedirect(f.post("/owner/times", form, asOwner), http.StatusSeeOther, location)
	}
	friday := at(ownerZ, 2027, time.January, 8, 16)
	const id = "2027-01-08T22:00:00Z"
	for range 2 {
		send("/owner#week-2027-01-04", url.Values{"open": {id}})
		is(friday, true)
	}
	for range 2 {
		send("/owner#week-2027-01-04", url.Values{"close": {id}})
		is(friday, false)
	}

	// Closing takes an hour that can no longer be opened, by the owner's week.
	sunday := at(ownerZ, 2027, time.January, 10, 23)
	f.open(sunday, noon)
	send("/owner#week-2027-01-04", url.Values{"close": {"2027-01-11T05:00:00Z"}})
	is(sunday, false)
	send("/owner#week-2026-12-28", url.Values{"close": {"2026-12-28T18:00:00Z"}})
	is(noon, false)

	f.open(friday)
	before := len(f.records())
	for _, form := range []url.Values{
		nil, {"x": {id}}, {"open": {""}}, {"close": {"friday"}},
		{"open": {"2027-01-07T22:00:00Z"}, "close": {id}}, {"close": {id, id}}, {"open": {"2027-01-07T22:00:00Z", "2027-01-06T22:00:00Z"}},
		{"open": {"2026-12-28T18:00:00Z"}}, // now
		{"open": {"2027-01-07T23:00:00Z"}}, // 5 PM
		{"open": {"2027-01-07T21:30:00Z"}}, // half past
		{"open": {"2027-01-09T16:00:00Z"}}, // Saturday
		{"open": {"2027-01-19T16:00:00Z"}}, // 22 days ahead
	} {
		send("/owner", form)
	}
	f.wantRedirect(f.post("/owner/times?close="+id, nil, asOwner), http.StatusSeeOther, "/owner")
	is(friday, true)
	if after := len(f.records()); after != before {
		t.Errorf("%d hours, want %d", after, before)
	}

	// A closed hour keeps its call.
	call := f.schedule(friday, "Dana Green", ownerZ)
	send("/owner#week-2027-01-04", url.Values{"close": {id}})
	if got := f.booking(call.ID).State; got != store.Scheduled {
		t.Errorf("the call is %s", got)
	}
}

// R-KN6H-A67F
func TestOwnerCancel(t *testing.T) {
	f := newFixture(t, noon)
	started := f.schedule(at(ownerZ, 2026, time.December, 31, 9), "Pat Past", ownerZ)
	f.setClock(started.Start)
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 8, 16), "Dana Green", "Asia/Tokyo")
	held := f.hold(at(ownerZ, 2027, time.January, 12, 9), "Sam Reed", ownerZ)
	f.start()
	for _, c := range []struct {
		b               store.Booking
		location, state string
	}{
		{scheduled, "/owner#week-2027-01-04", store.Cancelled},
		{scheduled, "/owner#week-2027-01-04", store.Cancelled},
		{held, "/owner#week-2027-01-11", store.Held},
		{started, "/owner#week-2026-12-28", store.Scheduled},
	} {
		f.wantRedirect(f.post("/owner/cancel?call="+c.b.ID, nil, asOwner), http.StatusSeeOther, c.location)
		if got := f.booking(c.b.ID).State; got != c.state {
			t.Errorf("%s is %s", c.b.Name, got)
		}
	}
	for _, target := range []string{"/owner/cancel", "/owner/cancel?call=nobody", "/owner/cancel?call=" + held.Link} {
		f.wantRedirect(f.post(target, url.Values{"call": {held.ID}}, asOwner), http.StatusSeeOther, "/owner")
	}

	// The visitor is told only of a cancellation that is the owner's.
	f.pass()
	told := false
	for _, to := range f.google.recipients() {
		told = told || strings.Contains(to, "dana@example.com")
	}
	if !told {
		t.Error("the visitor was not told")
	}
}
