package pages_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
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

// R-SOR5-DSMS
func TestStoreUnreachable(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon).start()
	held := f.hold(at(ownerZ, 2027, time.January, 4, 10), "Dana Green", denver)
	unwanted := f.hold(at(ownerZ, 2027, time.January, 7, 10), "Sam Reed", denver)
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 6, 10), "Kim Lee", denver)
	hour := at(ownerZ, 2027, time.January, 5, 10)
	f.open(hour)
	const id = "2027-01-05T16:00:00Z"
	f.db.SetFailing(true)
	person := url.Values{"name": {"Sam"}, "email": {"sam@example.com"}}
	for _, target := range []string{"/details?time=" + id, "/details?time=" + id + "&fix=" + held.Fix, "/details?time=2026-12-28T16:00:00Z"} {
		for _, cookie := range []edit{func(*http.Request) {}, header("Cookie", "hold="+held.Fix)} {
			f.want(f.get(target, cookie), "went-wrong", nil)
			f.want(f.post(target, person, cookie), "went-wrong", nil)
			f.want(f.post(target, nil, cookie), "went-wrong", nil)
			if w := f.do(http.MethodHead, target, "", cookie); w.Code != http.StatusServiceUnavailable {
				t.Errorf("HEAD %s answered %d", target, w.Code)
			}
		}
	}
	for _, b := range []store.Booking{held, unwanted, scheduled} {
		f.want(f.post("/confirm?k="+b.Link, nil), "went-wrong", nil)
		f.want(f.post("/cancel?k="+b.Link, nil), "went-wrong", nil)
	}
	f.want(f.get("/owner", asOwner), "went-wrong", nil)
	f.want(f.post("/owner/times", url.Values{"open": {"2027-01-05T17:00:00Z"}}, asOwner), "went-wrong", nil)
	f.want(f.post("/owner/times", url.Values{"close": {id}}, asOwner), "went-wrong", nil)
	f.want(f.post("/owner/cancel?call="+scheduled.ID, nil, asOwner), "went-wrong", nil)

	// Sent again, each does what it would have.
	f.db.SetFailing(false)
	f.want(f.post("/confirm?k="+held.Link, nil), "scheduled", scheduledData(held, denver))
	f.want(f.post("/cancel?k="+unwanted.Link, nil), "cancelled", leadsTo(denver))
	f.want(f.post("/cancel?k="+scheduled.Link, nil), "cancelled", leadsTo(denver))
	for _, c := range []struct {
		b     store.Booking
		state string
	}{{held, store.Scheduled}, {unwanted, store.Cancelled}, {scheduled, store.Cancelled}} {
		if got := f.booking(c.b.ID).State; got != c.state {
			t.Errorf("the booking of %s is %s", c.b.Name, got)
		}
	}
}

// R-SOR5-DSMS
func TestEngineStopped(t *testing.T) {
	f := newFixture(t, noon).start()
	held := f.hold(at(ownerZ, 2027, time.January, 4, 10), "Dana Green", ownerZ)
	start := at(ownerZ, 2027, time.January, 5, 9)
	f.open(start)
	f.engine.Stop(context.Background()) // it refuses new work, its last pass still fresh
	if !f.engine.Ready() {
		t.Fatal("the engine is not ready")
	}
	f.want(f.post("/details?time=2027-01-05T15:00:00Z", url.Values{"name": {"Kim"}, "email": {"kim@example.com"}}), "went-wrong", nil)
	f.want(f.post("/confirm?k="+held.Link, nil), "went-wrong", nil)
	f.want(f.post("/cancel?k="+held.Link, nil), "went-wrong", nil)
	f.want(f.post("/owner/times", url.Values{"close": {"2027-01-05T15:00:00Z"}}, asOwner), "went-wrong", nil)
	f.want(f.post("/owner/cancel?call="+held.ID, nil, asOwner), "went-wrong", nil)
	if got := f.booking(held.ID); got != held {
		t.Errorf("the hold went from %+v to %+v", held, got)
	}
}

// R-3HWA-QOA7 R-K2G6-S2LM R-JYSH-MRDJ
func TestTakenAnswer(t *testing.T) {
	const denver, tokyo = "America/Denver", "Asia/Tokyo"
	f := newFixture(t, noon)
	hour := at(ownerZ, 2027, time.January, 4, 9)
	f.open(hour)
	shown := func(zone string, s data) data {
		return calendar(zone, workdays, [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
			slots{hour.In(zoneOf(zone)).Format("January 2"): {s}})
	}

	// An hour never opened is refused as taken, whether or not a pass has ended.
	const never = "/details?time=2027-01-05T15:00:00Z"
	f.want(f.get(never), "went-wrong", nil)
	f.want(f.post(never, typedForm("Dana")), "went-wrong", nil)
	f.start()
	f.want(f.get(never), "calendar-taken", shown(ownerZ, free(hour, ownerZ)))
	f.want(f.post(never, typedForm("Dana")), "calendar-taken", shown(ownerZ, free(hour, ownerZ)))
	for zone, want := range map[string]string{denver: denver, tokyo: tokyo, "": ownerZ, "Nowhere/At_All": ownerZ, "Local": ownerZ, "../etc": ownerZ} {
		target := never + "&zone=" + url.QueryEscape(zone)
		f.want(f.get(target), "calendar-taken", shown(want, free(hour, want)))
		// Here a form field named zone is nothing.
		form := typedForm("Dana")
		form.Set("zone", "Europe/Paris")
		f.want(f.post(target, form), "calendar-taken", shown(want, free(hour, want)))
	}

	f.google.fail(http.StatusInternalServerError)
	f.pass()
	f.want(f.get(never), "went-wrong", nil)
	f.want(f.post(never, typedForm("Dana")), "went-wrong", nil)
	f.google.fail(0)
	f.pass()
	f.want(f.get(never), "calendar-taken", shown(ownerZ, free(hour, ownerZ)))
	f.hold(hour, "Dana Green", ownerZ)
	f.want(f.get(never), "calendar-full", shown(ownerZ, taken(hour, ownerZ)))
	f.want(f.get(never+"&zone="+tokyo), "calendar-full", shown(tokyo, taken(hour, tokyo)))
	f.setClock(hour)
	f.pass()
	f.want(f.get(never), "calendar-full", calendar(ownerZ, workdays, nil, nil))
}

// R-3BSS-TTKQ
func TestYearIsTheOwners(t *testing.T) {
	f := newFixture(t, time.Date(2027, time.January, 1, 3, 0, 0, 0, time.UTC))
	f.want(f.get("/nope"), "notfound", data{"CalendarURL": "/", "Year": 2026})
	f.setClock(time.Date(2027, time.January, 1, 7, 0, 0, 0, time.UTC))
	f.want(f.get("/nope"), "notfound", data{"CalendarURL": "/", "Year": 2027})
	f.want(f.getTaken(ownerZ), "went-wrong", data{"Year": 2027})
}

// R-3BSS-TTKQ
func TestEveryPage(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon, limits(1000, 2))
	f.want(f.getTaken(denver), "went-wrong", nil)
	f.start()
	f.want(f.getTaken(denver), "calendar-full", calendar(denver, workdays, nil, nil))
	first, second := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9)
	f.open(first, second)
	week := [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}}
	open := slots{"January 4": {free(first, denver)}, "January 5": {free(second, denver)}}
	f.want(f.get("/details?time=2027-01-06T15:00:00Z&zone=America/Denver"), "calendar-taken", calendar(denver, workdays, week, open))
	const target = "/details?time=2027-01-04T15%3A00%3A00Z&zone=America%2FDenver"
	f.want(f.get(target), "details", detailsData(first, denver, ""))
	w := f.post(target, typedForm("Dana"))
	dana := *f.records()[0].Booking
	f.want(w, "check-email", data{"Email": "dana@example.com", "FixURL": target + "&fix=" + dana.Fix})

	sam := f.hold(at(ownerZ, 2027, time.January, 6, 9), "Sam Reed", denver)
	f.want(f.post("/details?time=2027-01-05T15:00:00Z", typedForm("Kim")), "too-many", nil)
	f.google.add("dentist", sam.Start, sam.Start.Add(time.Hour))
	f.want(f.post("/confirm?k="+sam.Link, nil), "time-taken", leadsTo(denver))
	kim := f.hold(at(ownerZ, 2027, time.January, 7, 9), "Kim Lee", denver)
	f.want(f.post("/cancel?k="+kim.Link, nil), "cancelled", leadsTo(denver))
	late := f.hold(at(ownerZ, 2027, time.January, 8, 9), "Lee Moss", denver)
	f.want(f.post("/confirm?k="+dana.Link, nil), "scheduled", scheduledData(dana, denver))
	f.want(f.post("/details?time=2027-01-05T15:00:00Z", typedForm("Dana")), "already-booked", nil)
	f.want(f.get("/owner", as("another", "another@example.com")), "not-owner", data{"Email": "another@example.com", "CalendarURL": "/"})
	f.want(f.get("/nope"), "notfound", data{"CalendarURL": "/"})
	f.setClock(first.Add(time.Hour))
	f.want(f.post("/confirm?k="+late.Link, nil), "expired", leadsTo(denver))
	f.want(f.post("/confirm?k="+dana.Link, nil), "call-over", leadsTo(denver))
	// The owner's page, the fifteenth, is TestOwnerScreen's.
}

