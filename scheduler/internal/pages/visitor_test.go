package pages_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/pages"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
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

// R-7YWK-ZL3B
func TestAssets(t *testing.T) {
	f := newFixture(t, noon)
	types := map[string]string{
		"scheduler.css":       "text/css; charset=utf-8",
		"InterVariable.woff2": "font/woff2",
		"OFL.txt":             "text/plain; charset=utf-8",
	}
	entries, err := fs.ReadDir(scheduler.Assets(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []edit{guest, asOwner} {
		served := 0
		for _, entry := range entries {
			w := f.get("/assets/"+entry.Name(), who)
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
		f.wantNotFound(f.get("/assets/", who))
		f.wantNotFound(f.get("/scheduler.css", who))
	}
}

// R-804H-DCU0
func TestUnknownAddressesAndHead(t *testing.T) {
	f := newFixture(t, noon).start()
	held := f.hold(at(ownerZ, 2027, time.January, 4, 10), "Dana Green", ownerZ)
	f.open(at(ownerZ, 2027, time.January, 5, 10))
	long := strings.Repeat("a", 4000)
	for _, target := range []string{
		"/nope", "/index.html", "/details/", "/confirm/x", "/assets", "/ownership", "/events", "/Confirm",
		"//", "//confirm", "/confirm/", "/confirm//", "/./confirm", "/x/../confirm", "/confirm/../cancel", "/confirm/..", "//details", "/details/.", "/.", "/%2Fcancel", "//video-call.ics", "//owner", "/x/../owner",
		"/" + long, "//" + long, "/confirm/" + long + "/../../cancel",
	} {
		for _, query := range []string{"", "?k=" + held.Link, "?k=" + long + "&zone=" + long} {
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
				w := f.do(method, target+query, "")
				f.wantNotFound(w)
				if location := w.Header().Values("Location"); len(location) != 0 {
					t.Errorf("%.60s leads to %.60q", target+query, location)
				}
			}
			if w := f.do(http.MethodHead, target+query, ""); w.Code != http.StatusNotFound || w.Header().Get("Location") != "" {
				t.Errorf("HEAD %.60s answers %d", target+query, w.Code)
			}
		}
	}
	for _, target := range []string{"/", "/details?time=2027-01-05T16:00:00Z", "/confirm?k=" + held.Link, "/cancel?k=" + held.Link, "/video-call.ics?k=" + held.Link, "/assets/scheduler.css"} {
		for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
			f.wantNotFound(f.do(method, target, ""))
		}
	}
	f.wantNotFound(f.do(http.MethodOptions, "*", ""))
	f.wantNotFound(f.post("/assets/scheduler.css", nil))
	f.wantNotFound(f.post("/video-call.ics?k="+held.Link, nil))
	for _, target := range []string{"/owner/", "/owner/nope", "/owner/times", "/owner/cancel?call=" + held.ID, "/owner/../confirm?k=" + held.Link} {
		f.wantNotFound(f.get(target, asOwner))
	}
	f.wantNotFound(f.post("/owner", nil, asOwner))
	f.wantNotFound(f.do(http.MethodDelete, "/owner", "", asOwner))

	head := func(target string, who edit) {
		t.Helper()
		get, head := f.get(target, who), f.do(http.MethodHead, target, "", who)
		if head.Code != get.Code || !maps.EqualFunc(head.Header(), get.Header(), slices.Equal) || head.Body.Len() != 0 {
			t.Errorf("HEAD %s: %d %v, %d bytes; GET %d %v", target, head.Code, head.Header(), head.Body.Len(), get.Code, get.Header())
		}
	}
	everything := func() {
		t.Helper()
		for _, target := range []string{
			"/", "/?zone=Asia/Tokyo", "/nope", "/details", "/details?time=2027-01-05T16:00:00Z&zone=UTC&fix=" + held.Fix,
			"/confirm?k=" + held.Link, "/confirm?k=x", "/cancel?k=" + held.Link, "/cancel", "/video-call.ics?k=" + held.Link,
			"/owner", "/owner?call=" + held.ID, "/owner/times", "/owner/cancel?call=" + held.ID,
			"/assets/scheduler.css", "/assets/InterVariable.woff2", "/assets/OFL.txt",
		} {
			for _, who := range []edit{guest, asOwner, as("another", "another@example.com")} {
				head(target, who)
			}
		}
	}
	everything()
	f.db.SetFailing(true)
	everything()
}

// R-867Z-A7JH
func TestOnlyTheOwnersFormsActOnAnything(t *testing.T) {
	// What is left of each limit is the one hold made at the end.
	f := newFixture(t, noon, func(s *settings.Settings) { s.RequestsPerHour, s.MaxHolds, s.EmailsPerDay = 1, 2, 4 })
	held := f.hold(at(ownerZ, 2027, time.January, 4, 10), "Dana Green", ownerZ)
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 5, 10), "Sam Reed", ownerZ)
	gone := f.schedule(at(ownerZ, 2027, time.January, 6, 10), "Kim Lee", ownerZ)
	if _, err := f.store.Cancel(context.Background(), gone.ID, false); err != nil {
		t.Fatal(err)
	}
	open := at(ownerZ, 2027, time.January, 7, 10)
	f.open(open)
	f.start() // whose errands send every email there is

	gone = f.booking(gone.ID)
	contacts, records := f.google.count(), f.records()
	const openID, heldID = "2027-01-07T16:00:00Z", "2027-01-04T16:00:00Z"
	targets := []string{
		"/", "/?zone=Asia/Tokyo", "/nope", "/assets/scheduler.css", "/details", "/confirm", "/cancel",
		"/details?time=" + openID, "/details?time=" + openID + "&fix=" + held.Fix, "/details?time=" + heldID + "&fix=" + held.Fix, "/details?time=" + openID + "&fix=" + held.Link,
		"/video-call.ics?k=" + scheduled.Link, "/owner", "/owner?call=" + scheduled.ID,
	}
	for _, b := range []store.Booking{held, scheduled, gone} {
		targets = append(targets, "/confirm?k="+b.Link, "/cancel?k="+b.Link, "/confirm?k="+b.Fix, "/cancel?k="+b.Fix)
	}
	forms := []string{"/owner/times", "/owner/times?close=" + openID, "/owner/cancel?call=" + scheduled.ID}
	body := url.Values{
		"name": {"Ada Moss"}, "email": {"ada@example.com"}, "phone": {"555"}, "note": {"hello"}, "zone": {"UTC"},
		"close": {openID}, "call": {scheduled.ID}, "k": {held.Link}, "fix": {held.Fix}, "time": {openID},
	}.Encode()
	stranger := as("another", "another@example.com")
	for range 3 {
		for _, target := range targets {
			for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodDelete} {
				for _, who := range []edit{guest, stranger, asOwner, header("Cookie", "hold="+held.Fix), header("Cookie", "hold="+held.Link)} {
					f.do(method, target, body, who)
				}
			}
		}
		for _, target := range forms {
			for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete} {
				f.do(method, target, body, asOwner)
			}
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				f.do(method, target, body)
				f.do(method, target, body, stranger, header("Origin", origin))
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
	for _, b := range []store.Booking{held, gone} {
		if got := f.booking(b.ID); got != b {
			t.Errorf("the booking of %s went from %+v to %+v", b.Name, b, got)
		}
	}

	// The address they all came from has its one request yet, and with it goes
	// the last hold and the last email there may be.
	request := store.Request{Start: open, Name: "Ada Moss", Email: "ada@example.com", Zone: ownerZ}
	if _, err := f.engine.Request(context.Background(), clientAddress, request); err != nil {
		t.Errorf("a request of its own is refused: %v", err)
	}
	if _, err := f.engine.Request(context.Background(), clientAddress, request); !errors.Is(err, store.ErrLimit) {
		t.Errorf("the limits are not in force: %v", err)
	}
}

