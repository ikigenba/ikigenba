package pages_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/connections"
	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/pages"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const (
	host     = "scheduler.example.test"
	origin   = "https://" + host
	meetURL  = "https://meet.example.com/abc-defg-hij"
	ownerZ   = "America/Chicago"
	wait     = 20 * time.Second
	formType = "application/x-www-form-urlencoded"
)

// noon of a Monday in the owner's zone, the time most tests start at.
var noon = at(ownerZ, 2026, time.December, 28, 12)

func zoneOf(name string) *time.Location {
	l, ok := when.Zone(name)
	if !ok {
		panic("no zone " + name)
	}
	return l
}

func at(zone string, year int, month time.Month, day, hour int) time.Time {
	return time.Date(year, month, day, hour, 0, 0, 0, zoneOf(zone))
}

type fixture struct {
	t        *testing.T
	mu       sync.Mutex
	clock    time.Time
	db       *db.DB
	store    *store.Store
	google   *fakeGoogle
	engine   *calls.Engine
	settings settings.Settings
	services string
	handler  http.Handler
	tick     chan time.Time
	passed   chan struct{}
	set      *template.Template
}

type option func(*settings.Settings)

func hours(first, last int) option {
	return func(s *settings.Settings) { s.OpenHour, s.CloseHour = first, last }
}
func inZone(name string) option { return func(s *settings.Settings) { s.TimeZone = name } }
func limits(requests, holds, emails int) option {
	return func(s *settings.Settings) { s.RequestsPerHour, s.MaxHolds, s.EmailsPerDay = requests, holds, emails }
}

// newFixture builds the pages over a real engine and store, a fake Google and
// a fake connections. The engine makes no pass until start is called.
func newFixture(t *testing.T, now time.Time, options ...option) *fixture {
	t.Helper()
	t.Setenv(services.Variable, "")
	f := &fixture{
		t: t, clock: now, google: &fakeGoogle{events: map[string]event{}},
		tick: make(chan time.Time), passed: make(chan struct{}, 64),
		settings: settings.Settings{
			DrainSeconds: 5, OwnerName: "Owen <Owner>", OwnerEmail: "owen@example.com", OwnerPhone: "(218) 555-0100",
			MeetURL: meetURL, OpenHour: 9, CloseHour: 17, TimeZone: ownerZ,
			CalendarAccount: "calendar@example.com", SendingAccount: "bot@example.com",
			RequestsPerHour: 1000, MaxHolds: 1000, EmailsPerDay: 1000,
		},
	}
	for _, o := range options {
		o(&f.settings)
	}
	set, err := template.New("").Option("missingkey=error").ParseFS(scheduler.Assets(), "*.html")
	if err != nil {
		t.Fatal(err)
	}
	f.set = set

	dir, err := os.MkdirTemp("", "pages") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	f.serveConnections(socket)
	f.services = filepath.Join(dir, "services.json")
	list, err := json.Marshal(map[string]any{"services": []map[string]any{
		{"name": "auth", "url": "https://auth.example.test/", "description": "", "socket": "", "enabled": true, "mcp": false},
		{"name": "connections", "url": "https://connections.example.test/", "description": "", "socket": socket, "enabled": true, "mcp": false},
		{"name": "scheduler", "url": origin, "description": "", "socket": "", "enabled": true, "mcp": true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.services, list, 0o600); err != nil {
		t.Fatal(err)
	}

	f.db, err = db.Open(context.Background(), db.Config{Path: filepath.Join(t.TempDir(), "scheduler.db"), Migrations: scheduler.Migrations(), Now: f.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Close() })
	f.store = store.New(f.db, store.Config{Now: f.now, Rand: rand.NewChaCha8([32]byte{1}), RequestsPerHour: f.settings.RequestsPerHour, MaxHolds: f.settings.MaxHolds, EmailsPerDay: f.settings.EmailsPerDay})
	for _, email := range []string{f.settings.CalendarAccount, f.settings.SendingAccount} {
		if err := f.store.Learn(context.Background(), email, "user of "+email); err != nil {
			t.Fatal(err)
		}
	}
	writer := telemetry.New(telemetry.Config{Service: pages.ServiceName, Sink: &telemetry.Capture{}, Stderr: io.Discard, Now: f.now, Rand: rand.NewChaCha8([32]byte{2}), Sleep: func(context.Context, time.Duration) {}})
	t.Cleanup(func() { writer.Shutdown(context.Background(), "test") })
	f.engine = calls.New(calls.Config{
		Store: f.store,
		Google: google.New(google.Config{
			HTTP:        &http.Client{Transport: f.google},
			Connections: connections.NewClient(connections.ClientConfig{Service: services.Entry{Name: "connections", Socket: socket}, Telemetry: writer}),
			Telemetry:   writer,
		}),
		Settings: f.settings, ServicesPath: f.services, Telemetry: writer, Now: f.now,
		After: func(time.Duration) <-chan time.Time {
			f.passed <- struct{}{}
			return f.tick
		},
	})
	f.handler = newHandler(f)
	return f
}

func newHandler(f *fixture) http.Handler {
	return identity.Optional(pages.New(pages.Config{Calls: f.engine, Settings: f.settings, ServicesPath: f.services, Now: f.now}))
}

func (f *fixture) serveConnections(socket string) {
	listener, err := net.Listen("unix", socket)
	if err != nil {
		f.t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: wait, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f.google.contacted()
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "made-up", "expires": "2030-01-01T00:00:00Z", "account": "someone", "scopes": []string{google.CalendarScope, google.MailScope}})
	})}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(listener) }()
	f.t.Cleanup(func() { _ = srv.Close(); <-done })
}