// inEveryWeather runs check before a pass has ended, once one has, while Google
// fails and while the store does.
func (f *fixture) inEveryWeather(check func()) {
	f.t.Helper()
	ready := func(want bool) {
		f.t.Helper()
		if f.engine.Ready() != want {
			f.t.Fatalf("the engine is ready: %v", !want)
		}
	}
	ready(false)
	check()
	f.start()
	ready(true)
	check()
	f.db.SetFailing(true)
	check()
	f.db.SetFailing(false)
	f.google.fail(http.StatusInternalServerError)
	f.pass()
	ready(false)
	check()
	f.db.SetFailing(true)
	check()
	f.db.SetFailing(false)
}

// R-3J47-4G0W R-3D0P-7LBF R-JYSH-MRDJ
func TestPostedZone(t *testing.T) {
	f := newFixture(t, noon)
	const owners = siteURL + "?zone=America%2FChicago"
	f.inEveryWeather(func() {
		for posted, address := range map[string]string{
			"America/New_York":               siteURL + "?zone=America%2FNew_York",
			"America/Argentina/Buenos_Aires": siteURL + "?zone=America%2FArgentina%2FBuenos_Aires",
			"UTC":                            siteURL + "?zone=UTC",
			"Nowhere/At_All":                 owners,
			"Local":                          owners,
			"":                               owners,
		} {
			f.wantForward(f.post("/", url.Values{"zone": {posted}}), http.StatusSeeOther, address)
			f.wantForward(f.post("/?zone=Asia/Tokyo", url.Values{"zone": {posted}}), http.StatusSeeOther, address)
		}
		f.wantForward(f.post("/", nil), http.StatusSeeOther, owners)
		f.wantForward(f.post("/?zone=Asia/Tokyo", nil), http.StatusSeeOther, owners)
	})
}

// R-3E8L-LD24 R-3D0P-7LBF R-JYSH-MRDJ
func TestCalendarForwards(t *testing.T) {
	f := newFixture(t, noon)
	const owners = siteURL + "?zone=America%2FChicago"
	f.inEveryWeather(func() {
		for target, address := range map[string]string{
			"/": siteURL, "/?zone=": siteURL, "/?other=UTC": siteURL,
			"/?zone=America/New_York":   siteURL + "?zone=America%2FNew_York",
			"/?zone=America%2FNew_York": siteURL + "?zone=America%2FNew_York",
			"/?zone=UTC":                siteURL + "?zone=UTC",
			"/?zone=America/Chicago":    owners,
			"/?zone=Nowhere/At_All":     owners,
			"/?zone=Local":              owners,
			"/?zone=../etc":             owners,
		} {
			f.wantForward(f.get(target), http.StatusFound, address)
		}
	})
}

