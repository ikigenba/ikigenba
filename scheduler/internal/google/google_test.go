package google_test

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

func TestConstants(t *testing.T) {
	// R-56LI-XJ06
	const (
		calendarURL, gmailURL, accessURL, calendarScope, mailScope string        = google.CalendarURL, google.GmailURL, google.AccessURL, google.CalendarScope, google.MailScope
		skew, lead                                                 time.Duration = google.Skew, google.Lead
		pages, page, other, code, description                      int           = google.MaxPages, google.MaxPage, google.MaxAnswer, google.MaxCode, google.MaxDescription
	)
	for _, c := range []struct{ got, want string }{
		{calendarURL, "https://www.googleapis.com/calendar/v3"},
		{gmailURL, "https://gmail.googleapis.com/gmail/v1"},
		{accessURL, "https://oauth2.googleapis.com/token"},
		{calendarScope, "https://www.googleapis.com/auth/calendar.events.owned"},
		{mailScope, "https://www.googleapis.com/auth/gmail.send"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	if skew != time.Minute || lead != 5*time.Minute {
		t.Errorf("times are %v and %v", skew, lead)
	}
	if pages != 10 || page != 4194304 || other != 1048576 || code != 64 || description != 300 {
		t.Errorf("limits are %d, %d, %d, %d, %d", pages, page, other, code, description)
	}
}

func TestLinkConstants(t *testing.T) {
	// R-356Y-42DJ
	const (
		wait, within time.Duration = google.LinkWait, google.LinkWithin
		looks, makes int           = google.MaxLooks, google.MaxMakes
	)
	if wait != time.Second || within != 15*time.Second || looks != 5 || makes != 2 {
		t.Errorf("got %v, %v, %d, %d", wait, within, looks, makes)
	}
}

func TestDeclarations(t *testing.T) {
	// R-C8JH-OYZD
	kinds := []error{google.ErrUnavailable, google.ErrRefused, google.ErrNoLink, google.ErrGone, google.ErrMaybeSent}
	for i, kind := range kinds {
		if kind == nil {
			t.Fatalf("error %d is nil", i)
		}
		for j, other := range kinds {
			if i != j && errors.Is(kind, other) {
				t.Errorf("%v is %v", kind, other)
			}
		}
	}
	var denied error = &google.DeniedError{}
	if denied.Error() == "" {
		t.Error("no text")
	}
	// The conversions compile only for exactly these fields in this order.
	_ = struct {
		Operation         string
		Status            int
		Code, Description string
	}(google.DeniedError{})
	_ = struct {
		Email, ID string
		Private   *rsa.PrivateKey
	}(google.Key{})
	_ = struct {
		HTTP      *http.Client
		Key       google.Key
		Account   string
		Telemetry *telemetry.Writer
		Now       func() time.Time
		After     func(d time.Duration) <-chan time.Time
	}(google.Config{})
	_ = struct {
		ID         string
		Start, End time.Time
	}(google.Busy{})
	_ = struct {
		ID, Summary, Description string
		Start, End               time.Time
	}(google.Event{})
	declared := struct {
		New func(google.Config) *google.Client
	}{google.New}
	if declared.New(newRig(t).config(&http.Client{})) == nil {
		t.Error("New returned nil")
	}
}

func TestMethods(t *testing.T) {
	// R-6BU5-TM9V
	var client interface {
		Busy(ctx context.Context, from, to time.Time, zone *time.Location) ([]google.Busy, error)
		Stands(ctx context.Context, id string, zone *time.Location) (start time.Time, stands bool, err error)
		Insert(ctx context.Context, e google.Event) (link string, err error)
		Delete(ctx context.Context, id string, tell bool) error
		Send(ctx context.Context, raw []byte) error
	} = newRig(t, answer(200, `{}`)).client
	if err := client.Send(context.Background(), rawMail); err != nil {
		t.Fatal(err)
	}
}

func TestStatusesNotNamed(t *testing.T) {
	// R-5GCP-ZOXQ R-5HKM-DGOF R-3CIC-EOTP
	kinds := map[int]error{
		400: google.ErrRefused, 401: errDenied, 402: google.ErrRefused, 403: errDenied, 404: google.ErrRefused,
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
				r := newRig(t, refusal, m.ok())
				requireKind(t, m.run(r.client), want)
				onlyRequest(t, r.google)
			})
		}
	}
}

