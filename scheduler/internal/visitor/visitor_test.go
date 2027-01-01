package visitor_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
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

// fields are those of a struct in their order, each with its type.
func fields[T any]() []string {
	var all []string
	for f := range reflect.TypeFor[T]().Fields() {
		all = append(all, f.Name+" "+f.Type.String())
	}
	return all
}

// R-NIKI-H14A
func TestShownTypes(t *testing.T) {
	for _, c := range []struct{ got, want []string }{
		{fields[visitor.Fields](), []string{"Name string", "Email string", "Phone string", "Note string"}},
		{fields[visitor.Slot](), []string{"Time string", "ID string"}},
		{fields[visitor.Day](), []string{"Weekday string", "Date string", "Slots []visitor.Slot"}},
		{fields[visitor.Week](), []string{"Days []visitor.Day"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("fields %q, want %q", c.got, c.want)
		}
	}
	week := visitor.Week{Days: []visitor.Day{{Weekday: "Monday", Date: "January 4", Slots: []visitor.Slot{{Time: "the time", ID: "the id"}}}}}
	typed := visitor.Fields{Name: "Dana", Email: "dana@example.com", Phone: "555", Note: "hello"}
	for _, c := range []struct {
		value any
		want  string
	}{
		{week, `{"days":[{"weekday":"Monday","date":"January 4","slots":[{"time":"the time","id":"the id"}]}]}`},
		{typed, `{"name":"Dana","email":"dana@example.com","phone":"555","note":"hello"}`},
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
	func(func([]calls.Hour, time.Time, *time.Location) ([]string, []visitor.Week, bool)) {}(visitor.Weeks)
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
	sent := visitor.Fields{Name: " " + long(100) + "x", Email: long(3000), Phone: " " + long(40) + "x", Note: "\n" + long(2000) + "x"}
	if got := visitor.Clean(sent); got != want {
		t.Errorf("long fields: %+v", got)
	}
}

// week is a week of the calendar, one day for each date.
func week(weekdays, dates []string, s map[string][]visitor.Slot) visitor.Week {
	var w visitor.Week
	for i, date := range dates {
		w.Days = append(w.Days, visitor.Day{Weekday: weekdays[i], Date: date, Slots: s[date]})
	}
	return w
}

// R-HOHM-EXIX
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
	day := func(day, h int) time.Time { return at(2027, time.January, day, h) }
	closed := calls.Hour{Start: day(7, 9), State: calls.Open}
	mixed := []calls.Hour{
		hour(noon.Add(-time.Hour), calls.Open), hour(noon, calls.Open), // passed, and starting now
		hour(day(4, 9), calls.Soon), hour(day(4, 11), calls.Open), hour(day(5, 9), calls.Held), hour(day(5, 10), calls.Scheduled),
		hour(day(6, 9), calls.Empty), closed, hour(day(18, 9), calls.Open),
	}
	// On a Saturday and on a Sunday each: one passed, one not opened and one not open.
	hidden := []calls.Hour{
		hour(at(2026, time.December, 26, 9), calls.Open), hour(at(2026, time.December, 27, 9), calls.Open), hour(day(4, 9), calls.Open),
		{Start: day(9, 9), State: calls.Open}, hour(day(9, 10), calls.Held), {Start: day(10, 9), State: calls.Open}, hour(day(10, 10), calls.Soon),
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
		weekdays []string
		weeks    [][]string
		slots    columns
		bookable bool
	}{
		{"none", mixed[:2], chicago, workdays, nil, nil, false},
		{"every state", mixed, chicago, workdays, [][]string{first, third}, columns{
			"January 4":  {slot("11:00 AM–12:00 PM", "2027-01-04T17:00:00Z")},
			"January 18": {slot(nine, "2027-01-18T15:00:00Z")},
		}, true},
		{"several of one day", open(day(4, 9), day(4, 10), day(5, 9)), chicago, workdays, [][]string{first}, columns{
			"January 4": {slot(nine, monday), slot("10:00–11:00 AM", "2027-01-04T16:00:00Z")}, "January 5": {slot(nine, "2027-01-05T15:00:00Z")},
		}, true},
		{"a weekend not shown", hidden, chicago, workdays, [][]string{first}, columns{"January 4": {slot(nine, monday)}}, true},
		{"a Saturday", open(day(8, 9)), tokyo, days("Saturday"), [][]string{append(slices.Clone(first), "January 9")}, columns{
			"January 9": {slot("12:00–1:00 AM", "2027-01-08T15:00:00Z")},
		}, true},
		{"a Sunday", open(day(4, 0)), "Pacific/Honolulu", days("Sunday"),
			[][]string{weekOf("December 28", "December 29", "December 30", "December 31", "January 1", "January 3")}, columns{
				"January 3": {slot("8:00–9:00 PM", "2027-01-04T06:00:00Z")},
			}, true},
		{"a whole weekend", open(day(9, 9), day(17, 9)), chicago, days("Saturday", "Sunday"),
			[][]string{append(slices.Clone(first), "January 9", "January 10"), append(slices.Clone(second), "January 16", "January 17")}, columns{
				"January 9":  {slot("9:00–10:00 AM", "2027-01-09T15:00:00Z")},
				"January 17": {slot("9:00–10:00 AM", "2027-01-17T15:00:00Z")},
			}, true},
	} {
		var want []visitor.Week
		for _, dates := range c.weeks {
			want = append(want, week(c.weekdays, dates, c.slots))
		}
		weekdays, weeks, bookable := visitor.Weeks(c.hours, noon, zoneOf(c.zone))
		if !slices.Equal(weekdays, c.weekdays) || fmt.Sprintf("%q", weeks) != fmt.Sprintf("%q", want) || bookable != c.bookable {
			t.Errorf("%s: %q, %+v, %v\nwant %q, %+v, %v", c.name, weekdays, weeks, bookable, c.weekdays, want, c.bookable)
		}
	}
}

// R-NSBP-J71U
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
		{store.Booking{State: store.Scheduled, Minutes: 30}, start.Add(30*time.Minute - 1), visitor.StateUnderWay},
		{store.Booking{State: store.Scheduled, Minutes: 30}, start.Add(30 * time.Minute), visitor.StateCallOver},
		{store.Booking{State: store.Scheduled, Minutes: 90}, start.Add(90*time.Minute - 1), visitor.StateUnderWay},
		{store.Booking{State: store.Scheduled, Minutes: 90}, start.Add(90 * time.Minute), visitor.StateCallOver},
	} {
		c.b.Start = start
		if c.b.Minutes == 0 {
			c.b.Minutes = 60
		}
		if got := visitor.State(c.b, c.now); got != c.want {
			t.Errorf("%s, taken %v, of %d minutes, at %s: %s, want %s", c.b.State, c.b.Taken, c.b.Minutes, c.now, got, c.want)
		}
	}
}

