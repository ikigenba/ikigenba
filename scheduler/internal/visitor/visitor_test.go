package visitor_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const (
	calendarPath = "/visitor/calendar"
	detailsPath  = "/visitor/details"
	holdPath     = "/visitor/hold"
	bookingPath  = "/visitor/booking"
	confirmPath  = "/visitor/confirm"
	cancelPath   = "/visitor/cancel"
	filePath     = "/visitor/video-call.ics"
)

// R-XY2I-ARUG
func TestExports(t *testing.T) {
	// The unkeyed literal compiles for these fields in this order only.
	_ = visitor.Config{(*calls.Engine)(nil), settings.Settings{}, func() time.Time { return noon }}
	func(func(visitor.Config) http.Handler) {}(visitor.New)
	const size = visitor.MaxBody
	if size != 65536 {
		t.Errorf("MaxBody is %d", size)
	}
	const (
		calendar, calendarTaken, calendarFull string = visitor.StateCalendar, visitor.StateCalendarTaken, visitor.StateCalendarFull
		details, checkEmail, already, tooMany string = visitor.StateDetails, visitor.StateCheckEmail, visitor.StateAlreadyBooked, visitor.StateTooMany
		held, scheduled, underWay, over       string = visitor.StateHeld, visitor.StateScheduled, visitor.StateUnderWay, visitor.StateCallOver
		cancelled, expired, timeTaken         string = visitor.StateCancelled, visitor.StateExpired, visitor.StateTimeTaken
		notFound, wrong, bad, refused         string = visitor.StateNotFound, visitor.StateWentWrong, visitor.StateBadRequest, visitor.StateRefused
	)
	got := []string{calendar, calendarTaken, calendarFull, details, checkEmail, already, tooMany, held, scheduled, underWay, over, cancelled, expired, timeTaken, notFound, wrong, bad, refused}
	want := []string{
		"calendar", "calendar-taken", "calendar-full", "details", "check-email", "already-booked", "too-many", "held", "scheduled", "under-way", "call-over",
		"cancelled", "expired", "time-taken", "not-found", "went-wrong", "bad-request", "refused",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the states are %q, want %q", got, want)
	}
}

// R-XZAE-OJL5
func TestShownTypes(t *testing.T) {
	week := visitor.Week{[]visitor.Day{{"Monday", "January 4", []visitor.Slot{{"the time", "the id"}}}}}
	fields := visitor.Fields{"Dana", "dana@example.com", "555", "hello"}
	for _, c := range []struct {
		value any
		want  string
	}{
		{week, `{"days":[{"weekday":"Monday","date":"January 4","slots":[{"time":"the time","id":"the id"}]}]}`},
		{fields, `{"name":"Dana","email":"dana@example.com","phone":"555","note":"hello"}`},
	} {
		var got, want any
		if err := json.Unmarshal([]byte(spelled(c.value)), &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(c.want), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s, want %s", spelled(c.value), c.want)
		}
	}
	func(func(visitor.Fields) visitor.Fields) {}(visitor.Clean)
	func(func([]calls.Hour, time.Time, *time.Location, time.Time) ([]string, []visitor.Week, bool)) {}(visitor.Weeks)
	func(func(store.Booking, time.Time) string) {}(visitor.State)
}

// R-Y0IB-2BBU
func TestClean(t *testing.T) {
	for _, c := range []struct{ name, sent, line, note string }{
		{"spaces", "  a \t\r\n  b  ", "a b", "a \t\n  b"},
		{"controls", "\x00a\x07b\x7f\u0085c\x1b", "ab c", "ab\u0085c"},
		{"controls between spaces", "a \x07 b", "a  b", "a  b"},
		{"invalid", "a\xffb\xc3 \xe2\x82c\ufffd", "ab c\ufffd", "ab c\ufffd"},
		{"wide spaces", "\u00a0a\u2003\u3000b\u00a0", "a b", "a\u2003\u3000b"},
		{"breaks", "\r\na\r\n\r\nb\rc\nd\n", "a b c d", "a\n\nb\nc\nd"},
		{"nothing", " \x00\t\xff ", "", ""},
	} {
		want := visitor.Fields{Name: c.line, Email: c.line, Phone: c.line, Note: c.note}
		if got := visitor.Clean(visitor.Fields{Name: c.sent, Email: c.sent, Phone: c.sent, Note: c.sent}); got != want {
			t.Errorf("%s: %+q, want %+q", c.name, got, want)
		}
	}
	long := func(n int) string { return strings.Repeat("é", n) }
	want := visitor.Fields{Name: long(100), Email: long(3000), Phone: long(40), Note: long(2000)}
	for _, more := range []string{"", "x", "  ", "xyz"} {
		sent := visitor.Fields{Name: " " + long(100) + more, Email: long(3000), Phone: " " + long(40) + more, Note: "\n" + long(2000) + more}
		if got := visitor.Clean(sent); got != want {
			t.Errorf("with %q after its fields: %+v", more, got)
		}
	}
}

