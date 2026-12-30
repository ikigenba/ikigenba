package tools_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
)

const (
	account = "account@example.com"
	token   = "made-up-access-token"
)

// morning is Monday 2027-01-04, 8 AM in the owner's zone.
var morning = time.Date(2027, 1, 4, 14, 0, 0, 0, time.UTC)

var (
	owner = identity.Caller{UserID: "user-owner", Email: "owner@example.com", RequestID: "request-owner"}
	// acted is the account the scheduler acts as in Google, no owner here.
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

// reply is an answer of the fake Google's.
type reply struct {
	status int
	body   string
}

// fakeGoogle answers nothing until it is connected. Then it gives a token and
// lists an empty calendar, but for the operations it is told to answer
// otherwise.
type fakeGoogle struct {
	mu        sync.Mutex
	connected bool
	told      map[string]reply
}

func (g *fakeGoogle) connect(told map[string]reply) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.connected, g.told = true, told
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
	if !g.connected {
		return nil, errors.New("no answer from the fake")
	}
	operation := "events.list"
	if r.URL.String() == google.AccessURL {
		operation = "token"
	}
	out, told := g.told[operation]
	switch {
	case told:
	case operation == "token" && signed(body):
		out = reply{http.StatusOK, `{"access_token":"` + token + `","expires_in":3600}`}
	case operation == "events.list" && r.Header.Get("Authorization") == "Bearer "+token && strings.HasPrefix(r.URL.String(), google.CalendarURL+"/calendars/primary/events?"):
		out = reply{http.StatusOK, `{"items":[]}`}
	default:
		out = reply{http.StatusBadRequest, `{}`}
	}
	return &http.Response{StatusCode: out.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(out.body)), Request: r}, nil
}

type rig struct {
	clock    *clock
	db       *db.DB
	store    *store.Store
	google   *fakeGoogle
	engine   *calls.Engine
	writer   *telemetry.Writer
	capture  *telemetry.Capture
	settings settings.Settings
	// passed receives once for each background pass that ended.
	passed chan struct{}
	client *mcp.Client
}

// atOnce is a timer that is over as soon as it is set, for the wait for a Meet
// link.
func atOnce(time.Duration) <-chan time.Time {
	over := make(chan time.Time, 1)
	over <- time.Time{}
	return over
}

// newRig builds one with no campaigns, unless an option gives the engine one.
func newRig(t *testing.T, at time.Time, options ...func(r *rig, cfg *calls.Config)) *rig {
	t.Helper()
	t.Setenv(services.Variable, "")
	r := &rig{
		clock: &clock{at: at}, google: &fakeGoogle{}, capture: &telemetry.Capture{}, passed: make(chan struct{}, 8),
		settings: settings.Settings{
			DrainSeconds: 5, OwnerName: "Olive Owner", OwnerEmail: "owner@example.com", OwnerPhone: "(218) 555-0100",
			MeetURL: "https://meet.example.com/abc-defg-hij", OpenHour: 9, CloseHour: 17,
			FirstDay: time.Monday, LastDay: time.Friday, TimeZone: "America/Chicago",
			GoogleAccount: account, NoticeDays: 2,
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
	r.store = store.New(r.db, store.Config{Now: r.clock.now, Rand: random, Notice: r.settings.Notice(), RequestsPerHour: 100, MaxHolds: 100, EmailsPerDay: 100})
	cfg := calls.Config{
		Store: r.store,
		Google: google.New(google.Config{
			HTTP: &http.Client{Transport: r.google}, Key: google.Key{Email: "signer@example.com", ID: "made-up-key", Private: private()},
			Account: account, Telemetry: r.writer, Now: r.clock.now, After: atOnce,
		}),
		Settings: r.settings, Telemetry: r.writer, Now: r.clock.now,
		After: func(d time.Duration) <-chan time.Time {
			if d == calls.StartingEvery {
				return nil
			}
			r.passed <- struct{}{}
			return nil
		},
	}
	for _, option := range options {
		option(r, &cfg)
	}
	r.engine = calls.New(cfg)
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
	b, err := r.store.Schedule(context.Background(), r.hold(t, start, name).ID, "")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// unsent has Google refuse for good the email with a call's link. The emails
// queued before it are taken as sent.
func (r *rig) unsent(t *testing.T, b store.Booking) {
	t.Helper()
	for {
		m, queued, err := r.store.NextMail(context.Background())
		if err != nil || !queued {
			t.Fatalf("no email with the link of %s is queued: %v", b.Name, err)
		}
		if m.Booking == b.ID && m.Kind == store.MailScheduled {
			if err := r.store.MailFailed(context.Background(), m, true); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := r.store.MailDone(context.Background(), m, true); err != nil {
			t.Fatal(err)
		}
	}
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