// R-3FGH-Z4ST R-3D0P-7LBF
func TestLinksForward(t *testing.T) {
	f := newFixture(t, noon.AddDate(0, 0, -14))
	over := f.schedule(at(ownerZ, 2026, time.December, 21, 9), "Pat Past", ownerZ)
	expired := f.hold(at(ownerZ, 2027, time.January, 4, 9), "Lee Late", ownerZ)
	f.setClock(noon)
	held := f.hold(at(ownerZ, 2027, time.January, 5, 9), "Dana Green", "Asia/Tokyo")
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 6, 9), "Sam Reed", ownerZ)
	cancelled := f.schedule(at(ownerZ, 2027, time.January, 7, 9), "Kim Lee", ownerZ)
	if _, err := f.store.Cancel(context.Background(), cancelled.ID, false); err != nil {
		t.Fatal(err)
	}
	gone := f.hold(at(ownerZ, 2027, time.January, 8, 9), "Ada Moss", ownerZ)
	if _, err := f.store.MarkTaken(context.Background(), gone.ID); err != nil {
		t.Fatal(err)
	}
	addresses := map[string]string{"/confirm": siteURL + "confirm/#k=", "/cancel": siteURL + "cancel/#k=", "/video-call.ics": siteURL + "calendar/#k="}
	f.inEveryWeather(func() {
		for path, page := range addresses {
			for _, k := range []string{
				held.Link, scheduled.Link, over.Link, expired.Link, cancelled.Link, gone.Link,
				strings.Repeat("a", 26), "a b&c=d#e/é",
			} {
				w := f.get(path + "?k=" + url.QueryEscape(k))
				f.wantForward(w, http.StatusFound, page+url.QueryEscape(k))
				// The secret is in nothing the site, or anybody on the way, is told.
				before, _, _ := strings.Cut(w.Header().Get("Location"), "#")
				w.Header().Set("Location", before)
				var told strings.Builder
				if err := w.Header().Write(&told); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(told.String(), k) || strings.Contains(told.String(), url.QueryEscape(k)) {
					t.Errorf("%s tells the secret: %q", path, told.String())
				}
			}
			f.wantForward(f.get(path), http.StatusFound, page)
			f.wantForward(f.get(path+"?k="), http.StatusFound, page)
		}
	})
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
	f.want(f.getTaken(ownerZ), "calendar-taken", calendar(ownerZ, workdays, weeks, slots{
		"December 30": {taken(soon, ownerZ), free(late, ownerZ)},
		"December 31": {taken(held, ownerZ), taken(scheduled, ownerZ), taken(blocked, ownerZ)},
		"January 11":  {free(far, ownerZ)},
	}))
	const tokyo = "Asia/Tokyo"
	f.want(f.getTaken(tokyo), "calendar-taken", calendar(tokyo, workdays, weeks, slots{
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
	f.want(f.getTaken(honolulu), "calendar-taken", calendar(honolulu, append(slices.Clone(workdays), "Sunday"),
		[][]string{{"December 28", "December 29", "December 30", "December 31", "January 1", "January 3"}},
		slots{"January 3": {free(early, honolulu)}}))
	f.close(early)

	friday := at(ownerZ, 2027, time.January, 8, 9)
	f.open(friday)
	f.want(f.getTaken(tokyo), "calendar-taken", calendar(tokyo, append(slices.Clone(workdays), "Saturday"),
		[][]string{{"January 4", "January 5", "January 6", "January 7", "January 8", "January 9"}},
		slots{"January 9": {free(friday, tokyo)}}))

	sunday := at(tokyo, 2027, time.January, 17, 8)
	f.open(sunday)
	f.want(f.getTaken(tokyo), "calendar-taken", calendar(tokyo, append(slices.Clone(workdays), "Saturday", "Sunday"),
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
	f.want(f.getTaken(ownerZ), "calendar-taken", calendar(ownerZ, workdays, [][]string{
		{"October 26", "October 27", "October 28", "October 29", "October 30"},
		{"November 2", "November 3", "November 4", "November 5", "November 6"},
		{"November 9", "November 10", "November 11", "November 12", "November 13"},
	}, slots{"October 30": {free(before, ownerZ)}, "November 9": {free(after, ownerZ)}}))

	g := newFixture(t, at(ownerZ, 2027, time.March, 8, 9)).start()
	before, after = at(ownerZ, 2027, time.March, 12, 10), at(ownerZ, 2027, time.March, 22, 10)
	g.open(before, after)
	g.want(g.getTaken(ownerZ), "calendar-taken", calendar(ownerZ, workdays, [][]string{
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
		"SubmitURL": submit, "Name": "", "Email": "", "Phone": "", "Note": "", "NameMissing": false, "EmailInvalid": false,
	}
}

// typedForm is a whole form of somebody of one name.
func typedForm(name string) url.Values {
	return url.Values{"name": {name}, "email": {strings.ToLower(name) + "@example.com"}, "phone": {"555"}, "note": {"hello"}}
}

// leadsTo is the data of a page with the calendar in a zone and nothing more.
func leadsTo(zone string) data { return data{"CalendarURL": "/?zone=" + url.QueryEscape(zone)} }

func scheduledData(b store.Booking, zone string) data {
	return data{"When": when.At(b.Start, zoneOf(zone))}
}

func (d data) of(name, email, phone, note string) data {
	return d.with("Name", name).with("Email", email).with("Phone", phone).with("Note", note)
}

// R-XN3E-UU67 R-XOBB-8LWW R-3HWA-QOA7 R-JYSH-MRDJ
func TestGetDetails(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon)
	bookable, other := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9)
	f.open(bookable)
	held := f.hold(other, "Dana Green", denver)
	week := [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}}
	month := func(zone string, first, second data) data {
		return calendar(zone, workdays, week, slots{"January 4": {first}, "January 5": {second}})
	}
	target := func(id, zone, fix string) string {
		return "/details?" + url.Values{"time": {id}, "zone": {zone}, "fix": {fix}}.Encode()
	}
	const bookableID, otherID = "2027-01-04T15:00:00Z", "2027-01-05T15:00:00Z"
	filled := func(start time.Time, zone string) data {
		return detailsData(start, zone, held.Fix).of("Dana Green", "dana@example.com", "+44 20 7946 0000", "a note of Dana Green")
	}

	// Before the first pass has ended there is no form, not even the fix's.
	f.want(f.get(target(bookableID, denver, "")), "went-wrong", nil)
	f.want(f.get(target(otherID, denver, held.Fix)), "went-wrong", nil)
	f.wantNotFound(f.get(target("soon", denver, "")))

	f.start()
	f.want(f.get(target(bookableID, denver, "")), "details", detailsData(bookable, denver, ""))
	f.want(f.get("/details?time="+bookableID), "details", detailsData(bookable, ownerZ, ""))
	f.want(f.get(target(bookableID, "Nowhere/At_All", "")), "details", detailsData(bookable, ownerZ, ""))
	for _, secret := range []string{held.Fix, held.Link} {
		f.want(f.get(target(otherID, denver, secret)), "details", filled(other, denver))
		f.want(f.get(target(bookableID, denver, secret)), "details", filled(bookable, denver))
	}
	f.want(f.get(target(bookableID, denver, "unknown")), "details", detailsData(bookable, denver, ""))
	// A standing fix gives no form for another hour that is not bookable.
	f.want(f.get(target("2027-01-06T15:00:00Z", denver, held.Fix)), "calendar-taken", month(denver, free(bookable, denver), taken(other, denver)))

	// Held by somebody, never opened, and passed.
	for _, id := range []string{otherID, "2027-01-06T15:00:00Z", "2026-12-28T16:00:00Z", "0001-01-01T00:00:00Z"} {
		f.want(f.get(target(id, "", "")), "calendar-taken", month(ownerZ, free(bookable, ownerZ), taken(other, ownerZ)))
	}
	for _, id := range []string{"", "tomorrow", "2027-01-04T15:00:00", "2027-01-04T09:00:00-06:00", "2027-01-04T15:00:00.5Z"} {
		f.wantNotFound(f.get(target(id, denver, held.Fix)))
	}

	f.hold(bookable, "Sam Reed", ownerZ)
	f.want(f.get(target(bookableID, denver, "")), "calendar-full", month(denver, taken(bookable, denver), taken(other, denver)))
	if _, err := f.store.Cancel(context.Background(), held.ID, false); err != nil {
		t.Fatal(err)
	}
	f.want(f.get(target(otherID, denver, held.Fix)), "details", detailsData(other, denver, ""))
}

// R-XOBB-8LWW R-XPJ7-MDNL R-XQR4-05EA: a hold stored by the release before this
// one has no secret but its link, which corrects it here as it did there.
func TestHoldOfTheReleaseBefore(t *testing.T) {
	const target = "/details?time=2027-01-04T15%3A00%3A00Z&zone=America%2FChicago"
	f := newFixture(t, noon).start()
	start := at(ownerZ, 2027, time.January, 4, 9)
	f.hold(at(ownerZ, 2027, time.January, 5, 9), "Sam Reed", ownerZ)
	held := f.hold(start, "Dana Green", ownerZ)
	if err := f.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), "UPDATE bookings SET fix = NULL WHERE id = ?", held.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	filled := detailsData(start, ownerZ, held.Link).of("Dana Green", "dana@example.com", "+44 20 7946 0000", "a note of Dana Green")
	cookie := header("Cookie", "hold="+held.Link)
	f.want(f.get(target+"&fix="+held.Link), "details", filled)
	f.want(f.get(target, cookie), "details", filled)
	f.want(f.post(target, typedForm("Sam"), cookie), "check-email", data{"Email": "sam@example.com", "FixURL": target + "&fix=" + held.Link})
	f.post(target, typedForm("Dora"), cookie)
	dora := f.records()[0].Booking
	if dora == nil || dora.Email != "dora@example.com" || f.booking(held.ID).State != store.Cancelled {
		t.Errorf("the hour has %+v", dora)
	}
}

// R-XN3E-UU67
func TestFixEndsWithItsHold(t *testing.T) {
	f := newFixture(t, noon).start()
	start := at(ownerZ, 2027, time.January, 4, 9)
	held := f.hold(start, "Dana Green", ownerZ)
	target := "/details?time=2027-01-04T15:00:00Z&fix=" + held.Fix
	filled := detailsData(start, ownerZ, held.Fix).of("Dana Green", "dana@example.com", "+44 20 7946 0000", "a note of Dana Green")
	f.setClock(noon.Add(2*time.Hour - time.Second))
	f.pass()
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

// R-XPJ7-MDNL
func TestPostDetailsWithProblems(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon, limits(1, 1000)).start()
	start, other := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9)
	f.open(start, other)
	held := f.hold(at(ownerZ, 2027, time.January, 6, 9), "Dana Green", denver)
	const target = "/details?time=2027-01-04T15%3A00%3A00Z&zone=America%2FDenver"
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
	// A correction keeps its secret, and what was typed replaces what was held.
	f.want(f.post(target+"&fix="+held.Fix, url.Values{"email": {"new"}}), "details",
		detailsData(start, denver, held.Fix).of("", "new", "", "").with("NameMissing", true).with("EmailInvalid", true))
	// For a time that is gone GET answers the calendar.
	f.want(f.post("/details?time=2027-01-07T15:00:00Z", nil), "calendar-taken", calendar(ownerZ, workdays,
		[][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
		slots{"January 4": {free(start, ownerZ)}, "January 5": {free(other, ownerZ)}, "January 6": {taken(held.Start, ownerZ)}}))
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
	f.want(f.post(second, form, header("X-Real-Ip", "192.0.2.1", "192.0.2.3")), "too-many", nil)
	none := func(r *http.Request) { r.Header.Del("X-Real-Ip") }
	f.post(second, form, none)
	if b := f.records()[1].Booking; b == nil || b.Name != "Kim" || b.Zone != ownerZ {
		t.Fatalf("recorded %+v", b)
	}
	f.want(f.post(second, form, none), "too-many", nil)
	f.post("/details?time=2027-01-05T15:00:00Z&fix="+f.records()[1].Booking.Fix, form, header("X-Real-Ip", "192.0.2.2"))
	if b := f.records()[1].Booking; b == nil || b.Name != "Kim" || b.State != store.Held {
		t.Fatalf("the fix was not handed on: %+v", b)
	}

	// While GET answers that something went wrong, so does this.
	f.google.fail(http.StatusInternalServerError)
	f.pass()
	f.want(f.post(target, nil), "went-wrong", nil)
}

// R-XQR4-05EA R-3HWA-QOA7
func TestPostDetailsAnswers(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon, limits(1000, 3)).start()
	first, second, third := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9), at(ownerZ, 2027, time.January, 6, 9)
	f.open(first, second, third)
	const zone = "&zone=America%2FDenver"
	const firstT, secondT, thirdT = "/details?time=2027-01-04T15%3A00%3A00Z", "/details?time=2027-01-05T15%3A00%3A00Z", "/details?time=2027-01-06T15%3A00%3A00Z"
	month := func(a, b, c data) data {
		return calendar(denver, workdays, [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
			slots{"January 4": {a}, "January 5": {b}, "January 6": {c}})
	}
	checkEmail := func(email, fix string) data { return data{"Email": email, "FixURL": fix} }

	w := f.post(firstT+zone, typedForm("Dana"))
	dana := f.records()[0].Booking
	f.want(w, "check-email", checkEmail("dana@example.com", firstT+zone+"&fix="+dana.Fix))
	// A correction of the address, to another hour.
	w = f.post(secondT+zone+"&fix="+dana.Fix, typedForm("Dora"))
	dora := f.records()[1].Booking
	f.want(w, "check-email", checkEmail("dora@example.com", secondT+zone+"&fix="+dora.Fix))
	if f.booking(dana.ID).State != store.Cancelled {
		t.Error("the corrected hold stands")
	}

	// An address with a hold, spelled otherwise, without a fix and with one's own.
	form := typedForm("Dora")
	form.Set("email", "DORA@example.com")
	f.want(f.post(firstT+zone, form), "check-email", checkEmail("DORA@example.com", firstT+zone))
	w = f.post(firstT+zone, typedForm("Kim"))
	kim := f.records()[0].Booking
	f.want(w, "check-email", checkEmail("kim@example.com", firstT+zone+"&fix="+kim.Fix))
	f.want(f.post(thirdT+zone+"&fix="+kim.Fix, form), "check-email", checkEmail("DORA@example.com", thirdT+zone+"&fix="+kim.Fix))

	// Taken, by a hold and by an event the last pass did not see.
	f.want(f.post(firstT+zone, typedForm("Sam")), "calendar-taken", month(taken(first, denver), taken(second, denver), free(third, denver)))
	f.google.add("dentist", third, third.Add(time.Hour))
	f.want(f.post(thirdT+zone, typedForm("Sam")), "calendar-full", month(taken(first, denver), taken(second, denver), taken(third, denver)))
	if _, err := f.store.Cancel(context.Background(), kim.ID, false); err != nil {
		t.Fatal(err)
	}
	f.want(f.post(thirdT+zone, typedForm("Sam")), "calendar-taken", month(free(first, denver), taken(second, denver), taken(third, denver)))

	f.schedule(at(ownerZ, 2027, time.January, 7, 9), "Sam", ownerZ)
	f.want(f.post(firstT, typedForm("Sam")), "already-booked", nil)

	// Over the limit of holds.
	f.hold(at(ownerZ, 2027, time.January, 8, 9), "Ada", ownerZ)
	f.hold(at(ownerZ, 2027, time.January, 8, 10), "Bea", ownerZ)
	f.want(f.post(firstT+zone, typedForm("Kim")), "too-many", nil)

	f.google.fail(http.StatusInternalServerError)
	f.want(f.post(firstT+zone, typedForm("Kim")), "went-wrong", nil)
	if b := f.records()[0].Booking; b != nil {
		t.Errorf("%+v holds the hour", b)
	}
}

// R-XRZ0-DX4Z
func TestNothingOfAnothersBooking(t *testing.T) {
	const denver, target = "America/Denver", "/details?time=2027-01-04T15%3A00%3A00Z&zone=America%2FDenver"
	form := typedForm("Dana")
	for _, state := range []string{store.Held, store.Scheduled} {
		var answers []*httptest.ResponseRecorder
		for _, theirs := range []store.Request{
			{Start: at(ownerZ, 2027, time.January, 5, 9), Name: "Dana", Email: "dana@example.com", Phone: "1", Note: "one", Zone: denver},
			{Start: at(ownerZ, 2027, time.January, 4, 9), Name: "Someone Else", Email: "DANA@Example.com", Phone: "2", Note: "another", Zone: "Asia/Tokyo"},
		} {
			f := newFixture(t, noon).start()
			start, elsewhere := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 8, 9)
			f.open(start, theirs.Start)
			if len(answers) > 0 { // so that the other booking has other secrets and another end
				f.hold(elsewhere, "Pat First", ownerZ)
				f.setClock(noon.Add(-time.Minute))
			}
			b, err := f.store.Hold(context.Background(), theirs)
			if err != nil {
				t.Fatal(err)
			}
			if state == store.Scheduled {
				if b, err = f.store.Schedule(context.Background(), b.ID); err != nil {
					t.Fatal(err)
				}
			}
			f.setClock(noon)
			w := f.post(target, form)
			answers = append(answers, w)
			if state == store.Scheduled {
				f.want(w, "already-booked", nil)
				continue
			}
			f.want(w, "check-email", data{"Email": "dana@example.com", "FixURL": target})
			if b.Start.Equal(start) {
				continue
			}
			other := typedForm("Dora")
			f.post(target, other, browser(w))
			if mine := f.records()[0].Booking; mine == nil || mine.Email != "dora@example.com" || mine.State != store.Held {
				t.Errorf("the hour has %+v", mine)
			}
			if got := f.booking(b.ID); got != b {
				t.Errorf("the other hold went from %+v to %+v", b, got)
			}
		}
		a, b := answers[0], answers[1]
		for _, w := range answers {
			w.Header().Del("Date")
		}
		if a.Code != b.Code || !maps.EqualFunc(a.Header(), b.Header(), slices.Equal) || a.Body.String() != b.Body.String() {
			t.Errorf("%s: the answers differ: %d %v and %d %v, %s", state, a.Code, a.Header(), b.Code, b.Header(), difference(a.Body.String(), b.Body.String()))
		}
	}
}

