package google_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/connections"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

func TestConstants(t *testing.T) {
	// R-MHWE-2M5X
	const (
		calendarURL, gmailURL, calendarScope, mailScope, provider string        = google.CalendarURL, google.GmailURL, google.CalendarScope, google.MailScope, google.Provider
		wait                                                      time.Duration = google.DefaultTokenWait
		pages, page, other                                        int           = google.MaxPages, google.MaxPage, google.MaxAnswer
	)
	for _, c := range []struct{ got, want string }{
		{calendarURL, "https://www.googleapis.com/calendar/v3"},
		{gmailURL, "https://gmail.googleapis.com/gmail/v1"},
		{calendarScope, "https://www.googleapis.com/auth/calendar.events.owned"},
		{mailScope, "https://www.googleapis.com/auth/gmail.compose"},
		{provider, "google"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	if wait != 10*time.Second || pages != 10 || page != 4194304 || other != 1048576 {
		t.Errorf("limits are %v, %d, %d, %d", wait, pages, page, other)
	}
}

func TestDeclarations(t *testing.T) {
	// R-MBSW-5RGG
	kinds := []error{google.ErrBroken, google.ErrUnavailable, google.ErrRefused}
	for i, a := range kinds {
		if a == nil {
			t.Fatalf("error %d is nil", i)
		}
		for j, b := range kinds {
			if i != j && errors.Is(a, b) {
				t.Errorf("%v matches %v", a, b)
			}
		}
	}
	// The conversions compile only for exactly these fields in this order.
	_ = struct {
		HTTP        *http.Client
		Connections *connections.Client
		Telemetry   *telemetry.Writer
		TokenWait   time.Duration
	}(google.Config{})
	_ = struct{ UserID, Email string }(google.Account{})
	_ = struct {
		ID         string
		Start, End time.Time
	}(google.Busy{})
	_ = struct {
		ID, Summary, Description, Location string
		Start, End                         time.Time
		GuestName, GuestEmail              string
	}(google.Event{})
	declared := struct {
		New func(google.Config) *google.Client
	}{google.New}
	if declared.New(google.Config{}) == nil {
		t.Error("New returned nil")
	}
}

func TestMethods(t *testing.T) {
	// R-IB1E-W01I
	var client interface {
		Check(ctx context.Context, a google.Account, scope string) error
		Busy(ctx context.Context, a google.Account, from, to time.Time, zone *time.Location) ([]google.Busy, error)
		Stands(ctx context.Context, a google.Account, id string) (bool, error)
		Insert(ctx context.Context, a google.Account, e google.Event) error
		Delete(ctx context.Context, a google.Account, id string) error
		Send(ctx context.Context, a google.Account, raw []byte) error
	} = newRig(t).client
	if err := client.Check(context.Background(), account, google.MailScope); err != nil {
		t.Fatal(err)
	}
}

func TestCheckAsksAsTheAccount(t *testing.T) {
	// R-MFGL-B2OJ
	for name, ctx := range map[string]context.Context{"another caller": asOther(), "no caller": context.Background()} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.connections.grant("scope-one", "scope-two")
			if err := r.client.Check(ctx, account, "scope-two"); err != nil {
				t.Fatal(err)
			}
			requests := r.connections.seen()
			if len(requests) != 1 {
				t.Fatalf("%d requests to connections, want 1", len(requests))
			}
			got := requests[0]
			if got.method != http.MethodGet || got.url != "/token/"+google.Provider {
				t.Errorf("asked %s %s", got.method, got.url)
			}
			sent := identity.Caller{UserID: got.header.Get("X-User-Id"), Email: got.header.Get("X-User-Email")}
			if sent.UserID != account.UserID || sent.Email != account.Email {
				t.Errorf("asked as %+v", sent)
			}
			if n := len(r.google.seen()); n != 0 {
				t.Errorf("%d requests to Google", n)
			}
		})
	}
}

