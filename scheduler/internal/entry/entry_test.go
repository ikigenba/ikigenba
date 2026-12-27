package entry_test

import (
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
)

// The times are in zones of their own, so a test sees them turned into UTC.
var (
	phoenix = time.FixedZone("", -7*60*60)
	now     = time.Date(2027, 1, 1, 15, 4, 5, 6, time.FixedZone("", 60*60))
	start   = time.Date(2027, 1, 4, 21, 0, 0, 0, phoenix)
	end     = time.Date(2027, 1, 4, 22, 0, 0, 0, phoenix)
)

// R-DI2E-0IU6
func TestDeclarations(t *testing.T) {
	var e struct {
		UID, Title, Location, Description string
		Start, End                        time.Time
	} = entry.Entry{UID: "a", Title: "b", Location: "c", Description: "d", Start: start, End: end}
	for _, link := range []func(entry.Entry) string{entry.Google, entry.Outlook} {
		if link(e) == "" {
			t.Error("no link")
		}
	}
	for _, file := range []func(entry.Entry, time.Time) []byte{entry.File} {
		if len(file(e, now)) == 0 {
			t.Error("no file")
		}
	}
}

// R-DGUH-MR3H
func TestLinks(t *testing.T) {
	const (
		google  = "https://calendar.google.com/calendar/render"
		outlook = "https://outlook.office.com/calendar/0/deeplink/compose"
	)
	e := entry.Entry{
		UID: "someid", Title: "A + B & Zoë", Location: "https://example.com/a?b=c", Description: "One, two.\n\n100% = 1+1; #3",
		Start: start, End: end,
	}
	const (
		title       = "A%20%2B%20B%20%26%20Zo%C3%AB"
		location    = "https%3A%2F%2Fexample.com%2Fa%3Fb%3Dc"
		description = "One%2C%20two.%0A%0A100%25%20%3D%201%2B1%3B%20%233"
	)
	for _, tc := range []struct {
		got, address string
		query        []string
		values       map[string]string
	}{
		{entry.Google(e), google, []string{
			"action=TEMPLATE", "text=" + title, "dates=20270105T040000Z%2F20270105T050000Z", "details=" + description, "location=" + location,
		}, map[string]string{
			"action": "TEMPLATE", "text": e.Title, "dates": "20270105T040000Z/20270105T050000Z", "details": e.Description, "location": e.Location,
		}},
		{entry.Outlook(e), outlook, []string{
			"path=%2Fcalendar%2Faction%2Fcompose", "rru=addevent", "subject=" + title,
			"startdt=2027-01-05T04%3A00%3A00Z", "enddt=2027-01-05T05%3A00%3A00Z", "body=" + description, "location=" + location,
		}, map[string]string{
			"path": "/calendar/action/compose", "rru": "addevent", "subject": e.Title,
			"startdt": "2027-01-05T04:00:00Z", "enddt": "2027-01-05T05:00:00Z", "body": e.Description, "location": e.Location,
		}},
	} {
		if want := tc.address + "?" + strings.Join(tc.query, "&"); tc.got != want {
			t.Errorf("%q\nwant\n%q", tc.got, want)
		}
		if strings.ContainsAny(tc.got, " +") {
			t.Errorf("%q holds a space or a plus", tc.got)
		}
		u, err := url.Parse(tc.got)
		if err != nil {
			t.Fatal(err)
		}
		values, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(values) != len(tc.values) {
			t.Errorf("%v %v", values, err)
		}
		for name, want := range tc.values {
			if got := values[name]; len(got) != 1 || got[0] != want {
				t.Errorf("%s reads back as %q, want %q", name, got, want)
			}
		}
	}
}

// content is the content lines a file of these four texts, spelled as they
// stand in it, must hold.
func content(uid, title, location, description string) string {
	return strings.Join([]string{
		"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//ikigenba//scheduler//EN", "BEGIN:VEVENT",
		"UID:" + uid, "DTSTAMP:20270101T140405Z", "DTSTART:20270105T040000Z", "DTEND:20270105T050000Z",
		"SUMMARY:" + title, "LOCATION:" + location, "DESCRIPTION:" + description,
		"END:VEVENT", "END:VCALENDAR", "",
	}, "\r\n")
}

// R-DFML-8ZCS
func TestFile(t *testing.T) {
	short := entry.Entry{UID: "someid", Title: "A call", Location: "https://example.com/a", Description: "One. Two.", Start: start, End: end}
	if got, want := string(entry.File(short, now)), content("someid", "A call", "https://example.com/a", "One. Two."); got != want {
		t.Errorf("%q\nwant\n%q", got, want)
	}

	// Each text is escaped, and each kind of line break is one \n.
	const typed, spelled = "a\\b;c,d:e\r\nf\rg\nh\n\r\n i\\n", "a\\\\b\\;c\\,d:e\\nf\\ng\\nh\\n\\n i\\\\n"
	awkward := entry.Entry{UID: typed, Title: typed, Location: typed, Description: typed, Start: start, End: end}
	if got, want := string(entry.File(awkward, now)), content(spelled, spelled, spelled, spelled); got != want {
		t.Errorf("%q\nwant\n%q", got, want)
	}

	// A line of 75 bytes stands as it is, and a longer one is folded.
	full := strings.Repeat("x", 75-len("SUMMARY:"))
	whole := short
	whole.Title = full
	if got, want := string(entry.File(whole, now)), content("someid", full, "https://example.com/a", "One. Two."); got != want {
		t.Errorf("%q\nwant\n%q", got, want)
	}
	for _, more := range []int{1, 74, 75, 200} {
		long := short
		long.Title = full + strings.Repeat("y", more)
		file := string(entry.File(long, now))
		for line := range strings.SplitSeq(file, "\r\n") {
			if len(line) > 75 {
				t.Errorf("%d bytes more: a line of %d bytes", more, len(line))
			}
		}
		if got, want := strings.ReplaceAll(file, "\r\n ", ""), content("someid", long.Title, "https://example.com/a", "One. Two."); got != want {
			t.Errorf("%d bytes more unfolds to\n%q\nwant\n%q", more, got, want)
		}
	}
}

// R-DFML-8ZCS
func TestFileFoldsBetweenCharacters(t *testing.T) {
	for _, repeated := range []string{"é", "李", "𝒫", "  ", ",", "a\n", "xé李𝒫 ;"} {
		// Each length before them puts the fold at another byte of a character.
		for before := range 8 {
			text := strings.Repeat("x", before) + strings.Repeat(repeated, 100)
			e := entry.Entry{UID: text, Title: text, Location: text, Description: text, Start: start, End: end}
			file := string(entry.File(e, now))
			for line := range strings.SplitSeq(file, "\r\n") {
				if len(line) > 75 {
					t.Errorf("%q: a line of %d bytes", repeated, len(line))
				}
				if !utf8.ValidString(line) {
					t.Errorf("%q: a character is split in %q", repeated, line)
				}
			}
			spelled := strings.NewReplacer(",", "\\,", ";", "\\;", "\n", "\\n").Replace(text)
			if got, want := strings.ReplaceAll(file, "\r\n ", ""), content(spelled, spelled, spelled, spelled); got != want {
				t.Errorf("%q unfolds to\n%q\nwant\n%q", repeated, got, want)
			}
		}
	}
}
