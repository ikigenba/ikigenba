package google_test

import (
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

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
		if changes[http.MethodPost] != 1 || (changes[http.MethodPatch] > 0) != (meet == "none") {
			t.Errorf("conference %q: made the changes %v", meet, changes)
		}
		// Only a request for a Meet link made with the event gives one here.
		if (event["hangoutLink"] != nil) != (meet == "") {
			t.Errorf("conference %q: event %v", meet, event)
		}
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

func TestInsertOfADeletedEvent(t *testing.T) {
	// R-ZOWW-0B7X
	for name, before := range map[string][]reply{
		"there already": {answer(409, `{}`)},
		"waiting":       {answer(200, `{"conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}}`)},
		"asking again":  {answer(409, `{}`), answer(200, `{}`)},
	} {
		for what, given := range deleted() {
			t.Run(name+" "+what, func(t *testing.T) {
				link, err := newRig(t, append(slices.Clone(before), given)...).insert()
				requireKind(t, err, google.ErrGone)
				if link != "" {
					t.Errorf("gave %q", link)
				}
			})
		}
	}
}

func TestInsertWithoutALink(t *testing.T) {
	// R-ZSKL-5MG0
	for _, meet := range []string{"pending", "failure", "none"} {
		// How long Google takes for each answer.
		for _, took := range []time.Duration{time.Second, 4 * time.Second, 5 * time.Second, 7 * time.Second} {
			t.Run(meet+" "+took.String(), func(t *testing.T) {
				r := newRig(t)
				r.google.meet = meet
				called := r.clock.Now()
				var begun []time.Duration
				begin := func() { begun = append(begun, r.clock.Now().Sub(called)) }
				r.clock.before = begin
				r.google.before = func() { begin(); r.clock.add(took) }
				_, err := r.insert()
				requireKind(t, err, google.ErrNoLink)
				// The token and the event itself come first and are not for the link.
				if len(begun) < 2 {
					t.Fatalf("began at %v", begun)
				}
				for _, at := range begun[2:] {
					if at >= 15*time.Second {
						t.Errorf("began something %v after it was called", at)
					}
				}
			})
		}
	}
}
