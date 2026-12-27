package pages_test

import (
	"bytes"
	"context"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/pages"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// R-JRH3-C4XD R-G1C5-9DCZ
func TestExports(t *testing.T) {
	// The unkeyed literal compiles for these fields in this order only.
	_ = pages.Config{(*calls.Engine)(nil), settings.Settings{}, "", func() time.Time { return noon }}
	func(func(pages.Config) http.Handler) {}(pages.New)
	const name string = pages.ServiceName
	if name != "scheduler" {
		t.Fatal(name)
	}
}

// R-JTWW-3OER
func TestAssets(t *testing.T) {
	f := newFixture(t, noon)
	types := map[string]string{
		"scheduler.css":       "text/css; charset=utf-8",
		"scheduler.js":        "text/javascript; charset=utf-8",
		"InterVariable.woff2": "font/woff2",
		"OFL.txt":             "text/plain; charset=utf-8",
	}
	entries, err := fs.ReadDir(scheduler.Assets(), ".")
	if err != nil {
		t.Fatal(err)
	}
	served := 0
	for _, entry := range entries {
		w := f.get("/assets/" + entry.Name())
		contentType, ok := types[entry.Name()]
		if !ok {
			f.wantNotFound(w)
			continue
		}
		served++
		body, err := fs.ReadFile(scheduler.Assets(), entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != contentType || !bytes.Equal(w.Body.Bytes(), body) {
			t.Errorf("%s: %d %q", entry.Name(), w.Code, w.Header().Get("Content-Type"))
		}
	}
	if served != len(types) {
		t.Errorf("%d files served", served)
	}
	f.wantNotFound(f.get("/assets/"))
	f.wantNotFound(f.get("/scheduler.css"))
}

// R-JV4S-HG5G
func TestUnknownAddressesAndHead(t *testing.T) {
	f := newFixture(t, noon).start()
	held := f.hold(at(ownerZ, 2027, time.January, 4, 10), "Dana Green", ownerZ)
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 5, 10), "Sam Reed", ownerZ)
	for _, target := range []string{"/nope", "/index.html", "/details/", "/confirm/x", "/assets", "/ownership", "/events", "//"} {
		f.wantNotFound(f.get(target))
		f.wantNotFound(f.post(target, nil))
	}
	for _, target := range []string{"/", "/details?time=2027-01-04T16:00:00Z", "/confirm?k=" + held.Link, "/cancel?k=" + held.Link, "/video-call.ics?k=" + scheduled.Link, "/assets/scheduler.css"} {
		for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
			f.wantNotFound(f.do(method, target, ""))
		}
	}
	f.wantNotFound(f.post("/assets/scheduler.css", nil))
	f.wantNotFound(f.post("/video-call.ics?k="+scheduled.Link, nil))
	for _, target := range []string{"/owner/", "/owner/nope", "/owner/times", "/owner/cancel?call=" + held.ID} {
		f.wantNotFound(f.get(target, asOwner))
	}
	f.wantNotFound(f.post("/owner", nil, asOwner))
	f.wantNotFound(f.do(http.MethodDelete, "/owner", "", asOwner))
	if f.booking(held.ID).State != store.Held {
		t.Error("the hold changed")
	}

	for _, target := range []string{"/", "/nope", "/details?time=2027-01-04T16:00:00Z&fix=" + held.Link, "/confirm?k=" + held.Link, "/cancel?k=" + held.Link, "/video-call.ics?k=" + scheduled.Link, "/owner", "/assets/OFL.txt"} {
		for _, who := range []edit{func(*http.Request) {}, asOwner, as("another", "another@example.com")} {
			get, head := f.get(target, who), f.do(http.MethodHead, target, "", who)
			if head.Code != get.Code || !maps.EqualFunc(head.Header(), get.Header(), slices.Equal) || head.Body.Len() != 0 {
				t.Errorf("HEAD %s: %d %v, %d bytes; GET %d %v", target, head.Code, head.Header(), head.Body.Len(), get.Code, get.Header())
			}
		}
	}
}

// R-JWCO-V7W5
func TestLookingChangesNothing(t *testing.T) {
	f := newFixture(t, noon)
	held := f.hold(at(ownerZ, 2027, time.January, 4, 10), "Dana Green", ownerZ)
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 5, 10), "Sam Reed", ownerZ)
	gone := f.schedule(at(ownerZ, 2027, time.January, 6, 10), "Kim Lee", ownerZ)
	if _, err := f.store.Cancel(context.Background(), gone.ID, false); err != nil {
		t.Fatal(err)
	}
	f.open(at(ownerZ, 2027, time.January, 7, 10))
	f.start() // whose errands send every email there is

	contacts, records := f.google.count(), f.records()
	for range 3 {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			for _, target := range []string{
				"/", "/?zone=Asia/Tokyo", "/nope", "/assets/scheduler.js",
				"/details?time=2027-01-07T16:00:00Z", "/details?time=2027-01-04T16:00:00Z&fix=" + held.Link,
				"/confirm?k=" + held.Link, "/confirm?k=" + scheduled.Link, "/confirm?k=" + gone.Link, "/confirm?k=none",
				"/cancel?k=" + held.Link, "/cancel?k=" + scheduled.Link, "/cancel?k=" + gone.Link,
				"/video-call.ics?k=" + held.Link, "/video-call.ics?k=" + scheduled.Link, "/video-call.ics?k=" + gone.Link,
				"/owner", "/owner?call=" + scheduled.ID, "/owner/times?close=2027-01-07T16:00:00Z", "/owner/cancel?call=" + scheduled.ID,
			} {
				f.do(method, target, "")
				f.do(method, target, "", asOwner)
			}
		}
	}
	if got := f.google.count(); got != contacts {
		t.Errorf("%d contacts were made", got-contacts)
	}
	if _, queued, err := f.store.NextMail(context.Background()); err != nil || queued {
		t.Errorf("an email was queued: %v %v", queued, err)
	}
	after := f.records()
	if !slices.EqualFunc(records, after, func(a, b store.Hour) bool {
		return a.Start.Equal(b.Start) && a.Opened == b.Opened && (a.Booking == nil) == (b.Booking == nil) && (a.Booking == nil || *a.Booking == *b.Booking)
	}) {
		t.Errorf("the records changed from %v to %v", records, after)
	}
	if f.booking(held.ID).State != store.Held {
		t.Error("the hold is not held")
	}
}

