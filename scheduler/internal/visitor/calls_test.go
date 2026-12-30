package visitor_test

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const inDenver = calendarPath + "?zone=America%2FDenver"

// wantRedirect fails unless w sends the browser to a page of the site.
func (f *fixture) wantRedirect(w *httptest.ResponseRecorder, location string) {
	f.t.Helper()
	if got := w.Header().Values("Location"); w.Code != http.StatusFound || !slices.Equal(got, []string{location}) {
		f.t.Fatalf("answered %d to %q, want %q", w.Code, got, location)
	}
	f.wantPrivate(w)
}

// wantFile fails unless w is the booking as a calendar file.
func (f *fixture) wantFile(w *httptest.ResponseRecorder, b store.Booking) {
	f.t.Helper()
	if want := entry.File(mails.Entry(f.settings, b), f.now()); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), want) {
		f.t.Fatalf("answered %d %q, want %q", w.Code, w.Body, want)
	}
	if got := w.Header().Values("Content-Type"); !slices.Equal(got, []string{"text/calendar; charset=utf-8"}) {
		f.t.Errorf("Content-Type %q", got)
	}
	if got := w.Header().Values("Content-Disposition"); len(got) != 0 {
		f.t.Errorf("Content-Disposition %q", got)
	}
	f.wantPrivate(w)
}

func (f *fixture) wantPrivate(w *httptest.ResponseRecorder) {
	f.t.Helper()
	for key, value := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "same-origin"} {
		if got := w.Header().Values(key); !slices.Equal(got, []string{value}) {
			f.t.Errorf("%s %q, want %q", key, got, value)
		}
	}
}

// whole is an answer with everything in it, its Date aside.
func whole(w *httptest.ResponseRecorder) string {
	w.Header().Del("Date")
	return spelled([]any{w.Code, w.Header(), w.Body.String()})
}

// R-7MPL-5VOD
func TestNobodyIsKnown(t *testing.T) {
	// Each visit is the same, so its secrets are too.
	visit := func(edits func(b store.Booking) []edit) []string {
		f := newFixture(t).start()
		f.open(january(5), january(6))
		dana := f.hold(january(4), "Dana")
		who := edits(dana)
		var answers []string
		ask := func(w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
			t.Helper()
			if got := w.Header().Values("Set-Cookie"); len(got) != 0 {
				t.Errorf("Set-Cookie %q", got)
			}
			answers = append(answers, whole(w))
			return w
		}
		month := calendar(denver, workdays, firstWeek, slots{"January 5": {free(january(5), denver)}, "January 6": {free(january(6), denver)}})
		ask(f.get(inDenver, who...))
		f.want(ask(f.post(detailsPath, data{"time": when.ID(january(5)), "zone": denver}, who...)), visitor.StateDetails, form("", "", "", "", ""))
		f.want(ask(f.post(detailsPath, data{"time": when.ID(january(4)), "zone": denver}, who...)), visitor.StateCalendarTaken, month)
		ask(f.post(holdPath, person(january(5), "Sam"), who...))
		if got := f.booking(dana.ID); got != dana {
			t.Errorf("the hold went from %+v to %+v", dana, got)
		}
		sam := f.on(january(5))
		ask(f.post(holdPath, person(january(6), "Sam"), who...))
		ask(f.post(holdPath, person(january(6), ""), who...))
		ask(f.post(bookingPath, secret(sam.Link), who...))
		ask(f.post(confirmPath, secret(sam.Link), who...))
		ask(f.get(filePath+"?k="+sam.Link, who...))
		ask(f.post(cancelPath, secret(sam.Link), who...))
		ask(f.get(filePath+"?k="+sam.Link, who...))
		ask(f.get("/visitor/nothing", who...))
		return answers
	}
	guest := visit(func(store.Booking) []edit { return nil })
	owner := visit(func(b store.Booking) []edit {
		return []edit{
			header("X-User-Id", "owner id"), header("X-User-Email", "owen@example.com"), header("Authorization", "Bearer made-up"),
			header("Cookie", "hold="+b.Fix+"; typed=x"),
		}
	})
	if !slices.Equal(guest, owner) {
		t.Errorf("a guest is answered\n%s\nand the owner\n%s", strings.Join(guest, "\n"), strings.Join(owner, "\n"))
	}
}

