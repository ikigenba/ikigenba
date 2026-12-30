package google_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

const (
	eventsURL = google.CalendarURL + "/calendars/primary/events"
	making    = "?conferenceDataVersion=1&sendUpdates=none"
	hangout   = `"hangoutLink":"` + meetURL + `"`
)

// shows is an event with no link whose conference has a status and the request
// id of that text of JSON, each left out when empty.
func shows(code, request string) string {
	var members []string
	if request != "" {
		members = append(members, `"requestId":`+request)
	}
	if code != "" {
		members = append(members, `"status":{"statusCode":"`+code+`"}`)
	}
	return `{"status":"confirmed","conferenceData":{"createRequest":{` + strings.Join(members, ",") + `}}}`
}

// numbered is the text of JSON of the event's request id with the number n.
func numbered(n int) string { return `"` + eventID + "-" + strconv.Itoa(n) + `"` }

func answers(bodies ...string) []reply {
	var replies []reply
	for _, body := range bodies {
		replies = append(replies, answer(200, body))
	}
	return replies
}

// found gives the answers to an Insert whose event is there already.
func found(bodies ...string) []reply {
	return append([]reply{answer(409, quoted)}, answers(bodies...)...)
}

// insert inserts e and checks what is so of every Insert: a link or an error,
// never both, and each wait a LinkWait.
func insert(ctx context.Context, t *testing.T, r *rig, e google.Event) (string, error) {
	t.Helper()
	link, err := r.client.Insert(ctx, e)
	if (link == "") != (err != nil) {
		t.Errorf("gave %q with error %v", link, err)
	}
	for _, d := range r.pauses.seen() {
		if d != google.LinkWait {
			t.Errorf("waited %v", d)
		}
	}
	return link, err
}

// steps checks each request an Insert of e made, whole, and names it by its
// method and, for a PATCH, the number it asked with.
func steps(t *testing.T, r *rig, e google.Event) string {
	t.Helper()
	conference := func(id string) map[string]any {
		return map[string]any{"createRequest": map[string]any{
			"requestId": id, "conferenceSolutionKey": map[string]any{"type": "hangoutsMeet"},
		}}
	}
	var names []string
	for _, request := range r.google.seen() {
		name, target := request.method, eventsURL+"/"+e.ID
		switch request.method {
		case http.MethodPost:
			target = eventsURL + making
			requireObject(t, request.body, map[string]any{
				"id": e.ID, "summary": e.Summary, "description": e.Description,
				"start":          map[string]any{"dateTime": e.Start.UTC().Format("2006-01-02T15:04:05Z")},
				"end":            map[string]any{"dateTime": e.End.UTC().Format("2006-01-02T15:04:05Z")},
				"conferenceData": conference(e.ID + "-1"),
			})
		case http.MethodPatch:
			target += making
			var sent map[string]any
			if err := json.Unmarshal(request.body, &sent); err != nil {
				t.Fatal(err)
			}
			id, _ := dig(sent, "conferenceData", "createRequest", "requestId").(string)
			requireObject(t, request.body, map[string]any{"description": e.Description, "location": nil, "conferenceData": conference(id)})
			number, ours := strings.CutPrefix(id, e.ID+"-")
			if !ours {
				t.Errorf("asked with %q", id)
			}
			name += number
		case http.MethodGet:
			if len(request.body) != 0 {
				t.Errorf("GET with the body %q", request.body)
			}
		}
		if request.url != target {
			t.Errorf("%s %s, want %s", request.method, request.url, target)
		}
		names = append(names, name)
	}
	return strings.Join(names, " ")
}

// outcome is what one Insert should do: its requests, its waits and its error,
// nil when it gives meetURL.
type outcome struct {
	steps string
	waits int
	err   error
}

func requireOutcome(t *testing.T, r *rig, want outcome) {
	t.Helper()
	link, err := insert(context.Background(), t, r, call)
	if want.err != nil {
		requireKind(t, err, want.err)
	} else if link != meetURL || err != nil {
		t.Errorf("gave %q, %v", link, err)
	}
	if got := steps(t, r, call); got != want.steps {
		t.Errorf("asked %s, want %s", got, want.steps)
	}
	if got := len(r.pauses.seen()); got != want.waits {
		t.Errorf("waited %d times, want %d", got, want.waits)
	}
}

