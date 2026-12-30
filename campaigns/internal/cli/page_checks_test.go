package cli_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/appkit/version"
	"github.com/ikigenba/ikigenba/campaigns/internal/cli"
	"github.com/ikigenba/ikigenba/campaigns/internal/pages"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/tools"
)

type integrationClock struct {
	mu sync.Mutex
	at time.Time
}

func newIntegrationClock() *integrationClock { return &integrationClock{at: integrationTime} }

func (c *integrationClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *integrationClock) pass(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// seedMember makes a campaign whose page has never been checked and one member
// nobody has opened, and answers the member's token and piece.
func seedMember(t *testing.T, dir string) (string, string) {
	t.Helper()
	d := integrationDatabase(t, dir)
	st := store.New(d, store.Config{Now: func() time.Time { return integrationTime }, Rand: &integrationRandom{}})
	c, err := st.CreateCampaign(context.Background(), store.Campaign{Name: "pages", CreatedUserID: "owner", Channels: []string{store.ChannelMail}, Destination: integrationPage})
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := st.AddMember(context.Background(), store.MemberInput{Campaign: c.ID, Candidate: "cand_0000000000000001", UserID: "owner", Channels: c.Channels})
	if err = errors.Join(err, d.Close()); err != nil {
		t.Fatal(err)
	}
	return m.Pieces[0].Piece.Token, m.Pieces[0].Piece.ID
}

func (r *integrationRun) leads(token, want string) {
	r.t.Helper()
	if status, header := r.request("GET", "/t/"+token, "", "", nil); status != 302 || header.Get("Location") != want {
		r.t.Fatalf("sent to %q with %d, want %q", header.Get("Location"), status, want)
	}
}

// R-Y9T5-3PM3 R-YC8X-V93H
func TestRunChecksPages(t *testing.T) {
	dir := t.TempDir()
	token, piece := seedMember(t, dir)
	var status atomic.Int32
	status.Store(http.StatusInternalServerError)
	site := &integrationSite{answer: func(*http.Request) (int, error) { return int(status.Load()), nil }}
	clock, timer := newIntegrationClock(), newIntegrationTimer(time.Minute)
	r := startIntegration(t, integrationOptions{dir: dir, site: site, now: clock.now, checkAfter: timer.after})
	next := timer.next(t)
	pass := func() {
		t.Helper()
		next <- clock.now()
		next = timer.next(t)
	}
	r.leads(token, integrationPage)
	if asked := site.requests(); len(asked) != 0 {
		t.Fatalf("asked before a delivery: %v", asked)
	}
	pass()
	r.leads(token, integrationPage)
	clock.pass(5 * time.Minute)
	pass()
	r.leads(token, integrationHome)
	status.Store(http.StatusOK)
	clock.pass(time.Hour)
	pass()
	r.leads(token, integrationPage)
	if asked, want := site.requests(), []string{"GET " + integrationPage, "GET " + integrationPage, "GET " + integrationPage}; !reflect.DeepEqual(asked, want) {
		t.Fatalf("asked %v", asked)
	}
	var kept tools.Engagement
	r.call("engagement", map[string]any{"piece": piece}, &kept)
	if kept.Visits == nil || len(*kept.Visits) != 4 {
		t.Errorf("a check was kept as a visit: %+v", kept)
	}
	if code := r.stop(); code != cli.ExitSuccess {
		t.Fatal(code)
	}
	if len(timer.calls) != 0 {
		t.Error("timer called after the stop")
	}
}

// R-YC8X-V93H
func TestRunWithoutHTTPFailsEveryCheck(t *testing.T) {
	dir := t.TempDir()
	token, _ := seedMember(t, dir)
	clock, timer := newIntegrationClock(), newIntegrationTimer(time.Minute)
	r := startIntegration(t, integrationOptions{dir: dir, nilHTTP: true, now: clock.now, checkAfter: timer.after})
	create := map[string]any{"name": "unreachable", "channels": []string{"mail"}, "destination": integrationPage}
	r.refuse("create_campaign", create, tools.RefusePageUnreachable)
	delete(create, "destination")
	r.call("create_campaign", create, nil)
	timer.next(t) <- clock.now()
	next := timer.next(t)
	r.leads(token, integrationPage)
	clock.pass(5 * time.Minute)
	next <- clock.now()
	timer.next(t)
	r.leads(token, integrationHome)
	if code := r.stop(); code != cli.ExitSuccess {
		t.Fatal(code)
	}
}

// R-Y9T5-3PM3 R-QD1K-0939
func TestRunHeldPassDoesNotHoldTheSweep(t *testing.T) {
	dir, _ := seedIntegrationVisits(t, 1, false)
	entered := make(chan struct{})
	var asked atomic.Int32
	site := &integrationSite{answer: func(r *http.Request) (int, error) {
		asked.Add(1)
		close(entered)
		<-r.Context().Done()
		return 0, r.Context().Err()
	}}
	checks, sweeps := newIntegrationTimer(time.Minute), newIntegrationTimer(time.Hour)
	r := startIntegration(t, integrationOptions{dir: dir, site: site, checkAfter: checks.after, sweepAfter: sweeps.after})
	checks.next(t) <- integrationTime
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no pass began")
	}
	for range 2 {
		sweeps.next(t) <- integrationTime
	}
	sweeps.next(t)
	if len(r.bus.Events()) != 1 {
		t.Errorf("the sweep told %+v", r.bus.Events())
	}
	if len(checks.calls) != 0 {
		t.Error("timer called before the pass ended")
	}
	if code := r.stop(); code != cli.ExitSuccess {
		t.Fatal(code)
	}
	if len(checks.calls) != 0 || asked.Load() != 1 {
		t.Errorf("after the stop: %d timer calls, %d checks", len(checks.calls), asked.Load())
	}
}

