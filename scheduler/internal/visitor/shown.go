package visitor

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// Fields is what a visitor types to hold an hour.
type Fields struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Phone string `json:"phone"`
	Note  string `json:"note"`
}

// Slot is an hour on the calendar. ID is empty when it cannot be booked.
type Slot struct {
	Time string `json:"time"`
	ID   string `json:"id"`
}

// Day is one day of a week on the calendar.
type Day struct {
	Weekday string `json:"weekday"`
	Date    string `json:"date"`
	Slots   []Slot `json:"slots"`
}

// Week is one row of the calendar.
type Week struct {
	Days []Day `json:"days"`
}

// The characters the form holds its fields to.
const (
	maxName  = 100
	maxPhone = 40
	maxNote  = 2000
)

// Clean returns the fields as they are kept.
func Clean(f Fields) Fields {
	return Fields{
		Name:  cut(cleanLine(f.Name), maxName),
		Email: cleanLine(f.Email),
		Phone: cut(cleanLine(f.Phone), maxPhone),
		Note:  cut(cleanNote(f.Note), maxNote),
	}
}

// cleanLine is a one-line field's text: white space collapsed, then what
// cannot be printed removed, then the ends trimmed.
func cleanLine(text string) string {
	var b strings.Builder
	space := false
	for i, c := range text {
		if unicode.IsSpace(c) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		if printable(text[i:], c) {
			b.WriteRune(c)
		}
	}
	return strings.TrimSpace(b.String())
}

// cleanNote is the note's text, its line breaks and spacing kept.
func cleanNote(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var b strings.Builder
	for i, c := range text {
		if unicode.IsSpace(c) || printable(text[i:], c) {
			b.WriteRune(c)
		}
	}
	return strings.TrimSpace(b.String())
}

// printable is false for a control character and for c standing in for a byte
// at the head of rest that is not UTF-8.
func printable(rest string, c rune) bool {
	if c == utf8.RuneError {
		_, size := utf8.DecodeRuneInString(rest)
		return size > 1
	}
	return !unicode.IsControl(c)
}

func cut(text string, characters int) string {
	n := 0
	for i := range text {
		if n == characters {
			return text[:i]
		}
		n++
	}
	return text
}

// Weeks lays the opened hours still to come out as the calendar shows them in
// zone, one day of a week for each of weekdays. The hour gone is not bookable,
// whatever its state.
func Weeks(hours []calls.Hour, now time.Time, zone *time.Location, gone time.Time) (weekdays []string, weeks []Week, bookable bool) {
	slots := make(map[time.Time][]Slot)
	var first, last time.Time
	var saturday, sunday bool
	for _, hour := range hours {
		if !hour.Opened || !hour.Start.After(now) {
			continue
		}
		s := Slot{Time: when.At(hour.Start, zone).Time}
		if hour.State == calls.Open && !hour.Start.Equal(gone) {
			s.ID = when.ID(hour.Start)
			bookable = true
		}
		date := civil(hour.Start, zone)
		if len(slots) == 0 {
			first = date
		}
		last = date
		slots[date] = append(slots[date], s)
		saturday = saturday || date.Weekday() == time.Saturday
		sunday = sunday || date.Weekday() == time.Sunday
	}
	columns := []int{0, 1, 2, 3, 4} // days after Monday
	if saturday {
		columns = append(columns, 5)
	}
	if sunday {
		columns = append(columns, 6)
	}
	for _, column := range columns {
		weekdays = append(weekdays, time.Weekday((column+1)%7).String())
	}
	weeks = []Week{}
	if len(slots) == 0 {
		return weekdays, weeks, bookable
	}
	monday := first.AddDate(0, 0, -(int(first.Weekday())+6)%7)
	for ; !monday.After(last); monday = monday.AddDate(0, 0, 7) {
		var week Week
		for i, column := range columns {
			date := monday.AddDate(0, 0, column)
			day := Day{Weekday: weekdays[i], Date: date.Format("January 2"), Slots: slots[date]}
			if day.Slots == nil {
				day.Slots = []Slot{}
			}
			week.Days = append(week.Days, day)
		}
		weeks = append(weeks, week)
	}
	return weekdays, weeks, bookable
}

// civil is the calendar date of t in zone, as midnight UTC. Dates are counted
// on it because every UTC day has 24 hours, whatever the zone's clocks do.
func civil(t time.Time, zone *time.Location) time.Time {
	year, month, day := t.In(zone).Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// callLasts is how long after its start a call is over.
const callLasts = time.Hour

// State returns the state a visitor is told a booking is in at now.
func State(b store.Booking, now time.Time) string {
	switch b.State {
	case store.Held:
		return StateHeld
	case store.Expired:
		return StateExpired
	case store.Cancelled:
		if b.Taken {
			return StateTimeTaken
		}
		return StateCancelled
	}
	switch {
	case now.Before(b.Start):
		return StateScheduled
	case now.Before(b.Start.Add(callLasts)):
		return StateUnderWay
	}
	return StateCallOver
}