// R-82KA-4WBE
func TestStoreUnreachable(t *testing.T) {
	f := newFixture(t, noon).start()
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 6, 10), "Kim Lee", ownerZ)
	closed, open := at(ownerZ, 2027, time.January, 5, 11), at(ownerZ, 2027, time.January, 5, 10)
	f.open(open)
	const closedID, openID = "2027-01-05T17:00:00Z", "2027-01-05T16:00:00Z"
	cancelled := "/owner/cancel?call=" + scheduled.ID
	before := f.get("/owner", asOwner)
	f.db.SetFailing(true)
	f.want(f.get("/owner", asOwner), "went-wrong", nil)
	if w := f.do(http.MethodHead, "/owner", "", asOwner); w.Code != http.StatusServiceUnavailable {
		t.Errorf("HEAD answers %d", w.Code)
	}
	f.want(f.post("/owner/times", url.Values{"open": {closedID}}, asOwner), "went-wrong", nil)
	f.want(f.post("/owner/times", url.Values{"close": {openID}}, asOwner), "went-wrong", nil)
	f.want(f.post(cancelled, nil, asOwner), "went-wrong", nil)

	// Once it is over they were not done, and sent again each is.
	f.db.SetFailing(false)
	if w := f.get("/owner", asOwner); w.Code != http.StatusOK || w.Body.String() != before.Body.String() {
		t.Errorf("the screen is answered %d, %s", w.Code, difference(w.Body.String(), before.Body.String()))
	}
	const week = "/owner#week-2027-01-04"
	f.wantRedirect(f.post("/owner/times", url.Values{"open": {closedID}}, asOwner), http.StatusSeeOther, week)
	f.wantRedirect(f.post("/owner/times", url.Values{"close": {openID}}, asOwner), http.StatusSeeOther, week)
	f.wantRedirect(f.post(cancelled, nil, asOwner), http.StatusSeeOther, week)
	for _, hour := range f.records() {
		if hour.Start.Equal(closed) != hour.Opened && !hour.Start.Equal(scheduled.Start) {
			t.Errorf("%s opened: %v", hour.Start, hour.Opened)
		}
	}
	if got := f.booking(scheduled.ID).State; got != store.Cancelled {
		t.Errorf("the call is %s", got)
	}
}

