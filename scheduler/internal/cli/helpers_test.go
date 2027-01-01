package cli_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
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
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	visitorcalls "github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const (
	siteOrigin    = "https://example.com" // of SCHEDULER_SITE_URL
	meetURL       = "https://meet.example.com/abc-defg-hij"
	ownMeetURL    = "https://meet.example.com/own-link-xyz" // of an event or a call
	madeMeetURL   = "https://meet.example.com/made-link-"   // begins those the fake Google makes
	ownerEmail    = "owner@example.test"
	account       = "account@example.test"
	signer        = "signer@example.test"
	keyID         = "made-up-key-id"
	elsewhere     = "https://elsewhere.example.com/token" // where no token is asked for
	accessToken   = "made-up-access-token-of-some-length"
	sandboxGoogle = "sandbox-google"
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

// private is the key every run signs with, made by the test process.
var private = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// pemText is that key as Google writes one.
var pemText = sync.OnceValue(func() string {
	der, err := x509.MarshalPKCS8PrivateKey(private())
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
})

// keyText is it as the setting carries it.
var keyText = sync.OnceValue(func() string {
	text, err := json.Marshal(map[string]string{"client_email": signer, "private_key_id": keyID, "private_key": pemText(), "token_uri": elsewhere})
	if err != nil {
		panic(err)
	}
	return string(text)
})

func settingsEnv() map[string]string {
	return map[string]string{
		"SCHEDULER_OWNER_NAME": "Robin Fields", "SCHEDULER_OWNER_EMAIL": ownerEmail, "SCHEDULER_OWNER_PHONE": "(218) 555-0100",
		"SCHEDULER_MEET_URL": meetURL, "SCHEDULER_HOURS": "9-17", "SCHEDULER_DAYS": "monday-friday", "SCHEDULER_TIME_ZONE": "America/Chicago",
		"SCHEDULER_GOOGLE_ACCOUNT": account, "SCHEDULER_GOOGLE_KEY": keyText(),
		"SCHEDULER_NOTICE_DAYS": "2", "SCHEDULER_REQUESTS_PER_HOUR": "1000", "SCHEDULER_MAX_HOLDS": "1000", "SCHEDULER_EMAILS_PER_DAY": "1000",
		"SCHEDULER_SITE_URL": "https://example.com/schedule/",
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
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *safeOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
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

// fakeBus is the events app of a run. It keeps each attempt at an event and each
// event it took, and rings for both.
type fakeBus struct {
	bell *bell

	mu sync.Mutex
	// fails, when set, sees each attempt first and has it fail unless its result
	// is nil.
	fails func(ctx context.Context) error
	tried []events.Event
	taken []events.Event
}

func (b *fakeBus) Deliver(ctx context.Context, e events.Event) error {
	b.mu.Lock()
	b.tried = append(b.tried, e)
	fails := b.fails
	b.mu.Unlock()
	b.bell.ring()
	if fails != nil {
		if err := fails(ctx); err != nil {
			return err
		}
	}
	b.mu.Lock()
	b.taken = append(b.taken, e)
	b.mu.Unlock()
	b.bell.ring()
	return nil
}

func (b *fakeBus) set(fails func(ctx context.Context) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails = fails
}

func (b *fakeBus) attempts() []events.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.tried)
}

func (b *fakeBus) events() []events.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.taken)
}

// What an events app does that takes no event.
var (
	busRefuses = func(context.Context) error { return fmt.Errorf("%w: not this one", events.ErrRejected) }
	busFails   = func(context.Context) error { return errors.New("not now") }
	busSilent  = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
)

// noEnd is a pause that only the end of the run ends.
func noEnd(ctx context.Context, _ time.Duration) { <-ctx.Done() }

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
	Method, URL string
	Header      http.Header
	Body        []byte
}

// assertion returns the statement a token request carries.
func (r seenRequest) assertion() string {
	form, err := url.ParseQuery(string(r.Body))
	if err != nil {
		return ""
	}
	return form.Get("assertion")
}

