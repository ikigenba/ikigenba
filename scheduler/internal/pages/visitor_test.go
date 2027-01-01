package pages_test

import (
	"bytes"
	"context"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/pages"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
)

// R-GWOK-78CV
func TestExports(t *testing.T) {
	var got []string
	for _, field := range reflect.VisibleFields(reflect.TypeFor[pages.Config]()) {
		got = append(got, field.Name+" "+field.Type.String())
	}
	if want := []string{"Calls *calls.Engine", "Settings settings.Settings", "ServicesPath string", "Now func() time.Time"}; !slices.Equal(got, want) {
		t.Errorf("the fields are %q, want %q", got, want)
	}
	func(func(pages.Config) http.Handler) {}(pages.New)
	const name string = pages.ServiceName
	if name != "scheduler" {
		t.Fatal(name)
	}
}

// R-VJVP-G2LG
func TestWhatIsAnswered(t *testing.T) {
	f := newFixture(t, noon)
	get := func(target string, status int, who edit) []byte {
		t.Helper()
		w, head := f.get(target, who), f.do(http.MethodHead, target, "", who)
		if w.Code != status {
			t.Errorf("GET %s answers %d, want %d", target, w.Code, status)
		}
		if head.Code != w.Code || !maps.EqualFunc(head.Header(), w.Header(), slices.Equal) || head.Body.Len() != 0 {
			t.Errorf("HEAD %s: %d %v, %d bytes; GET %d %v", target, head.Code, head.Header(), head.Body.Len(), w.Code, w.Header())
		}
		return w.Body.Bytes()
	}
	for _, target := range []string{"/", "/details", "/confirm", "/cancel", "/video-call.ics"} {
		get(target, http.StatusFound, guest)
	}
	get("/owner", http.StatusOK, asOwner)
	for name, contentType := range map[string]string{"scheduler.css": "text/css", "InterVariable.woff2": "font/woff2", "OFL.txt": "text/plain"} {
		file, err := fs.ReadFile(scheduler.Assets(), name)
		if err != nil {
			t.Fatal(err)
		}
		for _, who := range []edit{guest, another, asOwner} {
			if body := get("/assets/"+name, http.StatusOK, who); !bytes.Equal(body, file) {
				t.Errorf("%s is answered with %d bytes of something else", name, len(body))
			}
			if got := mediaType(f.get("/assets/"+name, who)); got != contentType {
				t.Errorf("%s is %q", name, got)
			}
		}
	}
	for _, target := range []string{"/", "/details", "/confirm", "/cancel", "/owner/times", "/owner/move", "/owner/length", "/owner/cancel"} {
		if w := f.do(http.MethodPost, target, "", asOwner); w.Code != http.StatusSeeOther {
			t.Errorf("POST %s answers %d", target, w.Code)
		}
	}
	for _, c := range []struct{ method, target string }{
		{http.MethodGet, "/nope"}, {http.MethodGet, "/details/"}, {http.MethodGet, "/ownership"}, {http.MethodGet, "/assets/"}, {http.MethodGet, "/assets/owner.html"},
		{http.MethodPut, "/"}, {http.MethodDelete, "/confirm"}, {http.MethodPost, "/video-call.ics"}, {http.MethodPost, "/assets/scheduler.css"},
		{http.MethodGet, "/owner/times"}, {http.MethodGet, "/owner/move"}, {http.MethodGet, "/owner/length"}, {http.MethodGet, "/owner/cancel"}, {http.MethodGet, "/owner/nope"}, {http.MethodPost, "/owner"}, {http.MethodDelete, "/owner"},
	} {
		f.want(f.do(c.method, c.target, "", asOwner), "notfound", data{"CalendarURL": siteURL})
		if !strings.HasPrefix(c.target, "/owner") || c.target == "/ownership" {
			f.want(f.do(c.method, c.target, "", guest), "notfound", data{"CalendarURL": siteURL})
		}
	}
}

// R-7RL6-OYN5
func TestPagesInTheOwnersYear(t *testing.T) {
	f := newFixture(t, noon)
	f.db.SetFailing(true)
	for _, c := range []struct {
		now  time.Time
		year int
	}{
		{time.Date(2027, time.January, 1, 3, 0, 0, 0, time.UTC), 2026},
		{time.Date(2027, time.January, 1, 7, 0, 0, 0, time.UTC), 2027},
	} {
		f.setClock(c.now)
		f.want(f.get("/nope"), "notfound", data{"CalendarURL": siteURL, "Year": c.year})
		f.want(f.get("/owner", another), "not-owner", data{"CalendarURL": siteURL, "Year": c.year})
		f.want(f.get("/owner", asOwner), "went-wrong", data{"Year": c.year})
	}
	// The owner's screen, the fourth page, is TestOwnerScreen's.
}

