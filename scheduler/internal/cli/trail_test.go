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
	var requests, called, siblings []recorded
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
	r.passed(t, 1)
	tool("open_times", "additive", "ok", hours("2027-01-07", "2027-01-07", 10, 11))
	r.do(t, http.MethodGet, "/visitor/calendar", url.Values{}, identity.Caller{})
	r.do(t, http.MethodGet, "/nowhere", url.Values{}, owner)
	body := details(callStart, typed())
	body["tracking"] = visitor.tracking
	r.ask(t, "/visitor/hold", siteOrigin, body)
	r.press(t, "/visitor/confirm", r.linkTo(t, visitor.email))
	r.bell.wait(t, "the call told", func() bool { return len(r.sink.named("sibling.called")) == 1 })
	tool("list_times", "read", "ok", struct{}{})
	tool("cancel_call", "destructive", "error", map[string]string{"call": "none"})
	if c.told() != 1 || c.seen("/tracking") != 1 {
		t.Fatalf("campaigns was told %d times and asked %d times", c.told(), c.seen("/tracking"))
	}
	for _, path := range []string{"/calls", "/tracking"} {
		siblings = append(siblings, recorded{"sibling.called", telemetry.Attrs{"target": "campaigns", "method": http.MethodPost, "path": path, "status": int64(http.StatusOK), "duration_us": int64(0)}})
	}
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
	r.passed(t, 1)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, typed())
	settled(1)
	// The event is there already and has no link.
	id := r.times(t)[when.ID(callStart)].Call.ID
	r.google.put(id, callStart)
	r.google.change(id, "hangoutLink", nil)
	link := r.linkTo(t, visitor.email)
	r.press(t, "/visitor/confirm", link)
	r.holds(t, callStart, store.Scheduled)
	settled(3)
	r.press(t, "/visitor/cancel", link)
	settled(4)
	for _, status := range []int{http.StatusServiceUnavailable, 0} {
		r.google.fail(isList, status)
		r.pass(t)
	}
	operations := map[any]bool{}
	for _, one := range want {
		operations[one.attrs["operation"]] = true
	}
	if len(operations) != 7 {
		t.Fatalf("Google was asked only for %v", operations)
	}
	r.stop(t)
	r.assertRecorded(t, want, "google.called")
}

// R-RHCN-WSTV
func TestRunRecordsEachChange(t *testing.T) {
	r := newRig(t)
	r.start(t)
	r.passed(t, 1)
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
	confirm(id, link, 0)
	r.press(t, "/visitor/confirm", link)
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
	r.google.put("theirs", hour(2))
	twice(func() { r.press(t, "/visitor/confirm", link) })
	cancelled(id, 2, "conflict")

	id, link, _ = hold(3, "fourth@visitor.example", "")
	confirm(id, link, 3)
	r.google.remove(id)
	twice(func() { r.pass(t) })
	cancelled(id, 3, "calendar")

	// An earlier try put this one's event there, and the owner deleted it.
	id, link, _ = hold(4, "fifth@visitor.example", "")
	r.google.put(id, hour(4))
	r.google.change(id, "status", "cancelled")
	twice(func() { r.press(t, "/visitor/confirm", link) })
	cancelled(id, 4, "calendar")

	// This one's hour is asked for by another, and then its hold runs out.
	_, link, _ = hold(5, "sixth@visitor.example", "")
	r.request(t, hour(5), typedAs("seventh@visitor.example"))
	r.clock(runInstant.Add(store.HoldFor))
	r.pass(t)
	r.press(t, "/visitor/confirm", link)
	r.assertRecorded(t, want, trail.TimesChanged, trail.BookingHeld, trail.BookingScheduled, trail.BookingCancelled)
}

