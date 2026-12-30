package google_test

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
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

// Made-up values that no error may repeat.
const (
	accessToken = "made-up-access-token-of-some-length"
	quoted      = "made-up-quoted-answer"
	meetURL     = "https://meet.example.com/abc-defg-hij"
	eventID     = "madeupeventid0123"
	account     = "calendar@example.com"
	keyEmail    = "signer@service.example.com"
	keyID       = "made-up-key-id"
)

var (
	call = google.Event{
		ID: eventID, Summary: "made-up summary", Description: "made-up description",
		Start: time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC),
		End:   time.Date(2027, 1, 5, 16, 0, 0, 0, time.UTC),
	}
	// rawMail's length and bytes tell base64's encodings apart: TestSend checks.
	rawMail = []byte("Subject: made-up message\r\n\r\n>>>???\xfb\xff made-up body.\r\n")

	private = sync.OnceValue(func() *rsa.PrivateKey {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		return key
	})
)

// errDenied stands for a *google.DeniedError in a table of kinds.
var errDenied = errors.New("denied")

// seen is one request a fake received.
type seen struct {
	method, url string
	header      http.Header
	body        []byte
}

// secret is the token or the assertion the request carried.
func (s seen) secret() string {
	if s.url == google.AccessURL {
		form, err := url.ParseQuery(string(s.body))
		if err != nil {
			panic(err)
		}
		return form.Get("assertion")
	}
	return strings.TrimPrefix(s.header.Get("Authorization"), "Bearer ")
}

// reply is one answer of the fake Google's; one with err is no answer at all.
type reply struct {
	acts   bool // whether the fake does what it was asked before it answers so
	status int
	body   io.Reader
	quote  func(seen) string // makes the body from the request, when not nil
	header http.Header
	err    error
	trace  func(*httptrace.ClientTrace) // tells of the request's connections, when not nil
	gate   *gate
}

// gate holds an answer back until the test opens it.
type gate struct{ arrived, open chan struct{} }

func newGate() *gate { return &gate{make(chan struct{}), make(chan struct{})} }

func (g *gate) wait(t *testing.T) {
	t.Helper()
	select {
	case <-g.arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the request never came")
	}
}

func answer(status int, body string) reply {
	return reply{status: status, body: strings.NewReader(body)}
}

// grant is a token endpoint's answer that gives a token.
func grant(token, seconds string) reply {
	return answer(200, `{"access_token":"`+token+`","expires_in":`+seconds+`,"token_type":"Bearer"}`)
}

// fakeGoogle answers with its replies in turn and records what it was asked.
// With no reply left it answers as Google does: a token request with a good
// statement is given accessToken for an hour, the calendar keeps its events,
// and a message is taken.
type fakeGoogle struct {
	mu       sync.Mutex
	events   map[string]map[string]any
	meet     string // what comes of asking for a conference: "" a link, or pending, failure or none
	grants   []reply
	replies  []reply
	tokens   []seen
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
	got := seen{r.Method, r.URL.String(), r.Header.Clone(), body}
	next := f.next(got)
	if next.trace != nil {
		next.trace(httptrace.ContextClientTrace(r.Context()))
	}
	if next.gate != nil {
		close(next.gate.arrived)
		<-next.gate.open
	}
	if next.err != nil {
		return nil, next.err
	}
	if next.quote != nil {
		next.body = strings.NewReader(next.quote(got))
	}
	header := next.header
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{StatusCode: next.status, Header: header, Body: io.NopCloser(next.body), ContentLength: -1, Request: r}, nil
}

func (f *fakeGoogle) next(got seen) reply {
	f.mu.Lock()
	defer f.mu.Unlock()
	queue, act := &f.replies, f.act
	if got.url == google.AccessURL {
		f.tokens = append(f.tokens, got)
		queue, act = &f.grants, exchangeStatement
	} else {
		f.requests = append(f.requests, got)
	}
	if len(*queue) == 0 {
		return act(got)
	}
	next := (*queue)[0]
	*queue = (*queue)[1:]
	if next.acts {
		act(got)
	}
	return next
}