// signed says whether a statement was signed with the test's key and returns
// its first two parts, decoded.
func signed(assertion string) (header, claims []byte, ok bool) {
	parts := strings.Split(assertion, ".")
	if len(parts) != 3 {
		return nil, nil, false
	}
	var decoded [3][]byte
	for i, part := range parts {
		var err error
		if decoded[i], err = base64.RawURLEncoding.DecodeString(part); err != nil {
			return nil, nil, false
		}
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	return decoded[0], decoded[1], rsa.VerifyPKCS1v15(&private().PublicKey, crypto.SHA256, digest[:], decoded[2]) == nil
}

// fakeGoogle is the transport of the client a run is handed: a token endpoint
// that gives a token for a statement signed with the test's key, a calendar that
// keeps the events inserted, each with the conference asked for and also once it
// is deleted, and a mailbox that keeps the messages sent.
type fakeGoogle struct {
	bell     *bell
	mu       sync.Mutex
	requests []seenRequest
	events   map[string]map[string]any
	messages [][]byte
	// slow has it answer that a conference is pending, and make it by the time
	// the event is next read.
	slow bool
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
	g.requests = append(g.requests, seenRequest{r.Method, r.URL.String(), r.Header.Clone(), body})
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
	if r.URL.String() == google.AccessURL && r.Method == http.MethodPost {
		if _, _, ok := signed((seenRequest{Body: body}).assertion()); !ok {
			return answer(r, 400, []byte(`{}`)), nil
		}
		return answer(r, 200, []byte(`{"access_token":"`+accessToken+`","expires_in":3600}`)), nil
	}
	if r.Header.Get("Authorization") != "Bearer "+accessToken {
		return answer(r, 401, []byte(`{}`)), nil
	}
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
		items := []map[string]any{}
		for _, event := range g.events {
			if event["status"] != "cancelled" {
				items = append(items, event)
			}
		}
		page, err := json.Marshal(map[string]any{"items": items})
		return answer(r, 200, page), err
	case at == calendar && r.Method == http.MethodPost:
		event := map[string]any{}
		if err := json.Unmarshal(body, &event); err != nil {
			return answer(r, 400, nil), nil
		}
		id, _ := event["id"].(string)
		if _, taken := g.events[id]; taken {
			return answer(r, 409, []byte(`{}`)), nil
		}
		asked := event["conferenceData"]
		delete(event, "conferenceData")
		event["status"] = "confirmed"
		g.events[id] = event
		g.confer(event, asked, r.URL.Query())
		return shown(r, event)
	case byID && !known:
		return answer(r, 404, []byte(`{}`)), nil
	case byID && r.Method == http.MethodGet:
		settle(g.events[id])
		return shown(r, g.events[id])
	case byID && r.Method == http.MethodPatch:
		change := map[string]any{}
		if err := json.Unmarshal(body, &change); err != nil {
			return answer(r, 400, nil), nil
		}
		event, asked := g.events[id], change["conferenceData"]
		delete(change, "conferenceData")
		for name, value := range change {
			if event[name] = value; value == nil {
				delete(event, name)
			}
		}
		g.confer(event, asked, r.URL.Query())
		return shown(r, event)
	case byID && r.Method == http.MethodDelete && g.events[id]["status"] == "cancelled":
		return answer(r, 410, []byte(`{}`)), nil
	case byID && r.Method == http.MethodDelete:
		g.events[id]["status"] = "cancelled"
		return answer(r, 204, nil), nil
	}
	return answer(r, 400, []byte(`{}`)), nil
}

func shown(r *http.Request, event map[string]any) (*http.Response, error) {
	body, err := json.Marshal(event)
	return answer(r, 200, body), err
}

// member returns what names lead to in v, nil when there is nothing.
func member(v any, names ...string) any {
	for _, name := range names {
		all, _ := v.(map[string]any)
		v = all[name]
	}
	return v
}

