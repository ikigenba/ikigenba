package visitor_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const inDenver = calendarPath + "?zone=America%2FDenver"

// noSecrets are texts that name no booking. The last could be a secret.
var noSecrets = []string{"", "none", strings.Repeat("a", 4000), strings.Repeat("a", 26)}

// file asks for the calendar file of a link.
func (f *fixture) file(link string) *httptest.ResponseRecorder {
	return f.get(filePath + "?k=" + url.QueryEscape(link))
}

// wantRedirect fails unless w sends the browser to a page of the site.
func (f *fixture) wantRedirect(w *httptest.ResponseRecorder, location string) {
	f.t.Helper()
	if got := w.Header().Values("Location"); w.Code != http.StatusFound || !slices.Equal(got, []string{location}) {
		f.t.Fatalf("answered %d to %q, want %q", w.Code, got, location)
	}
}

// whole is an answer with everything in it, its Date aside.
func whole(w *httptest.ResponseRecorder) string {
	w.Header().Del("Date")
	return spelled([]any{w.Code, w.Header(), w.Body.String()})
}

// R-YS2C-8EGR
func TestNobodyIsKnown(t *testing.T) {
	bubble(t, func(t *testing.T) {
		// Each visit is over a store of its own whose secrets are the same, so the
		// answers are the same whole.
		visit := func(who func(b store.Booking) []edit) []string {
			f := newFixture(t).start()
			f.handler = f.everything()
			f.open(january(5), january(6))
			dana := f.hold(january(4), "Dana")
			edits := who(dana)
			var answers []string
			ask := func(w *httptest.ResponseRecorder) {
				t.Helper()
				if got := w.Header().Values("Set-Cookie"); len(got) != 0 {
					t.Errorf("Set-Cookie %q", got)
				}
				answers = append(answers, whole(w))
			}
			ask(f.get(inDenver, edits...))
			ask(f.post(detailsPath, data{"time": when.ID(january(5)), "zone": denver}, edits...))
			ask(f.post(detailsPath, data{"time": when.ID(january(4)), "zone": denver}, edits...))
			ask(f.post(holdPath, person(january(5), "Sam"), edits...))
			sam := f.on(january(5))
			for _, path := range []string{bookingPath, confirmPath} {
				ask(f.post(path, secret(sam.Link), edits...))
			}
			ask(f.get(filePath+"?k="+sam.Link, edits...))
			ask(f.post(cancelPath, secret(sam.Link), edits...))
			ask(f.get(filePath+"?k="+sam.Link, edits...))
			visits := len(answers)

			// The rest of the scheduler knows its owner, and sets no cookie either.
			for _, path := range []string{"/", "/details", "/confirm", "/cancel", "/video-call.ics", "/owner", "/owner/times", "/owner/cancel", "/owner/move", "/owner/length", "/assets/scheduler.css", "/nothing", "/mcp"} {
				ask(f.get(path, edits...))
				ask(f.do(http.MethodPost, path, "{}", edits...))
			}
			kim := f.schedule(january(11), "Kim")
			as := append(slices.Clone(edits), header("Content-Type", "application/x-www-form-urlencoded"))
			ask(f.do(http.MethodPost, "/owner/move?call="+kim.ID, "date=2027-01-11&hour=11", as...))
			ask(f.do(http.MethodPost, "/owner/length?call="+kim.ID, "minutes=90", as...))
			want := store.Booking{Start: kim.Start, Minutes: 60}
			if len(edits) > 0 { // the owner, who alone changes it
				want = store.Booking{Start: kim.Start.Add(2 * time.Hour), Minutes: 90}
			}
			if got := f.booking(kim.ID); !got.Start.Equal(want.Start) || got.Minutes != want.Minutes {
				t.Errorf("the call is at %s for %d minutes, want %s for %d", got.Start, got.Minutes, want.Start, want.Minutes)
			}
			return answers[:visits]
		}
		guest := visit(func(store.Booking) []edit { return nil })
		owner := visit(func(b store.Booking) []edit {
			return []edit{
				header("X-User-Id", "owner id"), header("X-User-Email", "owen@example.com"), header("Authorization", "Bearer made-up"),
				header("Cookie", "hold="+b.Fix), header("X-Forwarded-Proto", "https"),
			}
		})
		if !slices.Equal(guest, owner) {
			t.Errorf("a guest is answered\n%s\nand the owner\n%s", strings.Join(guest, "\n"), strings.Join(owner, "\n"))
		}
	})
}

