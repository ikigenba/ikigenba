package google_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

const (
	accessToken = "made-up-access-token-of-quite-some-length-0123456789-abcdefghij"
	meetURL     = "https://meet.example.com/abc-defg-hij"
	eventID     = "madeupeventid0123"
	account     = "calendar@example.com"
	keyEmail    = "signer@service.example.com"
	keyID       = "made-up-key-id"
	eventsURL   = google.CalendarURL + "/calendars/primary/events"
	sendURL     = google.GmailURL + "/users/me/messages/send"
)

var (
	call = google.Event{
		ID: eventID, Summary: "made-up summary", Description: "made-up <description> & \"more\"\nsecond line",
		Start: time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC),
		End:   time.Date(2027, 1, 5, 16, 0, 0, 0, time.UTC),
	}
	// rawMail's length and bytes tell base64's encodings apart.
	rawMail = []byte("Subject: made-up message\r\n\r\n>>>???\xfb\xff made-up body.\r\n")

	private = sync.OnceValue(func() *rsa.PrivateKey {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		return key
	})
)

// seen is one request a fake received.
type seen struct {
	method, url string
	header      http.Header
	body        []byte
}

// secret is the token or the signed statement the request carried.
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
	status int
	body   string
	quote  func(secret string) string // makes the body, when not nil
	cut    bool                       // whether the body breaks off where it ends
	err    error
	gate   *gate
}

func answer(status int, body string) reply { return reply{status: status, body: body} }

// broken fails where what it holds ends.
type broken struct{ io.Reader }

func (b broken) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if errors.Is(err, io.EOF) {
		err = errors.New("lost")
	}
	return n, err
}

// gate holds an answer back until the test opens it.
type gate struct{ arrived, open chan struct{} }

// fakeGoogle answers with its replies in turn and records what it was
// asked anywhere but at the token endpoint.
// With no reply left it answers as Google does: a token request is given
// accessToken for an hour, the calendar keeps its events, and a message is
// taken.
type fakeGoogle struct {
	before   func() // called when a request comes, when not nil
	mu       sync.Mutex
	events   map[string]map[string]any
	meet     string // what comes of asking for a conference: "" a link, or pending, failure or none
	grants   []reply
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
	if f.before != nil {
		f.before()
	}
	got := seen{r.Method, r.URL.String(), r.Header.Clone(), body}
	next := f.next(got)
	if next.gate != nil {
		close(next.gate.arrived)
		<-next.gate.open
	}
	if next.err != nil {
		return nil, next.err
	}
	if next.quote != nil {
		next.body = next.quote(got.secret())
	}
	var given io.Reader = strings.NewReader(next.body)
	if next.cut {
		given = broken{given}
	}
	return &http.Response{StatusCode: next.status, Header: http.Header{}, Body: io.NopCloser(given), ContentLength: -1, Request: r}, nil
}

func (f *fakeGoogle) next(got seen) reply {
	f.mu.Lock()
	defer f.mu.Unlock()
	queue, act := &f.replies, f.act
	if got.url == google.AccessURL {
		queue, act = &f.grants, func(seen) reply {
			return answer(200, `{"access_token":"`+accessToken+`","expires_in":3600,"token_type":"Bearer"}`)
		}
	} else {
		f.requests = append(f.requests, got)
	}
	if len(*queue) == 0 {
		return act(got)
	}
	next := (*queue)[0]
	*queue = (*queue)[1:]
	return next
}

// act does what Calendar or Gmail was asked and answers as they do.
func (f *fakeGoogle) act(got seen) reply {
	if got.header.Get("Authorization") != "Bearer "+accessToken {
		return answer(401, `{}`)
	}
	if got.url == sendURL {
		return answer(200, `{}`)
	}
	target, err := url.Parse(got.url)
	path, ours := strings.CutPrefix(got.url, eventsURL)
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
			return f.list(target.Query())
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
	if event == nil {
		return answer(404, `{}`)
	}
	if got.method == http.MethodDelete {
		event["status"] = "cancelled"
		return answer(204, "")
	}
	merge(event, sent)
	for _, name := range []string{"start", "end"} {
		if dig(event[name], "date") != nil && dig(event[name], "dateTime") != nil {
			return answer(400, `{}`)
		}
	}
	f.confer(event, asked)
	return object(event)
}

