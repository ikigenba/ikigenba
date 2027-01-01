package google_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

// requireQuiet checks that every change made has Google write to nobody, and
// counts them by method.
func requireQuiet(t *testing.T, r *rig) map[string]int {
	t.Helper()
	changes := map[string]int{}
	for _, request := range r.google.seen() {
		if request.method == http.MethodGet {
			continue
		}
		changes[request.method]++
		target, err := url.Parse(request.url)
		if err != nil {
			t.Fatal(err)
		}
		if got := target.Query()["sendUpdates"]; !slices.Equal(got, []string{"none"}) {
			t.Errorf("%s with sendUpdates %q", request.method, got)
		}
	}
	return changes
}

func TestInsertPutsTheEventOnTheCalendar(t *testing.T) {
	// R-ZQ4S-E2YM
	for _, meet := range []string{"", "none"} {
		r := newRig(t)
		r.google.meet = meet
		// With no link made it goes on to ask again, which is a change too.
		if _, err := r.insert(); (err == nil) != (meet == "") {
			t.Errorf("conference %q: %v", meet, err)
		}
		event := r.google.event()
		if event["id"] != call.ID || event["summary"] != call.Summary || event["description"] != call.Description {
			t.Errorf("put %v on the calendar", event)
		}
		for name, want := range map[string]time.Time{"start": call.Start, "end": call.End} {
			text, _ := dig(event[name], "dateTime").(string)
			if got, err := time.Parse(time.RFC3339, text); err != nil || !got.Equal(want) {
				t.Errorf("%s is %v, want %v", name, event[name], want)
			}
		}
		if event["attendees"] != nil || event["location"] != nil {
			t.Errorf("a guest or a place in %v", event)
		}
		changes := requireQuiet(t, r)
		if changes[http.MethodPost] != 1 || (changes[http.MethodPatch] > 0) != (meet == "none") {
			t.Errorf("conference %q: made the changes %v", meet, changes)
		}
		// Only a request for a Meet link made with the event gives one here.
		if (event["hangoutLink"] != nil) != (meet == "") {
			t.Errorf("conference %q: event %v", meet, event)
		}
	}
	r := newRig(t)
	r.google.events = map[string]map[string]any{eventID: {"id": eventID, "status": "cancelled"}}
	if _, err := r.insert(); err != nil {
		t.Error(err)
	}
	if changes := requireQuiet(t, r); changes[http.MethodPatch] == 0 {
		t.Errorf("bringing an event back made the changes %v", changes)
	}
}

// requireLink checks that an Insert gives the link its event has.
func requireLink(t *testing.T, r *rig) {
	t.Helper()
	link, err := r.insert()
	if err != nil {
		t.Fatal(err)
	}
	if want := r.google.event()["hangoutLink"]; link != want {
		t.Errorf("gave %q, want %v", link, want)
	}
}

func TestInsertGivesTheLinkMade(t *testing.T) {
	// R-ZRCO-RUPB
	t.Run("at once", func(t *testing.T) { requireLink(t, newRig(t)) })
	pending := map[string]any{"createRequest": map[string]any{"requestId": "other", "status": map[string]any{"statusCode": "pending"}}}
	for name, events := range map[string]map[string]map[string]any{
		"while it waits":                      nil,
		"while it waits for one there before": {eventID: {"id": eventID, "status": "confirmed", "conferenceData": pending}},
	} {
		t.Run(name, func(t *testing.T) {
			r, waits := newRig(t), 0
			r.google.meet, r.google.events = "pending", events
			r.clock.before = func() {
				if waits++; waits == 2 {
					r.google.change(func(event map[string]any) { settle(event, "") })
				}
			}
			requireLink(t, r)
			for _, request := range r.google.seen() {
				if request.method == http.MethodPatch {
					t.Error("asked for a link though one was being made")
				}
			}
		})
	}
}