// R-JXKL-8ZMU
func TestStoreUnreachable(t *testing.T) {
	f := newFixture(t, noon).start()
	held := f.hold(at(ownerZ, 2027, time.January, 4, 10), "Dana Green", ownerZ)
	hour := at(ownerZ, 2027, time.January, 5, 10)
	f.open(hour)
	id := "2027-01-05T16:00:00Z"
	f.db.SetFailing(true)
	unreachable := store.Unreachable + "\n"
	for _, target := range []string{"/", "/details?time=" + id, "/details?time=" + id + "&fix=" + held.Link, "/confirm?k=" + held.Link, "/cancel?k=" + held.Link, "/video-call.ics?k=" + held.Link} {
		f.wantText(f.get(target), http.StatusServiceUnavailable, unreachable)
		f.wantText(f.get(target, header("Cookie", "hold="+held.Link)), http.StatusServiceUnavailable, unreachable)
	}
	f.wantText(f.get("/owner", asOwner), http.StatusServiceUnavailable, unreachable)
	person := url.Values{"name": {"Sam"}, "email": {"sam@example.com"}}
	for _, target := range []string{"/details?time=" + id, "/details?time=" + id + "&fix=" + held.Link, "/confirm?k=" + held.Link, "/cancel?k=" + held.Link} {
		f.wantText(f.post(target, person), http.StatusServiceUnavailable, unreachable)
	}
	f.wantText(f.post("/owner/times", url.Values{"open": {"2027-01-05T17:00:00Z"}}, asOwner), http.StatusServiceUnavailable, unreachable)
	f.wantText(f.post("/owner/times", url.Values{"close": {id}}, asOwner), http.StatusServiceUnavailable, unreachable)
	f.wantText(f.post("/owner/cancel?call="+held.ID, nil, asOwner), http.StatusServiceUnavailable, unreachable)
	f.db.SetFailing(false)
	if f.booking(held.ID).State != store.Held {
		t.Error("the hold changed")
	}
}

// R-JYSH-MRDJ R-K00E-0J48
func TestCalendarOrFull(t *testing.T) {
	f := newFixture(t, noon)
	hour := at(ownerZ, 2027, time.January, 4, 9)
	f.open(hour)
	week := [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}}
	shown := func(zone string, s ...data) data {
		date := hour.In(zoneOf(zone)).Format("January 2")
		return calendar(zone, workdays, week, slots{date: s})
	}

	f.want(f.get("/"), "calendar-full", shown(ownerZ, taken(hour, ownerZ)).with("ZoneChosen", false)) // no pass has ended
	f.start()
	f.want(f.get("/"), "calendar", shown(ownerZ, free(hour, ownerZ)).with("ZoneChosen", false))
	f.want(f.get("/?zone="), "calendar", shown(ownerZ, free(hour, ownerZ)).with("ZoneChosen", false))
	f.want(f.get("/?zone=Asia/Tokyo"), "calendar", shown("Asia/Tokyo", free(hour, "Asia/Tokyo")))
	f.want(f.get("/?zone=America/Chicago"), "calendar", shown(ownerZ, free(hour, ownerZ)))
	for _, unknown := range []string{"Nowhere/At_All", "Local", "../etc"} {
		f.want(f.get("/?zone="+url.QueryEscape(unknown)), "calendar", shown(ownerZ, free(hour, ownerZ)))
	}

	f.google.fail(http.StatusInternalServerError)
	f.pass()
	f.want(f.get("/"), "calendar-full", shown(ownerZ, taken(hour, ownerZ)).with("ZoneChosen", false))
	f.google.fail(0)
	f.pass()
	f.want(f.get("/"), "calendar", shown(ownerZ, free(hour, ownerZ)).with("ZoneChosen", false))
	f.hold(hour, "Dana Green", ownerZ)
	f.want(f.get("/"), "calendar-full", shown(ownerZ, taken(hour, ownerZ)).with("ZoneChosen", false))
	f.setClock(hour)
	f.pass()
	f.want(f.get("/"), "calendar-full", calendar(ownerZ, workdays, nil, nil).with("ZoneChosen", false))
}

// R-JSOZ-PWO2
func TestYearIsTheOwners(t *testing.T) {
	f := newFixture(t, time.Date(2027, time.January, 1, 3, 0, 0, 0, time.UTC))
	f.want(f.get("/nope"), "notfound", data{"CalendarURL": "/", "Year": 2026})
	f.setClock(time.Date(2027, time.January, 1, 7, 0, 0, 0, time.UTC))
	f.want(f.get("/nope"), "notfound", data{"CalendarURL": "/", "Year": 2027})
	f.want(f.get("/"), "calendar-full", calendar(ownerZ, workdays, nil, nil).with("ZoneChosen", false).with("Year", 2027))
}

// R-K18A-EAUX R-JYSH-MRDJ
func TestPostedZone(t *testing.T) {
	f := newFixture(t, noon)
	for posted, location := range map[string]string{
		"America/New_York":               "/?zone=America%2FNew_York",
		"America/Argentina/Buenos_Aires": "/?zone=America%2FArgentina%2FBuenos_Aires",
		"UTC":                            "/?zone=UTC",
		"Nowhere/At_All":                 "/?zone=America%2FChicago",
		"Local":                          "/?zone=America%2FChicago",
		"":                               "/?zone=America%2FChicago",
	} {
		f.wantRedirect(f.post("/", url.Values{"zone": {posted}}), http.StatusSeeOther, location)
		zone, err := url.QueryUnescape(strings.TrimPrefix(location, "/?zone="))
		if err != nil {
			t.Fatal(err)
		}
		f.want(f.get(location), "calendar-full", calendar(zone, workdays, nil, nil))
	}
	f.wantRedirect(f.post("/", nil), http.StatusSeeOther, "/?zone=America%2FChicago")
}

