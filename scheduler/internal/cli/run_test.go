package cli_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	visitorcalls "github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// R-S7YD-JXK1
func TestRunRefusesToStart(t *testing.T) {
	for _, tc := range []struct {
		name   string
		code   int
		change func(t *testing.T, r *rig)
	}{
		{"nothing passed in", cli.ExitUsage, func(_ *testing.T, r *rig) { delete(r.env, "LISTEN_PID"); delete(r.env, "LISTEN_FDS") }},
		{"another's socket", cli.ExitUsage, func(_ *testing.T, r *rig) { r.env["LISTEN_PID"] = "242" }},
		{"no socket", cli.ExitUsage, func(_ *testing.T, r *rig) { r.env["LISTEN_FDS"] = "0" }},
		{"two sockets", cli.ExitUsage, func(_ *testing.T, r *rig) { r.env["LISTEN_FDS"] = "2" }},
		{"a socket that cannot be taken", cli.ExitServerFailed, func(_ *testing.T, r *rig) {
			r.p.Inherit = func(uintptr) (net.Listener, error) { return nil, errors.New("the socket is gone\nfor good") }
		}},
		{"a database that cannot be opened", cli.ExitServerFailed, func(t *testing.T, r *rig) {
			// The reason names the path, so it holds a newline.
			r.p.Dir = filepath.Join(r.p.Dir, "line\nbreak")
			if err := errors.Join(os.Mkdir(r.p.Dir, 0o700), os.WriteFile(filepath.Join(r.p.Dir, "state"), nil, 0o600)); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			tc.change(t, r)
			text := r.refused(t, tc.code)
			if tc.code == cli.ExitUsage {
				assertEmpty(t, r.p.Dir)
				return
			}
			_, reason := r.p.Inherit(3)
			if reason == nil {
				_, reason = db.Open(context.Background(), db.Config{Path: filepath.Join(r.p.Dir, "state", "scheduler.db"), Migrations: scheduler.Migrations(), Now: r.p.Now})
			}
			if reason == nil || !strings.Contains(oneLine(t, text), strings.ReplaceAll(reason.Error(), "\n", " ")) {
				t.Fatalf("%q does not say why: %v", text, reason)
			}
		})
	}
}

// oneLine returns what the one line of a diagnostic says.
func oneLine(t *testing.T, text string) string {
	t.Helper()
	said, prefixed := strings.CutPrefix(text, "scheduler: ")
	said, ended := strings.CutSuffix(said, "\n")
	if !prefixed || !ended || strings.TrimSpace(said) == "" || strings.Contains(said, "\n") {
		t.Fatalf("not one line that says something: %q", text)
	}
	return said
}