func TestInsertKeepsALinkThatIsThere(t *testing.T) {
	// R-ZRCO-RUPB
	failed := map[string]any{"createRequest": map[string]any{"requestId": "other", "status": map[string]any{"statusCode": "failure"}}}
	points := map[string]any{"entryPoints": []any{
		map[string]any{"entryPointType": "phone", "uri": "tel:+1-218-555-0100"},
		map[string]any{"entryPointType": "video", "uri": meetURL},
	}}
	for name, members := range map[string]map[string]any{
		"plain":                  {"hangoutLink": meetURL},
		"among the entry points": {"conferenceData": points},
		"after a failure":        {"hangoutLink": meetURL, "conferenceData": failed},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			members["id"], members["status"], members["summary"], members["location"] = eventID, "confirmed", "the owner's", "a place"
			r.google.events = map[string]map[string]any{eventID: members}
			before := r.google.event()
			if link, err := r.insert(); link != meetURL || err != nil {
				t.Errorf("gave %q, %v", link, err)
			}
			if after := r.google.event(); !reflect.DeepEqual(after, before) {
				t.Errorf("made %v of %v", after, before)
			}
		})
	}
}

func TestInsertAsksForAMissingLink(t *testing.T) {
	// R-ZRCO-RUPB
	for _, before := range []string{"none", "failure"} {
		t.Run(before, func(t *testing.T) {
			r := newRig(t)
			r.google.meet = before
			if link, err := r.insert(); err == nil {
				t.Fatalf("gave %q", link)
			}
			moved := map[string]any{"dateTime": "2027-01-06T15:00:00Z"}
			r.google.change(func(event map[string]any) {
				event["summary"], event["start"], event["end"] = "the owner's", moved, moved
				event["description"], event["location"] = meetURL, meetURL
			})
			r.google.meet = ""
			requireLink(t, r)
			event := r.google.event()
			if event["description"] != call.Description || event["location"] != nil {
				t.Errorf("the old text or place is still in %v", event)
			}
			if event["summary"] != "the owner's" || !reflect.DeepEqual(event["start"], moved) || !reflect.DeepEqual(event["end"], moved) {
				t.Errorf("the owner's changes are gone from %v", event)
			}
		})
	}
}

// requireCall checks that the calendar holds the call as want says, and not as
// deleted.
func requireCall(t *testing.T, r *rig, want google.Event) {
	t.Helper()
	event := r.google.event()
	if event["status"] != "confirmed" || event["summary"] != want.Summary || event["description"] != want.Description {
		t.Errorf("the calendar holds %v", event)
	}
	for name, at := range map[string]time.Time{"start": want.Start, "end": want.End} {
		text, _ := dig(event[name], "dateTime").(string)
		if got, err := time.Parse(time.RFC3339, text); err != nil || !got.Equal(at) || dig(event[name], "date") != nil {
			t.Errorf("%s is %v, want %v", name, event[name], at)
		}
	}
}

func TestInsertBringsADeletedEventBack(t *testing.T) {
	// R-LZDB-R80A
	timed := map[string]any{"dateTime": "2027-01-06T15:00:00Z"}
	for name, at := range map[string]map[string]any{"moved": timed, "all-day": {"date": "2027-01-06"}} {
		for _, link := range []any{meetURL, nil} {
			t.Run(fmt.Sprint(name, " with the link ", link), func(t *testing.T) {
				r := newRig(t)
				r.google.events = map[string]map[string]any{eventID: {
					"id": eventID, "status": "cancelled", "summary": "the owner's", "description": "the owner's", "start": at, "end": at,
				}}
				if link != nil {
					r.google.events[eventID]["hangoutLink"] = link
				}
				if _, err := r.insert(); err != nil {
					t.Fatal(err)
				}
				requireCall(t, r, call)
			})
		}
	}
	t.Run("deleted while it waits", func(t *testing.T) {
		r, waits := newRig(t), 0
		r.google.meet = "pending"
		r.clock.before = func() {
			if waits++; waits == 1 {
				r.google.change(func(event map[string]any) { event["status"], event["summary"] = "cancelled", "the owner's" })
				r.google.meet = ""
			}
		}
		if _, err := r.insert(); err != nil {
			t.Fatal(err)
		}
		requireCall(t, r, call)
	})
	t.Run("deleted before it asks again", func(t *testing.T) {
		r := newRig(t, answer(409, `{}`), answer(200, `{"status":"confirmed"}`), answer(200, `{"status":"cancelled"}`))
		r.google.events = map[string]map[string]any{eventID: {"id": eventID, "status": "cancelled", "hangoutLink": meetURL}}
		if link, err := r.insert(); link != meetURL || err != nil {
			t.Errorf("gave %q, %v", link, err)
		}
		requireCall(t, r, call)
	})
}

