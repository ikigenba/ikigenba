package standin_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/standin"
)

const (
	id       = "madeupid0123"
	hour     = `"start":{"dateTime":"2027-01-07T16:00:00Z"},"end":{"dateTime":"2027-01-07T17:00:00Z"}`
	later    = `"start":{"dateTime":"2027-01-07T18:00:00Z"},"end":{"dateTime":"2027-01-07T19:00:00Z"}`
	standing = "https://meet.example.com/abc-defg-hij"
)

// now is the time of every test here, which stands still.
func now() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

// at is an hour of the day the calls are on.
func at(hour int) time.Time { return time.Date(2027, 1, 7, hour, 0, 0, 0, time.UTC) }

// call is an event to insert, at the time hour says.
func call(id string) google.Event {
	return google.Event{ID: id, Summary: "made-up title", Description: "made-up words", Start: at(16), End: at(17)}
}

// message is one to send to the address.
func message(to string) []byte {
	return []byte("From: owner@example.com\r\nTo: " + to + "\r\nSubject: made-up\r\n\r\nmade-up\r\n")
}

// rig is the scheduler's own client over the stand-in, and the folder that
// answers.
type rig struct {
	*google.Client
	t   *testing.T
	dir string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	return &rig{t: t, dir: dir, Client: google.New(google.Config{
		HTTP: standin.Client(dir), Key: google.Key{Email: "scheduler@example.com", ID: "made-up", Private: private}, Account: "owner@example.com",
		Telemetry: telemetry.New(telemetry.Config{Service: "scheduler", Sink: new(telemetry.Capture), Now: now}), Now: now,
		After: func(time.Duration) <-chan time.Time {
			over := make(chan time.Time, 1)
			over <- now()
			return over
		},
	})}
}