// R-K7NZ-CJDC R-S7YD-JXK1 R-7PBK-WDGR
func TestRunWorksThroughItsProcess(t *testing.T) {
	r := newRig(t)
	r.google.slow = true
	c := r.withCampaigns(t, func(string, string) (int, string) { return 0, "" })
	r.p.MCP = func(w *telemetry.Writer) *mcp.Server {
		return mcp.NewServer(mcp.ServerConfig{Name: "the-server-given", Version: "of-this-test", Telemetry: w})
	}
	r.start(t)
	r.passed(t, 1)
	b, err := json.Marshal(r.call(t, "list_times", struct{}{}))
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Meta map[string]map[string]string `json:"_meta"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatal(err)
	}
	if info := wire.Meta["io.modelcontextprotocol/serverInfo"]; info["name"] != "the-server-given" {
		t.Fatalf("the tools are on the server %v", info)
	}

	lists := r.google.count(isList)
	r.pass(t)
	if n := r.google.count(isList); n != lists+1 {
		t.Fatalf("the calendar was read %d times, then %d after the timer", lists, n)
	}

	r.open(t, "2027-01-06", "2027-01-08", 9, 11)
	body := details(callStart, typed())
	body["tracking"] = visitor.tracking
	if answer := r.ask(t, "/visitor/hold", siteOrigin, body); answer["state"] != visitorcalls.StateCheckEmail {
		t.Fatalf("the request is answered %v", answer)
	}
	secret := map[string]string{"secret": linkIn(t, r.sentTo(t, 1)[0])}
	// What a person's action causes is still at work once its email is sent, and
	// would send what the clock makes due below. A pass waits for that.
	r.pass(t)
	// Gmail is silent to the Confirm, so only the timer ends its wait.
	var silent atomic.Bool
	r.google.set(func(req *http.Request, _ []byte) (*http.Response, error) {
		if !isSend(seenRequest{URL: req.URL.String()}) || silent.Swap(true) {
			return nil, nil
		}
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	type outcome struct {
		answer map[string]any
		err    error
	}
	confirmed := make(chan outcome, 1)
	go func() {
		answer, err := r.tryAsk("/visitor/confirm", siteOrigin, secret, identity.Caller{})
		confirmed <- outcome{answer, err}
	}()
	r.bell.wait(t, "Gmail asked", func() bool { return r.google.count(isSend) == 2 })
	r.expire(t, calls.ConfirmWithin)
	if got := <-confirmed; got.err != nil || got.answer["state"] != visitorcalls.StateScheduled || r.others() == 0 {
		t.Fatalf("the confirmation is answered %v, %v after %d waits for the link", got.answer, got.err, r.others())
	}
	r.sentTo(t, 2) // the owner's
	r.pass(t)

	// Campaigns is silent, so only the timers end what is asked of it.
	r.bell.wait(t, "campaigns told", func() bool { return c.told() == 1 })
	r.expire(t, campaigns.TellWithin)
	r.bell.wait(t, "the end of the telling", func() bool { return len(r.sink.named("sibling.called")) == 1 })
	listed := make(chan error, 1)
	go func() {
		_, err := r.mcp.CallTool(context.Background(), owner, "list_times", json.RawMessage(`{}`))
		listed <- err
	}()
	r.expire(t, campaigns.FindWithin)
	if err := <-listed; err != nil {
		t.Fatal(err)
	}

	r.ran(t, 1)
	r.clock(callStart.Add(-store.StartingBefore))
	r.run(t)
	if n := len(r.google.sent()); n != 3 {
		t.Errorf("%d emails once a starting run has ended; want 3", n)
	}
	if code := r.stop(t); code != cli.ExitSuccess || r.out.String() != "" || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q, %q", code, r.out.String(), r.errout.String())
	}
	if told, sent := len(r.sink.named("google.called")), r.google.count(anyRequest); told != sent {
		t.Fatalf("%d requests to Google, %d through HTTP", told, sent)
	}
}

// assertTrailEnds proves how the trail of an ended run begins and ends, and
// returns the reason it gives.
func assertTrailEnds(t *testing.T, r *rig) (reason any) {
	t.Helper()
	events := r.sink.Events()
	if len(events) < 2 || events[0].Name != "service.started" || events[0].Attrs["version"] != r.p.Version || len(r.sink.named("service.started")) != 1 {
		t.Fatalf("the trail begins %+v", events)
	}
	last := events[len(events)-1]
	if last.Name != "service.stopping" || len(r.sink.named("service.stopping")) != 1 {
		t.Fatalf("the trail ends %+v", last)
	}
	return last.Attrs["reason"]
}

// R-AFW2-YWT7
func TestRunGoesOnFromTheRecordsOfAnEarlierOne(t *testing.T) {
	first := newRig(t)
	first.google.fail(isSend, http.StatusInternalServerError)
	first.start(t)
	first.open(t, "2027-01-07", "2027-01-07", 10, 12)
	first.hold(t, callStart, typed())
	first.bell.wait(t, "the email's failure", func() bool { return len(first.sink.named(trail.MailFinished)) == 1 })
	held := first.times(t)[when.ID(callStart)]
	first.stop(t)
	if info, err := os.Stat(filepath.Join(first.p.Dir, "state", "scheduler.db")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("no database under Dir: %v", err)
	}

	free := callStart.Add(time.Hour)
	other := typedAs("other@visitor.example")
	for _, limit := range []string{"SCHEDULER_REQUESTS_PER_HOUR", "SCHEDULER_EMAILS_PER_DAY"} {
		r := newRig(t)
		r.p.Dir, r.env[limit] = first.p.Dir, "1"
		r.start(t)
		r.passed(t, 1)
		times := r.times(t)
		if hour := times[when.ID(callStart)]; len(times) != 2 || !times[when.ID(free)].Opened || !reflect.DeepEqual(hour, held) {
			t.Fatalf("the later run lists %+v; the hold was %+v", times, held.Call)
		}
		if answer := r.request(t, free, other); answer["state"] != visitorcalls.StateTooMany {
			t.Errorf("with %s spent, a request is answered %v", limit, answer)
		}
		r.stop(t)
	}

	last := newRig(t)
	last.p.Dir = first.p.Dir
	last.clock(runInstant.Add(time.Hour))
	last.start(t)
	last.press(t, "/visitor/confirm", last.linkTo(t, visitor.email))
	last.holds(t, callStart, store.Scheduled)
}

// R-IOP2-E8QC
func TestRunUsesTheRecordsOfEarlierReleases(t *testing.T) {
	const callID, callLink = "0123456789abcdefghijklmnop", "abcdefghijklmnopqrstuvwxyz"
	const holdID, holdLink = "ponmlkjihgfedcba9876543210", "zyxwvutsrqponmlkjihgfedcba"
	const caller, holder = "caller@visitor.example", "holder@visitor.example"
	files, err := fs.Glob(scheduler.Migrations(), "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	hour := func(n int) time.Time { return callStart.Add(time.Duration(n) * time.Hour) }
	// record writes what a release with that many migrations did: hours, a call
	// with its event, a hold with its waiting email, and a count of each kind.
	record := func(ctx context.Context, tx *sql.Tx, migrations int) error {
		var failed error
		exec := func(q string, args ...any) {
			_, err := tx.ExecContext(ctx, q, args...)
			failed = errors.Join(failed, err)
		}
		now := runInstant.UnixMilli()
		for n := range 4 {
			exec("INSERT INTO times (start) VALUES (?)", hour(n).UnixMilli())
		}
		const booking = "INSERT INTO bookings (id, link, start, state, live, hold_ends, event, reminded, name, email, email_key, phone, note, zone) VALUES (?, ?, ?, ?, 1, ?, ?, 0, 'Dana Reed', ?, ?, '', '', 'America/Chicago')"
		exec(booking, callID, callLink, hour(0).UnixMilli(), store.Scheduled, now, 1, caller, caller)
		exec(booking, holdID, holdLink, hour(1).UnixMilli(), store.Held, runInstant.Add(time.Hour).UnixMilli(), 0, holder, holder)
		exec("INSERT INTO mails (kind, booking, attempts, due) VALUES (?, ?, 0, ?)", store.MailConfirm, holdID, now)
		exec("INSERT INTO counted (kind, address, at) VALUES ('request', '192.0.2.7', ?), ('email', '', ?)", now, now)
		if migrations > 1 {
			exec("UPDATE bookings SET fix = 'fix-of-' || id")
			exec("UPDATE bookings SET meet_url = ? WHERE id = ?", ownMeetURL, callID)
			// One this release does not have, due before the other.
			exec("INSERT INTO mails (kind, booking, attempts, due) VALUES ('owner-moved', ?, 0, ?)", callID, now-1)
		}
		return failed
	}
	for _, migrations := range []int{1, len(files) - 1} {
		for direction, schema := range map[string]fs.FS{"before an upgrade": firstMigrations(t, migrations), "after going back": scheduler.Migrations()} {
			t.Run(fmt.Sprintf("%d migrations %s", migrations, direction), func(t *testing.T) {
				r := newRig(t)
				r.env["SCHEDULER_REQUESTS_PER_HOUR"], r.env["SCHEDULER_EMAILS_PER_DAY"] = "1", "2"
				r.database(t, schema, func(ctx context.Context, d *db.DB) error {
					return d.Write(ctx, func(tx *sql.Tx) error { return record(ctx, tx, migrations) })
				})
				r.google.put(callID, hour(0))
				r.start(t)
				r.passed(t, 1)
				r.assertEarlier(t, hour, map[int]tools.Person{0: {ID: callID, Email: caller}, 1: {ID: holdID, Email: holder}})

				// The waiting email goes out, and its link confirms the hold.
				if link := r.linkTo(t, holder); link != holdLink {
					t.Fatalf("the waiting email has the link %s", link)
				}
				r.press(t, "/visitor/confirm", holdLink)
				r.holds(t, hour(1), store.Scheduled)
				if migrations > 1 {
					if _, body, _ := r.do(t, http.MethodGet, "/visitor/video-call.ics?k="+callLink, nil, identity.Caller{}); !strings.Contains(body, ownMeetURL) {
						t.Errorf("the call lost its Meet link: %s", body)
					}
				}
				// One request of the one, then one email of the two, were counted.
				for _, ask := range []struct{ address, state string }{
					{"192.0.2.7", visitorcalls.StateTooMany}, {"192.0.2.8", visitorcalls.StateCheckEmail}, {"192.0.2.9", visitorcalls.StateTooMany},
				} {
					r.address = ask.address
					if answer := r.request(t, hour(2), typedAs(ask.address+"@visitor.example")); answer["state"] != ask.state {
						t.Errorf("the request from %s is answered %v; want %s", ask.address, answer, ask.state)
					}
				}
			})
		}
	}
}

// firstMigrations returns the first n migrations, the schema of an earlier
// release.
func firstMigrations(t *testing.T, n int) fs.FS {
	t.Helper()
	files, err := fs.Glob(scheduler.Migrations(), "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	earlier := fstest.MapFS{}
	for _, name := range files[:n] {
		body, err := fs.ReadFile(scheduler.Migrations(), name)
		if err != nil {
			t.Fatal(err)
		}
		earlier[name] = &fstest.MapFile{Data: body}
	}
	return earlier
}

// R-IOP2-E8QC
func TestRunUsesARefusalAnEarlierReleaseRecorded(t *testing.T) {
	const refused, failed = "0123456789abcdefghijklmnop", "ponmlkjihgfedcba9876543210"
	files, err := fs.Glob(scheduler.Migrations(), "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for direction, schema := range map[string]fs.FS{"before an upgrade": firstMigrations(t, len(files)-1), "after going back": scheduler.Migrations()} {
		t.Run(direction, func(t *testing.T) {
			r := newRig(t)
			now := callStart.Add(-20 * time.Hour)
			r.clock(now)
			// Two calls whose scheduled email waits, which Gmail refused for the
			// first of them, each step in the order an earlier release took it.
			r.database(t, schema, func(ctx context.Context, d *db.DB) error {
				return d.Write(ctx, func(tx *sql.Tx) error {
					var failure error
					exec := func(q string, args ...any) {
						_, err := tx.ExecContext(ctx, q, args...)
						failure = errors.Join(failure, err)
					}
					for n, id := range []string{refused, failed} {
						exec("INSERT INTO bookings (id, link, start, state, live, hold_ends, event, reminded, name, email, email_key, phone, note, zone) VALUES (?, 'link-of-' || ?, ?, ?, 1, ?, 1, 0, 'Dana Reed', ? || '@visitor.example', ?, '', '', 'America/Chicago')",
							id, id, callStart.Add(time.Duration(n)*time.Hour).UnixMilli(), store.Scheduled, now.UnixMilli(), id, id)
						exec("INSERT INTO mails (kind, booking, attempts, due) VALUES (?, ?, 0, ?)", store.MailScheduled, id, now.UnixMilli())
						exec("UPDATE mails SET attempts = 6, due = ? WHERE booking = ?", now.Add(time.Hour).UnixMilli(), id)
					}
					exec("UPDATE bookings SET not_sent = 1 WHERE id = ?", refused)
					return failure
				})
			})
			r.google.put(refused, callStart)
			r.google.put(failed, callStart.Add(time.Hour))
			r.start(t)
			r.passed(t, 1)
			// The reminder waits for an email that only failed, not for the refused.
			r.assertRecorded(t, []recorded{{trail.MailFinished, telemetry.Attrs{"booking": refused, "kind": store.MailReminder, "result": "sent", "attempts": int64(1)}}}, trail.MailFinished)
		})
	}
}

// assertEarlier proves that the first four hours are open, those with a person
// taken by them and the others free.
func (r *rig) assertEarlier(t *testing.T, hour func(int) time.Time, people map[int]tools.Person) {
	t.Helper()
	times := r.times(t)
	for n := range 4 {
		got, state := times[when.ID(hour(n))], []string{calls.Scheduled, calls.Held, calls.Open, calls.Open}[n]
		var id, email string
		if got.Call != nil {
			id, email = got.Call.ID, got.Call.Email
		}
		if !got.Opened || got.State != state || id != people[n].ID || email != people[n].Email {
			t.Fatalf("hour %d is %+v with %+v; want %s, %+v", n, got, got.Call, state, people[n])
		}
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// replaceTransport puts f in place of the process's default transport.
func replaceTransport(t *testing.T, f transportFunc) {
	t.Helper()
	previous := http.DefaultTransport
	http.DefaultTransport = f
	t.Cleanup(func() { http.DefaultTransport = previous })
}

// contents returns what a folder holds, by path, and when it was changed.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	files := os.DirFS(dir)
	err := fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		var body []byte
		if !entry.IsDir() {
			if body, err = fs.ReadFile(files, path); err != nil {
				return err
			}
		}
		found[path] = fmt.Sprintf("%s %s %q", info.Mode(), info.ModTime(), body)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// R-52XD-MQHS
func TestRunWithoutAClientReachesTheRealGoogle(t *testing.T) {
	r := newRig(t)
	// A stand-in's folder that would refuse everything and block the hour.
	folder := filepath.Join(r.p.Dir, "state", sandboxGoogle)
	conflict := fmt.Sprintf(`{"start":{"dateTime":%q},"end":{"dateTime":%q}}`, callStart.Format(time.RFC3339), callStart.Add(time.Hour).Format(time.RFC3339))
	if err := errors.Join(
		os.MkdirAll(filepath.Join(folder, "events"), 0o700),
		os.WriteFile(filepath.Join(folder, "events", "conflict1.json"), []byte(conflict), 0o600),
		os.WriteFile(filepath.Join(folder, "refuse"), []byte("outage token calendar gmail"), 0o600),
	); err != nil {
		t.Fatal(err)
	}
	before := contents(t, folder)

	// The client DefaultHTTP returns goes through the process's default
	// transport, which this test stands a fake Google in for.
	unbounded := atomic.Bool{}
	replaceTransport(t, func(req *http.Request) (*http.Response, error) {
		if end, ok := req.Context().Deadline(); !ok || time.Until(end) > cli.ExchangeTimeout {
			unbounded.Store(true)
		}
		return r.google.RoundTrip(req)
	})

	r.p.HTTP = nil
	r.start(t)
	r.passed(t, 1)
	if state := r.list(t).Google.State; state != calls.GoogleWorking {
		t.Fatalf("Google is %q", state)
	}
	if r.google.count(isToken) == 0 || r.google.count(isList) == 0 {
		t.Fatal("Google was not asked for a token and the list")
	}
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, map[string]string{"name": "Dana Reed", "email": "dana@visitor.example"})
	link := linkIn(t, r.sentTo(t, 1)[0])
	r.press(t, "/visitor/confirm", link)
	r.holds(t, callStart, store.Scheduled)
	r.sentTo(t, 3)
	if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q", code, r.errout.String())
	}
	if unbounded.Load() {
		t.Fatal("a request to Google had not the time limit of DefaultHTTP")
	}
	if after := contents(t, folder); !maps.Equal(before, after) {
		t.Fatalf("the stand-in's folder went from %v to %v", before, after)
	}
}

// R-KCJK-VMC4
func TestRunWithoutASinkReachesTelemetrysSocket(t *testing.T) {
	// Of a nil Sink and the one it stands for, the events reach the socket that
	// the services file of the process's own environment names.
	for name, sink := range map[string]telemetry.Sink{"nil": nil, "the socket's": telemetry.NewSocketSink()} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			t.Setenv(services.Variable, servicesFile(t, entry(telemetry.ServiceName, "", serveSocket(t, "telemetry", telemetry.IngestHandler(r.sink)))))
			r.p.Sink = sink
			r.start(t)
			r.passed(t, 1)
			r.stop(t)
			if reason := assertTrailEnds(t, r); reason != stopReason {
				t.Fatalf("the trail's reason is %v", reason)
			}
			if len(r.sink.named("google.called")) != r.google.count(anyRequest) {
				t.Fatalf("the trail is\n%s", r.trail())
			}
		})
	}
}

// R-KEZD-N5TI
func TestRunWithoutADirWorksInTheWorkingDirectory(t *testing.T) {
	r := newRig(t)
	dir := r.p.Dir
	r.records(t, func(ctx context.Context, s *store.Store) error {
		_, err := s.Open(ctx, []time.Time{callStart})
		return err
	})
	// A stand-in for Google there is told to refuse the calendar.
	folder := filepath.Join(dir, "state", sandboxGoogle)
	if err := errors.Join(os.MkdirAll(folder, 0o700), os.WriteFile(filepath.Join(folder, "refuse"), []byte("calendar"), 0o600)); err != nil {
		t.Fatal(err)
	}
	code, status, _ := command(t, dir, "db", "status")
	if _, none, _ := command(t, t.TempDir(), "db", "status"); code != cli.ExitSuccess || status == none {
		t.Fatalf("db status = %d, %q; without a database %q", code, status, none)
	}

	t.Chdir(dir)
	if code, got, errout := command(t, "", "db", "status"); code != cli.ExitSuccess || got != status {
		t.Errorf("db status = %d, %q, %q; want %q", code, got, errout, status)
	}
	r.p.Dir, r.p.HTTP, r.env["IKIGENBA_SANDBOX"] = "", nil, "1"
	r.start(t)
	r.passed(t, 1)
	if list := r.list(t); len(list.Times) != 1 || list.Times[0].Time != when.ID(callStart) || list.Google.State != calls.GoogleRefusing {
		t.Fatalf("the run lists %+v", list)
	}
}

// R-EPNN-JLX5
func TestRunInASandboxUsesTheStandIn(t *testing.T) {
	for _, value := range []string{"1", ""} {
		t.Run("set to "+strconv.Quote(value), func(t *testing.T) {
			r := newRig(t)
			r.env["IKIGENBA_SANDBOX"] = value
			r.p.HTTP = nil
			var outside atomic.Int32
			replaceTransport(t, func(*http.Request) (*http.Response, error) {
				outside.Add(1)
				return nil, errors.New("a request left the sandbox")
			})
			files := os.DirFS(filepath.Join(r.p.Dir, "state", sandboxGoogle))
			// The trail rings after each answer of Google's, whose file is then there.
			file := func(path string) (body []byte) {
				t.Helper()
				r.bell.wait(t, path, func() bool {
					var err error
					body, err = fs.ReadFile(files, path)
					return err == nil
				})
				return body
			}

			r.start(t)
			r.passed(t, 1)
			if state := r.list(t).Google.State; state != calls.GoogleWorking {
				t.Fatalf("Google is %q", state)
			}
			r.open(t, "2027-01-07", "2027-01-07", 10, 11)
			r.hold(t, callStart, typed())
			link := linkIn(t, file("mails/000001.eml"))
			r.press(t, "/visitor/confirm", link)
			r.holds(t, callStart, store.Scheduled)
			event := "events/" + r.times(t)[when.ID(callStart)].Call.ID + ".json"
			file(event)
			r.press(t, "/visitor/cancel", link)
			r.holds(t, callStart, "")
			r.bell.wait(t, "the event's removal", func() bool {
				var kept struct{ Status string }
				body, err := fs.ReadFile(files, event)
				return err == nil && json.Unmarshal(body, &kept) == nil && kept.Status == "cancelled"
			})
			if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
				t.Fatalf("Run = %d, %q", code, r.errout.String())
			}
			if n := outside.Load(); n != 0 {
				t.Fatalf("%d requests left the sandbox", n)
			}
		})
	}
}

// assertTokenRequest proves that a request asks for a token as Google
// documents it for a service account, for the run's key and account at a time.
func assertTokenRequest(t *testing.T, r seenRequest, at time.Time) {
	t.Helper()
	form, err := url.ParseQuery(string(r.Body))
	if err != nil {
		t.Fatal(err)
	}
	if r.Method != http.MethodPost || r.URL != google.AccessURL || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" ||
		form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		t.Fatalf("%s %s, a grant of the type %q", r.Method, r.URL, form.Get("grant_type"))
	}
	header, claims, ok := signed(r.assertion())
	if !ok {
		t.Fatal("the statement is not signed with the key")
	}
	var head struct{ Alg string }
	var says struct {
		Iss, Sub, Scope, Aud string
		Iat, Exp             int64
	}
	if err := errors.Join(json.Unmarshal(header, &head), json.Unmarshal(claims, &says)); err != nil {
		t.Fatal(err)
	}
	scopes := strings.Fields(says.Scope)
	slices.Sort(scopes)
	if head.Alg != "RS256" || says.Iss != signer || says.Sub != account || says.Aud != google.AccessURL ||
		!slices.Equal(scopes, []string{google.CalendarScope, google.MailScope}) ||
		says.Iat > at.Unix() || says.Exp <= at.Unix() || says.Exp-says.Iat > 3600 {
		t.Fatalf("at %d the statement says %s %s", at.Unix(), header, claims)
	}
}

// R-ZITE-3GIG R-SEAQ-VL9B
func TestRunAsksForTokensAsItsSettingsSay(t *testing.T) {
	r := newRig(t)
	r.start(t)
	r.passed(t, 1)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	// Each hour the token is spent, and another's request leads to the next.
	at := []time.Time{runInstant, runInstant.Add(time.Hour), runInstant.Add(2 * time.Hour), runInstant.Add(3 * time.Hour)}

	r.clock(at[1])
	stranger := identity.Caller{UserID: "user-stranger", Email: "stranger@visitor.example"}
	if answer, err := r.tryAsk("/visitor/hold", siteOrigin, details(callStart, typed()), stranger); err != nil || answer["state"] != visitorcalls.StateCheckEmail {
		t.Fatalf("the request is answered %v, %v", answer, err)
	}
	r.holds(t, callStart, store.Held)
	link := linkIn(t, r.sentTo(t, 1)[0])

	r.clock(at[2])
	if answer, err := r.tryAsk("/visitor/confirm", siteOrigin, map[string]string{"secret": link}, owner); err != nil || answer["state"] != visitorcalls.StateScheduled {
		t.Fatalf("the confirmation is answered %v, %v", answer, err)
	}
	r.holds(t, callStart, store.Scheduled)
	r.sentTo(t, 3)

	r.clock(at[3])
	r.call(t, "cancel_call", map[string]string{"call": r.times(t)[when.ID(callStart)].Call.ID})
	r.bell.wait(t, "the event's removal", func() bool { return r.google.held() == 0 })
	r.sentTo(t, 5)
	r.stop(t)

	asked := r.google.seen(isToken)
	if len(asked) != len(at) {
		t.Fatalf("%d token requests; want %d", len(asked), len(at))
	}
	for i, request := range asked {
		assertTokenRequest(t, request, at[i])
	}
}

// R-ZITE-3GIG
func TestRunFollowsNoRedirectForAToken(t *testing.T) {
	r := newRig(t)
	r.google.set(func(req *http.Request, _ []byte) (*http.Response, error) {
		// This status has a client that follows it send the statement again.
		resp := answer(req, http.StatusTemporaryRedirect, nil)
		resp.Header.Set("Location", elsewhere)
		return resp, nil
	})
	r.start(t)
	r.passed(t, 1)
	r.stop(t)
	if tokens, all := r.google.count(isToken), r.google.count(anyRequest); tokens == 0 || all != tokens {
		t.Fatalf("%d requests for a token and %d elsewhere", tokens, all-tokens)
	}
}

// R-KDRH-9E2T
func TestRunNilAfterIsTimeAfter(t *testing.T) {
	r := newRig(t)
	delete(r.env, "NOTIFY_SOCKET")
	r.p.After = nil
	r.google.slow = true
	told := r.withCampaigns(t, knowing)
	var held store.Booking
	r.records(t, func(ctx context.Context, s *store.Store) error {
		if _, err := s.Open(ctx, []time.Time{callStart}); err != nil {
			return err
		}
		var err error
		held, err = s.Hold(ctx, store.Request{Start: callStart, Name: visitor.name, Email: visitor.email, Zone: "America/Chicago", Tracking: visitor.tracking})
		return err
	})
	// The bubble's clock runs through every wait at once.
	synctest.Test(t, func(t *testing.T) {
		ln := &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
		r.p.Inherit = func(uintptr) (net.Listener, error) { return ln, nil }
		begun := time.Now()
		var lists []time.Duration
		r.google.set(func(req *http.Request, _ []byte) (*http.Response, error) {
			if isList(seenRequest{Method: req.Method, URL: req.URL.String()}) {
				lists = append(lists, time.Since(begun))
			}
			return nil, nil
		})
		ctx, cancel := context.WithTimeout(context.Background(), 2*calls.Every+calls.Every/2)
		defer cancel()
		done := make(chan int, 1)
		go func() { done <- cli.Run(ctx, r.p) }()

		// Once the first pass has ended a Confirm waits for its Meet link, and
		// then campaigns is told.
		synctest.Wait()
		client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: ln.dial}}
		asked := time.Now()
		resp, err := client.Post("http://scheduler.example.test/visitor/confirm", "application/json", strings.NewReader(`{"secret":"`+held.Link+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		var answer struct{ State string }
		if err := errors.Join(json.NewDecoder(resp.Body).Decode(&answer), resp.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(asked); answer.State != visitorcalls.StateScheduled || took != google.LinkWait {
			t.Errorf("the confirmation is answered %s after %s", answer.State, took)
		}
		if code := <-done; code != cli.ExitSuccess {
			t.Errorf("Run = %d, %q", code, r.errout.String())
		}
		// The Confirm read it too, at the time of the first pass.
		if got, want := slices.Compact(lists), []time.Duration{0, calls.Every, 2 * calls.Every}; !slices.Equal(got, want) {
			t.Errorf("the calendar was read at %v; want %v", got, want)
		}
	})
	if told.told() != 1 {
		t.Errorf("campaigns was told %d times", told.told())
	}
}

