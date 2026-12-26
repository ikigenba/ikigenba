package cli_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const (
	meetURL       = "https://meet.example.com/abc-defg-hij"
	ownerEmail    = "owner@example.test"
	calendarEmail = "calendar@example.test"
	sendingEmail  = "sending@example.test"
	ownBase       = "https://scheduler.example.test"
	stopReason    = "test stop"
	patience      = 10 * time.Second
)

var (
	// runInstant is Monday noon in America/Chicago, the owner's zone here.
	runInstant = time.Date(2027, 1, 4, 18, 0, 0, 0, time.UTC)
	// callStart is 10 AM on the Thursday of that week.
	callStart = time.Date(2027, 1, 7, 16, 0, 0, 0, time.UTC)

	owner = identity.Caller{UserID: "user-owner", Email: ownerEmail}
)

func settingsEnv() map[string]string {
	return map[string]string{
		"SCHEDULER_OWNER_NAME": "Robin Fields", "SCHEDULER_OWNER_EMAIL": ownerEmail, "SCHEDULER_OWNER_PHONE": "(218) 555-0100",
		"SCHEDULER_MEET_URL": meetURL, "SCHEDULER_HOURS": "9-17", "SCHEDULER_TIME_ZONE": "America/Chicago",
		"SCHEDULER_CALENDAR_ACCOUNT": calendarEmail, "SCHEDULER_SENDING_ACCOUNT": sendingEmail,
		"SCHEDULER_REQUESTS_PER_HOUR": "1000", "SCHEDULER_MAX_HOLDS": "1000", "SCHEDULER_EMAILS_PER_DAY": "1000",
	}
}

// bell wakes whoever waits for something a run does.
type bell struct {
	mu sync.Mutex
	ch chan struct{}
}

func (b *bell) next() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch == nil {
		b.ch = make(chan struct{})
	}
	return b.ch
}

func (b *bell) ring() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch != nil {
		close(b.ch)
	}
	b.ch = nil
}

func (b *bell) wait(t *testing.T, what string, done func() bool) {
	t.Helper()
	if !b.heard(done) {
		t.Fatalf("never happened: %s", what)
	}
}

// heard waits until done, and reports false when that takes too long.
func (b *bell) heard(done func() bool) bool {
	deadline := time.After(patience)
	for {
		rung := b.next()
		if done() {
			return true
		}
		select {
		case <-rung:
		case <-deadline:
			return false
		}
	}
}

type safeOutput struct {
	mu    sync.Mutex
	b     bytes.Buffer
	calls int
}

func (o *safeOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls++
	return o.b.Write(p)
}
func (o *safeOutput) String() string { o.mu.Lock(); defer o.mu.Unlock(); return o.b.String() }

// ringingSink keeps every event and rings for each.
type ringingSink struct {
	telemetry.Capture
	bell *bell
}

func (s *ringingSink) Deliver(ctx context.Context, e telemetry.Event) error {
	err := s.Capture.Deliver(ctx, e)
	s.bell.ring()
	return err
}

func (s *ringingSink) named(name string) []telemetry.Event {
	var found []telemetry.Event
	for _, e := range s.Events() {
		if e.Name == name {
			found = append(found, e)
		}
	}
	return found
}

// countingReader never repeats a block of sixteen bytes. It is not safe for
// two readers at once, which the race detector and overlap both tell.
type countingReader struct{ n uint64 }

func (r *countingReader) Read(p []byte) (int, error) {
	r.n++
	var block [16]byte
	binary.LittleEndian.PutUint64(block[:], r.n)
	return copy(p, block[:]), nil
}

type seenRequest struct {
	Method, Path string
	Query        url.Values
	Header       http.Header
	Body         []byte
}

// fakeGoogle is the transport of the client a run is handed: a calendar that
// keeps the events inserted and a mailbox that keeps the messages sent.
type fakeGoogle struct {
	bell     *bell
	mu       sync.Mutex
	requests []seenRequest
	events   map[string]json.RawMessage
	messages [][]byte
	// before, when set, sees each request first and answers it unless both its
	// results are nil.
	before func(r *http.Request, body []byte) (*http.Response, error)
}