// R-Y8Z4-SFF9
func TestAskingChangesNothing(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t, func(s *settings.Settings) { s.RequestsPerHour, s.EmailsPerDay = 1, 4 })
		held, scheduled, gone := f.hold(january(4), "Dana"), f.schedule(january(5), "Sam"), f.cancelled(january(6), "Lee")
		f.open(january(7))
		f.start() // which sends every email there is

		contacts, records := f.google.count(), f.records()
		for range 2 {
			f.get(inDenver)
			for _, b := range []store.Booking{held, scheduled, gone} {
				for _, s := range []string{b.Link, b.Fix} {
					f.file(s)
					f.post(bookingPath, secret(s))
					for _, start := range []time.Time{b.Start, january(7), january(8)} {
						f.post(detailsPath, data{"time": when.ID(start), "zone": tokyo, "fix": s})
					}
				}
			}
		}
		synctest.Wait()
		if got := f.google.count(); got != contacts {
			t.Errorf("%d requests were sent to Google", got-contacts)
		}
		if _, _, waiting, err := f.store.TakeMail(t.Context(), nil); err != nil || waiting {
			t.Errorf("an email waits: %v %v", waiting, err)
		}
		f.unchanged(records, "asking")
		if after := f.booking(gone.ID); after != gone {
			t.Errorf("the cancelled booking went from %+v to %+v", gone, after)
		}
		// Nothing counted: the one request and the one email left are there.
		f.got(f.asks(january(7), "Pat"), january(7), "Pat")
	})
}

// R-NJSE-USUZ
func TestFailuresOnThisSide(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		b, open := f.hold(january(4), "Dana"), january(5)
		f.open(open)
		wrong := func(w *httptest.ResponseRecorder) {
			t.Helper()
			f.want(w, visitor.StateWentWrong, nil)
		}

		f.db.SetFailing(true)
		wrong(f.get(calendarPath))
		wrong(f.post(detailsPath, data{"time": when.ID(open)}))
		wrong(f.asks(open, "Kim"))
		for _, path := range []string{bookingPath, confirmPath, cancelPath} {
			wrong(f.post(path, secret(b.Link)))
		}
		f.db.SetFailing(false)

		hour := january(6)
		for name, rig := range map[string]func(g *fakeGoogle){
			"Google refuses the scheduler":   func(g *fakeGoogle) { g.failing = http.StatusForbidden },
			"Google does not answer":         func(g *fakeGoogle) { g.failing = noAnswer },
			"the calendar refuses":           func(g *fakeGoogle) { g.uncalendar = http.StatusForbidden },
			"the calendar refuses the event": func(g *fakeGoogle) { g.uncalendar = http.StatusBadRequest },
			"the calendar fails":             func(g *fakeGoogle) { g.uncalendar = http.StatusInternalServerError },
			"the calendar does not answer":   func(g *fakeGoogle) { g.uncalendar = noAnswer },
			"no Meet link is made":           func(g *fakeGoogle) { g.linkless = true },
			"Gmail refuses the scheduler":    func(g *fakeGoogle) { g.unmailed = http.StatusForbidden },
			"Gmail refuses the email":        func(g *fakeGoogle) { g.unmailed = http.StatusBadRequest },
		} {
			hour = hour.Add(time.Hour)
			b := f.hold(hour, "Visitor"+hour.Format("15"))
			f.google.rig(rig)
			wrong(f.post(confirmPath, secret(b.Link)))
			if got := f.booking(b.ID).State; got != store.Held {
				t.Errorf("%s, and the booking is %s", name, got)
			}
			f.google.rig(func(g *fakeGoogle) { g.failing, g.uncalendar, g.unmailed, g.linkless = 0, 0, 0, false })
			f.want(f.post(confirmPath, secret(b.Link)), visitor.StateScheduled, stands(b))
		}
	})
}

