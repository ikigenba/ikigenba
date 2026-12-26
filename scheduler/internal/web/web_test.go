package web_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/connections"
	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/pages"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
	"github.com/ikigenba/ikigenba/scheduler/internal/web"
)

func now() time.Time { return time.Date(2027, 1, 4, 14, 0, 0, 0, time.UTC) }

// counting is a source of bytes that never repeats soon.
type counting struct {
	mu sync.Mutex
	n  byte
}

func (c *counting) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range p {
		c.n++
		p[i] = c.n
	}
	return len(p), nil
}

type noGoogle struct{}

func (noGoogle) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no answer from the fake")
}

type fixture struct {
	cfg     web.Config
	db      *db.DB
	store   *store.Store
	capture *telemetry.Capture
}

// newFixture builds a Config whose Pages are scheduler's own.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Setenv(services.Variable, "")
	s := settings.Settings{
		DrainSeconds: 5, OwnerName: "Olive Owner", OwnerEmail: "owner@example.com", OwnerPhone: "(218) 555-0100",
		MeetURL: "https://meet.example.com/abc-defg-hij", OpenHour: 9, CloseHour: 17, TimeZone: "America/Chicago",
		CalendarAccount: "calendar@example.com", SendingAccount: "bot@example.com",
		RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100,
	}
	d, err := db.Open(context.Background(), db.Config{Path: filepath.Join(t.TempDir(), "scheduler.db"), Migrations: scheduler.Migrations(), Now: now, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{db: d, capture: &telemetry.Capture{}}
	w := telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: f.capture, Stderr: io.Discard, Now: now, Sleep: func(context.Context, time.Duration) {}, Rand: &counting{}})
	f.store = store.New(d, store.Config{Now: now, Rand: &counting{}, RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100})
	engine := calls.New(calls.Config{
		Store: f.store,
		Google: google.New(google.Config{
			HTTP:        &http.Client{Transport: noGoogle{}},
			Connections: connections.NewClient(connections.ClientConfig{Telemetry: w}),
			Telemetry:   w,
		}),
		Settings: s, Telemetry: w, Now: now,
		After: func(time.Duration) <-chan time.Time { return nil },
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		engine.Stop(ctx)
		w.Shutdown(ctx, "test")
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	f.cfg = web.Config{
		MCP:      mcp.NewServer(mcp.ServerConfig{Name: "scheduler", Version: "test", Telemetry: w}),
		Pages:    pages.New(pages.Config{Calls: engine, Settings: s, Now: now}),
		Calls:    engine,
		Settings: s, Telemetry: w, Now: now,
	}
	return f
}

func do(h http.Handler, method, path, body string, header http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://scheduler.example.com"+path, strings.NewReader(body))
	r.Header = header.Clone()
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Request-Id", "made-up-request")
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func person(user, email string) http.Header {
	h := http.Header{}
	if user != "" {
		h.Set("X-User-Id", user)
	}
	if email != "" {
		h.Set("X-User-Email", email)
	}
	return h
}

func same(t *testing.T, what string, got, want *httptest.ResponseRecorder) {
	t.Helper()
	if got.Code != want.Code || !reflect.DeepEqual(got.Header(), want.Header()) || got.Body.String() != want.Body.String() {
		t.Fatalf("%s:\ngot  %d %v %q\nwant %d %v %q", what, got.Code, got.Header(), got.Body, want.Code, want.Header(), want.Body)
	}
}

func (f *fixture) userID(t *testing.T, email string) string {
	t.Helper()
	id, err := f.store.UserID(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// R-GIEQ-M5QP
func TestConfigShape(_ *testing.T) {
	_ = web.Config(struct {
		MCP       *mcp.Server
		Pages     http.Handler
		Calls     *calls.Engine
		Settings  settings.Settings
		Telemetry *telemetry.Writer
		Now       func() time.Time
	}{})
	func(func(web.Config) http.Handler) {}(web.Handler)
}

// R-GIEQ-M5QP R-GJMM-ZXHE
func TestEveryPathButMCPIsPages(t *testing.T) {
	f := newFixture(t)
	type seen struct {
		path   string
		caller identity.Caller
		known  bool
	}
	var got []seen
	f.cfg.Pages = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := identity.FromContext(r.Context())
		got = append(got, seen{r.URL.Path, c, ok})
		w.Header().Set("X-Pages", "fixture")
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "made-up page")
	})
	h := web.Handler(f.cfg)
	callers := []struct {
		header http.Header
		caller identity.Caller
	}{
		{person("", ""), identity.Caller{RequestID: "made-up-request"}},
		{person("", "owner@example.com"), identity.Caller{RequestID: "made-up-request"}},
		{person("user-owner", "owner@example.com"), identity.Caller{UserID: "user-owner", Email: "owner@example.com", RequestID: "made-up-request"}},
	}
	for _, path := range []string{"/", "/owner", "/mcp/", "/mcp/x", "/MCP", "//mcp", "/x/../mcp", "/events", "/declarations", "/_appkit/theme.css", "/confirm?k=x"} {
		for _, method := range []string{"GET", "HEAD", "POST", "DELETE"} {
			for _, x := range callers {
				got = nil
				w := do(h, method, path, "", x.header)
				same(t, method+" "+path, w, do(identity.Optional(f.cfg.Pages), method, path, "", x.header))
				if len(got) != 2 || got[0] != got[1] || got[0].caller != x.caller || !got[0].known {
					t.Fatalf("%s %s reached pages as %+v, want %+v", method, path, got, x.caller)
				}
			}
		}
	}
	got = nil
	for _, x := range callers {
		do(h, "POST", "/mcp", "", x.header)
	}
	if len(got) != 0 {
		t.Fatalf("pages answered /mcp: %+v", got)
	}
}

// R-GJMM-ZXHE
func TestMCP(t *testing.T) {
	f := newFixture(t)
	h := web.Handler(f.cfg)
	reference := mcp.NewServer(mcp.ServerConfig{Name: "scheduler", Version: "test", Telemetry: f.cfg.Telemetry})
	tools.Register(reference, tools.Config{Calls: f.cfg.Calls, Settings: f.cfg.Settings, Now: now})
	if got := f.cfg.MCP.Tools(); len(got) != 4 || !reflect.DeepEqual(got, reference.Tools()) {
		t.Fatalf("tools when built = %v", got)
	}
	for _, method := range []string{"GET", "HEAD", "POST", "DELETE"} {
		for _, header := range []http.Header{person("", ""), person("", "owner@example.com"), person("user-owner", "owner@example.com")} {
			for _, body := range []string{"", "{}", "made-up nonsense"} {
				same(t, method+" /mcp "+body, do(h, method, "/mcp", body, header), do(identity.Require(reference), method, "/mcp", body, header))
			}
		}
	}

	// The tools work with the handler's own engine, settings and clock.
	srv := httptest.NewServer(h)
	defer srv.Close()
	client := mcp.NewClient(mcp.ClientConfig{Endpoint: srv.URL + "/mcp", HTTPClient: srv.Client(), Name: "tests", Version: "test"})
	args := json.RawMessage(`{"from":"2027-01-04","to":"2027-01-04","days":["monday"],"start_hour":9,"end_hour":17}`)
	for _, x := range []struct {
		caller  identity.Caller
		refused bool
		hours   int
	}{
		{identity.Caller{UserID: "user-bot", Email: "bot@example.com"}, true, 0},
		{identity.Caller{UserID: "user-owner", Email: "owner@example.com"}, false, 8},
	} {
		result, err := client.CallTool(context.Background(), x.caller, "open_times", args)
		if err != nil || result.IsError() != x.refused {
			t.Fatalf("open_times for %v = %v %v", x.caller, result, err)
		}
		hours, err := f.store.Hours(context.Background(), now())
		if err != nil || len(hours) != x.hours {
			t.Fatalf("%d hours open, want %d: %v", len(hours), x.hours, err)
		}
	}
	if got := f.cfg.MCP.Tools(); len(got) != 4 {
		t.Fatalf("tools after requests = %v", got)
	}
}

// R-GKUJ-DP83
func TestSignedInRequestsTeach(t *testing.T) {
	const bot, calendar = "bot@example.com", "calendar@example.com"
	f := newFixture(t)
	learned := ""
	inner := f.cfg.Pages
	f.cfg.Pages = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		learned = f.userID(t, bot)
		inner.ServeHTTP(w, r)
	})
	h := web.Handler(f.cfg)

	twice := person("", bot)
	twice["X-User-Id"] = []string{"", "user-bot"}
	for _, header := range []http.Header{person("", bot), twice} {
		for _, path := range []string{"/", "/mcp", "/owner"} {
			do(h, "GET", path, "", header)
			if got := f.userID(t, bot); got != "" {
				t.Fatalf("a guest's GET %s taught %q", path, got)
			}
		}
	}
	do(h, "GET", "/", "", person("user-bot", bot))
	if learned != "user-bot" {
		t.Fatalf("the user id was %q when the page was answered", learned)
	}
	several := person("", bot)
	several["X-User-Id"] = []string{"user-first", "user-second"}
	do(h, "GET", "/", "", several)
	if got := f.userID(t, bot); got != "user-first" {
		t.Fatalf("learned %q from two values", got)
	}
	for i, x := range [][2]string{{"POST", "/mcp"}, {"GET", "/mcp"}, {"GET", "/nothing-here"}, {"POST", "/owner"}} {
		user := "user-calendar-" + string(rune('a'+i))
		do(h, x[0], x[1], "", person(user, calendar))
		if got := f.userID(t, calendar); got != user {
			t.Fatalf("%s %s taught %q, want %q", x[0], x[1], got, user)
		}
	}
	do(h, "GET", "/", "", person("user-other", "other@example.com"))
	if got := [3]string{f.userID(t, bot), f.userID(t, calendar), f.userID(t, "other@example.com")}; got != [3]string{"user-first", "user-calendar-d", ""} {
		t.Fatalf("user ids = %q", got)
	}
}

