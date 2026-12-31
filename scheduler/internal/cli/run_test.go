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
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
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

// R-6RH6-UAOV R-S7YD-JXK1 R-7PBK-WDGR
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
	if answer := r.ask(t, "/visitor/confirm", siteOrigin, secret); answer["state"] != visitorcalls.StateScheduled || r.others() == 0 {
		t.Fatalf("the confirmation is answered %v after %d waits for the link", answer, r.others())
	}
	r.sentTo(t, 3)

	// Campaigns is silent, so only the timers end what is asked of it.
	r.bell.wait(t, "campaigns told", func() bool { return len(c.told()) == 1 })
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
	if n := len(r.google.sent()); n != 4 {
		t.Errorf("%d emails once a starting run has ended; want 4", n)
	}
	if code := r.stop(t); code != cli.ExitSuccess || r.out.String() != "" || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q, %q", code, r.out.String(), r.errout.String())
	}
	if told, sent := len(r.sink.named("google.called")), r.google.count(anyRequest); told != sent {
		t.Fatalf("%d requests to Google, %d through HTTP", told, sent)
	}
}

func assertTrailEnds(t *testing.T, r *rig) {
	t.Helper()
	events := r.sink.Events()
	if len(events) < 2 || events[0].Name != "service.started" || len(r.sink.named("service.started")) != 1 {
		t.Fatalf("the trail begins %+v", events)
	}
	last := events[len(events)-1]
	if last.Name != "service.stopping" || last.Attrs["reason"] != stopReason || len(r.sink.named("service.stopping")) != 1 {
		t.Fatalf("the trail ends %+v", last)
	}
}