// R-BVQ3-5FT5
func TestCalendar(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		full := func() {
			t.Helper()
			f.want(f.get(inDenver), visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
		}
		full()             // since none was opened
		late := january(8) // a Saturday's in Tokyo
		f.open(noon.Add(-time.Hour), at(2026, time.December, 29, 9), january(4), january(5), late)
		f.hold(january(5), "Dana")
		for _, status := range []int{0, noAnswer} {
			f.google.fail(status)
			shown := func(zone string) data {
				return calendar(zone, workdays, firstWeek, slots{"January 4": {free(january(4), zone)}, "January 8": {free(late, zone)}})
			}
			f.want(f.get(inDenver), visitor.StateCalendar, shown(denver))
			f.want(f.get(calendarPath+"?zone="+tokyo), visitor.StateCalendar, calendar(tokyo, append(slices.Clone(workdays), "Saturday"),
				[][]string{append(slices.Clone(firstWeek[0]), "January 9")}, slots{"January 5": {free(january(4), tokyo)}, "January 9": {free(late, tokyo)}}))
			for _, query := range []string{"", "?zone=", "?zone=Nowhere%2FAt_All"} {
				f.want(f.get(calendarPath+query), visitor.StateCalendar, shown(chicago))
			}
		}
		f.hold(january(4), "Sam")
		f.hold(late, "Lee")
		full()
	})
}

// R-NNG4-0432
func TestTakenAnswer(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		first, second, third := january(4), january(5), january(12)
		f.open(first, second, third)
		gone := f.hold(january(6), "Lee").Start
		// both asks the two calls that can answer it about that hour.
		both := func(zone, state string, month data) {
			t.Helper()
			body := person(gone, "Dana").with("zone", zone)
			f.want(f.post(holdPath, body), state, month)
			f.want(f.post(detailsPath, data{"time": body["time"], "zone": zone}), state, month)
			if state == visitor.StateCalendarFull {
				f.want(f.get(calendarPath+"?zone="+url.QueryEscape(zone)), state, month)
			} else {
				f.want(f.get(calendarPath+"?zone="+url.QueryEscape(zone)), visitor.StateCalendar, month)
			}
		}
		weeks := [][]string{firstWeek[0], {"January 11", "January 12", "January 13", "January 14", "January 15"}}
		both(denver, visitor.StateCalendarTaken, calendar(denver, workdays, weeks, slots{
			"January 4": {free(first, denver)}, "January 5": {free(second, denver)}, "January 12": {free(third, denver)},
		}))
		both(tokyo, visitor.StateCalendarTaken, calendar(tokyo, workdays, weeks, slots{
			"January 5": {free(first, tokyo)}, "January 6": {free(second, tokyo)}, "January 13": {free(third, tokyo)},
		}))
		f.hold(first, "Sam")
		f.hold(third, "Pat")
		both(denver, visitor.StateCalendarTaken, calendar(denver, workdays, firstWeek, slots{"January 5": {free(second, denver)}}))
		f.hold(second, "Ann")
		both(denver, visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
	})
}

// details asks whether an hour can still be had, in Denver.
func (f *fixture) details(start time.Time, fix string) *httptest.ResponseRecorder {
	return f.post(detailsPath, data{"time": when.ID(start), "zone": denver, "fix": fix})
}

// form fails unless an hour is answered with the form, whatever it holds.
func (f *fixture) form(start time.Time, fix string) {
	f.t.Helper()
	w := f.details(start, fix)
	var answer struct{ State string }
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || w.Code != http.StatusOK || answer.State != visitor.StateDetails {
		f.t.Errorf("%s is answered %d %s", when.ID(start), w.Code, w.Body)
	}
}