// R-82KA-4WBE
func TestEngineStopped(t *testing.T) {
	f := newFixture(t, noon).start()
	call := f.schedule(at(ownerZ, 2027, time.January, 4, 10), "Dana Green", ownerZ)
	f.open(at(ownerZ, 2027, time.January, 5, 9))
	f.engine.Stop(context.Background()) // it refuses new work, its last pass still fresh
	f.want(f.post("/owner/times", url.Values{"close": {"2027-01-05T15:00:00Z"}}, asOwner), "went-wrong", nil)
	f.want(f.post("/owner/cancel?call="+call.ID, nil, asOwner), "went-wrong", nil)
	if got := f.booking(call.ID); got != call {
		t.Errorf("the call went from %+v to %+v", call, got)
	}
}

// R-7RL6-OYN5
func TestPagesInTheOwnersYear(t *testing.T) {
	f := newFixture(t, noon)
	for _, c := range []struct {
		now  time.Time
		year int
	}{
		{time.Date(2027, time.January, 1, 3, 0, 0, 0, time.UTC), 2026},
		{time.Date(2027, time.January, 1, 7, 0, 0, 0, time.UTC), 2027},
	} {
		f.setClock(c.now)
		f.want(f.get("/nope"), "notfound", data{"CalendarURL": siteURL, "Year": c.year})
		f.want(f.get("/owner", as("another", "another@example.com")), "not-owner", data{"CalendarURL": siteURL, "Year": c.year})
		f.db.SetFailing(true)
		f.want(f.get("/owner", asOwner), "went-wrong", data{"Year": c.year})
		f.db.SetFailing(false)
	}
	// The owner's screen, the fourth page, is TestOwnerScreen's.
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

// overlong spells a zone at a length no visitor's browser would.
var overlong = "America" + strings.Repeat("/", 2000) + "Chicago"

// zones is where the zone a request carries leads: what follows the site's
// address, the same for the calendar and the form.
var zones = map[string]string{
	"":                               "",
	"America/New_York":               "?zone=America%2FNew_York",
	"America/Argentina/Buenos_Aires": "?zone=America%2FArgentina%2FBuenos_Aires",
	"UTC":                            "?zone=UTC",
	ownerZ:                           "?zone=America%2FChicago",
	"Nowhere/At_All":                 "?zone=America%2FChicago",
	"Local":                          "?zone=America%2FChicago",
	"../etc":                         "?zone=America%2FChicago",
	"a b&c=d#e/é":                    "?zone=America%2FChicago",
	overlong:                         "?zone=America%2FChicago",
}

// R-7ST3-2QDU R-3D0P-7LBF
func TestCalendarForwards(t *testing.T) {
	f := newFixture(t, noon)
	f.inEveryWeather(func() {
		for zone, address := range zones {
			address = siteURL + address
			query := "/?zone=" + url.QueryEscape(zone)
			f.wantForward(f.get(query), http.StatusFound, address)
			f.wantForward(f.do(http.MethodHead, query, ""), http.StatusFound, address)
			f.wantForward(f.post("/", url.Values{"zone": {zone}}), http.StatusSeeOther, address)
			// Of a POST only the form's field counts.
			f.wantForward(f.post("/?zone=Asia/Tokyo", url.Values{"zone": {zone}}), http.StatusSeeOther, address)
		}
		for _, target := range []string{"/", "/?other=UTC", "/?zone=%zz"} {
			f.wantForward(f.get(target), http.StatusFound, siteURL)
		}
		f.wantForward(f.get("/?zone=America/New_York"), http.StatusFound, siteURL+"?zone=America%2FNew_York")
		for _, target := range []string{"/", "/?zone=Asia/Tokyo"} {
			f.wantForward(f.post(target, nil), http.StatusSeeOther, siteURL)
			f.wantForward(f.post(target, url.Values{"other": {"UTC"}}), http.StatusSeeOther, siteURL)
		}
	})

	utc := siteURL + "?zone=UTC"
	f.wantForward(f.do(http.MethodPost, "/", filler("zone=UTC", 65536)), http.StatusSeeOther, utc)
	const multipart = "--x\r\nContent-Disposition: form-data; name=\"zone\"\r\n\r\nUTC\r\n--x--\r\n"
	inParts := header("Content-Type", "multipart/form-data; boundary=x")
	f.wantForward(f.do(http.MethodPost, "/", multipart, inParts), http.StatusSeeOther, utc)
	for _, w := range []*httptest.ResponseRecorder{
		f.do(http.MethodPost, "/", filler("zone=UTC", 65537)),
		f.do(http.MethodPost, "/", "zone=UTC&y=%zz"),
		f.do(http.MethodPost, "/", `{"zone":"UTC"}`, header("Content-Type", "application/json")),
		f.do(http.MethodPost, "/", "zone=UTC", header("Content-Type")),
		f.do(http.MethodPost, "/", "zone=UTC", inParts),
		f.do(http.MethodPost, "/", "", broken("zone=UTC")),
	} {
		f.wantForward(w, http.StatusSeeOther, siteURL)
	}
}

// filler lengthens a form to so many bytes with a field nothing reads.
func filler(form string, size int) string {
	return form + "&x=" + strings.Repeat("x", size-len(form)-3)
}

// broken has a request's body fail once text has been read of it.
func broken(text string) edit {
	return func(r *http.Request) {
		r.Body = io.NopCloser(io.MultiReader(strings.NewReader(text), iotest.ErrReader(errors.New("cut off"))))
		r.ContentLength = -1
	}
}

// links is where the old address of each kind of link leads.
var links = map[string]string{"/confirm": siteURL + "confirm/#k=", "/cancel": siteURL + "cancel/#k=", "/video-call.ics": siteURL + "calendar/#k="}

// R-7U0Z-GI4J R-3D0P-7LBF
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
	f.inEveryWeather(func() {
		for path, page := range links {
			for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
				if method == http.MethodPost && path == "/video-call.ics" {
					continue
				}
				status := http.StatusFound
				if method == http.MethodPost {
					status = http.StatusSeeOther
				}
				for _, k := range []string{
					held.Link, scheduled.Link, over.Link, expired.Link, cancelled.Link, gone.Link,
					held.Fix, strings.Repeat("a", 26),
				} {
					w := f.do(method, path+"?k="+k, "k=x")
					f.wantForward(w, status, page+k)
					// The secret is in nothing the site, or anybody on the way, is told.
					before, _, _ := strings.Cut(w.Header().Get("Location"), "#")
					w.Header().Set("Location", before)
					if told := headers(t, w); strings.Contains(told, k) {
						t.Errorf("%s tells the secret: %q", path, told)
					}
				}
				for _, k := range []string{
					"x", held.Link + "a", held.Link[1:], strings.ToUpper(held.Link), held.Link[:25] + "1", held.Link[:25] + "\n", "a b&c=d#e/é", strings.Repeat("a", 4000),
				} {
					// That the page is told no link is that k is nowhere.
					f.wantForward(f.do(method, path+"?k="+url.QueryEscape(k), "k="+held.Link), status, page)
				}
				for _, target := range []string{path, path + "?k=", path + "?other=" + held.Link, path + "?k=%zz"} {
					f.wantForward(f.do(method, target, "k="+held.Link), status, page)
				}
			}
		}
	})
}

