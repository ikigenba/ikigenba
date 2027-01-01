// Package when turns wall-clock hours into moments and moments into words.
package when

import (
	"strings"
	"time"
)

// AheadDays is how many days after today the owner can open hours.
const AheadDays = 21

// The words a zone is named by. CityTime follows the name of a city.
const (
	EasternTime  = "Eastern Time"
	CentralTime  = "Central Time"
	MountainTime = "Mountain Time"
	PacificTime  = "Pacific Time"
	CityTime     = " time"
)

const (
	idLayout    = "2006-01-02T15:04:05Z"
	dateLayout  = "Monday, January 2"
	clockLayout = "3:04 PM"
)

// renamed gives the present name of a place whose zone's name has an old one,
// or in Ho Chi Minh City's case a short one. Some browsers send the old names.
var renamed = map[string]string{
	"Africa/Asmera":      "Asmara",
	"America/Godthab":    "Nuuk",
	"Asia/Ashkhabad":     "Ashgabat",
	"Asia/Calcutta":      "Kolkata",
	"Asia/Chungking":     "Chongqing",
	"Asia/Dacca":         "Dhaka",
	"Asia/Katmandu":      "Kathmandu",
	"Asia/Macao":         "Macau",
	"Asia/Rangoon":       "Yangon",
	"Asia/Saigon":        "Ho Chi Minh City",
	"Asia/Ho_Chi_Minh":   "Ho Chi Minh City",
	"Asia/Thimbu":        "Thimphu",
	"Asia/Ujung_Pandang": "Makassar",
	"Asia/Ulan_Bator":    "Ulaanbaatar",
	"Atlantic/Faeroe":    "Faroe",
	"Europe/Kiev":        "Kyiv",
	"Pacific/Ponape":     "Pohnpei",
	"Pacific/Truk":       "Chuuk",
}

// Moment is a span of time as a person reads it.
type Moment struct{ Date, Time, Start, Zone string }

// Until is the end of a hold as a person reads it.
type Until struct {
	Time     string
	Tomorrow bool
}

// Left is how long is left to confirm: Hours, and the Minutes beyond them.
type Left struct{ Hours, Minutes int }

// Choice is one zone a visitor can choose.
type Choice struct {
	ID, Name string
	Selected bool
}

// Grid is the hours the owner can open: from Open up to Close in Zone, on the
// days of the week from First to Last, a week running from Monday to Sunday.
type Grid struct {
	Open, Close int
	First, Last time.Weekday
	Zone        *time.Location
}

// Notice is how soon a visitor can book: the first day is Days after today, by
// the calendar in Zone.
type Notice struct {
	Days int
	Zone *time.Location
}

// Met reports whether an hour from start is far enough ahead at now.
func (n Notice) Met(start, now time.Time) bool {
	return start.After(now) && !civil(start, n.Zone).Before(civil(now, n.Zone).AddDate(0, 0, n.Days))
}

