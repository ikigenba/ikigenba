package google_test

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

// halifax is the zone of the owner's calendar here, one unlikely to be that of
// the machine the tests run on.
func halifax() *time.Location {
	zone, err := time.LoadLocation("America/Halifax")
	if err != nil {
		panic(err)
	}
	return zone
}

// list answers as events.list does for a calendar in Halifax's zone: with the
// events that overlap the time asked for, two to a page, an occurrence of a
// repeating one only when asked for each by itself, and with the members asked
// for.
func (f *fakeGoogle) list(query url.Values) reply {
	at := func(moment any) time.Time {
		if day, ok := dig(moment, "date").(string); ok {
			midnight, _ := time.ParseInLocation(time.DateOnly, day, halifax())
			return midnight
		}
		text, _ := dig(moment, "dateTime").(string)
		when, _ := time.Parse(time.RFC3339, text)
		return when
	}
	from, fromErr := time.Parse(time.RFC3339, query.Get("timeMin"))
	to, toErr := time.Parse(time.RFC3339, query.Get("timeMax"))
	first, pageErr := strconv.Atoi(cmp.Or(query.Get("pageToken"), "0"))
	if fromErr != nil || toErr != nil || pageErr != nil {
		return answer(400, `{}`)
	}
	outer, inner, chosen := strings.Cut(query.Get("fields"), "items(")
	inner, rest, _ := strings.Cut(inner, ")")
	members := strings.Split(inner, ",")
	items := []any{}
	for _, id := range slices.Sorted(maps.Keys(f.events)) {
		event := maps.Clone(f.events[id])
		if !at(event["end"]).After(from) || !at(event["start"]).Before(to) || event["recurringEventId"] != nil && query.Get("singleEvents") != "true" {
			continue
		}
		maps.DeleteFunc(event, func(name string, _ any) bool { return chosen && !slices.Contains(members, name) })
		items = append(items, event)
	}
	last := min(first+2, len(items))
	page := map[string]any{"items": items[first:last]}
	if last < len(items) && (!chosen || strings.Contains(outer+rest, "nextPageToken")) {
		page["nextPageToken"] = strconv.Itoa(last)
	}
	return object(page)
}

func TestBusy(t *testing.T) {
	// R-ZNOZ-MJH8
	const times = `"start":{"dateTime":"2027-01-05T09:00:00-06:00"},"end":{"dateTime":"2027-01-05T10:30:00-06:00"}`
	utc := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2027, month, day, hour, minute, 0, 0, time.UTC)
	}
	start, end := utc(1, 5, 15, 0), utc(1, 5, 16, 30)
	r := newRig(t)
	r.google.events = map[string]map[string]any{}
	for id, members := range map[string]string{
		"accepted":       `"status":"confirmed","attendees":[{"self":true,"responseStatus":"accepted"}],` + times,
		"all-day":        `"status":"confirmed","start":{"date":"2027-01-06"},"end":{"date":"2027-01-07"}`,
		"before":         `"status":"confirmed","start":{"dateTime":"2027-01-05T14:00:00Z"},"end":{"dateTime":"2027-01-05T15:00:00Z"}`,
		"after":          `"status":"confirmed","start":{"dateTime":"2027-04-01T14:00:00Z"},"end":{"dateTime":"2027-04-01T15:00:00Z"}`,
		"cancelled":      `"status":"cancelled",` + times,
		"declined":       `"status":"confirmed","attendees":[{"responseStatus":"accepted"},{"self":true,"responseStatus":"declined"}],` + times,
		"free":           `"status":"confirmed","transparency":"transparent",` + times,
		"guest-declined": `"status":"confirmed","attendees":[{"responseStatus":"declined"},{"self":true,"responseStatus":"accepted"}],` + times,
		"occurrence":     `"status":"confirmed","recurringEventId":"weekly",` + times,
		"plain":          `"status":"confirmed",` + times,
		"short-day":      `"status":"confirmed","start":{"date":"2027-03-14"},"end":{"date":"2027-03-15"}`,
		"tentative":      `"status":"tentative",` + times,
	} {
		var event map[string]any
		if err := json.Unmarshal([]byte(`{"id":"`+id+`",`+members+`}`), &event); err != nil {
			t.Fatal(err)
		}
		r.google.events[id] = event
	}
	// From the middle of the events of 5 January.
	got, err := r.client.Busy(context.Background(), utc(1, 5, 15, 30).In(halifax()), utc(3, 20, 0, 0), halifax())
	if err != nil {
		t.Fatal(err)
	}
	for i := range got {
		got[i].Start, got[i].End = got[i].Start.UTC(), got[i].End.UTC()
	}
	slices.SortFunc(got, func(a, b google.Busy) int { return strings.Compare(a.ID, b.ID) })
	want := []google.Busy{
		{ID: "accepted", Start: start, End: end},
		{ID: "all-day", Start: utc(1, 6, 4, 0), End: utc(1, 7, 4, 0)},
		{ID: "guest-declined", Start: start, End: end},
		{ID: "occurrence", Start: start, End: end},
		{ID: "plain", Start: start, End: end},
		// The clocks go forward that day.
		{ID: "short-day", Start: utc(3, 14, 4, 0), End: utc(3, 15, 3, 0)},
		{ID: "tentative", Start: start, End: end},
	}
	if !slices.Equal(got, want) {
		t.Errorf("busy %v, want %v", got, want)
	}
}