// refusals are the ways a token is not had, and what each means.
var refusals = []struct {
	name   string
	status int
	body   string
	want   error
}{
	{"not connected", 404, `{"error":"not_connected"}`, google.ErrBroken},
	{"reconnect", 409, `{"error":"reconnect","url":"` + reconnectAt + `"}`, google.ErrBroken},
	{"no scopes", 200, `{"access_token":"` + accessToken + `","expires":"2027-01-05T00:00:00Z","account":"a","scopes":[]}`, google.ErrBroken},
	{"like scopes", 200, `{"access_token":"` + accessToken + `","expires":"2027-01-05T00:00:00Z","account":"a","scopes":["` + google.CalendarScope + `.readonly","` + google.MailScope + `.more","https://www.googleapis.com/auth"]}`, google.ErrBroken},
	{"unknown provider", 404, `{"error":"unknown_provider"}`, google.ErrUnavailable},
	{"provider", 502, `{"error":"provider"}`, google.ErrUnavailable},
	{"unavailable", 503, `{"error":"unavailable"}`, google.ErrUnavailable},
	{"unexpected", 500, quoted, google.ErrUnavailable},
	{"unauthorized", 401, quoted, google.ErrUnavailable},
	{"unreadable", 200, quoted, google.ErrUnavailable},
}

func TestCheckFailures(t *testing.T) {
	// R-MFGL-B2OJ
	r := newRig(t)
	for _, scope := range []string{google.CalendarScope, google.MailScope} {
		requireKind(t, r.client.Check(asOther(), google.Account{Email: account.Email}, scope), google.ErrBroken)
		for _, c := range refusals {
			t.Run(c.name, func(t *testing.T) {
				r.connections.respond(c.status, c.body)
				requireKind(t, r.client.Check(context.Background(), account, scope), c.want)
			})
		}
	}
	nobody := google.New(google.Config{
		HTTP: &http.Client{Transport: r.google}, Telemetry: r.writer,
		Connections: connectionsAt(filepath.Join(shortDir(t), "none.sock"), r.writer),
	})
	requireKind(t, nobody.Check(context.Background(), account, google.CalendarScope), google.ErrUnavailable)
	if n := len(r.google.seen()); n != 0 {
		t.Errorf("%d requests to Google", n)
	}
}

func TestCheckGivesUpOnSilence(t *testing.T) {
	// R-MFGL-B2OJ
	r := newRig(t)
	accepted := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	r.connections.use(func(_ http.ResponseWriter, _ *http.Request) {
		select {
		case accepted <- struct{}{}:
		default:
		}
		<-release
	})
	// A machine too busy to deliver the request within one wait gets a longer
	// one; every wait must end by itself, well short of the default.
	for wait := 50 * time.Millisecond; wait < google.DefaultTokenWait/4; wait *= 2 {
		client := r.with(wait)
		result := make(chan error, 1)
		go func() { result <- client.Check(context.Background(), account, google.CalendarScope) }()
		select {
		case err := <-result:
			requireKind(t, err, google.ErrUnavailable)
		case <-time.After(google.DefaultTokenWait * 3 / 4):
			t.Fatal("still waiting for connections")
		}
		select {
		case <-accepted:
			return
		default:
		}
	}
	t.Error("connections never got the request")
}

// TestCheckDefaultWait holds the dial, in a bubble whose clock is not the
// machine's, so the ten seconds are exact and pass at once.
func TestCheckDefaultWait(t *testing.T) {
	// R-MFGL-B2OJ
	writer, _ := newWriter(t, fixedNow)
	socket := filepath.Join(shortDir(t), "none.sock")
	synctest.Test(t, func(t *testing.T) {
		client := google.New(google.Config{Connections: connectionsAt(socket, writer), Telemetry: writer})
		release := make(chan struct{})
		defer close(release)
		ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
			ConnectStart: func(string, string) { <-release },
		})
		began := time.Now()
		requireKind(t, client.Check(ctx, account, google.CalendarScope), google.ErrUnavailable)
		if waited := time.Since(began); waited != google.DefaultTokenWait {
			t.Errorf("waited %v, want %v", waited, google.DefaultTokenWait)
		}
	})
}

