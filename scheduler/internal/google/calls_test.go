package google_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

// stepping is a clock that moves by step each time it is read.
func stepping(step time.Duration) func() time.Time {
	var mu sync.Mutex
	now := fixedNow()
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(step)
		return now
	}
}

func chicago(t *testing.T) *time.Location {
	t.Helper()
	zone, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	return zone
}

func TestBusyRequests(t *testing.T) {
	// R-IFX0-F30A
	r := newRig(t,
		answer(200, `{"nextPageToken":"page & two","items":[{"id":"a","start":{"dateTime":"2027-01-05T15:00:00Z"},"end":{"dateTime":"2027-01-05T16:00:00Z"}}]}`),
		answer(200, `{"nextPageToken":"three"}`),
		answer(200, `{"items":[{"id":"b","start":{"dateTime":"2027-01-06T15:00:00Z"},"end":{"dateTime":"2027-01-06T16:00:00Z"}}]}`),
	)
	from := time.Date(2027, 1, 5, 9, 0, 0, 0, chicago(t))
	to := from.Add(21 * 24 * time.Hour)
	busy, err := r.client.Busy(context.Background(), from, to, chicago(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(busy) != 2 || busy[0].ID != "a" || busy[1].ID != "b" {
		t.Errorf("busy %v, want both pages' events", busy)
	}
	requests := r.google.seen()
	if len(requests) != 3 {
		t.Fatalf("%d requests, want 3", len(requests))
	}
	for i, page := range []string{"", "page & two", "three"} {
		base, query, _ := strings.Cut(requests[i].url, "?")
		if requests[i].method != http.MethodGet || base != google.CalendarURL+"/calendars/primary/events" {
			t.Errorf("request %d is %s %s", i, requests[i].method, base)
		}
		values, err := url.ParseQuery(query)
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]time.Time{"timeMin": from, "timeMax": to} {
			if got, err := time.Parse(time.RFC3339, values.Get(name)); err != nil || !got.Equal(want) {
				t.Errorf("request %d has %s %q, want %v", i, name, values.Get(name), want)
			}
		}
		requireFields(t, values.Get("fields"))
		want := url.Values{
			"singleEvents": {"true"}, "maxResults": {"250"}, "maxAttendees": {"1"},
			"timeMin": values["timeMin"], "timeMax": values["timeMax"], "fields": values["fields"],
		}
		if page != "" {
			want.Set("pageToken", page)
		}
		if !reflect.DeepEqual(values, want) {
			t.Errorf("request %d asks %v, want %v", i, values, want)
		}
	}
}

// requireFields checks what a partial answer is asked for, in any order.
func requireFields(t *testing.T, fields string) {
	t.Helper()
	before, rest, found := strings.Cut(fields, "items(")
	inside, after, closed := strings.Cut(rest, ")")
	if !found || !closed || strings.Trim(before+after, ",") != "nextPageToken" {
		t.Fatalf("fields %q", fields)
	}
	got := strings.Split(inside, ",")
	slices.Sort(got)
	if want := []string{"attendees", "end", "id", "start", "status", "transparency"}; !slices.Equal(got, want) {
		t.Errorf("item fields %v, want %v", got, want)
	}
}

func TestBusyLimits(t *testing.T) {
	// R-IFX0-F30A
	ask := func(r *rig) error {
		busy, err := r.client.Busy(context.Background(), call.Start, call.End, time.UTC)
		if err != nil && busy != nil {
			t.Errorf("an error came with %v", busy)
		}
		return err
	}
	padded := func(size int) string {
		const body = `{"items":[]}`
		return body + strings.Repeat(" ", size-len(body))
	}
	if err := ask(newRig(t, answer(200, padded(google.MaxPage)))); err != nil {
		t.Errorf("a page of the most bytes: %v", err)
	}
	requireKind(t, ask(newRig(t, answer(200, padded(google.MaxPage+1)))), google.ErrUnavailable)

	pages := func(last string) []reply {
		var replies []reply
		for i := range google.MaxPages - 1 {
			replies = append(replies, answer(200, `{"nextPageToken":"after`+strconv.Itoa(i)+`"}`))
		}
		return append(replies, answer(200, last), answer(200, `{}`))
	}
	full := newRig(t, pages(`{}`)...)
	if err := ask(full); err != nil {
		t.Errorf("the most pages: %v", err)
	}
	over := newRig(t, pages(`{"nextPageToken":"more"}`)...)
	requireKind(t, ask(over), google.ErrUnavailable)
	for _, r := range []*rig{full, over} {
		if n := len(r.google.seen()); n != google.MaxPages {
			t.Errorf("%d pages asked for, want %d", n, google.MaxPages)
		}
	}
}

func TestBusyEvents(t *testing.T) {
	// R-IH4W-SUQZ
	const times = `"start":{"dateTime":"2027-01-05T09:00:00-06:00"},"end":{"dateTime":"2027-01-05T10:30:00-06:00"}`
	start, end := time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC), time.Date(2027, 1, 5, 16, 30, 0, 0, time.UTC)
	items := []string{
		`{"id":"plain","status":"confirmed",` + times + `}`,
		`{"id":"tentative","status":"tentative",` + times + `}`,
		`{"id":"opaque","status":"confirmed","transparency":"opaque",` + times + `}`,
		`{"id":"free","status":"confirmed","transparency":"transparent",` + times + `}`,
		`{"id":"cancelled","status":"cancelled",` + times + `}`,
		`{"id":"cancelled-bare","status":"cancelled"}`,
		`{"id":"declined","status":"confirmed","attendees":[{"self":true,"responseStatus":"declined"}],` + times + `}`,
		`{"id":"declined-second","status":"confirmed","attendees":[{"responseStatus":"accepted"},{"self":true,"responseStatus":"declined"}],` + times + `}`,
		`{"id":"guest-declined","status":"confirmed","attendees":[{"responseStatus":"declined"}],` + times + `}`,
		`{"id":"split","status":"confirmed","attendees":[{"self":true,"responseStatus":"accepted"},{"self":false,"responseStatus":"declined"}],` + times + `}`,
		`{"id":"unanswered","status":"confirmed","attendees":[{"self":true,"responseStatus":"needsAction"}],` + times + `}`,
		`{"id":"all-day","status":"confirmed","start":{"date":"2027-01-05"},"end":{"date":"2027-01-06"}}`,
		`{"id":"short-day","status":"confirmed","start":{"date":"2027-03-14"},"end":{"date":"2027-03-15"}}`,
	}
	r := newRig(t, answer(200, `{"items":[`+strings.Join(items, ",")+`]}`))
	got, err := r.client.Busy(context.Background(), start, end, chicago(t))
	if err != nil {
		t.Fatal(err)
	}
	want := []google.Busy{
		{ID: "plain", Start: start, End: end},
		{ID: "tentative", Start: start, End: end},
		{ID: "opaque", Start: start, End: end},
		{ID: "guest-declined", Start: start, End: end},
		{ID: "split", Start: start, End: end},
		{ID: "unanswered", Start: start, End: end},
		{ID: "all-day", Start: time.Date(2027, 1, 5, 6, 0, 0, 0, time.UTC), End: time.Date(2027, 1, 6, 6, 0, 0, 0, time.UTC)},
		{ID: "short-day", Start: time.Date(2027, 3, 14, 6, 0, 0, 0, time.UTC), End: time.Date(2027, 3, 15, 5, 0, 0, 0, time.UTC)},
	}
	if len(got) != len(want) {
		t.Fatalf("busy %v, want %v", got, want)
	}
	for i := range want {
		if got[i].ID != want[i].ID || !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) {
			t.Errorf("busy %d is %v, want %v", i, got[i], want[i])
		}
	}
}