// pipeListener takes the connections made with dial, which are all in memory,
// so that a bubble's clock can run while one waits.
type pipeListener struct {
	conns  chan net.Conn
	once   sync.Once
	closed chan struct{}
}

func (l *pipeListener) dial(context.Context, string, string) (net.Conn, error) {
	near, far := net.Pipe()
	select {
	case l.conns <- far:
		return near, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) Close() error { l.once.Do(func() { close(l.closed) }); return nil }
func (*pipeListener) Addr() net.Addr { return &net.UnixAddr{Net: "unix"} }

// R-3NRT-90MS
func TestRunTellsItIsReady(t *testing.T) {
	for _, named := range []bool{true, false} {
		t.Run(fmt.Sprint("a socket named: ", named), func(t *testing.T) {
			r := newRig(t)
			r.env["DRAIN_SECONDS"] = "1"
			r.google.set(func(req *http.Request, _ []byte) (*http.Response, error) {
				<-req.Context().Done()
				return nil, req.Context().Err()
			})
			if named {
				r.start(t)
			} else {
				delete(r.env, "NOTIFY_SOCKET")
				r.launch()
			}
			r.calendar(t) // is answered
			r.stop(t)
			assertNoNotification(t, r.notify)
		})
	}
}

// waitTool adds a tool that answers once its request's context is done or let
// is closed, and tells of both ends.
func waitTool(r *rig, let <-chan struct{}) (entered chan struct{}, abandoned *atomic.Int32) {
	entered, abandoned = make(chan struct{}, 1), new(atomic.Int32)
	build := r.p.MCP
	r.p.MCP = func(w *telemetry.Writer) *mcp.Server {
		s := build(w)
		mcp.AddTool(s, mcp.Tool[struct{}, struct{}]{Name: "wait", Description: "Wait.", Effect: mcp.Read, Handler: func(ctx context.Context, _ identity.Caller, _ struct{}) (struct{}, error) {
			entered <- struct{}{}
			select {
			case <-ctx.Done():
				abandoned.Add(1)
				r.bell.ring()
			case <-let:
			}
			return struct{}{}, nil
		}})
		return s
	}
	return entered, abandoned
}

// beginWait calls the tool in a goroutine, which tells how the call ended, and
// waits until the request is being answered.
func (r *rig) beginWait(t *testing.T, entered <-chan struct{}) <-chan error {
	t.Helper()
	ended := make(chan error, 1)
	go func() {
		_, err := r.mcp.CallTool(context.Background(), owner, "wait", json.RawMessage(`{}`))
		ended <- err
	}()
	select {
	case <-entered:
	case <-time.After(patience):
		t.Fatal("the request was not received")
	}
	return ended
}

// unsetDrain is how long a stop that did not go by DRAIN_SECONDS would take.
// Any less may be a busy machine.
const unsetDrain = 5 * time.Second

type closeObserver struct {
	net.Listener
	once   sync.Once
	closed chan struct{}
}

func (l *closeObserver) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() { close(l.closed) })
	return err
}

