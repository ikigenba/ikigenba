package google_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

func TestConstants(t *testing.T) {
	// R-Z8I0-V4K3
	const calendarURL, gmailURL, accessURL, calendarScope, mailScope string = google.CalendarURL, google.GmailURL, google.AccessURL, google.CalendarScope, google.MailScope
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
}

func TestDeclarations(t *testing.T) {
	// R-HW8B-IE2D
	kinds := []error{google.ErrUnavailable, google.ErrRefused, google.ErrNoLink, google.ErrMaybeSent}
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
	var _ error = &google.DeniedError{}
	for _, c := range []struct {
		value any
		want  []string
	}{
		{google.DeniedError{}, []string{"Operation string", "Status int", "Code string", "Description string"}},
		{google.Key{}, []string{"Email string", "ID string", "Private *rsa.PrivateKey"}},
		{google.Config{}, []string{
			"HTTP *http.Client", "Key google.Key", "Account string", "Telemetry *telemetry.Writer",
			"Now func() time.Time", "After func(time.Duration) <-chan time.Time",
		}},
		{google.Busy{}, []string{"ID string", "Start time.Time", "End time.Time"}},
		{google.Event{}, []string{"ID string", "Summary string", "Description string", "Start time.Time", "End time.Time"}},
	} {
		declared := reflect.TypeOf(c.value)
		var got []string
		for i := range declared.NumField() {
			got = append(got, declared.Field(i).Name+" "+declared.Field(i).Type.String())
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%v has the fields %q, want %q", declared, got, c.want)
		}
	}
	declared := struct {
		New func(google.Config) *google.Client
	}{google.New}
	if declared.New(newRig(t).config(&http.Client{})) == nil {
		t.Error("New returned nil")
	}
}

func TestMethods(*testing.T) {
	// R-HXG7-W5T2
	var _ interface {
		Busy(ctx context.Context, from, to time.Time, zone *time.Location) ([]google.Busy, error)
		Insert(ctx context.Context, e google.Event) (link string, err error)
		Put(ctx context.Context, e google.Event) error
		Delete(ctx context.Context, id string, tell bool) error
		Send(ctx context.Context, raw []byte) error
	} = (*google.Client)(nil)
}

// fault is how Calendar and Gmail say why they did not do it.
func fault(reason, message string) string {
	return object(map[string]any{"error": map[string]any{
		"errors": []any{map[string]any{"reason": reason, "message": message}}, "message": message,
	}}).body
}

// tokenFault is how the token endpoint says it.
func tokenFault(reason, message string) string {
	return object(map[string]any{"error": reason, "error_description": message}).body
}