// confer gives an event the conference asked for, unless the request is the one
// it was made for or the query does not say that conferences are understood.
func (g *fakeGoogle) confer(event map[string]any, asked any, query url.Values) {
	id, _ := member(asked, "createRequest", "requestId").(string)
	if id == "" || query.Get("conferenceDataVersion") != "1" || id == member(event, "conferenceData", "createRequest", "requestId") {
		return
	}
	delete(event, "hangoutLink")
	event["conferenceData"] = map[string]any{"createRequest": map[string]any{"requestId": id, "status": map[string]any{"statusCode": "pending"}}}
	if !g.slow {
		settle(event)
	}
}

// settle makes an event's conference that is pending, its link holding the
// request's id.
func settle(event map[string]any) {
	status, _ := member(event, "conferenceData", "createRequest", "status").(map[string]any)
	if status["statusCode"] != "pending" {
		return
	}
	status["statusCode"] = "success"
	event["hangoutLink"] = fmt.Sprint(madeMeetURL, member(event, "conferenceData", "createRequest", "requestId"))
}

func (g *fakeGoogle) set(before func(*http.Request, []byte) (*http.Response, error)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.before = before
}

// fail has Google answer the requests that match with a status that says no
// more, and every other as it does; with the status 0 it gives them no answer.
func (g *fakeGoogle) fail(match func(seenRequest) bool, status int) {
	g.set(func(r *http.Request, _ []byte) (*http.Response, error) {
		switch {
		case !match(seenRequest{Method: r.Method, URL: r.URL.String()}):
			return nil, nil
		case status == 0:
			return nil, errors.New("no answer")
		}
		return answer(r, status, []byte(`{}`)), nil
	})
}

// seen returns the requests that match, in order.
func (g *fakeGoogle) seen(match func(seenRequest) bool) []seenRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	var found []seenRequest
	for _, r := range g.requests {
		if match(r) {
			found = append(found, r)
		}
	}
	return found
}

func (g *fakeGoogle) count(match func(seenRequest) bool) int { return len(g.seen(match)) }

func (g *fakeGoogle) sent() [][]byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.messages)
}

// put puts an event of an hour with a Meet link of its own on the calendar.
func (g *fakeGoogle) put(id string, start time.Time) {
	at := func(moment time.Time) map[string]string {
		return map[string]string{"dateTime": moment.Format(time.RFC3339)}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.events[id] = map[string]any{"id": id, "status": "confirmed", "start": at(start), "end": at(start.Add(time.Hour)), "hangoutLink": ownMeetURL}
}

// change gives an event's member another value, or takes it away when that is nil.
func (g *fakeGoogle) change(id, member string, value any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.events[id][member] = value; value == nil {
		delete(g.events[id], member)
	}
}

// held is how many events are not deleted.
func (g *fakeGoogle) held() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, event := range g.events {
		if event["status"] != "cancelled" {
			n++
		}
	}
	return n
}

func isList(r seenRequest) bool {
	return r.Method == http.MethodGet && strings.HasPrefix(r.URL, google.CalendarURL+"/calendars/primary/events?")
}

func isSend(r seenRequest) bool { return strings.HasSuffix(r.URL, "/messages/send") }

func isToken(r seenRequest) bool { return r.URL == google.AccessURL }

func anyRequest(seenRequest) bool { return true }

// watched is a socket of the connections service that nothing is to reach.
type watched struct {
	name string
	ln   net.Listener
}

func watch(t *testing.T) *watched {
	t.Helper()
	w := &watched{name: filepath.Join(shortDir(t), "connections")}
	var err error
	if w.ln, err = net.Listen("unix", w.name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.ln.Close() })
	return w
}