// R-XUET-5GMD
func TestALinkComesByItsEmailAlone(t *testing.T) {
	const target, second = "/details?time=2027-01-04T15:00:00Z", "/details?time=2027-01-05T15:00:00Z"
	f := newFixture(t, noon).start()
	f.open(at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9))
	var bookings []store.Booking
	post := func(what, target string, form url.Values, edits ...edit) *httptest.ResponseRecorder {
		t.Helper()
		w := f.post(target, form, edits...)
		for _, hour := range f.records() {
			if hour.Booking != nil && !slices.Contains(bookings, *hour.Booking) {
				bookings = append(bookings, *hour.Booking)
			}
		}
		var headers strings.Builder
		if err := w.Header().Write(&headers); err != nil {
			t.Fatal(err)
		}
		for _, c := range w.Result().Cookies() {
			value, _ := base64.RawURLEncoding.DecodeString(c.Value)
			headers.Write(value)
		}
		for _, b := range bookings {
			if strings.Contains(headers.String()+w.Body.String(), b.Link) {
				t.Errorf("%s tells the link of the hold of %s", what, b.Name)
			}
		}
		return w
	}
	w := post("a hold", target, typedForm("Dana"))
	post("a hold met", second, typedForm("Dana"))
	post("a hold met by its own browser", second, typedForm("Dana"), browser(w))
	post("a form with problems", target, nil, browser(w))
	w = post("a correction by the cookie", target, typedForm("Dora"), browser(w))
	post("a correction", second+"&fix="+bookings[len(bookings)-1].Fix, typedForm("Dora"))
	f.hold(at(ownerZ, 2027, time.January, 6, 9), "Kim Lee", ownerZ)
	post("a correction that meets a hold", second+"&fix="+bookings[len(bookings)-1].Fix, typedForm("Kim"), browser(w))
	post("a taken hour", second, typedForm("Sam"))
	if len(bookings) != 4 {
		t.Errorf("%d bookings were made or met", len(bookings))
	}
}