// R-Y5DW-LEAM
func TestEveryState(t *testing.T) {
	bubble(t, func(t *testing.T) {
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

		f.db.SetFailing(true)
		ask(inDenver, visitor.StateWentWrong, nil)
		f.db.SetFailing(false)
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
		taken, expiring, other, gone := f.taken(january(7), "Kim"), f.hold(january(6), "Sam"), f.hold(january(11), "Ann"), january(5)
		want(f.post(holdPath, person(gone, "Lee")), visitor.StateTooMany, nil)
		want(f.post(confirmPath, secret(taken.Link)), visitor.StateTimeTaken, ended(taken))
		want(f.post(cancelPath, secret(other.Link)), visitor.StateCancelled, ended(other))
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
	})
}

// R-YPMJ-GUZD
func TestPathsAndMethods(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		first, second := january(4), january(5)
		f.open(first, second)
		both := func(zone string, days ...string) data {
			return calendar(zone, workdays, firstWeek, slots{days[0]: {free(first, zone)}, days[1]: {free(second, zone)}})
		}
		f.want(f.get(calendarPath+"?zone="+tokyo), visitor.StateCalendar, both(tokyo, "January 5", "January 6"))
		f.want(f.post(detailsPath, data{"time": when.ID(january(6)), "zone": denver}), visitor.StateCalendarTaken, both(denver, "January 4", "January 5"))
		code := strings.Repeat("a", 26)
		f.post(holdPath, data{"time": when.ID(first), "zone": tokyo, "name": "Dana", "email": "dana@example.com", "phone": "555", "note": "hello", "tracking": code})
		held := f.on(first)
		if held.Zone != tokyo || held.Name != "Dana" || held.Email != "dana@example.com" || held.Phone != "555" || held.Note != "hello" || held.Tracking != code {
			t.Fatalf("recorded %+v", held)
		}
		f.want(f.post(detailsPath, data{"time": when.ID(first), "fix": held.Fix}), visitor.StateDetails, formOf(held))
		f.post(holdPath, person(second, "Dana").with("fix", held.Fix))
		b := f.on(second)
		f.want(f.post(bookingPath, secret(b.Link)), visitor.StateHeld, stands(b))
		f.want(f.post(confirmPath, secret(b.Link)), visitor.StateScheduled, stands(b))
		file := filePath + "?k=" + b.Link
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			for _, target := range []string{calendarPath, file} {
				if w := f.do(method, target, ""); w.Code != http.StatusOK {
					t.Errorf("%s %s: %d", method, target, w.Code)
				}
			}
		}

		body := spelled(secret(b.Link))
		for _, path := range []string{"/visitor/", "/visitor/nothing", "/visitor/hold/x", "/calendar", "/"} {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				f.want(f.do(method, path, body), visitor.StateNotFound, nil)
			}
		}
		others := []string{http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions}
		for _, path := range []string{calendarPath, file} {
			for _, method := range append(others, http.MethodPost) {
				f.want(f.do(method, path, body), visitor.StateNotFound, nil)
			}
		}
		for _, path := range []string{detailsPath, holdPath, bookingPath, confirmPath, cancelPath} {
			for _, method := range append(others, http.MethodGet) {
				f.want(f.do(method, path, body), visitor.StateNotFound, nil)
			}
			if w := f.do(http.MethodHead, path, body); w.Code != http.StatusNotFound {
				t.Errorf("HEAD %s: %d", path, w.Code)
			}
		}
		f.want(f.post(cancelPath, secret(b.Link)), visitor.StateCancelled, ended(b))
	})
}