// R-K2G6-S2LM
func TestWeeks(t *testing.T) {
	f := newFixture(t, noon)
	passed := at(ownerZ, 2026, time.December, 28, 10)
	soon := at(ownerZ, 2026, time.December, 30, 12) // exactly 48 hours away
	late := at(ownerZ, 2026, time.December, 30, 13)
	held := at(ownerZ, 2026, time.December, 31, 9)
	scheduled := at(ownerZ, 2026, time.December, 31, 10)
	blocked := at(ownerZ, 2026, time.December, 31, 11)
	closed := at(ownerZ, 2026, time.December, 31, 14)
	far := at(ownerZ, 2027, time.January, 11, 9)
	f.setClock(noon.AddDate(0, 0, -7))
	f.schedule(noon, "Pat Now", ownerZ) // starts exactly now, so it is on no calendar
	f.setClock(noon)
	f.open(passed, blocked, far, late, soon)
	f.hold(held, "Dana Green", ownerZ)
	f.schedule(scheduled, "Sam Reed", ownerZ)
	f.hold(closed, "Kim Lee", ownerZ)
	f.close(closed)
	f.google.add("lunch", blocked.Add(10*time.Minute), blocked.Add(20*time.Minute))
	f.start()

	weeks := [][]string{
		{"December 28", "December 29", "December 30", "December 31", "January 1"},
		{"January 4", "January 5", "January 6", "January 7", "January 8"},
		{"January 11", "January 12", "January 13", "January 14", "January 15"},
	}
	f.want(f.get("/?zone=America/Chicago"), "calendar", calendar(ownerZ, workdays, weeks, slots{
		"December 30": {taken(soon, ownerZ), free(late, ownerZ)},
		"December 31": {taken(held, ownerZ), taken(scheduled, ownerZ), taken(blocked, ownerZ)},
		"January 11":  {free(far, ownerZ)},
	}))
	const tokyo = "Asia/Tokyo"
	f.want(f.get("/?zone=Asia/Tokyo"), "calendar", calendar(tokyo, workdays, weeks, slots{
		"December 31": {taken(soon, tokyo), free(late, tokyo)},
		"January 1":   {taken(held, tokyo), taken(scheduled, tokyo), taken(blocked, tokyo)},
		"January 12":  {free(far, tokyo)},
	}))
}

// R-K2G6-S2LM
func TestWeekendColumns(t *testing.T) {
	f := newFixture(t, noon, hours(0, 24)).start()
	const honolulu, tokyo = "Pacific/Honolulu", "Asia/Tokyo"

	early := at(ownerZ, 2027, time.January, 4, 0)
	f.open(early)
	f.want(f.get("/?zone=Pacific/Honolulu"), "calendar", calendar(honolulu, append(slices.Clone(workdays), "Sunday"),
		[][]string{{"December 28", "December 29", "December 30", "December 31", "January 1", "January 3"}},
		slots{"January 3": {free(early, honolulu)}}))
	f.close(early)

	friday := at(ownerZ, 2027, time.January, 8, 9)
	f.open(friday)
	f.want(f.get("/?zone=Asia/Tokyo"), "calendar", calendar(tokyo, append(slices.Clone(workdays), "Saturday"),
		[][]string{{"January 4", "January 5", "January 6", "January 7", "January 8", "January 9"}},
		slots{"January 9": {free(friday, tokyo)}}))

	sunday := at(tokyo, 2027, time.January, 17, 8)
	f.open(sunday)
	f.want(f.get("/?zone=Asia/Tokyo"), "calendar", calendar(tokyo, append(slices.Clone(workdays), "Saturday", "Sunday"),
		[][]string{
			{"January 4", "January 5", "January 6", "January 7", "January 8", "January 9", "January 10"},
			{"January 11", "January 12", "January 13", "January 14", "January 15", "January 16", "January 17"},
		},
		slots{"January 9": {free(friday, tokyo)}, "January 17": {free(sunday, tokyo)}}))
}

// R-K2G6-S2LM
func TestWeeksAcrossDaylightSaving(t *testing.T) {
	f := newFixture(t, at(ownerZ, 2026, time.October, 26, 9)).start()
	before, after := at(ownerZ, 2026, time.October, 30, 10), at(ownerZ, 2026, time.November, 9, 10)
	f.open(before, after)
	f.want(f.get("/?zone=America/Chicago"), "calendar", calendar(ownerZ, workdays, [][]string{
		{"October 26", "October 27", "October 28", "October 29", "October 30"},
		{"November 2", "November 3", "November 4", "November 5", "November 6"},
		{"November 9", "November 10", "November 11", "November 12", "November 13"},
	}, slots{"October 30": {free(before, ownerZ)}, "November 9": {free(after, ownerZ)}}))

	g := newFixture(t, at(ownerZ, 2027, time.March, 8, 9)).start()
	before, after = at(ownerZ, 2027, time.March, 12, 10), at(ownerZ, 2027, time.March, 22, 10)
	g.open(before, after)
	g.want(g.get("/?zone=America/Chicago"), "calendar", calendar(ownerZ, workdays, [][]string{
		{"March 8", "March 9", "March 10", "March 11", "March 12"},
		{"March 15", "March 16", "March 17", "March 18", "March 19"},
		{"March 22", "March 23", "March 24", "March 25", "March 26"},
	}, slots{"March 12": {free(before, ownerZ)}, "March 22": {free(after, ownerZ)}}))
}

// detailsData is the empty form for an hour.
func detailsData(start time.Time, zone, fix string) data {
	submit := free(start, zone)["URL"].(string)
	if fix != "" {
		submit += "&fix=" + fix
	}
	return data{
		"When": when.At(start, zoneOf(zone)), "CalendarURL": "/?zone=" + url.QueryEscape(zone), "SubmitURL": submit,
		"Name": "", "Email": "", "Phone": "", "Note": "",
		"NameMissing": false, "EmailInvalid": false, "OverLimit": false,
	}
}

func (d data) of(name, email, phone, note string) data {
	return d.with("Name", name).with("Email", email).with("Phone", phone).with("Note", note)
}