func answer(r *http.Request, status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}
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
	g.requests = append(g.requests, seenRequest{r.Method, r.URL.Path, r.URL.Query(), r.Header.Clone(), body})
	before := g.before
	g.mu.Unlock()
	g.bell.ring()
	defer g.bell.ring()
	if before != nil {
		if resp, err := before(r, body); resp != nil || err != nil {
			return resp, err
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	at := r.URL.Scheme + "://" + r.URL.Host + r.URL.Path
	const calendar = google.CalendarURL + "/calendars/primary/events"
	id, byID := strings.CutPrefix(at, calendar+"/")
	_, known := g.events[id]
	switch {
	case at == google.GmailURL+"/users/me/messages/send" && r.Method == http.MethodPost:
		var sent struct{ Raw string }
		if err := json.Unmarshal(body, &sent); err != nil {
			return answer(r, 400, nil), nil
		}
		raw, err := base64.URLEncoding.DecodeString(sent.Raw)
		if err != nil {
			return answer(r, 400, nil), nil
		}
		g.messages = append(g.messages, raw)
		return answer(r, 200, []byte(`{"id":"sent"}`)), nil
	case at == calendar && r.Method == http.MethodGet:
		items := []json.RawMessage{}
		for _, event := range g.events {
			items = append(items, event)
		}
		page, err := json.Marshal(map[string]any{"items": items})
		return answer(r, 200, page), err
	case at == calendar && r.Method == http.MethodPost:
		var event struct{ ID string }
		if err := json.Unmarshal(body, &event); err != nil {
			return answer(r, 400, nil), nil
		}
		if _, taken := g.events[event.ID]; taken {
			return answer(r, 409, []byte(`{}`)), nil
		}
		g.events[event.ID] = body
		return answer(r, 200, body), nil
	case byID && !known:
		return answer(r, 404, []byte(`{}`)), nil
	case byID && r.Method == http.MethodGet:
		return answer(r, 200, []byte(`{"status":"confirmed"}`)), nil
	case byID && r.Method == http.MethodDelete:
		delete(g.events, id)
		return answer(r, 204, nil), nil
	}
	return answer(r, 400, []byte(`{}`)), nil
}

func (g *fakeGoogle) set(before func(*http.Request, []byte) (*http.Response, error)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.before = before
}

func (g *fakeGoogle) count(match func(seenRequest) bool) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, r := range g.requests {
		if match(r) {
			n++
		}
	}
	return n
}

func (g *fakeGoogle) sent() [][]byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.messages)
}

func (g *fakeGoogle) held() int { g.mu.Lock(); defer g.mu.Unlock(); return len(g.events) }

func isList(r seenRequest) bool {
	return r.Method == http.MethodGet && strings.HasSuffix(r.Path, "/events")
}

func tokenFor(userID string) string { return "token-of-" + userID }

// fakeBroker answers as connections does, unless answer is set.
func fakeBroker(t *testing.T, answer http.HandlerFunc) string {
	t.Helper()
	if answer == nil {
		answer = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": tokenFor(r.Header.Get("X-User-Id")), "expires": "2099-01-01T00:00:00Z",
				"account": r.Header.Get("X-User-Email"), "scopes": []string{google.CalendarScope, google.MailScope},
			})
		}
	}
	return serveSocket(t, "connections", answer)
}

func serveSocket(t *testing.T, name string, h http.Handler) string {
	t.Helper()
	socket := filepath.Join(shortDir(t), name)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	// The clock of a run stands still, so an email whose token was lost to a
	// busy machine would never be tried again: the limit is far beyond patience.
	srv := &http.Server{Handler: h, ReadHeaderTimeout: time.Minute}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); <-done })
	return socket
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "scheduler-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func entry(name, address, socket string) map[string]any {
	return map[string]any{"name": name, "url": address, "socket": socket, "description": "fixture", "enabled": true, "mcp": false}
}

func servicesFile(t *testing.T, entries ...map[string]any) string {
	t.Helper()
	if entries == nil {
		entries = []map[string]any{}
	}
	b, err := json.Marshal(map[string]any{"services": entries})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "services.json")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// rig is one run of cli.Run and everything it is given.