// R-VL3L-TUC5 R-4JYR-0Z0K R-84RV-X6RP
func TestForwards(t *testing.T) {
	f := newFixture(t, noon, func(s *settings.Settings) { s.RequestsPerHour = 1 })
	held := f.hold(at(2027, time.January, 5, 9), "Dana Green", ownerZ)
	scheduled := f.schedule(at(2027, time.January, 6, 9), "Sam Reed", ownerZ)
	open := at(2027, time.January, 4, 9)
	f.open(open)
	const hour, zone = "2027-01-04T15:00:00Z", "America/New_York"
	upper := strings.ToUpper(held.Link)
	// What the page an address leads to does not take.
	const more = "&name=Kim&email=kim%40example.com&other=x"
	form := url.Values{"zone": {"Asia/Tokyo"}, "time": {hour}, "k": {held.Link}, "fix": {held.Fix}, "name": {"Kim"}, "email": {"kim@example.com"}}.Encode()
	details := func(zone, fix string) string { return urls.SiteDetails(siteURL, hour, zone, fix) }
	nowhere := urls.SiteConfirm(siteURL, "")

	check := func() {
		t.Helper()
		for target, address := range map[string]string{
			"/":                               urls.SiteCalendar(siteURL, ""),
			"/?zone=" + zone + more:           urls.SiteCalendar(siteURL, zone),
			"/?zone=Nowhere/At_All":           urls.SiteCalendar(siteURL, ownerZ),
			"/?k=" + held.Link:                urls.SiteCalendar(siteURL, ""),
			"/details?time=" + hour + more:    details("", ""),
			"/details?time=" + hour + "&fix=": details("", ""),
			"/details?time=" + hour + "&zone=" + zone + "&fix=" + held.Fix + more: details(zone, held.Fix),
			"/details?time=" + hour + "&zone=Nowhere/At_All":                      details(ownerZ, ""),
			"/details": nowhere,
			"/details?time=tomorrow&zone=" + zone + "&fix=" + held.Fix:  nowhere,
			"/details?time=" + hour + "&zone=" + zone + "&fix=" + upper: nowhere,
			"/confirm":                                   nowhere,
			"/confirm?k=" + held.Link + more:             urls.SiteConfirm(siteURL, held.Link),
			"/confirm?k=" + upper:                        nowhere,
			"/cancel":                                    urls.SiteCancel(siteURL, ""),
			"/cancel?k=" + scheduled.Link + more:         urls.SiteCancel(siteURL, scheduled.Link),
			"/cancel?k=" + upper:                         urls.SiteCancel(siteURL, ""),
			"/video-call.ics":                            urls.SiteEntry(siteURL, ""),
			"/video-call.ics?k=" + scheduled.Link + more: urls.SiteEntry(siteURL, scheduled.Link),
			"/video-call.ics?k=" + upper:                 urls.SiteEntry(siteURL, ""),
		} {
			f.wantForward(f.get(target), http.StatusFound, address)
			switch path, _, _ := strings.Cut(target, "?"); path {
			case "/":
				address = urls.SiteCalendar(siteURL, "Asia/Tokyo") // the form's
				fallthrough
			case "/details", "/confirm", "/cancel":
				f.wantForward(f.do(http.MethodPost, target, form), http.StatusSeeOther, address)
			}
		}
		f.wantForward(f.do(http.MethodPost, "/?zone="+zone, "name=Kim"), http.StatusSeeOther, urls.SiteCalendar(siteURL, ""))
		f.wantForward(f.do(http.MethodPost, "/", "zone=Nowhere/At_All"), http.StatusSeeOther, urls.SiteCalendar(siteURL, ownerZ))
	}
	records := f.records()
	check()
	if after := f.records(); !reflect.DeepEqual(after, records) {
		t.Errorf("the records went from %+v to %+v", records, after)
	}
	f.db.SetFailing(true)
	check()
	f.db.SetFailing(false)

	// The one request the visitor's address may make in an hour is still left.
	if _, err := f.engine.Request(context.Background(), clientAddress, store.Request{Start: open, Name: "Kim", Email: "kim@example.com", Zone: ownerZ}); err != nil {
		t.Errorf("a request is refused: %v", err)
	}
}