// posts is a body for each call that takes one, which it answers for what it
// asks: b is a hold, and start an hour that is open.
func posts(start time.Time, b store.Booking) map[string]data {
	mine := secret(b.Link)
	return map[string]data{
		detailsPath: {"time": when.ID(start), "zone": denver, "fix": b.Fix}, holdPath: person(start, "Sam").with("fix", ""),
		bookingPath: mine, confirmPath: mine, cancelPath: mine,
	}
}

// unchanged fails unless the records are what they were.
func (f *fixture) unchanged(before []store.Hour, what string) {
	f.t.Helper()
	if after := f.records(); !reflect.DeepEqual(after, before) {
		f.t.Fatalf("%s: the records went from %+v to %+v", what, before, after)
	}
}

// R-Y0FU-418E
func TestOrigins(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t, func(s *settings.Settings) { s.RequestsPerHour = 1 }).start()
		start := january(4)
		f.open(start)
		b := f.hold(january(5), "Dana")
		records := f.records()
		for path, body := range posts(start, b) {
			for _, values := range [][]string{
				{"null"}, {""}, {"https://other.example.com"}, {"http://example.com"}, {"https://example.com:8443"}, {origin, "https://other.example.com"},
			} {
				f.want(f.post(path, body, header("Origin", values...)), visitor.StateRefused, nil)
				f.want(f.do(http.MethodPost, path, "no JSON", header("Origin", values...)), visitor.StateRefused, nil)
			}
		}
		f.unchanged(records, "posts from elsewhere")

		// The one request the address has is still there, for a POST without an Origin.
		none := func(r *http.Request) { r.Header.Del("Origin") }
		w := f.post(holdPath, person(start, "Sam"), none)
		f.want(w, visitor.StateCheckEmail, data{"email": "sam@example.com", "fix": f.on(start).Fix})
		f.want(f.post(detailsPath, data{"time": when.ID(b.Start), "fix": b.Fix}, none), visitor.StateDetails, formOf(b))
		f.want(f.post(bookingPath, secret(b.Link), none), visitor.StateHeld, stands(b))
		f.want(f.post(confirmPath, secret(b.Link), none), visitor.StateScheduled, stands(b))
		f.want(f.post(cancelPath, secret(b.Link), none), visitor.StateCancelled, ended(b))
	})
}