// week is a week of the calendar, one day for each date.
func week(weekdays, dates []string, s map[string][]visitor.Slot) visitor.Week {
	var w visitor.Week
	for i, date := range dates {
		shown := s[date]
		if shown == nil {
			shown = []visitor.Slot{}
		}
		w.Days = append(w.Days, visitor.Day{Weekday: weekdays[i], Date: date, Slots: shown})
	}
	return w
}

// R-9RK0-HHBQ
func TestWeeks(t *testing.T) {
	hour := func(start time.Time, state string) calls.Hour {
		return calls.Hour{Start: start, State: state, Opened: true}
	}
	open := func(starts ...time.Time) []calls.Hour {
		var hours []calls.Hour
		for _, start := range starts {
			hours = append(hours, hour(start, calls.Open))
		}
		return hours
	}
	day := func(month time.Month, day, h int) time.Time { return at(chicago, 2027, month, day, h) }
	closed := calls.Hour{Start: day(1, 7, 9), State: calls.Held}
	mixed := []calls.Hour{
		hour(noon.Add(-time.Hour), calls.Open), hour(noon, calls.Open), // passed, and starting now
		hour(day(1, 4, 9), calls.Soon), hour(day(1, 4, 11), calls.Open), hour(day(1, 5, 9), calls.Held), hour(day(1, 5, 10), calls.Scheduled),
		hour(day(1, 6, 9), calls.Blocked), closed, hour(day(1, 18, 9), calls.Open),
	}
	slot := func(text, id string) visitor.Slot { return visitor.Slot{Time: text, ID: id} }
	days := func(from ...string) []string { return append(slices.Clone(workdays), from...) }
	type columns = map[string][]visitor.Slot
	weekOf := func(names ...string) []string { return names }
	first, second, third := firstWeek[0], weekOf("January 11", "January 12", "January 13", "January 14", "January 15"), weekOf("January 18", "January 19", "January 20", "January 21", "January 22")
	const nine, monday = "9:00–10:00 AM", "2027-01-04T15:00:00Z"

	for _, c := range []struct {
		name     string
		hours    []calls.Hour
		zone     string
		gone     time.Time
		weekdays []string
		weeks    [][]string
		slots    columns
		bookable bool
	}{
		{"none", nil, chicago, time.Time{}, workdays, nil, nil, false},
		{"none to come", mixed[:2], chicago, time.Time{}, workdays, nil, nil, false},
		{"none opened", []calls.Hour{closed}, chicago, time.Time{}, workdays, nil, nil, false},
		{"a weekend not bookable", append(open(day(1, 4, 9)), calls.Hour{Start: day(1, 9, 9), State: calls.Open}, hour(day(1, 10, 9), calls.Scheduled)),
			chicago, time.Time{}, workdays, [][]string{first}, columns{"January 4": {slot(nine, monday)}}, true},
		{"a weekend gone", open(day(1, 4, 9), day(1, 9, 9)), chicago, day(1, 9, 9), workdays, [][]string{first}, columns{"January 4": {slot(nine, monday)}}, true},
		{"a weekend that has passed", open(noon.AddDate(0, 0, -2), noon.AddDate(0, 0, -1), day(1, 4, 9)),
			chicago, time.Time{}, workdays, [][]string{first}, columns{"January 4": {slot(nine, monday)}}, true},
		{"every state", mixed, chicago, time.Time{}, workdays, [][]string{first, third}, columns{
			"January 4":  {slot("11:00 AM–12:00 PM", "2027-01-04T17:00:00Z")},
			"January 18": {slot(nine, "2027-01-18T15:00:00Z")},
		}, true},
		{"none bookable", mixed[4 : len(mixed)-1], chicago, time.Time{}, workdays, nil, nil, false},
		{"weeks at the ends not bookable", []calls.Hour{hour(day(1, 4, 9), calls.Soon), hour(day(1, 12, 9), calls.Open), hour(day(1, 18, 9), calls.Held)},
			chicago, time.Time{}, workdays, [][]string{second}, columns{"January 12": {slot(nine, "2027-01-12T15:00:00Z")}}, true},
		{"several of one day", open(day(1, 4, 9), day(1, 4, 10), day(1, 5, 9)), chicago, time.Time{}, workdays, [][]string{first}, columns{
			"January 4": {slot(nine, monday), slot("10:00–11:00 AM", "2027-01-04T16:00:00Z")}, "January 5": {slot(nine, "2027-01-05T15:00:00Z")},
		}, true},
		{"one gone", mixed[:4], chicago, day(1, 4, 11), workdays, nil, nil, false},
		{"one gone of two", open(day(1, 4, 9), day(1, 4, 11)), chicago, day(1, 4, 11), workdays, [][]string{first}, columns{"January 4": {slot(nine, monday)}}, true},
		{"Monday is Tuesday", open(day(1, 4, 9)), tokyo, time.Time{}, workdays, [][]string{first}, columns{
			"January 5": {slot("12:00–1:00 AM", "2027-01-04T15:00:00Z")},
		}, true},
		{"a Saturday", open(day(1, 8, 9)), tokyo, time.Time{}, days("Saturday"), [][]string{append(slices.Clone(first), "January 9")}, columns{
			"January 9": {slot("12:00–1:00 AM", "2027-01-08T15:00:00Z")},
		}, true},
		{"a Sunday", open(day(1, 4, 0)), "Pacific/Honolulu", time.Time{}, days("Sunday"),
			[][]string{weekOf("December 28", "December 29", "December 30", "December 31", "January 1", "January 3")}, columns{
				"January 3": {slot("8:00–9:00 PM", "2027-01-04T06:00:00Z")},
			}, true},
		{"a whole weekend", open(day(1, 9, 9), day(1, 17, 9)), chicago, time.Time{}, days("Saturday", "Sunday"),
			[][]string{append(slices.Clone(first), "January 9", "January 10"), append(slices.Clone(second), "January 16", "January 17")}, columns{
				"January 9":  {slot("9:00–10:00 AM", "2027-01-09T15:00:00Z")},
				"January 17": {slot("9:00–10:00 AM", "2027-01-17T15:00:00Z")},
			}, true},
		{"daylight saving begins", open(day(3, 12, 10), day(3, 22, 10)), chicago, time.Time{}, workdays, [][]string{
			weekOf("March 8", "March 9", "March 10", "March 11", "March 12"),
			weekOf("March 22", "March 23", "March 24", "March 25", "March 26"),
		}, columns{
			"March 12": {slot("10:00–11:00 AM", "2027-03-12T16:00:00Z")},
			"March 22": {slot("10:00–11:00 AM", "2027-03-22T15:00:00Z")},
		}, true},
	} {
		want := []visitor.Week{}
		for _, dates := range c.weeks {
			want = append(want, week(c.weekdays, dates, c.slots))
		}
		weekdays, weeks, bookable := visitor.Weeks(c.hours, noon, zoneOf(c.zone), c.gone)
		// DeepEqual tells an empty list from a nil one.
		if !slices.Equal(weekdays, c.weekdays) || !reflect.DeepEqual(weeks, want) || bookable != c.bookable {
			t.Errorf("%s: %q, %+v, %v\nwant %q, %+v, %v", c.name, weekdays, weeks, bookable, c.weekdays, want, c.bookable)
		}
	}
}