// exchangeStatement gives a token for a statement private signed.
func exchangeStatement(got seen) reply {
	statement := got.secret()
	dot := strings.LastIndex(statement, ".")
	if dot < 0 {
		return answer(400, `{"error":"invalid_grant"}`)
	}
	signature, err := base64.RawURLEncoding.DecodeString(statement[dot+1:])
	digest := sha256.Sum256([]byte(statement[:dot]))
	if err != nil || rsa.VerifyPKCS1v15(&private().PublicKey, crypto.SHA256, digest[:], signature) != nil {
		return answer(400, `{"error":"invalid_grant"}`)
	}
	return grant(accessToken, "3600")
}

// act does what Calendar or Gmail was asked and answers as they do.
func (f *fakeGoogle) act(got seen) reply {
	if got.url == google.GmailURL+"/users/me/messages/send" {
		return answer(200, `{}`)
	}
	target, err := url.Parse(got.url)
	path, ours := strings.CutPrefix(got.url, google.CalendarURL+"/calendars/primary/events")
	if err != nil || !ours {
		return answer(404, `{}`)
	}
	path, _, _ = strings.Cut(path, "?")
	id := strings.TrimPrefix(path, "/")
	var sent map[string]any
	if len(got.body) > 0 {
		if err := json.Unmarshal(got.body, &sent); err != nil {
			return answer(400, `{}`)
		}
	}
	asked := sent["conferenceData"]
	delete(sent, "conferenceData")
	if target.Query().Get("conferenceDataVersion") != "1" {
		asked = nil
	}
	if id == "" {
		if got.method == http.MethodGet {
			items := []any{}
			for _, event := range f.events {
				items = append(items, event)
			}
			return object(map[string]any{"items": items})
		}
		id, _ = sent["id"].(string)
		if f.events[id] != nil {
			return answer(409, `{}`)
		}
		if f.events == nil {
			f.events = map[string]map[string]any{}
		}
		f.events[id] = map[string]any{"status": "confirmed"}
	}
	event := f.events[id]
	switch {
	case event == nil:
		return answer(404, `{}`)
	case got.method == http.MethodDelete:
		event["status"] = "cancelled"
		return answer(204, "")
	}
	for name, value := range sent {
		if event[name] = value; value == nil {
			delete(event, name)
		}
	}
	f.confer(event, asked)
	return object(event)
}

// confer makes the conference asked for, but not on a repeated request.
func (f *fakeGoogle) confer(event map[string]any, asked any) {
	request := dig(asked, "createRequest", "requestId")
	if request == nil || f.meet == "none" || request == dig(event["conferenceData"], "createRequest", "requestId") {
		return
	}
	event["conferenceData"] = map[string]any{"createRequest": map[string]any{"requestId": request}}
	delete(event, "hangoutLink")
	settle(event, f.meet)
}

// settle gives the event's conference the status code, "" being a success.
func settle(event map[string]any, code string) {
	request := dig(event["conferenceData"], "createRequest").(map[string]any)
	if code == "" {
		code = "success"
		event["hangoutLink"] = linkOf(request["requestId"].(string))
	}
	request["status"] = map[string]any{"statusCode": code}
}

// linkOf is the link the fake makes for a request id, which holds the event's.
func linkOf(request string) string { return "https://meet.example.com/" + request }

// dig returns the member that names lead to in v, nil when there is none.
func dig(v any, names ...string) any {
	for _, name := range names {
		all, _ := v.(map[string]any)
		v = all[name]
	}
	return v
}

func object(v any) reply {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return answer(200, string(data))
}

// change has the test do something to the event id, as Google or the owner.
func (f *fakeGoogle) change(id string, how func(event map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	how(f.events[id])
}

// event returns a copy of the event id's members.
func (f *fakeGoogle) event(id string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.events[id])
}

// seen returns the requests made anywhere but at the token endpoint.
func (f *fakeGoogle) seen() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.requests...)
}

func (f *fakeGoogle) asked() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.tokens...)
}

// clock is a time the test sets.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// pauses is an After that delivers at once and keeps what it was asked.
type pauses struct {
	mu     sync.Mutex
	lasted []time.Duration
	during func()           // called before it delivers, when not nil
	ends   <-chan time.Time // returned in place of one that delivers at once, when not nil
}

func (p *pauses) After(d time.Duration) <-chan time.Time {
	p.mu.Lock()
	p.lasted = append(p.lasted, d)
	during, ends := p.during, p.ends
	p.mu.Unlock()
	if during != nil {
		during()
	}
	if ends != nil {
		return ends
	}
	now := make(chan time.Time, 1)
	now <- fixedNow()
	return now
}