// civil is the calendar date of t in l, as midnight UTC. Days are counted on it
// because every UTC day has 24 hours, whatever l's clocks do.
func civil(t time.Time, l *time.Location) time.Time {
	y, m, d := t.In(l).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// ID spells the hour that starts at t.
func ID(t time.Time) string { return t.UTC().Format(idLayout) }

// Parse reads an id, accepting only the spelling ID gives.
func Parse(id string) (time.Time, bool) {
	t, err := time.Parse(idLayout, id)
	if err != nil || ID(t) != id {
		return time.Time{}, false
	}
	return t, true
}

// maxZone is twice the longest name there is. Where the zones are files, extra
// slashes spell one of them at any length.
const maxZone = 64

// Zone returns the named zone, and false for a name that is not one.
func Zone(name string) (*time.Location, bool) {
	if name == "" || name == "Local" || len(name) > maxZone {
		return nil, false
	}
	l, err := time.LoadLocation(name)
	if err != nil {
		return nil, false
	}
	return l, true
}

// Name names a zone as a person says it.
func Name(l *time.Location) string {
	name := l.String()
	switch name {
	case "America/New_York":
		return EasternTime
	case "America/Chicago":
		return CentralTime
	case "America/Denver":
		return MountainTime
	case "America/Los_Angeles":
		return PacificTime
	}
	if place, ok := renamed[name]; ok {
		return place + CityTime
	}
	city := name[strings.LastIndexByte(name, '/')+1:]
	return strings.ReplaceAll(city, "_", " ") + CityTime
}

// At describes the time from start to end in l.
func At(start, end time.Time, l *time.Location) Moment {
	from, to := start.In(l), end.In(l)
	layout := "3:04"
	if from.Format("PM") != to.Format("PM") || !civil(from, l).Equal(civil(to, l)) {
		layout = clockLayout
	}
	return Moment{
		Date:  from.Format(dateLayout),
		Time:  from.Format(layout) + "–" + to.Format(clockLayout),
		Start: from.Format(clockLayout),
		Zone:  Name(l),
	}
}

// Ends describes the moment a hold ends in l, as seen at now.
func Ends(end, now time.Time, l *time.Location) Until {
	return Until{Time: end.In(l).Format(clockLayout), Tomorrow: Tomorrow(end, now, l)}
}

// LeftUntil describes how long is left at now until end. A few minutes short
// of two hours still reads as two hours, and the last minute as one.
func LeftUntil(end, now time.Time) Left {
	left := end.Sub(now)
	if left >= 110*time.Minute {
		return Left{Hours: 2}
	}
	minutes := max(int(left/time.Minute), 1)
	return Left{Hours: minutes / 60, Minutes: minutes % 60}
}

// Tomorrow reports whether t falls on the day after now's in l.
func Tomorrow(t, now time.Time, l *time.Location) bool {
	return civil(t, l).Equal(civil(now, l).AddDate(0, 0, 1))
}

// Choices lists the zones to choose from, shown being the one selected.
func Choices(shown *time.Location) []Choice {
	choices := []Choice{
		{ID: "America/New_York", Name: EasternTime},
		{ID: "America/Chicago", Name: CentralTime},
		{ID: "America/Denver", Name: MountainTime},
		{ID: "America/Los_Angeles", Name: PacificTime},
	}
	for i := range choices {
		if choices[i].ID == shown.String() {
			choices[i].Selected = true
			return choices
		}
	}
	return append(choices, Choice{ID: shown.String(), Name: Name(shown), Selected: true})
}

// Days returns the start of each day the owner can open hours on.
func (g Grid) Days(now time.Time) []time.Time {
	y, m, d := now.In(g.Zone).Date()
	var days []time.Time
	for i := range AheadDays + 1 {
		date := time.Date(y, m, d+i, 0, 0, 0, 0, time.UTC)
		if w := fromMonday(date.Weekday()); w < fromMonday(g.First) || w > fromMonday(g.Last) {
			continue
		}
		days = append(days, midnight(date, g.Zone))
	}
	return days
}

// fromMonday counts the days from a Monday to w.
func fromMonday(w time.Weekday) int { return (int(w) + 6) % 7 }

// earlier returns the first of the two moments the clock shows t's time where a
// change of the clock repeats it, which time.Date gives either of, and
// otherwise t.
func earlier(t time.Time) time.Time {
	change, _ := t.ZoneBounds()
	if change.IsZero() {
		return t
	}
	_, after := t.Zone()
	_, before := change.Add(-time.Second).Zone()
	if first := t.Add(time.Duration(after-before) * time.Second); first.Before(change) {
		return first
	}
	return t
}

// midnight is the start of date's day in l: where a change of the clock skips
// midnight itself, the first moment after it.
func midnight(date time.Time, l *time.Location) time.Time {
	y, m, d := date.Date()
	t := earlier(time.Date(y, m, d, 0, 0, 0, 0, l))
	for t.Day() != d {
		t = t.Add(time.Minute)
	}
	return t
}

// Hour returns the moment the wall clock shows hour on day's date, the earlier
// when it does so twice, and false when it never does.
func (g Grid) Hour(day time.Time, hour int) (time.Time, bool) {
	if hour < 0 || hour > 23 {
		return time.Time{}, false
	}
	y, m, d := day.Date()
	t := time.Date(y, m, d, hour, 0, 0, 0, g.Zone)
	if t.Day() != d || t.Hour() != hour || t.Minute() != 0 || t.Second() != 0 {
		return time.Time{}, false
	}
	return earlier(t), true
}

// CanOpen reports whether t is an hour the owner can open at now.
func (g Grid) CanOpen(t, now time.Time) bool {
	if !t.After(now) {
		return false
	}
	for _, day := range g.Days(now) {
		for h := g.Open; h < g.Close; h++ {
			if at, ok := g.Hour(day, h); ok && at.Equal(t) {
				return true
			}
		}
	}
	return false
}