type rig struct {
	p           cli.Process
	env         map[string]string
	bell        *bell
	google      *fakeGoogle
	sink        *ringingSink
	out, errout *safeOutput
	ln          net.Listener
	notify      *net.UnixConn
	http        *http.Client
	mcp         *mcp.Client
	cancel      context.CancelCauseFunc
	done        chan int
	stopped     bool
	address     string // the client address of every request

	mu     sync.Mutex
	now    time.Time
	timers []chan time.Time
	keys   []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	t.Setenv(services.Variable, "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	notify, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(shortDir(t), "ready"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	b := new(bell)
	r := &rig{
		env: settingsEnv(), bell: b, google: &fakeGoogle{bell: b, events: map[string]json.RawMessage{}}, sink: &ringingSink{bell: b},
		out: new(safeOutput), errout: new(safeOutput), ln: ln, notify: notify, done: make(chan int, 1), now: runInstant, address: "192.0.2.7",
	}
	r.env["LISTEN_PID"], r.env["LISTEN_FDS"], r.env["NOTIFY_SOCKET"] = "241", "1", notify.LocalAddr().String()
	r.env[services.Variable] = servicesFile(t, entry("connections", "https://connections.example.test", fakeBroker(t, nil)), entry("scheduler", ownBase, ""))
	r.p = cli.Process{
		LookupEnv: func(key string) (string, bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.keys = append(r.keys, key)
			v, ok := r.env[key]
			return v, ok
		},
		Unsetenv: func(string) error { return nil }, Pid: 241, Stdout: r.out, Stderr: r.errout, Version: "run-test-identity",
		Inherit: func(uintptr) (net.Listener, error) { return r.ln, nil },
		Now:     func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now },
		Sleep:   func(context.Context, time.Duration) {},
		After: func(time.Duration) <-chan time.Time {
			r.mu.Lock()
			timer := make(chan time.Time, 1)
			r.timers = append(r.timers, timer)
			r.mu.Unlock()
			b.ring()
			return timer
		},
		Rand: new(countingReader), Dir: t.TempDir(), Sink: r.sink, HTTP: &http.Client{Transport: r.google},
		MCP: func(w *telemetry.Writer) *mcp.Server {
			return mcp.NewServer(mcp.ServerConfig{Name: "scheduler", Version: r.p.Version, Telemetry: w})
		},
	}
	r.http = &http.Client{Transport: &http.Transport{}, Timeout: patience, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r.mcp = mcp.NewClient(mcp.ClientConfig{Endpoint: "http://" + ln.Addr().String() + "/mcp", HTTPClient: r.http, Name: "run-tests", Version: "test"})
	t.Cleanup(func() {
		if r.cancel != nil && !r.stopped {
			r.stop(t)
		}
		r.http.CloseIdleConnections()
		_ = notify.Close()
		_ = ln.Close()
	})
	return r
}

// connected records both accounts' user ids in the database the run will open,
// as requests from their owners do.
func (r *rig) connected(t *testing.T) {
	t.Helper()
	r.records(t, func(ctx context.Context, s *store.Store) error {
		return errors.Join(s.Learn(ctx, calendarEmail, "user-calendar"), s.Learn(ctx, sendingEmail, "user-sending"))
	})
}

// records runs f over the store of the rig's directory while no run has it.
func (r *rig) records(t *testing.T, f func(ctx context.Context, s *store.Store) error) {
	t.Helper()
	d, err := db.Open(context.Background(), db.Config{Path: filepath.Join(r.p.Dir, "state", "scheduler.db"), Migrations: scheduler.Migrations(), Now: r.p.Now})
	if err != nil {
		t.Fatal(err)
	}
	s := store.New(d, store.Config{Now: r.p.Now, Rand: &countingReader{n: 1 << 40}, RequestsPerHour: 1000, MaxHolds: 1000, EmailsPerDay: 1000})
	if err := errors.Join(f(context.Background(), s), d.Close()); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) launch() {
	ctx, cancel := context.WithCancelCause(context.Background())
	r.cancel = cancel
	go func() { r.done <- cli.Run(ctx, r.p); r.bell.ring() }()
}

func (r *rig) start(t *testing.T) {
	t.Helper()
	r.launch()
	r.ready(t)
}

func (r *rig) ready(t *testing.T) {
	t.Helper()
	if err := r.notify.SetReadDeadline(time.Now().Add(patience)); err != nil {
		t.Fatal(err)
	}
	var b [128]byte
	n, _, err := r.notify.ReadFromUnix(b[:])
	if err != nil || string(b[:n]) != "READY=1" {
		t.Fatalf("readiness %q, %v; stderr %q", b[:n], err, r.errout.String())
	}
}

func (r *rig) stop(t *testing.T) int {
	t.Helper()
	r.cancel(errors.New(stopReason))
	return r.wait(t)
}

func (r *rig) wait(t *testing.T) int {
	t.Helper()
	select {
	case code := <-r.done:
		r.stopped = true
		assertCode(t, code)
		r.checkNames(t)
		r.checkKeys(t)
		return code
	case <-time.After(2 * patience):
		t.Fatal("Run did not return")
		return -1
	}
}

// checkNames holds every run of this package to R-L316-96UG.
func (r *rig) checkNames(t *testing.T) {
	t.Helper()
	allowed := []string{
		trail.BookingHeld, trail.BookingScheduled, trail.BookingCancelled, trail.TimesChanged, trail.MailFinished, trail.AccountChanged, trail.WorkFailed,
		"service.started", "service.stopping", "request.started", "request.finished", "tool.called", "sibling.called", "google.called",
	}
	for _, e := range r.sink.Events() {
		if !slices.Contains(allowed, e.Name) {
			t.Errorf("event %q", e.Name)
		}
	}
}

// checkKeys holds every run of this package to R-F9AG-GNB0.
func (r *rig) checkKeys(t *testing.T) {
	t.Helper()
	allowed := []string{"DRAIN_SECONDS", "IKIGENBA_SERVICES", "LISTEN_PID", "LISTEN_FDS", "NOTIFY_SOCKET"}
	for key := range settingsEnv() {
		allowed = append(allowed, key)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, key := range r.keys {
		if !slices.Contains(allowed, key) {
			t.Errorf("environment key %q", key)
		}
	}
}

func (r *rig) clock(now time.Time) { r.mu.Lock(); defer r.mu.Unlock(); r.now = now }

func (r *rig) passes() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.timers) }

