package cli_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// recorded is an event's name and its attributes.
type recorded struct {
	name  string
	attrs telemetry.Attrs
}

// assertRecorded stops the run, if it goes on, and proves that the events of those names are
// exactly these, in order.
func (r *rig) assertRecorded(t *testing.T, want []recorded, names ...string) {
	t.Helper()
	if !r.stopped {
		r.stop(t)
	}
	var got []recorded
	for _, e := range r.sink.Events() {
		if slices.Contains(names, e.Name) {
			got = append(got, recorded{e.Name, e.Attrs})
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("recorded\n%v\nwant\n%v", got, want)
	}
}

// R-Q94S-E07Z
func TestRunRecordsRequestsAndTools(t *testing.T) {
	r := newRig(t)
	c := r.withCampaigns(t, knowing)
	// Every request the test makes is noted, with what its record is to say.
	var requests, called []recorded
	base := r.http.Transport
	r.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		sent, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		req.Body = io.NopCloser(bytes.NewReader(sent))
		resp, err := base.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body = io.NopCloser(bytes.NewReader(got))
		requests = append(requests, recorded{"request.started", telemetry.Attrs{"method": req.Method, "path": req.URL.Path}},
			recorded{"request.finished", telemetry.Attrs{"status": int64(resp.StatusCode), "duration_us": int64(0), "request_bytes": int64(len(sent)), "response_bytes": int64(len(got))}})
		return resp, errors.Join(err, resp.Body.Close())
	})
	tool := func(name, kind, outcome string, args any) {
		t.Helper()
		b, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.mcp.CallTool(context.Background(), owner, name, b); err != nil {
			t.Fatal(err)
		}
		called = append(called, recorded{"tool.called", telemetry.Attrs{"tool": name, "kind": kind, "outcome": outcome, "duration_us": int64(0)}})
	}
	r.start(t)
	tool("open_times", "additive", "ok", hours("2027-01-07", "2027-01-07", 10, 11))
	r.do(t, http.MethodGet, "/visitor/calendar", url.Values{}, identity.Caller{})
	r.do(t, http.MethodGet, "/nowhere", url.Values{}, owner)
	body := details(callStart, typed())
	body["tracking"] = visitor.tracking
	r.ask(t, "/visitor/hold", siteOrigin, body)
	r.press(t, "/visitor/confirm", r.linkTo(t, visitor.email))
	tool("list_times", "read", "ok", struct{}{})
	tool("cancel_call", "destructive", "error", map[string]string{"call": "none"})
	if c.seen("/tracking") != 1 {
		t.Fatalf("campaigns was asked %d times", c.seen("/tracking"))
	}
	siblings := []recorded{{"sibling.called", telemetry.Attrs{"target": "campaigns", "method": http.MethodPost, "path": "/tracking", "status": int64(http.StatusOK), "duration_us": int64(0)}}}
	r.assertRecorded(t, requests, "request.started", "request.finished")
	r.assertRecorded(t, called, "tool.called")
	r.assertRecorded(t, siblings, "sibling.called")
}

// operation is what Google's documentation calls a request.
func operation(req *http.Request) string {
	seen := seenRequest{Method: req.Method, URL: req.URL.String()}
	switch {
	case isToken(seen):
		return "token"
	case isSend(seen):
		return "messages.send"
	case isList(seen):
		return "events.list"
	}
	return map[string]string{http.MethodGet: "events.get", http.MethodPost: "events.insert", http.MethodPatch: "events.patch", http.MethodDelete: "events.delete"}[req.Method]
}