// R-AWQN-1R97
func TestRunKeepsItsRecordsUnderDir(t *testing.T) {
	first := newRig(t)
	first.start(t)
	assertTree(t, first.p.Dir)
	first.open(t, "2027-01-07", "2027-01-07", 10, 11)
	assertTree(t, first.p.Dir)
	first.stop(t)
	assertTree(t, first.p.Dir)

	second := newRig(t)
	second.p.Dir = first.p.Dir
	second.start(t)
	times := second.times(t)
	if hour := times[when.ID(callStart)]; len(times) != 1 || !hour.Opened {
		t.Fatalf("the later run lists %v", times)
	}
	second.stop(t)
	assertTree(t, first.p.Dir)

	elsewhere := newRig(t)
	elsewhere.start(t)
	if times := elsewhere.times(t); len(times) != 0 {
		t.Fatalf("a run elsewhere lists %v", times)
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

// R-LHCE-4JE4 R-52XD-MQHS
func TestRunNilDefaults(t *testing.T) {
	r := newRig(t)
	t.Chdir(r.p.Dir)
	socket := serveSocket(t, "telemetry", telemetry.IngestHandler(r.sink))
	path := servicesFile(t, entry("connections", "", r.connections.name), entry("scheduler", ownBase, ""), entry(telemetry.ServiceName, "", socket))
	r.env[services.Variable] = path
	t.Setenv(services.Variable, path)

	// A stand-in's folder that would refuse everything and block the hour.
	folder := filepath.Join("state", sandboxGoogle)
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

	r.p.Dir, r.p.Unsetenv, r.p.Sink, r.p.After, r.p.HTTP = "", nil, nil, nil, nil
	r.start(t)
	// Every answer to list_times rings for the next look.
	r.bell.wait(t, "Google working", func() bool { return r.list(t).Google.State == calls.GoogleWorking })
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
	if _, err := os.Stat(filepath.Join("state", "scheduler.db")); err != nil {
		t.Fatalf("no database in the working directory: %v", err)
	}
	if len(r.sink.Events()) == 0 {
		t.Fatal("telemetry's socket got no event")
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
				_, err := fs.Stat(files, event)
				return errors.Is(err, fs.ErrNotExist)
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

// R-LHCE-4JE4
func TestRunNilAfterIsTimeAfter(t *testing.T) {
	r := newRig(t)
	delete(r.env, "NOTIFY_SOCKET")
	r.p.After = nil
	synctest.Test(t, func(t *testing.T) {
		ln := &idleListener{closed: make(chan struct{})}
		r.p.Inherit = func(uintptr) (net.Listener, error) { return ln, nil }
		// The bubble's clock runs through these passes at once.
		ctx, cancel := context.WithTimeout(context.Background(), 2*calls.Every+calls.Every/2)
		defer cancel()
		code := cli.Run(ctx, r.p)
		if lists := r.google.count(isList); code != cli.ExitSuccess || lists != 3 {
			t.Fatalf("Run = %d; %d passes read the calendar", code, lists)
		}
	})
}

// idleListener accepts nothing until it is closed.
type idleListener struct {
	once   sync.Once
	closed chan struct{}
}

func (l *idleListener) Accept() (net.Conn, error) { <-l.closed; return nil, net.ErrClosed }
func (l *idleListener) Close() error              { l.once.Do(func() { close(l.closed) }); return nil }
func (*idleListener) Addr() net.Addr              { return &net.UnixAddr{Net: "unix"} }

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
	if took := time.Since(asked); took < time.Second || took > 4*time.Second {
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

// R-7O3O-ILQ2 R-7PBK-WDGR R-GTDU-23EY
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
	if took := time.Since(asked); took < time.Second || took > 4*time.Second {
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
	assertTrailEnds(t, r)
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

// R-6RH6-UAOV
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
		_, err = s.Schedule(ctx, old.ID, "")
		return err
	})
	r.start(t)
	r.passed(t, 1)

	open := func(end int) mcp.Result {
		t.Helper()
		args, err := json.Marshal(map[string]any{
			"from": "2027-01-05", "to": "2027-01-16", "start_hour": 20, "end_hour": end,
			"days": []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"},
		})
		if err != nil {
			t.Fatal(err)
		}
		result, err := r.mcp.CallTool(context.Background(), ada, "open_times", args)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if !open(24).IsError() {
		t.Error("an hour past the last of the day was opened")
	}
	var want []string
	for _, day := range []time.Time{soon.AddDate(0, 0, -1), soon, later} {
		for hour := range 3 {
			want = append(want, when.ID(day.Add(time.Duration(hour)*time.Hour)))
		}
	}
	if got := decode[tools.ChangeResult](t, open(23)); !slices.Equal(got.Times, want) {
		t.Fatalf("opened %v; want %v", got.Times, want)
	}
	_, offered, _ := r.do(t, http.MethodGet, "/visitor/calendar", nil, identity.Caller{})
	if strings.Contains(offered, when.ID(soon)) || !strings.Contains(offered, when.ID(later)) {
		t.Errorf("visitors are offered %s", offered)
	}

	if answer := r.ask(t, "/visitor/hold", site, details(later, typed())); answer["state"] != visitorcalls.StateCheckEmail {
		t.Fatalf("the request is answered %v", answer)
	}
	email := strings.Join(partsOf(t, r.sentTo(t, 1)[0]), "\n")
	for _, value := range []string{"Ada Marsh", ada.Email, "(612) 555-0142", site + "/calls/"} {
		if !strings.Contains(email, value) {
			t.Errorf("the email does not hold %q", value)
		}
	}
	if _, body, _ := r.do(t, http.MethodGet, "/visitor/video-call.ics?k="+old.Link, nil, identity.Caller{}); !strings.Contains(body, standing) {
		t.Errorf("the calendar file does not hold the standing link: %s", body)
	}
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

// R-7PBK-WDGR
func TestRunListenerFailure(t *testing.T) {
	r := newRig(t)
	r.p.Inherit = func(uintptr) (net.Listener, error) { return failedListener{r.ln}, nil }
	code := cli.Run(context.Background(), r.p)
	if code != cli.ExitServerFailed || r.out.String() != "" || !strings.Contains(oneLine(t, r.errout.String()), "the listener is gone") {
		t.Fatalf("Run = %d, %q, %q", code, r.out.String(), r.errout.String())
	}
}

// visitor is a made-up person every value of whom would be seen in a trail.
var visitor = struct{ name, email, phone, digits, note, tracking, candidate, label string }{
	"Zebulon Quackenbush", "zebulon.q@visitor.example", "(612) 555-0177", "6125550177", "Bring the lighthouse ledger",
	"madeupcodemadeupcodemade22", "nightingale-tools-of-duluth", "The marmalade letter",
}

// typed is what the visitor types into the form.
func typed() map[string]string {
	return map[string]string{"name": visitor.name, "email": visitor.email, "phone": visitor.phone, "note": visitor.note}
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

// assertNothingShown looks for everything private in the events and on Stderr.
func assertNothingShown(t *testing.T, r *rig, minted ...string) {
	t.Helper()
	shown := r.errout.String()
	for _, e := range r.sink.Events() {
		shown += fmt.Sprintf("\n%s %s %s %v", e.Name, e.RequestID, e.User, e.Attrs)
	}
	if r.google.count(isToken) == 0 {
		t.Fatal("no statement was signed")
	}
	shown = strings.ToLower(shown)
	private := append([]string{"zebulon", "quackenbush", visitor.email, "visitor.example", visitor.phone, "555-0177", visitor.digits, "lighthouse", visitor.tracking, visitor.candidate, visitor.label, "nightingale", "marmalade", "meet.example.com", "abc-defg-hij", "own-link-xyz", "made-link"}, minted...)
	private = append(private, secrets(r)...)
	for _, text := range private {
		for _, spelled := range []string{text, url.QueryEscape(text)} {
			if strings.Contains(shown, strings.ToLower(spelled)) {
				t.Errorf("%q is shown", text)
			}
		}
	}
}

// visitOldAddresses sends a link and a correcting secret to the addresses that
// forward to the site, with what the form of a page once drawn there held, and
// proves that each forwards.
func visitOldAddresses(t *testing.T, r *rig, link, fix string) {
	t.Helper()
	form := url.Values{"zone": {"America/Chicago"}}
	for name, value := range typed() {
		form.Set(name, value)
	}
	for _, secret := range []string{link, fix} {
		for _, path := range []string{
			"/?k=" + secret, "/confirm?k=" + secret, "/cancel?k=" + secret, "/video-call.ics?k=" + secret,
			"/details?" + url.Values{"time": {when.ID(callStart)}, "fix": {secret}}.Encode(),
		} {
			if status, _, _ := r.do(t, http.MethodGet, path, nil, identity.Caller{}); status != http.StatusFound {
				t.Fatalf("GET %s answers %d", path, status)
			}
			want := http.StatusSeeOther
			if strings.HasPrefix(path, "/video-call.ics") {
				want = http.StatusNotFound
			}
			if status, _, _ := r.do(t, http.MethodPost, path, form, identity.Caller{}); status != want {
				t.Fatalf("POST %s answers %d", path, status)
			}
		}
	}
}

// R-SEAQ-VL9B R-XPA6-83B4 R-HY4A-LYLT
func TestRunShowsNobodyInItsTrail(t *testing.T) {
	r := newRig(t)
	c := r.withCampaigns(t, knowing)
	r.start(t)
	r.passed(t, 1)
	r.open(t, "2027-01-07", "2027-01-07", 10, 12)
	// ask asks for an hour, correcting the hold of fix unless that is empty, and
	// returns the secret that corrects the new one.
	ask := func(start time.Time, person map[string]string, fix string) string {
		t.Helper()
		body := details(start, person)
		body["fix"], body["tracking"] = fix, visitor.tracking
		r.ask(t, "/visitor/details", siteOrigin, body)
		given, _ := r.ask(t, "/visitor/hold", siteOrigin, body)["fix"].(string)
		return given
	}
	mistyped := typed()
	mistyped["email"] = "wrong." + visitor.email
	first := ask(callStart, mistyped, "")
	r.holds(t, callStart, store.Held)
	dead := linkIn(t, r.sentTo(t, 1)[0])
	fix := ask(callStart, typed(), first)
	r.holds(t, callStart, store.Held)
	link := linkIn(t, r.sentTo(t, 2)[1])
	if first == "" || fix == "" || first == fix || link == dead {
		t.Fatal("the hold was not corrected")
	}
	visitOldAddresses(t, r, link, fix)
	r.holds(t, callStart, store.Held)
	// The address asks for another hour while it has a hold, and again
	// while it has a call.
	again := func(fix string) {
		t.Helper()
		ask(callStart.Add(time.Hour), typed(), fix)
		r.holds(t, callStart.Add(time.Hour), "")
	}
	again("")
	r.sentTo(t, 3)
	for _, secret := range []string{link, dead, fix} {
		r.press(t, "/visitor/booking", secret)
	}
	r.press(t, "/visitor/confirm", link)
	r.holds(t, callStart, store.Scheduled)
	r.sentTo(t, 5)
	again(fix)
	r.sentTo(t, 6)
	if r.google.held() != 1 {
		t.Fatal("the call is not on the calendar")
	}
	if status := r.file(t, link); status != http.StatusOK {
		t.Fatalf("the calendar file answers %d", status)
	}
	for _, secret := range []string{dead, fix} {
		r.file(t, secret)
	}
	// Another call's event is on the calendar before it is confirmed, with a
	// Meet link of its own.
	another := callStart.Add(time.Hour)
	other := typed()
	other["email"] = "other." + visitor.email
	otherFix := ask(another, other, "")
	r.holds(t, another, store.Held)
	otherLink := linkIn(t, r.sentTo(t, 7)[6])
	held := r.sink.named("booking.held")
	id, _ := held[len(held)-1].Attrs["booking"].(string)
	r.google.put(id, another)
	r.press(t, "/visitor/confirm", otherLink)
	r.holds(t, another, store.Scheduled)
	if scheduled := strings.Join(partsOf(t, r.sentTo(t, 9)[7]), "\n"); !strings.Contains(scheduled, ownMeetURL) {
		t.Fatalf("the call has not its event's link:\n%s", scheduled)
	}
	if status := r.file(t, otherLink); status != http.StatusOK {
		t.Fatalf("the calendar file answers %d", status)
	}
	r.do(t, http.MethodGet, "/owner", nil, owner)
	if from := r.times(t)[when.ID(callStart)].Call.Tracking; from == nil || from.State != tools.TrackingKnown ||
		from.Code != visitor.tracking || from.Candidate == nil || *from.Candidate != visitor.candidate || from.Label == nil || *from.Label != visitor.label {
		t.Fatalf("list_times tells of the call %+v", from)
	}
	r.clock(callStart.Add(-calls.RemindBefore))
	r.pass(t)
	r.sentTo(t, 10)
	r.ran(t, 1)
	r.clock(callStart.Add(-store.StartingBefore))
	r.run(t)
	r.sentTo(t, 11)
	r.press(t, "/visitor/cancel", link)
	r.holds(t, callStart, "")
	r.sentTo(t, 12)
	visitOldAddresses(t, r, dead, first)
	r.bell.wait(t, "the event's removal", func() bool { return r.google.held() == 1 })
	r.bell.wait(t, "campaigns told of the cancellation", func() bool { return len(c.told()) >= 3 })
	if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q", code, r.errout.String())
	}
	for name, n := range map[string]int{"booking.held": 3, "booking.scheduled": 2, "booking.cancelled": 2, "mail.finished": 12} {
		if got := len(r.sink.named(name)); got != n {
			t.Fatalf("%d %s events; want %d", got, name, n)
		}
	}
	if kinds := r.finished(store.MailStarting); !slices.Equal(kinds, []string{"sent"}) {
		t.Fatalf("the starting email ended %v", kinds)
	}
	for _, name := range []string{"request.started", "request.finished", "tool.called", "google.called", "sibling.called", "times.changed"} {
		if len(r.sink.named(name)) == 0 {
			t.Fatalf("no %s event", name)
		}
	}
	var asked []any
	for _, e := range r.sink.named("google.called") {
		if e.Attrs["operation"] == "events.insert" || e.Attrs["operation"] == "events.get" {
			asked = append(asked, e.Attrs["operation"], e.Attrs["status"])
		}
	}
	if want := []any{"events.insert", int64(200), "events.insert", int64(409), "events.get", int64(200)}; !slices.Equal(asked, want) {
		t.Fatalf("Google was asked %v; want %v", asked, want)
	}
	assertNothingShown(t, r, link, dead, first, fix, otherLink, otherFix)
}

// R-SEAQ-VL9B R-XPA6-83B4
func TestRunShowsNobodyWhenGoogleQuotes(t *testing.T) {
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
	// spare has the fake answer the requests that match as Google does.
	spare := func(answer answering, matches ...func(seenRequest) bool) answering {
		return func(req *http.Request, body []byte) (*http.Response, error) {
			for _, match := range matches {
				if match(seenRequest{Method: req.Method, URL: req.URL.String()}) {
					return nil, nil
				}
			}
			return answer(req, body)
		}
	}
	type quoting struct {
		name   string
		answer answering
		asked  []string
	}
	onlyToken, all := []string{"token"}, []string{"events.delete", "events.list", "messages.send", "token"}
	cases := []quoting{
		{"refused", status(http.StatusBadRequest), onlyToken},
		{"unauthorized", status(http.StatusUnauthorized), onlyToken},
		{"forbidden", status(http.StatusForbidden), onlyToken},
		{"failed", status(http.StatusInternalServerError), onlyToken},
		{"unreadable", func(req *http.Request, body []byte) (*http.Response, error) {
			return answer(req, http.StatusOK, []byte(quote(req, body))), nil
		}, onlyToken},
		{"no answer", func(req *http.Request, body []byte) (*http.Response, error) { return nil, errors.New(quote(req, body)) }, onlyToken},
	}
	for _, tc := range slices.Clone(cases) {
		cases = append(cases, quoting{tc.name + " after the token", spare(tc.answer, isToken), all})
	}
	cases = append(cases, quoting{"refused after the list", spare(status(http.StatusBadRequest), isToken, isList), []string{"events.delete", "events.insert", "events.list", "messages.send", "token"}})
	// The event is there already, and what Google says of it is refused too.
	cases = append(cases, quoting{"conflicting after the list", spare(status(http.StatusConflict), isToken, isList), []string{"events.delete", "events.get", "events.insert", "events.list", "messages.send", "token"}})
	// Campaigns quotes what it is sent too, each time in another way.
	quoted := func(body string) string {
		return body + visitor.tracking + visitor.candidate + visitor.label + visitor.name
	}
	siblings := []func(path, body string) (int, string){
		func(_, body string) (int, string) { return http.StatusInternalServerError, quoted(body) },
		func(_, body string) (int, string) { return http.StatusOK, quoted(body) },
		func(_, body string) (int, string) { return http.StatusFound, quoted(body) },
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			c := r.withCampaigns(t, siblings[i%len(siblings)])
			var held, gone, soon store.Booking
			r.records(t, func(ctx context.Context, s *store.Store) error {
				_, err := s.Open(ctx, []time.Time{callStart, callStart.Add(time.Hour), callStart.Add(2 * time.Hour), callStart.Add(3 * time.Hour)})
				if err != nil {
					return err
				}
				request := store.Request{Start: callStart, Name: visitor.name, Email: visitor.email, Phone: visitor.phone, Note: visitor.note, Zone: "America/Chicago", Tracking: visitor.tracking}
				if held, err = s.Hold(ctx, request); err != nil {
					return err
				}
				// A second booking of his, cancelled with its event still on
				// the calendar, gives the errands something to remove.
				request.Start, request.Email = callStart.Add(time.Hour), "other."+visitor.email
				if gone, err = s.Hold(ctx, request); err != nil {
					return err
				}
				_, marked := s.Mark(ctx, gone.ID)
				_, scheduled := s.Schedule(ctx, gone.ID, ownMeetURL)
				_, cancelled := s.Cancel(ctx, gone.ID, true)
				// A third is a call, whose starting email is tried in the end.
				request.Start, request.Email = callStart.Add(3*time.Hour), "soon."+visitor.email
				if soon, err = s.Hold(ctx, request); err != nil {
					return err
				}
				_, called := s.Schedule(ctx, soon.ID, ownMeetURL)
				return errors.Join(marked, scheduled, cancelled, called)
			})
			r.google.set(tc.answer)
			r.start(t)
			r.passed(t, 1)
			another := typed()
			another["email"] = "third." + visitor.email
			for _, person := range []map[string]string{another, typed()} {
				body := details(callStart.Add(2*time.Hour), person)
				body["tracking"] = visitor.tracking
				r.ask(t, "/visitor/hold", siteOrigin, body)
				body["fix"] = held.Fix
				r.ask(t, "/visitor/details", siteOrigin, body)
				r.ask(t, "/visitor/hold", siteOrigin, body)
			}
			visitOldAddresses(t, r, held.Link, held.Fix)
			r.press(t, "/visitor/confirm", held.Link)
			r.file(t, held.Link)
			r.do(t, http.MethodGet, "/owner", nil, owner)
			r.list(t)
			r.pass(t)
			r.press(t, "/visitor/cancel", held.Link)
			r.bell.wait(t, "campaigns asked", func() bool { return len(c.told()) > 0 && len(c.seen("/tracking")) > 0 })
			r.ran(t, 1)
			r.clock(soon.Start.Add(-store.StartingBefore))
			r.run(t)
			if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
				t.Fatalf("Run = %d, %q", code, r.errout.String())
			}
			if ends := r.finished(store.MailStarting); len(ends) != 1 {
				t.Fatalf("the starting email ended %v", ends)
			}
			operations := map[string]bool{}
			for _, e := range r.sink.named("google.called") {
				operations[fmt.Sprint(e.Attrs["operation"])] = true
			}
			if asked := slices.Sorted(maps.Keys(operations)); !slices.Equal(asked, tc.asked) {
				t.Fatalf("Google was asked for %v; want %v", asked, tc.asked)
			}
			assertNothingShown(t, r, held.Link, held.Fix, gone.Link, gone.Fix, soon.Link, soon.Fix)
		})
	}
}