func TestInsertRequests(t *testing.T) {
	// R-3JTQ-PB9V R-3W0Q-J0OT R-SI7P-CDLN
	event := call
	event.Start, event.End = call.Start.In(chicago(t)), call.End.In(chicago(t))
	event.Description += " <a> & \"b\"\nsecond line"
	r := newRig(t, answers(`{}`, `{`+hangout+`}`)...)
	if link, err := insert(context.Background(), t, r, event); link != meetURL || err != nil {
		t.Fatalf("gave %q, %v", link, err)
	}
	if got := steps(t, r, event); got != "POST PATCH1" {
		t.Errorf("asked %s", got)
	}
}

func TestRequestIDs(t *testing.T) {
	// R-SI7P-CDLN R-SJFL-Q5CC
	event := call
	event.ID = "abc"
	for shown, want := range map[string]struct{ next, repeated string }{
		`"abc-1"`:                          {"2", "1"},
		`"abc-2"`:                          {"3", "2"},
		`"abc-9"`:                          {"10", "9"},
		`"abc-10"`:                         {"11", "10"},
		`"abc-99999999999999999999999999"`: {"100000000000000000000000000", "99999999999999999999999999"},
		`"abc-01"`:                         {"2", "1"},
		`"abc-07"`:                         {"2", "1"},
		`"abc-0"`:                          {"2", "1"},
		`"abc--3"`:                         {"2", "1"},
		`"abc-+3"`:                         {"2", "1"},
		`"abc-3x"`:                         {"2", "1"},
		`"abc-3 "`:                         {"2", "1"},
		`"abc-3-4"`:                        {"2", "1"},
		`"abc-0x3"`:                        {"2", "1"},
		`"abc-3_4"`:                        {"2", "1"},
		`"abc-٣"`:                          {"2", "1"},
		`"abc-"`:                           {"2", "1"},
		`"abc"`:                            {"2", "1"},
		`"abc7"`:                           {"2", "1"},
		`"xabc-7"`:                         {"2", "1"},
		`"ABC-7"`:                          {"2", "1"},
		`"other-7"`:                        {"2", "1"},
		`"7"`:                              {"2", "1"},
		`""`:                               {"2", "1"},
		`null`:                             {"2", "1"},
		`7`:                                {"2", "1"},
		`["abc-7"]`:                        {"2", "1"},
		`{"abc-7":7}`:                      {"2", "1"},
		``:                                 {"2", "1"},
	} {
		for code, number := range map[string]string{"failure": want.next, "": want.repeated} {
			r := newRig(t, found(shows(code, shown), `{`+hangout+`}`)...)
			if _, err := insert(context.Background(), t, r, event); err != nil {
				t.Fatalf("%s %q: %v", shown, code, err)
			}
			if got := steps(t, r, event); got != "POST GET PATCH"+number {
				t.Errorf("after %s and %q asked %s, want PATCH%s", shown, code, got, number)
			}
		}
	}
}

func TestRequestIDsAfterAPatch(t *testing.T) {
	// R-SI7P-CDLN R-SJFL-Q5CC
	const last = `{` + hangout + `}`
	for _, c := range []struct {
		first, second string
		steps         string
	}{
		// A bare answer repeats the last patch, whatever it shows.
		{shows("", numbered(5)), shows("", numbered(9)), "POST GET PATCH5 PATCH5"},
		{shows("", numbered(5)), `{}`, "POST GET PATCH5 PATCH5"},
		{shows("failure", numbered(5)), `{}`, "POST GET PATCH6 PATCH6"},
		{shows("failure", ""), shows("success", numbered(1)), "POST GET PATCH2 PATCH2"},
		// A failed one goes by what it shows.
		{shows("", numbered(5)), shows("failure", numbered(9)), "POST GET PATCH5 PATCH10"},
		{shows("failure", numbered(1)), shows("failure", numbered(2)), "POST GET PATCH2 PATCH3"},
		{shows("failure", numbered(5)), shows("failure", ""), "POST GET PATCH6 PATCH2"},
	} {
		requireOutcome(t, newRig(t, found(c.first, c.second, last)...), outcome{c.steps, 0, nil})
	}
	// The last patch counts though a look came after it.
	requireOutcome(t, newRig(t, found(shows("failure", numbered(1)), shows("pending", numbered(2)), shows("", numbered(1)), last)...),
		outcome{"POST GET PATCH2 GET PATCH2", 1, nil})
}

