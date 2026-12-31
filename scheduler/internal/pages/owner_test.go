package pages_test

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"slices"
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
	f := newFixture(t, noon).start()
	call := f.schedule(at(2027, time.January, 4, 9), "Dana Green", ownerZ)
	opened := at(2027, time.January, 5, 9)
	f.open(opened)
	records := f.records()
	form := url.Values{"close": {when.ID(opened)}}.Encode()
	for _, target := range []string{"/owner", "/owner/", "/owner/times", "/owner/cancel?call=" + call.ID, "/owner/nope"} {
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

// screen is the data of the owner's page: the weeks of these Mondays, each cell
// in cells by the hour's id and every other one empty or none, and in selected
// the details showing on a week.
func (f *fixture) screen(google string, mondays []time.Time, cells map[string]data, selected map[string]any) data {
	s := f.settings
	grid := when.Grid{Open: s.OpenHour, Close: s.CloseHour, First: s.FirstDay, Last: s.LastDay, Zone: zoneOf(ownerZ)}
	weeks := []data{}
	for _, monday := range mondays {
		var dates []time.Time
		days, hours := []data{}, []data{}
		for i := range 7 {
			date := monday.AddDate(0, 0, i)
			if n := (int(s.FirstDay) + 6) % 7; i < n || i > (int(s.LastDay)+6)%7 {
				continue
			}
			dates = append(dates, date)
			days = append(days, data{"Weekday": date.Weekday().String(), "Month": date.Month().String(), "Day": date.Day()})
		}
		for hour := s.OpenHour; hour < s.CloseHour; hour++ {
			row := []data{}
			for _, date := range dates {
				cell := data{"State": "none"}
				if start, ok := grid.Hour(date, hour); ok {
					if grid.CanOpen(start, f.now()) {
						cell["State"] = "empty"
					}
					if given := cells[when.ID(start)]; given != nil {
						cell = given
					}
					cell["ID"], cell["When"] = when.ID(start), when.At(start, grid.Zone)
				}
				row = append(row, cell)
			}
			hours = append(hours, data{"Hour": monday.Add(time.Duration(hour) * time.Hour).Format("3 PM"), "Cells": row})
		}
		id := monday.Format(time.DateOnly)
		weeks = append(weeks, data{"ID": id, "Days": days, "Hours": hours, "Selected": selected[id]})
	}
	return data{"Zone": when.CentralTime, "TimesURL": "/owner/times", "Google": google, "Weeks": weeks}
}

// mondays is n Mondays, a week apart.
func mondays(year int, month time.Month, day, n int) []time.Time {
	var list []time.Time
	for i := range n {
		list = append(list, time.Date(year, month, day+7*i, 0, 0, 0, 0, time.UTC))
	}
	return list
}

// R-DVHA-7ZZT R-JQN5-DY4B R-DXX2-ZJH7 R-7RL6-OYN5
func TestOwnerScreen(t *testing.T) {
	now := at(2026, time.December, 30, 12) // a Wednesday
	f := newFixture(t, at(2026, time.December, 21, 12))
	passed := f.schedule(at(2026, time.December, 28, 10), "Pat Past", "Asia/Tokyo")
	f.open(at(2026, time.December, 28, 11)) // over, so nothing is on it
	f.setClock(now)
	soon, open, blocked := at(2026, time.December, 31, 9), at(2027, time.January, 5, 9), at(2027, time.January, 5, 10)
	f.open(soon, open, blocked)
	f.google.add("dentist", blocked, blocked.Add(time.Hour))
	// Cancelled below, on an hour closed since: blocked to visitors, but not opened.
	shut := f.schedule(at(2027, time.January, 7, 16), "Cam Closed", ownerZ)
	if _, err := f.store.Close(context.Background(), []time.Time{shut.Start}); err != nil {
		t.Fatal(err)
	}
	held := f.hold(at(2027, time.January, 11, 9), "Dana <Green> Jones", "Asia/Tokyo")
	scheduled := f.unsent(f.schedule(at(2027, time.January, 12, 9), "Sam Reed", "Asia/Tokyo"))
	f.start()
	if _, err := f.store.Cancel(context.Background(), shut.ID, false); err != nil {
		t.Fatal(err)
	}

	screen := func(google, call string, selected map[string]any) data {
		person := func(b store.Booking) data {
			return data{"State": b.State, "Name": b.Name, "URL": "/owner?call=" + b.ID, "NotSent": b.ID == scheduled.ID, "Selected": b.ID == call}
		}
		return f.screen(google, mondays(2026, time.December, 28, 4), map[string]data{
			when.ID(soon): {"State": calls.Soon}, when.ID(open): {"State": calls.Open}, when.ID(blocked): {"State": calls.Blocked},
			when.ID(passed.Start): person(passed), when.ID(held.Start): person(held), when.ID(scheduled.Start): person(scheduled),
		}, selected)
	}
	for _, target := range []string{"/owner", "/owner?call=nobody", "/owner?call=" + shut.ID} {
		f.want(f.get(target, asOwner), "owner", screen(calls.GoogleWorking, "", nil))
	}
	for _, c := range []struct {
		b                   store.Booking
		week, first, cancel string
		until               any
	}{
		{held, "2027-01-11", "Dana", "", when.Ends(held.HoldEnds, now, zoneOf(ownerZ))},
		{scheduled, "2027-01-11", "Sam", "/owner/cancel?call=" + scheduled.ID, nil},
		{passed, "2026-12-28", "Pat", "", nil},
	} {
		details := data{
			"Name": c.b.Name, "FirstName": c.first, "When": when.At(c.b.Start, zoneOf(ownerZ)), "Email": c.b.Email,
			"Phone": c.b.Phone, "PhoneDial": settings.Dial(c.b.Phone), "Note": c.b.Note, "Until": c.until, "NotSent": c.b.ID == scheduled.ID, "CancelURL": c.cancel,
		}
		f.want(f.get("/owner?call="+c.b.ID, asOwner), "owner", screen(calls.GoogleWorking, c.b.ID, map[string]any{c.week: details}))
	}

	// The outage comes first: a refusal of the email that is due stands through one.
	for _, c := range []struct {
		status int
		state  string
	}{
		{http.StatusServiceUnavailable, calls.GoogleUnavailable},
		{http.StatusUnauthorized, calls.GoogleRefusing},
	} {
		f.google.fail(c.status)
		f.pass()
		f.want(f.get("/owner", asOwner), "owner", screen(c.state, "", nil))
	}
}

// R-DVHA-7ZZT R-JQN5-DY4B
func TestOwnerScreenWeeks(t *testing.T) {
	// Both start on a Saturday, and 21 days on is one too.
	f := newFixture(t, at(2027, time.January, 9, 12))
	f.want(f.get("/owner", asOwner), "owner", f.screen(calls.GoogleUnknown, mondays(2027, time.January, 11, 3), nil, nil))

	// The clocks skip 2 AM on Sunday 2027-03-14.
	f = newFixture(t, at(2027, time.March, 6, 12), func(s *settings.Settings) {
		s.FirstDay, s.LastDay, s.OpenHour, s.CloseHour = time.Saturday, time.Sunday, 0, 24
	})
	f.want(f.get("/owner", asOwner), "owner", f.screen(calls.GoogleUnknown, mondays(2027, time.March, 1, 4), nil, nil))
}

// R-JRV1-RPV0
func TestOwnerTimes(t *testing.T) {
	f := newFixture(t, noon).start()
	friday, saturday := at(2027, time.January, 8, 16), at(2027, time.January, 9, 10)
	sunday := at(2027, time.January, 10, 23) // a Monday in UTC
	f.open(sunday)
	for _, c := range []struct {
		field    string
		hour     time.Time
		location string
		opened   []time.Time // afterwards
	}{
		{"open", friday, "/owner#week-2027-01-04", []time.Time{friday, sunday}},
		{"open", saturday, "/owner", []time.Time{friday, sunday}},
		{"open", noon, "/owner", []time.Time{friday, sunday}},
		{"close", sunday, "/owner#week-2027-01-04", []time.Time{friday}},
		{"close", friday, "/owner#week-2027-01-04", nil},
	} {
		w := f.do(http.MethodPost, "/owner/times", url.Values{c.field: {when.ID(c.hour)}}.Encode(), asOwner)
		f.wantRedirect(w, http.StatusSeeOther, c.location)
		var opened []time.Time
		for _, hour := range f.records() {
			opened = append(opened, hour.Start)
		}
		if !slices.EqualFunc(opened, c.opened, time.Time.Equal) {
			t.Errorf("after %s %s %v are opened, want %v", c.field, c.hour, opened, c.opened)
		}
	}
}

// R-JT2Y-5HLP
func TestOwnerCancel(t *testing.T) {
	f := newFixture(t, noon)
	started := f.schedule(at(2026, time.December, 31, 9), "Pat Past", ownerZ)
	f.setClock(started.Start)
	scheduled := f.schedule(at(2027, time.January, 10, 23), "Dana Green", "Asia/Tokyo") // a Monday in UTC
	held := f.hold(at(2027, time.January, 12, 9), "Sam Reed", ownerZ)
	f.start() // whose errands send every email there is
	toVisitor := func() int {
		n := 0
		for _, to := range f.google.recipients() {
			if strings.Contains(to, scheduled.Email) {
				n++
			}
		}
		return n
	}
	before := toVisitor()
	for _, c := range []struct {
		b               store.Booking
		location, state string
	}{
		{scheduled, "/owner#week-2027-01-04", store.Cancelled},
		{scheduled, "/owner#week-2027-01-04", store.Cancelled},
		{held, "/owner#week-2027-01-11", store.Held},
		{started, "/owner#week-2026-12-28", store.Scheduled},
	} {
		f.wantRedirect(f.do(http.MethodPost, "/owner/cancel?call="+c.b.ID, "", asOwner), http.StatusSeeOther, c.location)
		if got := f.booking(c.b.ID).State; got != c.state {
			t.Errorf("%s is %s", c.b.Name, got)
		}
	}
	f.wantRedirect(f.do(http.MethodPost, "/owner/cancel?call=nobody", "", asOwner), http.StatusSeeOther, "/owner")

	// The visitor is written to only when it is the owner who cancels.
	f.pass()
	if got := toVisitor() - before; got != 1 {
		t.Errorf("the visitor was sent %d emails", got)
	}
}

// R-GXWG-L03K
func TestDatabaseFails(t *testing.T) {
	f := newFixture(t, noon).start()
	call := f.schedule(at(2027, time.January, 6, 10), "Kim Lee", ownerZ)
	f.db.SetFailing(true)
	const hour = "2027-01-05T16:00:00Z"
	f.want(f.get("/owner", asOwner), "went-wrong", nil)
	f.want(f.do(http.MethodPost, "/owner/times", "open="+hour, asOwner), "went-wrong", nil)
	f.want(f.do(http.MethodPost, "/owner/times", "close="+hour, asOwner), "went-wrong", nil)
	f.want(f.do(http.MethodPost, "/owner/cancel?call="+call.ID, "", asOwner), "went-wrong", nil)
}
