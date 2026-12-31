package visitor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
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

// taken makes a hold whose hour the owner's calendar has taken.
func (f *fixture) taken(start time.Time, name string) store.Booking {
	f.t.Helper()
	b, err := f.store.MarkTaken(context.Background(), f.hold(start, name).ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

// cancelled makes a hold that was given up.
func (f *fixture) cancelled(start time.Time, name string) store.Booking {
	f.t.Helper()
	b := f.hold(start, name)
	f.cancel(b)
	return f.booking(b.ID)
}

// whole is an answer with everything in it, its Date aside.
func whole(w *httptest.ResponseRecorder) string {
	w.Header().Del("Date")
	return spelled([]any{w.Code, w.Header(), w.Body.String()})
}

// R-YS2C-8EGR
func TestNobodyIsKnown(t *testing.T) {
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
		for _, path := range []string{"/", "/details", "/confirm", "/cancel", "/video-call.ics", "/owner", "/owner/times", "/owner/cancel", "/assets/scheduler.css", "/nothing", "/mcp"} {
			ask(f.get(path, edits...))
			ask(f.do(http.MethodPost, path, "{}", edits...))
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
}

// R-Y8Z4-SFF9
func TestAskingChangesNothing(t *testing.T) {
	f := newFixture(t, func(s *settings.Settings) { s.RequestsPerHour, s.EmailsPerDay = 1, 4 })
	held, scheduled, gone := f.hold(january(4), "Dana"), f.schedule(january(5), "Sam"), f.cancelled(january(6), "Lee")
	f.open(january(7))
	f.start() // whose errands send every email there is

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
	if got := f.google.count(); got != contacts {
		t.Errorf("%d requests were sent to Google", got-contacts)
	}
	if _, queued, err := f.store.NextMail(context.Background()); err != nil || queued {
		t.Errorf("an email was queued: %v %v", queued, err)
	}
	f.unchanged(records, "asking")
	if after := f.booking(gone.ID); after != gone {
		t.Errorf("the cancelled booking went from %+v to %+v", gone, after)
	}
	// Nothing counted: the one request and the one email left are there.
	f.got(f.asks(january(7), "Pat"), january(7), "Pat")
}

// R-KR0B-E01M
func TestFailuresOnThisSide(t *testing.T) {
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

	for _, status := range []int{http.StatusForbidden, noAnswer} {
		f.google.fail(status)
		wrong(f.asks(open, "Kim"))
		wrong(f.post(confirmPath, secret(b.Link)))
	}
	f.google.fail(0)
	f.google.rig(func(g *fakeGoogle) { g.linkless = true })
	wrong(f.post(confirmPath, secret(b.Link)))
	f.google.rig(func(g *fakeGoogle) { g.linkless = false })
	for _, status := range []int{http.StatusForbidden, http.StatusBadRequest} {
		f.google.rig(func(g *fakeGoogle) { g.unmailed = status })
		wrong(f.post(confirmPath, secret(b.Link)))
	}

	// The email of the hold is still to be sent when Gmail begins to refuse.
	f.google.rig(func(g *fakeGoogle) { g.unmailed = http.StatusForbidden })
	f.pass()
	wrong(f.asks(open, "Kim"))
}

// R-YVQ1-DPOU
func TestCalendar(t *testing.T) {
	f := newFixture(t)
	f.open(noon.Add(-time.Hour), january(4), january(5))
	f.hold(january(5), "Dana")
	f.want(f.get(inDenver), visitor.StateWentWrong, nil) // no pass has ended
	f.start()
	shown := func(zone, date string) data {
		return calendar(zone, workdays, firstWeek, slots{date: {free(january(4), zone)}})
	}
	f.want(f.get(inDenver), visitor.StateCalendar, shown(denver, "January 4"))
	f.want(f.get(calendarPath+"?zone="+tokyo), visitor.StateCalendar, shown(tokyo, "January 5"))
	for _, query := range []string{"", "?zone=", "?zone=Nowhere%2FAt_All"} {
		f.want(f.get(calendarPath+query), visitor.StateCalendar, shown(chicago, "January 4"))
	}

	f.google.fail(http.StatusInternalServerError)
	f.pass()
	f.want(f.get(inDenver), visitor.StateWentWrong, nil)
	f.google.fail(0)
	f.pass()
	f.hold(january(4), "Sam")
	f.want(f.get(inDenver), visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
}

// R-YY5U-5968
func TestTakenAnswer(t *testing.T) {
	f := newFixture(t)
	first, second := january(4), january(5)
	f.open(first, second)
	f.start()
	// The last pass did not see the conflict, so the calendar offers both hours.
	f.google.add("dentist", first, first.Add(time.Hour))
	both := slots{"January 4": {free(first, denver)}, "January 5": {free(second, denver)}}
	f.want(f.get(inDenver), visitor.StateCalendar, calendar(denver, workdays, firstWeek, both))
	f.want(f.asks(first, "Dana"), visitor.StateCalendarTaken, calendar(denver, workdays, firstWeek, slots{"January 5": {free(second, denver)}}))
	f.want(f.post(detailsPath, data{"time": when.ID(january(6)), "zone": denver}), visitor.StateCalendarTaken, calendar(denver, workdays, firstWeek, both))
	f.hold(second, "Sam")
	f.want(f.asks(first, "Dana"), visitor.StateCalendarFull, calendar(denver, workdays, nil, nil))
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

// R-KS87-RRSB
func TestDetailsOfAnOpenHour(t *testing.T) {
	f := newFixture(t)
	open := january(4)
	f.open(open)
	held, gone, called := f.hold(january(5), "Dana"), f.cancelled(january(6), "Kim"), f.schedule(january(7), "Sam")
	f.start()
	for _, start := range []time.Time{open, gone.Start} {
		for _, fix := range []string{"", "none", held.Fix, gone.Fix, called.Fix} {
			f.form(start, fix)
		}
	}
}

// R-KTG4-5JJ0
func TestDetailsOfACorrectedHoldsHour(t *testing.T) {
	// Once its hold is gone, the hour is Open in the first case alone.
	for name, change := range map[string]func(f *fixture, start time.Time){
		"open but for the hold": func(*fixture, time.Time) {},
		"closed": func(f *fixture, start time.Time) {
			if _, err := f.store.Close(t.Context(), []time.Time{start}); err != nil {
				t.Fatal(err)
			}
		},
		"blocked":  func(f *fixture, start time.Time) { f.google.add("dentist", start, start.Add(time.Hour)) },
		"too near": func(f *fixture, _ time.Time) { f.setClock(at(2027, time.January, 3, 0)) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.setClock(at(2027, time.January, 2, 23))
			b := f.hold(january(4), "Dana")
			change(f, b.Start)
			f.start()
			f.form(b.Start, b.Fix)
		})
	}
}

// R-KUO0-JB9P
func TestDetailsOfAnyOtherHour(t *testing.T) {
	f := newFixture(t)
	// The closed hour is right before an open one.
	closed, free1, free2 := january(4), january(4).Add(time.Hour), january(5)
	past, soon, blocked := noon.Add(-time.Hour), at(2026, time.December, 29, 9), january(5).Add(time.Hour)
	f.open(closed, free1, free2, past, soon, blocked)
	if _, err := f.store.Close(t.Context(), []time.Time{closed}); err != nil {
		t.Fatal(err)
	}
	f.google.add("dentist", blocked, blocked.Add(time.Hour))
	expired := f.hold(january(6), "Eve")
	f.google.add("trip", expired.Start, expired.Start.Add(time.Hour))
	f.setClock(expired.HoldEnds)
	held, other, called := f.hold(january(6).Add(time.Hour), "Dana"), f.hold(january(7), "Lee"), f.schedule(january(8), "Sam")
	gone := f.cancelled(january(7).Add(time.Hour), "Kim")
	f.hold(gone.Start, "Pat")
	f.start()
	month := calendar(denver, workdays, firstWeek, slots{"January 4": {free(free1, denver)}, "January 5": {free(free2, denver)}})
	hours := []time.Time{january(11), closed, past, soon, blocked, expired.Start, held.Start, other.Start, called.Start, gone.Start}
	for _, start := range hours {
		for _, b := range []store.Booking{{}, expired, held, other, called, gone} {
			if (b == held || b == other) && start.Equal(b.Start) {
				continue
			}
			f.want(f.details(start, b.Fix), visitor.StateCalendarTaken, month)
		}
	}
}

// R-KVVW-X30E
func TestDetailsWhileGoogleIsNotWorking(t *testing.T) {
	f := newFixture(t)
	open := january(4)
	f.open(open)
	held, called := f.hold(january(5), "Dana"), f.schedule(january(6), "Sam")
	wrong := func(state string) {
		t.Helper()
		if got := f.engine.Google().State; got != state {
			t.Fatalf("Google is %s, want %s", got, state)
		}
		for _, start := range []time.Time{open, held.Start, called.Start, january(7)} {
			for _, fix := range []string{"", held.Fix} {
				f.want(f.details(start, fix), visitor.StateWentWrong, nil)
			}
		}
	}
	wrong(calls.GoogleUnknown) // no pass has ended
	f.start()
	for status, state := range map[int]string{
		http.StatusForbidden: calls.GoogleRefusing, http.StatusInternalServerError: calls.GoogleUnavailable, noAnswer: calls.GoogleUnavailable,
	} {
		f.google.fail(status)
		f.pass()
		wrong(state)
	}
	f.google.fail(0)
	f.pass()
	f.form(open, "")
	f.setClock(noon.Add(calls.Fresh))
	wrong(calls.GoogleUnavailable) // no pass has ended lately
	f.pass()
	f.google.rig(func(g *fakeGoogle) { g.unmailed = http.StatusForbidden })
	f.hold(january(8), "Lee") // whose email Gmail refuses
	f.pass()
	wrong(calls.GoogleRefusing)
}

// R-KX3T-AUR3
func TestDetailsMembers(t *testing.T) {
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
	f.pass()
	empty(dana.Fix)
}

// R-Q3QT-MMST
func TestSecretsStandApart(t *testing.T) {
	f := newFixture(t).start()
	expired := f.hold(january(4), "Eve")
	f.setClock(expired.HoldEnds)
	f.pass()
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
		f.pass()
		apart(called)
	}
}

// R-Z5H8-FVME
func TestWhatNamesNothing(t *testing.T) {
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
}

// R-Z6P4-TND3
func TestBooking(t *testing.T) {
	f := newFixture(t).start()
	b, called := f.hold(january(4), "Dana"), f.schedule(january(5), "Sam")
	cancelled, taken := f.cancelled(january(6), "Kim"), f.taken(january(7), "Lee")
	ask := func(b store.Booking, state string, members data) {
		t.Helper()
		f.want(f.post(bookingPath, secret(b.Link)), state, members)
	}
	for _, status := range []int{0, http.StatusInternalServerError} {
		f.google.fail(status)
		f.pass()
		ask(b, visitor.StateHeld, stands(b))
		ask(called, visitor.StateScheduled, stands(called))
		ask(cancelled, visitor.StateCancelled, ended(cancelled))
		ask(taken, visitor.StateTimeTaken, ended(taken))
	}
	for _, link := range append(noSecrets, b.ID) {
		f.want(f.post(bookingPath, secret(link)), visitor.StateNotFound, nil)
	}
	f.setClock(called.Start)
	ask(called, visitor.StateUnderWay, stands(called))
	f.setClock(called.Start.AddDate(3, 0, 0))
	ask(b, visitor.StateExpired, ended(b))
	ask(called, visitor.StateCallOver, ended(called))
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

// R-EJ1Q-AN31
func TestConfirm(t *testing.T) {
	f := newFixture(t).start()
	b, expired := f.hold(january(4), "Dana"), f.hold(january(5), "Lee")
	f.want(f.post(confirmPath, secret(b.Link)), visitor.StateScheduled, stands(b))
	if got := f.booking(b.ID).State; got != store.Scheduled {
		t.Errorf("the hold is %s", got)
	}
	f.asIs(confirmPath, b, visitor.StateScheduled, stands(b))

	blocked, deleted := f.hold(january(6), "Sam"), f.hold(january(7), "Ann")
	f.google.add("dentist", blocked.Start, blocked.Start.Add(time.Hour))
	f.want(f.post(confirmPath, secret(blocked.Link)), visitor.StateTimeTaken, ended(blocked))
	f.asIs(confirmPath, blocked, visitor.StateTimeTaken, ended(blocked))

	// A Confirm that got no Meet link left an event for the owner to delete.
	f.google.rig(func(g *fakeGoogle) { g.linkless = true })
	f.want(f.post(confirmPath, secret(deleted.Link)), visitor.StateWentWrong, nil)
	f.google.rig(func(g *fakeGoogle) {
		g.linkless = false
		e, ok := g.events[deleted.ID]
		if !ok {
			t.Error("there is no event to delete")
		}
		e.deleted = true
		g.events[deleted.ID] = e
	})
	f.want(f.post(confirmPath, secret(deleted.Link)), visitor.StateTimeTaken, ended(deleted))

	cancelled := f.cancelled(january(8), "Kim")
	f.asIs(confirmPath, cancelled, visitor.StateCancelled, ended(cancelled))
	f.setClock(expired.HoldEnds)
	f.asIs(confirmPath, expired, visitor.StateExpired, ended(expired))
	f.setClock(b.Start)
	f.asIs(confirmPath, b, visitor.StateUnderWay, stands(b))
	f.setClock(b.Start.Add(time.Hour))
	f.asIs(confirmPath, b, visitor.StateCallOver, ended(b))
}

// R-Z94X-L6UH
func TestCancel(t *testing.T) {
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
			f.pass() // which takes the event of a call off, if Google answers, and its mark
			f.asIs(cancelPath, x, visitor.StateCancelled, ended(x))
		}
		f.asIs(cancelPath, taken, visitor.StateTimeTaken, ended(taken))
		f.setClock(over.Start)
		f.asIs(cancelPath, late, visitor.StateExpired, ended(late))
		f.asIs(cancelPath, over, visitor.StateUnderWay, stands(over))
		f.setClock(over.Start.Add(time.Hour))
		f.asIs(cancelPath, over, visitor.StateCallOver, ended(over))
	}
}

// R-0SFL-H81C R-ZACT-YYL6
func TestCalendarFile(t *testing.T) {
	f := newFixture(t).start()
	called, held := f.schedule(january(4), "Dana"), f.hold(january(5), "Sam")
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

	for _, now := range []time.Time{noon, called.Start} {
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
		if now.Equal(noon) {
			page(held, cancelled, taken)
		}
	}
	f.setClock(called.Start.Add(time.Hour))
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
}