// R-IJ4L-CQ1P
func TestRunRecordsEachRequestToGoogle(t *testing.T) {
	r := newRig(t)
	// The clock moves during two of the operations, back during one of them.
	shifts := map[string]time.Duration{"events.insert": 3 * time.Second, "events.list": -time.Second}
	var want []recorded
	r.p.HTTP.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		op := operation(req)
		resp, err := r.google.RoundTrip(req)
		r.clock(r.p.Now().Add(shifts[op]))
		status := 0
		if err == nil {
			status = resp.StatusCode
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		want = append(want, recorded{"google.called", telemetry.Attrs{"operation": op, "status": int64(status), "duration_us": max(shifts[op], 0).Microseconds()}})
		return resp, err
	})
	// settled waits until n emails are sent and every request is recorded.
	settled := func(n int) {
		t.Helper()
		r.sentTo(t, n)
		r.bell.wait(t, "every request's record", func() bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			return len(r.sink.named("google.called")) == len(want)
		})
	}
	r.start(t)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	// Each email goes out before the clock is set back under it.
	r.request(t, callStart, typed())
	settled(1)
	// The event is there already and has no link.
	id := r.times(t)[when.ID(callStart)].Call.ID
	r.google.put(id, callStart)
	r.google.change(id, "hangoutLink", nil)
	link := r.linkTo(t, visitor.email)
	r.press(t, "/visitor/confirm", link)
	settled(3)
	r.holds(t, callStart, store.Scheduled)
	r.press(t, "/visitor/cancel", link)
	r.bell.wait(t, "the event's removal", func() bool { return r.google.held() == 0 })
	settled(4)
	for _, status := range []int{http.StatusServiceUnavailable, 0} {
		r.google.fail(isList, status)
		r.list(t)
	}
	operations := map[any]bool{}
	for _, one := range want {
		operations[one.attrs["operation"]] = true
	}
	if len(operations) != 7 {
		t.Fatalf("Google was asked only for %v", operations)
	}
	r.stop(t)
	// Requests go out side by side, so their order is nobody's to say.
	count := func(all []recorded) map[string]int {
		n := map[string]int{}
		for _, one := range all {
			n[fmt.Sprint(one.attrs)]++
		}
		return n
	}
	var got []recorded
	for _, e := range r.sink.named("google.called") {
		got = append(got, recorded{e.Name, e.Attrs})
	}
	if !reflect.DeepEqual(count(got), count(want)) {
		t.Errorf("recorded\n%v\nwant\n%v", got, want)
	}
}

// R-4YLV-B7N0
func TestRunRecordsEachChange(t *testing.T) {
	r := newRig(t)
	r.start(t)
	var want []recorded
	then := func(name string, attrs telemetry.Attrs) { want = append(want, recorded{name, attrs}) }
	hour := func(n int) time.Time { return callStart.Add(time.Duration(n) * time.Hour) }
	of := func(id string, n int) telemetry.Attrs {
		return telemetry.Attrs{"booking": id, "start": when.ID(hour(n))}
	}
	cancelled := func(id string, n int, by string) {
		attrs := of(id, n)
		attrs["by"] = by
		then(trail.BookingCancelled, attrs)
	}
	hold := func(n int, address, corrects string) (id, link, fix string) {
		t.Helper()
		body := details(hour(n), typedAs(address))
		body["fix"] = corrects
		fix, _ = r.ask(t, "/visitor/hold", siteOrigin, body)["fix"].(string)
		r.holds(t, hour(n), store.Held)
		id = r.times(t)[when.ID(hour(n))].Call.ID
		then(trail.BookingHeld, of(id, n))
		return id, r.linkTo(t, address), fix
	}
	confirm := func(id, link string, n int) {
		t.Helper()
		r.press(t, "/visitor/confirm", link)
		r.holds(t, hour(n), store.Scheduled)
		then(trail.BookingScheduled, of(id, n))
	}
	twice := func(change func()) { change(); change() }

	twice(func() { r.call(t, "open_times", hours("2027-01-07", "2027-01-07", 10, 17)) })
	then(trail.TimesChanged, telemetry.Attrs{"change": "opened", "hours": int64(7)})
	twice(func() { r.call(t, "close_times", hours("2027-01-07", "2027-01-07", 16, 17)) })
	then(trail.TimesChanged, telemetry.Attrs{"change": "closed", "hours": int64(1)})
	// Of these only the one just closed changes.
	r.call(t, "open_times", hours("2027-01-07", "2027-01-07", 10, 17))
	then(trail.TimesChanged, telemetry.Attrs{"change": "opened", "hours": int64(1)})

	wrong, _, fix := hold(0, "wrong@visitor.example", "")
	id, link, _ := hold(0, "first@visitor.example", fix)
	cancelled(wrong, 0, "correction")
	r.google.fail(isSend, http.StatusBadRequest)
	r.press(t, "/visitor/confirm", link) // which goes wrong
	r.google.set(nil)
	confirm(id, link, 0)
	r.press(t, "/visitor/confirm", link)
	r.request(t, hour(1), typedAs("first@visitor.example"))
	r.request(t, hour(0), typedAs("another@visitor.example"))
	twice(func() {
		if _, err := r.mcp.CallTool(context.Background(), owner, "cancel_call", json.RawMessage(`{"call":"`+id+`"}`)); err != nil {
			t.Fatal(err)
		}
	})
	cancelled(id, 0, "owner")

	id, link, _ = hold(1, "second@visitor.example", "")
	twice(func() { r.press(t, "/visitor/cancel", link) })
	cancelled(id, 1, "visitor")

	id, link, _ = hold(2, "third@visitor.example", "")
	confirm(id, link, 2)
	twice(func() { r.call(t, "set_call_length", map[string]any{"call": id, "minutes": 90}) })
	twice(func() { r.call(t, "move_call", map[string]any{"call": id, "time": when.ID(hour(4))}) })
	twice(func() { r.press(t, "/visitor/cancel", link) })
	cancelled(id, 4, "visitor")

	_, link, _ = hold(6, "fourth@visitor.example", "") // and then it runs out
	r.clock(runInstant.Add(store.HoldFor))
	r.press(t, "/visitor/confirm", link)
	r.press(t, "/visitor/cancel", link)
	r.holds(t, hour(6), "")
	r.assertRecorded(t, want, trail.TimesChanged, trail.BookingHeld, trail.BookingScheduled, trail.BookingCancelled)
}