func (f *fixture) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clock
}

func (f *fixture) setClock(now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = now
}

// start begins the engine and returns once its first pass has ended.
func (f *fixture) start() *fixture {
	f.t.Helper()
	f.engine.Start(context.Background())
	f.t.Cleanup(func() { f.engine.Stop(context.Background()) })
	f.awaitPass()
	return f
}

// pass runs one more pass, errands included.
func (f *fixture) pass() {
	f.t.Helper()
	select {
	case f.tick <- f.now():
	case <-time.After(wait):
		f.t.Fatal("the engine does not wait for the timer")
	}
	f.awaitPass()
}

func (f *fixture) awaitPass() {
	f.t.Helper()
	select {
	case <-f.passed:
	case <-time.After(wait):
		f.t.Fatal("no pass ended")
	}
}

func (f *fixture) open(starts ...time.Time) {
	f.t.Helper()
	if _, err := f.store.Open(context.Background(), starts); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) close(start time.Time) {
	f.t.Helper()
	if _, err := f.store.Close(context.Background(), []time.Time{start}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) hold(start time.Time, name, zone string) store.Booking {
	f.t.Helper()
	f.open(start)
	b, err := f.store.Hold(context.Background(), store.Request{Start: start, Name: name, Email: strings.ToLower(strings.Fields(name)[0]) + "@example.com", Phone: "+44 20 7946 0000", Note: "a note of " + name, Zone: zone})
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

// schedule makes a call that Google holds an event for, as Confirm leaves it.
func (f *fixture) schedule(start time.Time, name, zone string) store.Booking {
	f.t.Helper()
	b := f.hold(start, name, zone)
	if _, err := f.store.Mark(context.Background(), b.ID); err != nil {
		f.t.Fatal(err)
	}
	b, err := f.store.Schedule(context.Background(), b.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	f.google.add(b.ID, b.Start, b.Start.Add(time.Hour))
	return b
}

func (f *fixture) booking(id string) store.Booking {
	f.t.Helper()
	b, err := f.store.ByID(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

func (f *fixture) records() []store.Hour {
	f.t.Helper()
	list, err := f.store.Hours(context.Background(), time.Unix(0, 0))
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

type edit func(*http.Request)

func as(id, email string) edit {
	return func(r *http.Request) {
		r.Header.Set("X-User-Id", id)
		r.Header.Set("X-User-Email", email)
	}
}

// asOwner is the owner, his address spelled otherwise, on his own page.
func asOwner(r *http.Request) {
	as("owner id", "Owen@Example.com")(r)
	r.Header.Set("Origin", origin)
}

func header(key string, values ...string) edit {
	return func(r *http.Request) { r.Header[key] = values }
}

func (f *fixture) do(method, target, body string, edits ...edit) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = host
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Real-IP", "192.0.2.1")
	if method == http.MethodPost {
		r.Header.Set("Content-Type", formType)
	}
	for _, e := range edits {
		e(r)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func (f *fixture) get(target string, edits ...edit) *httptest.ResponseRecorder {
	return f.do(http.MethodGet, target, "", edits...)
}

func (f *fixture) post(target string, form url.Values, edits ...edit) *httptest.ResponseRecorder {
	return f.do(http.MethodPost, target, form.Encode(), edits...)
}

type data map[string]any

// want fails unless w is the named page, whole, with this data.
func (f *fixture) want(w *httptest.ResponseRecorder, name string, d data) {
	f.t.Helper()
	d = maps.Clone(d)
	if d == nil {
		d = data{}
	}
	d["Owner"] = data{"Name": "Owen <Owner>", "Email": "owen@example.com", "Phone": "(218) 555-0100", "PhoneDial": "+12185550100"}
	if _, ok := d["Year"]; !ok {
		d["Year"] = f.now().In(zoneOf(f.settings.TimeZone)).Year()
	}
	var body bytes.Buffer
	if err := f.set.ExecuteTemplate(&body, name, d); err != nil {
		f.t.Fatal(err)
	}
	status := map[string]int{"notfound": 404, "not-owner": 403}[name]
	if status == 0 {
		status = 200
	}
	if w.Code != status {
		f.t.Errorf("status %d, want %d for %s", w.Code, status, name)
	}
	for key, value := range map[string]string{"Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store", "Referrer-Policy": "same-origin"} {
		if got := w.Header().Values(key); len(got) != 1 || got[0] != value {
			f.t.Errorf("%s %q, want %q", key, got, value)
		}
	}
	if got := w.Body.String(); got != body.String() {
		f.t.Fatalf("not the page %s expected: %s", name, difference(got, body.String()))
	}
}

func difference(got, want string) string {
	i := 0
	for i < len(got) && i < len(want) && got[i] == want[i] {
		i++
	}
	around := func(s string) string { return strconv.Quote(s[max(0, i-80):min(len(s), i+160)]) }
	return "\n got " + around(got) + "\nwant " + around(want)
}

func (f *fixture) wantNotFound(w *httptest.ResponseRecorder) {
	f.t.Helper()
	f.want(w, "notfound", data{"CalendarURL": "/"})
}

func (f *fixture) wantRedirect(w *httptest.ResponseRecorder, status int, location string) {
	f.t.Helper()
	if w.Code != status || w.Header().Get("Location") != location {
		f.t.Fatalf("answered %d to %q, want %d to %q", w.Code, w.Header().Get("Location"), status, location)
	}
}

func (f *fixture) wantText(w *httptest.ResponseRecorder, status int, body string) {
	f.t.Helper()
	if w.Code != status || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != body {
		f.t.Fatalf("answered %d %q %q, want %d %q", w.Code, w.Header().Get("Content-Type"), w.Body.String(), status, body)
	}
}

// slots is what an expected calendar shows, by date as the page writes it.
type slots map[string][]data

// calendar is the data of a calendar whose weeks are the ones named by their
// dates, one for each column.
func calendar(zone string, columns []string, weeks [][]string, s slots) data {
	rows := []data{}
	for _, dates := range weeks {
		days := []data{}
		for i, date := range dates {
			days = append(days, data{"Weekday": columns[i], "Date": date, "Slots": s[date]})
		}
		rows = append(rows, data{"Days": days})
	}
	return data{"ZoneURL": "/", "ZoneChosen": true, "Zones": when.Choices(zoneOf(zone)), "Weekdays": columns, "Weeks": rows, "JustTaken": false}
}

func (d data) with(key string, value any) data {
	d = maps.Clone(d)
	d[key] = value
	return d
}

var workdays = []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday"}

func free(start time.Time, zone string) data {
	return data{"Time": when.At(start, zoneOf(zone)).Time, "URL": "/details?time=" + url.QueryEscape(start.UTC().Format("2006-01-02T15:04:05Z")) + "&zone=" + url.QueryEscape(zone)}
}

func taken(start time.Time, zone string) data {
	return data{"Time": when.At(start, zoneOf(zone)).Time, "URL": ""}
}

type event struct{ start, end time.Time }

// fakeGoogle answers as the calendar and the mailbox do, and counts every
// contact, connections' part of one included.
type fakeGoogle struct {
	mu       sync.Mutex
	events   map[string]event
	contacts int
	sentTo   []string // the recipient of each email
	failing  bool
	during   func() // run once, inside the next request
}

func (g *fakeGoogle) contacted() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.contacts++
}

func (g *fakeGoogle) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.contacts
}

func (g *fakeGoogle) recipients() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.sentTo)
}

func (g *fakeGoogle) add(id string, start, end time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.events[id] = event{start, end}
}

func (g *fakeGoogle) has(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.events[id]
	return ok
}

func (g *fakeGoogle) fail(failing bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failing = failing
}

func (g *fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	var sent struct {
		ID         string `json:"id"`
		Raw        string `json:"raw"`
		Start, End struct {
			DateTime time.Time `json:"dateTime"`
		}
	}
	if r.Body != nil {
		body, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			return nil, err
		}
		if len(body) > 0 {
			if err := json.Unmarshal(body, &sent); err != nil {
				return nil, err
			}
		}
	}
	g.mu.Lock()
	during := g.during
	g.during = nil
	g.mu.Unlock()
	if during != nil {
		during()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.contacts++
	status, answer := http.StatusOK, any(map[string]any{})
	const events = "/calendar/v3/calendars/primary/events"
	id := strings.TrimPrefix(r.URL.Path, events+"/")
	_, exists := g.events[id]
	switch {
	case g.failing:
		status = http.StatusInternalServerError
	case r.URL.Path == "/gmail/v1/users/me/messages/send":
		raw, err := base64.URLEncoding.DecodeString(sent.Raw)
		if err != nil {
			return nil, err
		}
		message, err := mail.ReadMessage(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		g.sentTo = append(g.sentTo, message.Header.Get("To"))
	case r.URL.Path == events && r.Method == http.MethodGet:
		from, err := time.Parse(time.RFC3339, r.URL.Query().Get("timeMin"))
		if err != nil {
			return nil, err
		}
		to, err := time.Parse(time.RFC3339, r.URL.Query().Get("timeMax"))
		if err != nil {
			return nil, err
		}
		items := []map[string]any{}
		for id, e := range g.events {
			if e.end.After(from) && e.start.Before(to) {
				items = append(items, map[string]any{"id": id, "status": "confirmed", "start": map[string]any{"dateTime": e.start.Format(time.RFC3339)}, "end": map[string]any{"dateTime": e.end.Format(time.RFC3339)}})
			}
		}
		answer = map[string]any{"items": items}
	case r.URL.Path == events && r.Method == http.MethodPost:
		if _, ok := g.events[sent.ID]; ok {
			status = http.StatusConflict
			break
		}
		g.events[sent.ID] = event{sent.Start.DateTime, sent.End.DateTime}
	case !exists:
		status = http.StatusNotFound
	case r.Method == http.MethodDelete:
		delete(g.events, id)
		status = http.StatusNoContent
	default:
		answer = map[string]any{"id": id, "status": "confirmed"}
	}
	body, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
}