// passed waits until n passes have ended, each telling by the timer it sets.
func (r *rig) passed(t *testing.T, n int) {
	t.Helper()
	r.bell.wait(t, "the end of a pass", func() bool { return r.passes() >= n })
}

// fire delivers the newest timer.
func (r *rig) fire() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.timers[len(r.timers)-1] <- r.now
}

// pass fires the timer of the last pass and waits for the end of the next.
func (r *rig) pass(t *testing.T) {
	t.Helper()
	n := r.passes()
	r.fire()
	r.passed(t, n+1)
}

func (r *rig) do(t *testing.T, method, path string, form url.Values, c identity.Caller) (int, string, http.Header) {
	t.Helper()
	status, body, header, err := r.try(method, path, form, c)
	if err != nil {
		t.Fatal(err)
	}
	return status, body, header
}

// try is do for a goroutine, which may not end the test.
func (r *rig) try(method, path string, form url.Values, c identity.Caller) (int, string, http.Header, error) {
	req, err := http.NewRequest(method, "http://"+r.ln.Addr().String()+path, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, "", nil, err
	}
	req.Host = "scheduler.example.test"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Real-IP", r.address)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c.UserID != "" {
		req.Header.Set("X-User-Id", c.UserID)
		req.Header.Set("X-User-Email", c.Email)
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header, err
}

func (r *rig) call(t *testing.T, name string, args any) mcp.Result {
	t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	result, err := r.mcp.CallTool(context.Background(), owner, name, b)
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError() {
		text, _ := json.Marshal(result)
		t.Fatalf("%s: %s", name, text)
	}
	return result
}

func decode[T any](t *testing.T, result mcp.Result) T {
	t.Helper()
	b, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Structured T `json:"structuredContent"`
	}
	if err := json.Unmarshal(b, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Structured
}

// times returns what list_times answers, by hour.
func (r *rig) times(t *testing.T) map[string]tools.Time {
	t.Helper()
	found := map[string]tools.Time{}
	for _, hour := range decode[tools.TimesResult](t, r.call(t, "list_times", struct{}{})).Times {
		found[hour.Time] = hour
	}
	return found
}