// R-Y9T5-3PM3
func TestRunHeldSweepDoesNotHoldThePass(t *testing.T) {
	dir, _ := seedIntegrationVisits(t, 1, false)
	sink := &integrationCutoffSink{entered: make(chan struct{}), release: make(chan struct{})}
	checks, sweeps := newIntegrationTimer(time.Minute), newIntegrationTimer(time.Hour)
	r := startIntegration(t, integrationOptions{dir: dir, bus: sink, checkAfter: checks.after, sweepAfter: sweeps.after})
	sweeps.next(t) <- integrationTime
	select {
	case <-sink.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no sweep began")
	}
	checks.next(t) <- integrationTime
	checks.next(t)
	if got := r.site.requests(); !reflect.DeepEqual(got, []string{"GET " + integrationPage}) {
		t.Errorf("asked %v", got)
	}
	close(sink.release)
	if code := r.stop(); code != cli.ExitSuccess {
		t.Fatal(code)
	}
}

// quietListener has no connections. It waits on a channel, not on a socket,
// which synctest could not tell from work under way.
type quietListener struct {
	closed chan struct{}
	once   sync.Once
}

func (l *quietListener) Accept() (net.Conn, error) { <-l.closed; return nil, net.ErrClosed }
func (l *quietListener) Close() error              { l.once.Do(func() { close(l.closed) }); return nil }
func (l *quietListener) Addr() net.Addr            { return &net.UnixAddr{Name: "quiet", Net: "unix"} }

// R-Y9T5-3PM3
func TestRunStopWaitsForThePass(t *testing.T) {
	dir := t.TempDir()
	seedMember(t, dir)
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var asked, timers atomic.Int32
		site := &integrationSite{answer: func(r *http.Request) (int, error) {
			asked.Add(1)
			close(entered)
			<-r.Context().Done()
			<-release
			return 0, r.Context().Err()
		}}
		p, out, errout := inert(t, nil)
		env := map[string]string{"LISTEN_PID": "73", "LISTEN_FDS": "1"}
		trail, due := &telemetry.Capture{}, make(chan time.Time, 1)
		due <- integrationTime
		p.Pid, p.Dir, p.Unsetenv = 73, dir, nil
		p.LookupEnv = func(key string) (string, bool) { v, ok := env[key]; return v, ok }
		p.Inherit = func(uintptr) (net.Listener, error) { return &quietListener{closed: make(chan struct{})}, nil }
		p.Now = func() time.Time { return integrationTime }
		p.SweepAfter = func(time.Duration) <-chan time.Time { return make(chan time.Time) }
		p.CheckAfter = func(time.Duration) <-chan time.Time { timers.Add(1); return due }
		p.HTTP = &http.Client{Transport: site}
		p.Rand, p.Sink = &integrationRandom{}, trail
		p.Banner = page.New(pages.ServiceName, version.Identity{}).Banner
		p.MCP = func(w *telemetry.Writer) *mcp.Server {
			return mcp.NewServer(mcp.ServerConfig{Name: pages.ServiceName, Telemetry: w})
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan int, 1)
		go func() { done <- cli.Run(ctx, p) }()
		<-entered
		cancel()
		// Every goroutine is now as far as it gets while the check is held.
		synctest.Wait()
		for _, e := range trail.Events() {
			if e.Name == "service.stopping" {
				t.Error("the stop went on without the pass")
			}
		}
		select {
		case <-done:
			t.Error("the run ended without the pass")
			done <- 0
		default:
		}
		close(release)
		if code := <-done; code != cli.ExitSuccess || out.Len() != 0 || errout.Len() != 0 {
			t.Errorf("%d %q %q", code, out.String(), errout.String())
		}
		recorded := trail.Events()
		if len(recorded) == 0 || recorded[len(recorded)-1].Name != "service.stopping" {
			t.Errorf("recorded %+v", recorded)
		}
		if asked.Load() != 1 || timers.Load() != 1 {
			t.Errorf("%d checks, %d timer calls", asked.Load(), timers.Load())
		}
	})
}