// R-Y460-7MJX
func TestState(t *testing.T) {
	start := january(4)
	for _, c := range []struct {
		b    store.Booking
		now  time.Time
		want string
	}{
		{store.Booking{State: store.Held}, noon, visitor.StateHeld},
		{store.Booking{State: store.Expired}, noon, visitor.StateExpired},
		{store.Booking{State: store.Expired}, start.Add(time.Minute), visitor.StateExpired},
		{store.Booking{State: store.Cancelled}, noon, visitor.StateCancelled},
		{store.Booking{State: store.Cancelled}, start.Add(2 * time.Hour), visitor.StateCancelled},
		{store.Booking{State: store.Cancelled, Taken: true}, noon, visitor.StateTimeTaken},
		{store.Booking{State: store.Scheduled}, start.Add(-1), visitor.StateScheduled},
		{store.Booking{State: store.Scheduled}, start, visitor.StateUnderWay},
		{store.Booking{State: store.Scheduled}, start.Add(time.Hour - 1), visitor.StateUnderWay},
		{store.Booking{State: store.Scheduled}, start.Add(time.Hour), visitor.StateCallOver},
		{store.Booking{State: store.Scheduled}, start.AddDate(3, 0, 0), visitor.StateCallOver},
	} {
		c.b.Start = start
		if got := visitor.State(c.b, c.now); got != c.want {
			t.Errorf("%s, taken %v, at %s: %s, want %s", c.b.State, c.b.Taken, c.now, got, c.want)
		}
	}
}