// R-A9KP-ON15
func TestBodies(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t, func(s *settings.Settings) { s.RequestsPerHour = 1 }).start()
		start := january(4)
		f.open(start)
		b := f.hold(january(5), "Dana")
		records := f.records()
		for path, body := range posts(start, b) {
			text := spelled(body)
			bad := []string{"", "null", "[]", `"x"`, "5", text + text, text + "x", text[:len(text)-1], "[" + text + "]", text + strings.Repeat(" ", visitor.MaxBody+1-len(text))}
			for member := range body {
				for _, value := range []any{5, true, []string{"x"}, data{"x": "y"}} {
					bad = append(bad, spelled(body.with(member, value)))
				}
			}
			for _, sent := range bad {
				f.want(f.do(http.MethodPost, path, sent), visitor.StateBadRequest, nil)
			}
		}
		f.unchanged(records, "bad bodies")

		// The same is asked in other ways, of calls that change nothing: with no name
		// a hold is answered the form.
		calls := posts(start, b)
		calls[holdPath] = calls[holdPath].with("name", "")
		delete(calls, confirmPath)
		delete(calls, cancelPath)
		same := func(path string, body, like data) {
			t.Helper()
			got, want := f.post(path, body), f.post(path, like)
			if want.Code == http.StatusBadRequest || whole(got) != whole(want) {
				t.Errorf("%s: %.200s is answered %s, and %s %s", path, spelled(body), whole(got), spelled(like), whole(want))
			}
		}
		members := []string{"time", "zone", "fix", "name", "email", "phone", "note", "tracking", "secret", "more"}
		for path, body := range calls {
			for member := range body {
				absent := maps.Clone(body)
				delete(absent, member)
				same(path, absent, body.with(member, ""))
				same(path, body.with(member, nil), body.with(member, ""))
			}
			for _, member := range members {
				// But for the hold's tracking, the call does not have these.
				if _, ok := body[member]; !ok {
					same(path, body.with(member, 5), body)
				}
			}
			longest := body.with("more", "")
			longest["more"] = strings.Repeat("x", visitor.MaxBody-len(spelled(longest)))
			same(path, longest, body)
		}
		for _, path := range []string{confirmPath, cancelPath} {
			for _, body := range []data{{}, {"secret": nil}} {
				same(path, body, secret(""))
			}
			for _, member := range members {
				if member != "secret" {
					same(path, secret("").with(member, 5), secret(""))
				}
			}
		}
		for _, value := range []any{5, true, nil, []string{"x"}, data{"x": "y"}} {
			same(holdPath, calls[holdPath].with("tracking", value), calls[holdPath])
		}

		// None of all this took the one request the address has.
		w := f.post(holdPath, person(start, "Sam").with("tracking", 5).with("more", 5))
		f.want(w, visitor.StateCheckEmail, data{"email": "sam@example.com", "fix": f.on(start).Fix})
	})
}

// R-Z0LM-WSNM
func TestHoldWithProblems(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		open := january(4)
		f.open(open)
		b := f.hold(january(5), "Dana")
		records := f.records()
		wrong := person(open, "Sam").with("name", " \t\x00").with("email", "sam@example").with("fix", b.Fix)
		for _, c := range []struct {
			name, email             string
			nameMissing, emailWrong bool
		}{
			{" \t\x00", "sam@example.com", true, false}, {"Sam", "", false, true}, {"Sam", "sam@example", false, true}, {"", "sam", true, true},
		} {
			for _, at := range []data{{"time": when.ID(open), "fix": ""}, {"time": when.ID(open), "fix": b.Fix}, {"time": when.ID(b.Start), "fix": b.Fix}} {
				body := data{"time": at["time"], "fix": at["fix"], "zone": denver, "name": c.name, "email": " " + c.email, "phone": " 5\t5 ", "note": "one\r\n  two "}
				f.want(f.post(holdPath, body), visitor.StateDetails,
					form(at["fix"].(string), strings.Trim(c.name, " \t\x00"), c.email, "5 5", "one\n  two").with("name_missing", c.nameMissing).with("email_invalid", c.emailWrong))
			}
		}

		// Where there is no form to show, the two answer alike.
		alike := func(state string, body data) {
			t.Helper()
			got, want := f.post(holdPath, body), f.post(detailsPath, data{"time": body["time"], "zone": body["zone"], "fix": body["fix"]})
			if whole(got) != whole(want) || !strings.Contains(want.Body.String(), spelled(state)) {
				t.Errorf("a hold is answered %s, and details %s, want %s", whole(got), whole(want), state)
			}
		}
		alike(visitor.StateCalendarTaken, wrong.with("time", when.ID(january(6))))
		alike(visitor.StateCalendarTaken, wrong.with("time", when.ID(b.Start)).with("fix", ""))
		alike(visitor.StateNotFound, wrong.with("time", "soon"))
		f.db.SetFailing(true)
		alike(visitor.StateWentWrong, wrong)
		f.db.SetFailing(false)
		f.unchanged(records, "holds with problems")
	})
}