// browser is the cookies an answer leaves in a browser, as it sends them back.
func browser(w *httptest.ResponseRecorder) edit {
	var kept []string
	for _, c := range w.Result().Cookies() {
		if c.MaxAge > 0 {
			kept = append(kept, c.Name+"="+c.Value)
		}
	}
	return header("Cookie", strings.Join(kept, "; "))
}

// wantCookie fails unless a Set-Cookie value is this cookie with these
// attributes, in any order, and no other.
func wantCookie(t *testing.T, got, cookie, maxAge string) {
	t.Helper()
	parts := strings.Split(got, "; ")
	slices.Sort(parts[1:])
	if want := []string{cookie, "HttpOnly", "Max-Age=" + maxAge, "Path=/details", "SameSite=Lax", "Secure"}; !slices.Equal(parts, want) {
		t.Errorf("the cookie is %q, want %q", parts, want)
	}
}

// R-XT6W-ROVO R-WRVN-4A4D
func TestCookies(t *testing.T) {
	f := newFixture(t, noon, limits(1000, 1)).start()
	start, other := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9)
	f.open(start, other)
	f.schedule(at(ownerZ, 2027, time.January, 6, 9), "Sam", ownerZ)
	const target, second = "/details?time=2027-01-04T15:00:00Z", "/details?time=2027-01-05T15:00:00Z"
	w := f.post(target, typedForm("Dana"))
	b := f.records()[0].Booking
	got := slices.Sorted(slices.Values(w.Header().Values("Set-Cookie")))
	if len(got) != 2 {
		t.Fatalf("Set-Cookie %q", got)
	}
	wantCookie(t, got[0], "hold="+b.Fix, "7200")
	wantCookie(t, got[1], "typed=", "0")

	met := f.post(second, typedForm("Dana"))
	got = met.Header().Values("Set-Cookie")
	if len(got) != 1 || !strings.HasPrefix(got[0], "typed=") {
		t.Fatalf("Set-Cookie %q", got)
	}
	cookie, _, _ := strings.Cut(got[0], ";")
	wantCookie(t, got[0], cookie, "3600")

	// No other answer sets one.
	answers := map[string]*httptest.ResponseRecorder{
		"the held form": f.get(target, browser(w)), "the typed form": f.get(second, browser(met)), "a correction's form": f.get(target + "&fix=" + b.Fix),
		"the confirm link": f.get("/confirm?k=" + b.Link), "the cancel link": f.get("/cancel?k=" + b.Link),
		"a form with problems": f.post(second, nil), "a taken hour": f.post(target, typedForm("Kim")),
		"too many": f.post(second, typedForm("Kim")), "a call already": f.post(second, typedForm("Sam")), "no hour": f.post("/details", typedForm("Kim")),
	}
	f.google.fail(http.StatusInternalServerError)
	answers["Google failing"] = f.post(second, typedForm("Kim"))
	f.google.fail(0)
	answers["confirmed"] = f.post("/confirm?k="+b.Link, nil)
	answers["cancelled"] = f.post("/cancel?k="+b.Link, nil)
	for name, w := range answers {
		if got := w.Header().Values("Set-Cookie"); len(got) != 0 {
			t.Errorf("%s sets %q", name, got)
		}
	}
}

