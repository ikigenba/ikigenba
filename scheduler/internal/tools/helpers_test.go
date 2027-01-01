package tools_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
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

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
)

const account = "account@example.com"

// morning is Monday 2027-01-04, 8 AM in the owner's zone.
var morning = time.Date(2027, 1, 4, 14, 0, 0, 0, time.UTC)

var (
	owner = identity.Caller{UserID: "user-owner", Email: "owner@example.com", RequestID: "request-owner"}
	// acted is the account the scheduler acts as in Google, not the owner.
	acted = identity.Caller{UserID: "user-account", Email: account, RequestID: "request-account"}
)

type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = at
}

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

// private is the key every test signs with, made by the run.
var private = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// reply is an answer of a fake's.
type reply struct {
	status int
	body   string
}

// refusing is Google's refusal of the scheduler.
var refusing = reply{http.StatusForbidden, `{"error":{"errors":[{"reason":"madeUpReason"}],"message":"made-up words"}}`}

// The operations of the fake Google.
const (
	opToken  = "token"
	opList   = "list"
	opInsert = "insert"
	opPatch  = "patch"
	opDelete = "delete"
	opSend   = "send"
)

type event struct{ start, end time.Time }

// fakeGoogle answers as the token endpoint, the calendar and the mailbox do.
type fakeGoogle struct {
	mu      sync.Mutex
	events  map[string]event
	failing map[string]reply // by operation, what it is answered with and not done
}

func (g *fakeGoogle) add(id string, start, end time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.events[id] = event{start.UTC(), end.UTC()}
}

func (g *fakeGoogle) event(id string) event {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.events[id]
}

// fail has every request for operation answered so until works.
func (g *fakeGoogle) fail(operation string, answer reply) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failing[operation] = answer
}

func (g *fakeGoogle) works() {
	g.mu.Lock()
	defer g.mu.Unlock()
	clear(g.failing)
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
	out, err := g.answer(r, body)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: out.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(out.body)), Request: r}, nil
}

// answer does what r asks. mu is held.
func (g *fakeGoogle) answer(r *http.Request, body []byte) (reply, error) {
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
	if out, fails := g.failing[operation]; fails {
		return out, nil
	}
	var sent struct {
		ID         string
		Start, End moment
	}
	answer := map[string]any{}
	switch operation {
	case opToken:
		answer["access_token"], answer["expires_in"] = "made-up-access-token", 3600
	case opList:
		items := []map[string]any{}
		for id, e := range g.events {
			items = append(items, map[string]any{"id": id, "start": moment{e.start}, "end": moment{e.end}})
		}
		answer["items"] = items
	case opInsert, opPatch:
		if err := json.Unmarshal(body, &sent); err != nil {
			return reply{}, err
		}
		if operation == opInsert {
			id = sent.ID
		} else if _, known := g.events[id]; !known {
			return reply{status: http.StatusNotFound}, nil
		}
		g.events[id] = event{sent.Start.DateTime, sent.End.DateTime}
		answer["id"], answer["hangoutLink"] = id, "https://meet.example.com/own-"+id
	case opDelete:
		delete(g.events, id)
	case opSend:
	default:
		return reply{}, errors.New("the fake was sent something unexpected")
	}
	raw, err := json.Marshal(answer)
	return reply{http.StatusOK, string(raw)}, err
}

type rig struct {
	clock   *clock
	db      *db.DB
	store   *store.Store
	google  *fakeGoogle
	engine  *calls.Engine
	writer  *telemetry.Writer
	capture *telemetry.Capture
	client  *mcp.Client
}

// newRig builds one with an engine that is never started and no campaigns, unless an
// option gives it one.
func newRig(t *testing.T, at time.Time, options ...func(r *rig, cfg *calls.Config)) *rig {
	t.Helper()
	t.Setenv(services.Variable, "")
	r := &rig{
		clock: &clock{at: at}, google: &fakeGoogle{events: map[string]event{}, failing: map[string]reply{}}, capture: &telemetry.Capture{},
	}
	set := settings.Settings{
		DrainSeconds: 5, OwnerName: "Olive Owner", OwnerEmail: "owner@example.com", OwnerPhone: "(218) 555-0100",
		MeetURL: "https://meet.example.com/abc-defg-hij", OpenHour: 9, CloseHour: 17,
		FirstDay: time.Monday, LastDay: time.Friday, TimeZone: "America/Chicago",
		GoogleAccount: account, NoticeDays: 2,
		RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100,
	}
	var err error
	r.db, err = db.Open(context.Background(), db.Config{Path: filepath.Join(t.TempDir(), "scheduler.db"), Migrations: scheduler.Migrations(), Now: r.clock.now, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	r.writer = telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: r.capture, Stderr: io.Discard, Now: r.clock.now, Sleep: func(context.Context, time.Duration) {}, Rand: &counting{}})
	r.store = store.New(r.db, store.Config{Now: r.clock.now, Rand: &counting{}, Notice: set.Notice(), RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100,
		Write: func(kind string, b store.Booking, now time.Time) ([]byte, error) {
			return mails.Build(set, kind, b, now)
		}})
	cfg := calls.Config{
		Store: r.store,
		Google: google.New(google.Config{
			HTTP: &http.Client{Transport: r.google}, Key: google.Key{Email: "signer@example.com", ID: "made-up-key", Private: private()},
			Account: account, Telemetry: r.writer, Now: r.clock.now,
		}),
		Settings: set, Telemetry: r.writer, Now: r.clock.now,
		// No test moves its clock on while something waits.
		After: func(time.Duration) <-chan time.Time { return nil },
	}
	for _, option := range options {
		option(r, &cfg)
	}
	r.engine = calls.New(cfg)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		r.writer.Shutdown(ctx, "test")
		if err := r.db.Close(); err != nil {
			t.Error(err)
		}
	})
	srv := mcp.NewServer(mcp.ServerConfig{Name: "scheduler", Version: "test", Telemetry: r.writer})
	tools.Register(srv, tools.Config{Calls: r.engine, Settings: cfg.Settings, Now: r.clock.now})
	h := httptest.NewServer(identity.Require(srv))
	t.Cleanup(h.Close)
	r.client = mcp.NewClient(mcp.ClientConfig{Endpoint: h.URL, HTTPClient: h.Client(), Name: "tests", Version: "test"})
	return r
}