// R-7O3O-ILQ2 R-7PBK-WDGR
func TestRunCutsOffUnfinishedRequests(t *testing.T) {
	r := newRig(t)
	r.env["DRAIN_SECONDS"] = "1"
	entered, abandoned := waitTool(r, nil)
	r.start(t)
	ended := r.beginWait(t, entered)
	asked := time.Now()
	code := r.stop(t)
	if took := time.Since(asked); took < time.Second || took >= unsetDrain {
		t.Fatalf("the stop took %s; DRAIN_SECONDS is 1", took)
	}
	<-ended
	r.bell.wait(t, "the request's context to be done", func() bool { return abandoned.Load() == 1 })
	if oneLine(t, r.errout.String()); code != cli.ExitServerFailed || r.out.String() != "" {
		t.Fatalf("Run = %d, %q", code, r.out.String())
	}
}

// R-7O3O-ILQ2 R-7PBK-WDGR
func TestRunLetsWorkInProgressFinish(t *testing.T) {
	r := newRig(t)
	let := make(chan struct{})
	entered, abandoned := waitTool(r, let)
	sending := make(chan struct{}, 1)
	r.google.set(func(req *http.Request, _ []byte) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/messages/send") {
			sending <- struct{}{}
			select {
			case <-let:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return nil, nil
	})
	closed := make(chan struct{})
	r.p.Inherit = func(uintptr) (net.Listener, error) { return &closeObserver{Listener: r.ln, closed: closed}, nil }
	r.start(t)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, map[string]string{"name": "Dana Reed", "email": "dana@visitor.example"})
	select {
	case <-sending:
	case <-time.After(patience):
		t.Fatal("no email was sent")
	}
	ended := r.beginWait(t, entered)
	r.cancel(errors.New(stopReason))
	select {
	case <-closed:
	case <-time.After(patience):
		t.Fatal("Run went on accepting")
	}
	if c, err := net.Dial("tcp", r.ln.Addr().String()); err == nil {
		_ = c.Close()
		t.Fatal("a connection was taken after the stop")
	}
	close(let)
	code := r.wait(t)
	if err := <-ended; err != nil || abandoned.Load() != 0 {
		t.Fatalf("the request in progress ended with %v; %d abandoned", err, abandoned.Load())
	}
	if len(r.google.sent()) != 1 {
		t.Fatal("the email was not sent")
	}
	if code != cli.ExitSuccess || r.out.String() != "" || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q, %q", code, r.out.String(), r.errout.String())
	}
}