// R-XT6W-ROVO
func TestHoldCookieEndsWithAShortHold(t *testing.T) {
	f := newFixture(t, noon, func(s *settings.Settings) { s.NoticeHours = 0 }).start()
	start := noon.Add(time.Hour)
	f.open(start)
	for left, maxAge := range map[time.Duration]string{90*time.Second + 500*time.Millisecond: "90", 400 * time.Millisecond: "0"} {
		f.setClock(start.Add(-left))
		w := f.post("/details?time="+when.ID(start), typedForm("Dana"))
		b := f.records()[len(f.records())-1].Booking
		if b == nil {
			t.Fatal("no hold was made")
		}
		got := slices.Sorted(slices.Values(w.Header().Values("Set-Cookie")))
		if len(got) != 2 {
			t.Fatalf("Set-Cookie %q", got)
		}
		wantCookie(t, got[0], "hold="+b.Fix, maxAge)
		if _, err := f.store.Cancel(context.Background(), b.ID, false); err != nil {
			t.Fatal(err)
		}
	}
}

// R-WRVN-4A4D R-XOBB-8LWW R-XPJ7-MDNL
func TestTypedComesBack(t *testing.T) {
	const denver = "America/Denver"
	const target, second = "/details?time=2027-01-04T15%3A00%3A00Z&zone=America%2FDenver", "/details?time=2027-01-05T15%3A00%3A00Z&zone=America%2FDenver"
	f := newFixture(t, noon).start()
	start, other := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9)
	f.open(start, other)
	long := func(s string, n int) string { return strings.Repeat(s, n/len([]rune(s))) }
	longEmail := strings.Repeat("a", 254-len("@example.com")) + "@example.com"
	for i, email := range []string{longEmail, "dana@example.com"} {
		if _, err := f.store.Hold(context.Background(), store.Request{Start: at(ownerZ, 2027, time.January, 6+i, 9), Name: "Dana", Email: email, Zone: ownerZ}); err == nil {
			t.Fatal("an hour never opened was held")
		}
		f.open(at(ownerZ, 2027, time.January, 6+i, 9))
		if _, err := f.store.Hold(context.Background(), store.Request{Start: at(ownerZ, 2027, time.January, 6+i, 9), Name: "Dana", Email: email, Zone: ownerZ}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ name, person, email, phone, note string }{
		{"plain", "Dana", "dana@example.com", "555", "hello"},
		{"empty", "Dana", "dana@example.com", "", ""},
		{"markup", "<b>\"Dana\"; 'x', \\%41", "dana@example.com", "+1 (218)", "a & b\n\n<i>=;,\"\"\nlast"},
		{"spaces at the cuts", strings.Repeat("a", 99) + " b", "dana@example.com", strings.Repeat("5", 39) + " 6", strings.Repeat("a", 1999) + " b"},
		{"ASCII to the limits", long("a", 100), longEmail, long("5", 40), long("some \"words\"\n line", 1980) + strings.Repeat("z", 20)},
		{"line breaks to the limit", long("\"", 100), longEmail, long("\"", 40), "a" + strings.Repeat("\n", 1998) + "b"},
		{"two bytes each", long("é", 100), longEmail, long("é", 40), long("é", 2000)},
		{"three bytes each", long("€", 100), longEmail, long("€", 40), long("€", 2000)},
		{"four bytes each", long("\U00010348", 100), longEmail, long("\U00010348", 40), long("\U00010348", 2000)},
		{"mixed", "Dana", "dana@example.com", "", "x" + long("é\n\U00010348 €", 1995)},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.t = t
			first := func(s string, n int) string { r := []rune(s); return string(r[:min(n, len(r))]) }
			person, phone := first(c.person, 100), first(c.phone, 40)
			note := first(c.note, 2000)
			for len(person)+len(c.email)+len(phone)+len(note) > 2450 {
				note = first(note, len([]rune(note))-1)
			}
			w := f.post(target, url.Values{"name": {c.person}, "email": {c.email}, "phone": {c.phone}, "note": {strings.ReplaceAll(c.note, "\n", "\r\n")}})
			f.want(w, "check-email", data{"Email": c.email, "FixURL": target})
			if got := w.Header().Values("Set-Cookie"); len(got) != 1 || len(got[0]) > 3500 {
				t.Fatalf("Set-Cookie %q", got)
			}
			f.want(f.get(target, browser(w)), "details", detailsData(start, denver, "").of(person, c.email, phone, note))
			f.want(f.get(second, browser(w)), "details", detailsData(other, denver, ""))
		})
	}
	f.t = t

	// It gives the form even once the hour has gone, but not what it was typed
	// for another hour, nor anything when it cannot be read.
	w := f.post(target, typedForm("Dana"))
	cookie := browser(w)
	f.want(f.get(target), "details", detailsData(start, denver, ""))
	kim := f.hold(start, "Kim Lee", ownerZ)
	full := detailsData(start, denver, "").of("Dana", "dana@example.com", "555", "hello")
	f.want(f.get(target, cookie), "details", full)
	f.want(f.post(target, url.Values{"email": {"new"}}, cookie), "details", detailsData(start, denver, "").of("", "new", "", "").with("NameMissing", true).with("EmailInvalid", true))
	// What was typed comes before what a hold has.
	f.want(f.get(target+"&fix="+kim.Fix, cookie), "details", detailsData(start, denver, kim.Fix).of("Dana", "dana@example.com", "555", "hello"))
	value := w.Result().Cookies()[0].Value
	forged := func(name string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(strings.Join([]string{"2027-01-04T15:00:00Z", name, "dana@example.com", "555", "hello"}, "\x00")))
	}
	if forged("Dana") != value {
		t.Fatal("the cookies made up here are not spelled as the scheduler's")
	}
	month := calendar(denver, workdays, [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}}, slots{
		"January 4": {taken(start, denver)}, "January 5": {free(other, denver)},
		"January 6": {taken(at(ownerZ, 2027, time.January, 6, 9), denver)}, "January 7": {taken(at(ownerZ, 2027, time.January, 7, 9), denver)},
	})
	for _, unread := range []string{"", "typed=", "typed=x", "typed=!!", "typed=" + value[1:], "typed=" + value + "!", "other=" + value, "typed=" + forged(""), "typed=" + forged(strings.Repeat("a", 101))} {
		f.want(f.get(target, header("Cookie", unread)), "calendar-taken", month)
	}
	f.google.fail(http.StatusInternalServerError)
	f.pass()
	f.want(f.get(target, cookie), "went-wrong", nil)
}

