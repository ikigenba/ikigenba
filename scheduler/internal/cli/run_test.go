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
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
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
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/server"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	visitorcalls "github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// R-GNAC-58PH
func TestSocketActivationUsage(t *testing.T) {
	const none = "no socket was passed in"
	for _, tc := range []struct{ pid, fds, want string }{
		{"", "", none},
		{"", "1", none},
		{"other", "1", none},
		{"0241", "1", none},
		{"241", "", none},
		{"241", "0", none},
		{"241", "-1", none},
		{"241", "+1", none},
		{"241", "1 ", none},
		{"241", "one", none},
		{"242", "2", none},
		{"241", "2", "2 sockets were passed in, expected 1"},
		{"241", "11", "11 sockets were passed in, expected 1"},
		{"241", "99999999999999999999999999", "99999999999999999999999999 sockets were passed in, expected 1"},
	} {
		t.Run(tc.pid+"/"+tc.fds, func(t *testing.T) {
			env := settingsEnv()
			if tc.pid != "" {
				env["LISTEN_PID"] = tc.pid
			}
			if tc.fds != "" {
				env["LISTEN_FDS"] = tc.fds
			}
			p, out, errout := commandProcess(t, nil)
			p.LookupEnv = func(key string) (string, bool) { v, ok := env[key]; return v, ok }
			code := cli.Run(context.Background(), p)
			assertCode(t, code)
			want := "scheduler: " + tc.want + "\n\nrun it under systemd, with a listening socket passed in\n"
			if code != cli.ExitUsage || out.calls != 0 || errout.calls != 1 || errout.body.String() != want {
				t.Fatalf("Run = %d, %q, %q; want %q", code, out.body.String(), errout.body.String(), want)
			}
			assertEmpty(t, p.Dir)
		})
	}
}

// R-GOI8-J0G6 R-GS5X-OBO9 R-GTDU-23EY R-GVTM-TMWC
func TestRunLifecycle(t *testing.T) {
	r := newRig(t)
	var removed []string
	var descriptors []uintptr
	r.p.Unsetenv = func(key string) error { removed = append(removed, key); return errors.New("a removal that fails") }
	r.p.Inherit = func(fd uintptr) (net.Listener, error) { descriptors = append(descriptors, fd); return r.ln, nil }
	made := 0
	early := ""
	r.p.MCP = func(w *telemetry.Writer) *mcp.Server {
		made++
		early, _ = notification(r.notify, true)
		return mcp.NewServer(mcp.ServerConfig{Name: "the-server-made", Version: "of-this-test", Telemetry: w})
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
	if info := wire.Meta["io.modelcontextprotocol/serverInfo"]; info["name"] != "the-server-made" || info["version"] != "of-this-test" {
		t.Fatalf("server %v", info)
	}
	r.passed(t, 1)
	if state := r.calendar(t); state != visitorcalls.StateCalendarFull {
		t.Fatalf("calendar %q", state)
	}
	if code := r.stop(t); code != cli.ExitSuccess || r.out.String() != "" || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q, %q", code, r.out.String(), r.errout.String())
	}
	slices.Sort(removed)
	if made != 1 || early != "" || !slices.Equal(descriptors, []uintptr{3}) || !slices.Equal(removed, []string{"LISTEN_FDNAMES", "LISTEN_FDS", "LISTEN_PID"}) {
		t.Fatalf("MCP made %d after %q; descriptors %v; removed %v", made, early, descriptors, removed)
	}
	assertTrailEnds(t, r)
	assertNoNotification(t, r.notify)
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

// R-8J54-LKYP
func TestRunReadsEveryTimeFromNow(t *testing.T) {
	r := newRig(t)
	// The run lives 28 years before the other tests' week, on the same days of
	// the week, so whatever read the machine's clock would find every hour of
	// it long past. The database is the run's own, stamped by it alone.
	start := callStart.AddDate(-28, 0, 0)
	midnight := time.Date(1999, 1, 6, 6, 0, 0, 0, time.UTC) // which ends the Tuesday in the owner's zone
	early := midnight.Add(-time.Second)
	r.clock(early)
	r.start(t)
	r.passed(t, 1)
	r.open(t, "1999-01-07", "1999-01-07", 10, 11)
	r.open(t, "1999-01-14", "1999-01-14", 10, 11)
	later := start.AddDate(0, 0, 7)
	bookable := func(start time.Time) bool {
		_, body, _ := r.do(t, http.MethodGet, "/visitor/calendar", nil, identity.Caller{})
		return strings.Contains(body, when.ID(start))
	}
	if !bookable(start) || !bookable(later) {
		t.Fatal("an hour of the Thursday is not bookable on the Tuesday")
	}
	r.hold(t, later, map[string]string{"name": "Dana Reed", "email": "dana@visitor.example"})
	hold := r.times(t)[when.ID(later)].Call
	if hold.HoldEnds == nil || *hold.HoldEnds != early.Add(store.HoldFor).Format(time.RFC3339) {
		t.Fatalf("hold %+v", hold)
	}
	for _, e := range r.sink.Events() {
		if !e.Time.Equal(early) {
			t.Fatalf("%s at %s; the clock says %s", e.Name, e.Time, early)
		}
	}
	r.clock(midnight)
	if bookable(start) {
		t.Fatal("once the Tuesday has ended the hour is still bookable")
	}
	if answer := r.request(t, start, typed()); answer["state"] != visitorcalls.StateCalendarFull {
		t.Fatalf("a request for it is answered %v", answer)
	}
	r.clock(early.Add(store.HoldFor))
	r.pass(t)
	if bookable(start) || !bookable(later) {
		t.Fatal("once the hold has ended its hour is not bookable again, or the other is")
	}
	if status := r.stop(t); status != cli.ExitSuccess {
		t.Fatal(status)
	}
	for _, e := range r.sink.Events() {
		if !e.Time.Equal(early) && !e.Time.Equal(midnight) && !e.Time.Equal(early.Add(store.HoldFor)) {
			t.Fatalf("%s at %s", e.Name, e.Time)
		}
	}
	p, out, errout := commandProcess(t, []string{"db", "status"})
	p.Dir = r.p.Dir
	if code := cli.Run(context.Background(), p); code != cli.ExitSuccess || !strings.Contains(out.body.String(), early.Format("2006-01-02")) {
		t.Fatalf("db status = %d, %q, %q; the migration ran at %s", code, out.body.String(), errout.body.String(), early)
	}
}

// R-WW9M-FVUX
func TestRunReadsOnlyItsOwnEnvironment(t *testing.T) {
	r := newRig(t)
	r.start(t)
	r.passed(t, 1)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, map[string]string{"name": "Dana Reed", "email": "dana@visitor.example"})
	r.do(t, http.MethodGet, "/owner", nil, owner)
	r.do(t, http.MethodGet, "/owner", nil, identity.Caller{})
	r.sentTo(t, 1)
	r.stop(t) // checkKeys judges every key the run asked for.
	if !slices.Contains(r.keys, "SCHEDULER_MEET_URL") {
		t.Fatalf("keys %v", r.keys)
	}
}