func TestStands(t *testing.T) {
	// R-CYJZ-W6Z2
	const timed = `"start":{"dateTime":"2027-01-05T09:00:00-06:00"}`
	start := time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		reply  reply
		stands bool
		start  time.Time
	}{
		{answer(404, quoted), false, time.Time{}},
		{answer(410, quoted), false, time.Time{}},
		{answer(200, `{"status":"cancelled"}`), false, time.Time{}},
		{answer(200, `{"status":"cancelled",`+timed+`}`), false, time.Time{}},
		{answer(200, `{"status":"confirmed",`+timed+`}`), true, start},
		{answer(200, `{"status":"tentative",`+timed+`}`), true, start},
		{answer(200, `{`+timed+`}`), true, start},
		// Midnight in Chicago, in winter and in summer.
		{answer(200, `{"status":"confirmed","start":{"date":"2027-01-05"}}`), true, time.Date(2027, 1, 5, 6, 0, 0, 0, time.UTC)},
		{answer(200, `{"status":"confirmed","start":{"date":"2027-07-05"}}`), true, time.Date(2027, 7, 5, 5, 0, 0, 0, time.UTC)},
	} {
		r := newRig(t, c.reply)
		got, stands, err := r.client.Stands(context.Background(), eventID, chicago(t))
		if err != nil || stands != c.stands || stands && !got.Equal(c.start) {
			t.Errorf("status %d: %v, %t, %v, want %v, %t", c.reply.status, got, stands, err, c.start, c.stands)
		}
		request := onlyRequest(t, r.google)
		if request.method != http.MethodGet || request.url != google.CalendarURL+"/calendars/primary/events/"+eventID {
			t.Errorf("asked %s %s", request.method, request.url)
		}
	}
	for _, body := range []string{
		`{}`, `{"status":"confirmed"}`, `{"status":"confirmed","start":{}}`,
		`{"status":"confirmed","start":{"dateTime":"` + quoted + `"}}`, `{"status":"confirmed","start":{"date":"` + quoted + `"}}`,
	} {
		_, stands, err := newRig(t, answer(200, body)).client.Stands(context.Background(), eventID, chicago(t))
		requireKind(t, err, google.ErrUnavailable)
		if stands {
			t.Errorf("%s stands", body)
		}
	}
}

