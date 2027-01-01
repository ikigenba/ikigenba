package entry_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
)

// call has times in a zone of its own, so a test sees them turned into UTC,
// and texts that need spelling.
func call() entry.Entry {
	phoenix := time.FixedZone("", -7*60*60)
	return entry.Entry{
		UID: "someid", Title: "A + B & Zoë", Location: "https://example.com/a?b=c", Description: "One, two; 1+1\\3.\n\n100%",
		Start: time.Date(2027, 1, 4, 21, 0, 0, 0, phoenix), End: time.Date(2027, 1, 4, 22, 0, 0, 0, phoenix),
	}
}

// The tests below use the three functions.
//
// R-DI2E-0IU6
func TestEntryFields(t *testing.T) {
	var got []string
	for _, field := range reflect.VisibleFields(reflect.TypeFor[entry.Entry]()) {
		got = append(got, field.Name+" "+field.Type.String())
	}
	if want := []string{"UID string", "Title string", "Location string", "Description string", "Start time.Time", "End time.Time"}; !slices.Equal(got, want) {
		t.Errorf("the fields are %q, want %q", got, want)
	}
}

// R-DI2E-0IU6 R-DGUH-MR3H
func TestLinks(t *testing.T) {
	const (
		title       = "A%20%2B%20B%20%26%20Zo%C3%AB"
		location    = "https%3A%2F%2Fexample.com%2Fa%3Fb%3Dc"
		description = "One%2C%20two%3B%201%2B1%5C3.%0A%0A100%25"
	)
	for _, tc := range []struct {
		got, address string
		query        []string
	}{
		{entry.Google(call()), "https://calendar.google.com/calendar/render", []string{
			"action=TEMPLATE", "dates=20270105T040000Z%2F20270105T050000Z", "details=" + description, "location=" + location, "text=" + title,
		}},
		{entry.Outlook(call()), "https://outlook.office.com/calendar/0/deeplink/compose", []string{
			"body=" + description, "enddt=2027-01-05T05%3A00%3A00Z", "location=" + location, "path=%2Fcalendar%2Faction%2Fcompose",
			"rru=addevent", "startdt=2027-01-05T04%3A00%3A00Z", "subject=" + title,
		}},
	} {
		address, query, _ := strings.Cut(tc.got, "?")
		if got := slices.Sorted(strings.SplitSeq(query, "&")); address != tc.address || !slices.Equal(got, tc.query) {
			t.Errorf("%q\nwant\n%q %q", tc.got, tc.address, tc.query)
		}
	}
}

// properties reads a calendar file of one event as RFC 5545 has it: lines of
// at most 75 bytes that end in CRLF, a longer one folded between characters,
// and each property once. It returns those of the calendar and those of the event.
func properties(t *testing.T, file string) (calendar, event map[string]string) {
	t.Helper()
	body, whole := strings.CutSuffix(file, "\r\n")
	if !whole {
		t.Fatalf("%q does not end its last line", file)
	}
	for line := range strings.SplitSeq(body, "\r\n") {
		if len(line) > 75 || !utf8.ValidString(line) || strings.ContainsAny(line, "\r\n") {
			t.Errorf("not a line of a calendar: %q", line)
		}
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n ", ""), "\r\n")
	first, last := slices.Index(lines, "BEGIN:VEVENT"), slices.Index(lines, "END:VEVENT")
	if lines[0] != "BEGIN:VCALENDAR" || lines[len(lines)-1] != "END:VCALENDAR" || first < 0 || last < first {
		t.Fatalf("not a calendar of an event: %q", lines)
	}
	collect := func(lines []string) map[string]string {
		found := map[string]string{}
		for _, line := range lines {
			at := strings.IndexAny(line, ":;")
			if at < 0 {
				t.Fatalf("no property: %q", line)
			}
			name := line[:at]
			if _, twice := found[name]; twice || name == "BEGIN" || name == "END" {
				t.Errorf("unexpected %q", line)
			}
			found[name] = line[at+1:]
		}
		return found
	}
	return collect(slices.Concat(lines[1:first], lines[last+1:len(lines)-1])), collect(lines[first+1 : last])
}

// R-DI2E-0IU6 R-VKLA-VXXF
func TestFile(t *testing.T) {
	e := call()
	// A fold at 75 bytes would fall inside an ë.
	e.Title = "Call" + strings.Repeat("Zoë ", 50)
	calendar, event := properties(t, string(entry.File(e, time.Date(2027, 1, 1, 15, 4, 5, 6, time.UTC))))
	if calendar["VERSION"] != "2.0" || calendar["PRODID"] == "" {
		t.Errorf("%q", calendar)
	}
	if _, err := time.Parse("20060102T150405Z", event["DTSTAMP"]); err != nil {
		t.Error(err)
	}
	for name, want := range map[string]string{
		"UID": e.UID, "DTSTART": "20270105T040000Z", "DTEND": "20270105T050000Z",
		"SUMMARY": e.Title, "LOCATION": e.Location, "DESCRIPTION": `One\, two\; 1+1\\3.\n\n100%`,
	} {
		if event[name] != want {
			t.Errorf("%s is %q, want %q", name, event[name], want)
		}
	}
	_, method := calendar["METHOD"]
	_, organizer := event["ORGANIZER"]
	_, attendee := event["ATTENDEE"]
	if method || organizer || attendee {
		t.Errorf("a calendar would ask for an answer: %q %q", calendar, event)
	}
}