// position is where in an Insert an answer comes: what comes before it, and
// what a bare answer that shows no request id is followed by.
type position struct {
	before func() []reply
	steps  string
	waits  int
	// repeated is the number of the last patch sent, empty when there is none.
	repeated string
}

func positions() map[string]position {
	return map[string]position{
		"POST":             {func() []reply { return nil }, "POST", 0, ""},
		"GET after a 409":  {func() []reply { return found() }, "POST GET", 0, ""},
		"GET after a wait": {func() []reply { return answers(shows("pending", "")) }, "POST GET", 1, ""},
		"PATCH":            {func() []reply { return answers(`{}`) }, "POST PATCH1", 0, "1"},
	}
}

func TestEventAnswers(t *testing.T) {
	// R-3HDX-XRSH R-SJFL-Q5CC R-8WS3-KVPG R-3CIC-EOTP
	const (
		linked = iota
		gone
		pending
		failed
		bare
	)
	const (
		other  = "https://meet.example.com/other"
		phone  = `{"entryPointType":"phone","uri":"tel:+1-218-555-0100"}`
		video  = `{"entryPointType":"video","uri":"` + meetURL + `"}`
		second = `{"entryPointType":"video","uri":"` + other + `"}`
		start  = `"start":{"dateTime":"2027-01-05T15:00:00Z"}`
	)
	// Every conference shows the number 7, so that what follows tells failed
	// from bare.
	conference := func(code, points string) string {
		return `"conferenceData":{"createRequest":{"requestId":` + numbered(7) + `,"status":{"statusCode":"` + code + `"}},"entryPoints":[` + points + `]}`
	}
	bodies := map[string]int{
		`{` + hangout + `}`: linked,
		`{"status":"confirmed",` + hangout + `,` + start + `}`:                     linked,
		`{` + hangout + `,` + conference("pending", "") + `}`:                      linked,
		`{` + hangout + `,` + conference("failure", "") + `}`:                      linked,
		`{` + hangout + `,` + conference("success", second) + `}`:                  linked,
		`{` + conference("success", phone+","+video+","+second) + `}`:              linked,
		`{` + conference("pending", video) + `}`:                                   linked,
		`{` + conference("failure", video) + `}`:                                   linked,
		`{"hangoutLink":"",` + conference("success", video) + `}`:                  linked,
		`{"hangoutLink":null,` + conference("success", video) + `}`:                linked,
		`{"conferenceData":{"entryPoints":[` + video + `]}}`:                       linked,
		`{` + hangout + `}` + strings.Repeat(" ", google.MaxAnswer-len(hangout)-2): linked,

		`{"status":"cancelled"}`:                                                      gone,
		`{"status":"cancelled",` + hangout + `}`:                                      gone,
		`{"status":"cancelled",` + conference("pending", "") + `}`:                    gone,
		`{"status":"cancelled",` + hangout + `,` + conference("success", video) + `}`: gone,

		`{` + conference("pending", "") + `}`:                                      pending,
		`{"status":"confirmed",` + conference("pending", phone) + `}`:              pending,
		`{"hangoutLink":null,` + conference("pending", "") + `}`:                   pending,
		`{"conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}}`: pending,

		`{` + conference("failure", "") + `}`:                                              failed,
		`{"status":"tentative","hangoutLink":"",` + conference("failure", phone) + `}`:     failed,
		`{` + conference("failure", `{"entryPointType":"video","uri":""},`+second) + `}`:   failed,
		`{` + conference("failure", `{"entryPointType":"video","uri":null},`+second) + `}`: failed,

		`{}`:                                   bare,
		`{"status":"confirmed",` + start + `}`: bare,
		`{"status":null,"hangoutLink":null,"conferenceData":null}`:                                            bare,
		`{"conferenceData":{"createRequest":null,"entryPoints":null}}`:                                        bare,
		`{"conferenceData":{"createRequest":{"requestId":` + numbered(7) + `,"status":null}}}`:                bare,
		`{"conferenceData":{"createRequest":{"requestId":` + numbered(7) + `,"status":{"statusCode":null}}}}`: bare,
		`{` + conference("", "") + `}`:                                                                        bare,
		`{` + conference("success", "") + `}`:                                                                 bare,
		`{` + conference("Pending", "") + `}`:                                                                 bare,
		`{` + conference("success", phone) + `}`:                                                              bare,
		`{` + conference("success", `{"entryPointType":"video"},`+second) + `}`:                               bare,
	}
	for name, p := range positions() {
		for body, says := range bodies {
			want := outcome{p.steps, p.waits, nil}
			switch says {
			case gone:
				want.err = google.ErrGone
			case pending:
				want.steps += " GET"
				want.waits++
			case failed:
				want.steps += " PATCH8"
			case bare:
				number := p.repeated
				if number == "" {
					number = "1"
					if strings.Contains(body, numbered(7)) {
						number = "7"
					}
				}
				want.steps += " PATCH" + number
			}
			t.Run(name, func(t *testing.T) {
				requireOutcome(t, newRig(t, append(p.before(), answers(body, `{`+hangout+`}`)...)...), want)
				if t.Failed() {
					t.Logf("after %.200s", body)
				}
			})
		}
	}
	for name, p := range positions() {
		if name == "POST" {
			continue // a POST answered so says nothing of an event
		}
		for _, status := range []int{404, 410} {
			t.Run(name+" "+strconv.Itoa(status), func(t *testing.T) {
				requireOutcome(t, newRig(t, append(p.before(), answer(status, `{`+hangout+`}`))...), outcome{p.steps, p.waits, google.ErrGone})
			})
		}
	}
}