// R-XN3E-UU67
func TestBackToOnesOwnHold(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon).start()
	start, other := at(ownerZ, 2027, time.January, 4, 9), at(ownerZ, 2027, time.January, 5, 9)
	f.open(start, other)
	const target, second = "/details?time=2027-01-04T15%3A00%3A00Z&zone=America%2FDenver", "/details?time=2027-01-05T15%3A00%3A00Z&zone=America%2FDenver"
	filled := func(b *store.Booking) data {
		return detailsData(start, denver, b.Fix).of(b.Name, b.Email, "555", "hello")
	}
	month := func(first, second data) data {
		return calendar(denver, workdays, [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
			slots{"January 4": {first}, "January 5": {second}})
	}

	cookie := browser(f.post(target, typedForm("Dana")))
	dana := f.records()[0].Booking
	f.want(f.get(target, cookie), "details", filled(dana))
	f.want(f.get(target, header("Cookie", "hold="+dana.Link)), "details", filled(dana)) // as the release before this one set it
	f.want(f.post(target, url.Values{"name": {"Dana"}}, cookie), "details",
		detailsData(start, denver, dana.Fix).of("Dana", "", "", "").with("EmailInvalid", true))

	// It is the browser's own hold only, and only for the hour it holds.
	for _, stranger := range []edit{
		func(*http.Request) {}, header("Cookie", "hold="), header("Cookie", "hold=unknown"), header("Cookie", "hold="+dana.ID), header("Cookie", "other="+dana.Fix),
	} {
		f.want(f.get(target, stranger), "calendar-taken", month(taken(start, denver), free(other, denver)))
		f.want(f.post(target, typedForm("Sam"), stranger), "calendar-taken", month(taken(start, denver), free(other, denver)))
	}
	f.want(f.get(second, cookie), "details", detailsData(other, denver, ""))
	f.want(f.post(second, typedForm("Dana"), cookie), "check-email", data{"Email": "dana@example.com", "FixURL": second})
	if f.booking(dana.ID).State != store.Held {
		t.Fatal("the hold changed")
	}

	// The old form, sent again, replaces the hold; so does the filled one,
	// though its own address names a hold replaced since.
	cookie = browser(f.post(target, typedForm("Dana"), cookie))
	again := f.records()[0].Booking
	if again.ID == dana.ID || again.State != store.Held || f.booking(dana.ID).State != store.Cancelled {
		t.Fatalf("not replaced: %+v", again)
	}
	f.want(f.get(target+"&fix="+dana.Fix, cookie), "details", filled(again))
	cookie = browser(f.post(target+"&fix="+dana.Fix, typedForm("Dora"), cookie))
	dora := f.records()[0].Booking
	if dora.Email != "dora@example.com" || f.booking(again.ID).State != store.Cancelled {
		t.Fatalf("not replaced: %+v", dora)
	}
	// A fix that stands comes before the cookie.
	sam := f.hold(at(ownerZ, 2027, time.January, 6, 9), "Sam Reed", ownerZ)
	f.want(f.get(target+"&fix="+sam.Fix, cookie), "calendar-taken", calendar(denver, workdays,
		[][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
		slots{"January 4": {taken(start, denver)}, "January 5": {free(other, denver)}, "January 6": {taken(sam.Start, denver)}}))

	// Scheduled, it is a taken hour again; ended, a free one with an empty form.
	f.setClock(noon.Add(2 * time.Hour))
	f.pass()
	f.want(f.get(target, cookie), "details", detailsData(start, denver, ""))
	cookie = browser(f.post(target, typedForm("Kim"), cookie))
	f.post("/confirm?k="+f.records()[0].Booking.Link, nil)
	f.want(f.get(target, cookie), "calendar-taken", calendar(denver, workdays,
		[][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
		slots{"January 4": {taken(start, denver)}, "January 5": {free(other, denver)}, "January 6": {free(sam.Start, denver)}}))
}

// R-3KC3-I7RL R-3LJZ-VZIA R-3MRW-9R8Z
func TestStatePages(t *testing.T) {
	const denver, tokyo = "America/Denver", "Asia/Tokyo"
	f := newFixture(t, noon).start()
	expired := f.hold(at(ownerZ, 2027, time.January, 4, 9), "Dana Green", denver)
	cancelled := f.hold(at(ownerZ, 2027, time.January, 5, 9), "Sam Reed", denver)
	called := f.schedule(at(ownerZ, 2027, time.January, 6, 9), "Lee Moss", denver)
	for _, b := range []store.Booking{cancelled, called} {
		if _, err := f.store.Cancel(context.Background(), b.ID, b.ID == called.ID); err != nil {
			t.Fatal(err)
		}
	}
	gone := f.hold(at(ownerZ, 2027, time.January, 7, 9), "Pat Park", denver)
	if _, err := f.store.MarkTaken(context.Background(), gone.ID); err != nil {
		t.Fatal(err)
	}
	started := f.schedule(at(ownerZ, 2026, time.December, 31, 9), "Kim Lee", tokyo)

	both := func(link, page string, d data) {
		t.Helper()
		for _, path := range []string{"/confirm", "/cancel"} {
			f.want(f.post(path+link, nil), page, d)
		}
	}
	all := func(page string, d data) {
		t.Helper()
		both("?k="+started.Link, page, d)
		both("?k="+expired.Link, "expired", leadsTo(denver))
		both("?k="+cancelled.Link, "cancelled", leadsTo(denver))
		both("?k="+called.Link, "cancelled", leadsTo(denver))
		both("?k="+gone.Link, "time-taken", leadsTo(denver))
		for _, link := range []string{"?k=" + strings.Repeat("a", 26), "?k=", "", "?k=" + started.ID} {
			both(link, "notfound", data{"CalendarURL": "/"})
		}
	}
	f.setClock(started.Start)
	all("scheduled", scheduledData(started, tokyo))
	f.setClock(started.Start.Add(time.Hour - time.Second))
	f.google.fail(http.StatusInternalServerError)
	f.pass()
	all("scheduled", scheduledData(started, tokyo))
	f.setClock(started.Start.Add(time.Hour))
	all("call-over", leadsTo(tokyo))
	f.setClock(started.Start.AddDate(3, 0, 0))
	all("call-over", leadsTo(tokyo))
	if got := f.booking(started.ID).State; got != store.Scheduled {
		t.Errorf("the started call is %s", got)
	}
}

// R-3LJZ-VZIA R-3KC3-I7RL R-SOR5-DSMS
func TestConfirm(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon).start()
	b := f.hold(at(ownerZ, 2027, time.January, 4, 9), "Dana Green", denver)
	target := "/confirm?k=" + b.Link
	f.wantNotFound(f.post("/confirm", url.Values{"k": {b.Link}}))

	f.google.fail(http.StatusInternalServerError)
	f.want(f.post(target, nil), "went-wrong", nil)
	if got := f.booking(b.ID); got.State != store.Held || !got.HoldEnds.Equal(b.HoldEnds) || got.Link != b.Link {
		t.Errorf("the hold went from %+v to %+v", b, got)
	}
	f.google.fail(0)
	for range 2 {
		f.want(f.post(target, nil), "scheduled", scheduledData(b, denver))
	}
	if !f.google.has(b.ID) || f.booking(b.ID).State != store.Scheduled {
		t.Error("the call is not on the calendar")
	}
	f.google.fail(http.StatusInternalServerError)
	f.pass() // so that the engine knows it
	if f.engine.Ready() {
		t.Fatal("the engine is ready while Google fails")
	}
	f.want(f.post(target, nil), "scheduled", scheduledData(b, denver))
	f.google.fail(0)
	f.pass()

	blocked := f.hold(at(ownerZ, 2027, time.January, 5, 9), "Sam Reed", denver)
	f.google.add("dentist", blocked.Start, blocked.Start.Add(time.Hour))
	for range 2 {
		f.want(f.post("/confirm?k="+blocked.Link, nil), "time-taken", leadsTo(denver))
	}

	// One that ends while Google is asked is answered as it is by then.
	late := f.hold(at(ownerZ, 2027, time.January, 6, 9), "Kim Lee", denver)
	f.pass() // so that nothing but the press below asks Google anything
	f.google.mu.Lock()
	f.google.during = func() { f.setClock(noon.Add(2 * time.Hour)) }
	f.google.mu.Unlock()
	f.want(f.post("/confirm?k="+late.Link, nil), "expired", leadsTo(denver))
}

// R-3MRW-9R8Z R-3KC3-I7RL
func TestCancel(t *testing.T) {
	const denver = "America/Denver"
	for _, answering := range []bool{true, false} {
		f := newFixture(t, noon).start()
		held := f.hold(at(ownerZ, 2027, time.January, 4, 9), "Dana Green", denver)
		scheduled := f.schedule(at(ownerZ, 2027, time.January, 5, 9), "Sam Reed", denver)
		if !answering {
			f.google.fail(http.StatusInternalServerError)
			f.pass()
		}
		f.wantNotFound(f.post("/cancel", url.Values{"k": {held.Link}}))
		for _, b := range []store.Booking{held, scheduled} {
			target := "/cancel?k=" + b.Link
			if got := f.booking(b.ID).State; got != b.State {
				t.Errorf("before the press it is %s", got)
			}
			for range 2 {
				f.want(f.post(target, nil), "cancelled", leadsTo(denver))
				if got := f.booking(b.ID).State; got != store.Cancelled {
					t.Errorf("it is %s", got)
				}
			}
		}
		// The held time is free at once: another visitor can hold it.
		if _, err := f.store.Hold(context.Background(), store.Request{Start: held.Start, Name: "Kim", Email: "kim@example.com", Zone: denver}); err != nil {
			t.Errorf("the time is not free: %v", err)
		}
		f.google.fail(0)
		f.pass()
		f.want(f.getTaken(denver), "calendar-taken", calendar(denver, workdays,
			[][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}},
			slots{"January 4": {taken(held.Start, denver)}, "January 5": {free(scheduled.Start, denver)}}))
	}
}