// loneReader tells when two goroutines read it at once: overlap by its count,
// and the race detector by its plain field.
type loneReader struct {
	countingReader
	active  atomic.Int32
	overlap atomic.Bool
}

func (r *loneReader) Read(p []byte) (int, error) {
	if r.active.Add(1) != 1 {
		r.overlap.Store(true)
	}
	defer r.active.Add(-1)
	// A read that takes its time meets whoever would read beside it.
	for range 200 {
		runtime.Gosched()
	}
	return r.countingReader.Read(p)
}

// R-F82K-2VKB
func TestRunReadsRandomnessOneAtATime(t *testing.T) {
	r := newRig(t)
	random := new(loneReader)
	r.p.Rand = random
	r.start(t)
	r.open(t, "2027-01-07", "2027-01-15", 9, 17)
	var holds, visits sync.WaitGroup
	begin, held := make(chan struct{}), make(chan struct{})
	n := 0
	for hour := range r.times(t) {
		n++
		start, _ := when.Parse(hour)
		body := details(start, map[string]string{"name": "Visitor", "email": fmt.Sprintf("visitor%d@visitor.example", n)})
		holds.Go(func() {
			<-begin
			if _, err := r.tryAsk("/visitor/hold", siteOrigin, body, identity.Caller{}); err != nil {
				t.Error(err)
			}
		})
	}
	// A hold draws its secrets late in its request, so visits go on drawing
	// request ids beside them until the last hold is made.
	for range 8 {
		visits.Go(func() {
			<-begin
			for {
				select {
				case <-held:
					return
				default:
				}
				if _, _, _, err := r.try(http.MethodGet, "/", nil, identity.Caller{}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	close(begin)
	holds.Wait()
	close(held)
	visits.Wait()
	made := 0
	for _, hour := range r.times(t) {
		if hour.Call != nil {
			made++
		}
	}
	r.stop(t)
	if random.overlap.Load() || n == 0 || made != n {
		t.Fatalf("overlap %v; %d holds of %d", random.overlap.Load(), made, n)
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

// R-APF8-R4T1 R-B6HU-3X6R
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
	lookup := r.p.LookupEnv
	r.p.LookupEnv = func(key string) (string, bool) {
		value, ok := lookup(key)
		if key == "IKIGENBA_SANDBOX" {
			value = "a value of a variable that is not there"
		}
		return value, ok
	}

	// The client DefaultHTTP returns goes through the process's default
	// transport, which this test stands a fake Google in for.
	unbounded := atomic.Bool{}
	replaceTransport(t, func(req *http.Request) (*http.Response, error) {
		if _, ok := req.Context().Deadline(); !ok {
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
		t.Fatal("a request to Google had no time limit")
	}
	if after := contents(t, folder); !maps.Equal(before, after) {
		t.Fatalf("the stand-in's folder went from %v to %v", before, after)
	}
	assertTree(t, ".", sandboxGoogle)
	assertTrailEnds(t, r)
}

// R-APF8-R4T1 R-AWQN-1R97 R-B6HU-3X6R
func TestRunInASandboxUsesTheStandIn(t *testing.T) {
	for _, value := range []string{"1", "", "false"} {
		t.Run("set to "+strconv.Quote(value), func(t *testing.T) {
			r := newRig(t)
			r.env["IKIGENBA_SANDBOX"] = value
			r.p.HTTP = nil
			dir := r.p.Dir
			if value == "" {
				t.Chdir(dir)
				r.p.Dir = ""
			}
			var outside atomic.Int32
			replaceTransport(t, func(*http.Request) (*http.Response, error) {
				outside.Add(1)
				return nil, errors.New("a request left the sandbox")
			})
			files := os.DirFS(filepath.Join(dir, "state", sandboxGoogle))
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
			assertTree(t, dir, sandboxGoogle)
		})
	}
}

// assertTokenRequest proves that a request is the token request for the run's
// key and account at a time.
func assertTokenRequest(t *testing.T, r seenRequest, at time.Time) {
	t.Helper()
	form, err := url.ParseQuery(string(r.Body))
	if err != nil {
		t.Fatal(err)
	}
	if r.Method != http.MethodPost || r.URL != google.AccessURL || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" ||
		len(form) != 2 || !slices.Equal(form["grant_type"], []string{"urn:ietf:params:oauth:grant-type:jwt-bearer"}) || len(form["assertion"]) != 1 {
		t.Fatalf("%s %s of %d fields", r.Method, r.URL, len(form))
	}
	header, claims, ok := signed(r.assertion())
	if !ok {
		t.Fatal("the statement is not signed with the key")
	}
	issued := at.Add(-google.Skew).Unix()
	for _, part := range []struct {
		got  []byte
		want map[string]any
	}{
		{header, map[string]any{"alg": "RS256", "typ": "JWT", "kid": keyID}},
		{claims, map[string]any{
			"iss": signer, "sub": account, "scope": google.CalendarScope + " " + google.MailScope, "aud": google.AccessURL,
			"iat": float64(issued), "exp": float64(issued + 3600),
		}},
	} {
		var got map[string]any
		if err := json.Unmarshal(part.got, &got); err != nil || !maps.Equal(got, part.want) {
			t.Fatalf("the statement says %s, %v; want %v", part.got, err, part.want)
		}
	}
}

// R-51PX-EG1E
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

// R-APF8-R4T1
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
		assertCode(t, code)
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

type acceptObserver struct {
	net.Listener
	accepted func()
}

func (l *acceptObserver) Accept() (net.Conn, error) { l.accepted(); return l.Listener.Accept() }

// R-GPQ4-WS6V
func TestRunDatabaseOpenFailure(t *testing.T) {
	for _, name := range []string{"plain", "line\nbreak"} {
		t.Run(url.PathEscape(name), func(t *testing.T) {
			r := newRig(t)
			var accepts atomic.Int32
			r.p.Inherit = func(uintptr) (net.Listener, error) {
				return &acceptObserver{r.ln, func() { accepts.Add(1) }}, nil
			}
			r.p.Dir = filepath.Join(r.p.Dir, name)
			if err := os.Mkdir(r.p.Dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(r.p.Dir, "state"), []byte("a file"), 0600); err != nil {
				t.Fatal(err)
			}
			_, expected := db.Open(context.Background(), db.Config{Path: filepath.Join(r.p.Dir, "state", "scheduler.db"), Migrations: scheduler.Migrations(), Now: r.p.Now})
			if expected == nil {
				t.Fatal("the fixture opened")
			}
			code := cli.Run(context.Background(), r.p)
			assertCode(t, code)
			want := "scheduler: cannot open database state/scheduler.db: " + strings.ReplaceAll(expected.Error(), "\n", " ") + "\n"
			if code != cli.ExitServerFailed || r.errout.String() != want || r.errout.calls != 1 || r.out.String() != "" {
				t.Fatalf("Run = %d, %q, %q; want %q", code, r.out.String(), r.errout.String(), want)
			}
			if accepts.Load() != 0 {
				t.Fatal("a connection was accepted")
			}
			assertNoNotification(t, r.notify)
		})
	}
}

// R-LNLP-6UZF
func TestRunIsReadyBeforeItAccepts(t *testing.T) {
	r := newRig(t)
	queued := make(chan string, 1)
	var once sync.Once
	r.p.Inherit = func(uintptr) (net.Listener, error) {
		return &acceptObserver{r.ln, func() {
			once.Do(func() {
				text, err := notification(r.notify, true)
				queued <- fmt.Sprint(text, err)
			})
		}}, nil
	}
	r.launch()
	select {
	case text := <-queued:
		if text != fmt.Sprint("READY=1", error(nil)) {
			t.Fatalf("queued before the first accept: %q", text)
		}
	case <-time.After(patience):
		t.Fatal("nothing was accepted")
	}
	r.ready(t)
	r.passed(t, 1)
	if state := r.calendar(t); state != visitorcalls.StateCalendarFull {
		t.Fatalf("calendar %q", state)
	}
	r.stop(t)
	assertNoNotification(t, r.notify)
}

// R-LNLP-6UZF
func TestRunIsReadyWithoutItsNeighbours(t *testing.T) {
	// While Google is silent the first pass has not ended, whatever else is
	// missing.
	silent := func(req *http.Request, _ []byte) (*http.Response, error) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, r *rig)
	}{
		{"no notification socket", func(_ *testing.T, r *rig) { delete(r.env, "NOTIFY_SOCKET") }},
		{"no services variable", func(_ *testing.T, r *rig) { delete(r.env, services.Variable) }},
		{"no services file", func(t *testing.T, r *rig) { r.env[services.Variable] = filepath.Join(t.TempDir(), "absent") }},
		{"no entry", func(t *testing.T, r *rig) { r.env[services.Variable] = servicesFile(t) }},
		{"a silent Google", func(*testing.T, *rig) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.env["DRAIN_SECONDS"] = "1"
			r.google.set(silent)
			tc.change(t, r)
			if _, notifies := r.env["NOTIFY_SOCKET"]; notifies {
				r.start(t)
			} else {
				r.launch()
			}
			if state := r.calendar(t); state != visitorcalls.StateWentWrong {
				t.Fatalf("calendar %q", state)
			}
			r.stop(t)
			assertNoNotification(t, r.notify)
		})
	}
}

// waitTool adds a tool that answers once its request's context is done or let
// is closed, and tells of both ends.
func waitTool(r *rig, let <-chan struct{}) (entered chan struct{}, abandoned *atomic.Int32) {
	entered, abandoned = make(chan struct{}, 8), new(atomic.Int32)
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

func (r *rig) beginWaits(t *testing.T, n int, entered <-chan struct{}) *sync.WaitGroup {
	t.Helper()
	wg := new(sync.WaitGroup)
	for range n {
		wg.Go(func() { _, _ = r.mcp.CallTool(context.Background(), owner, "wait", json.RawMessage(`{}`)) })
		select {
		case <-entered:
		case <-time.After(patience):
			t.Fatal("the request was not received")
		}
	}
	return wg
}

// R-GVTM-TMWC R-GTDU-23EY
func TestRunCutsOffUnfinishedRequests(t *testing.T) {
	for _, n := range []int{1, 2} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			r := newRig(t)
			r.env["DRAIN_SECONDS"] = "1"
			entered, abandoned := waitTool(r, nil)
			r.start(t)
			waits := r.beginWaits(t, n, entered)
			code := r.stop(t)
			waits.Wait()
			want := "scheduler: " + (&server.DrainError{Unfinished: n}).Error() + "\n"
			if text := r.errout.String(); code != cli.ExitServerFailed || text != want && !strings.HasSuffix(text, "\n"+want) || r.out.String() != "" {
				t.Fatalf("Run = %d, %q, %q", code, r.out.String(), text)
			}
			r.bell.wait(t, "the requests' contexts to be done", func() bool { return int(abandoned.Load()) == n })
			assertTrailEnds(t, r)
		})
	}
}

// R-GVTM-TMWC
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
	waits := r.beginWaits(t, 1, entered)
	r.cancel(errors.New(stopReason))
	select {
	case <-closed:
	case <-time.After(patience):
		t.Fatal("Run went on accepting")
	}
	close(let)
	code := r.wait(t)
	waits.Wait()
	if code != cli.ExitSuccess || r.out.String() != "" || r.errout.String() != "" || abandoned.Load() != 0 {
		t.Fatalf("Run = %d, %q, %q; %d abandoned", code, r.out.String(), r.errout.String(), abandoned.Load())
	}
	// The email that was under way is recorded as sent, which only an engine
	// stopped before the database was closed can have done: R-GX1J-7EN1.
	if len(r.google.sent()) != 1 {
		t.Fatal("the email was not sent")
	}
	// And the trail was still open to it.
	if finished := r.sink.named("mail.finished"); len(finished) != 1 || finished[0].Attrs["result"] != "sent" {
		t.Fatalf("the email's end is recorded as %+v", finished)
	}
	r.records(t, func(ctx context.Context, s *store.Store) error {
		if _, queued, err := s.NextMail(ctx); err != nil || queued {
			return fmt.Errorf("the email is still queued: %v, %w", queued, err)
		}
		return nil
	})
	assertTrailEnds(t, r)
}

// R-GX1J-7EN1 R-GTDU-23EY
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
	r.stop(t)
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

// R-BTWP-3Q31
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
	n := 0
	for d := range pauses {
		n++
		if d <= 0 {
			t.Errorf("a pause of %s", d)
		}
	}
	if n != 2 {
		t.Fatalf("%d pauses between three attempts", n)
	}
}

// R-BTWP-3Q31
func TestRunTimesItsWorkWithAfterAndAsksGoogleThroughHTTP(t *testing.T) {
	r := newRig(t)
	r.google.slow = true
	r.start(t)
	r.passed(t, 1)
	r.pass(t)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, typed())
	link := linkIn(t, r.sentTo(t, 1)[0])
	r.press(t, "/visitor/confirm", link)
	r.holds(t, callStart, store.Scheduled)
	r.sentTo(t, 3)
	r.ran(t, 1)
	r.clock(callStart.Add(-store.StartingBefore))
	r.run(t)
	if n := len(r.google.sent()); n != 4 {
		t.Errorf("%d emails once a starting run has ended; want 4", n)
	}
	r.stop(t)
	// The passes and the starting runs are beside each other.
	slices.Sort(r.asked)
	if want := []time.Duration{google.LinkWait, calls.StartingEvery, calls.StartingEvery, calls.Every, calls.Every}; !slices.Equal(r.asked, want) {
		t.Errorf("timers of %v; want %v", r.asked, want)
	}
	sent := r.google.count(anyRequest)
	if told := len(r.sink.named("google.called")); r.passes() != 2 || r.google.held() != 1 || sent == 0 || told != sent {
		t.Fatalf("%d passes; %d requests to Google, %d through HTTP", r.passes(), told, sent)
	}
}