func TestInsertEndsOnAnyOtherAnswer(t *testing.T) {
	// R-3HDX-XRSH R-SJFL-Q5CC R-3CIC-EOTP R-5GCP-ZOXQ R-5HKM-DGOF
	for name, p := range positions() {
		refused := func(what string, given reply, want error) {
			t.Run(name+" "+what, func(t *testing.T) {
				requireOutcome(t, newRig(t, append(p.before(), given, answer(200, `{`+hangout+`}`))...), outcome{p.steps, p.waits, want})
			})
		}
		for what, body := range unreadable() {
			refused(what, reply{status: 200, body: body}, google.ErrUnavailable)
		}
		refused("too long", answer(200, `{`+hangout+`}`+strings.Repeat(" ", google.MaxAnswer-len(hangout)-1)), google.ErrUnavailable)
		for _, member := range []string{
			`"status":7`, `"hangoutLink":{}`, `"conferenceData":[]`, `"conferenceData":"x"`,
			`"conferenceData":{"entryPoints":{}}`, `"conferenceData":{"entryPoints":["x"]}`,
			`"conferenceData":{"entryPoints":[{"entryPointType":7}]}`, `"conferenceData":{"entryPoints":[{"uri":7}]}`,
			`"conferenceData":{"createRequest":"x"}`, `"conferenceData":{"createRequest":{"status":"pending"}}`,
			`"conferenceData":{"createRequest":{"status":{"statusCode":true}}}`,
		} {
			refused(member, answer(200, `{`+member+`}`), google.ErrUnavailable)
			if !strings.HasPrefix(member, `"hangoutLink"`) {
				refused("a link and "+member, answer(200, `{`+hangout+`,`+member+`}`), google.ErrUnavailable)
			}
		}
		refused("no answer", reply{err: errors.New("lost: " + echo())}, google.ErrUnavailable)
		for status, want := range map[int]error{
			400: google.ErrRefused, 401: errDenied, 403: errDenied, 412: google.ErrRefused, 429: google.ErrUnavailable,
			201: google.ErrUnavailable, 204: google.ErrUnavailable, 302: google.ErrUnavailable, 500: google.ErrUnavailable, 503: google.ErrUnavailable,
		} {
			refused(strconv.Itoa(status), answer(status, echo()), want)
		}
		if name == "POST" {
			refused("404", answer(404, echo()), google.ErrRefused)
			refused("410", answer(410, echo()), google.ErrRefused)
		} else {
			refused("409", answer(409, echo()), google.ErrRefused)
		}
	}
}

func TestDeniedOnTheWayToALink(t *testing.T) {
	// R-5ISI-R8F4
	for name, operation := range map[string]string{
		"POST": "events.insert", "GET after a 409": "events.get", "GET after a wait": "events.get", "PATCH": "events.patch",
	} {
		refusal := answer(403, `{"error":{"errors":[{"reason":"code"}],"message":"some text"}}`)
		_, err := insert(context.Background(), t, newRig(t, append(positions()[name].before(), refusal)...), call)
		var denied *google.DeniedError
		if want := (google.DeniedError{Operation: operation, Status: 403, Code: "code", Description: "some text"}); !errors.As(err, &denied) || *denied != want {
			t.Errorf("%s: %#v, want %#v", name, err, want)
		}
	}
}