// asks sends the form for an hour, in the name of somebody.
func (f *fixture) asks(start time.Time, name string, edits ...edit) *httptest.ResponseRecorder {
	return f.post(holdPath, person(start, name), edits...)
}

// got returns the hold w is the answer to, and fails unless it was made for
// somebody of that name.
func (f *fixture) got(w *httptest.ResponseRecorder, start time.Time, name string) store.Booking {
	f.t.Helper()
	if w.Code != http.StatusOK {
		f.t.Fatalf("answered %d %s", w.Code, w.Body)
	}
	b := f.on(start)
	if b.State != store.Held || b.Name != name {
		f.t.Fatalf("%s has no hold: %+v, answered %s", name, b, w.Body)
	}
	f.want(w, visitor.StateCheckEmail, data{"email": b.Email, "fix": b.Fix})
	return b
}

// R-NPVW-RNKG
func TestHoldAnswers(t *testing.T) {
	for name, status := range map[string]int{"Google answers": 0, "Google does not answer": noAnswer, "Google refuses": http.StatusForbidden} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				f := newFixture(t).start()
				f.google.fail(status)
				first, second := january(4), january(5)
				soon, late := at(2026, time.December, 29, 9), second.Add(time.Hour)
				f.open(first, second, soon, late)
				f.google.add("dentist", second, second.Add(time.Hour)) // which nobody asks about
				dana := f.got(f.asks(first, "Dana"), first, "Dana")
				kim, long := f.hold(january(8), "Kim"), f.longer(f.schedule(january(6), "Pam"))
				f.open(long.End().Add(-30 * time.Minute)) // whose hour the call takes all the same
				sam, gone := f.schedule(january(7), "Sam"), f.cancelled(late, "Ann")
				records := f.records()
				left := calendar(denver, workdays, firstWeek, slots{"January 5": {free(second, denver), free(late, denver)}})
				for _, fix := range []string{"", kim.Fix, sam.Fix, gone.Fix} {
					for _, start := range []time.Time{first, sam.Start, long.Start, long.Start.Add(time.Hour), january(11), soon, noon.Add(-time.Hour), kim.Start} {
						if fix == kim.Fix && start.Equal(kim.Start) {
							continue
						}
						f.want(f.post(holdPath, person(start, "Pat").with("fix", fix)), visitor.StateCalendarTaken, left)
					}
					f.want(f.post(holdPath, person(second, "Sam").with("fix", fix)), visitor.StateAlreadyBooked, nil)
					told := ""
					if fix == kim.Fix { // the only one of a hold that stands
						told = fix
					}
					f.want(f.post(holdPath, person(second, "Dana").with("fix", fix)), visitor.StateCheckEmail, data{"email": dana.Email, "fix": told})
				}
				f.unchanged(records, "requests with something in their way")
				f.got(f.post(holdPath, person(second, "Lee").with("fix", kim.Fix)), second, "Lee")
				f.got(f.post(holdPath, person(late, "Pat").with("fix", gone.Fix)), late, "Pat")
			})
		})
	}
}

