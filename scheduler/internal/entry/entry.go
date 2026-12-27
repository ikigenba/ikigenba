// Package entry spells the call as an entry for the visitor's own calendar.
package entry

import (
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	fileLayout    = "20060102T150405Z"
	outlookLayout = "2006-01-02T15:04:05Z"
)

// longest is the most bytes a line of a calendar file holds before its CRLF.
const longest = 75

// Entry is one call as a calendar keeps it.
type Entry struct {
	UID, Title, Location, Description string
	Start, End                        time.Time
}

// Google returns the address that opens e, filled in, in Google Calendar.
func Google(e Entry) string {
	return "https://calendar.google.com/calendar/render?" + query(
		"action", "TEMPLATE",
		"text", e.Title,
		"dates", stamp(e.Start, fileLayout)+"/"+stamp(e.End, fileLayout),
		"details", e.Description,
		"location", e.Location,
	)
}

// Outlook returns the address that opens e, filled in, in Outlook.
func Outlook(e Entry) string {
	return "https://outlook.office.com/calendar/0/deeplink/compose?" + query(
		"path", "/calendar/action/compose",
		"rru", "addevent",
		"subject", e.Title,
		"startdt", stamp(e.Start, outlookLayout),
		"enddt", stamp(e.End, outlookLayout),
		"body", e.Description,
		"location", e.Location,
	)
}

// File returns e as an iCalendar file (RFC 5545) made at now. It names no
// method, organizer or attendee, so a calendar has nothing to ask an answer to.
func File(e Entry, now time.Time) []byte {
	var b strings.Builder
	for _, line := range []string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:-//ikigenba//scheduler//EN",
		"BEGIN:VEVENT",
		"UID:" + escape(e.UID),
		"DTSTAMP:" + stamp(now, fileLayout),
		"DTSTART:" + stamp(e.Start, fileLayout),
		"DTEND:" + stamp(e.End, fileLayout),
		"SUMMARY:" + escape(e.Title),
		"LOCATION:" + escape(e.Location),
		"DESCRIPTION:" + escape(e.Description),
		"END:VEVENT",
		"END:VCALENDAR",
	} {
		b.WriteString(fold(line) + "\r\n")
	}
	return []byte(b.String())
}

func stamp(t time.Time, layout string) string { return t.UTC().Format(layout) }

// query spells pairs of a name and a value in their order. A space is %20,
// since not every calendar reads a + as one.
func query(pairs ...string) string {
	var b strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(pairs[i] + "=" + strings.ReplaceAll(url.QueryEscape(pairs[i+1]), "+", "%20"))
	}
	return b.String()
}

// escape spells s as the text of a content line.
func escape(s string) string {
	return strings.NewReplacer("\\", "\\\\", ";", "\\;", ",", "\\,", "\r\n", "\\n", "\r", "\\n", "\n", "\\n").Replace(s)
}

// fold breaks a content line that is too long, never inside a character.
func fold(line string) string {
	var b strings.Builder
	held := 0
	for len(line) > 0 {
		_, n := utf8.DecodeRuneInString(line)
		if held+n > longest {
			b.WriteString("\r\n ")
			held = 1
		}
		b.WriteString(line[:n])
		held += n
		line = line[n:]
	}
	return b.String()
}