// R-QFI3-U12M R-K4VZ-JM30 R-JYSH-MRDJ
func TestGetDetails(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon)
	bookable, other := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9)
	f.open(bookable)
	held := f.hold(other, "Dana Green", denver)
	week := [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}}
	month := func(zone string, first, second data, justTaken bool) data {
		return calendar(zone, workdays, week, slots{"January 4": {first}, "January 5": {second}}).with("JustTaken", justTaken)
	}
	target := func(id, zone, fix string) string {
		return "/details?" + url.Values{"time": {id}, "zone": {zone}, "fix": {fix}}.Encode()
	}
	const bookableID, otherID = "2027-01-04T15:00:00Z", "2027-01-05T15:00:00Z"
	filled := func(start time.Time, zone string) data {
		return detailsData(start, zone, held.Link).of("Dana Green", "dana@example.com", "+44 20 7946 0000", "a note of Dana Green")
	}

	// Before the first pass has ended only the fix's own hour has a form.
	f.want(f.get(target(bookableID, denver, "")), "calendar-full", month(denver, taken(bookable, denver), taken(other, denver), false))
	f.want(f.get(target(otherID, denver, held.Link)), "details", filled(other, denver))

	f.start()
	f.want(f.get(target(bookableID, denver, "")), "details", detailsData(bookable, denver, ""))
	f.want(f.get("/details?time="+bookableID), "details", detailsData(bookable, ownerZ, ""))
	f.want(f.get(target(bookableID, "Nowhere/At_All", "")), "details", detailsData(bookable, ownerZ, ""))
	f.want(f.get(target(otherID, denver, held.Link)), "details", filled(other, denver))
	f.want(f.get(target(bookableID, denver, held.Link)), "details", filled(bookable, denver))
	f.want(f.get(target(bookableID, denver, "unknown")), "details", detailsData(bookable, denver, ""))
	// A standing fix gives no form for another hour that is not bookable.
	f.want(f.get(target("2027-01-06T15:00:00Z", denver, held.Link)), "calendar", month(denver, free(bookable, denver), taken(other, denver), true))

	// Held by somebody, never opened, and passed.
	for _, id := range []string{otherID, "2027-01-06T15:00:00Z", "2026-12-28T16:00:00Z", "0001-01-01T00:00:00Z"} {
		f.want(f.get(target(id, "", "")), "calendar", month(ownerZ, free(bookable, ownerZ), taken(other, ownerZ), true))
	}
	for _, id := range []string{"", "tomorrow", "2027-01-04T15:00:00", "2027-01-04T09:00:00-06:00", "2027-01-04T15:00:00.5Z"} {
		f.wantNotFound(f.get(target(id, denver, held.Link)))
	}

	f.hold(bookable, "Sam Reed", ownerZ)
	f.want(f.get(target(bookableID, denver, "")), "calendar-full", month(denver, taken(bookable, denver), taken(other, denver), true))
	if _, err := f.store.Cancel(context.Background(), held.ID, false); err != nil {
		t.Fatal(err)
	}
	f.want(f.get(target(otherID, denver, held.Link)), "details", detailsData(other, denver, ""))
}

// R-QFI3-U12M
func TestFixEndsWithItsHold(t *testing.T) {
	f := newFixture(t, noon).start()
	start := at(ownerZ, 2027, time.January, 4, 9)
	held := f.hold(start, "Dana Green", ownerZ)
	target := "/details?time=2027-01-04T15:00:00Z&fix=" + held.Link
	filled := detailsData(start, ownerZ, held.Link).of("Dana Green", "dana@example.com", "+44 20 7946 0000", "a note of Dana Green")
	f.setClock(noon.Add(2*time.Hour - time.Second))
	f.want(f.get(target), "details", filled)
	f.setClock(noon.Add(2 * time.Hour))
	f.pass()
	f.want(f.get(target), "details", detailsData(start, ownerZ, ""))
}

// R-K63V-XDTP
func TestCleanFields(t *testing.T) {
	f := newFixture(t, noon).start()
	start := at(ownerZ, 2027, time.January, 4, 9)
	f.open(start)
	target := "/details?time=2027-01-04T15:00:00Z"
	for _, c := range []struct{ name, sent, line, note string }{
		{"spaces", "  a \t\r\n  b  ", "a b", "a \t\n  b"},
		{"controls", "\x00a\x07b\x7f\u0085c\x1b", "ab c", "ab\u0085c"},
		{"invalid", "a\xffb\xc3 \xe2\x82c\ufffd", "ab c\ufffd", "ab c\ufffd"},
		{"wide spaces", "\u00a0a\u2003\u3000b\u00a0", "a b", "a\u2003\u3000b"},
		{"breaks", "\r\na\r\n\r\nb\rc\nd\n", "a b c d", "a\n\nb\nc\nd"},
		{"nothing", " \x00\t\xff ", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.t = t
			w := f.post(target, url.Values{"name": {c.sent}, "email": {c.sent}, "phone": {c.sent}, "note": {c.sent}})
			f.want(w, "details", detailsData(start, ownerZ, "").of(c.line, c.line, c.line, c.note).with("NameMissing", c.line == "").with("EmailInvalid", true))
		})
	}
	f.t = t
	long := func(n int) string { return strings.Repeat("é", n) }
	w := f.post(target, url.Values{"name": {long(100) + "x"}, "email": {long(300)}, "phone": {long(40) + "x"}, "note": {long(2000) + "x"}})
	f.want(w, "details", detailsData(start, ownerZ, "").of(long(100), long(300), long(40), long(2000)).with("EmailInvalid", true))
	w = f.post(target, url.Values{"name": {"  " + long(100) + "  "}, "email": {""}, "phone": {long(40)}, "note": {long(2000)}})
	f.want(w, "details", detailsData(start, ownerZ, "").of(long(100), "", long(40), long(2000)).with("EmailInvalid", true))

	f.post(target, url.Values{"name": {" Dana\n Green\x00"}, "email": {" dana@example.com\t"}, "phone": {"1\t2"}, "note": {"one\r\n\ttwo"}})
	b := f.records()[0].Booking
	if b == nil || b.Name != "Dana Green" || b.Email != "dana@example.com" || b.Phone != "1 2" || b.Note != "one\n\ttwo" {
		t.Errorf("recorded %+v", b)
	}
}