// R-NPVW-RNKG
func TestACorrectionKeepsItsHourAfterMidnight(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		midnight := at(2027, time.January, 3, 0)
		f.setClock(midnight.Add(-time.Minute))
		start, other := january(4), january(4).Add(time.Hour)
		f.open(start, other)
		dana := f.got(f.asks(start, "Dana"), start, "Dana")
		f.setClock(midnight)
		full := func(w *httptest.ResponseRecorder) {
			t.Helper()
			f.want(w, visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
		}
		full(f.post(holdPath, person(other, "Dora").with("fix", dana.Fix)))
		keep := func() *httptest.ResponseRecorder {
			return f.post(holdPath, person(start, "Dora").with("fix", dana.Fix))
		}
		if _, err := f.store.Close(t.Context(), []time.Time{start}); err != nil {
			t.Fatal(err)
		}
		full(keep())
		f.open(start)
		dora := f.got(keep(), start, "Dora")

		// Once a hold has ended its hour is as any other.
		f.setClock(dora.HoldEnds)
		for _, fix := range []string{dana.Fix, dora.Fix} {
			full(f.post(holdPath, person(start, "Dora").with("fix", fix)))
		}
	})
}

// R-Z31F-OC50
func TestNothingOfAnothersBooking(t *testing.T) {
	bubble(t, func(t *testing.T) {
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
				b, err := f.store.Hold(t.Context(), theirs)
				if err != nil {
					t.Fatal(err)
				}
				if state == store.Scheduled {
					if _, err = f.store.Schedule(t.Context(), b.ID, "", store.Sent); err != nil {
						t.Fatal(err)
					}
				}
				f.setClock(noon)
				w := f.asks(january(4), "Dana")
				if state == store.Scheduled {
					f.want(w, visitor.StateAlreadyBooked, nil)
				} else {
					f.want(w, visitor.StateCheckEmail, data{"email": "dana@example.com", "fix": ""})
				}
				answers = append(answers, whole(w))
			}
			if answers[0] != answers[1] {
				t.Errorf("%s: the answers differ: %s and %s", state, answers[0], answers[1])
			}
		}
	})
}

// R-Z31F-OC50
func TestALinkComesByItsEmailAlone(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		f.open(january(4), january(5))
		var links []string
		told := func(what string, w *httptest.ResponseRecorder) {
			t.Helper()
			for _, hour := range f.records() {
				if hour.Booking != nil {
					links = append(links, hour.Booking.Link)
				}
			}
			if len(links) == 0 {
				t.Fatal("nobody has a booking")
			}
			if answer := whole(w); slices.ContainsFunc(links, func(link string) bool { return strings.Contains(answer, link) }) {
				t.Errorf("%s tells a link: %s", what, answer)
			}
		}
		told("a hold", f.asks(january(4), "Dana"))
		fix := f.on(january(4)).Fix
		told("a hold met", f.asks(january(5), "Dana"))
		told("a taken hour", f.asks(january(4), "Sam"))
		told("the calendar", f.get(calendarPath))
		told("the hold's form", f.post(detailsPath, data{"time": when.ID(january(4)), "fix": fix}))
		told("a form with a problem", f.post(holdPath, person(january(5), "").with("fix", fix)))
		told("a correction", f.post(holdPath, person(january(5), "Dana").with("fix", fix)))
		b := f.on(january(5))
		for _, path := range []string{bookingPath, confirmPath, cancelPath} {
			told("the fix at "+path, f.post(path, secret(b.Fix)))
		}
		f.schedule(january(6), "Kim")
		told("a call met", f.asks(january(4), "Kim"))
	})
}

// from has a request come from a client address, as nginx tells it.
func from(addresses ...string) edit { return header("X-Real-Ip", addresses...) }

const (
	here  = "198.51.100.1"
	there = "198.51.100.2"
)

// together makes the calls at the same time and returns once all have ended.
func together(calls ...func()) {
	var all sync.WaitGroup
	begin := make(chan struct{})
	for _, call := range calls {
		all.Go(func() {
			<-begin
			call()
		})
	}
	close(begin)
	all.Wait()
}

// R-AC8D-TLL4
func TestTwoAtOnceForOneHour(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		for i := range 8 {
			start := january(4).Add(time.Duration(i) * time.Hour)
			f.open(start)
			names := []string{"Dana" + string(rune('a'+i)), "Sam" + string(rune('a'+i))}
			answers := make([]*httptest.ResponseRecorder, 2)
			together(func() { answers[0] = f.asks(start, names[0]) }, func() { answers[1] = f.asks(start, names[1]) })
			won := slices.Index(names, f.on(start).Name)
			f.got(answers[won], start, names[won])
			f.want(answers[1-won], visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
		}
	})
}

