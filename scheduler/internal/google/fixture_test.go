package google_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/connections"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

// Made-up values that no error may repeat.
const (
	accessToken = "made-up-access-token"
	quoted      = "made-up-quoted-answer"
	reconnectAt = "https://connections.example.com/made-up-page"
	meetURL     = "https://meet.example.com/abc-defg-hij"
	eventID     = "madeupeventid0123"
)

var (
	account = google.Account{UserID: "calendar-user", Email: "calendar@example.com"}
	call    = google.Event{
		ID: eventID, Summary: "made-up summary", Description: "made-up description " + meetURL, Location: meetURL,
		Start:     time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC),
		End:       time.Date(2027, 1, 5, 16, 0, 0, 0, time.UTC),
		GuestName: "Made Up Visitor", GuestEmail: "visitor@example.com",
	}
	// rawMail's length and bytes tell base64's encodings apart: TestSend checks.
	rawMail = []byte("Subject: made-up message\r\n\r\n>>>???\xfb\xff made-up body.\r\n")
)

// seen is one request a fake received.
type seen struct {
	method, url string
	header      http.Header
	body        []byte
}

// reply is one answer of the fake Google's; one with err is no answer at all.
type reply struct {
	status int
	body   io.Reader
	header http.Header
	err    error
}

func answer(status int, body string) reply {
	return reply{status: status, body: strings.NewReader(body)}
}

// fakeGoogle answers with its replies in turn and records what it was asked.
type fakeGoogle struct {
	mu       sync.Mutex
	replies  []reply
	requests []seen
}

func (f *fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
		if err := r.Body.Close(); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, seen{r.Method, r.URL.String(), r.Header.Clone(), body})
	if len(f.replies) == 0 {
		return nil, errors.New("fake google: no reply left")
	}
	next := f.replies[0]
	f.replies = f.replies[1:]
	if next.err != nil {
		return nil, next.err
	}
	header := next.header
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{StatusCode: next.status, Header: header, Body: io.NopCloser(next.body), ContentLength: -1, Request: r}, nil
}

func (f *fakeGoogle) seen() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.requests...)
}

// fakeConnections answers the token route on a socket of its own.
type fakeConnections struct {
	mu       sync.Mutex
	handler  http.HandlerFunc
	requests []seen
	socket   string
}

func newConnections(t *testing.T) *fakeConnections {
	t.Helper()
	f := &fakeConnections{socket: filepath.Join(shortDir(t), "c.sock")}
	listener, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, seen{method: r.Method, url: r.URL.Path, header: r.Header.Clone()})
		handler := f.handler
		f.mu.Unlock()
		handler(w, r)
	})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("fake connections: %v", err)
		}
	}()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("close fake connections: %v", err)
		}
		<-done
	})
	f.grant(google.CalendarScope, google.MailScope)
	return f
}

func (f *fakeConnections) use(h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handler = h
}

func (f *fakeConnections) respond(status int, body string) {
	f.use(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
}

func (f *fakeConnections) grant(scopes ...string) {
	body, err := json.Marshal(map[string]any{
		"access_token": accessToken, "expires": "2027-01-05T00:00:00Z", "account": "calendar@example.com", "scopes": scopes,
	})
	if err != nil {
		panic(err)
	}
	f.respond(http.StatusOK, string(body))
}

func (f *fakeConnections) seen() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.requests...)
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sg")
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

// rig is a client between the two fakes, its events captured.
type rig struct {
	google      *fakeGoogle
	connections *fakeConnections
	client      *google.Client
	writer      *telemetry.Writer
	capture     *telemetry.Capture
}

func newWriter(t *testing.T, now func() time.Time) (*telemetry.Writer, *telemetry.Capture) {
	t.Helper()
	capture := &telemetry.Capture{}
	writer := telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: capture, Stderr: io.Discard, Now: now})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		writer.Shutdown(ctx, "test over")
	})
	return writer, capture
}