// R-K7BS-B5KE
func TestPostDetailsWithProblems(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon, limits(1, 1000, 1000)).start()
	start, other := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9)
	f.open(start, other)
	held := f.hold(at(ownerZ, 2027, time.January, 6, 9), "Dana Green", denver)
	const target = "/details?time=2027-01-04T15:00:00Z&zone=America%2FDenver"
	contacts := f.google.count()
	for _, c := range []struct {
		name, email             string
		nameMissing, emailWrong bool
	}{
		{"", "sam@example.com", true, false}, {" \t", "sam@example.com", true, false},
		{"Sam", "", false, true}, {"Sam", "sam@example", false, true}, {"Sam", "sam reed@example.com", false, true},
		{"", "sam", true, true},
	} {
		w := f.post(target, url.Values{"name": {c.name}, "email": {c.email}, "phone": {"555"}, "note": {"hello"}})
		f.want(w, "details", detailsData(start, denver, "").of(strings.TrimSpace(c.name), c.email, "555", "hello").with("NameMissing", c.nameMissing).with("EmailInvalid", c.emailWrong))
	}
	// A correction keeps its link, and what was typed replaces what was held.
	f.want(f.post(target+"&fix="+held.Link, url.Values{"email": {"new"}}), "details",
		detailsData(start, denver, held.Link).of("", "new", "", "").with("NameMissing", true).with("EmailInvalid", true))
	// For a time that is gone GET answers the calendar.
	f.want(f.post("/details?time=2027-01-07T15:00:00Z", nil), "calendar", calendar(ownerZ, workdays,
		[][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
		slots{"January 4": {free(start, ownerZ)}, "January 5": {free(other, ownerZ)}, "January 6": {taken(held.Start, ownerZ)}}).with("JustTaken", true))
	f.wantNotFound(f.post("/details?time=soon", url.Values{"name": {"Sam"}, "email": {"sam@example.com"}}))
	f.wantNotFound(f.post("/details", url.Values{"time": {"2027-01-04T15:00:00Z"}, "name": {"Sam"}, "email": {"sam@example.com"}}))
	if got := f.google.count(); got != contacts {
		t.Errorf("%d contacts were made", got-contacts)
	}

	// None of those counted against the one request an address has.
	f.post(target, url.Values{"name": {"Sam Reed"}, "email": {"sam@example.com"}, "phone": {"555"}, "note": {"hello"}}, header("X-Real-Ip", "192.0.2.1", "192.0.2.2"))
	b := f.records()[0].Booking
	if b == nil || !b.Start.Equal(start) || b.Name != "Sam Reed" || b.Email != "sam@example.com" || b.Phone != "555" || b.Note != "hello" || b.Zone != denver {
		t.Fatalf("recorded %+v", b)
	}

	// Only the first address of the header counts, and none is one of its own.
	const second = "/details?time=2027-01-05T15:00:00Z&zone=Nowhere"
	form := url.Values{"name": {"Kim"}, "email": {"kim@example.com"}}
	limited := detailsData(other, ownerZ, "").of("Kim", "kim@example.com", "", "").with("OverLimit", true)
	f.want(f.post(second, form, header("X-Real-Ip", "192.0.2.1", "192.0.2.3")), "details", limited)
	none := func(r *http.Request) { r.Header.Del("X-Real-Ip") }
	f.post(second, form, none)
	if b := f.records()[1].Booking; b == nil || b.Name != "Kim" || b.Zone != ownerZ {
		t.Fatalf("recorded %+v", b)
	}
	f.want(f.post(second, form, none), "details", limited)
	f.post("/details?time=2027-01-05T15:00:00Z&fix="+f.records()[1].Booking.Link, form, header("X-Real-Ip", "192.0.2.2"))
	if b := f.records()[1].Booking; b == nil || b.Name != "Kim" || b.State != store.Held {
		t.Fatalf("the fix was not handed on: %+v", b)
	}
}