// R-YA9I-4H9E
func TestAskingChangesNothing(t *testing.T) {
	f := newFixture(t, func(s *settings.Settings) { s.RequestsPerHour, s.EmailsPerDay = 1, 5 })
	f.setClock(noon.Add(-store.HoldFor))
	expired := f.hold(january(6), "Kim")
	f.setClock(noon)
	held, scheduled, gone := f.hold(january(4), "Dana"), f.schedule(january(5), "Sam"), f.schedule(january(7), "Lee")
	f.cancel(gone)
	f.open(january(8))
	f.start() // whose errands send every email there is

	// The records leave out the bookings that occupy no hour.
	bookings := func() []store.Booking {
		return []store.Booking{f.booking(expired.ID), f.booking(held.ID), f.booking(scheduled.ID), f.booking(gone.ID)}
	}
	contacts, records, before := f.google.count(), f.records(), bookings()
	for range 3 {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			f.do(method, calendarPath, "")
			f.do(method, inDenver, "")
			for _, link := range []string{held.Link, scheduled.Link, expired.Link, gone.Link, held.Fix, "none"} {
				f.do(method, filePath+"?k="+link, "")
			}
		}
		for _, b := range []store.Booking{held, scheduled, expired, gone} {
			for _, s := range []string{b.Link, b.Fix, b.ID} {
				f.post(bookingPath, secret(s))
				for _, start := range []time.Time{b.Start, january(8), january(11), noon} {
					f.post(detailsPath, data{"time": when.ID(start), "zone": tokyo, "fix": s})
				}
			}
		}
	}
	if got := f.google.count(); got != contacts {
		t.Errorf("%d contacts were made", got-contacts)
	}
	if _, queued, err := f.store.NextMail(context.Background()); err != nil || queued {
		t.Errorf("an email was queued: %v %v", queued, err)
	}
	if after := f.records(); !reflect.DeepEqual(records, after) {
		t.Errorf("the records changed from %v to %v", records, after)
	}
	if after := bookings(); !slices.Equal(before, after) {
		t.Errorf("the bookings changed from %+v to %+v", before, after)
	}
	f.want(f.post(bookingPath, secret(held.Link)), visitor.StateHeld, stands(held))
	// Nothing counted: the one request and the one email left are there.
	f.want(f.post(holdPath, person(january(8), "Pat")), visitor.StateCheckEmail, data{"email": "pat@example.com", "fix": f.on(january(8)).Fix})
}

// R-3R7M-43JN
func TestFailuresOnThisSide(t *testing.T) {
	f := newFixture(t).start()
	held, scheduled := f.hold(january(4), "Dana"), f.schedule(january(5), "Sam")
	f.open(january(6))
	stillThere := func() {
		t.Helper()
		f.want(f.post(bookingPath, secret(held.Link)), visitor.StateHeld, stands(held))
		f.want(f.post(bookingPath, secret(scheduled.Link)), visitor.StateScheduled, stands(scheduled))
	}

	f.db.SetFailing(true)
	f.want(f.get(calendarPath), visitor.StateWentWrong, nil)
	for _, fix := range []string{"", held.Fix} {
		f.want(f.post(detailsPath, data{"time": when.ID(january(6)), "fix": fix}), visitor.StateWentWrong, nil)
		f.want(f.post(detailsPath, data{"time": when.ID(noon), "fix": fix}), visitor.StateWentWrong, nil)
		f.want(f.post(holdPath, person(january(6), "Kim").with("fix", fix)), visitor.StateWentWrong, nil)
		f.want(f.post(holdPath, person(january(6), "").with("fix", fix)), visitor.StateWentWrong, nil)
	}
	for _, b := range []store.Booking{held, scheduled} {
		for _, path := range []string{bookingPath, confirmPath, cancelPath} {
			f.want(f.post(path, secret(b.Link)), visitor.StateWentWrong, nil)
		}
	}
	f.db.SetFailing(false)
	stillThere()

	f.google.fail(http.StatusInternalServerError)
	f.want(f.post(confirmPath, secret(held.Link)), visitor.StateWentWrong, nil)
	f.want(f.post(holdPath, person(january(6), "Kim")), visitor.StateWentWrong, nil)
	f.google.fail(0)
	stillThere()
	f.pass()

	f.engine.Stop(context.Background()) // it refuses new work, its last pass still fresh
	if !f.engine.Ready() {
		t.Fatal("the engine is not ready")
	}
	f.want(f.post(holdPath, person(january(6), "Kim")), visitor.StateWentWrong, nil)
	for _, b := range []store.Booking{held, scheduled} {
		f.want(f.post(cancelPath, secret(b.Link)), visitor.StateWentWrong, nil)
	}
	f.want(f.post(confirmPath, secret(held.Link)), visitor.StateWentWrong, nil)
	stillThere()
}