func TestBusyIsNeverCutShort(t *testing.T) {
	// R-ZNOZ-MJH8
	busy := func(r *rig) ([]google.Busy, error) {
		return r.client.Busy(context.Background(), call.Start, call.End, time.UTC)
	}
	if got, err := busy(newRig(t, answer(200, `{"nextPageToken":"2"}`), answer(503, `{}`))); err == nil {
		t.Errorf("a page is missing from %v", got)
	}
	r, all := newRig(t), 1000
	r.google.events = map[string]map[string]any{}
	for i := range all {
		id := fmt.Sprintf("event%d", i)
		r.google.events[id] = map[string]any{
			"id": id, "start": map[string]any{"dateTime": call.Start.Format(time.RFC3339)}, "end": map[string]any{"dateTime": call.End.Format(time.RFC3339)},
		}
	}
	if got, err := busy(r); err == nil && len(got) != all {
		t.Errorf("%d events of %d and no error", len(got), all)
	}
}

// deleted are the answers that an event is deleted.
func deleted() map[string]reply {
	return map[string]reply{
		"404": answer(404, `{}`), "410": answer(410, `{}`),
		"cancelled": answer(200, `{"status":"cancelled","start":{"dateTime":"2027-01-05T15:00:00Z"},"hangoutLink":"`+meetURL+`"}`),
	}
}

func TestStands(t *testing.T) {
	// R-SJIB-7K8F
	for name, given := range deleted() {
		if stands, err := newRig(t, given).stands(); stands || err != nil {
			t.Errorf("%s: stands %t, %v", name, stands, err)
		}
	}
	for _, status := range []string{"confirmed", "tentative"} {
		if stands, err := newRig(t, answer(200, `{"status":"`+status+`","start":{"dateTime":"2027-01-05T15:00:00Z"}}`)).stands(); !stands || err != nil {
			t.Errorf("%s: stands %t, %v", status, stands, err)
		}
	}
}

func TestStandsGivesTheStart(t *testing.T) {
	// R-SKQ7-LBZ4
	for name, x := range map[string]struct {
		event string
		want  time.Time
	}{
		"as inserted": {`"start":{"dateTime":"2027-01-05T15:00:00Z"},"end":{"dateTime":"2027-01-05T16:00:00Z"}`, call.Start},
		"moved":       {`"start":{"dateTime":"2027-01-06T09:30:00-06:00"},"end":{"dateTime":"2027-01-06T11:00:00-06:00"}`, time.Date(2027, 1, 6, 15, 30, 0, 0, time.UTC)},
		"all-day":     {`"start":{"date":"2027-01-06"},"end":{"date":"2027-01-07"}`, time.Time{}},
	} {
		start, stands, err := newRig(t, answer(200, `{"status":"confirmed",`+x.event+`}`)).client.Stands(context.Background(), eventID)
		if err != nil || !stands || !start.Equal(x.want) || start.IsZero() != x.want.IsZero() {
			t.Errorf("%s: stands %t from %v, %v, want from %v", name, stands, start, err, x.want)
		}
	}
}

func TestDelete(t *testing.T) {
	// R-6D22-7E0K
	for tell, updates := range map[bool]string{true: "all", false: "none"} {
		for _, status := range []int{200, 204, 299, 404, 410} {
			r := newRig(t, answer(status, ""))
			if err := r.client.Delete(context.Background(), eventID, tell); err != nil {
				t.Errorf("status %d: %v", status, err)
			}
			request := onlyRequest(t, r.google)
			if request.method != http.MethodDelete || request.url != eventsURL+"/"+eventID+"?sendUpdates="+updates {
				t.Errorf("tell %t: asked %s %s", tell, request.method, request.url)
			}
		}
	}
}

func TestSend(t *testing.T) {
	// R-IN8E-PPGG
	r := newRig(t, answer(200, `{}`))
	if err := r.send(); err != nil {
		t.Fatal(err)
	}
	request := onlyRequest(t, r.google)
	if request.method != http.MethodPost || request.url != google.GmailURL+"/users/me/messages/send" {
		t.Errorf("asked %s %s", request.method, request.url)
	}
	requireObject(t, request.body, map[string]any{"raw": base64.URLEncoding.EncodeToString(rawMail)})
}