// R-K8JO-OXB3
func TestPostDetailsAnswers(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon, limits(1000, 2, 1000)).start()
	first, second, third := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9), at(ownerZ, 2027, time.January, 6, 9)
	f.open(first, second, third)
	form := func(name string) url.Values {
		return url.Values{"name": {name}, "email": {strings.ToLower(name) + "@example.com"}, "phone": {"555"}, "note": {"hello"}}
	}
	const zone = "&zone=America%2FDenver"
	const firstT, secondT, thirdT = "/details?time=2027-01-04T15:00:00Z", "/details?time=2027-01-05T15:00:00Z", "/details?time=2027-01-06T15:00:00Z"
	month := func(a, b, c data) data {
		return calendar(denver, workdays, [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
			slots{"January 4": {a}, "January 5": {b}, "January 6": {c}})
	}
	checkEmail := func(b *store.Booking, tomorrow bool, until, date string) data {
		return data{
			"When": when.At(b.Start, zoneOf(denver)), "Email": b.Email, "FixURL": free(b.Start, denver)["URL"].(string) + "&fix=" + b.Link,
			"Until": data{"Time": until, "Zone": when.MountainTime, "Date": date, "Tomorrow": tomorrow},
		}
	}

	w := f.post(firstT+zone, form("Dana"))
	dana := f.records()[0].Booking
	f.want(w, "check-email", checkEmail(dana, false, "1:00 PM", "Monday, December 28"))

	// A correction of the address, to another hour, late in the evening.
	f.setClock(at(denver, 2026, time.December, 28, 12).Add(30 * time.Minute))
	f.pass()
	w = f.post(secondT+zone+"&fix="+dana.Link, form("Dora"))
	dora := f.records()[1].Booking
	f.want(w, "check-email", checkEmail(dora, false, "2:30 PM", "Monday, December 28"))
	if f.booking(dana.ID).State != store.Cancelled {
		t.Error("the corrected hold stands")
	}
	f.setClock(at(denver, 2026, time.December, 28, 23))
	f.pass()
	w = f.post(firstT+zone, form("Dana"))
	dana = f.records()[0].Booking
	f.want(w, "check-email", checkEmail(dana, true, "1:00 AM", "Tuesday, December 29"))

	// Taken, by a hold and by an event the last pass did not see.
	f.want(f.post(firstT+zone, form("Sam")), "calendar", month(taken(first, denver), free(second, denver), free(third, denver)).with("JustTaken", true))
	f.google.add("dentist", third, third.Add(time.Hour))
	f.want(f.post(thirdT+zone, form("Sam")), "calendar", month(taken(first, denver), free(second, denver), free(third, denver)).with("JustTaken", true))
	f.pass()

	// Already, held or scheduled, reads the same.
	f.want(f.post(secondT+zone, form("Dana")), "already-booked", nil)
	f.schedule(second, "Sam", ownerZ)
	f.pass()
	f.want(f.post(secondT, form("Sam")), "already-booked", nil)

	// With every hour taken a time just taken is on the full calendar.
	f.want(f.post(firstT+zone, form("Kim")), "calendar-full", month(taken(first, denver), taken(second, denver), taken(third, denver)).with("JustTaken", true))

	// Over the limit of holds.
	fourth := at(ownerZ, 2027, time.January, 7, 9)
	f.hold(fourth, "Ada", ownerZ)
	fifth := at(ownerZ, 2027, time.January, 8, 9)
	f.open(fifth)
	f.want(f.post("/details?time=2027-01-08T15:00:00Z"+zone, form("Kim")), "details",
		detailsData(fifth, denver, "").of("Kim", "kim@example.com", "555", "hello").with("OverLimit", true))

	f.google.fail(http.StatusInternalServerError)
	f.want(f.post("/details?time=2027-01-08T15:00:00Z"+zone, form("Kim")), "calendar-full",
		calendar(denver, workdays, [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}}, slots{
			"January 4": {taken(first, denver)}, "January 5": {taken(second, denver)}, "January 6": {taken(third, denver)}, "January 7": {taken(fourth, denver)}, "January 8": {taken(fifth, denver)},
		}))
}

// R-K8JO-OXB3
func TestUnavailableWhileReady(t *testing.T) {
	f := newFixture(t, noon).start()
	start := at(ownerZ, 2027, time.January, 4, 9)
	f.open(start)
	f.engine.Stop(context.Background()) // it refuses new work, its last pass still fresh
	if !f.engine.Ready() {
		t.Fatal("the engine is not ready")
	}
	w := f.post("/details?time=2027-01-04T15:00:00Z", url.Values{"name": {"Kim"}, "email": {"kim@example.com"}})
	f.want(w, "calendar-full", calendar(ownerZ, workdays,
		[][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}}, slots{"January 4": {taken(start, ownerZ)}}))
}

// holdCookie is the one cookie an answer leaves, as a browser sends it back.
func holdCookie(t *testing.T, w *httptest.ResponseRecorder) edit {
	t.Helper()
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("%d cookies", len(cookies))
	}
	return header("Cookie", cookies[0].Name+"="+cookies[0].Value)
}

// R-QGQ0-7STB
func TestHoldLeavesACookie(t *testing.T) {
	f := newFixture(t, noon, limits(1000, 1, 1000)).start()
	start, other := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9)
	f.open(start, other)
	const target, second = "/details?time=2027-01-04T15:00:00Z", "/details?time=2027-01-05T15:00:00Z"
	dana := url.Values{"name": {"Dana"}, "email": {"dana@example.com"}}
	kim := url.Values{"name": {"Kim"}, "email": {"kim@example.com"}}
	w := f.post(target, dana)
	b := f.records()[0].Booking
	got := w.Header().Values("Set-Cookie")
	if len(got) != 1 {
		t.Fatalf("Set-Cookie %q", got)
	}
	parts := strings.Split(got[0], "; ")
	slices.Sort(parts[1:])
	if want := []string{"hold=" + b.Link, "HttpOnly", "Max-Age=7200", "Path=/details", "SameSite=Lax", "Secure"}; !slices.Equal(parts, want) {
		t.Errorf("the cookie is %q, want %q", parts, want)
	}

	// No other answer sets one.
	for _, w := range []*httptest.ResponseRecorder{
		f.get(target, holdCookie(t, w)), f.get(target + "&fix=" + b.Link), f.get("/confirm?k=" + b.Link), f.get("/cancel?k=" + b.Link),
		f.post(target, nil), f.post(target, kim), f.post(second, dana), f.post(second, kim),
		f.post("/confirm?k="+b.Link, nil), f.post("/cancel?k="+b.Link, nil),
	} {
		if got := w.Header().Values("Set-Cookie"); len(got) != 0 {
			t.Errorf("another answer sets %q", got)
		}
	}
}