// R-7O3O-ILQ2 R-7PBK-WDGR R-RG4R-J136
func TestRunStopsItsEngineBeforeItsTrail(t *testing.T) {
	r := newRig(t)
	r.env["DRAIN_SECONDS"] = "1"
	sending := make(chan struct{}, 1)
	r.google.set(func(req *http.Request, _ []byte) (*http.Response, error) {
		if !strings.HasSuffix(req.URL.Path, "/messages/send") {
			return nil, nil
		}
		sending <- struct{}{}
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	r.start(t)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, map[string]string{"name": "Dana Reed", "email": "dana@visitor.example"})
	select {
	case <-sending:
	case <-time.After(patience):
		t.Fatal("no email was sent")
	}
	// The email goes on until the drain is over and the engine gives it up,
	// and what it came to still precedes the trail's last event.
	asked := time.Now()
	code := r.stop(t)
	if took := time.Since(asked); took < time.Second || took >= unsetDrain {
		t.Fatalf("the stop took %s; DRAIN_SECONDS is 1", took)
	}
	if code != cli.ExitSuccess || r.out.String() != "" || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q, %q", code, r.out.String(), r.errout.String())
	}
	given := 0
	for _, e := range r.sink.named("google.called") {
		if e.Attrs["operation"] == "messages.send" {
			given++
		}
	}
	if given != 1 {
		t.Fatalf("%d sends in the trail; want the one given up", given)
	}
	if reason := assertTrailEnds(t, r); reason != stopReason {
		t.Fatalf("the trail's reason is %v", reason)
	}
}