func TestInsertGoesOn(t *testing.T) {
	// R-SJFL-Q5CC R-3M9J-GUR9
	const last = `{` + hangout + `}`
	for name, c := range map[string]struct {
		replies []reply
		want    outcome
	}{
		"made at once": {answers(last), outcome{"POST", 0, nil}},
		"every kind": {
			answers(shows("pending", numbered(1)), shows("failure", numbered(1)), shows("pending", numbered(2)), last),
			outcome{"POST GET PATCH2 GET", 2, nil},
		},
		"there already":                {found(last), outcome{"POST GET", 0, nil}},
		"there already, still pending": {found(`{"conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}},` + hangout + `}`), outcome{"POST GET", 0, nil}},
		"there with a request id":      {found(shows("", numbered(2)), last), outcome{"POST GET PATCH2", 0, nil}},
		"there with none":              {found(`{}`, last), outcome{"POST GET PATCH1", 0, nil}},
		"deleted while waiting":        {answers(shows("pending", ""), `{"status":"cancelled",`+hangout+`}`), outcome{"POST GET", 1, google.ErrGone}},
	} {
		t.Run(name, func(t *testing.T) { requireOutcome(t, newRig(t, c.replies...), c.want) })
	}
}

func TestInsertLimits(t *testing.T) {
	// R-RM6L-7ZPP
	const last = `{` + hangout + `}`
	pending, failed, bare := shows("pending", ""), shows("failure", ""), `{}`
	many := func(body string, n int, then string) []string { return append(slices.Repeat([]string{body}, n), then) }
	gets := strings.Repeat(" GET", google.MaxLooks)
	for name, c := range map[string]struct {
		replies []reply
		want    outcome
	}{
		"pending throughout":          {answers(many(pending, 1+google.MaxLooks, last)...), outcome{"POST" + gets, google.MaxLooks, google.ErrNoLink}},
		"pending throughout, there":   {found(many(pending, 1+google.MaxLooks, last)...), outcome{"POST GET" + gets, google.MaxLooks, google.ErrNoLink}},
		"linked at the last look":     {answers(many(pending, google.MaxLooks, last)...), outcome{"POST" + gets, google.MaxLooks, nil}},
		"bare throughout":             {answers(many(bare, 1+google.MaxMakes, last)...), outcome{"POST PATCH1 PATCH1", 0, google.ErrNoLink}},
		"bare throughout, there":      {found(many(bare, 1+google.MaxMakes, last)...), outcome{"POST GET PATCH1 PATCH1", 0, google.ErrNoLink}},
		"failed throughout":           {answers(many(failed, 1+google.MaxMakes, last)...), outcome{"POST PATCH2 PATCH2", 0, google.ErrNoLink}},
		"linked by the last patch":    {answers(many(failed, google.MaxMakes, last)...), outcome{"POST PATCH2 PATCH2", 0, nil}},
		"patches between looks count": {answers(failed, pending, bare, pending, failed, last), outcome{"POST PATCH2 GET PATCH2 GET", 2, google.ErrNoLink}},
		"looks between patches count": {answers(pending, pending, pending, failed, pending, pending, pending, last), outcome{"POST GET GET GET PATCH2 GET GET", 5, google.ErrNoLink}},
	} {
		t.Run(name, func(t *testing.T) { requireOutcome(t, newRig(t, c.replies...), c.want) })
	}
}