// R-QFI3-U12M
func TestBackToOnesOwnHold(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon).start()
	start, other := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9)
	f.open(start, other)
	const target, second = "/details?time=2027-01-04T15:00:00Z&zone=America%2FDenver", "/details?time=2027-01-05T15:00:00Z&zone=America%2FDenver"
	form := func(name string) url.Values {
		return url.Values{"name": {name}, "email": {strings.ToLower(name) + "@example.com"}, "phone": {"555"}, "note": {"hello"}}
	}
	filled := func(b *store.Booking) data {
		return detailsData(start, denver, b.Link).of(b.Name, b.Email, "555", "hello")
	}
	month := func(first, second data) data {
		return calendar(denver, workdays, [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
			slots{"January 4": {first}, "January 5": {second}}).with("JustTaken", true)
	}

	cookie := holdCookie(t, f.post(target, form("Dana")))
	dana := f.records()[0].Booking
	f.want(f.get(target, cookie), "details", filled(dana))
	f.want(f.post(target, url.Values{"name": {"Dana"}}, cookie), "details",
		detailsData(start, denver, dana.Link).of("Dana", "", "", "").with("EmailInvalid", true))

	// It is the browser's own hold only, and only for the hour it holds.
	for _, stranger := range []edit{
		func(*http.Request) {}, header("Cookie", "hold="), header("Cookie", "hold=unknown"), header("Cookie", "hold="+dana.ID), header("Cookie", "other="+dana.Link),
	} {
		f.want(f.get(target, stranger), "calendar", month(taken(start, denver), free(other, denver)))
		f.want(f.post(target, form("Sam"), stranger), "calendar", month(taken(start, denver), free(other, denver)))
	}
	f.want(f.get(second, cookie), "details", detailsData(other, denver, ""))
	f.want(f.post(second, form("Dana"), cookie), "already-booked", nil)
	if f.booking(dana.ID).State != store.Held {
		t.Fatal("the hold changed")
	}

	// The old form, sent again, replaces the hold; so does the filled one,
	// though its own address names a hold replaced since.
	cookie = holdCookie(t, f.post(target, form("Dana"), cookie))
	again := f.records()[0].Booking
	if again.ID == dana.ID || again.State != store.Held || f.booking(dana.ID).State != store.Cancelled {
		t.Fatalf("not replaced: %+v", again)
	}
	f.want(f.get(target+"&fix="+dana.Link, cookie), "details", filled(again))
	cookie = holdCookie(t, f.post(target+"&fix="+dana.Link, form("Dora"), cookie))
	dora := f.records()[0].Booking
	if dora.Email != "dora@example.com" || f.booking(again.ID).State != store.Cancelled {
		t.Fatalf("not replaced: %+v", dora)
	}
	// A fix that stands comes before the cookie.
	sam := f.hold(at(ownerZ, 2027, time.January, 6, 9), "Sam Reed", ownerZ)
	f.want(f.get(target+"&fix="+sam.Link, cookie), "calendar", calendar(denver, workdays,
		[][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
		slots{"January 4": {taken(start, denver)}, "January 5": {free(other, denver)}, "January 6": {taken(sam.Start, denver)}}).with("JustTaken", true))

	// Scheduled, it is a taken hour again; ended, a free one with an empty form.
	f.setClock(noon.Add(2 * time.Hour))
	f.pass()
	f.want(f.get(target, cookie), "details", detailsData(start, denver, ""))
	cookie = holdCookie(t, f.post(target, form("Kim"), cookie))
	f.post("/confirm?k="+f.records()[0].Booking.Link, nil)
	f.want(f.get(target, cookie), "calendar", calendar(denver, workdays,
		[][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
		slots{"January 4": {taken(start, denver)}, "January 5": {free(other, denver)}, "January 6": {free(sam.Start, denver)}}).with("JustTaken", true))
}

// R-DRTL-2ORQ
func TestStatePages(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon).start()
	expired := f.hold(at(ownerZ, 2027, time.January, 4, 9), "Dana Green", denver)
	cancelled := f.hold(at(ownerZ, 2027, time.January, 5, 9), "Sam Reed", denver)
	if _, err := f.store.Cancel(context.Background(), cancelled.ID, false); err != nil {
		t.Fatal(err)
	}
	called := f.schedule(at(ownerZ, 2027, time.January, 6, 9), "Lee Moss", denver)
	if _, err := f.store.Cancel(context.Background(), called.ID, true); err != nil {
		t.Fatal(err)
	}
	started := f.schedule(at(ownerZ, 2026, time.December, 31, 9), "Kim Lee", denver)
	f.setClock(started.Start)
	both := func(link string, check func(*httptest.ResponseRecorder)) {
		t.Helper()
		for _, path := range []string{"/confirm", "/cancel"} {
			check(f.get(path + link))
			check(f.post(path+link, nil))
		}
	}
	both("?k="+expired.Link, func(w *httptest.ResponseRecorder) {
		f.want(w, "expired", data{"CalendarURL": "/?zone=America%2FDenver"})
	})
	both("?k="+cancelled.Link, func(w *httptest.ResponseRecorder) {
		f.want(w, "cancelled", data{"CalendarURL": "/?zone=America%2FDenver", "WasScheduled": false})
	})
	both("?k="+called.Link, func(w *httptest.ResponseRecorder) {
		f.want(w, "cancelled", data{"CalendarURL": "/?zone=America%2FDenver", "WasScheduled": true})
	})
	for _, link := range []string{"?k=" + started.Link, "?k=" + strings.Repeat("a", 26), "?k=", "", "?k=" + started.ID} {
		both(link, f.wantNotFound)
	}
	if got := f.booking(started.ID).State; got != store.Scheduled {
		t.Errorf("the started call is %s", got)
	}
}

func confirmData(b store.Booking, zone string, until data) data {
	return data{
		"When": when.At(b.Start, zoneOf(zone)), "Until": until,
		"ConfirmURL": "/confirm?k=" + b.Link, "CancelURL": "/cancel?k=" + b.Link, "CalendarURL": "/?zone=" + url.QueryEscape(zone),
		"Failed": false, "Unavailable": false,
	}
}

func scheduledData(b store.Booking, zone string) data {
	return data{"When": when.At(b.Start, zoneOf(zone)), "MeetURL": meetURL, "MeetText": "meet.example.com/abc-defg-hij", "ManageURL": "/cancel?k=" + b.Link}
}

// R-KC7D-U8J6 R-KDFA-809V
func TestConfirm(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon).start()
	b := f.hold(at(ownerZ, 2027, time.January, 4, 9), "Dana Green", denver)
	until := data{"Time": "1:00 PM", "Zone": when.MountainTime, "Date": "Monday, December 28", "Tomorrow": false}
	page := confirmData(b, denver, until)
	target := "/confirm?k=" + b.Link
	f.want(f.get(target), "confirm", page)

	f.google.fail(http.StatusInternalServerError)
	f.want(f.post(target, nil), "confirm", page.with("Failed", true))
	f.want(f.get(target), "confirm", page)
	f.google.fail(0)
	for range 2 {
		f.want(f.post(target, nil), "scheduled", scheduledData(b, denver))
	}
	f.want(f.get(target), "scheduled", scheduledData(b, denver))
	if !f.google.has(b.ID) || f.booking(b.ID).State != store.Scheduled {
		t.Error("the call is not on the calendar")
	}

	blocked := f.hold(at(ownerZ, 2027, time.January, 5, 9), "Sam Reed", denver)
	f.google.add("dentist", blocked.Start, blocked.Start.Add(time.Hour))
	f.want(f.post("/confirm?k="+blocked.Link, nil), "confirm", confirmData(blocked, denver, until).with("Unavailable", true))
	f.want(f.get("/confirm?k="+blocked.Link), "cancelled", data{"CalendarURL": "/?zone=America%2FDenver", "WasScheduled": false})

	// One that ends while Google is asked is answered as it is by then.
	late := f.hold(at(ownerZ, 2027, time.January, 6, 9), "Kim Lee", denver)
	f.pass() // so that nothing but the press below asks Google anything
	f.google.mu.Lock()
	f.google.during = func() { f.setClock(noon.Add(2 * time.Hour)) }
	f.google.mu.Unlock()
	f.want(f.post("/confirm?k="+late.Link, nil), "expired", data{"CalendarURL": "/?zone=America%2FDenver"})
}