func TestInsert(t *testing.T) {
	// R-8VK7-73YR
	// Even an answer that shows a link gives none: nobody asked for one.
	r := newRig(t, answer(200, `{"hangoutLink":"`+meetURL+`"}`))
	event := call
	event.Start, event.End = call.Start.In(chicago(t)), call.End.In(chicago(t))
	event.Description += " <a> & \"b\"\nsecond line"
	if link, err := r.client.Insert(context.Background(), event); link != "" || err != nil {
		t.Fatalf("gave %q, %v", link, err)
	}
	want := map[string]any{
		"id": event.ID, "summary": event.Summary, "description": event.Description, "location": event.Location,
		"start": map[string]any{"dateTime": "2027-01-05T15:00:00Z"},
		"end":   map[string]any{"dateTime": "2027-01-05T16:00:00Z"},
	}
	request := onlyRequest(t, r.google)
	if request.method != http.MethodPost || request.url != google.CalendarURL+"/calendars/primary/events?sendUpdates=none" {
		t.Errorf("asked %s %s", request.method, request.url)
	}
	requireObject(t, request.body, want)
}

// insertAgain inserts an event Google already has and is then asked for, and
// returns what Insert does.
func insertAgain(t *testing.T, found reply) (link string, err error) {
	t.Helper()
	r := newRig(t, answer(409, quoted), found)
	link, err = r.client.Insert(context.Background(), call)
	requests := r.google.seen()
	if len(requests) != 2 {
		t.Fatalf("%d requests, want 2", len(requests))
	}
	if got := requests[1]; got.method != http.MethodGet || got.url != google.CalendarURL+"/calendars/primary/events/"+eventID || len(got.body) != 0 {
		t.Errorf("then asked %s %s %q", got.method, got.url, got.body)
	}
	return link, err
}

// conference is a conferenceData of a status and entry points, as Google
// spells them.
func conference(status, points string) string {
	return `"conferenceData":{"createRequest":{"status":{"statusCode":"` + status + `"}},"entryPoints":[` + points + `]}`
}