// R-INIQ-I5BA
func TestOneHourForAnAddress(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		first, second := january(4), january(5)
		f.open(first, second)
		// alone is the hold or call of the only one there is.
		alone := func() store.Booking {
			t.Helper()
			var found []store.Booking
			for _, hour := range f.records() {
				if hour.Booking != nil {
					found = append(found, *hour.Booking)
				}
			}
			if len(found) != 1 {
				t.Fatalf("%d hours are had: %+v", len(found), found)
			}
			return found[0]
		}
		others := func() {
			t.Helper()
			b := alone()
			for _, email := range []string{"dana@example.com", "DANA@Example.com", "\t dana@example.com "} {
				for _, start := range []time.Time{first, second} {
					f.post(holdPath, person(start, "Dana").with("email", email))
				}
			}
			if got := alone(); got != b {
				t.Fatalf("the booking went from %+v to %+v", b, got)
			}
		}
		for range 8 {
			together(func() { f.asks(first, "Dana") }, func() { f.asks(second, "Dana") })
			f.post(cancelPath, secret(alone().Link)) // a hold, after which the address is free
		}
		b := f.got(f.asks(first, "Dana"), first, "Dana")
		b = f.got(f.post(holdPath, person(second, "Dana").with("fix", b.Fix)), second, "Dana")
		others()
		f.want(f.post(confirmPath, secret(b.Link)), visitor.StateScheduled, stands(b))
		others()
		f.want(f.post(cancelPath, secret(b.Link)), visitor.StateCancelled, ended(b))
		f.got(f.asks(first, "Dana"), first, "Dana")
		f.setClock(noon.Add(store.HoldFor))
		b = f.got(f.asks(first, "Dana"), first, "Dana")
		f.want(f.post(confirmPath, secret(b.Link)), visitor.StateScheduled, stands(b))
		f.setClock(first.Add(-time.Second))
		f.open(january(7))
		f.asks(january(7), "Dana")
		alone()
		f.setClock(first)
		f.got(f.asks(january(7), "Dana"), january(7), "Dana")
	})
}

// R-1NYV-5EDH R-Z49C-23VP R-NPVW-RNKG
func TestRequestsPerHour(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t, func(s *settings.Settings) { s.RequestsPerHour = 3 }).start()
		first, second, third, fourth := january(4), january(5), january(6), january(7)
		f.open(first, second, third, fourth)
		many := func(start time.Time, name string) {
			t.Helper()
			f.want(f.asks(start, name, from(here, "198.51.100.3")), visitor.StateTooMany, nil)
		}
		// These are no requests for a time.
		for _, body := range []data{person(first, "Dana").with("name", " \x00"), person(first, "Dana").with("email", "dana"), person(first, "Dana").with("time", "soon")} {
			for range 2 {
				f.post(holdPath, body, from(here))
			}
		}
		dana := f.got(f.asks(first, "Dana", from(here)), first, "Dana")
		later := noon.Add(20 * time.Minute)
		f.setClock(later)
		f.asks(first, "Sam", from(here))   // which is taken
		f.asks(second, "Dana", from(here)) // who has a hold
		many(second, "Kim")
		f.want(f.post(holdPath, person(first, "Dana").with("fix", dana.Fix), from(here)), visitor.StateTooMany, nil)
		f.got(f.asks(second, "Kim", from(there, here)), second, "Kim")
		f.setClock(noon.Add(store.RequestWindow - time.Second))
		many(third, "Lee")
		f.setClock(noon.Add(store.RequestWindow + time.Second))
		f.got(f.asks(third, "Lee", from(here)), third, "Lee")
		f.google.fail(noAnswer) // which a request that the limit stops never meets
		many(fourth, "Pat")
	})
}

// R-RFTO-X8AX
func TestARequestEndsOldCounts(t *testing.T) {
	bubble(t, func(t *testing.T) {
		// The engine was not started, so nothing but a request can remove a count.
		f := newFixture(t, func(s *settings.Settings) { s.RequestsPerHour = 1 })
		first, second, third := january(4), january(5), january(6)
		f.open(first, second, third)
		f.got(f.asks(first, "Dana", from(here)), first, "Dana")
		f.want(f.asks(second, "Sam", from(here)), visitor.StateTooMany, nil)
		f.setClock(noon.Add(store.RequestWindow))
		f.got(f.asks(second, "Kim", from(there)), second, "Kim")
		f.setClock(noon) // where a count still kept would stop him again
		f.got(f.asks(third, "Sam", from(here)), third, "Sam")
	})
}