// R-Y5DW-LEAM
func TestEveryState(t *testing.T) {
	f := newFixture(t, func(s *settings.Settings) { s.MaxHolds = 3 })
	seen := map[string]bool{}
	want := func(w *httptest.ResponseRecorder, state string, members data) {
		t.Helper()
		seen[state] = true
		f.want(w, state, members)
	}
	// ask does the same with a GET, and holds HEAD to its answer.
	ask := func(target, state string, members data) {
		t.Helper()
		get, head := f.get(target), f.do(http.MethodHead, target, "")
		if state != "" {
			want(get, state, members)
		}
		if head.Code != get.Code || !maps.EqualFunc(head.Header(), get.Header(), slices.Equal) || head.Body.Len() != 0 {
			t.Errorf("HEAD %s: %d %v, %d bytes; GET %d %v", target, head.Code, head.Header(), head.Body.Len(), get.Code, get.Header())
		}
	}
	const inDenver = calendarPath + "?zone=" + denver

	ask(inDenver, visitor.StateWentWrong, nil)
	f.start()
	ask(inDenver, visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
	ask("/visitor/nothing", visitor.StateNotFound, nil)
	f.open(january(4), january(5))
	open := slots{"January 4": {free(january(4), denver)}, "January 5": {free(january(5), denver)}}
	ask(inDenver, visitor.StateCalendar, calendar(denver, workdays, firstWeek, open))
	want(f.post(detailsPath, data{"time": when.ID(january(6)), "zone": denver}), visitor.StateCalendarTaken, calendar(denver, workdays, firstWeek, open))
	want(f.post(detailsPath, data{"time": when.ID(january(4))}), visitor.StateDetails, form("", "", "", "", ""))
	want(f.post(detailsPath, nil, header("Origin", "null")), visitor.StateRefused, nil)
	want(f.do(http.MethodPost, detailsPath, ""), visitor.StateBadRequest, nil)
	w := f.post(holdPath, person(january(4), "Dana"))
	dana := f.on(january(4))
	want(w, visitor.StateCheckEmail, data{"email": "dana@example.com", "fix": dana.Fix})
	want(f.post(bookingPath, secret(dana.Link)), visitor.StateHeld, stands(dana))
	expiring, taken, gone := f.hold(january(6), "Sam"), f.hold(january(7), "Kim"), january(5)
	want(f.post(holdPath, person(gone, "Lee")), visitor.StateTooMany, nil)
	f.google.add("dentist", taken.Start, taken.Start.Add(time.Hour))
	want(f.post(confirmPath, secret(taken.Link)), visitor.StateTimeTaken, ended(taken))
	want(f.post(confirmPath, secret(dana.Link)), visitor.StateScheduled, stands(dana))
	ask(filePath+"?k="+dana.Link, "", nil)
	ask(filePath+"?k="+expiring.Link, "", nil)
	want(f.post(holdPath, person(gone, "Dana")), visitor.StateAlreadyBooked, nil)
	cancelled := f.hold(january(8), "Pat")
	want(f.post(cancelPath, secret(cancelled.Link)), visitor.StateCancelled, ended(cancelled))
	f.setClock(dana.Start)
	want(f.post(bookingPath, secret(dana.Link)), visitor.StateUnderWay, stands(dana))
	f.setClock(dana.Start.Add(time.Hour))
	want(f.post(bookingPath, secret(dana.Link)), visitor.StateCallOver, ended(dana))
	want(f.post(bookingPath, secret(expiring.Link)), visitor.StateExpired, ended(expiring))
	if len(seen) != 18 {
		t.Errorf("%d states were answered: %v", len(seen), slices.Sorted(maps.Keys(seen)))
	}
}

// R-I1RZ-R9TW
func TestPathsAndMethods(t *testing.T) {
	f := newFixture(t).start()
	b := f.hold(january(4), "Dana")
	for _, path := range []string{"/visitor/", "/visitor/nothing", "/visitor/calendar/", "/visitor/hold/x", "/Visitor/calendar", "/visitor//calendar", "/calendar", "/"} {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			f.want(f.do(method, path, "{}"), visitor.StateNotFound, nil)
			f.want(f.do(method, path, "", header("Origin", "https://other.example.com")), visitor.StateNotFound, nil)
		}
	}
	body := spelled(secret(b.Link))
	others := []string{http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions}
	for _, path := range []string{calendarPath, filePath + "?k=" + b.Link} {
		for _, method := range append(others, http.MethodPost) {
			f.want(f.do(method, path, body), visitor.StateNotFound, nil)
		}
	}
	for _, path := range []string{detailsPath, holdPath, bookingPath, confirmPath, cancelPath} {
		for _, method := range append(others, http.MethodGet) {
			f.want(f.do(method, path, body), visitor.StateNotFound, nil)
		}
		if w := f.do(http.MethodHead, path, body); w.Code != http.StatusNotFound || w.Body.Len() != 0 {
			t.Errorf("HEAD %s: %d, %d bytes", path, w.Code, w.Body.Len())
		}
	}
	if got := f.booking(b.ID); got != b {
		t.Errorf("the hold went from %+v to %+v", b, got)
	}
}

