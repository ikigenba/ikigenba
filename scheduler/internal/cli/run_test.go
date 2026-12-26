package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
	"github.com/ikigenba/ikigenba/scheduler/internal/server"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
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
	if status, _, _ := r.do(t, http.MethodGet, "/", nil, identity.Caller{}); status != http.StatusOK {
		t.Fatalf("calendar %d", status)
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

// R-FAIC-UF1P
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

// R-FCY5-LYJ3
func TestRunReadsEveryTimeFromNow(t *testing.T) {
	r := newRig(t)
	// The run lives 28 years before the other tests' week, on the same days of
	// the week, so whatever read the machine's clock would find every hour of
	// it long past. The database is the run's own, stamped by it alone.
	start := callStart.AddDate(-28, 0, 0)
	early := start.Add(-49 * time.Hour)
	r.clock(early)
	r.start(t)
	r.passed(t, 1)
	for id, email := range map[string]string{"user-calendar": calendarEmail, "user-sending": sendingEmail} {
		r.do(t, http.MethodGet, "/", nil, identity.Caller{UserID: id, Email: email})
	}
	r.pass(t)
	r.open(t, "1999-01-07", "1999-01-07", 10, 11)
	r.open(t, "1999-01-14", "1999-01-14", 10, 11)
	later := start.AddDate(0, 0, 7)
	bookable := func(start time.Time) bool {
		_, body, _ := r.do(t, http.MethodGet, "/?zone=America%2FChicago", nil, identity.Caller{})
		return strings.Contains(body, url.QueryEscape(when.ID(start)))
	}
	if !bookable(start) || !bookable(later) {
		t.Fatal("an hour 49 hours away is not bookable")
	}
	r.hold(t, later, url.Values{"name": {"Dana Reed"}, "email": {"dana@visitor.example"}})
	hold := r.times(t)[when.ID(later)].Call
	if hold.HoldEnds == nil || *hold.HoldEnds != early.Add(store.HoldFor).Format(time.RFC3339) {
		t.Fatalf("hold %+v", hold)
	}
	for _, e := range r.sink.Events() {
		if !e.Time.Equal(early) {
			t.Fatalf("%s at %s; the clock says %s", e.Name, e.Time, early)
		}
	}
	r.clock(early.Add(2 * time.Hour))
	r.pass(t)
	if bookable(start) || !bookable(later) {
		t.Fatal("47 hours before its start the hour is still bookable, or the other is not again")
	}
	if status := r.stop(t); status != cli.ExitSuccess {
		t.Fatal(status)
	}
	for _, e := range r.sink.Events() {
		if !e.Time.Equal(early) && !e.Time.Equal(early.Add(2*time.Hour)) {
			t.Fatalf("%s at %s", e.Name, e.Time)
		}
	}
	p, out, errout := commandProcess(t, []string{"db", "status"})
	p.Dir = r.p.Dir
	if code := cli.Run(context.Background(), p); code != cli.ExitSuccess || !strings.Contains(out.body.String(), early.Format("2006-01-02")) {
		t.Fatalf("db status = %d, %q, %q; the migration ran at %s", code, out.body.String(), errout.body.String(), early)
	}
}

// R-F9AG-GNB0
func TestRunReadsOnlyItsOwnEnvironment(t *testing.T) {
	r := newRig(t)
	r.connected(t)
	r.start(t)
	r.passed(t, 1)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, url.Values{"name": {"Dana Reed"}, "email": {"dana@visitor.example"}})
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
	r.connected(t)
	r.start(t)
	r.open(t, "2027-01-07", "2027-01-15", 9, 17)
	var holds, visits sync.WaitGroup
	begin, held := make(chan struct{}), make(chan struct{})
	n := 0
	for hour := range r.times(t) {
		n++
		start, _ := when.Parse(hour)
		form := url.Values{"name": {"Visitor"}, "email": {fmt.Sprintf("visitor%d@visitor.example", n)}}
		holds.Go(func() {
			<-begin
			if _, _, _, err := r.try(http.MethodPost, details(start), form, identity.Caller{}); err != nil {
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

// R-F5MR-BC2X
func TestRunNilDefaults(t *testing.T) {
	r := newRig(t)
	r.connected(t)
	t.Chdir(r.p.Dir)
	socket := serveSocket(t, "telemetry", telemetry.IngestHandler(r.sink))
	path := servicesFile(t, entry("connections", "", fakeBroker(t, nil)), entry("scheduler", ownBase, ""), entry(telemetry.ServiceName, "", socket))
	r.env[services.Variable] = path
	t.Setenv(services.Variable, path)

	// The client DefaultHTTP returns goes through the process's default
	// transport, which this test stands a fake Google in for.
	unbounded := atomic.Bool{}
	previous := http.DefaultTransport
	http.DefaultTransport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if _, ok := req.Context().Deadline(); !ok {
			unbounded.Store(true)
		}
		return r.google.RoundTrip(req)
	})
	t.Cleanup(func() { http.DefaultTransport = previous })

	r.p.Dir, r.p.Unsetenv, r.p.Sink, r.p.After, r.p.HTTP = "", nil, nil, nil, nil
	r.start(t)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, url.Values{"name": {"Dana Reed"}, "email": {"dana@visitor.example"}})
	link := linkIn(t, r.sentTo(t, 1)[0])
	r.do(t, http.MethodPost, "/confirm?k="+link, url.Values{}, identity.Caller{})
	r.holds(t, callStart, store.Scheduled)
	r.sentTo(t, 2)
	if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q", code, r.errout.String())
	}
	if unbounded.Load() {
		t.Fatal("a request to Google had no time limit")
	}
	assertTree(t, ".")
	assertTrailEnds(t, r)
}

// R-F5MR-BC2X
func TestRunNilAfterIsTimeAfter(t *testing.T) {
	r := newRig(t)
	r.connected(t)
	delete(r.env, "NOTIFY_SOCKET")
	// No service has a socket, so nothing in the bubble waits on one, and each
	// pass is told by the two tokens it fails to get.
	r.env[services.Variable] = servicesFile(t)
	r.p.After = nil
	synctest.Test(t, func(t *testing.T) {
		ln := &idleListener{closed: make(chan struct{})}
		r.p.Inherit = func(uintptr) (net.Listener, error) { return ln, nil }
		// The bubble's clock runs through these passes at once.
		ctx, cancel := context.WithTimeout(context.Background(), 2*calls.Every+calls.Every/2)
		defer cancel()
		code := cli.Run(ctx, r.p)
		assertCode(t, code)
		if asked := len(r.sink.named("sibling.called")); code != cli.ExitSuccess || asked != 3*2 {
			t.Fatalf("Run = %d; connections was asked %d times", code, asked)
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

// R-GQY1-AJXK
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
	if status, _, _ := r.do(t, http.MethodGet, "/", nil, identity.Caller{}); status != http.StatusOK {
		t.Fatal(status)
	}
	r.stop(t)
	assertNoNotification(t, r.notify)
}

// R-GQY1-AJXK
func TestRunIsReadyWithoutItsNeighbours(t *testing.T) {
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
		{"a silent connections", func(t *testing.T, r *rig) {
			socket := fakeBroker(t, func(_ http.ResponseWriter, req *http.Request) { <-req.Context().Done() })
			r.env[services.Variable] = servicesFile(t, entry("connections", "", socket))
		}},
		{"a silent Google", func(_ *testing.T, r *rig) { r.google.set(silent) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.connected(t)
			r.env["DRAIN_SECONDS"] = "1"
			tc.change(t, r)
			if _, notifies := r.env["NOTIFY_SOCKET"]; notifies {
				r.start(t)
			} else {
				r.launch()
			}
			if status, _, _ := r.do(t, http.MethodGet, "/", nil, identity.Caller{}); status != http.StatusOK {
				t.Fatalf("calendar %d", status)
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
	r.connected(t)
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
	r.hold(t, callStart, url.Values{"name": {"Dana Reed"}, "email": {"dana@visitor.example"}})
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
	r.connected(t)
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
	r.hold(t, callStart, url.Values{"name": {"Dana Reed"}, "email": {"dana@visitor.example"}})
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

// R-F36Y-JSLJ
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

// R-F36Y-JSLJ
func TestRunTimesItsPassesWithAfterAndAsksGoogleThroughHTTP(t *testing.T) {
	r := newRig(t)
	r.connected(t)
	after := r.p.After
	asked := make(chan time.Duration, 8)
	r.p.After = func(d time.Duration) <-chan time.Time { asked <- d; return after(d) }
	r.start(t)
	r.passed(t, 1)
	r.pass(t)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, visitorForm())
	link := linkIn(t, r.sentTo(t, 1)[0])
	r.do(t, http.MethodPost, "/confirm?k="+link, url.Values{}, identity.Caller{})
	r.holds(t, callStart, store.Scheduled)
	r.sentTo(t, 2)
	r.stop(t)
	close(asked)
	for d := range asked {
		if d != calls.Every {
			t.Errorf("a timer of %s", d)
		}
	}
	sent := r.google.count(func(seenRequest) bool { return true })
	if told := len(r.sink.named("google.called")); r.passes() != 2 || r.google.held() != 1 || sent == 0 || told != sent {
		t.Fatalf("%d passes; %d requests to Google, %d through HTTP", r.passes(), told, sent)
	}
}

// R-GX1J-7EN1
func TestRunStartsNoPassBeforeItIsReady(t *testing.T) {
	r := newRig(t)
	r.connected(t)
	r.env[services.Variable] = servicesFile(t)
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
		early := r.passes() + len(r.sink.named("sibling.called"))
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
			r.connected(t)
			r.env[tc.setting] = "1"
			r.start(t)
			r.open(t, "2027-01-07", "2027-01-07", 10, 13)
			ask := func(address string, hour int, email string, taken bool) {
				t.Helper()
				r.address = address
				start := callStart.Add(time.Duration(hour) * time.Hour)
				if status, _, _ := r.do(t, http.MethodPost, details(start), url.Values{"name": {"Visitor"}, "email": {email}}, identity.Caller{}); status != http.StatusOK {
					t.Fatalf("the request from %s answers %d", address, status)
				}
				state := ""
				if taken {
					state = store.Held
				}
				r.holds(t, start, state)
			}
			ask(one, 0, "first@visitor.example", true)
			link := linkIn(t, r.sentTo(t, 1)[0])
			ask(another, 1, "second@visitor.example", tc.beside)
			r.do(t, http.MethodPost, "/cancel?k="+link, url.Values{}, identity.Caller{})
			r.holds(t, callStart, "")
			ask(one, 2, "third@visitor.example", tc.after)
		})
	}
}

// R-6BT0-MV7Q
func TestRunServesItsPagesWithItsServicesFile(t *testing.T) {
	const auth, broker = "https://sign-in.example.org", "https://accounts.example.org"
	r := newRig(t)
	path := servicesFile(t, entry("auth", auth, ""), entry("connections", broker, ""))
	r.env[services.Variable] = path
	r.start(t)
	r.passed(t, 1) // which finds both accounts broken, so the screen links to where they are mended

	status, _, header := r.do(t, http.MethodGet, "/owner", nil, identity.Caller{})
	req := httptest.NewRequest(http.MethodGet, "/owner", nil)
	req.Host = "scheduler.example.test"
	req.Header.Set("X-Forwarded-Proto", "https")
	want := urls.SignIn(req, path)
	if got := header.Get("Location"); status != http.StatusFound || got != want || !strings.HasPrefix(want, auth+"/") {
		t.Fatalf("a guest is answered %d to %q; want %q", status, got, want)
	}
	if status, body, _ := r.do(t, http.MethodGet, "/owner", nil, owner); status != http.StatusOK || !strings.Contains(body, broker) {
		t.Fatalf("the owner's screen, %d, does not lead to %s", status, broker)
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
	r.connected(t)
	early := make(chan string, 1)
	r.google.set(func(req *http.Request, _ []byte) (*http.Response, error) {
		if isList(seenRequest{Method: req.Method, Path: req.URL.Path}) {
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
var visitor = struct{ name, email, phone, digits, note string }{"Zebulon Quackenbush", "zebulon.q@visitor.example", "(612) 555-0177", "6125550177", "Bring the lighthouse ledger"}

func visitorForm() url.Values {
	return url.Values{"name": {visitor.name}, "email": {visitor.email}, "phone": {visitor.phone}, "note": {visitor.note}}
}

// assertNothingShown looks for everything private in the events and on Stderr.
func assertNothingShown(t *testing.T, r *rig, links ...string) {
	t.Helper()
	shown := r.errout.String()
	for _, e := range r.sink.Events() {
		shown += fmt.Sprintf("\n%s %s %s %v", e.Name, e.RequestID, e.User, e.Attrs)
	}
	shown = strings.ToLower(shown)
	private := append([]string{"zebulon", "quackenbush", visitor.email, "visitor.example", visitor.phone, "555-0177", visitor.digits, "lighthouse", "meet.example.com", "abc-defg-hij", "token-of-"}, links...)
	for _, text := range private {
		for _, spelled := range []string{text, url.QueryEscape(text)} {
			if strings.Contains(shown, strings.ToLower(spelled)) {
				t.Errorf("%q is shown", text)
			}
		}
	}
}

// R-L7WR-S9T8 R-L316-96UG
func TestRunShowsNobodyInItsTrail(t *testing.T) {
	r := newRig(t)
	r.connected(t)
	r.start(t)
	r.passed(t, 1)
	r.open(t, "2027-01-07", "2027-01-07", 10, 11)
	r.hold(t, callStart, visitorForm())
	link := linkIn(t, r.sentTo(t, 1)[0])
	r.do(t, http.MethodGet, "/confirm?k="+link, nil, identity.Caller{})
	r.do(t, http.MethodPost, "/confirm?k="+link, url.Values{}, identity.Caller{})
	r.holds(t, callStart, store.Scheduled)
	r.sentTo(t, 2)
	if r.google.held() != 1 {
		t.Fatal("the call is not on the calendar")
	}
	r.do(t, http.MethodGet, "/owner", nil, owner)
	r.clock(callStart.Add(-calls.RemindBefore))
	r.pass(t)
	r.sentTo(t, 3)
	r.do(t, http.MethodPost, "/cancel?k="+link, url.Values{}, identity.Caller{})
	r.holds(t, callStart, "")
	r.sentTo(t, 4)
	r.bell.wait(t, "the event's removal", func() bool { return r.google.held() == 0 })
	if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
		t.Fatalf("Run = %d, %q", code, r.errout.String())
	}
	for name, n := range map[string]int{"booking.held": 1, "booking.scheduled": 1, "booking.cancelled": 1, "mail.finished": 4} {
		if got := len(r.sink.named(name)); got != n {
			t.Fatalf("%d %s events; want %d", got, name, n)
		}
	}
	for _, name := range []string{"request.started", "request.finished", "tool.called", "sibling.called", "google.called", "times.changed"} {
		if len(r.sink.named(name)) == 0 {
			t.Fatalf("no %s event", name)
		}
	}
	assertNothingShown(t, r, link)
}

// R-L7WR-S9T8
func TestRunShowsNobodyWhenGoogleQuotes(t *testing.T) {
	quote := func(req *http.Request, body []byte) string {
		text := fmt.Sprintf("%s %s %v %s", req.Method, req.URL, req.Header, body)
		var sent struct{ Raw []byte }
		if json.Unmarshal(body, &sent) == nil {
			text += string(sent.Raw)
		}
		return text + visitor.name + meetURL
	}
	status := func(code int) func(*http.Request, []byte) (*http.Response, error) {
		return func(req *http.Request, body []byte) (*http.Response, error) {
			return answer(req, code, []byte(quote(req, body))), nil
		}
	}
	for _, tc := range []struct {
		name   string
		answer func(*http.Request, []byte) (*http.Response, error)
	}{
		{"refused", status(http.StatusBadRequest)},
		{"forbidden", status(http.StatusForbidden)},
		{"failed", status(http.StatusInternalServerError)},
		{"unreadable", status(http.StatusOK)},
		{"refused after the list", func(req *http.Request, body []byte) (*http.Response, error) {
			if isList(seenRequest{Method: req.Method, Path: req.URL.Path}) {
				return nil, nil
			}
			return answer(req, http.StatusBadRequest, []byte(quote(req, body))), nil
		}},
		{"no answer", func(req *http.Request, body []byte) (*http.Response, error) { return nil, errors.New(quote(req, body)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.connected(t)
			var held, gone store.Booking
			r.records(t, func(ctx context.Context, s *store.Store) error {
				_, err := s.Open(ctx, []time.Time{callStart, callStart.Add(time.Hour), callStart.Add(2 * time.Hour)})
				if err != nil {
					return err
				}
				request := store.Request{Start: callStart, Name: visitor.name, Email: visitor.email, Phone: visitor.phone, Note: visitor.note, Zone: "America/Chicago"}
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
				_, scheduled := s.Schedule(ctx, gone.ID)
				_, cancelled := s.Cancel(ctx, gone.ID, true)
				return errors.Join(marked, scheduled, cancelled)
			})
			r.google.set(tc.answer)
			r.start(t)
			r.passed(t, 1)
			another := visitorForm()
			another.Set("email", "third."+visitor.email)
			r.do(t, http.MethodPost, details(callStart.Add(2*time.Hour)), another, identity.Caller{})
			r.do(t, http.MethodPost, "/confirm?k="+held.Link, url.Values{}, identity.Caller{})
			r.do(t, http.MethodGet, "/owner", nil, owner)
			r.pass(t)
			r.do(t, http.MethodPost, "/cancel?k="+held.Link, url.Values{}, identity.Caller{})
			if code := r.stop(t); code != cli.ExitSuccess || r.errout.String() != "" {
				t.Fatalf("Run = %d, %q", code, r.errout.String())
			}
			operations := map[any]bool{}
			for _, e := range r.sink.named("google.called") {
				operations[e.Attrs["operation"]] = true
			}
			if !operations["events.list"] || !operations["events.delete"] || !operations["messages.send"] || tc.name == "refused after the list" && !operations["events.insert"] {
				t.Fatalf("Google was asked only for %v", operations)
			}
			assertNothingShown(t, r, held.Link, gone.Link)
		})
	}
}

// R-L7WR-S9T8
func TestRunShowsNoTokenConnectionsQuotes(t *testing.T) {
	r := newRig(t)
	r.connected(t)
	r.env[services.Variable] = servicesFile(t, entry("scheduler", ownBase, ""), entry("connections", "", fakeBroker(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, tokenFor("user-calendar")+tokenFor("user-sending")+visitor.name)
	})))
	r.start(t)
	r.passed(t, 1)
	r.stop(t)
	if len(r.sink.named("sibling.called")) == 0 || len(r.sink.named("account.changed")) != 2 {
		t.Fatal("connections was not asked for both accounts")
	}
	assertNothingShown(t, r)
}