// untouched connects itself and proves that this is the first connection:
// they are accepted in the order they were made.
func (w *watched) untouched(t *testing.T) {
	t.Helper()
	const mark = "the test itself"
	own, err := net.Dial("unix", w.name)
	if err != nil {
		t.Fatal(err)
	}
	_, written := io.WriteString(own, mark)
	if err := errors.Join(written, own.Close()); err != nil {
		t.Fatal(err)
	}
	first, err := w.ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	if err := first.SetReadDeadline(time.Now().Add(patience)); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(first); err != nil || string(got) != mark {
		t.Errorf("connections was asked %q, %v", got, err)
	}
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
	connections *watched
	sink        *ringingSink
	bus         *fakeBus
	out, errout *safeOutput
	ln          net.Listener
	notify      *net.UnixConn
	http        *http.Client
	mcp         *mcp.Client
	cancel      context.CancelCauseFunc
	done        chan int
	stopped     bool
	address     string          // the client address of every request
	mints       *countingReader // for what the test records itself

	mu    sync.Mutex
	now   time.Time
	alarm chan time.Time                   // the engine's, for what is due next
	waits map[time.Duration]chan time.Time // the newest for an answer of campaigns' or of Gmail's to a Confirm
	other int                              // waits for a Meet link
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
		connections: watch(t),
		env:         settingsEnv(), bell: b, google: &fakeGoogle{bell: b, events: map[string]map[string]any{}}, sink: &ringingSink{bell: b}, bus: &fakeBus{bell: b},
		out: new(safeOutput), errout: new(safeOutput), ln: ln, notify: notify, done: make(chan int, 1), now: runInstant, address: "192.0.2.7",
		waits: map[time.Duration]chan time.Time{}, mints: &countingReader{n: 1 << 40},
	}
	r.env["LISTEN_PID"], r.env["LISTEN_FDS"], r.env["NOTIFY_SOCKET"] = "241", "1", notify.LocalAddr().String()
	r.env[services.Variable] = servicesFile(t, entry("connections", "https://connections.example.test", r.connections.name), entry("scheduler", ownBase, ""))
	r.p = cli.Process{
		LookupEnv: func(key string) (string, bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			v, ok := r.env[key]
			return v, ok
		},
		Unsetenv: func(string) error { return nil }, Pid: 241, Stdout: r.out, Stderr: r.errout, Version: "run-test-identity",
		Inherit: func(fd uintptr) (net.Listener, error) {
			if fd != 3 {
				return nil, fmt.Errorf("no socket was passed in as descriptor %d", fd)
			}
			return r.ln, nil
		},
		Now:   func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now },
		Sleep: func(context.Context, time.Duration) {},
		// The wait for a Meet link is over at once, one for an answer of campaigns'
		// or of Gmail's when the test ends it, and the engine's alarm goes off when
		// the test sets the clock. A moment gone by is waited for no longer.
		After: func(d time.Duration) <-chan time.Time {
			r.mu.Lock()
			timer := make(chan time.Time, 1)
			switch {
			case d <= 0:
				timer <- r.now
			case d == google.LinkWait:
				r.other++
				timer <- r.now
			case slices.Contains([]time.Duration{campaigns.FindWithin, calls.ConfirmWithin}, d):
				r.waits[d] = timer
			default:
				r.alarm = timer
			}
			r.mu.Unlock()
			b.ring()
			return timer
		},
		Rand: new(countingReader), Dir: t.TempDir(), Sink: r.sink, EventSink: r.bus, HTTP: &http.Client{Transport: r.google},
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

// database runs f over the database of the rig's directory, opened with the
// migrations given, while no run has it.
func (r *rig) database(t *testing.T, migrations fs.FS, f func(ctx context.Context, d *db.DB) error) {
	t.Helper()
	d, err := db.Open(context.Background(), db.Config{Path: filepath.Join(r.p.Dir, "state", "scheduler.db"), Migrations: migrations, Now: r.p.Now})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f(context.Background(), d), d.Close()); err != nil {
		t.Fatal(err)
	}
}

// records is database for what a store records.
func (r *rig) records(t *testing.T, f func(ctx context.Context, s *store.Store) error) {
	t.Helper()
	s, err := settings.Read(r.p.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	r.database(t, scheduler.Migrations(), func(ctx context.Context, d *db.DB) error {
		return f(ctx, store.New(d, store.Config{
			Now: r.p.Now, Rand: r.mints, Notice: when.Notice{Days: 2, Zone: time.UTC}, RequestsPerHour: 1000, MaxHolds: 1000, EmailsPerDay: 1000,
			Write: func(kind string, b store.Booking, now time.Time) ([]byte, error) { return mails.Build(s, kind, b, now) },
		}))
	})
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
		r.connections.untouched(t)
		return code
	case <-time.After(2 * patience):
		t.Fatal("Run did not return")
		return -1
	}
}