// R-BWXZ-J7JU
func TestDetailsOfAnHour(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		expired := f.hold(january(13), "Eve")
		if _, err := f.store.Close(t.Context(), []time.Time{expired.Start}); err != nil {
			t.Fatal(err)
		}
		f.setClock(expired.HoldEnds)
		// The closed hour is right before an open one.
		closed, free1, free2 := january(4), january(4).Add(time.Hour), january(5)
		past, soon := noon.Add(-time.Hour), at(2026, time.December, 29, 9)
		f.open(closed, free1, free2, past, soon)
		if _, err := f.store.Close(t.Context(), []time.Time{closed}); err != nil {
			t.Fatal(err)
		}
		held, other, called := f.hold(january(6), "Dana"), f.hold(january(7), "Lee"), f.longer(f.schedule(january(8), "Sam"))
		gone := f.cancelled(january(6).Add(time.Hour), "Kim") // whose hour is open again
		passed := f.cancelled(january(7).Add(time.Hour), "Ann")
		f.hold(passed.Start, "Pat")
		month := calendar(denver, workdays, firstWeek, slots{
			"January 4": {free(free1, denver)}, "January 5": {free(free2, denver)}, "January 6": {free(gone.Start, denver)},
		})
		for _, b := range []store.Booking{{Fix: "none"}, {}, expired, held, other, called, gone, passed} {
			for _, start := range []time.Time{free1, free2, gone.Start} {
				f.form(start, b.Fix)
			}
			for _, start := range []time.Time{january(11), closed, past, soon, expired.Start, held.Start, other.Start, called.Start, called.Start.Add(time.Hour), passed.Start} {
				if (b == held || b == other) && start.Equal(b.Start) {
					f.form(start, b.Fix)
					continue
				}
				f.want(f.details(start, b.Fix), visitor.StateCalendarTaken, month)
			}
		}
	})
}

// R-BWXZ-J7JU
func TestDetailsOfACorrectedHoldsHour(t *testing.T) {
	// Once its hold is gone, the hour is Open in the first case alone.
	for name, change := range map[string]func(f *fixture, start time.Time){
		"open but for the hold": func(*fixture, time.Time) {},
		"closed": func(f *fixture, start time.Time) {
			if _, err := f.store.Close(f.t.Context(), []time.Time{start}); err != nil {
				f.t.Fatal(err)
			}
		},
		"too near": func(f *fixture, _ time.Time) { f.setClock(at(2027, time.January, 3, 0)) },
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				f := newFixture(t).start()
				f.setClock(at(2027, time.January, 2, 23))
				b := f.hold(january(4), "Dana")
				change(f, b.Start)
				f.form(b.Start, b.Fix)
			})
		})
	}
}

// R-KX3T-AUR3
func TestDetailsMembers(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t)
		open := january(4)
		f.open(open, january(5))
		bare, err := f.store.Hold(t.Context(), store.Request{Start: january(5), Name: "Ann", Email: "ann@example.com", Zone: denver})
		if err != nil {
			t.Fatal(err)
		}
		dana, gone, called := f.hold(january(6), "Dana"), f.cancelled(january(7), "Kim"), f.schedule(january(8), "Sam")
		f.start()
		for _, b := range []store.Booking{bare, dana} {
			f.want(f.details(open, b.Fix), visitor.StateDetails, formOf(b))
			f.want(f.details(b.Start, b.Fix), visitor.StateDetails, formOf(b))
		}
		empty := func(fixes ...string) {
			t.Helper()
			for _, fix := range fixes {
				f.want(f.details(open, fix), visitor.StateDetails, form("", "", "", "", ""))
			}
		}
		empty("", "none", gone.Fix, called.Fix)
		f.setClock(dana.HoldEnds)
		empty(dana.Fix)
	})
}