// R-V6A9-2JUS
func TestRunWaitsForAMeetLinkWithAfter(t *testing.T) {
	r := newRig(t)
	r.google.slow = true
	r.start(t)
	r.passed(t, 1)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, typed())
	secret := map[string]string{"secret": linkIn(t, r.sentTo(t, 1)[0])}
	if answer := r.ask(t, "/visitor/confirm", siteOrigin, secret); answer["state"] != visitorcalls.StateScheduled {
		t.Fatalf("the confirmation is answered %v; trail:\n%s", answer, r.trail())
	}
	own := r.google.link(t, r.times(t)[when.ID(callStart)].Call.ID)
	emails := r.sentTo(t, 3)
	r.stop(t)
	if !slices.Contains(r.asked, google.LinkWait) {
		t.Errorf("After was asked for %v", r.asked)
	}
	var asked []any
	for _, e := range r.sink.named("google.called") {
		if operation := fmt.Sprint(e.Attrs["operation"]); strings.HasPrefix(operation, "events.") && operation != "events.list" {
			asked = append(asked, operation, e.Attrs["status"])
		}
	}
	if want := []any{"events.insert", int64(200), "events.get", int64(200)}; !slices.Equal(asked, want) {
		t.Errorf("Google was asked %v; want %v", asked, want)
	}
	scheduled := slices.IndexFunc(r.sink.named("mail.finished"), func(e telemetry.Event) bool { return e.Attrs["kind"] == store.MailScheduled })
	if scheduled < 0 || !strings.Contains(strings.Join(partsOf(t, emails[scheduled]), "\n"), own) {
		t.Errorf("the scheduled email, sent as %d, does not hold the call's link", scheduled)
	}
}