// refused runs Run to the end of a start that it refuses with code, telling
// nobody that it is ready, and returns the diagnostic. A Run that served would
// find its context done and return ExitSuccess.
func (r *rig) refused(t *testing.T, code int) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	errout := new(safeOutput)
	r.p.Stderr = errout
	if got := cli.Run(ctx, r.p); got != code || !strings.HasPrefix(errout.String(), "scheduler: ") {
		t.Fatalf("Run = %d, %q; want %d", got, errout.String(), code)
	}
	assertNoNotification(t, r.notify)
	return errout.String()
}

func (r *rig) others() int { r.mu.Lock(); defer r.mu.Unlock(); return r.other }

// stopping returns a channel that is closed as the run begins to stop.
func (r *rig) stopping() <-chan struct{} {
	closed := make(chan struct{})
	r.p.Inherit = func(uintptr) (net.Listener, error) { return &closeObserver{Listener: r.ln, closed: closed}, nil }
	return closed
}

// expire ends the newest wait of d for an answer, once there is one.
func (r *rig) expire(t *testing.T, d time.Duration) {
	t.Helper()
	r.bell.wait(t, "a wait for an answer", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.waits[d] != nil })
	r.mu.Lock()
	defer r.mu.Unlock()
	r.waits[d] <- r.now
}

// clock sets the time and has the engine's alarm go off.
func (r *rig) clock(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = now
	if r.alarm != nil {
		r.alarm <- now
		r.alarm = nil
	}
}

func (r *rig) do(t *testing.T, method, path string, form url.Values, c identity.Caller) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, "http://"+r.ln.Addr().String()+path, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "scheduler.example.test"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Real-IP", r.address)
	if method == http.MethodPost {
		req.Header.Set("Origin", ownBase)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c.UserID != "" {
		req.Header.Set("X-User-Id", c.UserID)
		req.Header.Set("X-User-Email", c.Email)
	}
	resp, err := r.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body), resp.Header
}