func fixedNow() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

func newRig(t *testing.T, replies ...reply) *rig {
	t.Helper()
	return newRigAt(t, fixedNow, replies...)
}

func newRigAt(t *testing.T, now func() time.Time, replies ...reply) *rig {
	t.Helper()
	r := &rig{google: &fakeGoogle{replies: replies}, connections: newConnections(t)}
	r.writer, r.capture = newWriter(t, now)
	r.client = r.with(0)
	return r
}

func (r *rig) with(wait time.Duration) *google.Client {
	return google.New(google.Config{
		HTTP:        &http.Client{Transport: r.google},
		Connections: connectionsAt(r.connections.socket, r.writer),
		Telemetry:   r.writer,
		TokenWait:   wait,
	})
}

func connectionsAt(socket string, w *telemetry.Writer) *connections.Client {
	return connections.NewClient(connections.ClientConfig{Service: services.Entry{Name: "connections", Socket: socket}, Telemetry: w})
}

// called returns the attributes of the google.called events recorded.
func (r *rig) called(t *testing.T) []telemetry.Attrs {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := r.writer.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	var attrs []telemetry.Attrs
	for _, event := range r.capture.Events() {
		if event.Name == "google.called" {
			attrs = append(attrs, event.Attrs)
		}
	}
	return attrs
}

// asOther is a context that carries a caller who is not the account.
func asOther() context.Context {
	return identity.NewContext(context.Background(), identity.Caller{UserID: "someone-else", Email: "other@example.com", RequestID: "request-one"})
}

// method is one call of the client's that reaches Google.
type method struct {
	operation, scope string
	ok               reply
	run              func(ctx context.Context, c *google.Client, a google.Account) error
}

func methods() []method {
	return []method{
		{"events.list", google.CalendarScope, answer(200, `{"items":[]}`), func(ctx context.Context, c *google.Client, a google.Account) error {
			_, err := c.Busy(ctx, a, call.Start, call.End, time.UTC)
			return err
		}},
		{"events.get", google.CalendarScope, answer(200, `{"status":"confirmed"}`), func(ctx context.Context, c *google.Client, a google.Account) error {
			_, err := c.Stands(ctx, a, eventID)
			return err
		}},
		{"events.insert", google.CalendarScope, answer(200, `{}`), func(ctx context.Context, c *google.Client, a google.Account) error {
			return c.Insert(ctx, a, call)
		}},
		{"events.delete", google.CalendarScope, answer(204, ``), func(ctx context.Context, c *google.Client, a google.Account) error {
			return c.Delete(ctx, a, eventID)
		}},
		{"messages.send", google.MailScope, answer(200, `{}`), func(ctx context.Context, c *google.Client, a google.Account) error {
			return c.Send(ctx, a, rawMail)
		}},
	}
}

// requireKind checks that err matches want, neither of the other two, and that
// it repeats nothing it was told in confidence.
func requireKind(t *testing.T, err, want error) {
	t.Helper()
	for _, kind := range []error{google.ErrBroken, google.ErrUnavailable, google.ErrRefused} {
		if errors.Is(err, kind) != errors.Is(want, kind) {
			t.Fatalf("error %v: matches %v is %t, want only %v", err, kind, errors.Is(err, kind), want)
		}
	}
	for _, secret := range []string{
		accessToken, quoted, reconnectAt, meetURL, call.ID, call.Summary, call.Description, call.GuestName, call.GuestEmail,
		url.QueryEscape(call.GuestEmail), "2027-01-05", "made-up message", "made-up body",
	} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error %q holds %q", err, secret)
		}
	}
}

func onlyRequest(t *testing.T, f *fakeGoogle) seen {
	t.Helper()
	requests := f.seen()
	if len(requests) != 1 {
		t.Fatalf("%d requests to Google, want 1", len(requests))
	}
	return requests[0]
}