func TestTokenStatuses(t *testing.T) {
	// R-5GCP-ZOXQ R-5HKM-DGOF
	kinds := map[int]error{
		400: errDenied, 401: errDenied, 403: errDenied, 404: errDenied, 409: errDenied, 499: errDenied,
		408: google.ErrUnavailable, 429: google.ErrUnavailable,
		201: google.ErrUnavailable, 302: google.ErrUnavailable, 307: google.ErrUnavailable, 500: google.ErrUnavailable, 503: google.ErrUnavailable,
	}
	for status, want := range kinds {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := newRig(t)
			r.google.grants = []reply{{status: status, quote: func(s seen) string {
				return `{"error":"rateLimitExceeded","error_description":` + quote(quoted+" "+s.secret()) + `}`
			}}}
			err := methods()[0].run(r.client)
			requireKind(t, err, want)
			requireSilent(t, err, strings.Split(r.google.asked()[0].secret(), ".")...)
			requireSilent(t, err, "rateLimitExceeded", keyEmail, keyID, account)
		})
	}
}

func TestForbiddenByReason(t *testing.T) {
	// R-5GCP-ZOXQ
	first := func(reason string) string {
		return `{"error":{"errors":[{"reason":"` + reason + `"},{"reason":"other"}],"status":"OTHER"}}`
	}
	bodies := map[string]error{
		first("rateLimitExceeded"):     google.ErrUnavailable,
		first("userRateLimitExceeded"): google.ErrUnavailable,
		first("quotaExceeded"):         google.ErrUnavailable,
		first("dailyLimitExceeded"):    google.ErrUnavailable,
		first("accessNotConfigured"):   errDenied,
		first("ratelimitexceeded"):     errDenied,
		// Only the first counts, and the status only when there is none.
		`{"error":{"errors":[{"reason":"other"},{"reason":"quotaExceeded"}]}}`:                       errDenied,
		`{"error":{"errors":[{"reason":"other"}],"status":"quotaExceeded"}}`:                         errDenied,
		`{"error":{"errors":[],"status":"quotaExceeded"}}`:                                           google.ErrUnavailable,
		`{"error":{"status":"quotaExceeded"}}`:                                                       google.ErrUnavailable,
		`{"error":{"status":"PERMISSION_DENIED"}}`:                                                   errDenied,
		first("quotaExceeded") + strings.Repeat(" ", google.MaxAnswer-len(first("quotaExceeded"))):   google.ErrUnavailable,
		first("quotaExceeded") + strings.Repeat(" ", google.MaxAnswer-len(first("quotaExceeded"))+1): errDenied,
	}
	for _, m := range methods() {
		for body, want := range bodies {
			requireKind(t, m.run(newRig(t, answer(403, body)).client), want)
		}
		// The four are the reasons of a 403 alone.
		requireKind(t, m.run(newRig(t, answer(401, first("quotaExceeded"))).client), errDenied)
	}
}