// R-Q3QT-MMST
func TestSecretsStandApart(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		expired := f.hold(january(4), "Eve")
		f.setClock(expired.HoldEnds)
		expired = f.booking(expired.ID)
		held, called := f.hold(january(5), "Dana"), f.schedule(january(6), "Sam")
		cancelled, taken := f.cancelled(january(7), "Kim"), f.taken(january(8), "Lee")

		visitors := 0
		apart := func(b store.Booking) {
			t.Helper()
			open, name := january(18).Add(time.Duration(visitors)*time.Hour), fmt.Sprint("Pat", visitors)
			visitors++
			f.open(open)
			details := func(start time.Time, fix string) *httptest.ResponseRecorder {
				return f.post(detailsPath, data{"time": when.ID(start), "zone": denver, "fix": fix})
			}
			f.want(details(open, b.Link), visitor.StateDetails, form("", "", "", "", ""))
			if got, want := whole(details(b.Start, b.Link)), whole(details(b.Start, "")); got != want {
				t.Errorf("at its own hour the link of %s is answered %s, want %s", b.Name, got, want)
			}
			f.got(f.post(holdPath, person(open, name).with("fix", b.Link)), open, name)
			for _, path := range []string{bookingPath, confirmPath, cancelPath} {
				f.want(f.post(path, secret(b.Fix)), visitor.StateNotFound, nil)
			}
			f.wantRedirect(f.file(b.Fix), urls.SiteEntry(siteURL, b.Fix))
			if got := f.booking(b.ID); got != b {
				t.Errorf("the booking of %s went from %+v to %+v", b.Name, b, got)
			}
		}
		for _, b := range []store.Booking{held, called, expired, cancelled, taken} {
			apart(b)
		}
		for _, now := range []time.Time{called.Start, called.Start.Add(time.Hour)} { // under way, and over
			f.setClock(now)
			apart(called)
		}
	})
}

// R-Z5H8-FVME
func TestWhatNamesNothing(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		b := f.hold(january(4), "Dana")
		for _, id := range []string{"", "tomorrow", "2027-01-04T09:00:00-06:00"} {
			f.want(f.post(detailsPath, data{"time": id, "zone": denver, "fix": b.Fix}), visitor.StateNotFound, nil)
			f.want(f.post(holdPath, person(january(5), "Sam").with("time", id)), visitor.StateNotFound, nil)
		}
		for _, link := range append(noSecrets, b.ID) {
			f.want(f.post(confirmPath, secret(link)), visitor.StateNotFound, nil)
			f.want(f.post(cancelPath, secret(link)), visitor.StateNotFound, nil)
		}
	})
}

// R-BY5V-WZAJ
func TestBooking(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		b, called, long := f.hold(january(4), "Dana"), f.schedule(january(5), "Sam"), f.longer(f.schedule(january(8), "Ann"))
		cancelled, taken := f.cancelled(january(6), "Kim"), f.taken(january(7), "Lee")
		ask := func(b store.Booking, state string, members data) {
			t.Helper()
			if got := visitor.State(f.booking(b.ID), f.now()); got != state {
				t.Errorf("the booking of %s is %s, want %s", b.Name, got, state)
			}
			f.want(f.post(bookingPath, secret(b.Link)), state, members)
		}
		for _, status := range []int{0, noAnswer} {
			f.google.fail(status)
			ask(b, visitor.StateHeld, stands(b))
			ask(called, visitor.StateScheduled, stands(called))
			ask(long, visitor.StateScheduled, stands(long))
			ask(cancelled, visitor.StateCancelled, ended(cancelled))
			ask(taken, visitor.StateTimeTaken, ended(taken))
		}
		for _, link := range append(noSecrets, b.ID) {
			f.want(f.post(bookingPath, secret(link)), visitor.StateNotFound, nil)
		}
		f.setClock(called.Start)
		ask(called, visitor.StateUnderWay, stands(called))
		f.setClock(long.Start.Add(time.Hour))
		ask(long, visitor.StateUnderWay, stands(long))
		f.setClock(called.Start.AddDate(3, 0, 0))
		ask(b, visitor.StateExpired, ended(b))
		ask(called, visitor.StateCallOver, ended(called))
		ask(cancelled, visitor.StateCancelled, ended(cancelled))
	})
}

// asIs fails unless a call answers a booking the state it has and changes
// nothing of it.
func (f *fixture) asIs(path string, b store.Booking, state string, members data) {
	f.t.Helper()
	before := f.booking(b.ID)
	f.want(f.post(path, secret(b.Link)), state, members)
	if after := f.booking(b.ID); after != before {
		f.t.Errorf("the booking went from %+v to %+v", before, after)
	}
}

