package pages_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"html/template"
	"io"
	"maps"
	mathrand "math/rand/v2"
	"net/http"
	"net/http/httptest"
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
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/pages"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const (
	host    = "scheduler.example.test"
	origin  = "https://" + host
	siteURL = "https://example.com/schedule/"
	meetURL = "https://meet.example.com/abc-defg-hij"
	ownerZ  = "America/Chicago"
	account = "account@example.com"
	token   = "made-up-access-token"

	clientAddress = "192.0.2.1" // of every request
)

// noon of a Monday in the owner's zone, the time most tests start at.
var noon = at(2026, time.December, 28, 12)

func zoneOf(name string) *time.Location {
	l, ok := when.Zone(name)
	if !ok {
		panic("no zone " + name)
	}
	return l
}

// at is an hour in the owner's zone.
func at(year int, month time.Month, day, hour int) time.Time {
	return time.Date(year, month, day, hour, 0, 0, 0, zoneOf(ownerZ))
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
	set      *template.Template
}

type option func(*settings.Settings)

// newFixture builds the pages over a real engine, which is never started, a real
// store and a fake Google.
func newFixture(t *testing.T, now time.Time, options ...option) *fixture {
	t.Helper()
	t.Setenv(services.Variable, "")
	f := &fixture{
		t: t, clock: now, google: &fakeGoogle{t: t, events: map[string]event{}, failing: map[string]int{}},
		settings: settings.Settings{
			DrainSeconds: 5, OwnerName: "Owen <Owner>", OwnerEmail: "owen@example.com", OwnerPhone: "(218) 555-0100",
			MeetURL: meetURL, OpenHour: 9, CloseHour: 17, FirstDay: time.Monday, LastDay: time.Friday, TimeZone: ownerZ,
			GoogleAccount: account, NoticeDays: 2,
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
	f.store = store.New(f.db, store.Config{Now: f.now, Rand: mathrand.NewChaCha8([32]byte{1}), Notice: f.settings.Notice(), RequestsPerHour: f.settings.RequestsPerHour, MaxHolds: f.settings.MaxHolds, EmailsPerDay: f.settings.EmailsPerDay,
		Write: func(kind string, b store.Booking, now time.Time) ([]byte, error) {
			return mails.Build(f.settings, kind, b, now)
		}})
	writer := telemetry.New(telemetry.Config{Service: pages.ServiceName, Sink: &telemetry.Capture{}, Stderr: io.Discard, Now: f.now, Rand: mathrand.NewChaCha8([32]byte{2}), Sleep: func(context.Context, time.Duration) {}})
	t.Cleanup(func() { writer.Shutdown(context.Background(), "test") })
	f.engine = calls.New(calls.Config{
		Store: f.store,
		Google: google.New(google.Config{
			HTTP: &http.Client{Transport: f.google}, Key: google.Key{Email: "signer@example.com", ID: "made-up-key", Private: private()},
			Account: account, Telemetry: writer, Now: f.now,
		}),
		Settings: f.settings, Telemetry: writer, Now: f.now,
		// No test moves its clock on while something waits.
		After: func(time.Duration) <-chan time.Time { return nil },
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

func (f *fixture) open(starts ...time.Time) {
	f.t.Helper()
	if _, err := f.store.Open(context.Background(), starts); err != nil {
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

// schedule makes a call of an hour with its event on the calendar, as Confirm
// does.
func (f *fixture) schedule(start time.Time, name, zone string) store.Booking {
	f.t.Helper()
	b, err := f.store.Schedule(context.Background(), f.hold(start, name, zone).ID, "", store.Sent)
	if err != nil {
		f.t.Fatal(err)
	}
	f.google.add(b.ID, b.Start, b.End())
	return b
}

// change gives a call another start and length, whatever the hours the owner can
// open.
func (f *fixture) change(b store.Booking, start time.Time, minutes int) store.Booking {
	f.t.Helper()
	b, err := f.store.Change(context.Background(), b.ID, start, minutes)
	if err != nil {
		f.t.Fatal(err)
	}
	f.google.add(b.ID, b.Start, b.End())
	return b
}

// waiting takes every email that is due, each with the result r, and returns their
// kinds, sorted.
func (f *fixture) waiting(r store.Result) []string {
	f.t.Helper()
	var kinds []string
	for {
		m, _, due, err := f.store.TakeMail(context.Background(), nil)
		if err != nil {
			f.t.Fatal(err)
		}
		if !due {
			slices.Sort(kinds)
			return kinds
		}
		if _, err := f.store.MailDone(context.Background(), m, r); err != nil {
			f.t.Fatal(err)
		}
		kinds = append(kinds, m.Kind)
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

// guest is nobody signed in.
func guest(*http.Request) {}

// another is somebody signed in who is not the owner.
func another(r *http.Request) { as("another", "another@example.com")(r) }

// asOwner is the owner, his address spelled otherwise, on his own page.
func asOwner(r *http.Request) {
	as("owner id", "Owen@Example.com")(r)
	r.Header.Set("Origin", origin)
}

func header(key, value string) edit {
	return func(r *http.Request) { r.Header.Set(key, value) }
}

func (f *fixture) do(method, target, body string, edits ...edit) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = host
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Real-IP", clientAddress)
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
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

func mediaType(w *httptest.ResponseRecorder) string {
	name, _, _ := strings.Cut(w.Header().Get("Content-Type"), ";")
	return name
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

// The operations of the fake Google.
const (
	opToken  = "token"
	opList   = "list"
	opInsert = "insert"
	opPatch  = "patch"
	opDelete = "delete"
	opSend   = "send"
)

// fakeGoogle answers as the token endpoint, the calendar and the mailbox do.
type fakeGoogle struct {
	t       *testing.T
	mu      sync.Mutex
	events  map[string]event
	failing map[string]int // by operation, the status it is answered with and not done
}

func (g *fakeGoogle) add(id string, start, end time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.events[id] = event{start.UTC(), end.UTC()}
}

func (g *fakeGoogle) remove(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.events, id)
}

func (g *fakeGoogle) event(id string) event {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.events[id]
}

// fail has every request for operation answered with status until it is 0.
func (g *fakeGoogle) fail(operation string, status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failing[operation] = status
}

// moment is a time as the calendar spells it.
type moment struct {
	DateTime time.Time `json:"dateTime"`
}

func (g *fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	status, answer := g.answer(r, body)
	content, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(content)), Request: r}, nil
}

// answer does what r asks. mu is held.
func (g *fakeGoogle) answer(r *http.Request, body []byte) (int, any) {
	const events = google.CalendarURL + "/calendars/primary/events"
	address, _, _ := strings.Cut(r.URL.String(), "?")
	id, one := strings.CutPrefix(address, events+"/")
	operation := map[string]string{
		"POST " + google.AccessURL: opToken,
		"GET " + events:            opList,
		"POST " + events:           opInsert,
		"POST " + google.GmailURL + "/users/me/messages/send": opSend,
	}[r.Method+" "+address]
	if one {
		operation = map[string]string{http.MethodPatch: opPatch, http.MethodDelete: opDelete}[r.Method]
	}
	if status := g.failing[operation]; status != 0 {
		return status, nil
	}
	if operation != opToken && r.Header.Get("Authorization") != "Bearer "+token {
		return http.StatusUnauthorized, nil
	}
	var sent struct {
		ID         string
		Start, End moment
	}
	switch operation {
	case opToken:
		return http.StatusOK, map[string]any{"access_token": token, "expires_in": 3600}
	case opList:
		items := []map[string]any{}
		for id, e := range g.events {
			items = append(items, map[string]any{"id": id, "status": "confirmed", "start": moment{e.start}, "end": moment{e.end}})
		}
		return http.StatusOK, map[string]any{"items": items}
	case opSend:
		return http.StatusOK, struct{}{}
	case opDelete:
		delete(g.events, id)
		return http.StatusNoContent, nil
	case opInsert, opPatch:
		if err := json.Unmarshal(body, &sent); err != nil {
			g.t.Error(err)
		}
		if operation == opInsert {
			id = sent.ID
		} else if _, known := g.events[id]; !known {
			return http.StatusNotFound, nil
		}
		g.events[id] = event{sent.Start.DateTime, sent.End.DateTime}
		return http.StatusOK, map[string]any{"id": id, "status": "confirmed", "hangoutLink": "https://meet.example.com/own-" + id}
	}
	g.t.Errorf("Google was sent an unexpected %s %s", r.Method, r.URL)
	return http.StatusNotFound, nil
}