// later has that much time go by. Closing an hour that is not open has the
// engine look at what is due, should it have been setting its alarm meanwhile.
func (r *rig) later(t *testing.T, d time.Duration) {
	t.Helper()
	r.clock(r.p.Now().Add(d))
	r.call(t, "close_times", hours("2027-01-07", "2027-01-07", 16, 17))
}

// R-4ZTR-OZDP
func TestRunRecordsEachEmail(t *testing.T) {
	r := newRig(t)
	r.start(t)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	var id string
	var want []string
	// finished is an email of the booking id to be recorded.
	finished := func(kind, result string, attempts int64) {
		want = append(want, fmt.Sprint(telemetry.Attrs{"booking": id, "kind": kind, "result": result, "attempts": attempts}))
	}
	// recorded waits for as many records.
	recorded := func() {
		t.Helper()
		if !r.bell.heard(func() bool { return len(r.sink.named(trail.MailFinished)) >= len(want) }) {
			t.Fatalf("recorded\n%s\nwant\n%s", r.trail(), strings.Join(want, "\n"))
		}
	}
	r.google.fail(isSend, http.StatusInternalServerError)
	r.hold(t, callStart, typed())
	id = r.times(t)[when.ID(callStart)].Call.ID
	finished(store.MailConfirm, "failed", 1)
	recorded()
	for i, try := range []struct {
		status int // 0 for none that fails
		result string
	}{
		{http.StatusBadRequest, "failed"}, {http.StatusForbidden, "failed"}, {http.StatusBadGateway, "unknown"}, {0, "sent"},
	} {
		r.google.set(nil)
		if try.status != 0 {
			r.google.fail(isSend, try.status)
		}
		r.later(t, 2*time.Minute<<i)
		finished(store.MailConfirm, try.result, int64(i+2))
		recorded()
	}

	// A Confirm's own try counts as its email's first.
	link := r.linkTo(t, visitor.email)
	for _, status := range []int{http.StatusForbidden, http.StatusBadRequest} {
		r.google.fail(isSend, status)
		r.press(t, "/visitor/confirm", link)
		finished(store.MailScheduled, "failed", 1)
		recorded()
	}
	r.google.fail(isSend, http.StatusGatewayTimeout)
	r.press(t, "/visitor/confirm", link)
	r.holds(t, callStart, store.Scheduled)
	finished(store.MailScheduled, "unknown", 1)
	finished(store.MailOwnerScheduled, "unknown", 1)
	recorded()
	r.later(t, 2*time.Minute)
	finished(store.MailScheduled, "given-up", 2)
	finished(store.MailOwnerScheduled, "given-up", 2)
	recorded()

	// One that only failed is given up for its age.
	r.google.fail(isSend, http.StatusInternalServerError)
	r.call(t, "move_call", map[string]any{"call": id, "time": when.ID(callStart.Add(time.Hour))})
	finished(store.MailMoved, "failed", 1)
	recorded()
	r.later(t, store.SendFor-time.Minute)
	finished(store.MailMoved, "given-up", 2)
	recorded()
	r.google.set(nil)
	r.call(t, "cancel_call", map[string]string{"call": id})
	finished(store.MailOwnerCancelled, "sent", 1)
	finished(store.MailCancelled, "sent", 1)
	recorded()
	r.stop(t)

	// Emails go out side by side, so their order is nobody's to say.
	var got []string
	for _, e := range r.sink.named(trail.MailFinished) {
		got = append(got, fmt.Sprint(e.Attrs))
		if _, ok := e.Attrs["attempts"].(int64); !ok {
			t.Errorf("attempts is a %T", e.Attrs["attempts"])
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("recorded\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRunRecordsHowGoogleStands(t *testing.T) {
	r := newRig(t)
	r.start(t)
	var want []recorded
	then := func(attrs telemetry.Attrs) {
		t.Helper()
		want = append(want, recorded{trail.AccountChanged, attrs})
		r.bell.wait(t, fmt.Sprint(attrs), func() bool { return len(r.sink.named(trail.AccountChanged)) >= len(want) })
	}
	twice := func(do func()) { do(); do() }
	look := func() { r.list(t) }

	// That both work is no news yet.
	r.open(t, "2027-01-07", "2027-01-07", 10, 12)
	r.hold(t, callStart, typed())
	r.sentTo(t, 1)
	look()

	r.google.fail(isList, http.StatusServiceUnavailable)
	twice(look)
	then(telemetry.Attrs{"service": "calendar", "state": calls.GoogleUnavailable})
	r.google.fail(isList, http.StatusForbidden)
	look()
	r.google.fail(isList, http.StatusUnauthorized) // which is the same state
	look()
	then(telemetry.Attrs{"service": "calendar", "state": calls.GoogleRefusing, "operation": "events.list", "status": int64(http.StatusForbidden)})

	// Gmail stands by itself: that the calendar was told of says nothing of it.
	r.google.set(nil)
	twice(look)
	then(telemetry.Attrs{"service": "calendar", "state": calls.GoogleWorking})
	tried := func(n int) {
		t.Helper()
		r.bell.wait(t, "a try at the email", func() bool { return len(r.sink.named(trail.MailFinished)) == n })
	}
	r.google.fail(isSend, http.StatusUnauthorized)
	r.hold(t, callStart.Add(time.Hour), typedAs("other@visitor.example"))
	tried(2)
	then(telemetry.Attrs{"service": "gmail", "state": calls.GoogleRefusing, "operation": "messages.send", "status": int64(http.StatusUnauthorized)})
	r.google.fail(isSend, http.StatusServiceUnavailable)
	r.later(t, 2*time.Minute)
	tried(3)
	then(telemetry.Attrs{"service": "gmail", "state": calls.GoogleUnavailable})
	r.later(t, 4*time.Minute)
	tried(4)
	r.google.set(nil)
	r.later(t, 8*time.Minute)
	tried(5)
	then(telemetry.Attrs{"service": "gmail", "state": calls.GoogleWorking})

	r.clock(runInstant.Add(time.Hour)) // which the token does not outlive
	r.google.fail(isToken, http.StatusBadRequest)
	twice(look)
	then(telemetry.Attrs{"service": "calendar", "state": calls.GoogleRefusing, "operation": "token", "status": int64(http.StatusBadRequest)})
	r.assertRecorded(t, want, trail.AccountChanged)
}

func TestRunRecordsEachGoogleServiceByItself(t *testing.T) {
	unavailable := func(service string) recorded {
		return recorded{trail.AccountChanged, telemetry.Attrs{"service": service, "state": calls.GoogleUnavailable}}
	}
	told := func(t *testing.T, r *rig, n int) {
		t.Helper()
		r.bell.wait(t, "a change told", func() bool { return len(r.sink.named(trail.AccountChanged)) >= n })
	}
	t.Run("calendar first", func(t *testing.T) {
		r := newRig(t)
		r.start(t)
		r.open(t, "2027-01-07", "2027-01-07", 10, 12)
		r.google.fail(isList, http.StatusServiceUnavailable)
		r.list(t)
		told(t, r, 1)
		// Gmail's first contact goes well, and its next does not.
		r.request(t, callStart, typed())
		r.bell.wait(t, "the email's end", func() bool { return len(r.sink.named(trail.MailFinished)) == 1 })
		r.google.fail(isSend, http.StatusServiceUnavailable)
		r.request(t, callStart.Add(time.Hour), typedAs("other@visitor.example"))
		told(t, r, 2)
		r.assertRecorded(t, []recorded{unavailable("calendar"), unavailable("gmail")}, trail.AccountChanged)
	})
	t.Run("gmail first", func(t *testing.T) {
		r := newRig(t)
		// An email waits at the start, so Gmail is asked before the calendar is.
		r.records(t, func(ctx context.Context, s *store.Store) error {
			_, opened := s.Open(ctx, []time.Time{callStart})
			_, held := s.Hold(ctx, store.Request{Start: callStart, Name: visitor.name, Email: visitor.email, Zone: "America/Chicago"})
			return errors.Join(opened, held)
		})
		r.google.fail(isSend, http.StatusServiceUnavailable)
		r.start(t)
		told(t, r, 1)
		if n := r.google.count(isList); n != 0 {
			t.Fatalf("the calendar was read %d times already", n)
		}
		// The calendar's first contact goes well, and its next does not.
		r.list(t)
		r.google.fail(isList, http.StatusServiceUnavailable)
		r.list(t)
		r.assertRecorded(t, []recorded{unavailable("gmail"), unavailable("calendar")}, trail.AccountChanged)
	})
}

// R-3DOY-92Q8
func TestRunRecordsWorkTheStoreFails(t *testing.T) {
	for step, c := range map[string]struct {
		// What the run finds to do, and what the store refuses it. Nothing else may
		// prompt the engine meanwhile, as the end of a removal or of an email does,
		// or it fails the step again before its alarm.
		cancelled, emailed bool
		refuse             string
		repeats            bool // is tried again by itself
	}{
		"counts":  {false, false, "DELETE ON counted", false},
		"removal": {true, false, "UPDATE OF event ON bookings", true},
		"trigger": {false, false, "UPDATE OF reminded ON bookings", true},
		"mail":    {false, true, "UPDATE ON mails", true},
	} {
		t.Run(step, func(t *testing.T) {
			r := newRig(t)
			// A call of tomorrow, confirmed a week ago. Its reminder is due, and a
			// client address is to be forgotten.
			tomorrow := callStart.AddDate(0, 0, -2)
			r.clock(runInstant.AddDate(0, 0, -7))
			r.records(t, func(ctx context.Context, s *store.Store) error {
				_, opened := s.Open(ctx, []time.Time{tomorrow})
				b, held := s.Hold(ctx, store.Request{Start: tomorrow, Name: visitor.name, Email: visitor.email, Zone: "America/Chicago"})
				_, marked := s.Mark(ctx, b.ID)
				_, scheduled := s.Schedule(ctx, b.ID, ownMeetURL, store.Sent)
				err := errors.Join(s.Admit(ctx, r.address), opened, held, marked, scheduled)
				if c.cancelled {
					_, cancelled := s.Cancel(ctx, b.ID, false)
					err = errors.Join(err, cancelled)
				}
				for waiting := !c.emailed; waiting && err == nil; {
					var m store.Mail
					if m, _, waiting, err = s.TakeMail(ctx, nil); waiting {
						_, err = s.MailDone(ctx, m, store.Sent)
					}
				}
				return err
			})
			r.clock(runInstant)
			r.database(t, scheduler.Migrations(), func(ctx context.Context, d *db.DB) error {
				return d.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, "CREATE TRIGGER refuse BEFORE "+c.refuse+" BEGIN SELECT RAISE(ABORT, 'refused'); END")
					return err
				})
			})
			r.start(t)
			want := []recorded{{trail.WorkFailed, telemetry.Attrs{"step": step}}}
			failed := func() {
				t.Helper()
				r.bell.wait(t, "the failure", func() bool { return len(r.sink.named(trail.WorkFailed)) == len(want) })
			}
			failed()
			if c.repeats {
				r.bell.wait(t, "the next alarm", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.alarm != nil })
				r.clock(runInstant.Add(store.Delay(1)))
				want = append(want, want[0])
				failed()
			}
			r.assertRecorded(t, want, trail.WorkFailed)
		})
	}
}