// R-NTJL-WYSJ
func TestConfirm(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		b, expired, unanswered := f.hold(january(4), "Dana"), f.hold(january(5), "Lee"), f.hold(january(6), "Sam")
		f.google.add("dentist", b.Start, b.Start.Add(time.Hour)) // which is in nobody's way
		confirm := func(b store.Booking) {
			t.Helper()
			f.want(f.post(confirmPath, secret(b.Link)), visitor.StateScheduled, stands(b))
			if got := f.booking(b.ID).State; got != store.Scheduled {
				t.Errorf("the hold of %s is %s", b.Name, got)
			}
			f.asIs(confirmPath, b, visitor.StateScheduled, stands(b))
		}
		confirm(b)
		f.google.rig(func(g *fakeGoogle) { g.unmailed = noAnswer }) // which may have taken the email
		confirm(unanswered)
		f.google.rig(func(g *fakeGoogle) { g.unmailed = 0 })

		cancelled, taken := f.cancelled(january(7), "Kim"), f.taken(january(8), "Ann")
		f.asIs(confirmPath, cancelled, visitor.StateCancelled, ended(cancelled))
		f.asIs(confirmPath, taken, visitor.StateTimeTaken, ended(taken))
		f.setClock(expired.HoldEnds)
		f.asIs(confirmPath, expired, visitor.StateExpired, ended(expired))
		f.setClock(b.Start)
		f.asIs(confirmPath, b, visitor.StateUnderWay, stands(b))
		f.setClock(b.End())
		f.asIs(confirmPath, b, visitor.StateCallOver, ended(b))
	})
}

// confirming begins a Confirm that Google has yet to answer. It returns a
// function that has Google answer and returns what the visitor then hears.
func (f *fixture) confirming(b store.Booking) (answer func() *httptest.ResponseRecorder) {
	f.t.Helper()
	held, asked := make(chan struct{}), make(chan struct{}, 1)
	f.google.rig(func(g *fakeGoogle) { g.held, g.asked = held, asked })
	told := make(chan *httptest.ResponseRecorder, 1)
	go func() { told <- f.post(confirmPath, secret(b.Link)) }()
	<-asked
	return func() *httptest.ResponseRecorder {
		f.google.rig(func(g *fakeGoogle) { g.held = nil })
		close(held)
		return <-told
	}
}