func TestMethodsCheckFirst(t *testing.T) {
	// R-IDH7-NJIW
	for _, m := range methods() {
		t.Run(m.operation, func(t *testing.T) {
			r := newRig(t, m.ok)
			requireKind(t, m.run(asOther(), r.client, google.Account{Email: account.Email}), google.ErrBroken)
			for _, c := range refusals {
				r.connections.respond(c.status, c.body)
				requireKind(t, m.run(asOther(), r.client, account), c.want)
			}
			wrong := google.MailScope
			if m.scope == google.MailScope {
				wrong = google.CalendarScope
			}
			r.connections.grant(wrong)
			requireKind(t, m.run(asOther(), r.client, account), google.ErrBroken)
			if n := len(r.google.seen()); n != 0 {
				t.Fatalf("%d requests to Google without a usable token", n)
			}

			before := len(r.connections.seen())
			r.connections.grant(m.scope)
			if err := m.run(asOther(), r.client, account); err != nil {
				t.Fatal(err)
			}
			asked := r.connections.seen()[before:]
			if len(asked) != 1 || asked[0].header.Get("X-User-Id") != account.UserID || asked[0].header.Get("X-User-Email") != account.Email {
				t.Errorf("connections was asked %+v", asked)
			}
			if got := onlyRequest(t, r.google).header.Values("Authorization"); len(got) != 1 || got[0] != "Bearer "+accessToken {
				t.Errorf("Authorization %q", got)
			}
		})
	}
}

func TestSilentConnectionsHoldsUpNoMethod(t *testing.T) {
	// R-IDH7-NJIW
	r := newRig(t)
	release := make(chan struct{})
	defer close(release)
	r.connections.use(func(http.ResponseWriter, *http.Request) { <-release })
	client := r.with(20 * time.Millisecond)
	for _, m := range methods() {
		requireKind(t, m.run(context.Background(), client, account), google.ErrUnavailable)
	}
	if n := len(r.google.seen()); n != 0 {
		t.Errorf("%d requests to Google", n)
	}
}

func TestStatusesNotNamed(t *testing.T) {
	// R-IEP4-1B9L
	kinds := map[int]error{
		400: google.ErrRefused, 401: google.ErrBroken, 402: google.ErrRefused, 403: google.ErrBroken, 404: google.ErrRefused,
		408: google.ErrUnavailable, 409: google.ErrRefused, 410: google.ErrRefused, 412: google.ErrRefused, 429: google.ErrUnavailable, 499: google.ErrRefused,
		201: google.ErrUnavailable, 204: google.ErrUnavailable, 302: google.ErrUnavailable, 307: google.ErrUnavailable, 500: google.ErrUnavailable, 503: google.ErrUnavailable, 599: google.ErrUnavailable,
	}
	named := map[string][]int{
		"events.get":    {404, 410},
		"events.insert": {409},
		"events.delete": {201, 204, 404, 410},
	}
	for _, m := range methods() {
		for status, want := range kinds {
			skip := false
			for _, s := range named[m.operation] {
				skip = skip || s == status
			}
			if skip {
				continue
			}
			t.Run(fmt.Sprintf("%s %d", m.operation, status), func(t *testing.T) {
				refusal := answer(status, echo())
				refusal.header = http.Header{"Location": {google.CalendarURL + "/elsewhere"}}
				r := newRig(t, refusal, m.ok)
				requireKind(t, m.run(context.Background(), r.client, account), want)
				onlyRequest(t, r.google)
			})
		}
	}
}

// echo is an answer that quotes everything the request held.
func echo() string {
	return strings.Join([]string{quoted, accessToken, call.ID, call.Summary, call.Description, call.Location, call.GuestName, call.GuestEmail, string(rawMail)}, "\n")
}

// broken gives what it holds and then fails.
type broken struct{ io.Reader }

func (b broken) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if errors.Is(err, io.EOF) {
		err = errors.New("lost: " + echo())
	}
	return n, err
}

func TestNoAnswer(t *testing.T) {
	// R-IEP4-1B9L
	for _, m := range methods() {
		r := newRig(t, reply{err: errors.New("lost: " + echo())})
		requireKind(t, m.run(context.Background(), r.client, account), google.ErrUnavailable)
	}
}