// R-3MRW-9R8Z
func TestCancelOfAStartedCall(t *testing.T) {
	const denver = "America/Denver"
	f := newFixture(t, noon).start()
	b := f.schedule(at(ownerZ, 2027, time.January, 4, 9), "Dana Green", denver)
	target := "/cancel?k=" + b.Link
	f.setClock(b.Start)
	f.want(f.post(target, nil), "scheduled", scheduledData(b, denver))
	f.setClock(b.Start.Add(time.Hour))
	f.want(f.post(target, nil), "call-over", leadsTo(denver))
	if got := f.booking(b.ID); got != b {
		t.Errorf("the call went from %+v to %+v", b, got)
	}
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

	f.wantForward(f.do(http.MethodPost, "/", filler("zone=UTC", 65536)), http.StatusSeeOther, siteURL+"?zone=UTC")
	multipart := "--x\r\nContent-Disposition: form-data; name=\"zone\"\r\n\r\nUTC\r\n--x--\r\n"
	f.wantRedirect(f.do(http.MethodPost, "/", multipart, header("Content-Type", "multipart/form-data; boundary=x")), http.StatusSeeOther, siteURL+"?zone=UTC")
	f.do(http.MethodPost, details, filler(person, 65536))
	if b := f.records()[0].Booking; b == nil || b.Name != "Kim" {
		t.Errorf("a body of 65536 bytes made %+v", b)
	}
}