// R-3DOY-92Q8 R-4ZTR-OZDP
func TestRunRecordsThatTheStoreFailsAtItsStop(t *testing.T) {
	r := newRig(t)
	var b store.Booking
	// The one waiting email goes out, and the store cannot be told of it.
	r.records(t, func(ctx context.Context, s *store.Store) error {
		_, opened := s.Open(ctx, []time.Time{callStart})
		var held error
		b, held = s.Hold(ctx, store.Request{Start: callStart, Name: visitor.name, Email: visitor.email, Zone: "America/Chicago"})
		return errors.Join(opened, held)
	})
	r.database(t, scheduler.Migrations(), func(ctx context.Context, d *db.DB) error {
		return d.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "CREATE TRIGGER refuse BEFORE DELETE ON mails BEGIN SELECT RAISE(ABORT, 'refused'); END")
			return err
		})
	})
	r.start(t)
	r.bell.wait(t, "the failure", func() bool { return len(r.sink.named(trail.WorkFailed)) == 1 })
	once := recorded{trail.WorkFailed, telemetry.Attrs{"step": "mail"}}
	r.assertRecorded(t, []recorded{once, once}, trail.WorkFailed) // the second as it stops
	sent := recorded{trail.MailFinished, telemetry.Attrs{"booking": b.ID, "kind": store.MailConfirm, "result": "sent", "attempts": int64(1)}}
	r.assertRecorded(t, []recorded{sent}, trail.MailFinished)
}