// echo is an answer that quotes everything the request held.
func echo() string {
	return strings.Join([]string{quoted, accessToken, call.ID, call.Summary, call.Description, meetURL, string(rawMail)}, "\n")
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
	// R-5GCP-ZOXQ R-5HKM-DGOF
	for _, m := range methods() {
		r := newRig(t, reply{err: errors.New("lost: " + echo())})
		requireKind(t, m.run(r.client), google.ErrUnavailable)

		r = newRig(t)
		r.google.grants = []reply{{err: errors.New("lost: " + echo())}}
		requireKind(t, m.run(r.client), google.ErrUnavailable)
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

// unreadable are bodies that are no JSON object.
func unreadable() map[string]io.Reader {
	return map[string]io.Reader{
		"text":      strings.NewReader(echo()),
		"empty":     strings.NewReader(""),
		"null":      strings.NewReader("null"),
		"array":     strings.NewReader(`["` + quoted + `"]`),
		"truncated": strings.NewReader(`{"access_token":"` + accessToken + `","expires_in":3600,"items":[`),
		"two":       strings.NewReader(`{"access_token":"` + accessToken + `","expires_in":3600}{}`),
		"lost":      broken{strings.NewReader(`{"access_token":"` + accessToken + `","expires_in":3600,"items":[]}`)},
		"endless":   endless{},
	}
}

func TestUnreadableAnswers(t *testing.T) {
	// R-5GCP-ZOXQ R-5HKM-DGOF
	for _, m := range methods()[:3] {
		for name, body := range unreadable() {
			t.Run(m.operation+" "+name, func(t *testing.T) {
				r := newRig(t, reply{status: 200, body: body})
				requireKind(t, m.run(r.client), google.ErrUnavailable)
			})
		}
	}
	for name, item := range map[string]string{
		"no times":  `{"id":"a"}`,
		"no end":    `{"id":"a","start":{"dateTime":"2027-01-05T15:00:00Z"}}`,
		"no start":  `{"id":"a","end":{"date":"2027-01-06"}}`,
		"bad time":  `{"id":"a","start":{"dateTime":"` + quoted + `"},"end":{"dateTime":"2027-01-05T15:00:00Z"}}`,
		"bad date":  `{"id":"a","start":{"date":"2027-01-05"},"end":{"date":"` + quoted + `"}}`,
		"wrong day": `{"id":"a","start":{"date":"2027-02-30"},"end":{"date":"2027-03-01"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, answer(200, `{"items":[`+item+`]}`))
			requireKind(t, methods()[0].run(r.client), google.ErrUnavailable)
		})
	}
}

func TestDenied(t *testing.T) {
	// R-5ISI-R8F4
	long := strings.Repeat("é", 400)
	for _, c := range []struct {
		name, code, description string // as Google writes them
		wantCode, wantText      string
	}{
		{"plain", `"access_denied"`, `"Not allowed, by <policy>."`, "access_denied", "Not allowed, by <policy>."},
		{"space and controls", `" a\t\n b\u0000\u0085c "`, `"\u00a0one\r\n\r\ntwo\u007f three\u2028"`, "a b c", "one two three"},
		{"invalid UTF-8", "\"inv\xffalid\"", "\"t\xc3wo \xf0\x9f words\"", "invalid", "two words"},
		{"long", `"` + long + `"`, `"` + long + `"`, strings.Repeat("é", google.MaxCode), strings.Repeat("é", google.MaxDescription)},
		{"not strings", `7`, `{"a":"b"}`, "", ""},
		{"null", `null`, `null`, "", ""},
	} {
		check := func(t *testing.T, err error, operation string, status int) {
			t.Helper()
			var denied *google.DeniedError
			want := google.DeniedError{Operation: operation, Status: status, Code: c.wantCode, Description: c.wantText}
			if !errors.As(err, &denied) || *denied != want {
				t.Errorf("%s: %#v, want %#v", operation, err, want)
			}
		}
		t.Run(c.name, func(t *testing.T) {
			for _, m := range methods() {
				r := newRig(t)
				r.google.grants = []reply{answer(400, `{"error":`+c.code+`,"error_description":`+c.description+`}`)}
				check(t, m.run(r.client), "token", 400)

				for _, body := range []string{
					`{"error":{"errors":[{"reason":` + c.code + `}],"status":"OTHER","message":` + c.description + `}}`,
					`{"error":{"errors":[],"status":` + c.code + `,"message":` + c.description + `}}`,
					`{"error":{"status":` + c.code + `,"message":` + c.description + `}}`,
				} {
					for _, status := range []int{401, 403} {
						check(t, m.run(newRig(t, answer(status, body)).client), m.operation, status)
					}
				}
			}
		})
	}
}

func TestDeniedWithNothingToRead(t *testing.T) {
	// R-5ISI-R8F4
	require := func(t *testing.T, err error, operation string) {
		t.Helper()
		var denied *google.DeniedError
		if !errors.As(err, &denied) || *denied != (google.DeniedError{Operation: operation, Status: 401}) {
			t.Errorf("%#v", err)
		}
	}
	first := `{"error":"code","error_description":"text"}`
	other := `{"error":{"errors":[{"reason":"code"}],"message":"text"}}`
	tooLong := func(body string) string { return body + strings.Repeat(" ", google.MaxAnswer+1-len(body)) }
	send := methods()[4]
	for _, bodies := range [][2]string{{`{}`, `{}`}, {tooLong(first), tooLong(other)}, {first + "{}", other + "{}"}, {`[]`, `[]`}, {`null`, `null`}, {``, ``}} {
		r := newRig(t)
		r.google.grants = []reply{answer(401, bodies[0])}
		require(t, send.run(r.client), "token")
		require(t, send.run(newRig(t, answer(401, bodies[1])).client), send.operation)
	}
	for name := range unreadable() {
		r := newRig(t)
		r.google.grants = []reply{{status: 401, body: unreadable()[name]}}
		require(t, send.run(r.client), "token")
		require(t, send.run(newRig(t, reply{status: 401, body: unreadable()[name]}).client), send.operation)
	}
}

func TestDeniedHidesWhatWasSent(t *testing.T) {
	// R-5ISI-R8F4
	for _, c := range []struct {
		name string
		said func(secret string) string
		want func(secret string) string
	}{
		{"whole", func(s string) string { return "bad " + s + " sent" }, func(string) string { return "bad [secret] sent" }},
		{"inside a word", func(s string) string { return "bad '" + s + "', sent" }, func(string) string { return "bad [secret] sent" }},
		{"twenty bytes", func(s string) string { return "bad x" + s[5:25] + "y" }, func(string) string { return "bad [secret]" }},
		{"the last twenty", func(s string) string { return s[len(s)-20:] }, func(string) string { return "[secret]" }},
		{"nineteen bytes", func(s string) string { return "bad x" + s[5:24] + "!" }, func(s string) string { return "bad x" + s[5:24] + "!" }},
		{"broken by invalid UTF-8", func(s string) string { return "bad " + s[:15] + "\xff" + s[15:30] }, func(string) string { return "bad [secret]" }},
		{"where the text is cut", func(s string) string { return strings.Repeat("a", 294) + " " + s }, func(string) string { return strings.Repeat("a", 294) + " [secr" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			require := func(err error, sent seen) {
				t.Helper()
				var denied *google.DeniedError
				if !errors.As(err, &denied) {
					t.Fatal(err)
				}
				want := c.want(sent.secret())
				if denied.Description != want || denied.Code != want[:min(len(want), google.MaxCode)] {
					t.Errorf("%+v, want %q", *denied, want)
				}
				requireSilent(t, err, sent.secret())
			}
			r := newRig(t)
			r.google.grants = []reply{{status: 400, quote: func(s seen) string {
				said := quote(c.said(s.secret()))
				return `{"error":` + said + `,"error_description":` + said + `}`
			}}}
			err := methods()[0].run(r.client)
			require(err, r.google.asked()[0])

			for _, m := range methods() {
				r := newRig(t, reply{status: 401, quote: func(s seen) string {
					said := quote(c.said(s.secret()))
					return `{"error":{"errors":[{"reason":` + said + `}],"message":` + said + `}}`
				}})
				err := m.run(r.client)
				require(err, onlyRequest(t, r.google))
			}
		})
	}
	// A token shorter than twenty bytes is hidden whole.
	r := newRig(t, answer(401, `{"error":{"status":"xabcx","message":"abc, ab"}}`))
	r.google.grants = []reply{grant("abc", "3600")}
	var denied *google.DeniedError
	if err := methods()[0].run(r.client); !errors.As(err, &denied) || denied.Code != "[secret]" || denied.Description != "[secret] ab" {
		t.Errorf("%#v", err)
	}
}

func TestEveryRequestIsRecorded(t *testing.T) {
	// R-3X8M-WSFI
	type event struct {
		operation string
		status    int64
	}
	require := func(t *testing.T, r *rig, want ...event) {
		t.Helper()
		events := r.called(t)
		if len(events) != len(want) {
			t.Fatalf("%d events, want %d: %v", len(events), len(want), events)
		}
		for i, attrs := range events {
			if len(attrs) != 3 || attrs["operation"] != want[i].operation || attrs["status"] != want[i].status {
				t.Errorf("event %d is %v, want %v", i, attrs, want[i])
			}
			if took, ok := attrs["duration_us"].(int64); !ok || took < 0 {
				t.Errorf("event %d has duration %v", i, attrs["duration_us"])
			}
		}
	}
	for name, step := range map[string]time.Duration{"forward": time.Millisecond, "back": -time.Millisecond} {
		for _, m := range methods() {
			t.Run(name+" "+m.operation, func(t *testing.T) {
				r := newRigAt(t, stepping(step), m.ok(), answer(503, quoted), reply{err: errors.New("lost")}, answer(401, quoted))
				r.google.grants = []reply{{err: errors.New("lost")}, answer(400, quoted)}
				for range 2 {
					if m.run(r.client) == nil {
						t.Fatal("no error without a token")
					}
				}
				if err := m.run(r.client); err != nil {
					t.Fatal(err)
				}
				for range 3 {
					if m.run(r.client) == nil {
						t.Fatal("no error")
					}
				}
				require(t, r, event{"token", 0}, event{"token", 400}, event{"token", 200},
					event{m.operation, int64(m.status)}, event{m.operation, 503}, event{m.operation, 0}, event{m.operation, 401})
			})
		}
	}
	t.Run("unreadable redirect", func(t *testing.T) {
		redirect := func() reply {
			return reply{status: 302, body: strings.NewReader(quoted), header: http.Header{"Location": {"http://[bad"}}}
		}
		for _, m := range methods() {
			r := newRig(t, redirect())
			requireKind(t, m.run(r.client), google.ErrUnavailable)
			require(t, r, event{"token", 200}, event{m.operation, 302})

			r = newRig(t)
			r.google.grants = []reply{redirect()}
			requireKind(t, m.run(r.client), google.ErrUnavailable)
			require(t, r, event{"token", 302})
		}
	})
	t.Run("each page", func(t *testing.T) {
		r := newRig(t, answer(200, `{"nextPageToken":"two"}`), answer(200, `{}`))
		if err := methods()[0].run(r.client); err != nil {
			t.Fatal(err)
		}
		require(t, r, event{"token", 200}, event{"events.list", 200}, event{"events.list", 200})
	})
	t.Run("each step to a link", func(t *testing.T) {
		r := newRig(t, answer(409, quoted), answer(200, `{}`), answer(200, `{"conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}}`),
			answer(200, `{}`), answer(503, quoted), answer(409, quoted), answer(200, `{}`), reply{err: errors.New("lost")})
		for range 2 {
			if methods()[2].run(r.client) == nil {
				t.Fatal("no error")
			}
		}
		require(t, r, event{"token", 200}, event{"events.insert", 409}, event{"events.get", 200}, event{"events.patch", 200},
			event{"events.get", 200}, event{"events.patch", 503}, event{"events.insert", 409}, event{"events.get", 200}, event{"events.patch", 0})
	})
}