func (p *pauses) seen() []time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]time.Duration(nil), p.lasted...)
}

// rig is a client of a fake Google, its events captured.
type rig struct {
	google  *fakeGoogle
	client  *google.Client
	clock   *clock
	pauses  *pauses
	writer  *telemetry.Writer
	capture *telemetry.Capture
}

func fixedNow() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

func newRig(t *testing.T, replies ...reply) *rig {
	t.Helper()
	return newRigAt(t, fixedNow, replies...)
}

// newRigAt gives the telemetry writer a clock of its own.
func newRigAt(t *testing.T, now func() time.Time, replies ...reply) *rig {
	t.Helper()
	r := &rig{google: &fakeGoogle{replies: replies}, clock: &clock{now: fixedNow()}, pauses: &pauses{}, capture: &telemetry.Capture{}}
	r.writer = telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: r.capture, Stderr: io.Discard, Now: now})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		r.writer.Shutdown(ctx, "test over")
	})
	r.client = google.New(r.config(&http.Client{Transport: r.google}))
	return r
}

func (r *rig) config(client *http.Client) google.Config {
	return google.Config{
		HTTP: client, Key: google.Key{Email: keyEmail, ID: keyID, Private: private()},
		Account: account, Telemetry: r.writer, Now: r.clock.Now, After: r.pauses.After,
	}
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

// method is one method of the client's, with an answer it takes for success.
type method struct {
	operation string
	status    int
	body      string
	run       func(c *google.Client) error
}

func (m method) ok() reply { return answer(m.status, m.body) }

func methods() []method {
	ctx := context.Background()
	return []method{
		{"events.list", 200, `{"items":[]}`, func(c *google.Client) error {
			_, err := c.Busy(ctx, call.Start, call.End, time.UTC)
			return err
		}},
		{"events.get", 200, `{"status":"confirmed","start":{"dateTime":"2027-01-05T15:00:00Z"}}`, func(c *google.Client) error {
			_, _, err := c.Stands(ctx, eventID, time.UTC)
			return err
		}},
		{"events.insert", 200, `{"hangoutLink":"` + meetURL + `"}`, func(c *google.Client) error {
			_, err := c.Insert(ctx, call)
			return err
		}},
		{"events.delete", 204, ``, func(c *google.Client) error { return c.Delete(ctx, eventID, true) }},
		{"messages.send", 200, `{}`, func(c *google.Client) error { return c.Send(ctx, rawMail) }},
	}
}

// requireKind checks that err is of the kind want and of no other, and that it
// repeats nothing it was told in confidence.
func requireKind(t *testing.T, err, want error) {
	t.Helper()
	var denied *google.DeniedError
	for kind, is := range map[error]bool{
		google.ErrUnavailable: errors.Is(err, google.ErrUnavailable),
		google.ErrRefused:     errors.Is(err, google.ErrRefused),
		google.ErrNoLink:      errors.Is(err, google.ErrNoLink),
		google.ErrGone:        errors.Is(err, google.ErrGone),
		errDenied:             errors.As(err, &denied),
	} {
		if is != errors.Is(want, kind) {
			t.Fatalf("error %v: is %v: %t, want only %v", err, kind, is, want)
		}
	}
	requireSilent(t, err)
}

func requireSilent(t *testing.T, err error, more ...string) {
	t.Helper()
	for _, secret := range append([]string{
		accessToken, quoted, meetURL, call.ID, call.Summary, call.Description,
		url.QueryEscape(meetURL), "2027-01-05", "made-up message", "made-up body",
	}, more...) {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error %q holds %q", err, secret)
		}
	}
}

func onlyRequest(t *testing.T, f *fakeGoogle) seen {
	t.Helper()
	requests := f.seen()
	if len(requests) != 1 {
		t.Fatalf("%d requests to Calendar and Gmail, want 1", len(requests))
	}
	return requests[0]
}

// quote writes s as JSON would, but leaves bytes that are not UTF-8 alone.
func quote(s string) string {
	var b bytes.Buffer
	for i := range len(s) {
		switch c := s[i]; {
		case c == '"' || c == '\\' || c < 0x20:
			escaped, err := json.Marshal(string(rune(c)))
			if err != nil {
				panic(err)
			}
			b.Write(escaped[1 : len(escaped)-1])
		default:
			b.WriteByte(c)
		}
	}
	return `"` + b.String() + `"`
}