// seeded are the visitor's bookings when a run starts, all but held made a week
// before: a call about to start, one on Thursday, a call given up whose event is
// still to be removed, and a hold that stands.
type seeded struct{ soon, thursday, gone, held store.Booking }

func (s seeded) secrets() []string {
	var all []string
	for _, b := range []store.Booking{s.soon, s.thursday, s.gone, s.held} {
		all = append(all, b.Link, b.Fix)
	}
	return all
}

// seed records them, with the emails they cause, and a free hour.
func (r *rig) seed(t *testing.T) (s seeded, free time.Time) {
	t.Helper()
	free = callStart.Add(3 * time.Hour)
	r.records(t, func(ctx context.Context, records *store.Store) error {
		hold := func(b *store.Booking, start time.Time, name string) error {
			_, opened := records.Open(ctx, []time.Time{start, free})
			var err error
			*b, err = records.Hold(ctx, store.Request{Start: start, Name: visitor.name, Email: name + visitor.email, Phone: visitor.phone, Note: visitor.note, Zone: "America/Chicago", Tracking: visitor.tracking})
			return errors.Join(opened, err)
		}
		call := func(b *store.Booking, start time.Time, name string) error {
			err := hold(b, start, name)
			_, marked := records.Mark(ctx, b.ID)
			_, scheduled := records.Schedule(ctx, b.ID, ownMeetURL, store.Failed)
			return errors.Join(err, marked, scheduled)
		}
		r.clock(runInstant.AddDate(0, 0, -7))
		err := errors.Join(call(&s.soon, runInstant.Add(10*time.Minute), "soon."), call(&s.thursday, callStart.Add(time.Hour), "thursday."), call(&s.gone, callStart.Add(2*time.Hour), "gone."))
		_, cancelled := records.Cancel(ctx, s.gone.ID, false)
		r.clock(runInstant)
		return errors.Join(err, cancelled, hold(&s.held, callStart, ""))
	})
	return s, free
}