// R-1NYV-5EDH R-AEO6-L52I
func TestARequestPastTheDaysEmailsIsNotCounted(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t, func(s *settings.Settings) { s.RequestsPerHour, s.EmailsPerDay = 1, 1 }).start()
		first, second := january(4), january(5)
		f.open(first, second)
		f.got(f.asks(first, "Dana", from(there)), first, "Dana")
		f.setClock(noon.Add(store.EmailWindow - time.Minute))
		f.want(f.asks(second, "Sam", from(here)), visitor.StateTooMany, nil)
		f.setClock(noon.Add(store.EmailWindow + time.Second))
		f.got(f.asks(second, "Sam", from(here)), second, "Sam")
	})
}

// R-IR6F-NGJD R-NPVW-RNKG
func TestStandingHolds(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t, func(s *settings.Settings) { s.MaxHolds = 2 }).start()
		first, second, third, fourth := january(4), january(5), january(6), january(7)
		f.open(first, second, third, fourth)
		many := func(start time.Time) {
			t.Helper()
			f.want(f.asks(start, "Pat"), visitor.StateTooMany, nil)
		}
		dana := f.got(f.asks(first, "Dana", from(here)), first, "Dana")
		sam := f.got(f.asks(second, "Sam", from(there)), second, "Sam")
		many(third)
		dana = f.got(f.post(holdPath, person(first, "Dana").with("fix", dana.Fix)), first, "Dana")
		many(third)
		f.want(f.post(confirmPath, secret(dana.Link)), visitor.StateScheduled, stands(dana))
		f.got(f.asks(third, "Kim"), third, "Kim")
		many(fourth)
		f.want(f.post(cancelPath, secret(sam.Link)), visitor.StateCancelled, ended(sam))
		f.got(f.asks(second, "Lee"), second, "Lee")
		many(fourth)
		f.setClock(noon.Add(store.HoldFor))
		f.got(f.asks(fourth, "Pat"), fourth, "Pat")
	})
}

// R-AEO6-L52I R-NPVW-RNKG
func TestEmailsPerDay(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t, func(s *settings.Settings) { s.EmailsPerDay = 5 }).start()
		first, second, third := january(4), january(5), january(6)
		f.open(first, second, third)
		// sends fails unless a call has that many emails sent.
		sends := func(want int, call func()) {
			t.Helper()
			synctest.Wait()
			before := f.google.emails()
			call()
			synctest.Wait()
			if got := f.google.emails() - before; got != want {
				t.Fatalf("%d emails were sent, want %d", got, want)
			}
		}
		many := func(names ...string) {
			t.Helper()
			for _, name := range names {
				sends(0, func() { f.want(f.asks(third, name), visitor.StateTooMany, nil) })
			}
		}
		sends(1, func() { f.asks(first, "Sam") })
		sam := f.on(first)
		// The visitor's scheduled email and the owner's count for nothing.
		sends(2, func() { f.want(f.post(confirmPath, secret(sam.Link)), visitor.StateScheduled, stands(sam)) })
		for range 2 {
			sends(1, func() { f.want(f.asks(third, "Sam"), visitor.StateAlreadyBooked, nil) })
		}
		sends(1, func() { f.asks(second, "Dana") })
		dana := f.on(second)
		sends(1, func() { f.want(f.asks(third, "Dana"), visitor.StateCheckEmail, data{"email": dana.Email, "fix": ""}) })
		many("Kim", "Dana", "Sam")
		sends(0, func() {
			f.want(f.post(holdPath, person(second, "Dana").with("fix", dana.Fix)), visitor.StateTooMany, nil)
		})

		sends(2, func() { f.want(f.post(confirmPath, secret(dana.Link)), visitor.StateScheduled, stands(dana)) })
		sends(2, func() {
			if _, err := f.engine.CancelCall(t.Context(), dana.ID); err != nil {
				t.Fatal(err)
			}
		})
	})
}
