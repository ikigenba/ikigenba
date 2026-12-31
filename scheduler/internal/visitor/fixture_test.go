package visitor_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	mathrand "math/rand/v2"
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
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/pages"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/web"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const (
	siteURL = "https://example.com/schedule/"
	origin  = "https://example.com"
	chicago = "America/Chicago" // the owner's zone
	denver  = "America/Denver"
	tokyo   = "Asia/Tokyo"
	account = "account@example.com"
	token   = "made-up-access-token"
	wait    = 20 * time.Second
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
	return time.Date(year, month, day, hour, 0, 0, 0, zoneOf(chicago))
}

// january is 9 AM in the owner's zone on a day of January 2027, whose 4th is a
// Monday.
func january(day int) time.Time { return at(2027, time.January, day, 9) }

type fixture struct {
	t        *testing.T
	mu       sync.Mutex
	clock    time.Time
	db       *db.DB
	store    *store.Store
	google   *fakeGoogle
	engine   *calls.Engine
	settings settings.Settings
	handler  http.Handler
	trail    *telemetry.Writer
	tick     chan time.Time
	passed   chan struct{}
}

// newFixture builds the calls over a real engine and store and a fake Google.
// The engine makes no pass until start is called.
func newFixture(t *testing.T, options ...func(*settings.Settings)) *fixture {
	t.Helper()
	t.Setenv(services.Variable, "")
	f := &fixture{
		t: t, clock: noon, google: &fakeGoogle{events: map[string]event{}},
		tick: make(chan time.Time), passed: make(chan struct{}, 64),
		settings: settings.Settings{
			DrainSeconds: 5, OwnerName: "Owen Owner", OwnerEmail: "owen@example.com", OwnerPhone: "(218) 555-0100",
			MeetURL: "https://meet.example.com/abc-defg-hij", OpenHour: 9, CloseHour: 17, FirstDay: time.Monday, LastDay: time.Friday, TimeZone: chicago,
			GoogleAccount: account, NoticeDays: 2,
			RequestsPerHour: 1000, MaxHolds: 1000, EmailsPerDay: 1000, SiteURL: siteURL,
		},
	}
	for _, o := range options {
		o(&f.settings)
	}
	var err error
	f.db, err = db.Open(context.Background(), db.Config{Path: filepath.Join(t.TempDir(), "scheduler.db"), Migrations: scheduler.Migrations(), Now: f.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Close() })
	f.store = store.New(f.db, store.Config{Now: f.now, Rand: mathrand.NewChaCha8([32]byte{1}), Notice: f.settings.Notice(), RequestsPerHour: f.settings.RequestsPerHour, MaxHolds: f.settings.MaxHolds, EmailsPerDay: f.settings.EmailsPerDay})
	f.trail = telemetry.New(telemetry.Config{Service: "scheduler", Sink: &telemetry.Capture{}, Stderr: io.Discard, Now: f.now, Rand: mathrand.NewChaCha8([32]byte{2}), Sleep: func(context.Context, time.Duration) {}})
	t.Cleanup(func() { f.trail.Shutdown(context.Background(), "test") })
	f.engine = calls.New(calls.Config{
		Store: f.store,
		Google: google.New(google.Config{
			HTTP: &http.Client{Transport: f.google}, Key: google.Key{Email: "signer@example.com", ID: "made-up-key", Private: private()},
			Account: account, Telemetry: f.trail, Now: f.now, After: atOnce,
		}),
		Settings: f.settings, Telemetry: f.trail, Now: f.now,
		After: func(d time.Duration) <-chan time.Time {
			if d == calls.StartingEvery || d == calls.ConfirmWithin {
				return nil
			}
			f.passed <- struct{}{}
			return f.tick
		},
	})
	f.handler = visitor.New(visitor.Config{Calls: f.engine, Settings: f.settings, Now: f.now})
	return f
}

// everything is the handler of the whole scheduler, the pages and the tools
// with the calls.
func (f *fixture) everything() http.Handler {
	return web.Handler(web.Config{
		MCP:     mcp.NewServer(mcp.ServerConfig{Name: pages.ServiceName, Version: "test", Telemetry: f.trail}),
		Pages:   pages.New(pages.Config{Calls: f.engine, Settings: f.settings, Now: f.now}),
		Visitor: f.handler, Calls: f.engine, Settings: f.settings, Telemetry: f.trail, Now: f.now,
	})
}

