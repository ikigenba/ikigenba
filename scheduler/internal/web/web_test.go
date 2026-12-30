package web_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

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
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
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

// fakeGoogle gives a token and keeps an empty calendar that takes every event
// and makes the conference it asks for.
type fakeGoogle struct{}

func (fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	var sent struct {
		ConferenceData struct {
			CreateRequest struct {
				RequestID string `json:"requestId"`
			} `json:"createRequest"`
		} `json:"conferenceData"`
	}
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
		if r.Header.Get("Content-Type") == "application/json" {
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				return nil, err
			}
		}
	}
	body := `{"items":[]}`
	if r.URL.String() == google.AccessURL {
		body = `{"access_token":"made-up-access-token-of-some-length","expires_in":3600}`
	} else if request := sent.ConferenceData.CreateRequest.RequestID; request != "" && r.URL.Query().Get("conferenceDataVersion") == "1" {
		body = `{"hangoutLink":"https://meet.example.com/` + request + `"}`
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// atOnce is a timer that is over as soon as it is set, for the wait for a Meet
// link.
func atOnce(time.Duration) <-chan time.Time {
	over := make(chan time.Time, 1)
	over <- time.Time{}
	return over
}

type fixture struct {
	cfg     web.Config
	db      *db.DB
	store   *store.Store
	capture *telemetry.Capture
	passed  chan struct{} // receives once for each pass that ended
}

// newFixture builds a Config whose Pages and Visitor are scheduler's own.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Setenv(services.Variable, "")
	s := settings.Settings{
		DrainSeconds: 5, OwnerName: "Olive Owner", OwnerEmail: "owner@example.com", OwnerPhone: "(218) 555-0100",
		MeetURL: "https://meet.example.com/abc-defg-hij", OpenHour: 9, CloseHour: 17,
		FirstDay: time.Monday, LastDay: time.Friday, TimeZone: "America/Chicago",
		GoogleAccount: "account@example.com", NoticeDays: 2,
		RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100, SiteURL: "https://example.com/schedule/",
	}
	d, err := db.Open(context.Background(), db.Config{Path: filepath.Join(t.TempDir(), "scheduler.db"), Migrations: scheduler.Migrations(), Now: now, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{db: d, capture: &telemetry.Capture{}, passed: make(chan struct{}, 8)}
	w := telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: f.capture, Stderr: io.Discard, Now: now, Sleep: func(context.Context, time.Duration) {}, Rand: &counting{}})
	f.store = store.New(d, store.Config{Now: now, Rand: &counting{}, Notice: s.Notice(), RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100})
	engine := calls.New(calls.Config{
		Store: f.store,
		Google: google.New(google.Config{
			HTTP: &http.Client{Transport: fakeGoogle{}}, Key: google.Key{Email: "signer@example.com", ID: "made-up-key", Private: private},
			Account: s.GoogleAccount, Telemetry: w, Now: now, After: atOnce,
		}),
		Settings: s, Telemetry: w, Now: now,
		After: func(d time.Duration) <-chan time.Time {
			if d == calls.StartingEvery {
				return nil
			}
			f.passed <- struct{}{}
			return nil
		},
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
		Visitor:  visitor.New(visitor.Config{Calls: engine, Settings: s, Now: now}),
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
	if body != "" && r.Header.Get("Content-Type") == "" {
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

// R-X60T-I1SH
func TestConfigShape(_ *testing.T) {
	_ = web.Config(struct {
		MCP            *mcp.Server
		Pages, Visitor http.Handler
		Calls          *calls.Engine
		Settings       settings.Settings
		Telemetry      *telemetry.Writer
		Now            func() time.Time
	}{})
	func(func(web.Config) http.Handler) {}(web.Handler)
}

// R-X60T-I1SH R-X78P-VTJ6
func TestEveryOtherPathIsPages(t *testing.T) {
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
	for _, path := range []string{"/", "/owner", "/mcp/", "/mcp/x", "/MCP", "//mcp", "/x/../mcp", "/events", "/declarations", "/_appkit/theme.css", "/confirm?k=x", "/visitor", "/visitors/x", "/Visitor/calendar", "/x/visitor/calendar", "//visitor/calendar"} {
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

// R-X60T-I1SH R-X78P-VTJ6
func TestVisitorsCalls(t *testing.T) {
	f := newFixture(t)
	f.cfg.Pages = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { t.Errorf("pages were asked for %s", r.URL) })
	var got []string
	f.cfg.Visitor = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		got = append(got, r.Method+" "+r.URL.String()+" "+string(body))
		w.Header().Set("X-Visitor", "fixture")
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "made-up answer")
	})
	h := web.Handler(f.cfg)
	for _, path := range []string{"/visitor/", "/visitor/calendar?zone=UTC", "/visitor/hold", "/visitor/nothing/here", "/visitor//", "/visitor/../owner", "/visitor/mcp"} {
		for _, method := range []string{"GET", "HEAD", "POST", "DELETE"} {
			for _, header := range []http.Header{person("", ""), person("user-owner", "owner@example.com")} {
				got = nil
				same(t, method+" "+path, do(h, method, path, "made-up body", header), do(f.cfg.Visitor, method, path, "made-up body", header))
				if len(got) != 2 || got[0] != got[1] {
					t.Fatalf("%s %s reached the calls as %q", method, path, got)
				}
			}
		}
	}
}

// R-X78P-VTJ6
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
		{identity.Caller{UserID: "user-other", Email: "other@example.com"}, true, 0},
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

// R-7E6A-HHHI
func TestNoCookies(t *testing.T) {
	f := newFixture(t)
	h := web.Handler(f.cfg)
	hour := func(n int) time.Time { return time.Date(2027, 1, 11, 15+n, 0, 0, 0, time.UTC) }
	if _, err := f.store.Open(t.Context(), []time.Time{hour(0), hour(1), hour(2), hour(3), hour(4)}); err != nil {
		t.Fatal(err)
	}
	f.cfg.Calls.Start(context.Background())
	select {
	case <-f.passed:
	case <-time.After(10 * time.Second):
		t.Fatal("the first pass did not end")
	}
	if !f.cfg.Calls.Ready() {
		t.Fatalf("Google is %q", f.cfg.Calls.Google().State)
	}
	hold := func(n int, email string) store.Booking {
		t.Helper()
		b, err := f.store.Hold(t.Context(), store.Request{Start: hour(n), Name: "Dana Reed", Email: email, Zone: "America/Chicago"})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	held, second := hold(0, "a@example.com"), hold(1, "b@example.com")
	const free = "/details?time=2027-01-11T18:00:00Z"
	paths := []string{
		"/", "/?zone=Asia/Tokyo", free, free + "&fix=" + held.Fix, "/details?time=x", "/confirm?k=x", "/confirm?k=" + held.Link, "/cancel?k=x", "/cancel?k=" + held.Link,
		"/video-call.ics?k=x", "/video-call.ics?k=" + held.Link, "/owner", "/owner/times", "/owner/cancel?call=x", "/assets/scheduler.css", "/nothing-here", "/mcp",
		"/visitor/calendar", "/visitor/hold", "/visitor/nothing-here", "/visitor/video-call.ics?k=x", "/visitor/video-call.ics?k=" + held.Link,
	}
	callers := []http.Header{person("", ""), person("user-owner", "owner@example.com"), person("user-other", "other@example.com")}
	for _, header := range callers {
		header.Set("Cookie", "made-up=value; typed=x; hold="+held.Fix)
	}
	ask := func(method, path, body, contentType, origin string, header http.Header) *httptest.ResponseRecorder {
		t.Helper()
		header = header.Clone()
		header.Set("Content-Type", contentType)
		if origin != "" {
			header.Set("Origin", origin)
		}
		w := do(h, method, path, body, header)
		if got := w.Header().Values("Set-Cookie"); len(got) != 0 {
			t.Fatalf("%s %s set %q", method, path, got)
		}
		return w
	}
	const formType = "application/x-www-form-urlencoded"
	everything := func() {
		t.Helper()
		form := url.Values{"name": {"Dana Reed"}, "email": {"d@example.com"}, "zone": {"UTC"}}.Encode()
		for _, header := range callers {
			for _, method := range []string{"GET", "HEAD", "POST", "DELETE"} {
				for _, path := range paths {
					ask(method, path, form, formType, "https://scheduler.example.com", header)
				}
			}
		}
	}
	everything()

	// Each answer of a visitor's call, and what the owner's forms do.
	call := func(path, state string, body map[string]string) map[string]any {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := ask("POST", "/visitor/"+path, string(b), "application/json", "https://example.com", callers[0])
		var answer map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || answer["state"] != state {
			t.Fatalf("%s is answered %q, %v; want %s", path, w.Body, err, state)
		}
		return answer
	}
	wanted := map[string]string{"time": hour(2).Format(time.RFC3339)}
	call("details", visitor.StateDetails, wanted)
	wanted["name"], wanted["email"] = "Dana Reed", "c@example.com"
	given := call("hold", visitor.StateCheckEmail, wanted)
	wanted["fix"], _ = given["fix"].(string)
	call("hold", visitor.StateCheckEmail, wanted)
	call("confirm", visitor.StateScheduled, map[string]string{"secret": held.Link})
	call("booking", visitor.StateScheduled, map[string]string{"secret": held.Link})
	call("hold", visitor.StateAlreadyBooked, map[string]string{"time": hour(3).Format(time.RFC3339), "name": "Dana Reed", "email": "a@example.com"})
	call("cancel", visitor.StateCancelled, map[string]string{"secret": second.Link})
	if w := ask("GET", "/visitor/video-call.ics?k="+held.Link, "", "", "", callers[0]); w.Code != http.StatusOK {
		t.Fatalf("the calendar file is answered %d", w.Code)
	}
	for path, form := range map[string]string{"/owner/times": "close=" + hour(4).Format(time.RFC3339), "/owner/cancel?call=" + held.ID: ""} {
		if w := ask("POST", path, form, formType, "https://scheduler.example.com", callers[1]); w.Code != http.StatusSeeOther {
			t.Fatalf("%s is answered %d", path, w.Code)
		}
	}
	f.db.SetFailing(true)
	everything()
	f.db.SetFailing(false)
}