// R-DT1H-GGIF
func TestCancel(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon).start()
	held := f.hold(at(ownerZ, 2027, time.January, 4, 9), "Dana Green", denver)
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 5, 9), "Sam Reed", denver)
	for _, b := range []store.Booking{held, scheduled} {
		target := "/cancel?k=" + b.Link
		f.want(f.get(target), "manage", data{"When": when.At(b.Start, zoneOf(denver)), "CancelURL": target})
		if got := f.booking(b.ID).State; got != b.State {
			t.Errorf("opening the link made it %s", got)
		}
		cancelled := data{"CalendarURL": "/?zone=America%2FDenver", "WasScheduled": b.ID == scheduled.ID}
		f.want(f.post(target, nil), "cancelled", cancelled)
		if got := f.booking(b.ID).State; got != store.Cancelled {
			t.Errorf("it is %s", got)
		}
		f.want(f.get(target), "cancelled", cancelled)
		f.want(f.post(target, nil), "cancelled", cancelled)
	}
}

// R-DU9D-U894
func TestCalendarFile(t *testing.T) {
	const denver, path = "America/Denver", "/video-call.ics?k="
	f := newFixture(t, noon).start()
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 4, 9), "Dana Green", denver)
	held := f.hold(at(ownerZ, 2027, time.January, 5, 9), "Sam Reed", denver)
	cancelled := f.schedule(at(ownerZ, 2027, time.January, 6, 9), "Kim Lee", denver)
	if _, err := f.store.Cancel(context.Background(), cancelled.ID, false); err != nil {
		t.Fatal(err)
	}
	for _, now := range []time.Time{noon, scheduled.Start.Add(-time.Second)} {
		f.setClock(now)
		w := f.get(path + scheduled.Link)
		if want := entry.File(mails.Entry(f.settings, scheduled), now); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), want) {
			t.Errorf("answered %d %q, want %q", w.Code, w.Body, want)
		}
		for key, value := range map[string]string{"Content-Type": "text/calendar; charset=utf-8", "Cache-Control": "no-store", "Referrer-Policy": "same-origin"} {
			if got := w.Header().Values(key); !slices.Equal(got, []string{value}) {
				t.Errorf("%s %q, want %q", key, got, value)
			}
		}
		if got := w.Header().Values("Content-Disposition"); len(got) != 0 {
			t.Errorf("Content-Disposition %q", got)
		}
		// Held at first, and by the second time ended.
		for _, link := range []string{held.Link, cancelled.Link, scheduled.ID, strings.Repeat("a", 26), ""} {
			f.wantNotFound(f.get(path + link))
		}
	}
	f.setClock(scheduled.Start)
	f.wantNotFound(f.get(path + scheduled.Link))
}

// R-KFV2-ZJR9
func TestBodies(t *testing.T) {
	f := newFixture(t, noon).start()
	free1 := at(ownerZ, 2027, time.January, 4, 9)
	f.open(free1)
	held := f.hold(at(ownerZ, 2027, time.January, 5, 9), "Dana Green", ownerZ)
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 6, 9), "Sam Reed", ownerZ)
	const details = "/details?time=2027-01-04T15:00:00Z"
	filler := func(form string, size int) string { return form + "&x=" + strings.Repeat("x", size-len(form)-3) }
	person := "name=Kim&email=kim%40example.com"
	for target, form := range map[string]string{
		"/": "zone=UTC", details: person, "/confirm?k=" + held.Link: "x=x", "/cancel?k=" + held.Link: "x=x",
		"/owner/times": "open=2027-01-04T16:00:00Z", "/owner/cancel?call=" + scheduled.ID: "x=x",
	} {
		f.wantNotFound(f.do(http.MethodPost, target, filler(form, 65537), asOwner))
		f.wantNotFound(f.do(http.MethodPost, target, form+"&y=%zz", asOwner))
		f.wantNotFound(f.do(http.MethodPost, target, `{"a":"b"}`, asOwner, header("Content-Type", "application/json")))
		f.wantNotFound(f.do(http.MethodPost, target, "no parts", asOwner, header("Content-Type", "multipart/form-data; boundary=x")))
	}
	if list := f.records(); len(list) != 3 || list[0].Booking != nil || list[1].Booking.State != store.Held || list[2].Booking.State != store.Scheduled {
		t.Errorf("the records changed: %+v", list)
	}

	f.wantRedirect(f.do(http.MethodPost, "/", filler("zone=UTC", 65536)), http.StatusSeeOther, "/?zone=UTC")
	multipart := "--x\r\nContent-Disposition: form-data; name=\"zone\"\r\n\r\nUTC\r\n--x--\r\n"
	f.wantRedirect(f.do(http.MethodPost, "/", multipart, header("Content-Type", "multipart/form-data; boundary=x")), http.StatusSeeOther, "/?zone=UTC")
	f.do(http.MethodPost, details, filler(person, 65536))
	if b := f.records()[0].Booking; b == nil || b.Name != "Kim" {
		t.Errorf("a body of 65536 bytes made %+v", b)
	}
}