// corrections returns the bookings the trail tells were cancelled by a correction.
func (f *fixture) corrections() []string {
	f.t.Helper()
	if err := f.trail.Flush(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
	var ids []string
	for _, e := range f.sink.Events() {
		if e.Name == trail.BookingCancelled && e.Attrs["by"] == "correction" {
			ids = append(ids, fmt.Sprint(e.Attrs["booking"]))
		}
	}
	return ids
}

// R-4YLV-B7N0
func TestAHoldThatEndsDuringItsCorrection(t *testing.T) {
	// The hold ends, or the store begins to fail, as the correction reads the
	// clock for the nth time, 0 for never, so that every moment in it has its turn.
	// Nothing else runs.
	correct := func(ends, fails int64) (readings int64, state string, replaced bool) {
		bubble(t, func(t *testing.T) {
			f := newFixture(t)
			old := f.hold(january(4), "Dana")
			reading := func() {
				switch readings++; readings {
				case ends:
					f.ahead.Add(int64(store.HoldFor))
				case fails:
					f.db.SetFailing(true)
				}
			}
			f.reading.Store(&reading)
			f.post(holdPath, person(old.Start, "Dora").with("fix", old.Fix))
			f.reading.Store(nil)
			f.db.SetFailing(false)
			state = f.booking(old.ID).State
			for _, hour := range f.records() {
				replaced = replaced || hour.Booking != nil && hour.Booking.ID != old.ID
			}
			got, want := f.corrections(), []string(nil)
			if state == store.Cancelled {
				want = []string{old.ID}
			}
			// Cancelled just before it would have ended, it can go unrecorded when
			// the store then fails to tell which it was.
			unsure := state == store.Cancelled && ends > 0 && fails > 0
			if !slices.Equal(got, want) && !unsure {
				t.Errorf("ending at reading %d, the store failing at %d, the hold is %s and the trail tells of %q", ends, fails, state, got)
			}
		})
		return readings, state, replaced
	}
	all, state, _ := correct(0, 0)
	if state != store.Cancelled {
		t.Fatalf("a hold corrected in its time is %s", state)
	}
	var ended, endedUnread bool // whether its hour was given anew after it had ended by itself
	for ends := range all + 1 {
		for fails := range all + 1 {
			if fails != 0 && fails <= ends {
				continue
			}
			_, state, replaced := correct(ends, fails)
			ended = ended || fails == 0 && replaced && state == store.Expired
			endedUnread = endedUnread || fails != 0 && replaced && state == store.Expired
		}
	}
	if !ended || !endedUnread {
		t.Errorf("no correction found its hold ended: %v, %v", ended, endedUnread)
	}
}

// R-4YLV-B7N0
func TestTwoCorrectionsOfOneHold(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		dana := f.hold(january(4), "Dana")
		call := f.longer(f.schedule(january(8), "Sam"))
		hours := []time.Time{call.Start, call.Start.Add(time.Hour)}
		f.open(hours...)

		// Both wait for what becomes of the hours the call is moved from.
		held, asked := make(chan struct{}), make(chan struct{}, 1)
		f.google.rig(func(g *fakeGoogle) { g.held, g.asked = held, asked })
		moved := make(chan error, 1)
		go func() {
			_, err := f.engine.Move(t.Context(), call.ID, call.Start.Add(4*time.Hour))
			moved <- err
		}()
		<-asked
		for i, name := range []string{"Dora", "Dina"} {
			go f.post(holdPath, person(hours[i], name).with("fix", dana.Fix))
		}
		synctest.Wait()
		if state := f.booking(dana.ID).State; state != store.Held {
			t.Fatalf("before the move is answered the hold is %s", state)
		}
		close(held)
		if err := <-moved; err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for i, name := range []string{"Dora", "Dina"} {
			if got := f.on(hours[i]); got.Name != name || got.State != store.Held {
				t.Errorf("%s has no hold: %+v", name, got)
			}
		}
		if got := f.corrections(); !slices.Equal(got, []string{dana.ID}) {
			t.Errorf("the trail tells that corrections cancelled %q, want %q once", got, dana.ID)
		}
	})
}

// R-NTJL-WYSJ R-RELS-JGK8
func TestABookingThatEndsDuringItsConfirm(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t, func(s *settings.Settings) { s.NoticeDays = 0 }).start()
		cancelled := f.hold(january(4), "Dana")
		answer := f.confirming(cancelled)
		f.want(f.post(cancelPath, secret(cancelled.Link)), visitor.StateCancelled, ended(cancelled))
		f.want(answer(), visitor.StateCancelled, ended(cancelled))

		f.setClock(january(5).Add(-time.Minute))
		late := f.hold(january(5), "Sam")
		answer = f.confirming(late)
		f.setClock(late.Start)
		if got := f.booking(late.ID).State; got != store.Expired {
			t.Errorf("once its hour starts the hold is %s", got)
		}
		f.want(answer(), visitor.StateExpired, ended(late))
	})
}

// R-RELS-JGK8
func TestAHoldStandsDuringItsConfirm(t *testing.T) {
	for name, c := range map[string]struct {
		unmailed int
		state    string
		then     string
	}{
		"that schedules it": {0, visitor.StateScheduled, store.Scheduled},
		"that goes wrong":   {http.StatusBadRequest, visitor.StateWentWrong, store.Expired},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T) {
				f := newFixture(t).start()
				b := f.hold(january(4), "Dana")
				f.google.rig(func(g *fakeGoogle) { g.unmailed = c.unmailed })
				f.setClock(b.HoldEnds.Add(-time.Second))
				answer := f.confirming(b)
				f.setClock(b.HoldEnds.Add(time.Second))
				if got := f.on(b.Start); got.ID != b.ID || got.State != store.Held {
					t.Errorf("past its end the hold is %+v", got)
				}
				members := stands(b)
				if c.state == visitor.StateWentWrong {
					members = nil
				}
				f.want(answer(), c.state, members)
				if got := f.booking(b.ID).State; got != c.then {
					t.Errorf("once that is answered the booking is %s, want %s", got, c.then)
				}
				for _, hour := range f.records() {
					if (hour.Booking != nil) != (c.then == store.Scheduled) {
						t.Errorf("then the hour is %+v", hour)
					}
				}
			})
		})
	}
}