// R-I112-PS4G
func TestCalendar(t *testing.T) {
	f := newFixture(t)
	f.open(noon.Add(-time.Hour), january(4))
	shown := func(zone string, s data) data {
		return calendar(zone, workdays, firstWeek, slots{january(4).In(zoneOf(zone)).Format("January 2"): {s}})
	}
	f.want(f.get(calendarPath), visitor.StateWentWrong, nil) // no pass has ended
	f.want(f.get(inDenver), visitor.StateWentWrong, nil)
	f.start()
	for _, zone := range []string{denver, chicago, tokyo, "America/Argentina/Buenos_Aires", "UTC"} {
		f.want(f.get(calendarPath+"?zone="+url.QueryEscape(zone)), visitor.StateCalendar, shown(zone, free(january(4), zone)))
	}
	for _, query := range []string{"", "?zone=", "?zone=Nowhere%2FAt_All", "?zone=Local", "?zone=..%2Fetc", "?other=America%2FDenver"} {
		f.want(f.get(calendarPath+query), visitor.StateCalendar, shown(chicago, free(january(4), chicago)))
	}

	f.google.fail(http.StatusInternalServerError)
	f.pass()
	f.want(f.get(inDenver), visitor.StateWentWrong, nil)
	f.google.fail(0)
	f.pass()
	f.hold(january(4), "Dana")
	f.want(f.get(inDenver), visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
	f.setClock(january(4))
	f.pass()
	f.want(f.get(inDenver), visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
}

// R-AD7S-10LB
func TestTakenHour(t *testing.T) {
	f := newFixture(t)
	first, second := january(4), january(5)
	f.open(first, second)
	both := func(zone string) data {
		return calendar(zone, workdays, firstWeek, slots{"January 4": {free(first, zone)}, "January 5": {free(second, zone)}})
	}
	// An hour that is not open leaves the calendar as it is.
	other := data{"time": when.ID(january(6)), "zone": denver}
	f.want(f.post(detailsPath, other), visitor.StateWentWrong, nil)
	f.start()
	f.want(f.post(detailsPath, other), visitor.StateCalendarTaken, both(denver))
	f.want(f.post(detailsPath, other.with("zone", "Nowhere")), visitor.StateCalendarTaken, both(chicago))

	// The last pass saw neither conflict, so the calendar offers both hours.
	f.google.add("dentist", first, first.Add(time.Hour))
	f.want(f.post(holdPath, person(first, "Dana")), visitor.StateCalendarTaken, calendar(denver, workdays, firstWeek, slots{"January 5": {free(second, denver)}}))
	f.want(f.get(inDenver), visitor.StateCalendar, both(denver))
	f.hold(second, "Sam")
	f.want(f.post(holdPath, person(first, "Dana")), visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
}

// unfixed makes a hold one that a release which knew no fix stored.
func (f *fixture) unfixed(b store.Booking) store.Booking {
	f.t.Helper()
	if err := f.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), "UPDATE bookings SET fix = NULL WHERE id = ?", b.ID)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return f.booking(b.ID)
}

// R-YF53-NK86
func TestDetails(t *testing.T) {
	f := newFixture(t)
	open := january(4)
	f.open(open)
	b := f.hold(january(5), "Dana")
	details := func(start time.Time, fix string) *httptest.ResponseRecorder {
		return f.post(detailsPath, data{"time": when.ID(start), "zone": denver, "fix": fix})
	}
	empty := form("", "", "", "", "")
	month := calendar(denver, workdays, firstWeek, slots{"January 4": {free(open, denver)}})

	// Before the first pass has ended there is no form, not even the hold's own.
	f.want(details(open, ""), visitor.StateWentWrong, nil)
	f.want(details(b.Start, b.Fix), visitor.StateWentWrong, nil)
	noTime := []string{"", "tomorrow", "2027-01-04T15:00:00", "2027-01-04T09:00:00-06:00", "2027-01-04T15:00:00.5Z", " 2027-01-04T15:00:00Z"}
	for _, id := range noTime {
		f.want(f.post(detailsPath, data{"time": id, "fix": b.Fix}), visitor.StateNotFound, nil)
	}
	f.start()
	for _, id := range noTime {
		f.want(f.post(detailsPath, data{"time": id, "fix": b.Fix}), visitor.StateNotFound, nil)
	}

	f.want(details(open, ""), visitor.StateDetails, empty)
	f.want(details(b.Start, b.Fix), visitor.StateDetails, formOf(b))
	f.want(details(open, b.Fix), visitor.StateDetails, formOf(b))
	f.want(details(january(6), b.Fix), visitor.StateCalendarTaken, month)
	for _, fix := range []string{"unknown", b.ID} {
		f.want(details(open, fix), visitor.StateDetails, empty)
		f.want(details(b.Start, fix), visitor.StateCalendarTaken, month)
	}
	for _, start := range []time.Time{b.Start, january(6), noon.Add(-time.Hour), noon} {
		f.want(details(start, ""), visitor.StateCalendarTaken, month)
	}
	called, cancelled := f.schedule(january(6), "Sam"), f.hold(january(7), "Kim")
	f.cancel(cancelled)
	for _, ended := range []store.Booking{called, cancelled} {
		f.want(details(open, ended.Fix), visitor.StateDetails, empty)
	}
	f.want(details(cancelled.Start, cancelled.Fix), visitor.StateDetails, empty)
	if got := f.booking(b.ID); got != b {
		t.Errorf("the hold went from %+v to %+v", b, got)
	}

	f.setClock(noon.Add(2*time.Hour - time.Second))
	f.pass()
	f.want(details(b.Start, b.Fix), visitor.StateDetails, formOf(b))
	f.setClock(noon.Add(2 * time.Hour))
	f.pass()
	f.want(details(b.Start, b.Fix), visitor.StateDetails, empty)
}

// R-7P5D-XF5R
func TestALinkCorrectsNothing(t *testing.T) {
	f := newFixture(t).start()
	expired := f.hold(january(4), "Eve")
	f.setClock(noon.Add(store.HoldFor))
	f.pass()
	held, old, called, cancelled, gone := f.hold(january(5), "Dana"), f.unfixed(f.hold(january(6), "Ada")), f.schedule(january(7), "Sam"), f.hold(january(8), "Kim"), f.hold(january(8).Add(time.Hour), "Lee")
	f.cancel(cancelled)
	if _, err := f.store.MarkTaken(context.Background(), gone.ID); err != nil {
		t.Fatal(err)
	}
	expired, cancelled, gone = f.booking(expired.ID), f.booking(cancelled.ID), f.booking(gone.ID)
	empty := form("", "", "", "", "")
	for i, b := range []store.Booking{held, old, called, expired, cancelled, gone} {
		open := january(11).Add(time.Duration(i) * time.Hour)
		f.open(open)
		details := func(start time.Time, fix string) *httptest.ResponseRecorder {
			return f.post(detailsPath, data{"time": when.ID(start), "zone": denver, "fix": fix})
		}
		f.want(details(open, b.Link), visitor.StateDetails, empty)
		if got, want := whole(details(b.Start, b.Link)), whole(details(b.Start, "unknown")); got != want {
			t.Errorf("at its own hour the link of %s is answered %s, want %s", b.Name, got, want)
		}
		name := "Pat" + string(rune('a'+i))
		body := person(open, name).with("fix", b.Link)
		f.want(f.post(holdPath, body.with("name", "")), visitor.StateDetails,
			form("", "", strings.ToLower(name)+"@example.com", "555", "hello").with("name_missing", true))
		w := f.post(holdPath, body)
		f.want(w, visitor.StateCheckEmail, data{"email": strings.ToLower(name) + "@example.com", "fix": f.on(open).Fix})
		// An address that has a hold is not told more by it.
		f.want(f.post(holdPath, body.with("time", when.ID(january(4)))), visitor.StateCheckEmail, data{"email": strings.ToLower(name) + "@example.com", "fix": ""})
		if got := f.booking(b.ID); got != b {
			t.Errorf("the booking of %s went from %+v to %+v", b.Name, b, got)
		}
	}
}

// R-7P5D-XF5R
func TestALinkAtItsOwnHour(t *testing.T) {
	f := newFixture(t).start()
	b := f.hold(january(4), "Dana")
	details := data{"time": when.ID(b.Start), "zone": denver, "fix": b.Link}
	f.want(f.post(detailsPath, details), visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
	f.open(january(5))
	month := calendar(denver, workdays, firstWeek, slots{"January 5": {free(january(5), denver)}})
	f.want(f.post(detailsPath, details), visitor.StateCalendarTaken, month)
	f.want(f.post(holdPath, person(b.Start, "Sam").with("fix", b.Link)), visitor.StateCalendarTaken, month)
	if got := f.booking(b.ID); got != b {
		t.Errorf("the hold went from %+v to %+v", b, got)
	}
}

// R-I2ZW-51KL
func TestHoldWithProblems(t *testing.T) {
	f := newFixture(t, func(s *settings.Settings) { s.RequestsPerHour = 1 }).start()
	start, other := january(4), january(5)
	f.open(start, other)
	b := f.hold(january(6), "Dana")
	contacts := f.google.count()
	for _, c := range []struct {
		name, email             string
		nameMissing, emailWrong bool
	}{
		{"", "sam@example.com", true, false}, {" \t\x00", "sam@example.com", true, false},
		{"Sam", "", false, true}, {"Sam", "sam@example", false, true}, {"Sam", "sam reed@example.com", false, true},
		{"", "sam", true, true},
	} {
		body := person(start, "Sam").with("name", c.name).with("email", c.email).with("phone", " 5\t5 ").with("note", "one\r\n  two ")
		f.want(f.post(holdPath, body), visitor.StateDetails,
			form("", strings.Trim(c.name, " \t\x00"), c.email, "5 5", "one\n  two").with("name_missing", c.nameMissing).with("email_invalid", c.emailWrong))
	}
	// A correction keeps its secret, and what was typed replaces what was held.
	wrong := data{"time": when.ID(start), "email": "new", "fix": b.Fix}
	filled := form(b.Fix, "", "new", "", "").with("name_missing", true).with("email_invalid", true)
	f.want(f.post(holdPath, wrong), visitor.StateDetails, filled)
	f.want(f.post(holdPath, wrong.with("time", when.ID(b.Start))), visitor.StateDetails, filled)
	// A time that is gone comes before a problem with a field.
	month := calendar(chicago, workdays, firstWeek, slots{"January 4": {free(start, chicago)}, "January 5": {free(other, chicago)}})
	f.want(f.post(holdPath, wrong.with("time", when.ID(january(7)))), visitor.StateCalendarTaken, month)
	f.want(f.post(holdPath, data{"time": when.ID(b.Start)}), visitor.StateCalendarTaken, month)
	for _, id := range []string{"", "soon", "2027-01-04T09:00:00-06:00"} {
		f.want(f.post(holdPath, person(start, "Sam").with("time", id)), visitor.StateNotFound, nil)
		f.want(f.post(holdPath, wrong.with("time", id)), visitor.StateNotFound, nil)
	}
	if got := f.google.count(); got != contacts {
		t.Errorf("%d contacts were made", got-contacts)
	}

	// None of those counted against the one request an address has.
	f.post(holdPath, data{"time": when.ID(start), "zone": denver, "name": " Sam\nReed ", "email": " sam@example.com", "phone": "1\t2", "note": "one\r\n\ttwo"}, header("X-Real-Ip", "192.0.2.1", "192.0.2.2"))
	if got := f.on(start); got.Name != "Sam Reed" || got.Email != "sam@example.com" || got.Phone != "1 2" || got.Note != "one\n\ttwo" || got.Zone != denver {
		t.Fatalf("recorded %+v", got)
	}
	// Only the first address of the header counts, and none is one of its own.
	kim := person(other, "Kim").with("zone", "Nowhere")
	none := func(r *http.Request) { r.Header.Del("X-Real-Ip") }
	f.want(f.post(holdPath, kim, header("X-Real-Ip", "192.0.2.1", "192.0.2.3")), visitor.StateTooMany, nil)
	f.post(holdPath, kim, none)
	first := f.on(other)
	if first.Name != "Kim" || first.Zone != chicago {
		t.Fatalf("recorded %+v", first)
	}
	f.want(f.post(holdPath, kim, none), visitor.StateTooMany, nil)
	f.post(holdPath, kim.with("fix", first.Fix), header("X-Real-Ip", "192.0.2.2"))
	if again := f.on(other); again.ID == first.ID || again.State != store.Held || f.booking(first.ID).State != store.Cancelled {
		t.Fatalf("the fix was not handed on: %+v", again)
	}

	f.google.fail(http.StatusInternalServerError)
	f.pass()
	f.want(f.post(holdPath, wrong), visitor.StateWentWrong, nil)
}

// trackings is what a page may send as its tracking code, as it is sent, and
// what a booking then keeps.
var trackings = map[string]string{
	"": "", "null": "", "5": "", strings.Repeat("2", 26): "", "-1.5e3": "", "true": "", "false": "", `[]`: "", `["a"]`: "", `["` + madeUpCode + `"]`: "", `{}`: "", `{"a": 1}`: "", `{"tracking":"` + madeUpCode + `"}`: "",
	`""`: "", `"` + strings.Repeat("a", 1000) + `"`: "", `"` + madeUpCode[1:] + `"`: "", `" ` + madeUpCode + `"`: "",
	`"` + madeUpCode + `"`: madeUpCode, `"` + strings.ToUpper(madeUpCode) + `"`: madeUpCode,
}

const madeUpCode = "madeupcodemadeupcodemade22"

// tracked is a body with a tracking code as it is sent, or with none.
func tracked(body data, value string) string {
	text := spelled(body)
	if value == "" {
		return text
	}
	return strings.TrimSuffix(text, "}") + `,"tracking":` + value + "}"
}

// R-I47S-ITBA R-I2ZW-51KL
func TestNoAnswerDependsOnATrackingCode(t *testing.T) {
	// Each visit is over a store of its own whose secrets are the same, so the
	// answers are the same whole.
	visit := func(value, kept string) []string {
		f := newFixture(t).start()
		f.open(january(4), january(5))
		var answers []string
		ask := func(w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
			t.Helper()
			if strings.Contains(strings.ToLower(w.Body.String()), madeUpCode) {
				t.Errorf("a code is answered: %s", w.Body)
			}
			answers = append(answers, whole(w))
			return w
		}
		send := func(path string, body data) *httptest.ResponseRecorder {
			t.Helper()
			return ask(f.do(http.MethodPost, path, tracked(body, value)))
		}
		f.want(send(detailsPath, data{"time": when.ID(january(4)), "zone": denver}), visitor.StateDetails, form("", "", "", "", ""))
		send(holdPath, person(january(4), ""))
		w := send(holdPath, person(january(4), "Dana"))
		b := f.on(january(4))
		f.want(w, visitor.StateCheckEmail, data{"email": "dana@example.com", "fix": b.Fix})
		if b.State != store.Held || b.Tracking != kept {
			t.Fatalf("%.60q: %s with the code %q, want %q", value, b.State, b.Tracking, kept)
		}
		f.want(send(detailsPath, data{"time": when.ID(b.Start), "fix": b.Fix}), visitor.StateDetails, formOf(b))
		send(holdPath, person(january(5), "Dana")) // who has a hold
		send(holdPath, person(january(4), "Sam"))  // which is taken
		send(holdPath, person(january(5), "Dora").with("fix", b.Fix))
		b = f.on(january(5))
		if b.Name != "Dora" || b.Tracking != kept {
			t.Fatalf("%.60q: corrected to %+v", value, b)
		}
		for _, path := range []string{bookingPath, confirmPath, bookingPath} {
			send(path, secret(b.Link))
		}
		ask(f.get(filePath + "?k=" + b.Link))
		send(holdPath, person(january(4), "Dora")) // who has a call
		ask(f.get(inDenver))
		send(cancelPath, secret(b.Link))
		return answers
	}
	want := visit("", "")
	for value, kept := range trackings {
		if got := visit(value, kept); !slices.Equal(got, want) {
			t.Errorf("with %.60q the answers are\n%s\nwant\n%s", value, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// R-I2ZW-51KL R-I1RZ-R9TW: the member is read as any other is.
func TestTrackingIsHandedOn(t *testing.T) {
	f := newFixture(t).start()
	for i, more := range []string{`"TRACKING":"` + madeUpCode + `"`, `"tracking":5,"tracking":"` + madeUpCode + `"`, `"trackings":"` + madeUpCode + `"`} {
		start := january(4 + i)
		f.open(start)
		body := strings.TrimSuffix(spelled(person(start, []string{"Ann", "Bob", "Cy"}[i])), "}") + "," + more + "}"
		if w := f.do(http.MethodPost, holdPath, body); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", more, w.Code, w.Body)
		}
		if got, want := f.on(start).Tracking, []string{madeUpCode, madeUpCode, ""}[i]; got != want {
			t.Errorf("%s: kept %q, want %q", more, got, want)
		}
	}
}

// R-YHKW-F3PK
func TestHoldAnswers(t *testing.T) {
	f := newFixture(t, func(s *settings.Settings) { s.MaxHolds = 3 }).start()
	first, second, third := january(4), january(5), january(6)
	f.open(first, second, third)
	full := calendar(denver, workdays, nil, nil)
	checkEmail := func(email, fix string) data { return data{"email": email, "fix": fix} }

	// Each is sent with the fix of the answer before and another address.
	w := f.post(holdPath, person(first, "Dana"))
	dana := f.on(first)
	f.want(w, visitor.StateCheckEmail, checkEmail("dana@example.com", dana.Fix))
	w = f.post(holdPath, person(first, "Dora").with("fix", dana.Fix))
	dora := f.on(first)
	f.want(w, visitor.StateCheckEmail, checkEmail("dora@example.com", dora.Fix))
	w = f.post(holdPath, person(second, "Dora").with("fix", dora.Fix))
	moved := f.on(second)
	f.want(w, visitor.StateCheckEmail, checkEmail("dora@example.com", moved.Fix))
	for _, b := range []store.Booking{dana, dora} {
		if got := f.booking(b.ID).State; got != store.Cancelled {
			t.Errorf("the corrected hold of %s is %s", b.Name, got)
		}
	}
	if fixes := slices.Compact(slices.Sorted(slices.Values([]string{dana.Fix, dora.Fix, moved.Fix}))); len(fixes) != 3 {
		t.Errorf("the secrets are %q", fixes)
	}

	// An address with a hold, spelled otherwise: without a fix, with one that
	// stands and with one that has ended.
	again := person(first, "Dora").with("email", " DORA@example.com ")
	f.want(f.post(holdPath, again), visitor.StateCheckEmail, checkEmail("DORA@example.com", ""))
	f.post(holdPath, person(first, "Kim"))
	kim := f.on(first)
	f.want(f.post(holdPath, again.with("time", when.ID(third)).with("fix", kim.Fix)), visitor.StateCheckEmail, checkEmail("DORA@example.com", kim.Fix))
	f.want(f.post(holdPath, again.with("fix", dana.Fix)), visitor.StateCheckEmail, checkEmail("DORA@example.com", ""))

	// Taken, by a hold and by an event the last pass did not see.
	f.want(f.post(holdPath, person(first, "Sam")), visitor.StateCalendarTaken, calendar(denver, workdays, firstWeek, slots{"January 6": {free(third, denver)}}))
	f.google.add("dentist", third, third.Add(time.Hour))
	f.want(f.post(holdPath, person(third, "Sam")), visitor.StateCalendarFull, full)

	f.schedule(january(7), "Sam")
	f.want(f.post(holdPath, person(first, "Sam")), visitor.StateAlreadyBooked, nil)
	f.hold(january(8), "Ada") // the third hold there may be
	f.want(f.post(holdPath, person(third, "Pat")), visitor.StateCalendarFull, full)
	f.want(f.post(holdPath, person(second, "Pat")), visitor.StateTooMany, nil)

	f.google.fail(http.StatusInternalServerError)
	f.want(f.post(holdPath, person(second, "Pat")), visitor.StateWentWrong, nil)
	if got := f.on(second); got != moved {
		t.Errorf("the hold went from %+v to %+v", moved, got)
	}
}

// R-YISS-SVG9
func TestNothingOfAnothersBooking(t *testing.T) {
	for _, state := range []string{store.Held, store.Scheduled} {
		var answers []string
		for _, theirs := range []store.Request{
			{Start: january(5), Name: "Dana", Email: "dana@example.com", Phone: "1", Note: "one", Zone: denver},
			{Start: january(4), Name: "Someone Else", Email: "DANA@Example.com", Phone: "2", Note: "another", Zone: tokyo},
		} {
			f := newFixture(t).start()
			f.open(january(4), theirs.Start)
			if len(answers) > 0 { // so that the other booking has other secrets and another end
				f.hold(january(8), "Pat")
				f.setClock(noon.Add(-time.Minute))
			}
			b, err := f.store.Hold(context.Background(), theirs)
			if err != nil {
				t.Fatal(err)
			}
			if state == store.Scheduled {
				if b, err = f.store.Schedule(context.Background(), b.ID, ""); err != nil {
					t.Fatal(err)
				}
			}
			f.setClock(noon)
			w := f.post(holdPath, person(january(4), "Dana"))
			if state == store.Scheduled {
				f.want(w, visitor.StateAlreadyBooked, nil)
			} else {
				f.want(w, visitor.StateCheckEmail, data{"email": "dana@example.com", "fix": ""})
			}
			answers = append(answers, whole(w))
			if got := f.booking(b.ID); got != b {
				t.Errorf("the other booking went from %+v to %+v", b, got)
			}
		}
		if answers[0] != answers[1] {
			t.Errorf("%s: the answers differ: %s and %s", state, answers[0], answers[1])
		}
	}
}

// R-YISS-SVG9
func TestALinkComesByItsEmailAlone(t *testing.T) {
	f := newFixture(t).start()
	f.open(january(4), january(5))
	var bookings []store.Booking
	post := func(what, path string, body data) {
		t.Helper()
		w := f.post(path, body)
		for _, hour := range f.records() {
			if hour.Booking != nil && !slices.Contains(bookings, *hour.Booking) {
				bookings = append(bookings, *hour.Booking)
			}
		}
		for _, b := range bookings {
			if strings.Contains(whole(w), b.Link) {
				t.Errorf("%s tells the link of the hold of %s", what, b.Name)
			}
		}
	}
	post("a hold", holdPath, person(january(4), "Dana"))
	dana := f.on(january(4))
	post("a hold met", holdPath, person(january(5), "Dana"))
	post("a hold met by its own page", holdPath, person(january(5), "Dana").with("fix", dana.Fix).with("name", ""))
	post("the hold's form", detailsPath, data{"time": when.ID(january(4)), "fix": dana.Fix})
	post("an hour taken by it", detailsPath, data{"time": when.ID(january(4))})
	post("a correction", holdPath, person(january(4), "Dora").with("fix", dana.Fix))
	f.hold(january(6), "Kim")
	post("a correction that meets a hold", holdPath, person(january(5), "Kim").with("fix", f.on(january(4)).Fix))
	if len(bookings) != 3 {
		t.Errorf("%d bookings were made or met", len(bookings))
	}
	// One stored without another secret is told no more of.
	f.unfixed(f.on(january(6)))
	post("an hour taken by an old hold", detailsPath, data{"time": when.ID(january(6))})
	post("an old hold met", holdPath, person(january(5), "Kim"))
}

// R-YK0P-6N6Y
func TestBooking(t *testing.T) {
	f := newFixture(t).start()
	b := f.hold(january(4), "Dana")
	called := f.schedule(january(5), "Sam")
	cancelled, gone := f.hold(january(6), "Kim"), f.hold(january(7), "Lee")
	f.cancel(cancelled)
	if _, err := f.store.MarkTaken(context.Background(), gone.ID); err != nil {
		t.Fatal(err)
	}
	ask := func(b store.Booking, state string, members data) {
		t.Helper()
		f.want(f.post(bookingPath, secret(b.Link)), state, members)
	}
	all := func(first, second string, one, two data) {
		t.Helper()
		ask(b, first, one)
		ask(called, second, two)
		ask(cancelled, visitor.StateCancelled, ended(cancelled))
		ask(gone, visitor.StateTimeTaken, ended(gone))
		for _, link := range []string{"", "none", b.ID, strings.Repeat("a", 26), strings.ToUpper(b.Link)} {
			f.want(f.post(bookingPath, secret(link)), visitor.StateNotFound, nil)
		}
	}
	// The hour in the zone it was booked in: 9 AM in Chicago is 8 in Denver.
	eight := func(date string) data {
		return data{"zone": denver, "when": data{"date": date, "time": "8:00–9:00 AM", "start": "8:00 AM", "zone": when.MountainTime}}
	}
	all(visitor.StateHeld, visitor.StateScheduled, eight("Monday, January 4"), eight("Tuesday, January 5"))
	f.google.fail(http.StatusInternalServerError)
	f.pass()
	all(visitor.StateHeld, visitor.StateScheduled, stands(b), stands(called))
	f.setClock(noon.Add(2 * time.Hour))
	all(visitor.StateExpired, visitor.StateScheduled, ended(b), stands(called))
	f.setClock(called.Start)
	all(visitor.StateExpired, visitor.StateUnderWay, ended(b), stands(called))
	f.setClock(called.Start.Add(time.Hour))
	all(visitor.StateExpired, visitor.StateCallOver, ended(b), ended(called))
	f.setClock(called.Start.AddDate(3, 0, 0))
	all(visitor.StateExpired, visitor.StateCallOver, ended(b), ended(called))
}

// R-FZV3-RJMS
func TestConfirm(t *testing.T) {
	f := newFixture(t).start()
	b := f.hold(january(4), "Dana")
	confirm := func(b store.Booking) *httptest.ResponseRecorder { return f.post(confirmPath, secret(b.Link)) }

	f.google.fail(http.StatusInternalServerError)
	f.want(confirm(b), visitor.StateWentWrong, nil)
	if got := f.booking(b.ID); got.State != store.Held || !got.HoldEnds.Equal(b.HoldEnds) || got.Link != b.Link {
		t.Errorf("the hold went from %+v to %+v", b, got)
	}
	f.google.fail(0)
	for range 2 {
		f.want(confirm(b), visitor.StateScheduled, stands(b))
	}
	if !f.google.has(b.ID) || f.booking(b.ID).State != store.Scheduled {
		t.Error("the call is not on the calendar")
	}

	blocked := f.hold(january(5), "Sam")
	f.google.add("dentist", blocked.Start, blocked.Start.Add(time.Hour))
	for range 2 {
		f.want(confirm(blocked), visitor.StateTimeTaken, ended(blocked))
		f.want(f.post(bookingPath, secret(blocked.Link)), visitor.StateTimeTaken, ended(blocked))
	}
	cancelled, expired := f.hold(january(6), "Kim"), f.hold(january(7), "Lee")
	f.cancel(cancelled)
	f.want(confirm(cancelled), visitor.StateCancelled, ended(cancelled))
	f.setClock(noon.Add(2 * time.Hour))
	f.want(confirm(expired), visitor.StateExpired, ended(expired))
	for _, link := range []string{"", "none", b.ID} {
		f.want(f.post(confirmPath, secret(link)), visitor.StateNotFound, nil)
	}
	f.setClock(b.Start)
	f.want(confirm(b), visitor.StateUnderWay, stands(b))
	f.setClock(b.Start.Add(time.Hour))
	f.want(confirm(b), visitor.StateCallOver, ended(b))
}

// R-FZV3-RJMS
func TestCancel(t *testing.T) {
	cancel := func(f *fixture, b store.Booking) *httptest.ResponseRecorder {
		return f.post(cancelPath, secret(b.Link))
	}
	for _, answering := range []bool{true, false} {
		f := newFixture(t).start()
		b, called := f.hold(january(4), "Dana"), f.schedule(january(5), "Sam")
		if !answering {
			f.google.fail(http.StatusInternalServerError)
		}
		for range 2 {
			f.want(cancel(f, b), visitor.StateCancelled, ended(b))
		}
		// No pass has run since, and another has the hour at once.
		f.want(f.get(inDenver), visitor.StateCalendar, calendar(denver, workdays, firstWeek, slots{"January 4": {free(b.Start, denver)}}))
		if again, err := f.store.Hold(context.Background(), store.Request{Start: b.Start, Name: "Kim", Email: "kim@example.com", Zone: denver}); err != nil || again.State != store.Held {
			t.Errorf("the hour was not free: %+v, %v", again, err)
		}
		if !answering {
			f.pass()
		}
		for range 2 {
			f.want(cancel(f, called), visitor.StateCancelled, ended(called))
		}
		for _, x := range []store.Booking{b, called} {
			if got := f.booking(x.ID).State; got != store.Cancelled {
				t.Errorf("the booking of %s is %s", x.Name, got)
			}
		}
		for _, link := range []string{"", "none", b.ID} {
			f.want(f.post(cancelPath, secret(link)), visitor.StateNotFound, nil)
		}
	}

	f := newFixture(t).start()
	b, late := f.schedule(january(4), "Dana"), f.hold(january(5), "Sam")
	f.setClock(b.Start)
	f.want(cancel(f, late), visitor.StateExpired, ended(late))
	f.want(cancel(f, b), visitor.StateUnderWay, stands(b))
	f.setClock(b.Start.Add(time.Hour))
	f.want(cancel(f, b), visitor.StateCallOver, ended(b))
	if got := f.booking(b.ID); got != b {
		t.Errorf("the call went from %+v to %+v", b, got)
	}
}

// R-7NXH-JNF2
func TestCalendarFile(t *testing.T) {
	f := newFixture(t).start()
	called, b, cancelled, gone := f.schedule(january(4), "Dana"), f.hold(january(5), "Sam"), f.schedule(january(6), "Kim"), f.hold(january(7), "Lee")
	f.cancel(cancelled)
	if _, err := f.store.MarkTaken(context.Background(), gone.ID); err != nil {
		t.Fatal(err)
	}
	file := func(link string) *httptest.ResponseRecorder { return f.get(filePath + "?k=" + url.QueryEscape(link)) }
	page := func(link string) {
		t.Helper()
		f.wantRedirect(file(link), urls.SiteEntry(siteURL, link))
	}
	page(b.Link)
	for _, now := range []time.Time{noon, called.Start.Add(-time.Second), called.Start, called.Start.Add(time.Hour - time.Second)} {
		f.setClock(now)
		f.wantFile(file(called.Link), called)
	}
	unknown := strings.Repeat("a", 26)
	none := func() {
		t.Helper()
		for _, link := range []string{"none", "a b&c=d#e\r\nX: y", called.Link + "a", called.Link[1:], strings.ToUpper(called.Link), strings.Repeat("a", 4000)} {
			w := file(link)
			f.wantRedirect(w, urls.SiteEntry(siteURL, ""))
			if strings.Contains(whole(w), url.QueryEscape(link)) {
				t.Errorf("the answer holds what was asked for: %s", whole(w))
			}
		}
		f.wantRedirect(file(""), urls.SiteEntry(siteURL, ""))
		f.wantRedirect(f.get(filePath), urls.SiteEntry(siteURL, ""))
	}
	none()
	f.db.SetFailing(true)
	for _, link := range []string{called.Link, b.Link, unknown} {
		w := file(link)
		f.wantRedirect(w, urls.SiteFailed(siteURL))
		if strings.Contains(whole(w), link) {
			t.Errorf("the answer holds the link: %s", whole(w))
		}
	}
	none()
	f.db.SetFailing(false)
	f.wantFile(file(called.Link), called)
	f.setClock(called.Start.Add(time.Hour))
	for _, link := range []string{called.Link, b.Link, cancelled.Link, gone.Link, unknown} {
		page(link)
	}
}

// R-YOWA-PQ5Q
func TestAFixOnlyCorrects(t *testing.T) {
	f := newFixture(t).start()
	b, called, cancelled, gone := f.hold(january(4), "Dana"), f.schedule(january(5), "Sam"), f.hold(january(6), "Kim"), f.hold(january(7), "Lee")
	f.cancel(cancelled)
	if _, err := f.store.MarkTaken(context.Background(), gone.ID); err != nil {
		t.Fatal(err)
	}
	f.pass() // which sends what is queued
	contacts := f.google.count()
	all := []store.Booking{b, called, cancelled, gone}
	for _, now := range []time.Time{noon, noon.Add(2 * time.Hour), called.Start, called.Start.Add(time.Hour)} {
		f.setClock(now)
		var before []store.Booking
		for _, x := range all {
			before = append(before, f.booking(x.ID))
		}
		for i, x := range all {
			for _, path := range []string{bookingPath, confirmPath, cancelPath} {
				f.want(f.post(path, secret(x.Fix)), visitor.StateNotFound, nil)
			}
			f.wantRedirect(f.get(filePath+"?k="+x.Fix), urls.SiteEntry(siteURL, x.Fix))
			if got := f.booking(x.ID); got != before[i] {
				t.Errorf("the booking went from %+v to %+v", before[i], got)
			}
		}
	}
	if got := f.google.count(); got != contacts {
		t.Errorf("%d contacts were made", got-contacts)
	}
}