// merge gives event the members sent, those of a member that has members of its
// own one by one, and takes away one that is null.
func merge(event, sent map[string]any) {
	for name, value := range sent {
		inner, nested := value.(map[string]any)
		switch {
		case value == nil:
			delete(event, name)
		case nested:
			kept, _ := event[name].(map[string]any)
			made := map[string]any{}
			maps.Copy(made, kept)
			merge(made, inner)
			event[name] = made
		default:
			event[name] = value
		}
	}
}

// confer makes the Meet conference asked for, but not on a repeated request.
func (f *fakeGoogle) confer(event map[string]any, asked any) {
	request := dig(asked, "createRequest", "requestId")
	if request == nil || dig(asked, "createRequest", "conferenceSolutionKey", "type") != "hangoutsMeet" ||
		f.meet == "none" || request == dig(event["conferenceData"], "createRequest", "requestId") {
		return
	}
	event["conferenceData"] = map[string]any{"createRequest": map[string]any{"requestId": request}}
	delete(event, "hangoutLink")
	settle(event, f.meet)
}

// settle gives the event's conference the status code, "" being a success,
// which makes a link that no other request id has.
func settle(event map[string]any, code string) {
	request := dig(event["conferenceData"], "createRequest").(map[string]any)
	if code == "" {
		code = "success"
		event["hangoutLink"] = "https://meet.example.com/" + request["requestId"].(string)
	}
	request["status"] = map[string]any{"statusCode": code}
}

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

// change has the test do something to the call's event, as Google or the owner.
func (f *fakeGoogle) change(how func(event map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	how(f.events[eventID])
}

// event returns a copy of the members of the call's event.
func (f *fakeGoogle) event() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.events[eventID])
}

// seen returns the requests made anywhere but at the token endpoint.
func (f *fakeGoogle) seen() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.requests...)
}

// clock is a time that moves when the test, or a wait, moves it.
type clock struct {
	mu     sync.Mutex
	now    time.Time
	before func() // called when a wait begins, when not nil
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) add(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

// After moves the clock and delivers at once.
func (c *clock) After(d time.Duration) <-chan time.Time {
	if c.before != nil {
		c.before()
	}
	over := make(chan time.Time, 1)
	over <- c.add(d)
	return over
}

// rig is a client of a fake Google.
type rig struct {
	google *fakeGoogle
	client *google.Client
	clock  *clock
	writer *telemetry.Writer
}

func newRig(t *testing.T, replies ...reply) *rig {
	t.Helper()
	r := &rig{google: &fakeGoogle{replies: replies}, clock: &clock{now: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}}
	r.writer = telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: &telemetry.Capture{}, Stderr: io.Discard, Now: r.clock.Now})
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
		Account: account, Telemetry: r.writer, Now: r.clock.Now, After: r.clock.After,
	}
}

func (r *rig) insert() (string, error) { return r.client.Insert(context.Background(), call, false) }

// restore inserts the call, bringing its event back when that was deleted.
func (r *rig) restore() (string, error) { return r.client.Insert(context.Background(), call, true) }

func (r *rig) send() error { return r.client.Send(context.Background(), rawMail) }

func (r *rig) stands() (bool, error) {
	_, stands, err := r.client.Stands(context.Background(), eventID)
	return stands, err
}

// request is one kind of request to Calendar or Gmail and how to have it made.
type request struct {
	name, operation string
	before          []reply // the answers to what the method asks first
	run             func(r *rig) error
	unusable        []string // objects that are no usable answer to it
}

func requests() []request {
	insert := func(r *rig) error { _, err := r.insert(); return err }
	return []request{
		{"list", "events.list", nil, func(r *rig) error {
			_, err := r.client.Busy(context.Background(), call.Start, call.End, time.UTC)
			return err
		}, []string{`{"items":[{"id":"a"}]}`}},
		{"get", "events.get", nil, func(r *rig) error { _, err := r.stands(); return err }, []string{`{}`}},
		{"insert", "events.insert", nil, insert, nil},
		{"get of an insert", "events.get", []reply{answer(409, `{}`)}, insert, nil},
		{"patch of an insert", "events.patch", []reply{answer(409, `{}`), answer(200, `{}`)}, insert, nil},
		{"delete", "events.delete", nil, func(r *rig) error { return r.client.Delete(context.Background(), eventID, false) }, nil},
		{"send", "messages.send", nil, (*rig).send, nil},
	}
}

// errDenied stands for a *google.DeniedError in a table of kinds.
var errDenied = errors.New("denied")

// requireKind checks that err is of the kind want and of no other.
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
			t.Errorf("error %v: is %v: %t, want only %v", err, kind, is, want)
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
