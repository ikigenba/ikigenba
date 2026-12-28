package pages_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"io"
	"maps"
	mathrand "math/rand/v2"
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
	siteURL  = "https://example.com/schedule/"
	meetURL  = "https://meet.example.com/abc-defg-hij"
	ownerZ   = "America/Chicago"
	account  = "account@example.com"
	token    = "made-up-access-token"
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
func days(first, last time.Weekday) option {
	return func(s *settings.Settings) { s.FirstDay, s.LastDay = first, last }
}
func inZone(name string) option { return func(s *settings.Settings) { s.TimeZone = name } }
func limits(requests, holds int) option {
	return func(s *settings.Settings) { s.RequestsPerHour, s.MaxHolds = requests, holds }
}

// newFixture builds the pages over a real engine and store and a fake Google.
// The engine makes no pass until start is called.
func newFixture(t *testing.T, now time.Time, options ...option) *fixture {
	t.Helper()
	t.Setenv(services.Variable, "")
	f := &fixture{
		t: t, clock: now, google: &fakeGoogle{events: map[string]event{}},
		tick: make(chan time.Time), passed: make(chan struct{}, 64),
		settings: settings.Settings{
			DrainSeconds: 5, OwnerName: "Owen <Owner>", OwnerEmail: "owen@example.com", OwnerPhone: "(218) 555-0100",
			MeetURL: meetURL, OpenHour: 9, CloseHour: 17, FirstDay: time.Monday, LastDay: time.Friday, TimeZone: ownerZ,
			GoogleAccount: account, NoticeHours: 48,
			RequestsPerHour: 1000, MaxHolds: 1000, EmailsPerDay: 1000, SiteURL: siteURL,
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

	f.services = filepath.Join(t.TempDir(), "services.json")
	list, err := json.Marshal(map[string]any{"services": []map[string]any{
		{"name": "auth", "url": "https://auth.example.test/", "description": "", "socket": "", "enabled": true, "mcp": false},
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
	f.store = store.New(f.db, store.Config{Now: f.now, Rand: mathrand.NewChaCha8([32]byte{1}), Notice: f.settings.Notice(), RequestsPerHour: f.settings.RequestsPerHour, MaxHolds: f.settings.MaxHolds, EmailsPerDay: f.settings.EmailsPerDay})
	writer := telemetry.New(telemetry.Config{Service: pages.ServiceName, Sink: &telemetry.Capture{}, Stderr: io.Discard, Now: f.now, Rand: mathrand.NewChaCha8([32]byte{2}), Sleep: func(context.Context, time.Duration) {}})
	t.Cleanup(func() { writer.Shutdown(context.Background(), "test") })
	f.engine = calls.New(calls.Config{
		Store: f.store,
		Google: google.New(google.Config{
			HTTP: &http.Client{Transport: f.google}, Key: google.Key{Email: "signer@example.com", ID: "made-up-key", Private: private()},
			Account: account, Telemetry: writer, Now: f.now,
		}),
		Settings: f.settings, Telemetry: writer, Now: f.now,
		After: func(time.Duration) <-chan time.Time {
			f.passed <- struct{}{}
			return f.tick
		},
	})
	f.handler = identity.Optional(pages.New(pages.Config{Calls: f.engine, Settings: f.settings, ServicesPath: f.services, Now: f.now}))
	return f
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

// unsent has Google refuse for good the email with a call's link. The emails
// queued before it are taken as sent.
func (f *fixture) unsent(b store.Booking) store.Booking {
	f.t.Helper()
	for {
		m, queued, err := f.store.NextMail(context.Background())
		if err != nil || !queued {
			f.t.Fatalf("no email with the link of %s is queued: %v", b.Name, err)
		}
		if m.Booking == b.ID && m.Kind == store.MailScheduled {
			if err := f.store.MailFailed(context.Background(), m.ID, true); err != nil {
				f.t.Fatal(err)
			}
			return f.booking(b.ID)
		}
		if err := f.store.MailDone(context.Background(), m.ID, true); err != nil {
			f.t.Fatal(err)
		}
	}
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
	status := map[string]int{"notfound": 404, "not-owner": 403, "went-wrong": 503}[name]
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

// wantForward fails unless w sends the browser on to an address and says nothing
// else to it.
func (f *fixture) wantForward(w *httptest.ResponseRecorder, status int, address string) {
	f.t.Helper()
	f.wantRedirect(w, status, address)
	for key, value := range map[string]string{"Location": address, "Cache-Control": "no-store", "Referrer-Policy": "no-referrer"} {
		if got := w.Header().Values(key); !slices.Equal(got, []string{value}) {
			f.t.Errorf("%s %q, want %q", key, got, value)
		}
	}
	if w.Body.Len() != 0 {
		f.t.Errorf("the body is %q", w.Body)
	}
}

// getTaken asks for the form for an hour nobody can have, which is answered with
// the calendar in zone.
func (f *fixture) getTaken(zone string) *httptest.ResponseRecorder {
	return f.get("/details?time=0001-01-01T00:00:00Z&zone=" + url.QueryEscape(zone))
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
	return data{"ZoneURL": "/", "ZoneChosen": true, "Zones": when.Choices(zoneOf(zone)), "Weekdays": columns, "Weeks": rows}
}

func (d data) with(key string, value any) data {
	d = maps.Clone(d)
	d[key] = value
	return d
}

var (
	wholeWeek = []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}
	workdays  = wholeWeek[:5]
)

func free(start time.Time, zone string) data {
	return data{"Time": when.At(start, zoneOf(zone)).Time, "URL": "/details?time=" + url.QueryEscape(start.UTC().Format("2006-01-02T15:04:05Z")) + "&zone=" + url.QueryEscape(zone)}
}

func taken(start time.Time, zone string) data {
	return data{"Time": when.At(start, zoneOf(zone)).Time, "URL": ""}
}

type event struct{ start, end time.Time }

// private is the key every test signs with, made by the run.
var private = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// signed says whether a token request carries a statement made with the test's
// key for the account.
func signed(body []byte) bool {
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return false
	}
	parts := strings.Split(form.Get("assertion"), ".")
	if len(parts) != 3 {
		return false
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var who struct{ Sub string }
	return rsa.VerifyPKCS1v15(&private().PublicKey, crypto.SHA256, digest[:], signature) == nil &&
		json.Unmarshal(claims, &who) == nil && who.Sub == account
}

// fakeGoogle answers as the token endpoint, the calendar and the mailbox do,
// and counts every request.
type fakeGoogle struct {
	mu       sync.Mutex
	events   map[string]event
	contacts int
	sentTo   []string // the recipient of each email
	failing  int      // the status every request is answered with, unless 0
	during   func()   // run once, inside the next request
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

// fail has every request answered with status, until it is told 0.
func (g *fakeGoogle) fail(status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failing = status
}

func (g *fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	var sent struct {
		ID         string `json:"id"`
		Raw        string `json:"raw"`
		Start, End struct {
			DateTime time.Time `json:"dateTime"`
		}
	}
	forToken := r.URL.String() == google.AccessURL
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			return nil, err
		}
		if len(body) > 0 && !forToken {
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
	standing, exists := g.events[id]
	switch {
	case g.failing != 0:
		status = g.failing
	case forToken && signed(body):
		answer = map[string]any{"access_token": token, "expires_in": 3600}
	case forToken:
		status = http.StatusBadRequest
	case r.Header.Get("Authorization") != "Bearer "+token:
		status = http.StatusUnauthorized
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
		answer = map[string]any{"id": id, "status": "confirmed", "start": map[string]any{"dateTime": standing.start.Format(time.RFC3339)}, "end": map[string]any{"dateTime": standing.end.Format(time.RFC3339)}}
	}
	content, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(content)), Request: r}, nil
}