func TestInsertIsLate(t *testing.T) {
	// R-RM6L-7ZPP R-3M9J-GUR9
	const (
		last      = `{` + hangout + `}`
		cancelled = `{"status":"cancelled"}`
		early     = google.LinkWithin - time.Nanosecond
	)
	pending, failed, bare := shows("pending", ""), shows("failure", ""), `{}`
	r := new(rig)
	// after is an answer that took so long.
	after := func(d time.Duration, status int, body string) reply {
		return reply{status: status, quote: func(seen) string { r.clock.add(d); return body }}
	}
	late := func(body string) reply { return after(google.LinkWithin, 200, body) }
	for name, c := range map[string]struct {
		replies []reply
		want    outcome
	}{
		"pending":              {[]reply{late(pending), answer(200, last)}, outcome{"POST", 0, google.ErrNoLink}},
		"failed":               {[]reply{late(failed), answer(200, last)}, outcome{"POST", 0, google.ErrNoLink}},
		"bare":                 {[]reply{late(bare), answer(200, last)}, outcome{"POST", 0, google.ErrNoLink}},
		"linked":               {[]reply{late(last)}, outcome{"POST", 0, nil}},
		"just in time to wait": {[]reply{after(early, 200, pending), answer(200, last)}, outcome{"POST GET", 1, nil}},
		"just in time to ask":  {[]reply{after(early, 200, bare), answer(200, last)}, outcome{"POST PATCH1", 0, nil}},
		"looked, linked":       {[]reply{answer(200, pending), late(last)}, outcome{"POST GET", 1, nil}},
		"looked, gone":         {[]reply{answer(200, pending), late(cancelled)}, outcome{"POST GET", 1, google.ErrGone}},
		"looked, pending":      {[]reply{answer(200, pending), late(pending), answer(200, last)}, outcome{"POST GET", 1, google.ErrNoLink}},
		"patched, linked":      {[]reply{answer(200, bare), late(last)}, outcome{"POST PATCH1", 0, nil}},
		"patched, gone":        {[]reply{answer(200, bare), late(cancelled)}, outcome{"POST PATCH1", 0, google.ErrGone}},
		"patched, bare":        {[]reply{answer(200, bare), late(bare), answer(200, last)}, outcome{"POST PATCH1", 0, google.ErrNoLink}},
		"there, linked":        {[]reply{after(google.LinkWithin, 409, quoted), answer(200, last)}, outcome{"POST GET", 0, nil}},
		"there, gone":          {[]reply{after(google.LinkWithin, 409, quoted), answer(200, cancelled)}, outcome{"POST GET", 0, google.ErrGone}},
		"there, pending":       {[]reply{after(google.LinkWithin, 409, quoted), answer(200, pending), answer(200, last)}, outcome{"POST GET", 0, google.ErrNoLink}},
		"there, bare":          {[]reply{after(google.LinkWithin, 409, quoted), answer(200, bare), answer(200, last)}, outcome{"POST GET", 0, google.ErrNoLink}},
	} {
		t.Run(name, func(t *testing.T) {
			r = newRig(t, c.replies...)
			requireOutcome(t, r, c.want)
		})
	}

	t.Run("the token counts", func(t *testing.T) {
		r = newRig(t, answers(pending, last)...)
		r.google.grants = []reply{after(google.LinkWithin, 200, `{"access_token":"`+accessToken+`","expires_in":3600}`)}
		requireOutcome(t, r, outcome{"POST", 0, google.ErrNoLink})
	})
	for during, want := range map[time.Duration]outcome{
		google.LinkWithin: {"POST", 1, google.ErrNoLink},
		early:             {"POST GET", 1, nil},
	} {
		t.Run("a wait of "+during.String(), func(t *testing.T) {
			r = newRig(t, answers(pending, last)...)
			r.pauses.during = func() { r.clock.add(during) }
			requireOutcome(t, r, want)
		})
	}
}