// atOnce is a timer that is over as soon as it is set, for the wait for a Meet
// link.
func atOnce(time.Duration) <-chan time.Time {
	over := make(chan time.Time, 1)
	over <- time.Time{}
	return over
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

// hold holds an hour in the store, for somebody of that name in Denver.
func (f *fixture) hold(start time.Time, name string) store.Booking {
	f.t.Helper()
	f.open(start)
	b, err := f.store.Hold(context.Background(), store.Request{Start: start, Name: name, Email: strings.ToLower(name) + "@example.com", Phone: "555", Note: "a note\nof " + name, Zone: denver})
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

// schedule makes a call that Google may hold an event for, as Confirm leaves it.
func (f *fixture) schedule(start time.Time, name string) store.Booking {
	f.t.Helper()
	b := f.hold(start, name)
	if _, err := f.store.Mark(context.Background(), b.ID); err != nil {
		f.t.Fatal(err)
	}
	b, err := f.store.Schedule(context.Background(), b.ID, "", true)
	if err != nil {
		f.t.Fatal(err)
	}
	f.google.add(b.ID, start, start.Add(time.Hour))
	return b
}

func (f *fixture) cancel(b store.Booking) {
	f.t.Helper()
	if _, err := f.store.Cancel(context.Background(), b.ID, false); err != nil {
		f.t.Fatal(err)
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

// on returns the booking that occupies an hour.
func (f *fixture) on(start time.Time) store.Booking {
	f.t.Helper()
	for _, hour := range f.records() {
		if hour.Start.Equal(start) && hour.Booking != nil {
			return *hour.Booking
		}
	}
	f.t.Fatalf("nobody has the hour %s", start)
	return store.Booking{}
}

type edit func(*http.Request)

func header(key string, values ...string) edit {
	return func(r *http.Request) { r.Header[key] = values }
}

func (f *fixture) do(method, target, body string, edits ...edit) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("X-Real-IP", "192.0.2.1")
	r.Header.Set("Origin", origin)
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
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

func (d data) with(key string, value any) data {
	d = maps.Clone(d)
	d[key] = value
	return d
}

func spelled(value any) string {
	b, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (f *fixture) post(target string, body data, edits ...edit) *httptest.ResponseRecorder {
	return f.do(http.MethodPost, target, spelled(body), edits...)
}

// statuses are those of the states that are not answered 200.
var statuses = map[string]int{
	visitor.StateNotFound: http.StatusNotFound, visitor.StateWentWrong: http.StatusServiceUnavailable,
	visitor.StateBadRequest: http.StatusBadRequest, visitor.StateRefused: http.StatusForbidden,
}

// want fails unless w answers the state with exactly these other members.
func (f *fixture) want(w *httptest.ResponseRecorder, state string, members data) {
	f.t.Helper()
	status, ok := statuses[state]
	if !ok {
		status = http.StatusOK
	}
	var got, want any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		f.t.Fatalf("answered %d %q: %v", w.Code, w.Body, err)
	}
	if members == nil {
		members = data{}
	}
	if err := json.Unmarshal([]byte(spelled(members.with("state", state))), &want); err != nil {
		f.t.Fatal(err)
	}
	if w.Code != status || !reflect.DeepEqual(got, want) {
		f.t.Fatalf("answered %d %s\nwant %d %s", w.Code, spelled(got), status, spelled(want))
	}
	for key, value := range map[string]string{"Content-Type": "application/json", "Cache-Control": "no-store"} {
		if got := w.Header().Values(key); len(got) != 1 || got[0] != value {
			f.t.Errorf("%s %q, want %q", key, got, value)
		}
	}
}

// slots is what an expected calendar shows, by date as an answer writes it.
type slots map[string][]data

var (
	workdays  = []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday"}
	firstWeek = [][]string{{"January 4", "January 5", "January 6", "January 7", "January 8"}}
)

// calendar is the members of a calendar whose weeks are the ones named by their
// dates, one for each column.
func calendar(zone string, columns []string, weeks [][]string, s slots) data {
	rows := []data{}
	for _, dates := range weeks {
		days := []data{}
		for i, date := range dates {
			shown := s[date]
			if shown == nil {
				shown = []data{}
			}
			days = append(days, data{"weekday": columns[i], "date": date, "slots": shown})
		}
		rows = append(rows, data{"days": days})
	}
	zones := []data{}
	for _, c := range when.Choices(zoneOf(zone)) {
		zones = append(zones, data{"id": c.ID, "name": c.Name, "selected": c.Selected})
	}
	return data{"zone": zone, "zones": zones, "weekdays": columns, "weeks": rows}
}

func free(start time.Time, zone string) data {
	return data{"time": when.At(start, zoneOf(zone)).Time, "id": when.ID(start)}
}

// form is the members of the details answer.
func form(fix, name, email, phone, note string) data {
	return data{"fix": fix, "name": name, "email": email, "phone": phone, "note": note, "name_missing": false, "email_invalid": false}
}

// formOf is the form filled with what a hold was made with.
func formOf(b store.Booking) data { return form(b.Fix, b.Name, b.Email, b.Phone, b.Note) }

// person is the body that asks for an hour, in Denver, for somebody of a name.
func person(start time.Time, name string) data {
	return data{"time": when.ID(start), "zone": denver, "name": name, "email": strings.ToLower(name) + "@example.com", "phone": "555", "note": "hello"}
}

// stands is the members of the answer for a booking whose hour is told.
func stands(b store.Booking) data {
	m := when.At(b.Start, zoneOf(b.Zone))
	return data{"zone": b.Zone, "when": data{"date": m.Date, "time": m.Time, "start": m.Start, "zone": m.Zone}}
}

// ended is the members of the answer for one whose hour is not.
func ended(b store.Booking) data { return data{"zone": b.Zone} }

func secret(value string) data { return data{"secret": value} }

// event is one the fake calendar keeps. Its link is empty until a conference is
// asked for, by the request it then names.
type event struct {
	start, end    time.Time
	request, link string
	deleted       bool // by the owner or the scheduler, which Google tells by its status
}

// confer gives the event the conference a request asks for, unless it is the
// one it was made for.
func (e event) confer(request string) event {
	if request != "" && request != e.request {
		e.request, e.link = request, "https://meet.example.com/"+request
	}
	return e
}

// shown is the event as the calendar answers it.
func (e event) shown(id string) map[string]any {
	at := func(moment time.Time) map[string]any { return map[string]any{"dateTime": moment.Format(time.RFC3339)} }
	status := "confirmed"
	if e.deleted {
		status = "cancelled"
	}
	return map[string]any{"id": id, "status": status, "start": at(e.start), "end": at(e.end), "hangoutLink": e.link}
}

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
	mailed   int  // the emails taken
	failing  int  // the status every request is answered with, unless 0
	unmailed int  // the status Gmail answers every email with, unless 0
	linkless bool // no Meet link is made
}

// noAnswer is the status of a request that gets none.
const noAnswer = -1

// rig changes how it answers from now on.
func (g *fakeGoogle) rig(change func(g *fakeGoogle)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change(g)
}

func (g *fakeGoogle) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.contacts
}

func (g *fakeGoogle) emails() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.mailed
}

func (g *fakeGoogle) add(id string, start, end time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.events[id] = event{start: start, end: end}
}

// fail has every request answered with status, until it is told 0.
func (g *fakeGoogle) fail(status int) { g.rig(func(g *fakeGoogle) { g.failing = status }) }

func (g *fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	var sent struct {
		ID         string `json:"id"`
		Status     string `json:"status"`
		Start, End struct {
			DateTime time.Time `json:"dateTime"`
		}
		ConferenceData struct {
			CreateRequest struct {
				RequestID string `json:"requestId"`
			} `json:"createRequest"`
		} `json:"conferenceData"`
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
	request := sent.ConferenceData.CreateRequest.RequestID
	g.mu.Lock()
	defer g.mu.Unlock()
	g.contacts++
	if g.linkless || r.URL.Query().Get("conferenceDataVersion") != "1" {
		request = ""
	}
	status, answer := http.StatusOK, any(map[string]any{})
	const events = "/calendar/v3/calendars/primary/events"
	id := strings.TrimPrefix(r.URL.Path, events+"/")
	standing, exists := g.events[id]
	switch {
	case g.failing == noAnswer:
		return nil, errors.New("no answer")
	case g.failing != 0:
		status = g.failing
	case forToken && signed(body):
		answer = map[string]any{"access_token": token, "expires_in": 3600}
	case forToken:
		status = http.StatusBadRequest
	case r.Header.Get("Authorization") != "Bearer "+token:
		status = http.StatusUnauthorized
	case r.URL.Path == "/gmail/v1/users/me/messages/send" && g.unmailed != 0:
		status = g.unmailed
	case r.URL.Path == "/gmail/v1/users/me/messages/send":
		g.mailed++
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
				items = append(items, e.shown(id))
			}
		}
		answer = map[string]any{"items": items}
	case r.URL.Path == events && r.Method == http.MethodPost:
		if _, ok := g.events[sent.ID]; ok {
			status = http.StatusConflict
			break
		}
		made := event{start: sent.Start.DateTime, end: sent.End.DateTime}.confer(request)
		g.events[sent.ID], answer = made, made.shown(sent.ID)
	case !exists:
		status = http.StatusNotFound
	case r.Method == http.MethodDelete && standing.deleted:
		status = http.StatusGone
	case r.Method == http.MethodDelete:
		standing.deleted = true
		g.events[id] = standing
		status = http.StatusNoContent
	case r.Method == http.MethodPatch:
		if sent.Status == "confirmed" {
			standing.start, standing.end, standing.deleted = sent.Start.DateTime, sent.End.DateTime, false
		}
		standing = standing.confer(request)
		g.events[id], answer = standing, standing.shown(id)
	default:
		answer = standing.shown(id)
	}
	content, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(content)), Request: r}, nil
}