// endless is a body with no end: reading it whole would never return.
type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestUnreadableAnswers(t *testing.T) {
	// R-IEP4-1B9L
	common := map[string]func() io.Reader{
		"text":      func() io.Reader { return strings.NewReader(echo()) },
		"empty":     func() io.Reader { return strings.NewReader("") },
		"null":      func() io.Reader { return strings.NewReader("null") },
		"array":     func() io.Reader { return strings.NewReader(`["` + quoted + `"]`) },
		"truncated": func() io.Reader { return strings.NewReader(`{"status":"confirmed","items":[`) },
		"lost":      func() io.Reader { return broken{strings.NewReader(`{"status":"confirmed","items":[]}`)} },
		"endless":   func() io.Reader { return endless{} },
	}
	list := map[string]func() io.Reader{}
	for name, item := range map[string]string{
		"no times":  `{"id":"a"}`,
		"no end":    `{"id":"a","start":{"dateTime":"2027-01-05T15:00:00Z"}}`,
		"no start":  `{"id":"a","end":{"date":"2027-01-06"}}`,
		"bad time":  `{"id":"a","start":{"dateTime":"` + quoted + `"},"end":{"dateTime":"2027-01-05T15:00:00Z"}}`,
		"bad date":  `{"id":"a","start":{"date":"2027-01-05"},"end":{"date":"` + quoted + `"}}`,
		"wrong day": `{"id":"a","start":{"date":"2027-02-30"},"end":{"date":"2027-03-01"}}`,
	} {
		list[name] = func() io.Reader { return strings.NewReader(`{"items":[` + item + `]}`) }
	}
	for _, m := range methods()[:2] {
		bodies := []map[string]func() io.Reader{common}
		if m.operation == "events.list" {
			bodies = append(bodies, list)
		}
		for _, set := range bodies {
			for name, body := range set {
				t.Run(m.operation+" "+name, func(t *testing.T) {
					r := newRig(t, reply{status: 200, body: body()})
					requireKind(t, m.run(context.Background(), r.client, account), google.ErrUnavailable)
				})
			}
		}
	}
}

func TestEveryRequestIsRecorded(t *testing.T) {
	// R-IOGB-3H75
	clocks := map[string]func() func() time.Time{
		"forward": func() func() time.Time { return stepping(time.Millisecond) },
		"back":    func() func() time.Time { return stepping(-time.Millisecond) },
	}
	for name, clock := range clocks {
		for _, m := range methods() {
			t.Run(name+" "+m.operation, func(t *testing.T) {
				r := newRigAt(t, clock(), m.ok, answer(503, quoted), reply{err: errors.New("lost")})
				if err := m.run(asOther(), r.client, account); err != nil {
					t.Fatal(err)
				}
				for range 2 {
					requireKind(t, m.run(asOther(), r.client, account), google.ErrUnavailable)
				}
				r.connections.respond(503, `{"error":"unavailable"}`)
				requireKind(t, m.run(asOther(), r.client, account), google.ErrUnavailable)
				requireCalled(t, r.called(t), m.operation, int64(m.ok.status), 503, 0)
			})
		}
	}
	t.Run("unreadable redirect", func(t *testing.T) {
		for _, m := range methods() {
			redirect := answer(302, quoted)
			redirect.header = http.Header{"Location": {"http://[bad"}}
			r := newRig(t, redirect)
			requireKind(t, m.run(context.Background(), r.client, account), google.ErrUnavailable)
			requireCalled(t, r.called(t), m.operation, 302)
		}
	})
	t.Run("each page", func(t *testing.T) {
		r := newRig(t, answer(200, `{"nextPageToken":"two"}`), answer(200, `{}`))
		if err := methods()[0].run(context.Background(), r.client, account); err != nil {
			t.Fatal(err)
		}
		requireCalled(t, r.called(t), "events.list", 200, 200)
	})
	t.Run("check", func(t *testing.T) {
		r := newRig(t)
		if err := r.client.Check(context.Background(), account, google.MailScope); err != nil {
			t.Fatal(err)
		}
		requireCalled(t, r.called(t), "")
	})
}

// requireCalled checks one event for each status, in order, holding exactly
// the three attributes.
func requireCalled(t *testing.T, events []telemetry.Attrs, operation string, statuses ...int64) {
	t.Helper()
	if len(events) != len(statuses) {
		t.Fatalf("%d events, want %d: %v", len(events), len(statuses), events)
	}
	for i, status := range statuses {
		attrs := events[i]
		if len(attrs) != 3 || attrs["operation"] != operation || attrs["status"] != status {
			t.Errorf("event %d is %v, want operation %s and status %d", i, attrs, operation, status)
		}
		if took, ok := attrs["duration_us"].(int64); !ok || took < 0 {
			t.Errorf("event %d has duration %v", i, attrs["duration_us"])
		}
	}
}