// R-I1RZ-R9TW
func TestOriginsAndBodies(t *testing.T) {
	f := newFixture(t, func(s *settings.Settings) { s.RequestsPerHour = 1 })
	start := january(4)
	f.open(start)
	b := f.hold(january(5), "Dana")
	f.start()
	contacts, records := f.google.count(), f.records()
	unchanged := func(what string) {
		t.Helper()
		if after := f.records(); !reflect.DeepEqual(after, records) || f.google.count() != contacts {
			t.Fatalf("%s: %d contacts were made and the records went from %v to %v", what, f.google.count()-contacts, records, after)
		}
	}
	mine := secret(b.Link)
	bodies := map[string]data{detailsPath: {"time": when.ID(start), "fix": ""}, holdPath: person(start, "Sam").with("fix", ""), bookingPath: mine, confirmPath: mine, cancelPath: mine}
	for path, body := range bodies {
		for _, values := range [][]string{
			{"null"}, {""}, {"https://other.example.com"}, {"http://example.com"}, {"https://example.com:443"}, {"https://example.com/"}, {"https://example.com/schedule/"},
			{"https://EXAMPLE.com"}, {"https://scheduler.example.com"}, {origin, "https://other.example.com"}, {"https://other.example.com", origin},
		} {
			f.want(f.post(path, body, header("Origin", values...)), visitor.StateRefused, nil)
			f.want(f.do(http.MethodPost, path, "no JSON", header("Origin", values...)), visitor.StateRefused, nil)
		}
		unchanged(path + " from elsewhere")

		text := spelled(body)
		bad := []string{
			"", " \n", "null", "[]", `"x"`, "5", "true", "{}{}", text + text, text + "x", text + "null", "x" + text, text[:len(text)-1], "[" + text + "]", "time=x", "\ufeff" + text,
			text + strings.Repeat(" ", visitor.MaxBody+1-len(text)),
		}
		for member := range body {
			for _, value := range []any{5, true, []string{"x"}, data{"x": "y"}} {
				bad = append(bad, spelled(body.with(member, value)))
			}
			// A member given twice is no better for being right once.
			bad = append(bad, strings.TrimSuffix(text, "}")+`,"`+member+`":5}`, `{"`+member+`":5,`+strings.TrimPrefix(text, "{"))
		}
		for _, sent := range bad {
			for _, edits := range [][]edit{nil, {header("Origin")}} {
				f.want(f.do(http.MethodPost, path, sent, edits...), visitor.StateBadRequest, nil)
			}
		}
		unchanged(path + " with a bad body")
	}

	// Absent and null are empty, and what is no member of the call is ignored,
	// whatever its value.
	for _, empty := range []string{"{}", " \t\r\n{ } \n", `{"time":null,"secret":null}`, `{"tim":"x","secrets":5,"time ":"x"}`} {
		for path := range bodies {
			f.want(f.do(http.MethodPost, path, empty), visitor.StateNotFound, nil)
		}
	}
	f.want(f.do(http.MethodPost, detailsPath, `{"time":"2027-01-04T15:00:00Z","zone":null,"fix":null,"name":5,"secret":[]}`), visitor.StateDetails, form("", "", "", "", ""))
	f.want(f.do(http.MethodPost, holdPath, `{"time":"2027-01-04T15:00:00Z","name":null,"email":null,"phone":null}`), visitor.StateDetails,
		form("", "", "", "", "").with("name_missing", true).with("email_invalid", true))
	f.want(f.post(bookingPath, data{"secret": b.Link, "time": 5, "zone": data{}}), visitor.StateHeld, stands(b))

	// A name in another case is still the member's.
	f.want(f.post(bookingPath, data{"SECRET": b.Link}), visitor.StateHeld, stands(b))
	f.want(f.post(detailsPath, data{"Time": when.ID(b.Start), "FIX": b.Fix}), visitor.StateDetails, formOf(b))

	// The Content-Type says nothing, and a body may be as long as MaxBody.
	for _, sent := range [][]string{nil, {"text/plain"}, {"application/x-www-form-urlencoded"}, {"nonsense;"}} {
		f.want(f.post(bookingPath, mine, header("Content-Type", sent...)), visitor.StateHeld, stands(b))
	}
	long := mine.with("more", "")
	long["more"] = strings.Repeat("x", visitor.MaxBody-len(spelled(long)))
	if size := len(spelled(long)); size != visitor.MaxBody {
		t.Fatalf("the body has %d bytes", size)
	}
	f.want(f.post(bookingPath, long), visitor.StateHeld, stands(b))

	// Only a POST is refused for where it comes from.
	f.want(f.get(calendarPath+"?zone="+denver, header("Origin", "https://other.example.com")), visitor.StateCalendar,
		calendar(denver, workdays, firstWeek, slots{"January 4": {free(start, denver)}}))

	// The type of a tracking code is not judged, but its body has to be one all
	// the same, and no longer than any.
	for _, value := range []string{`5`, `-1.5e3`, `true`, `false`, `null`, `""`, `"x"`, `[]`, `["a"]`, `{}`, `{"a":1}`, `{"a":[{"b":null}]}`} {
		f.want(f.do(http.MethodPost, holdPath, `{"time":"2027-01-04T15:00:00Z","name":"Kim","tracking":`+value+`}`), visitor.StateDetails, form("", "Kim", "", "", "").with("email_invalid", true))
		f.want(f.do(http.MethodPost, holdPath, `{"name":5,"tracking":`+value+`}`), visitor.StateBadRequest, nil)
	}
	for _, value := range []string{``, `x`, `"`, `[`, `{"a"}`, `5 5`, `"` + strings.Repeat("x", visitor.MaxBody) + `"`} {
		f.want(f.do(http.MethodPost, holdPath, `{"time":"2027-01-04T15:00:00Z","tracking":`+value+`}`), visitor.StateBadRequest, nil)
	}
	unchanged("a tracking code of any type")

	// None of all this counted against the one request the address has, and one
	// without an Origin is taken.
	w := f.post(holdPath, person(start, "Sam"), func(r *http.Request) { r.Header.Del("Origin") })
	f.want(w, visitor.StateCheckEmail, data{"email": "sam@example.com", "fix": f.on(start).Fix})
	f.want(f.post(holdPath, person(start, "Kim")), visitor.StateTooMany, nil)
}