// R-GX1J-7EN1
func TestRunStartsNoPassBeforeItIsReady(t *testing.T) {
	r := newRig(t)
	lookup := r.p.LookupEnv
	synctest.Test(t, func(t *testing.T) {
		ln := &idleListener{closed: make(chan struct{})}
		r.p.Inherit = func(uintptr) (net.Listener, error) { return ln, nil }
		// Run is held where it learns whom to tell it is ready.
		tell := make(chan struct{})
		r.p.LookupEnv = func(key string) (string, bool) {
			if key == "NOTIFY_SOCKET" {
				<-tell
			}
			return lookup(key)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan int, 1)
		go func() { done <- cli.Run(ctx, r.p) }()
		// All that can happen before READY=1 has happened once Wait returns.
		synctest.Wait()
		early := r.passes() + r.google.count(anyRequest)
		close(tell)
		synctest.Wait()
		if early != 0 || r.passes() != 1 {
			t.Errorf("%d signs of a pass before readiness, %d passes after", early, r.passes())
		}
		cancel()
		assertCode(t, <-done)
	})
	r.ready(t)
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

type failedListener struct{ net.Listener }

func (failedListener) Accept() (net.Conn, error) {
	return nil, errors.New("the listener is gone\nfor good")
}

// R-6AL4-93H1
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

// R-8P8M-IFO6
func TestRunOffersWhatItsSettingsState(t *testing.T) {
	sunday := time.Date(2027, 1, 10, 18, 0, 0, 0, time.UTC) // noon in the owner's zone
	offering := func(t *testing.T, days, hours, notice string) *rig {
		t.Helper()
		r := newRig(t)
		r.env["SCHEDULER_DAYS"], r.env["SCHEDULER_HOURS"], r.env["SCHEDULER_NOTICE_DAYS"] = days, hours, notice
		r.clock(sunday)
		r.start(t)
		r.passed(t, 1)
		return r
	}
	opened := func(t *testing.T, r *rig, date, day string, start, end int) []string {
		t.Helper()
		return decode[tools.ChangeResult](t, r.call(t, "open_times", map[string]any{
			"from": date, "to": date, "days": []string{day}, "start_hour": start, "end_hour": end,
		})).Times
	}

	t.Run("any hour still to come", func(t *testing.T) {
		r := offering(t, "monday-sunday", "0-24", "0")
		evening := sunday.Add(9 * time.Hour)
		if got := opened(t, r, "2027-01-10", "sunday", 21, 22); !slices.Equal(got, []string{when.ID(evening)}) {
			t.Fatalf("opened %v", got)
		}
		r.hold(t, evening, typed())
		r.press(t, "/visitor/confirm", linkIn(t, r.sentTo(t, 1)[0]))
		r.holds(t, evening, store.Scheduled)
	})
	t.Run("working days two days ahead", func(t *testing.T) {
		r := offering(t, "monday-friday", "9-17", "2")
		if got := opened(t, r, "2027-01-10", "sunday", 9, 17); len(got) != 0 {
			t.Fatalf("opened %v", got)
		}
		monday, tuesday := sunday.Add(21*time.Hour), sunday.Add(45*time.Hour)
		if got := opened(t, r, "2027-01-11", "monday", 9, 10); !slices.Equal(got, []string{when.ID(monday)}) {
			t.Fatalf("opened %v", got)
		}
		if got := opened(t, r, "2027-01-12", "tuesday", 9, 10); !slices.Equal(got, []string{when.ID(tuesday)}) {
			t.Fatalf("opened %v", got)
		}
		if answer := r.request(t, monday, typed()); answer["state"] != visitorcalls.StateCalendarTaken {
			t.Fatalf("the request is answered %v", answer)
		}
		r.holds(t, monday, "")
		r.hold(t, tuesday, typed())
		r.press(t, "/visitor/confirm", linkIn(t, r.sentTo(t, 1)[0]))
		r.holds(t, tuesday, store.Scheduled)
	})
}

// R-50I1-0OAP
func TestRunServesItsPagesWithItsServicesFile(t *testing.T) {
	const auth = "https://sign-in.example.org"
	r := newRig(t)
	path := servicesFile(t, entry("auth", auth, ""))
	r.env[services.Variable] = path
	r.start(t)
	status, _, header := r.do(t, http.MethodGet, "/owner", nil, identity.Caller{})
	req := httptest.NewRequest(http.MethodGet, "/owner", nil)
	req.Host = "scheduler.example.test"
	req.Header.Set("X-Forwarded-Proto", "https")
	want := urls.SignIn(req, path)
	if got := header.Get("Location"); status != http.StatusFound || got != want || !strings.HasPrefix(want, auth+"/") {
		t.Fatalf("a guest is answered %d to %q; want %q", status, got, want)
	}
}

var webAddress = regexp.MustCompile(`https?://[^\s"'<>]+`)

// R-R0HK-IVMQ
func TestRunLeadsVisitorsToTheSite(t *testing.T) {
	const (
		origin = "https://robin.example.net"
		site   = origin + "/calls/"
	)
	for name, change := range map[string]func(t *testing.T, r *rig){
		"its own entry": func(*testing.T, *rig) {},
		"an entry with no address": func(t *testing.T, r *rig) {
			r.env[services.Variable] = servicesFile(t, entry("scheduler", "", ""))
		},
		"no entry":             func(t *testing.T, r *rig) { r.env[services.Variable] = servicesFile(t) },
		"no services file":     func(t *testing.T, r *rig) { r.env[services.Variable] = filepath.Join(t.TempDir(), "absent") },
		"no services variable": func(_ *testing.T, r *rig) { delete(r.env, services.Variable) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.env["SCHEDULER_SITE_URL"] = site
			change(t, r)
			r.start(t)
			r.passed(t, 1)
			r.open(t, "2027-01-07", "2027-01-07", 10, 12)
			hold := func(start time.Time) {
				t.Helper()
				r.ask(t, "/visitor/hold", origin, map[string]string{"time": when.ID(start), "name": visitor.name, "email": visitor.email})
			}
			hold(callStart)
			r.ask(t, "/visitor/confirm", origin, map[string]string{"secret": linkIn(t, r.sentTo(t, 1)[0])})
			r.sentTo(t, 3)
			hold(callStart.Add(time.Hour)) // so the scheduled email goes again
			r.sentTo(t, 4)
			r.clock(callStart.Add(-calls.RemindBefore))
			r.pass(t)
			r.sentTo(t, 5)
			id := r.times(t)[when.ID(callStart)].Call.ID
			own := r.google.link(t, id)
			r.call(t, "cancel_call", map[string]string{"call": id})
			emails := r.sentTo(t, 7)
			r.stop(t)

			kinds := []string{}
			for i, finished := range r.sink.named("mail.finished") {
				kind := fmt.Sprint(finished.Attrs["kind"])
				if strings.HasPrefix(kind, "owner-") {
					continue
				}
				kinds = append(kinds, kind)
				for _, text := range partsOf(t, emails[i]) {
					if strings.Contains(text, ownBase) {
						t.Errorf("%s holds the scheduler's own address", kind)
					}
					pages := 0
					for _, address := range webAddress.FindAllString(text, -1) {
						switch {
						case strings.HasPrefix(address, site):
							pages++
						case address == own, strings.HasPrefix(address, "https://calendar.google.com/"), strings.HasPrefix(address, "https://outlook.office.com/"):
						default:
							t.Errorf("%s leads to %s", kind, address)
						}
					}
					if pages == 0 {
						t.Errorf("%s leads to no page of the site", kind)
					}
				}
			}
			if want := []string{store.MailConfirm, store.MailScheduled, store.MailAlready, store.MailReminder, store.MailCancelled}; !slices.Equal(kinds, want) {
				t.Errorf("the visitor was sent %v; want %v", kinds, want)
			}
		})
	}
}