func TestFailures(t *testing.T) {
	// R-HYO4-9XJR
	const tooMany = "rateLimitExceeded"
	kinds := map[int]error{
		400: google.ErrRefused, 401: errDenied, 404: google.ErrRefused, 409: google.ErrRefused, 410: google.ErrRefused, 499: google.ErrRefused,
		302: google.ErrUnavailable, 408: google.ErrUnavailable, 429: google.ErrUnavailable, 500: google.ErrUnavailable,
		502: google.ErrUnavailable, 503: google.ErrUnavailable, 504: google.ErrUnavailable,
	}
	// These say that an event is gone already or an id is on the calendar already.
	noFailure := map[string][]int{"events.delete": {404, 410}, "events.insert": {409}}
	reasons := map[string]error{
		tooMany: google.ErrUnavailable, "userRateLimitExceeded": google.ErrUnavailable,
		"quotaExceeded": google.ErrUnavailable, "dailyLimitExceeded": google.ErrUnavailable,
		"accessNotConfigured": errDenied, "": errDenied,
	}
	unusable := []reply{
		{err: errors.New("lost")}, answer(200, ""), answer(200, "no JSON"), answer(200, "[]"), answer(200, `{"items":[`),
		{status: 200, body: `{"access_token":"` + accessToken + `","expires_in":3600,"items":[]}`, cut: true},
	}
	for _, q := range requests() {
		check := func(name string, given reply, want error) {
			t.Run(q.name+" "+name, func(t *testing.T) {
				requireKind(t, q.run(newRig(t, append(slices.Clone(q.before), given)...)), want)
			})
		}
		for status, want := range kinds {
			if !slices.Contains(noFailure[q.operation], status) {
				check(strconv.Itoa(status), answer(status, fault(tooMany, "")), want)
			}
		}
		for reason, want := range reasons {
			check("403 "+reason, answer(403, fault(reason, "")), want)
		}
		check("no answer", unusable[0], google.ErrUnavailable)
		if q.operation == "events.delete" || q.operation == "messages.send" {
			continue // their answer is the status alone
		}
		for _, given := range unusable[1:] {
			check("unusable "+given.body, given, google.ErrUnavailable)
		}
		for _, body := range q.unusable {
			check("unusable "+body, answer(200, body), google.ErrUnavailable)
		}
	}
	for _, q := range requests() {
		check := func(name string, given reply, want error) {
			t.Run("token for "+q.name+" "+name, func(t *testing.T) {
				r := newRig(t)
				r.google.grants = []reply{given}
				requireKind(t, q.run(r), want)
			})
		}
		for _, status := range []int{400, 401, 403, 404, 499} {
			check(strconv.Itoa(status), answer(status, tokenFault(tooMany, "")), errDenied)
		}
		for _, status := range []int{302, 408, 429, 500, 503} {
			check(strconv.Itoa(status), answer(status, tokenFault(tooMany, "")), google.ErrUnavailable)
		}
		for _, given := range append(unusable, answer(200, `{}`)) {
			check("unusable "+given.body, given, google.ErrUnavailable)
		}
	}
}

func TestDenied(t *testing.T) {
	// R-ZL96-UZZU
	equal := func(want string) func(string) bool { return func(got string) bool { return got == want } }
	const long = 5000
	for name, c := range map[string]struct {
		said func(secret string) string
		good func(shown string) bool
	}{
		"plain": {func(string) string { return "Not allowed, by <policy>." }, equal("Not allowed, by <policy>.")},
		"lines": {func(string) string { return "one\r\n\ntwo" }, func(got string) bool {
			return !strings.ContainsAny(got, "\r\n") && slices.Equal(strings.Fields(got), []string{"one", "two"})
		}},
		"long":           {func(string) string { return strings.Repeat("a", long) }, func(got string) bool { return got != "" && len(got) < long }},
		"secret":         {func(s string) string { return "bad '" + s + "', " + s + " sent" }, equal("bad [secret] [secret] sent")},
		"half a secret":  {func(s string) string { return "bad " + s[:len(s)/2] + "... sent" }, equal("bad [secret] sent")},
		"the other half": {func(s string) string { return "bad " + s[len(s)/2:] + " sent" }, equal("bad [secret] sent")},
	} {
		check := func(t *testing.T, err error, operation string, status int) {
			t.Helper()
			var denied *google.DeniedError
			if !errors.As(err, &denied) {
				t.Fatalf("error %v", err)
			}
			if denied.Operation != operation || denied.Status != status || !c.good(denied.Code) || !c.good(denied.Description) {
				t.Errorf("%+v, want %s and %d", *denied, operation, status)
			}
		}
		t.Run(name, func(t *testing.T) {
			for _, q := range requests() {
				for _, status := range []int{401, 403} {
					refusal := reply{status: status, quote: func(secret string) string { return fault(c.said(secret), c.said(secret)) }}
					check(t, q.run(newRig(t, append(slices.Clone(q.before), refusal)...)), q.operation, status)
				}
			}
			r := newRig(t)
			r.google.grants = []reply{{status: 400, quote: func(secret string) string { return tokenFault(c.said(secret), c.said(secret)) }}}
			check(t, r.send(), "token", 400)
		})
	}
}

func requireObject(t *testing.T, body []byte, want map[string]any) {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Errorf("sent %v, want %v", got, want)
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s is %v, want %v", name, got[name], value)
		}
	}
}