// R-Z94X-L6UH
func TestCancel(t *testing.T) {
	bubble(t, func(t *testing.T) {
		for _, status := range []int{0, noAnswer} {
			f := newFixture(t).start()
			b, called, taken := f.hold(january(4), "Dana"), f.schedule(january(5), "Sam"), f.taken(january(6), "Kim")
			late, over := f.hold(january(7), "Lee"), f.schedule(january(7).Add(time.Hour), "Pat")
			f.google.fail(status)
			for _, x := range []store.Booking{b, called} {
				f.want(f.post(cancelPath, secret(x.Link)), visitor.StateCancelled, ended(x))
				if got := f.booking(x.ID).State; got != store.Cancelled {
					t.Errorf("the booking of %s is %s", x.Name, got)
				}
				synctest.Wait() // until the event of a call is off, if Google answers, and its mark
				f.asIs(cancelPath, x, visitor.StateCancelled, ended(x))
			}
			f.asIs(cancelPath, taken, visitor.StateTimeTaken, ended(taken))
			f.setClock(over.Start)
			f.asIs(cancelPath, late, visitor.StateExpired, ended(late))
			f.asIs(cancelPath, over, visitor.StateUnderWay, stands(over))
			f.setClock(over.Start.Add(time.Hour))
			f.asIs(cancelPath, over, visitor.StateCallOver, ended(over))
		}
	})
}

// R-0SFL-H81C R-ZACT-YYL6
func TestCalendarFile(t *testing.T) {
	bubble(t, func(t *testing.T) {
		f := newFixture(t).start()
		called, held := f.longer(f.schedule(january(4), "Dana")), f.hold(january(5), "Sam")
		cancelled, taken := f.cancelled(january(6), "Kim"), f.taken(january(7), "Lee")
		unknown := strings.Repeat("a", 26)
		page := func(bookings ...store.Booking) {
			t.Helper()
			for _, b := range bookings {
				f.wantRedirect(f.file(b.Link), urls.SiteEntry(siteURL, b.Link))
			}
		}
		noSecret := func() {
			t.Helper()
			for _, k := range []string{"", "none", called.Link + "a", strings.ToUpper(called.Link), strings.Repeat("a", 4000)} {
				f.wantRedirect(f.file(k), urls.SiteEntry(siteURL, ""))
			}
		}

		for _, now := range []time.Time{noon.UTC(), called.Start, called.Start.Add(time.Hour)} {
			f.setClock(now)
			w := f.file(called.Link)
			if want := entry.File(mails.Entry(f.settings, called), now); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), want) {
				t.Errorf("answered %d %q, want %q", w.Code, w.Body, want)
			}
			if got := w.Header().Values("Content-Type"); !slices.Equal(got, []string{"text/calendar; charset=utf-8"}) {
				t.Errorf("Content-Type %q", got)
			}
			if got := w.Header().Values("Content-Disposition"); len(got) != 0 {
				t.Errorf("Content-Disposition %q", got)
			}
			if now.Before(called.Start) {
				page(held, cancelled, taken)
			}
		}
		f.setClock(called.End())
		page(called, held) // which are over and expired
		f.wantRedirect(f.file(unknown), urls.SiteEntry(siteURL, unknown))
		noSecret()

		f.db.SetFailing(true)
		for _, k := range []string{called.Link, unknown} {
			w := f.file(k)
			f.wantRedirect(w, urls.SiteFailed(siteURL))
			if strings.Contains(whole(w), k) {
				t.Errorf("the answer holds the link: %s", whole(w))
			}
		}
		noSecret()
	})
}