// open opens the hours from start to end less one, the owner's, on every
// weekday from one date to another.
func (r *rig) open(t *testing.T, from, to string, start, end int) {
	t.Helper()
	result := decode[tools.ChangeResult](t, r.call(t, "open_times", map[string]any{
		"from": from, "to": to, "days": []string{"monday", "tuesday", "wednesday", "thursday", "friday"}, "start_hour": start, "end_hour": end,
	}))
	if result.Changed == 0 {
		t.Fatal("no hour was opened")
	}
}

// hold sends the details form for an hour and proves the hold was made, so
// that one that was not names its cause.
func (r *rig) hold(t *testing.T, start time.Time, form url.Values) {
	t.Helper()
	if status, _, _ := r.do(t, http.MethodPost, details(start), form, identity.Caller{}); status != http.StatusOK {
		t.Fatalf("the request for %s answers %d", when.ID(start), status)
	}
	r.holds(t, start, store.Held)
}

// holds proves the state of the call on an hour, empty when it has none.
func (r *rig) holds(t *testing.T, start time.Time, state string) {
	t.Helper()
	hour := r.times(t)[when.ID(start)]
	if state == "" && hour.Call == nil || hour.Call != nil && hour.State == state {
		return
	}
	t.Fatalf("%s is %q with call %+v; want %q; trail:\n%s", when.ID(start), hour.State, hour.Call, state, r.trail())
}

// trail tells what the run asked of others and what failed, for a test that
// has to say why something did not happen.
func (r *rig) trail() string {
	var lines []string
	for _, e := range r.sink.Events() {
		if strings.HasSuffix(e.Name, ".called") || strings.HasSuffix(e.Name, ".changed") || strings.HasSuffix(e.Name, ".failed") || e.Name == trail.MailFinished {
			lines = append(lines, fmt.Sprint(e.Name, e.Attrs))
		}
	}
	return strings.Join(lines, "\n")
}

func details(start time.Time) string {
	return "/details?" + url.Values{"time": {when.ID(start)}, "zone": {"America/Chicago"}}.Encode()
}

var linkPattern = regexp.MustCompile(`k=([a-z2-7]{26})`)

// linkIn returns the link a sent message carries.
func linkIn(t *testing.T, raw []byte) string {
	t.Helper()
	message, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	_, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	part, err := multipart.NewReader(message.Body, params["boundary"]).NextRawPart()
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(quotedprintable.NewReader(part))
	if err != nil {
		t.Fatal(err)
	}
	found := linkPattern.FindSubmatch(text)
	if found == nil {
		t.Fatal("the message carries no link")
	}
	return string(found[1])
}

func (r *rig) sentTo(t *testing.T, n int) [][]byte {
	t.Helper()
	if !r.bell.heard(func() bool { return len(r.google.sent()) >= n }) {
		t.Fatalf("%d emails were sent; want %d; trail:\n%s", len(r.google.sent()), n, r.trail())
	}
	return r.google.sent()
}

func assertTree(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "state" || !entries[0].IsDir() {
		t.Fatalf("run directory: %v", entries)
	}
	entries, err = os.ReadDir(filepath.Join(dir, "state"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, file := range entries {
		if !strings.HasPrefix(file.Name(), "scheduler.db") {
			t.Fatalf("unexpected state entry %s", file.Name())
		}
		found = found || file.Name() == "scheduler.db" && file.Type().IsRegular()
	}
	if !found {
		t.Fatal("no database")
	}
}

// notification reads a datagram without waiting, leaving it queued when peek
// is true; it returns the empty string when none is there.
func notification(n *net.UnixConn, peek bool) (string, error) {
	raw, err := n.SyscallConn()
	if err != nil {
		return "", err
	}
	flags := syscall.MSG_DONTWAIT
	if peek {
		flags |= syscall.MSG_PEEK
	}
	var b [128]byte
	var size int
	var readErr error
	if err := raw.Control(func(fd uintptr) { size, _, readErr = syscall.Recvfrom(int(fd), b[:], flags) }); err != nil {
		return "", err
	}
	if errors.Is(readErr, syscall.EAGAIN) || errors.Is(readErr, syscall.EWOULDBLOCK) {
		return "", nil
	}
	return string(b[:max(size, 0)]), readErr
}

func assertNoNotification(t *testing.T, n *net.UnixConn) {
	t.Helper()
	if text, err := notification(n, false); text != "" || err != nil {
		t.Fatalf("unexpected notification %q, %v", text, err)
	}
}