// headers is an answer's header as it is sent.
func headers(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var b strings.Builder
	if err := w.Header().Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// R-7V8V-U9V8 R-3D0P-7LBF
func TestDetailsForward(t *testing.T) {
	f := newFixture(t, noon)
	f.open(at(ownerZ, 2027, time.January, 4, 9))
	held := f.hold(at(ownerZ, 2027, time.January, 5, 9), "Dana Green", "Asia/Tokyo")
	const open = "2027-01-04T15:00:00Z"
	const nowhere = siteURL + "confirm/#k="
	f.inEveryWeather(func() {
		check := func(query url.Values, address string) {
			t.Helper()
			target := "/details?" + query.Encode()
			f.wantForward(f.get(target), http.StatusFound, address)
			f.wantForward(f.do(http.MethodHead, target, ""), http.StatusFound, address)
			// Nothing of the form a page once drew is carried.
			f.wantForward(f.post(target, url.Values{"time": {open}, "zone": {"UTC"}, "fix": {held.Link}, "name": {"Kim"}, "email": {"kim@example.com"}}), http.StatusSeeOther, address)
		}
		for zone, carried := range zones {
			check(url.Values{"time": {open}, "zone": {zone}}, siteURL+carried+"#time=2027-01-04T15%3A00%3A00Z")
		}
		for id, spelled := range map[string]string{
			open:                   "2027-01-04T15%3A00%3A00Z",
			"2027-01-05T15:00:00Z": "2027-01-05T15%3A00%3A00Z", // held
			"2027-01-06T15:00:00Z": "2027-01-06T15%3A00%3A00Z", // never opened
			"2026-12-28T16:00:00Z": "2026-12-28T16%3A00%3A00Z", // passed
			"0001-01-01T00:00:00Z": "0001-01-01T00%3A00%3A00Z",
		} {
			check(url.Values{"time": {id}}, siteURL+"#time="+spelled)
			check(url.Values{"time": {id}, "fix": {""}}, siteURL+"#time="+spelled)
			for _, fix := range []string{held.Fix, held.Link, strings.Repeat("a", 26)} {
				check(url.Values{"time": {id}, "fix": {fix}}, siteURL+"#time="+spelled+"&fix="+fix)
				check(url.Values{"time": {id}, "zone": {"America/Denver"}, "fix": {fix}}, siteURL+"?zone=America%2FDenver#time="+spelled+"&fix="+fix)
			}
			for _, fix := range []string{"x", held.Fix + "a", held.Fix[1:], strings.ToUpper(held.Fix), "a b&c=d#e/é", strings.Repeat("a", 4000)} {
				check(url.Values{"time": {id}, "zone": {"America/Denver"}, "fix": {fix}}, nowhere)
			}
		}
		check(nil, nowhere)
		for _, id := range []string{"", "tomorrow", "2027-01-04T15:00:00", "2027-01-04T09:00:00-06:00", "2027-01-04T15:00:00.5Z", "2027-02-30T15:00:00Z", strings.Repeat("2", 4000)} {
			check(url.Values{"time": {id}}, nowhere)
			check(url.Values{"time": {id}, "zone": {"UTC"}, "fix": {held.Fix}}, nowhere)
		}
	})
}

// counted is a body without an end that counts what is read of it.
type counted struct {
	start io.Reader
	read  int
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.start.Read(p)
	if err != nil {
		for n = range p {
			p[n] = 'x'
		}
		n = len(p)
	}
	c.read += n
	return n, nil
}

func (*counted) Close() error { return nil }

// R-7WGS-81LX
func TestForwardsAreShortAndTheirBodiesUnread(t *testing.T) {
	f := newFixture(t, noon).start()
	held := f.hold(at(ownerZ, 2027, time.January, 5, 9), "Dana Green", ownerZ)
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 6, 9), "Sam Reed", ownerZ)
	long, secret := strings.Repeat("a", 4000), strings.Repeat("a", 26)
	const id = "2027-01-04T15:00:00Z"
	// As long as a zone's name may be, and each slash is three bytes once sent.
	slashes := "America" + strings.Repeat("/", 50) + "Chicago"
	targets := []string{"/", "/details", "/confirm", "/cancel", "/video-call.ics"}
	for _, zone := range []string{"UTC", slashes, overlong, "America/Argentina/ComodRivadavia", long} {
		targets = append(targets, "/?zone="+zone, "/?zone="+zone+"&zone="+long)
		for _, fix := range []string{"", secret, held.Fix, long} {
			targets = append(targets, "/details?time="+id+"&zone="+zone+"&fix="+fix, "/details?time="+id+"&time="+long+"&zone="+zone+"&fix="+fix+"&fix="+long+"&"+long+"="+long)
		}
	}
	for path := range links {
		for _, k := range []string{secret, held.Link, scheduled.Link, long, "%zz" + long, strings.Repeat("%2F", 1000)} {
			targets = append(targets, path+"?k="+k, path+"?k="+k+"&k="+long, path+"?"+long+"&k="+k)
		}
	}
	form := func(text, contentType string) edit {
		return func(r *http.Request) {
			r.Body, r.ContentLength = io.NopCloser(strings.NewReader(text)), int64(len(text))
			r.Header.Set("Content-Type", contentType)
		}
	}
	// What no request's own query has, so that any of it carried would show.
	elsewhere := url.Values{"zone": {"Asia/Tokyo"}, "time": {"2027-01-05T15:00:00Z"}, "fix": {scheduled.Fix}, "k": {scheduled.Fix}}
	var parts strings.Builder
	for name, values := range elsewhere {
		parts.WriteString("--x\r\nContent-Disposition: form-data; name=\"" + name + "\"\r\n\r\n" + values[0] + "\r\n")
	}
	parts.WriteString("--x--\r\n")
	withZone := []edit{form(elsewhere.Encode(), formType), form(parts.String(), "multipart/form-data; boundary=x")}
	others := []edit{
		form("time="+id+"&fix="+held.Link+"&k="+held.Link+"&name=Kim&email=kim%40example.com", formType),
		form(`{"k":"`+held.Link+`"}`, "application/json"),
		form("%zz", formType), form(filler("x=x", 65537), formType), broken("k=x"),
		header("Cookie", "hold="+held.Fix+"; typed=x"), header("Cookie", "hold="+held.Link),
		asOwner, as("another", "another@example.com"), header("Origin", "https://elsewhere.example.test"),
	}
	for _, target := range targets {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
			if method == http.MethodPost && strings.HasPrefix(target, "/video-call.ics") {
				continue
			}
			plain := f.do(method, target, "")
			address := plain.Header().Get("Location")
			if !strings.HasPrefix(address, siteURL) || len(address) > len(siteURL)+300 {
				t.Errorf("%s %.80s leads to %d bytes, %.80q", method, target, len(address), address)
			}
			bodies := others
			if method != http.MethodPost || !strings.HasPrefix(target, "/?") && target != "/" {
				bodies = slices.Concat(others, withZone)
			}
			for i, other := range bodies {
				w := f.do(method, target, "", other)
				if w.Code != plain.Code || !maps.EqualFunc(w.Header(), plain.Header(), slices.Equal) || w.Body.String() != plain.Body.String() {
					t.Errorf("%s %.80s with %d is answered %d %v, and without %d %v", method, target, i, w.Code, w.Header(), plain.Code, plain.Header())
				}
			}
		}
	}
	for _, zone := range []string{slashes, overlong, long} {
		if address := f.post("/", url.Values{"zone": {zone}}).Header().Get("Location"); len(address) > len(siteURL)+300 {
			t.Errorf("the form's zone leads to %d bytes", len(address))
		}
	}

	for _, target := range []string{"/", "/details?time=" + id, "/confirm?k=" + held.Link, "/cancel?k=" + held.Link, "/video-call.ics", "/nope", "/assets/OFL.txt", "/owner", "/owner/times", "/owner/cancel?call=" + scheduled.ID} {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut} {
			for _, who := range []edit{guest, asOwner, as("another", "another@example.com")} {
				for contentType, start := range map[string]string{
					formType: "zone=UTC&close=" + id + "&x=", "multipart/form-data; boundary=x": "--x\r\nContent-Disposition: form-data; name=\"zone\"\r\n\r\n", "application/json": "{",
				} {
					body := &counted{start: strings.NewReader(start)}
					f.do(method, target, "", who, header("Content-Type", contentType), func(r *http.Request) { r.Body, r.ContentLength = body, -1 })
					if body.read > 65537 {
						t.Errorf("%s %s: %d bytes were read", method, target, body.read)
					}
				}
			}
		}
	}
}