// R-R1P2-YE1Y
func TestRunRecordsEachEmail(t *testing.T) {
	r := newRig(t)
	var id string
	// The email of an earlier hold is of a kind this release does not have.
	r.records(t, func(ctx context.Context, s *store.Store) error {
		start := callStart.Add(24 * time.Hour)
		_, opened := s.Open(ctx, []time.Time{start})
		b, err := s.Hold(ctx, store.Request{Start: start, Name: "Dana Reed", Email: "earlier@visitor.example", Zone: "America/Chicago"})
		id = b.ID
		return errors.Join(opened, err)
	})
	r.database(t, scheduler.Migrations(), func(ctx context.Context, d *db.DB) error {
		return d.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE mails SET kind = 'owner-moved', attempts = 4")
			return err
		})
	})
	r.start(t)
	r.passed(t, 1)
	r.ran(t, 1)
	r.open(t, "2027-01-07", "2027-01-11", 10, 12)
	var want []recorded
	// finished waits for the record of one more email of the booking id.
	finished := func(kind, result string, attempts int64) {
		t.Helper()
		want = append(want, recorded{trail.MailFinished, telemetry.Attrs{"booking": id, "kind": kind, "result": result, "attempts": attempts}})
		r.bell.wait(t, kind+" "+result, func() bool { return len(r.sink.named(trail.MailFinished)) >= len(want) })
	}
	later := func(d time.Duration) { r.clock(r.p.Now().Add(d)); r.pass(t) }
	finished("owner-moved", "dropped", 4)
	hold := func(start time.Time, person map[string]string) {
		t.Helper()
		// It may have gone out, which only an email 15 minutes before a call tells.
		r.google.fail(isSend, http.StatusBadGateway)
		r.hold(t, start, person)
		id = r.times(t)[when.ID(start)].Call.ID
		finished(store.MailConfirm, "failed", 1)
		// The record comes before the store puts the email off, by the clock it
		// then reads. A pass begins its errands only once those have ended.
		r.pass(t)
	}
	hold(callStart.Add(time.Hour), typedAs("late@visitor.example"))
	later(store.HoldFor)
	finished(store.MailConfirm, "dropped", 1)

	hold(callStart, typed())
	r.google.fail(isSend, http.StatusInternalServerError)
	later(2 * time.Minute)
	finished(store.MailConfirm, "failed", 2)
	r.google.set(nil)
	later(4 * time.Minute)
	finished(store.MailConfirm, "sent", 3)

	// Gmail refuses the scheduler itself at a Confirm, then the email, and then
	// leaves open whether it took it, so that the call is scheduled and its email
	// waits.
	link := r.linkTo(t, visitor.email)
	r.google.fail(isSend, http.StatusForbidden)
	r.press(t, "/visitor/confirm", link)
	r.google.fail(isSend, http.StatusBadRequest)
	r.press(t, "/visitor/confirm", link)
	finished(store.MailScheduled, "failed", 1)
	r.holds(t, callStart, store.Held)
	r.google.fail(isSend, http.StatusBadGateway)
	r.press(t, "/visitor/confirm", link)
	r.holds(t, callStart, store.Scheduled)
	finished(store.MailScheduled, "failed", 1)
	finished(store.MailOwnerScheduled, "failed", 1)
	r.pass(t)
	later(2 * time.Minute)
	finished(store.MailScheduled, "failed", 2)
	finished(store.MailOwnerScheduled, "failed", 2)

	// It refuses the scheduler itself again: once in a pass, and once for the
	// email that has little time.
	r.google.fail(isSend, http.StatusForbidden)
	before := r.google.count(isSend)
	later(time.Hour)
	r.clock(callStart.Add(-store.StartingBefore))
	r.run(t)
	finished(store.MailStarting, "failed", 1)
	if n := r.google.count(isSend) - before; n != 2 {
		t.Fatalf("Gmail refused %d emails; want 2", n)
	}
	r.google.fail(isSend, http.StatusBadGateway)
	r.run(t)
	finished(store.MailStarting, "unknown", 2)
	r.google.set(nil)
	r.run(t)
	finished(store.MailStarting, "sent", 3)
	r.pass(t)
	finished(store.MailOwnerScheduled, "sent", 3)

	// A new start has an email of its own, and its own count. A Confirm's email
	// that Gmail takes was tried once.
	moved := callStart.Add(3 * time.Hour)
	r.google.put(id, moved)
	r.pass(t)
	finished(store.MailMoved, "sent", 1)
	r.clock(moved.Add(-store.StartingBefore))
	r.run(t)
	finished(store.MailStarting, "sent", 1)
	r.hold(t, callStart.AddDate(0, 0, 4), typedAs("last@visitor.example"))
	id = r.times(t)[when.ID(callStart.AddDate(0, 0, 4))].Call.ID
	finished(store.MailConfirm, "sent", 1)
	r.press(t, "/visitor/confirm", r.linkTo(t, "last@visitor.example"))
	finished(store.MailScheduled, "sent", 1)
	finished(store.MailOwnerScheduled, "sent", 1)
	r.assertRecorded(t, want, trail.MailFinished)
}