func (r *rig) write(name, body string) {
	r.t.Helper()
	path := filepath.Join(r.dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body), 0o600)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) remove(name string) {
	r.t.Helper()
	if err := os.Remove(filepath.Join(r.dir, name)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) read(name string) string {
	r.t.Helper()
	data, err := fs.ReadFile(os.DirFS(r.dir), name)
	if err != nil {
		r.t.Error(err)
	}
	return string(data)
}

// names returns the names of the files in a folder, in order.
func (r *rig) names(folder string) []string {
	r.t.Helper()
	entries, err := os.ReadDir(filepath.Join(r.dir, folder))
	if err != nil {
		r.t.Error(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// busy wants the calendar to hold exactly these events.
func (r *rig) busy(want ...google.Busy) {
	r.t.Helper()
	got, err := r.Busy(r.t.Context(), at(0), at(23), time.UTC)
	slices.SortFunc(got, func(a, b google.Busy) int { return strings.Compare(a.ID, b.ID) })
	same := func(a, b google.Busy) bool { return a.ID == b.ID && a.Start.Equal(b.Start) && a.End.Equal(b.End) }
	if err != nil || !slices.EqualFunc(got, want, same) {
		r.t.Errorf("busy %v, %v, want %v", got, err, want)
	}
}

// span is the time an event takes from one hour of that day to another.
func span(id string, from, to int) google.Busy {
	return google.Busy{ID: id, Start: at(from), End: at(to)}
}

func (r *rig) insert(id string) (link string) {
	r.t.Helper()
	link, err := r.Insert(r.t.Context(), call(id))
	if err != nil || link == "" {
		r.t.Errorf("inserting %s gives %q, %v", id, link, err)
	}
	return link
}

func (r *rig) send(raw []byte) {
	r.t.Helper()
	if err := r.Send(r.t.Context(), raw); err != nil {
		r.t.Error(err)
	}
}

func TestDeclarations(t *testing.T) {
	// R-43J6-0UHF
	const events, mails, file = standin.MaxEvents, standin.MaxMails, standin.MaxFile
	if events != 50 || mails != 50 || file != 64<<10 {
		t.Error(events, mails, file)
	}
	for _, client := range []func(dir string) *http.Client{standin.Client} {
		if client(t.TempDir()) == nil {
			t.Error("no client")
		}
	}
}

func TestFolder(t *testing.T) {
	// R-EQVJ-XDNU
	r := newRig(t)
	r.insert(id)
	r.send(message("dana@example.com"))
	if events, mails := r.names("events"), r.names("mails"); !slices.Equal(events, []string{id + ".json"}) || !slices.Equal(mails, []string{"000001.eml"}) {
		t.Errorf("holds %v and %v", events, mails)
	}
	var event struct {
		ID, Summary, Description string
		Start, End               struct{ DateTime time.Time }
	}
	if err := json.Unmarshal([]byte(r.read("events/"+id+".json")), &event); err != nil {
		t.Error(err)
	}
	if want := call(id); event.ID != id || event.Summary != want.Summary || event.Description != want.Description ||
		!event.Start.DateTime.Equal(want.Start) || !event.End.DateTime.Equal(want.End) {
		t.Errorf("the event's file holds %v", event)
	}
	long := call("toolong")
	long.Description = strings.Repeat("a", standin.MaxFile)
	if _, err := r.Insert(t.Context(), long); err == nil {
		t.Error("an event longer than a file can be is taken")
	}
	if got := r.names("events"); len(got) != 1 {
		t.Errorf("after an event too long there are %v", got)
	}

	// What is put there, changed or removed by hand counts at the next request.
	r.write("events/byhand.json", "{"+hour+"}")
	r.busy(span("byhand", 16, 17), span(id, 16, 17))
	r.write("events/byhand.json", "{"+later+"}")
	r.busy(span("byhand", 18, 19), span(id, 16, 17))
	r.remove("events/byhand.json")
	r.busy(span(id, 16, 17))
	r.remove("mails/000001.eml")
	r.send(message("dana@example.com"))
	if got := r.names("mails"); !slices.Equal(got, []string{"000001.eml"}) {
		t.Errorf("after a message is removed and another sent there are %v", got)
	}
	r.write("refuse", "gmail")
	if err := r.Send(t.Context(), message("dana@example.com")); err == nil {
		t.Error("what to refuse does not count")
	}
	r.write("refuse", "calendar")
	r.send(message("dana@example.com"))
	r.remove("refuse")
	r.busy(span(id, 16, 17))
	r.write("meet", "none")
	if _, err := r.Insert(t.Context(), call("second")); !errors.Is(err, google.ErrNoLink) {
		t.Errorf("how links are made does not count: %v", err)
	}
	r.remove("meet")
	r.insert("second")
}

// file is what an event's file holds, as far as the tests ask.
type file struct {
	ID, Status, Summary, Description, HangoutLink string
	Start, End                                    struct{ Date, DateTime string }
}

func (r *rig) event(id string) file {
	r.t.Helper()
	var event file
	if err := json.Unmarshal([]byte(r.read("events/"+id+".json")), &event); err != nil {
		r.t.Errorf("the file of %s: %v", id, err)
	}
	return event
}

func TestCalendar(t *testing.T) {
	// R-3WVQ-07X2
	r := newRig(t)
	r.busy()
	r.insert(id)
	r.write("events/byhand.json", "{"+later+"}")
	if got := r.names("events"); !slices.Equal(got, []string{"byhand.json", id + ".json"}) {
		t.Errorf("after an insert there are %v", got)
	}
	r.busy(span("byhand", 18, 19), span(id, 16, 17))

	kept := r.event(id)
	kept.Status = "cancelled"
	// The second time it is deleted already.
	for range 2 {
		if err := r.Delete(t.Context(), id, true); err != nil {
			t.Error(err)
		}
		if got := r.event(id); got != kept {
			t.Errorf("a delete leaves %v, want %v", got, kept)
		}
		r.busy(span("byhand", 18, 19))
	}
	if err := r.Delete(t.Context(), "byhand", false); err != nil {
		t.Error(err)
	}
	if got := r.event("byhand"); got.Status != "cancelled" {
		t.Errorf("a delete leaves %v", got)
	}
	r.busy()

	// One that is new has nothing of the one whose file went.
	r.write("events/"+id+".json", "{"+later+`,"hangoutLink":"`+standing+`"}`)
	r.remove("events/" + id + ".json")
	r.busy()
	if err := r.Delete(t.Context(), id, false); err != nil {
		t.Errorf("deleting an event that has no file: %v", err)
	}
	if link := r.insert(id); link == standing {
		t.Error("a new event has the link of the one that is gone")
	}
	r.busy(span(id, 16, 17))
}

func TestBusyOfTheTimeAskedFor(t *testing.T) {
	// R-3WVQ-07X2
	r := newRig(t)
	r.insert(id)
	r.write("events/byhand.json", "{"+later+"}")
	r.write("events/allday.json", `{"start":{"date":"2027-01-06"},"end":{"date":"2027-01-07"}}`)
	// There the day before ends at 5 of this one.
	zone := time.FixedZone("made-up", -5*60*60)
	for _, x := range []struct {
		from, to time.Time
		want     []string
	}{
		{at(0), at(23), []string{"allday", "byhand", id}},
		{at(4), at(16), []string{"allday"}},
		{at(5), at(16), nil},
		{at(5), at(16).Add(time.Minute), []string{id}},
		{at(17).Add(-time.Minute), at(18), []string{id}},
		{at(17), at(18), nil},
		{at(18).Add(time.Minute), at(18).Add(2 * time.Minute), []string{"byhand"}},
		{at(19), at(23), nil},
	} {
		busy, err := r.Busy(t.Context(), x.from, x.to, zone)
		var got []string
		for _, one := range busy {
			got = append(got, one.ID)
		}
		slices.Sort(got)
		if err != nil || !slices.Equal(got, x.want) {
			t.Errorf("from %v to %v: %v, %v, want %v", x.from, x.to, got, err, x.want)
		}
	}
}

func TestFullCalendar(t *testing.T) {
	// R-0579-YSFG
	r := newRig(t)
	all := func() map[string]string {
		held := map[string]string{}
		for _, name := range r.names("events") {
			held[name] = r.read("events/" + name)
		}
		return held
	}
	for n := range standin.MaxEvents - 3 {
		r.write(fmt.Sprintf("events/byhand%d.json", n), "{"+hour+"}")
	}
	r.write("events/cancelled.json", "{"+hour+`,"status":"cancelled"}`)
	r.insert("deleted")
	if err := r.Delete(t.Context(), "deleted", false); err != nil {
		t.Error(err)
	}
	r.insert("lastone")
	want := all()
	if len(want) != standin.MaxEvents {
		t.Fatalf("%d events before the calendar is full", len(want))
	}

	for _, id := range []string{"onemore", "another"} {
		r.insert(id)
		got := all()
		if got[id+".json"] == "" || len(got) != standin.MaxEvents {
			t.Errorf("%s is not in the place of another: %d events", id, len(got))
		}
		for name, body := range want {
			if _, there := got[name]; !there && !strings.Contains(body, `"cancelled"`) {
				t.Errorf("%s went, which is not cancelled", name)
			} else if there && got[name] != body {
				t.Errorf("%s became %s", name, got[name])
			}
		}
		want = got
	}

	if _, err := r.Insert(t.Context(), call("refused")); !errors.Is(err, google.ErrUnavailable) {
		t.Errorf("a full calendar gives %v", err)
	}
	if got := all(); !maps.Equal(got, want) {
		t.Errorf("a full calendar became %v", got)
	}
}

func TestLinks(t *testing.T) {
	// R-07N2-QBWU
	r := newRig(t)
	r.write("events/linked.json", "{"+hour+`,"hangoutLink":"`+standing+`"}`)
	r.write("events/without.json", "{"+hour+"}")
	links := map[string]string{"linked": standing}
	for _, one := range []string{id, "without"} {
		link := r.insert(one)
		for other, taken := range links {
			if link == taken {
				t.Errorf("%s and %s have the same link", one, other)
			}
		}
		links[one] = link
	}
	for _, meet := range []string{"", "pending", "failed", "none"} {
		if meet != "" {
			r.write("meet", meet)
		}
		for one, want := range links {
			if link := r.insert(one); link != want {
				t.Errorf("%q: %s has the link %q and gives %q", meet, one, want, link)
			}
		}
	}

	// A word written by hand can end its line.
	for n, meet := range []string{"pending", "failed", "none", "pending\n", "failed\n", "none\n"} {
		one := fmt.Sprintf("made%d", n)
		// One is new and the other there already.
		r.write("events/by"+one+".json", "{"+hour+"}")
		for _, one := range []string{one, "by" + one} {
			r.write("meet", meet)
			if link, err := r.Insert(t.Context(), call(one)); link != "" || !errors.Is(err, google.ErrNoLink) {
				t.Errorf("%q: %s gives %q, %v", meet, one, link, err)
			}
			before := r.names("events")
			if !slices.Contains(before, one+".json") {
				t.Errorf("%s is not on the calendar", one)
			}
			r.remove("meet")
			link := r.insert(one)
			if again := r.insert(one); again != link {
				t.Errorf("%s gives %q and then %q", one, link, again)
			}
			if after := r.names("events"); !slices.Equal(after, before) {
				t.Errorf("%s: %v became %v", one, before, after)
			}
		}
	}

	// A full calendar gives the links of the events it has.
	for n := range standin.MaxEvents - len(r.names("events")) {
		r.write(fmt.Sprintf("events/filling%d.json", n), "{"+hour+"}")
	}
	for one, want := range links {
		if link := r.insert(one); link != want {
			t.Errorf("on a full calendar %s has the link %q and gives %q", one, want, link)
		}
	}
}

// day is the time of an event the owner made an all-day one.
const day = `"start":{"date":"2027-01-08"},"end":{"date":"2027-01-09"}`

// stood wants the event to stand in its file as want says, with the link.
func (r *rig) stood(want google.Event, link string) {
	r.t.Helper()
	got := r.event(want.ID)
	if got.Status == "cancelled" || got.Summary != want.Summary || got.Description != want.Description || got.HangoutLink != link {
		r.t.Errorf("%s stands as %v, want the link %q", want.ID, got, link)
	}
	r.busy(google.Busy{ID: want.ID, Start: want.Start, End: want.End})
}

func TestCancelledEvent(t *testing.T) {
	// R-FZIP-E84G
	r := newRig(t)
	// One that has a link keeps it, however links are made.
	had := r.insert(id)
	for _, meet := range []string{"", "pending", "failed", "none"} {
		r.write("meet", meet)
		if err := r.Delete(t.Context(), id, false); err != nil {
			t.Error(err)
		}
		if link, err := r.Insert(t.Context(), call(id)); link != had || err != nil {
			t.Errorf("%q: gives %q, %v, want %q", meet, link, err, had)
		}
		r.stood(call(id), had)
	}
	r.remove("events/" + id + ".json")
	r.remove("meet")

	const theirs = `,"summary":"theirs","description":"theirs","status":"cancelled"`
	byhand := call("byhand")
	for _, when := range []string{later, day} {
		r.write("events/byhand.json", "{"+when+theirs+`,"hangoutLink":"`+standing+`"}`)
		if link, err := r.Insert(t.Context(), byhand); link != standing || err != nil {
			t.Errorf("gives %q, %v, want %q", link, err, standing)
		}
		r.stood(byhand, standing)

		for _, meet := range []string{"", "pending", "failed", "none"} {
			r.write("events/byhand.json", "{"+when+theirs+"}")
			if meet != "" {
				r.write("meet", meet)
				if link, err := r.Insert(t.Context(), byhand); link != "" || !errors.Is(err, google.ErrNoLink) {
					t.Errorf("%s: gives %q, %v", meet, link, err)
				}
				r.stood(byhand, "")
				r.remove("meet")
			}
			link, err := r.Insert(t.Context(), byhand)
			if link == "" || err != nil {
				t.Errorf("%q: gives %q, %v", meet, link, err)
			}
			r.stood(byhand, link)
		}
	}
}

func TestPut(t *testing.T) {
	// R-G0QL-RZV5
	r := newRig(t)
	longer := call(id)
	longer.End = at(18)
	for _, when := range []string{later, day} {
		for _, status := range []string{"confirmed", "cancelled"} {
			r.write("events/"+id+".json", "{"+when+`,"summary":"theirs","description":"theirs","status":"`+status+`","hangoutLink":"`+standing+`"}`)
			if err := r.Put(t.Context(), longer); err != nil {
				t.Errorf("%s at %s: %v", status, when, err)
			}
			r.stood(longer, standing)
		}
	}
	r.remove("events/" + id + ".json")
	if err := r.Put(t.Context(), longer); !errors.Is(err, google.ErrRefused) {
		t.Errorf("an event without a file gives %v", err)
	}
	if got := r.names("events"); len(got) != 0 {
		t.Errorf("there are %v", got)
	}
}

func TestRefuse(t *testing.T) {
	// R-EUJ9-2OVX
	r := newRig(t)
	fine := func(err error) bool { return err == nil }
	outage := func(err error) bool { return errors.Is(err, google.ErrUnavailable) }
	refused := func(err error) bool { return errors.Is(err, google.ErrRefused) }
	denied := func(err error) bool {
		var denial *google.DeniedError
		return errors.As(err, &denial)
	}
	calls := map[string]func() error{
		"Busy": func() error {
			_, err := r.Busy(t.Context(), at(0), at(23), time.UTC)
			return err
		},
		"Insert": func() error {
			_, err := r.Insert(t.Context(), call(id))
			return err
		},
		"Put":    func() error { return r.Put(t.Context(), call(id)) },
		"Delete": func() error { return r.Delete(t.Context(), id, false) },
	}
	dana := func() error { return r.Send(t.Context(), message("Dana <dana@example.com>")) }
	other := func() error { return r.Send(t.Context(), message("other@example.com\r\nReply-To: dana@example.com")) }
	for _, x := range []struct {
		refuse                string
		calendar, dana, other func(error) bool
	}{
		{"outage", outage, outage, outage},
		{"token", denied, denied, denied},
		{"calendar", denied, fine, fine},
		{"gmail", fine, denied, denied},
		{"dana@example.com", fine, refused, fine},
		{"gmail\n\tcalendar ", denied, denied, denied},
		{"dana@example.com gmail calendar token outage", outage, outage, outage},
		{"dana@example.com calendar token", denied, denied, denied},
		{"dana@example.com gmail", fine, denied, denied},
		{"calendar\ndana@example.com", denied, refused, fine},
	} {
		check := func(name string, ask func() error, as func(error) bool) {
			t.Helper()
			// The client holds a token at first, and after a denial has to ask
			// for one.
			r.write("refuse", "")
			r.insert(id)
			r.write("refuse", x.refuse)
			for range 2 {
				if err := ask(); !as(err) {
					t.Errorf("%q: %s gives %v", x.refuse, name, err)
				}
			}
		}
		for name, ask := range calls {
			check(name, ask, x.calendar)
		}
		check("Send to the address", dana, x.dana)
		check("Send to another", other, x.other)
	}
}

func TestMessages(t *testing.T) {
	// R-EVR5-GGMM
	r := newRig(t)
	first := "Subject: made-up\r\n\r\n>>>???\xfb\xff\n\r\n"
	most := strings.Repeat("a", standin.MaxFile)
	r.send([]byte(first))
	r.send([]byte(most))
	if r.read("mails/000001.eml") != first || r.read("mails/000002.eml") != most {
		t.Error("a message is not kept as it was sent")
	}

	// The next follows the highest there, whatever is missing.
	var want []string
	for n := 101; n < 100+standin.MaxMails; n++ {
		name := fmt.Sprintf("%06d.eml", n)
		r.write("mails/"+name, "by hand")
		want = append(want, name)
	}
	r.send([]byte("newest"))
	want = append(want, fmt.Sprintf("%06d.eml", 100+standin.MaxMails))
	if got := r.names("mails"); !slices.Equal(got, want) {
		t.Errorf("there are %v, want %v", got, want)
	}
	if got := r.read("mails/" + want[len(want)-1]); got != "newest" {
		t.Errorf("the newest is %q", got)
	}
}