func TestPut(t *testing.T) {
	// R-M0L8-4ZQZ
	longer := call
	longer.End = call.End.Add(30 * time.Minute)
	timed := map[string]any{"dateTime": "2027-01-06T15:00:00Z"}
	for name, at := range map[string]map[string]any{"moved": timed, "all-day": {"date": "2027-01-06"}} {
		for _, status := range []string{"confirmed", "cancelled"} {
			t.Run(name+" "+status, func(t *testing.T) {
				r := newRig(t)
				r.google.events = map[string]map[string]any{eventID: {
					"id": eventID, "status": status, "summary": "the owner's", "description": "the owner's", "start": at, "end": at, "hangoutLink": meetURL,
				}}
				// Once more changes nothing.
				for range 2 {
					if err := r.client.Put(t.Context(), longer); err != nil {
						t.Fatal(err)
					}
					requireCall(t, r, longer)
					if link := r.google.event()["hangoutLink"]; link != meetURL {
						t.Errorf("the event has the link %v", link)
					}
				}
				if changes := requireQuiet(t, r); len(changes) == 0 {
					t.Error("asked for no change")
				}
			})
		}
	}
	for _, status := range []int{404, 410} {
		r := newRig(t, answer(status, `{}`))
		if err := r.client.Put(t.Context(), call); err == nil {
			t.Errorf("status %d is no error", status)
		}
		if event := r.google.event(); event != nil {
			t.Errorf("status %d: added %v", status, event)
		}
	}
}

func TestInsertKeepsTheLinkOfAnEventItBringsBack(t *testing.T) {
	// R-LZDB-R80A
	r := newRig(t)
	had, err := r.insert()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := r.client.Delete(t.Context(), eventID, false); err != nil {
			t.Fatal(err)
		}
		if link, err := r.insert(); link != had || err != nil {
			t.Errorf("gave %q, %v, want %q", link, err, had)
		}
		if link := r.google.event()["hangoutLink"]; link != had {
			t.Errorf("the event has %v, want %q", link, had)
		}
	}
	for name, link := range map[string]string{
		"plain":                  `"hangoutLink":"` + meetURL + `"`,
		"among the entry points": `"conferenceData":{"entryPoints":[{"entryPointType":"video","uri":"` + meetURL + `"}]}`,
	} {
		// The answer that it is back does not show the link.
		r := newRig(t, answer(409, `{}`), answer(200, `{"status":"cancelled",`+link+`}`), answer(200, `{"status":"confirmed"}`))
		if link, err := r.insert(); link != meetURL || err != nil {
			t.Errorf("%s: gave %q, %v", name, link, err)
		}
	}
}