// ask sends one of the calls a page of the owner's site makes, from a page of
// origin, and returns the members of its answer.
func (r *rig) ask(t *testing.T, path, origin string, body map[string]string) map[string]any {
	t.Helper()
	answer, err := r.tryAsk(path, origin, body, identity.Caller{})
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

// tryAsk is ask for a caller who may be signed in, and returns what went wrong.
func (r *rig) tryAsk(path, origin string, body map[string]string, c identity.Caller) (map[string]any, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+r.ln.Addr().String()+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.Header.Set("X-Real-IP", r.address)
	if c.UserID != "" {
		req.Header.Set("X-User-Id", c.UserID)
		req.Header.Set("X-User-Email", c.Email)
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var answer map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return nil, fmt.Errorf("%s: %d, %w", path, resp.StatusCode, err)
	}
	return answer, nil
}

// press asks for what a button on the page of an emailed link does, or only how
// its booking stands, by the call at path.
func (r *rig) press(t *testing.T, path, link string) {
	t.Helper()
	r.ask(t, path, siteOrigin, map[string]string{"secret": link})
}

// calendar returns the state of the calendar the site's page is given.
func (r *rig) calendar(t *testing.T) string {
	t.Helper()
	_, body, _ := r.do(t, http.MethodGet, "/visitor/calendar", nil, identity.Caller{})
	var answer struct{ State string }
	if err := json.Unmarshal([]byte(body), &answer); err != nil {
		t.Fatalf("the calendar is answered %q, %v", body, err)
	}
	return answer.State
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

func (r *rig) list(t *testing.T) tools.TimesResult {
	t.Helper()
	return decode[tools.TimesResult](t, r.call(t, "list_times", struct{}{}))
}

// times returns what list_times answers, by hour.
func (r *rig) times(t *testing.T) map[string]tools.Time {
	t.Helper()
	found := map[string]tools.Time{}
	for _, hour := range r.list(t).Times {
		found[hour.Time] = hour
	}
	return found
}

// open opens the hours from start to end less one, the owner's, on every
// weekday from one date to another.
func (r *rig) open(t *testing.T, from, to string, start, end int) {
	t.Helper()
	if decode[tools.ChangeResult](t, r.call(t, "open_times", hours(from, to, start, end))).Changed == 0 {
		t.Fatal("no hour was opened")
	}
}

// hours are the arguments that name them to open_times and close_times.
func hours(from, to string, start, end int) map[string]any {
	return map[string]any{"from": from, "to": to, "days": []string{"monday", "tuesday", "wednesday", "thursday", "friday"}, "start_hour": start, "end_hour": end}
}

// request asks for an hour with what a person typed, and returns the answer.
func (r *rig) request(t *testing.T, start time.Time, person map[string]string) map[string]any {
	t.Helper()
	return r.ask(t, "/visitor/hold", siteOrigin, details(start, person))
}

// hold asks for an hour and proves the hold was made, so that one that was not
// names its cause.
func (r *rig) hold(t *testing.T, start time.Time, person map[string]string) {
	t.Helper()
	if answer := r.request(t, start, person); answer["state"] != visitorcalls.StateCheckEmail {
		t.Fatalf("the request for %s is answered %v", when.ID(start), answer)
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

// details is what the site's form sends of a person for an hour.
func details(start time.Time, person map[string]string) map[string]string {
	body := maps.Clone(person)
	body["time"], body["zone"] = when.ID(start), "America/Chicago"
	return body
}

var linkPattern = regexp.MustCompile(`k=([a-z2-7]{26})`)

// partsOf returns the texts of a sent message, as a mail program reads them.
func partsOf(t *testing.T, raw []byte) []string {
	t.Helper()
	message, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	_, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for parts := multipart.NewReader(message.Body, params["boundary"]); ; {
		part, err := parts.NextRawPart()
		if errors.Is(err, io.EOF) {
			return texts
		}
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(quotedprintable.NewReader(part))
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, string(text))
	}
}

// linkIn returns the link a sent message carries.
func linkIn(t *testing.T, raw []byte) string {
	t.Helper()
	found := linkPattern.FindStringSubmatch(strings.Join(partsOf(t, raw), "\n"))
	if found == nil {
		t.Fatal("the message carries no link")
	}
	return found[1]
}

// linkTo returns the link of the first email to an address, once it was sent.
func (r *rig) linkTo(t *testing.T, address string) string {
	t.Helper()
	return linkIn(t, r.emailTo(t, address))
}

// emailTo returns the first email to an address, once it was sent.
func (r *rig) emailTo(t *testing.T, address string) []byte {
	t.Helper()
	var found []byte
	r.bell.wait(t, "an email to "+address, func() bool {
		for _, raw := range r.google.sent() {
			message, err := mail.ReadMessage(bytes.NewReader(raw))
			if err != nil {
				return false
			}
			if to, err := message.Header.AddressList("To"); err == nil && to[0].Address == address {
				found = raw
				return true
			}
		}
		return false
	})
	return found
}

func (r *rig) sentTo(t *testing.T, n int) [][]byte {
	t.Helper()
	if !r.bell.heard(func() bool { return len(r.google.sent()) >= n }) {
		t.Fatalf("%d emails were sent; want %d; trail:\n%s", len(r.google.sent()), n, r.trail())
	}
	return r.google.sent()
}

// assertNoNotification proves that no datagram is queued, without waiting.
func assertNoNotification(t *testing.T, n *net.UnixConn) {
	t.Helper()
	raw, err := n.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var b [128]byte
	var size int
	var readErr error
	if err := raw.Control(func(fd uintptr) { size, _, readErr = syscall.Recvfrom(int(fd), b[:], syscall.MSG_DONTWAIT) }); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(readErr, syscall.EAGAIN) {
		t.Fatalf("unexpected notification %q, %v", b[:max(size, 0)], readErr)
	}
}