// pieces cuts a secret so that no long part of it could be shown whole
// without showing one of them.
func pieces(secret string) []string {
	const size = 20
	var all []string
	for start := 0; start+size <= len(secret); start += size {
		all = append(all, secret[start:start+size])
	}
	return all
}

// secrets are the run's key, in every form it could be printed in, its token
// and each statement it signed.
func secrets(r *rig) []string {
	all := []string{keyText(), private().D.String(), accessToken}
	for _, prime := range private().Primes {
		all = append(all, prime.String())
	}
	for line := range strings.Lines(pemText()) {
		if !strings.HasPrefix(line, "-----") {
			all = append(all, pieces(line)...)
		}
	}
	for _, request := range r.google.seen(isToken) {
		for part := range strings.SplitSeq(request.assertion(), ".") {
			all = append(all, pieces(part)...)
		}
	}
	return all
}

// assertNothingShown looks for everything private in the events and on Stderr,
// once the run has ended. minted are the links and correcting secrets.
func assertNothingShown(t *testing.T, r *rig, minted ...string) {
	t.Helper()
	shown := r.errout.String()
	for _, e := range r.sink.Events() {
		shown += fmt.Sprintf("\n%s %s %s %v", e.Name, e.RequestID, e.User, e.Attrs)
	}
	if r.google.count(isToken) == 0 || slices.Contains(minted, "") {
		t.Fatalf("no statement was signed, or a secret is missing among %q", minted)
	}
	shown = strings.ToLower(shown)
	private := append([]string{"zebulon", "quackenbush", "visitor.example", visitor.phone, "555-0177", visitor.digits, "lighthouse", r.address, visitor.tracking, "nightingale", "marmalade", "meet.example.com", "abc-defg-hij", "own-link-xyz", "made-link"}, minted...)
	private = append(private, secrets(r)...)
	for _, text := range private {
		for _, spelled := range []string{text, url.QueryEscape(text)} {
			if strings.Contains(shown, strings.ToLower(spelled)) {
				t.Errorf("%q is shown", text)
			}
		}
	}
}