// R-83S6-IO23
func TestTheOwnersUnreadableForms(t *testing.T) {
	f := newFixture(t, noon).start()
	f.open(at(ownerZ, 2027, time.January, 4, 9))
	scheduled := f.schedule(at(ownerZ, 2027, time.January, 6, 9), "Sam Reed", ownerZ)
	records := f.records()
	cancel := "/owner/cancel?call=" + scheduled.ID
	for _, c := range []struct{ target, form string }{
		{"/owner/times", "open=2027-01-04T16:00:00Z"}, {"/owner/times", "close=2027-01-04T15:00:00Z"}, {cancel, "x=x"},
	} {
		f.wantNotFound(f.do(http.MethodPost, c.target, filler(c.form, 65537), asOwner))
		f.wantNotFound(f.do(http.MethodPost, c.target, c.form+"&y=%zz", asOwner))
		f.wantNotFound(f.do(http.MethodPost, c.target, `{"a":"b"}`, asOwner, header("Content-Type", "application/json")))
		f.wantNotFound(f.do(http.MethodPost, c.target, "no parts", asOwner, header("Content-Type", "multipart/form-data; boundary=x")))
		f.wantNotFound(f.do(http.MethodPost, c.target, "", asOwner, broken(c.form)))
	}
	if after := f.records(); len(after) != len(records) || !after[0].Opened || f.booking(scheduled.ID) != scheduled {
		t.Errorf("the records went from %+v to %+v", records, after)
	}

	// One byte less and they do what they ask.
	f.wantRedirect(f.do(http.MethodPost, "/owner/times", filler("close=2027-01-04T15:00:00Z", 65536), asOwner), http.StatusSeeOther, "/owner#week-2027-01-04")
	f.wantRedirect(f.do(http.MethodPost, cancel, filler("x=x", 65536), asOwner), http.StatusSeeOther, "/owner#week-2027-01-04")
	if after := f.records(); len(after) != 1 || f.booking(scheduled.ID).State != store.Cancelled {
		t.Errorf("the records are %+v", after)
	}
}