func encode(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (r *rig) call(t *testing.T, c identity.Caller, name string, args any) mcp.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := r.client.CallTool(ctx, c, name, json.RawMessage(encode(t, args)))
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// raw returns the answer of a call of the owner's that is not refused, as it is
// spelled.
func raw(t *testing.T, r *rig, name string, args any) string {
	t.Helper()
	result := r.call(t, owner, name, args)
	var wire struct {
		StructuredContent json.RawMessage `json:"structuredContent"`
	}
	if err := json.Unmarshal([]byte(encode(t, result)), &wire); err != nil {
		t.Fatal(err)
	}
	if result.IsError() || len(wire.StructuredContent) == 0 {
		t.Fatalf("%s %s answered %s", name, encode(t, args), encode(t, result))
	}
	return string(wire.StructuredContent)
}

func answer[T any](t *testing.T, r *rig, name string, args any) T {
	t.Helper()
	var out T
	if err := json.Unmarshal([]byte(raw(t, r, name, args)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (r *rig) list(t *testing.T) tools.TimesResult {
	t.Helper()
	return answer[tools.TimesResult](t, r, "list_times", tools.NoArgs{})
}

// refused checks that the call is refused with word and text and no more.
func (r *rig) refused(t *testing.T, c identity.Caller, name string, args any, word, text string) {
	t.Helper()
	got, want := content(t, r.call(t, c, name, args)), content(t, mcp.ErrorResult(word+": "+text))
	if got != want {
		t.Fatalf("%s %s answered\n%s\nwant\n%s", name, encode(t, args), got, want)
	}
}

// content returns what a result tells, without the server's own metadata.
func content(t *testing.T, result mcp.Result) string {
	t.Helper()
	var members map[string]json.RawMessage
	if err := json.Unmarshal([]byte(encode(t, result)), &members); err != nil {
		t.Fatal(err)
	}
	delete(members, "_meta")
	return encode(t, members)
}

// same compares two values by their JSON.
func same(t *testing.T, got, want any) {
	t.Helper()
	if g, w := encode(t, got), encode(t, want); g != w {
		t.Fatalf("got  %s\nwant %s", g, w)
	}
}

func (r *rig) open(t *testing.T, starts ...time.Time) {
	t.Helper()
	if _, err := r.store.Open(context.Background(), starts); err != nil {
		t.Fatal(err)
	}
}

// hold records a hold of an opened hour as a request does, of a visitor who
// came with that tracking code, if any.
func (r *rig) hold(t *testing.T, start time.Time, name, code string) store.Booking {
	t.Helper()
	r.open(t, start)
	b, err := r.store.Hold(context.Background(), store.Request{Start: start, Name: name, Email: name + "@visitor.example.com", Phone: "218-555-0142", Note: "about " + name, Zone: "America/Denver", Tracking: code})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// schedule makes a call of an hour with its event on the calendar.
func (r *rig) schedule(t *testing.T, start time.Time, name, code string) store.Booking {
	t.Helper()
	b, err := r.store.Schedule(context.Background(), r.hold(t, start, name, code).ID, "", store.Sent)
	if err != nil {
		t.Fatal(err)
	}
	r.google.add(b.ID, b.Start, b.End())
	return b
}

// lengthen gives a call another length, whatever is in the way on the calendar.
func (r *rig) lengthen(t *testing.T, b store.Booking, minutes int) store.Booking {
	t.Helper()
	b, err := r.store.Change(context.Background(), b.ID, b.Start, minutes)
	if err != nil {
		t.Fatal(err)
	}
	r.google.add(b.ID, b.Start, b.End())
	return b
}

// state returns the state a booking has in the store.
func (r *rig) state(t *testing.T, b store.Booking) string {
	t.Helper()
	b, err := r.store.ByID(context.Background(), b.ID)
	if err != nil {
		t.Fatal(err)
	}
	return b.State
}

// unsent makes a call whose visitor could not be sent its time: the email that
// told them it moved there was refused.
func (r *rig) unsent(t *testing.T, from, start time.Time, name string) store.Booking {
	t.Helper()
	b, err := r.store.Change(context.Background(), r.schedule(t, from, name, "").ID, start, 60)
	if err != nil {
		t.Fatal(err)
	}
	r.google.add(b.ID, b.Start, b.End())
	for {
		m, _, due, err := r.store.TakeMail(context.Background(), nil)
		if err != nil || !due {
			t.Fatalf("no email with the new time of %s waits: %v", name, err)
		}
		if _, err := r.store.MailDone(context.Background(), m, store.Refused); err != nil {
			t.Fatal(err)
		}
		if m.Booking == b.ID && m.Kind == store.MailMoved {
			return b
		}
	}
}

// fields are the names and types of the fields of T, in order.
func fields[T any]() []string {
	var out []string
	for _, field := range reflect.VisibleFields(reflect.TypeFor[T]()) {
		out = append(out, field.Name+" "+field.Type.String())
	}
	return out
}