// R-3EWU-MUGX
func TestRunShowsNobodyWhenTheStoreQuotes(t *testing.T) {
	r := newRig(t)
	s, _ := r.seed(t)
	r.database(t, scheduler.Migrations(), func(ctx context.Context, d *db.DB) error {
		return d.Write(ctx, func(tx *sql.Tx) error {
			refuse := strings.Join([]string{"CREATE TRIGGER refuse BEFORE UPDATE ON bookings BEGIN SELECT RAISE(ABORT, '", visitor.name, visitor.email, visitor.phone, visitor.note, visitor.tracking, r.address, ownMeetURL, s.held.Link, s.held.Fix, "'); END"}, " ")
			_, err := tx.ExecContext(ctx, refuse)
			return err
		})
	})
	r.start(t)
	r.press(t, "/visitor/confirm", s.held.Link)
	r.holds(t, callStart, store.Held)
	r.bell.wait(t, "a failure of the store's", func() bool { return len(r.sink.named(trail.WorkFailed)) > 0 })
	r.stop(t)
	assertNothingShown(t, r, s.secrets()...)
}

// R-3EWU-MUGX
func TestRunShowsNobodyWhenOthersQuote(t *testing.T) {
	quote := func(req *http.Request, body []byte) string {
		text := fmt.Sprintf("%s %s %v %s", req.Method, req.URL, req.Header, body)
		var sent struct{ Raw []byte }
		if json.Unmarshal(body, &sent) == nil {
			text += string(sent.Raw)
		}
		return text + visitor.name + meetURL + ownMeetURL
	}
	type answering func(*http.Request, []byte) (*http.Response, error)
	// status quotes the request wherever Google says something.
	status := func(code int) answering {
		return func(req *http.Request, body []byte) (*http.Response, error) {
			text := quote(req, body)
			said := map[string]any{"error": map[string]any{"message": text, "status": text, "errors": []map[string]string{{"reason": text}}}}
			if isToken(seenRequest{URL: req.URL.String()}) {
				said = map[string]any{"error": text, "error_description": text}
			}
			b, err := json.Marshal(said)
			return answer(req, code, b), err
		}
	}
	forbidden := status(http.StatusForbidden)
	unreadable := func(req *http.Request, body []byte) (*http.Response, error) {
		return answer(req, http.StatusOK, []byte(quote(req, body))), nil
	}
	silent := func(req *http.Request, body []byte) (*http.Response, error) { return nil, errors.New(quote(req, body)) }
	// What Google does as usual, so that it quotes in what follows.
	token, list, event := []string{"token"}, []string{"token", "events.list"}, []string{"token", "events.list", "events.insert", "events.get"}
	// Campaigns quotes what it is sent too, each time in another way.
	quoted := func(body string) string {
		return body + visitor.tracking + visitor.candidate + visitor.label + visitor.name
	}
	siblings := []func(path, body string) (int, string){
		func(_, body string) (int, string) { return http.StatusInternalServerError, quoted(body) },
		func(_, body string) (int, string) { return http.StatusOK, quoted(body) },
		func(_, body string) (int, string) { return http.StatusFound, quoted(body) },
	}
	// So does the events app, which refuses an event or has it wait.
	refusing := func(_, body string) (int, string) { return http.StatusUnprocessableEntity, quoted(body) }
	busy := []func(path, body string) (int, string){siblings[0], siblings[2], nil}
	operations := map[string]bool{}
	for i, tc := range []struct {
		name    string
		usual   []string
		quoting answering
	}{
		{"token forbidden", nil, forbidden},
		{"token unreadable", nil, unreadable},
		{"token silent", nil, silent},
		{"list forbidden", token, forbidden},
		{"list unreadable", token, unreadable},
		{"list silent", token, silent},
		{"event and email refused", list, status(http.StatusBadRequest)},
		{"event and email forbidden", list, forbidden},
		{"event and email conflicting", list, status(http.StatusConflict)},
		{"event and email failed", list, status(http.StatusInternalServerError)},
		{"event and email unreadable", list, unreadable},
		{"event and email silent", list, silent},
		{"link forbidden", event, forbidden},
		{"link unreadable", event, unreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			c := r.withCampaigns(t, siblings[i%len(siblings)])
			bus := refusing
			if i < len(busy) {
				// The event waits, for another attempt or for its answer, and is
				// refused once the run stops.
				stopping := r.stopping()
				r.p.Sleep = func(context.Context, time.Duration) { <-stopping }
				bus = func(path, body string) (int, string) {
					select {
					case <-stopping:
						return refusing(path, body)
					default:
					}
					if busy[i] == nil {
						<-stopping
						return refusing(path, body)
					}
					return busy[i](path, body)
				}
			}
			e := r.withEventsSocket(t, bus)
			s, free := r.seed(t)
			r.google.put(s.held.ID, callStart)
			r.google.change(s.held.ID, "hangoutLink", nil)
			r.google.set(func(req *http.Request, body []byte) (*http.Response, error) {
				if slices.Contains(tc.usual, operation(req)) {
					return nil, nil
				}
				return tc.quoting(req, body)
			})
			r.start(t)
			body := details(free, typedAs("another."+visitor.email))
			body["tracking"] = visitor.tracking
			r.ask(t, "/visitor/hold", siteOrigin, body)
			r.press(t, "/visitor/confirm", s.held.Link)
			r.do(t, http.MethodGet, "/owner", nil, owner)
			r.list(t)
			r.press(t, "/visitor/cancel", s.held.Link)
			r.press(t, "/visitor/cancel", s.thursday.Link)
			r.bell.wait(t, "campaigns asked and the events app told", func() bool { return c.seen("/tracking") > 0 && e.seen(events.EmitPath) > 0 })
			if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
				t.Fatalf("Run = %d, %q", code, r.errout.String())
			}
			for _, e := range r.sink.named("google.called") {
				if op := fmt.Sprint(e.Attrs["operation"]); !slices.Contains(tc.usual, op) {
					operations[op] = true
				}
			}
			if len(r.sink.named("event.lost")) == 0 {
				t.Error("no event was lost")
			}
			assertNothingShown(t, r, s.secrets()...)
		})
	}
	if len(operations) != 7 {
		t.Errorf("Google quoted only in %v", operations)
	}
}