// R-RL0D-241Y
func TestRunRecordsHowGoogleStands(t *testing.T) {
	r := newRig(t)
	r.google.fail(isList, http.StatusServiceUnavailable)
	r.start(t)
	r.passed(t, 1)
	var want []recorded
	then := func(attrs telemetry.Attrs) {
		t.Helper()
		want = append(want, recorded{trail.AccountChanged, attrs})
		r.bell.wait(t, fmt.Sprint(attrs), func() bool { return len(r.sink.named(trail.AccountChanged)) >= len(want) })
	}
	refusing := func(operation string, status int) {
		t.Helper()
		then(telemetry.Attrs{"state": calls.GoogleRefusing, "operation": operation, "status": int64(status)})
	}
	works := func() {
		t.Helper()
		r.google.set(nil)
		r.pass(t)
		then(telemetry.Attrs{"state": calls.GoogleWorking})
	}
	r.pass(t)
	then(telemetry.Attrs{"state": calls.GoogleUnavailable})
	// The calendar answers a visitor's request before a pass has read it.
	r.google.set(nil)
	r.open(t, "2027-01-07", "2027-01-07", 10, 12)
	r.hold(t, callStart, typed())
	r.sentTo(t, 1)
	if state := r.list(t).Google.State; state != calls.GoogleUnknown {
		t.Fatalf("Google is %q", state)
	}
	works()
	r.google.fail(isList, http.StatusForbidden)
	r.pass(t)
	r.pass(t)
	refusing("events.list", http.StatusForbidden)
	works()
	r.google.fail(isSend, http.StatusUnauthorized)
	r.hold(t, callStart.Add(time.Hour), typedAs("other@visitor.example"))
	refusing("messages.send", http.StatusUnauthorized)
	works()
	// What the last pass read is too old when a visitor's request asks again.
	r.clock(runInstant.Add(calls.Fresh))
	r.press(t, "/visitor/confirm", r.linkTo(t, visitor.email))
	then(telemetry.Attrs{"state": calls.GoogleUnavailable})
	r.sentTo(t, 4) // so that the pass waits for what the confirmation caused
	works()
	r.clock(runInstant.Add(time.Hour)) // which the token does not outlive
	r.google.fail(isToken, http.StatusBadRequest)
	r.pass(t)
	refusing("token", http.StatusBadRequest)
	r.assertRecorded(t, want, trail.AccountChanged)

	well := newRig(t)
	well.start(t)
	well.passed(t, 1)
	if state := well.list(t).Google.State; state != calls.GoogleWorking {
		t.Fatalf("Google is %q", state)
	}
	well.assertRecorded(t, nil, trail.AccountChanged)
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
			_, scheduled := records.Schedule(ctx, b.ID, ownMeetURL, false)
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

// R-RM89-FVSN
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
	r.passed(t, 1)
	r.press(t, "/visitor/confirm", s.held.Link)
	r.holds(t, callStart, store.Held)
	r.stop(t)
	if len(r.sink.named(trail.WorkFailed)) == 0 {
		t.Fatal("the store failed nothing")
	}
	assertNothingShown(t, r, s.secrets()...)
}

// R-RM89-FVSN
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
			r.passed(t, 1)
			r.ran(t, 1)
			body := details(free, typedAs("another."+visitor.email))
			body["tracking"] = visitor.tracking
			r.ask(t, "/visitor/hold", siteOrigin, body)
			r.press(t, "/visitor/confirm", s.held.Link)
			r.do(t, http.MethodGet, "/owner", nil, owner)
			r.list(t)
			r.press(t, "/visitor/cancel", s.held.Link)
			r.pass(t)
			r.bell.wait(t, "campaigns asked", func() bool { return c.told() > 0 && c.seen("/tracking") > 0 })
			if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
				t.Fatalf("Run = %d, %q", code, r.errout.String())
			}
			for _, e := range r.sink.named("google.called") {
				if op := fmt.Sprint(e.Attrs["operation"]); !slices.Contains(tc.usual, op) {
					operations[op] = true
				}
			}
			assertNothingShown(t, r, s.secrets()...)
		})
	}
	if len(operations) != 7 {
		t.Errorf("Google quoted only in %v", operations)
	}
}
