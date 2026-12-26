package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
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
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
)

// morning is Monday 2027-01-04, 8 AM in the owner's zone.
var morning = time.Date(2027, 1, 4, 14, 0, 0, 0, time.UTC)

var (
	owner   = identity.Caller{UserID: "user-owner", Email: "owner@example.com", RequestID: "request-owner"}
	sending = identity.Caller{UserID: "user-bot", Email: "bot@example.com", RequestID: "request-bot"}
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

type noGoogle struct{}

func (noGoogle) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no answer from the fake")
}

type rig struct {
	clock    *clock
	db       *db.DB
	store    *store.Store
	engine   *calls.Engine
	writer   *telemetry.Writer
	capture  *telemetry.Capture
	settings settings.Settings
	// passed receives once for each background pass that ended.
	passed chan struct{}
	client *mcp.Client
}

func newRig(t *testing.T, at time.Time) *rig {
	t.Helper()
	t.Setenv(services.Variable, "")
	r := &rig{
		clock: &clock{at: at}, capture: &telemetry.Capture{}, passed: make(chan struct{}, 8),
		settings: settings.Settings{
			DrainSeconds: 5, OwnerName: "Olive Owner", OwnerEmail: "owner@example.com", OwnerPhone: "(218) 555-0100",
			MeetURL: "https://meet.example.com/abc-defg-hij", OpenHour: 9, CloseHour: 17, TimeZone: "America/Chicago",
			CalendarAccount: "calendar@example.com", SendingAccount: "bot@example.com",
			RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100,
		},
	}
	random := &counting{}
	var err error
	r.db, err = db.Open(context.Background(), db.Config{Path: filepath.Join(t.TempDir(), "scheduler.db"), Migrations: scheduler.Migrations(), Now: r.clock.now, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	r.writer = telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: r.capture, Stderr: io.Discard, Now: r.clock.now, Sleep: func(context.Context, time.Duration) {}, Rand: &counting{}})
	r.store = store.New(r.db, store.Config{Now: r.clock.now, Rand: random, RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100})
	r.engine = calls.New(calls.Config{
		Store: r.store,
		Google: google.New(google.Config{
			HTTP:        &http.Client{Transport: noGoogle{}},
			Connections: connections.NewClient(connections.ClientConfig{Telemetry: r.writer}),
			Telemetry:   r.writer,
		}),
		Settings: r.settings, Telemetry: r.writer, Now: r.clock.now,
		After: func(time.Duration) <-chan time.Time {
			r.passed <- struct{}{}
			return nil
		},
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		r.engine.Stop(ctx)
		r.writer.Shutdown(ctx, "test")
		if err := r.db.Close(); err != nil {
			t.Error(err)
		}
	})
	srv := mcp.NewServer(mcp.ServerConfig{Name: "scheduler", Version: "test", Telemetry: r.writer})
	tools.Register(srv, tools.Config{Calls: r.engine, Settings: r.settings, Now: r.clock.now})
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
	result, err := r.client.CallTool(context.Background(), c, name, json.RawMessage(encode(t, args)))
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// answered returns the structured answer of a call that is not refused.
func (r *rig) answered(t *testing.T, name string, args any) string {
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
	if err := json.Unmarshal([]byte(r.answered(t, name, args)), &out); err != nil {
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

func same(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func (r *rig) open(t *testing.T, starts ...time.Time) {
	t.Helper()
	if _, err := r.store.Open(context.Background(), starts); err != nil {
		t.Fatal(err)
	}
}

// hold records a hold of an opened hour as a visitor's request does.
func (r *rig) hold(t *testing.T, start time.Time, name string) store.Booking {
	t.Helper()
	r.open(t, start)
	b, err := r.store.Hold(context.Background(), store.Request{Start: start, Name: name, Email: name + "@visitor.example.com", Phone: "218-555-0142", Note: "about " + name, Zone: "America/Denver"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (r *rig) schedule(t *testing.T, start time.Time, name string) store.Booking {
	t.Helper()
	b, err := r.store.Schedule(context.Background(), r.hold(t, start, name).ID)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// events returns the recorded events of one name.
func (r *rig) events(t *testing.T, name string) []telemetry.Attrs {
	t.Helper()
	if err := r.writer.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	var out []telemetry.Attrs
	for _, e := range r.capture.Events() {
		if e.Name == name {
			out = append(out, e.Attrs)
		}
	}
	return out
}