func TestInsertAgain(t *testing.T) {
	// R-08E5-JDXH R-8WS3-KVPG
	const (
		other   = "https://meet.example.com/other"
		phone   = `{"entryPointType":"phone","uri":"tel:+1-218-555-0100"}`
		video   = `{"entryPointType":"video","uri":"` + meetURL + `"}`
		second  = `{"entryPointType":"video","uri":"` + other + `"}`
		hangout = `"hangoutLink":"` + meetURL + `"`
	)
	for body, want := range map[string]string{
		`{` + hangout + `}`:                                           meetURL,
		`{"status":"confirmed",` + hangout + `}`:                      meetURL,
		`{` + hangout + `,` + conference("pending", "") + `}`:         meetURL,
		`{` + hangout + `,` + conference("success", second) + `}`:     meetURL,
		`{` + conference("success", phone+","+video+","+second) + `}`: meetURL,
		`{` + conference("pending", video) + `}`:                      meetURL,
		`{"hangoutLink":"",` + conference("success", video) + `}`:     meetURL,
		`{"hangoutLink":null,` + conference("success", video) + `}`:   meetURL,
		`{"conferenceData":{"entryPoints":[` + video + `]}}`:          meetURL,
		`{}`: "",
		`{"status":"confirmed","start":{"dateTime":"2027-01-05T15:00:00Z"}}`:               "",
		`{"hangoutLink":null,"conferenceData":null}`:                                       "",
		`{"conferenceData":{"createRequest":null,"entryPoints":null}}`:                     "",
		`{` + conference("failure", "") + `}`:                                              "",
		`{` + conference("success", phone) + `}`:                                           "",
		`{` + conference("success", `{"entryPointType":"video"},`+second) + `}`:            "",
		`{` + conference("success", `{"entryPointType":"video","uri":null},`+second) + `}`: "",
		`{` + conference("success", `{"entryPointType":"video","uri":""},`+second) + `}`:   "",
		`{"status":"cancelled"}`:                                                           "",
		`{"status":"cancelled",` + hangout + `}`:                                           "",
		`{"status":"cancelled",` + conference("pending", "") + `}`:                         "",
		`{"status":"cancelled",` + hangout + `,` + conference("success", video) + `}`:      "",
		`{` + hangout + `}` + strings.Repeat(" ", google.MaxAnswer-len(hangout)-2):         meetURL,
	} {
		if link, err := insertAgain(t, answer(200, body)); link != want || err != nil {
			t.Errorf("%.200s gave %q, %v, want %q", body, link, err, want)
		}
	}
	for _, status := range []int{404, 410} {
		if link, err := insertAgain(t, answer(status, `{`+hangout+`}`)); link != "" || err != nil {
			t.Errorf("status %d gave %q, %v", status, link, err)
		}
	}

	refused := func(what string, found reply, want error) {
		t.Helper()
		link, err := insertAgain(t, found)
		requireKind(t, err, want)
		if link != "" {
			t.Errorf("%s gave %q with an error", what, link)
		}
	}
	for _, points := range []string{"", phone} {
		refused("pending", answer(200, `{"status":"confirmed",`+conference("pending", points)+`}`), google.ErrUnavailable)
	}
	refused("too long", answer(200, `{`+hangout+`}`+strings.Repeat(" ", google.MaxAnswer-len(hangout)-1)), google.ErrUnavailable)
	for name, body := range unreadable() {
		refused(name, reply{status: 200, body: body}, google.ErrUnavailable)
	}
	refused("no answer", reply{err: errors.New("lost: " + echo())}, google.ErrUnavailable)
	for status, want := range map[int]error{
		400: google.ErrRefused, 401: errDenied, 403: errDenied, 409: google.ErrRefused, 429: google.ErrUnavailable, 201: google.ErrUnavailable, 500: google.ErrUnavailable,
	} {
		refused(strconv.Itoa(status), answer(status, echo()), want)
	}
}

func TestInsertAgainIsRecorded(t *testing.T) {
	// R-5K0F-505T
	r := newRig(t, answer(409, quoted), answer(200, `{}`))
	if _, err := r.client.Insert(context.Background(), call); err != nil {
		t.Fatal(err)
	}
	var got [][2]any
	for _, attrs := range r.called(t) {
		got = append(got, [2]any{attrs["operation"], attrs["status"]})
	}
	if want := [][2]any{{"token", int64(200)}, {"events.insert", int64(409)}, {"events.get", int64(200)}}; !reflect.DeepEqual(got, want) {
		t.Errorf("recorded %v, want %v", got, want)
	}
}

func requireObject(t *testing.T, body []byte, want map[string]any) {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sent %v, want %v", got, want)
	}
}

func TestDelete(t *testing.T) {
	// R-IM0I-BXPR
	for _, status := range []int{200, 202, 204, 299, 404, 410} {
		r := newRig(t, answer(status, quoted))
		if err := r.client.Delete(context.Background(), eventID); err != nil {
			t.Errorf("status %d: %v", status, err)
		}
		request := onlyRequest(t, r.google)
		if request.method != http.MethodDelete || request.url != google.CalendarURL+"/calendars/primary/events/"+eventID+"?sendUpdates=all" {
			t.Errorf("asked %s %s", request.method, request.url)
		}
	}
}

func TestSend(t *testing.T) {
	// R-IN8E-PPGG
	encoded := base64.URLEncoding.EncodeToString(rawMail)
	if encoded == base64.RawURLEncoding.EncodeToString(rawMail) || encoded == base64.StdEncoding.EncodeToString(rawMail) {
		t.Fatal("the message does not tell the encodings apart")
	}
	r := newRig(t, answer(200, `{}`))
	if err := r.client.Send(context.Background(), rawMail); err != nil {
		t.Fatal(err)
	}
	request := onlyRequest(t, r.google)
	if request.method != http.MethodPost || request.url != google.GmailURL+"/users/me/messages/send" {
		t.Errorf("asked %s %s", request.method, request.url)
	}
	requireObject(t, request.body, map[string]any{"raw": encoded})
}