// endless is a body without an end that counts what is read of it.
type endless struct{ read int }

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	e.read += len(p)
	return len(p), nil
}

// R-UIHD-7BQV
func TestABodyIsReadToItsBound(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{detailsPath, holdPath, bookingPath, confirmPath, cancelPath, "/visitor/nothing"} {
		for _, from := range []string{origin, "null"} {
			body := new(endless)
			f.post(path, nil, header("Origin", from), func(r *http.Request) { r.Body, r.ContentLength = io.NopCloser(body), -1 })
			if body.read > visitor.MaxBody+1 {
				t.Errorf("%s from %s read %d bytes", path, from, body.read)
			}
		}
	}
}

// spent is the bytes allocated while a call runs.
func spent(call func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	call()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// allocated is the bytes a call allocates, at best of a few times, since what
// else runs beside it may allocate too.
func allocated(call func()) uint64 {
	least := ^uint64(0)
	for range 5 {
		least = min(least, spent(call))
	}
	return least
}

// R-UIHD-7BQV
func TestNothingOfThePastIsHeld(t *testing.T) {
	const past = 2000
	costs := func(calls int) map[string]uint64 {
		f := newFixture(t)
		if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
			for i := range calls {
				start := noon.Add(-time.Duration(i+1) * time.Hour).UnixMilli()
				if _, err := tx.ExecContext(t.Context(), "INSERT INTO times (start) VALUES (?)", start); err != nil {
					return err
				}
				if _, err := tx.ExecContext(t.Context(), `INSERT INTO bookings (id, link, start, state, live, hold_ends, event, reminded, name, email, email_key, phone, note, zone)
					VALUES (?, ?, ?, 'scheduled', 0, ?, 1, 1, 'Dana Green', 'dana@example.com', 'dana@example.com', '555', 'a note', 'America/Denver')`,
					fmt.Sprint("id", i), fmt.Sprint("link", i), start, start); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if n := len(f.records()); n != calls {
			t.Fatalf("%d calls in the past, want %d", n, calls)
		}
		f.open(january(5))
		b := f.hold(january(4), "Dana")
		f.start()
		shown := calendar(denver, workdays, firstWeek, slots{"January 5": {free(january(5), denver)}})
		found := map[string]uint64{}
		cost := func(name string, call func() *httptest.ResponseRecorder, state string, members data) {
			f.want(call(), state, members)
			found[name] = allocated(func() { call() })
		}
		cost("the calendar", func() *httptest.ResponseRecorder { return f.get(calendarPath + "?zone=" + denver) }, visitor.StateCalendar, shown)
		for _, id := range []string{"1970-01-01T00:00:00Z", when.ID(noon.Add(-past * time.Hour)), when.ID(noon)} {
			cost("details for "+id, func() *httptest.ResponseRecorder { return f.post(detailsPath, data{"time": id, "zone": denver}) }, visitor.StateCalendarTaken, shown)
			cost("a hold for "+id, func() *httptest.ResponseRecorder {
				return f.post(holdPath, person(january(4), "Sam").with("time", id))
			}, visitor.StateCalendarTaken, shown)
		}
		cost("a booking", func() *httptest.ResponseRecorder { return f.post(bookingPath, secret(b.Link)) }, visitor.StateHeld, stands(b))
		found["the file"] = allocated(func() { f.wantRedirect(f.get(filePath+"?k="+b.Link), siteURL+"calendar/#k="+b.Link) })

		// These change something, so each round makes a call and cancels it.
		f.open(january(6))
		change := func(name, path string, body data) *httptest.ResponseRecorder {
			f.pass() // so that no errand of the round before runs beside it
			var w *httptest.ResponseRecorder
			cost := spent(func() { w = f.post(path, body) })
			if least, ok := found[name]; !ok || cost < least {
				found[name] = cost
			}
			return w
		}
		for range 5 {
			w := change("a hold that succeeds", holdPath, person(january(6), "Sam"))
			sam := f.on(january(6))
			f.want(w, visitor.StateCheckEmail, data{"email": sam.Email, "fix": sam.Fix})
			f.want(change("a confirmation", confirmPath, secret(sam.Link)), visitor.StateScheduled, stands(sam))
			f.want(change("a cancellation", cancelPath, secret(sam.Link)), visitor.StateCancelled, ended(sam))
		}
		return found
	}
	without, with := costs(0), costs(past)
	for name, cost := range with {
		if cost > 2*without[name] {
			t.Errorf("%s allocates %d bytes over %d past calls and %d over none", name, cost, past, without[name])
		}
	}
}