// asked returns the ids of the requests for a link so far, in order.
func (f *fakeGoogle) asked(t *testing.T) []any {
	t.Helper()
	var ids []any
	for _, request := range f.seen() {
		var sent map[string]any
		if len(request.body) == 0 {
			continue
		}
		if err := json.Unmarshal(request.body, &sent); err != nil {
			t.Fatal(err)
		}
		if id := dig(sent, "conferenceData", "createRequest", "requestId"); id != nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func TestInsertAsksAnewForAnEventItBringsBack(t *testing.T) {
	// R-LZDB-R80A
	for _, meet := range []string{"none", "failure", "pending"} {
		// Whether the event still shows which request was the last.
		for _, shows := range []bool{true, false} {
			t.Run(fmt.Sprint(meet, " shown ", shows), func(t *testing.T) {
				r := newRig(t)
				r.google.meet = meet
				if link, err := r.insert(); err == nil {
					t.Fatalf("gave %q", link)
				}
				// It is brought back without a link again before it gets one.
				for _, next := range []string{meet, ""} {
					before := r.google.asked(t)
					if err := r.client.Delete(t.Context(), eventID, false); err != nil {
						t.Fatal(err)
					}
					if !shows {
						r.google.change(func(event map[string]any) { delete(event, "conferenceData") })
					}
					// Time stands still where the event shows the last request.
					if r.google.event()["conferenceData"] == nil {
						r.clock.add(time.Minute)
					}
					r.google.meet = next
					link, err := r.insert()
					if next != "" {
						requireKind(t, err, google.ErrNoLink)
					} else if want := r.google.event()["hangoutLink"]; err != nil || link == "" || link != want {
						t.Errorf("gave %q, %v, want %v", link, err, want)
					}
					// The first is that of the insert, which Google did not take.
					after := r.google.asked(t)[len(before)+1:]
					if len(after) == 0 || slices.Contains(before, after[0]) || next == "" && len(after) != 1 {
						t.Errorf("asked with %v after %v", after, before)
					}
				}
			})
		}
	}
}

func TestInsertGoesOnFromTheLinkItAsksAnew(t *testing.T) {
	// R-LZDB-R80A, R-ZRCO-RUPB
	for meet, requests := range map[string]int{"pending": 1, "failure": 2} {
		t.Run(meet, func(t *testing.T) {
			r := newRig(t)
			r.google.meet = meet
			r.google.events = map[string]map[string]any{eventID: {"id": eventID, "status": "cancelled"}}
			// The link that is pending is made while Insert waits for it.
			r.clock.before = func() {
				r.google.change(func(event map[string]any) { settle(event, "") })
			}
			// Only the first request for the event brought back fails.
			r.google.before = func() {
				if meet == "failure" && len(r.google.asked(t)) == 2 {
					r.google.meet = ""
				}
			}
			link, err := r.insert()
			if want := r.google.event()["hangoutLink"]; err != nil || link == "" || link != want {
				t.Errorf("gave %q, %v, want %v", link, err, want)
			}
			// The first is that of the insert, which Google did not take.
			after := r.google.asked(t)[1:]
			if len(after) != requests || len(after) == 2 && after[0] == after[1] {
				t.Errorf("asked with %v, want %d requests, each its own", after, requests)
			}
		})
	}
}

func TestInsertWithoutALink(t *testing.T) {
	// R-ZSKL-5MG0
	for _, meet := range []string{"pending", "failure", "none", "none for one brought back"} {
		// How long Google takes for each answer.
		for _, took := range []time.Duration{time.Second, 4 * time.Second, 5 * time.Second, 7 * time.Second} {
			t.Run(meet+" "+took.String(), func(t *testing.T) {
				r := newRig(t)
				var back bool
				r.google.meet, _, back = strings.Cut(meet, " for ")
				// The token and the event itself come first and are not for the link.
				first := 2
				if back {
					first = 4
					r.google.events = map[string]map[string]any{eventID: {"id": eventID, "status": "cancelled"}}
				}
				called := r.clock.Now()
				var begun []time.Duration
				begin := func() { begun = append(begun, r.clock.Now().Sub(called)) }
				r.clock.before = begin
				r.google.before = func() { begin(); r.clock.add(took) }
				_, err := r.insert()
				requireKind(t, err, google.ErrNoLink)
				if len(begun) < first {
					t.Fatalf("began at %v", begun)
				}
				for _, at := range begun[first:] {
					if at >= 15*time.Second {
						t.Errorf("began something %v after it was called", at)
					}
				}
			})
		}
	}
}

func TestInsertOfAnEventDeletedAgainAndAgain(t *testing.T) {
	// R-ZSKL-5MG0
	r := newRig(t, answer(409, `{}`))
	for range 50 {
		r.google.replies = append(r.google.replies, answer(200, `{"status":"cancelled"}`))
	}
	_, err := r.insert()
	requireKind(t, err, google.ErrNoLink)
}