// R-GVTM-TMWC
func TestRunListenerFailure(t *testing.T) {
	r := newRig(t)
	r.p.Inherit = func(uintptr) (net.Listener, error) { return failedListener{r.ln}, nil }
	code := cli.Run(context.Background(), r.p)
	assertCode(t, code)
	text := r.errout.String()
	if code != cli.ExitServerFailed || r.out.String() != "" || !strings.HasPrefix(text, "scheduler: ") || !strings.Contains(text, "the listener is gone for good") || strings.Count(text, "\n") != 1 || !strings.HasSuffix(text, "\n") {
		t.Fatalf("Run = %d, %q", code, text)
	}
}

// R-GX1J-7EN1
func TestRunMakesOnePassUntilItsTimer(t *testing.T) {
	r := newRig(t)
	early := make(chan string, 1)
	r.google.set(func(req *http.Request, _ []byte) (*http.Response, error) {
		if isList(seenRequest{Method: req.Method, URL: req.URL.String()}) {
			select {
			case early <- func() string { text, err := notification(r.notify, true); return fmt.Sprint(text, err) }():
			default:
			}
		}
		return nil, nil
	})
	r.launch()
	r.passed(t, 1)
	if text := <-early; text != fmt.Sprint("READY=1", error(nil)) {
		t.Fatalf("the pass began with %q queued", text)
	}
	r.ready(t)
	if lists := r.google.count(isList); lists != 1 {
		t.Fatalf("%d passes with no request sent", lists)
	}
	// The timer delivers after the context is done, so a pass would be one
	// begun too late.
	r.cancel(errors.New(stopReason))
	r.fire()
	if code := r.wait(t); code != cli.ExitSuccess {
		t.Fatal(code)
	}
	if lists := r.google.count(isList); lists != 1 || r.passes() != 1 {
		t.Fatalf("%d passes read the calendar, %d ended", lists, r.passes())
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

// R-XPA6-83B4 R-HY4A-LYLT R-52XT-S7S3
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

// R-AEFO-ESC0
func TestRunServesTheVisitorsCalls(t *testing.T) {
	const site = "https://robin.example.net"
	r := newRig(t)
	r.env["SCHEDULER_SITE_URL"], r.env["SCHEDULER_REQUESTS_PER_HOUR"] = site+"/calls/", "1"
	r.start(t)
	r.passed(t, 1)
	offered := func(start time.Time) bool {
		t.Helper()
		_, body, _ := r.do(t, http.MethodGet, "/visitor/calendar", nil, identity.Caller{})
		var answer struct{ Weeks []visitorcalls.Week }
		if err := json.Unmarshal([]byte(body), &answer); err != nil {
			t.Fatal(err)
		}
		for _, week := range answer.Weeks {
			for _, day := range week.Days {
				if slices.ContainsFunc(day.Slots, func(s visitorcalls.Slot) bool { return s.ID == when.ID(start) }) {
					return true
				}
			}
		}
		return false
	}
	another := callStart.Add(time.Hour)
	for _, start := range []time.Time{callStart, another} {
		if offered(start) {
			t.Fatalf("%s is offered before it is opened", when.ID(start))
		}
		if status, _, _ := r.do(t, http.MethodPost, "/owner/times", url.Values{"open": {when.ID(start)}}, owner); status != http.StatusSeeOther {
			t.Fatalf("the owner's form answers %d", status)
		}
		if !offered(start) {
			t.Fatalf("%s is not offered", when.ID(start))
		}
	}
	want := func(answer map[string]any, state string) {
		t.Helper()
		if answer["state"] != state {
			t.Fatalf("answered %v, want %s", answer, state)
		}
	}
	body := details(callStart, typed())
	want(r.ask(t, "/visitor/hold", siteOrigin, body), visitorcalls.StateRefused)
	r.holds(t, callStart, "")
	want(r.ask(t, "/visitor/hold", site, body), visitorcalls.StateCheckEmail)
	r.holds(t, callStart, store.Held)
	mine := map[string]string{"secret": linkIn(t, r.sentTo(t, 1)[0])}
	want(r.ask(t, "/visitor/confirm", siteOrigin, mine), visitorcalls.StateRefused)
	r.holds(t, callStart, store.Held)
	want(r.ask(t, "/visitor/confirm", site, mine), visitorcalls.StateScheduled)
	r.holds(t, callStart, store.Scheduled)

	second := details(another, map[string]string{"name": "Dana Reed", "email": "dana@visitor.example"})
	want(r.ask(t, "/visitor/hold", site, second), visitorcalls.StateTooMany)
	r.holds(t, another, "")
}

// R-804H-DCU0
func TestRunCleansNoPath(t *testing.T) {
	r := newRig(t)
	r.start(t)
	long := strings.Repeat("a", 4000)
	ask := func(method, path string) (int, string, http.Header) {
		t.Helper()
		status, body, header := r.do(t, method, path, nil, identity.Caller{})
		header.Del("Date")
		return status, body, header
	}
	_, page, header := ask(http.MethodGet, "/nothing-here")
	for _, path := range []string{"//confirm", "/confirm/", "/./confirm", "/confirm/../cancel", "/x/../details", "//", "//video-call.ics", "//visitor/calendar", "/visitor", "/x/../visitor/calendar", "//owner", "//mcp"} {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			status, body, got := ask(method, path+"?k="+long)
			if status != http.StatusNotFound || body != page || !maps.EqualFunc(got, header, slices.Equal) {
				t.Errorf("%s %s answers %d %.300v", method, path, status, got)
			}
		}
	}
}

// R-XPA6-83B4 R-52XT-S7S3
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