// R-GKUJ-DP83
func TestAnswersWhateverLearnReturns(t *testing.T) {
	f := newFixture(t)
	f.cfg.Pages = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "made-up page") })
	h := web.Handler(f.cfg)
	header := person("user-bot", "bot@example.com")
	f.db.SetFailing(true)
	if err := f.cfg.Calls.Learn(context.Background(), identity.Caller{UserID: "user-bot", Email: "bot@example.com"}); err == nil {
		t.Fatal("Learn did not fail")
	}
	page, tool := do(h, "GET", "/", "", header), do(h, "POST", "/mcp", "{}", header)
	f.db.SetFailing(false)
	same(t, "GET /", page, do(h, "GET", "/", "", header))
	same(t, "POST /mcp", tool, do(h, "POST", "/mcp", "{}", header))
	if page.Code != http.StatusOK || page.Body.String() != "made-up page" {
		t.Fatalf("answer = %d %q", page.Code, page.Body)
	}
}

// R-GM2F-RGYS
func TestNoCookies(t *testing.T) {
	f := newFixture(t)
	h := web.Handler(f.cfg)
	for _, header := range []http.Header{person("", ""), person("user-owner", "owner@example.com"), person("user-bot", "bot@example.com")} {
		header.Set("Cookie", "made-up=value")
		for _, method := range []string{"GET", "HEAD", "POST"} {
			for _, path := range []string{"/", "/?zone=Asia/Tokyo", "/details?time=2027-01-11T15:00:00Z", "/confirm?k=x", "/cancel?k=x", "/owner", "/owner/times", "/owner/cancel?call=x", "/assets/scheduler.css", "/nothing-here", "/mcp"} {
				if got := do(h, method, path, "", header).Header().Values("Set-Cookie"); len(got) != 0 {
					t.Fatalf("%s %s set %q", method, path, got)
				}
			}
		}
	}
}