// refusingSink fails the first deliveries it is asked for.
type refusingSink struct {
	*ringingSink
	refusals atomic.Int32
}

func (s *refusingSink) Deliver(ctx context.Context, e telemetry.Event) error {
	if s.refusals.Add(-1) >= 0 {
		return errors.New("not now")
	}
	return s.ringingSink.Deliver(ctx, e)
}

// R-K7NZ-CJDC
func TestRunPausesItsTrailWithSleep(t *testing.T) {
	r := newRig(t)
	sink := &refusingSink{ringingSink: r.sink}
	sink.refusals.Store(2)
	r.p.Sink = sink
	pauses := make(chan time.Duration, 8)
	r.p.Sleep = func(_ context.Context, d time.Duration) { pauses <- d }
	r.start(t)
	r.bell.wait(t, "the refused event's delivery", func() bool { return len(r.sink.named("service.started")) == 1 })
	r.stop(t)
	close(pauses)
	if n := len(pauses); n != 2 {
		t.Fatalf("%d pauses between three attempts", n)
	}
}

// R-LL03-9UM7
func TestRunGoesByItsSettings(t *testing.T) {
	const site, standing = "https://ada.example.net", "https://meet.example.com/standing"
	ada := identity.Caller{UserID: "user-ada", Email: "ada@owner.example"}
	r := newRig(t)
	maps.Copy(r.env, map[string]string{
		"SCHEDULER_OWNER_NAME": "Ada Marsh", "SCHEDULER_OWNER_EMAIL": ada.Email, "SCHEDULER_OWNER_PHONE": "(612) 555-0142",
		"SCHEDULER_MEET_URL": standing, "SCHEDULER_HOURS": "20-23", "SCHEDULER_DAYS": "saturday-sunday", "SCHEDULER_TIME_ZONE": "Asia/Tokyo",
		"SCHEDULER_NOTICE_DAYS": "6", "SCHEDULER_SITE_URL": site + "/calls/",
	})
	// It is Tuesday the 5th in Tokyo, so the first weekend is too soon.
	soon := time.Date(2027, 1, 10, 11, 0, 0, 0, time.UTC)
	later := time.Date(2027, 1, 16, 11, 0, 0, 0, time.UTC)
	// A call of a release that made no link of its own has the standing one.
	var old store.Booking
	r.records(t, func(ctx context.Context, s *store.Store) error {
		start := later.Add(24 * time.Hour)
		_, err := s.Open(ctx, []time.Time{start})
		if err != nil {
			return err
		}
		if old, err = s.Hold(ctx, store.Request{Start: start, Name: "Dana Reed", Email: "dana@visitor.example", Zone: "Asia/Tokyo"}); err != nil {
			return err
		}
		_, err = s.Schedule(ctx, old.ID, "", true)
		return err
	})
	r.start(t)
	r.passed(t, 1)

	change := func(tool string, end int) mcp.Result {
		t.Helper()
		args, err := json.Marshal(map[string]any{
			"from": "2027-01-05", "to": "2027-01-16", "start_hour": 20, "end_hour": end,
			"days": []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"},
		})
		if err != nil {
			t.Fatal(err)
		}
		result, err := r.mcp.CallTool(context.Background(), ada, tool, args)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if !change("open_times", 24).IsError() {
		t.Error("an hour past the last of the day was opened")
	}
	var want []string
	for _, day := range []time.Time{soon.AddDate(0, 0, -1), soon, later} {
		for hour := range 3 {
			want = append(want, when.ID(day.Add(time.Duration(hour)*time.Hour)))
		}
	}
	changed := func(tool string) {
		t.Helper()
		if got := decode[tools.ChangeResult](t, change(tool, 23)); got.Zone != "Asia/Tokyo" || !slices.Equal(got.Times, want) || got.Changed != len(want) {
			t.Fatalf("%s answered %+v; want all of %v", tool, got, want)
		}
	}
	changed("open_times")
	_, offered, _ := r.do(t, http.MethodGet, "/visitor/calendar", nil, identity.Caller{})
	if strings.Contains(offered, when.ID(soon)) || !strings.Contains(offered, when.ID(later)) {
		t.Errorf("visitors are offered %s", offered)
	}

	if answer := r.ask(t, "/visitor/hold", site, details(later, typed())); answer["state"] != visitorcalls.StateCheckEmail {
		t.Fatalf("the request is answered %v", answer)
	}
	email := strings.Join(partsOf(t, r.sentTo(t, 2)[1]), "\n") // after the owner's of the old call
	for _, value := range []string{"Ada Marsh", ada.Email, "(612) 555-0142", site + "/calls/"} {
		if !strings.Contains(email, value) {
			t.Errorf("the email does not hold %q", value)
		}
	}
	if _, body, _ := r.do(t, http.MethodGet, "/visitor/video-call.ics?k="+old.Link, nil, identity.Caller{}); !strings.Contains(body, standing) {
		t.Errorf("the calendar file does not hold the standing link: %s", body)
	}
	changed("close_times")
}

// R-LL03-9UM7
func TestRunHoldsVisitorsToItsSettings(t *testing.T) {
	const one, another = "192.0.2.10", "192.0.2.11"
	for _, tc := range []struct {
		setting string
		// Whether a second request is taken from another address while the
		// first hold stands, and a third from the first's once it is cancelled.
		beside, after bool
	}{
		{"SCHEDULER_REQUESTS_PER_HOUR", true, false},
		{"SCHEDULER_MAX_HOLDS", false, true},
		{"SCHEDULER_EMAILS_PER_DAY", false, false},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			r := newRig(t)
			r.env[tc.setting] = "1"
			r.start(t)
			r.open(t, "2027-01-07", "2027-01-07", 10, 13)
			ask := func(address string, hour int, email string, taken bool) {
				t.Helper()
				r.address = address
				start := callStart.Add(time.Duration(hour) * time.Hour)
				state, want := "", visitorcalls.StateTooMany
				if taken {
					state, want = store.Held, visitorcalls.StateCheckEmail
				}
				if answer := r.request(t, start, map[string]string{"name": "Visitor", "email": email}); answer["state"] != want {
					t.Fatalf("the request from %s is answered %v; want %s", address, answer, want)
				}
				r.holds(t, start, state)
			}
			ask(one, 0, "first@visitor.example", true)
			link := linkIn(t, r.sentTo(t, 1)[0])
			ask(another, 1, "second@visitor.example", tc.beside)
			r.press(t, "/visitor/cancel", link)
			r.holds(t, callStart, "")
			ask(one, 2, "third@visitor.example", tc.after)
		})
	}
}

type failedListener struct{ net.Listener }

func (failedListener) Accept() (net.Conn, error) {
	return nil, errors.New("the listener is gone\nfor good")
}

// R-7PBK-WDGR R-RG4R-J136
func TestRunListenerFailure(t *testing.T) {
	r := newRig(t)
	r.p.Inherit = func(uintptr) (net.Listener, error) { return failedListener{r.ln}, nil }
	code := cli.Run(context.Background(), r.p)
	if code != cli.ExitServerFailed || r.out.String() != "" || !strings.Contains(oneLine(t, r.errout.String()), "the listener is gone") {
		t.Fatalf("Run = %d, %q, %q", code, r.out.String(), r.errout.String())
	}
	assertTrailEnds(t, r)
}