func TestInsertWaits(t *testing.T) {
	// R-3R54-ZXQ1
	pending := answers(shows("pending", ""), `{`+hangout+`}`)
	t.Run("until it is told", func(t *testing.T) {
		r := newRig(t, pending...)
		ends, waiting := make(chan time.Time), make(chan struct{})
		r.pauses.ends, r.pauses.during = ends, func() { close(waiting) }
		result := make(chan error, 1)
		go func() {
			_, err := r.client.Insert(context.Background(), call)
			result <- err
		}()
		deadline := time.After(10 * time.Second)
		select {
		case <-waiting:
		case <-deadline:
			t.Fatal("it never waited")
		}
		if got := steps(t, r, call); got != "POST" {
			t.Errorf("asked %s before the wait was over", got)
		}
		select {
		case ends <- fixedNow():
		case <-deadline:
			t.Fatal("it does not wait for the channel")
		}
		select {
		case err := <-result:
			if err != nil {
				t.Error(err)
			}
		case <-deadline:
			t.Fatal("it never returned")
		}
		if got := steps(t, r, call); got != "POST GET" {
			t.Errorf("asked %s", got)
		}
	})
	given := func(t *testing.T, ends <-chan time.Time) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := newRig(t, answers(shows("pending", ""), `{`+hangout+`}`)...)
		r.pauses.ends, r.pauses.during = ends, cancel
		result := make(chan error, 1)
		go func() {
			_, err := r.client.Insert(ctx, call)
			result <- err
		}()
		select {
		case err := <-result:
			requireKind(t, err, google.ErrUnavailable)
		case <-time.After(10 * time.Second):
			t.Fatal("it waits on though its context is done")
		}
		if got, waits := steps(t, r, call), len(r.pauses.seen()); got != "POST" || waits != 1 {
			t.Errorf("asked %s and waited %d times", got, waits)
		}
	}
	t.Run("given up", func(t *testing.T) { given(t, make(chan time.Time)) })
	t.Run("given up as it ends", func(t *testing.T) {
		// Which of two ready channels is taken is left to chance.
		for range 20 {
			given(t, nil)
		}
	})
	t.Run("for nothing else", func(t *testing.T) {
		for _, m := range methods() {
			for _, given := range []reply{m.ok(), answer(401, `{}`), answer(429, `{}`), answer(503, `{}`), {err: errors.New("lost")}} {
				r := newRig(t, given)
				if err := m.run(r.client); (err == nil) != (given.status == m.status) {
					t.Errorf("%s: %v", m.operation, err)
				}
				if waits := r.pauses.seen(); len(waits) != 0 {
					t.Errorf("%s waited %v", m.operation, waits)
				}
			}
		}
	})
}

func TestInsertOnTheCalendar(t *testing.T) {
	// R-3M9J-GUR9 R-SJFL-Q5CC R-3W0Q-J0OT
	gives := func(t *testing.T, r *rig, number string) {
		t.Helper()
		link, err := insert(context.Background(), t, r, call)
		if want := linkOf(eventID + "-" + number); link != want || err != nil {
			t.Fatalf("gave %q, %v, want %q", link, err, want)
		}
	}
	fails := func(t *testing.T, r *rig, want error) {
		t.Helper()
		_, err := insert(context.Background(), t, r, call)
		requireKind(t, err, want)
	}
	t.Run("twice", func(t *testing.T) {
		r := newRig(t)
		gives(t, r, "1")
		gives(t, r, "1")
		if got := steps(t, r, call); got != "POST POST GET" {
			t.Errorf("asked %s", got)
		}
	})
	t.Run("after a lost answer", func(t *testing.T) {
		r := newRig(t, reply{acts: true, err: errors.New("lost")})
		fails(t, r, google.ErrUnavailable)
		gives(t, r, "1")
	})
	t.Run("made while waiting", func(t *testing.T) {
		r := newRig(t)
		r.google.meet = "pending"
		r.pauses.during = func() {
			r.google.change(eventID, func(event map[string]any) { settle(event, "") })
		}
		gives(t, r, "1")
	})
	t.Run("failed, then again", func(t *testing.T) {
		r := newRig(t)
		r.google.meet = "failure"
		fails(t, r, google.ErrNoLink)
		r.google.meet = ""
		gives(t, r, "4")
		gives(t, r, "4")
	})
	t.Run("request ignored, then again", func(t *testing.T) {
		r := newRig(t)
		r.google.meet = "none"
		fails(t, r, google.ErrNoLink)
		r.google.meet = ""
		gives(t, r, "1")
	})
	t.Run("deleted", func(t *testing.T) {
		r := newRig(t)
		gives(t, r, "1")
		if err := r.client.Delete(context.Background(), eventID, false); err != nil {
			t.Fatal(err)
		}
		fails(t, r, google.ErrGone)
	})
	t.Run("made by an earlier release and moved", func(t *testing.T) {
		r := newRig(t)
		moved := map[string]any{"dateTime": "2027-01-06T15:00:00Z"}
		r.google.events = map[string]map[string]any{eventID: {
			"id": eventID, "status": "confirmed", "summary": "the owner's", "description": meetURL, "location": meetURL, "start": moved, "end": moved,
		}}
		gives(t, r, "1")
		event := r.google.event(eventID)
		if _, there := event["location"]; there || event["description"] != call.Description {
			t.Errorf("the standing link is still in %v", event)
		}
		if event["summary"] != "the owner's" || dig(event["start"], "dateTime") != moved["dateTime"] || dig(event["end"], "dateTime") != moved["dateTime"] {
			t.Errorf("the owner's changes are gone from %v", event)
		}
	})
}
