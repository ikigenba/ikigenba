package cli_test

import (
	"context"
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
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/events"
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

// R-32PU-T51Z R-S7YD-JXK1 R-7PBK-WDGR
func TestRunWorksThroughItsProcess(t *testing.T) {
	r := newRig(t)
	r.google.slow = true
	r.withCampaigns(t, func(string, string) (int, string) { return 0, "" })
	r.p.MCP = func(w *telemetry.Writer) *mcp.Server {
		return mcp.NewServer(mcp.ServerConfig{Name: "the-server-given", Version: "of-this-test", Telemetry: w})
	}
	r.start(t)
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

	r.open(t, "2027-01-06", "2027-01-08", 9, 11)
	body := details(callStart, typed())
	body["tracking"] = visitor.tracking
	if answer := r.ask(t, "/visitor/hold", siteOrigin, body); answer["state"] != visitorcalls.StateCheckEmail {
		t.Fatalf("the request is answered %v", answer)
	}
	secret := map[string]string{"secret": linkIn(t, r.sentTo(t, 1)[0])}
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

	r.bell.wait(t, "the bus told", func() bool { return len(r.bus.events()) == 1 })
	// Campaigns is silent, so only the timer ends what is asked of it.
	listed := make(chan error, 1)
	go func() {
		_, err := r.mcp.CallTool(context.Background(), owner, "list_times", json.RawMessage(`{}`))
		listed <- err
	}()
	r.expire(t, campaigns.FindWithin)
	if err := <-listed; err != nil {
		t.Fatal(err)
	}

	r.clock(callStart.Add(-store.StartingBefore))
	r.sentTo(t, 4) // the one Gmail was silent to and the one before the call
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
	all := r.sink.Events()
	if len(all) < 2 || all[0].Name != "service.started" || all[0].Attrs["version"] != r.p.Version || len(r.sink.named("service.started")) != 1 {
		t.Fatalf("the trail begins %+v", all)
	}
	last := all[len(all)-1]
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

// R-RFTO-X8AX
func TestAStartForgetsOldCounts(t *testing.T) {
	var dir string
	// run is a run at a time, over the records of those before.
	run := func(at time.Time) *rig {
		r := newRig(t)
		r.env["SCHEDULER_REQUESTS_PER_HOUR"] = "1"
		if dir == "" {
			dir = r.p.Dir
		}
		r.p.Dir = dir
		r.clock(at)
		r.start(t)
		return r
	}
	first := run(runInstant)
	first.open(t, "2027-01-07", "2027-01-07", 10, 12)
	first.hold(t, callStart, typed())
	first.stop(t)
	// taken says whether another request comes through at the time of the first,
	// where a count still kept stops it.
	taken := func() bool {
		r := run(runInstant)
		defer r.stop(t)
		return r.request(t, callStart.Add(time.Hour), typedAs("other@visitor.example"))["state"] == visitorcalls.StateCheckEmail
	}
	run(runInstant.Add(store.RequestWindow - time.Second)).stop(t)
	if taken() {
		t.Error("the count was gone before its time")
	}
	run(runInstant.Add(store.RequestWindow)).stop(t)
	if !taken() {
		t.Error("the count is kept past its time")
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
	if state := r.list(t).Calendar.State; state != calls.GoogleWorking {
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
			r.list(t)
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

// R-33XR-6WSO
func TestRunWithoutAnEventSinkReachesTheEventsAppsSocket(t *testing.T) {
	// Of a nil EventSink and the one it stands for, the events reach the socket
	// that the services file of the process's own environment names.
	for name, sink := range map[string]events.Sink{"nil": nil, "the socket's": events.NewSocketSink()} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			t.Setenv(services.Variable, servicesFile(t, entry(events.ServiceName, "", serveSocket(t, "events", events.EmitHandler(r.bus)))))
			r.p.EventSink = sink
			b := r.booked(t, callStart, visitor.email, "")
			r.start(t)
			r.press(t, "/visitor/cancel", b.Link)
			if code := r.stop(t); code != cli.ExitSuccess {
				t.Fatalf("Run = %d", code)
			}
			if got := r.bus.events(); len(got) != 1 || got[0].Name != trail.CallCancelled || got[0].Attrs["call"] != b.ID {
				t.Fatalf("the events app was brought %+v", got)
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
	if list := r.list(t); len(list.Times) != 1 || list.Times[0].Time != when.ID(callStart) || list.Calendar.State != calls.GoogleRefusing {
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
			if state := r.list(t).Calendar.State; state != calls.GoogleWorking {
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
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	// Each hour the token is spent, and another's request leads to the next, or
	// to two at once.
	asked := 0
	assertAsked := func(at time.Time) {
		t.Helper()
		all := r.google.seen(isToken)
		if len(all) == asked {
			t.Fatalf("no token was asked for at %s", at)
		}
		for _, request := range all[asked:] {
			assertTokenRequest(t, request, at)
		}
		asked = len(all)
	}
	assertAsked(runInstant)

	r.clock(runInstant.Add(time.Hour))
	stranger := identity.Caller{UserID: "user-stranger", Email: "stranger@visitor.example"}
	if answer, err := r.tryAsk("/visitor/hold", siteOrigin, details(callStart, typed()), stranger); err != nil || answer["state"] != visitorcalls.StateCheckEmail {
		t.Fatalf("the request is answered %v, %v", answer, err)
	}
	r.holds(t, callStart, store.Held)
	link := linkIn(t, r.sentTo(t, 1)[0])
	assertAsked(runInstant.Add(time.Hour))

	r.clock(runInstant.Add(2 * time.Hour))
	if answer, err := r.tryAsk("/visitor/confirm", siteOrigin, map[string]string{"secret": link}, owner); err != nil || answer["state"] != visitorcalls.StateScheduled {
		t.Fatalf("the confirmation is answered %v, %v", answer, err)
	}
	r.holds(t, callStart, store.Scheduled)
	r.sentTo(t, 3)
	assertAsked(runInstant.Add(2 * time.Hour))

	r.clock(runInstant.Add(3 * time.Hour))
	r.call(t, "cancel_call", map[string]string{"call": r.times(t)[when.ID(callStart)].Call.ID})
	r.bell.wait(t, "the event's removal", func() bool { return r.google.held() == 0 })
	r.sentTo(t, 5)
	r.stop(t)
	assertAsked(runInstant.Add(3 * time.Hour))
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
	r.list(t)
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
	r.withCampaigns(t, knowing)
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
		r.p.Now = func() time.Time { return runInstant.Add(time.Since(begun)) }
		reminded := callStart.Add(-store.RemindBefore).Sub(runInstant)
		ctx, cancel := context.WithTimeout(context.Background(), reminded+time.Hour)
		defer cancel()
		done := make(chan int, 1)
		go func() { done <- cli.Run(ctx, r.p) }()

		// A Confirm waits for its Meet link.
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
		// Campaigns is waited for, and answers what the code stands for.
		r.mcp = mcp.NewClient(mcp.ClientConfig{Endpoint: "http://scheduler.example.test/mcp", HTTPClient: client, Name: "run-tests", Version: "test"})
		if call := r.times(t)[when.ID(callStart)].Call; call == nil || call.Tracking == nil || call.Tracking.Label == nil || *call.Tracking.Label != visitor.label {
			t.Errorf("list_times answers the call %+v", call)
		}
		synctest.Wait()
		before := len(r.google.sent())
		time.Sleep(reminded - time.Since(begun) - time.Second)
		synctest.Wait()
		if n := len(r.google.sent()); n != before {
			t.Errorf("%d emails a second before the reminder is due; want %d", n, before)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if n := len(r.google.sent()); n != before+1 {
			t.Errorf("%d emails once it is due; want %d", n, before+1)
		}
		if code := <-done; code != cli.ExitSuccess {
			t.Errorf("Run = %d, %q", code, r.errout.String())
		}
	})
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

// R-32PU-T51Z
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

// R-32PU-T51Z
func TestRunPausesItsEventsWithSleep(t *testing.T) {
	r := newRig(t)
	b := r.booked(t, callStart, visitor.email, "")
	var refusals atomic.Int32
	refusals.Store(2)
	r.bus.set(func(context.Context) error {
		if refusals.Add(-1) >= 0 {
			return errors.New("not now")
		}
		return nil
	})
	pauses := make(chan time.Duration, 8)
	r.p.Sleep = func(_ context.Context, d time.Duration) { pauses <- d }
	r.start(t)
	r.press(t, "/visitor/cancel", b.Link)
	r.bell.wait(t, "the refused event's delivery", func() bool { return len(r.bus.events()) == 1 })
	r.stop(t)
	close(pauses)
	if n := len(pauses); n != 2 || len(r.bus.attempts()) != 3 {
		t.Fatalf("%d pauses between %d attempts", n, len(r.bus.attempts()))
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
		_, err = s.Schedule(ctx, old.ID, "", store.Sent)
		return err
	})
	r.start(t)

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
	email := strings.Join(partsOf(t, r.emailTo(t, visitor.email)), "\n")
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
