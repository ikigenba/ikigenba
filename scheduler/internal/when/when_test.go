package when_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// utc is a moment of 2027.
func utc(m time.Month, d, h, minute int) time.Time {
	return time.Date(2027, m, d, h, minute, 0, 0, time.UTC)
}

// R-W4PJ-UN16
func TestTypesAndWords(t *testing.T) {
	const ahead int = when.AheadDays
	if ahead != 21 {
		t.Fatal(ahead)
	}
	// Assigning to an unnamed struct holds the fields to these names, types and order.
	var moment struct{ Date, Time, Start, Zone string } = when.Moment{}
	var until struct {
		Time     string
		Tomorrow bool
	} = when.Until{}
	var left struct{ Hours, Minutes int } = when.Left{}
	var choice struct {
		ID, Name string
		Selected bool
	} = when.Choice{}
	var grid struct {
		Open, Close int
		First, Last time.Weekday
		Zone        *time.Location
	} = when.Grid{}
	if moment.Date != "" || until.Tomorrow || left.Hours != 0 || choice.Selected || grid.Zone != nil {
		t.Fatal("zero values")
	}
	const words = when.EasternTime + when.CentralTime + when.MountainTime + when.PacificTime + when.CityTime
	if strings.Contains(words, "\n") {
		t.Fatal("a word holds a newline")
	}
	for _, w := range []string{when.EasternTime, when.CentralTime, when.MountainTime, when.PacificTime, when.CityTime} {
		if w == "" {
			t.Fatal("an empty word")
		}
	}
}

// R-HV6P-WZEH
func TestIDs(t *testing.T) {
	start := time.Date(2027, 1, 4, 10, 0, 0, 0, zone(t, "America/Chicago"))
	if got := when.ID(start); got != "2027-01-04T16:00:00Z" {
		t.Fatal(got)
	}
	got, ok := when.Parse("2027-01-04T16:00:00Z")
	if !ok || !got.Equal(start) || got.Location() != time.UTC {
		t.Fatal(got, ok)
	}
	if got, ok := when.Parse("2028-02-29T23:59:59Z"); !ok || !got.Equal(time.Date(2028, 2, 29, 23, 59, 59, 0, time.UTC)) {
		t.Fatal(got, ok)
	}
	for _, id := range []string{
		"", "x", "2027-01-04", "2027-01-04T16:00Z", "2027-01-04T16:00:00", "2027-01-04T16:00:00+00:00",
		"2027-01-04T10:00:00-06:00", "2027-01-04T16:00:00.5Z", "2027-01-04T16:00:00.000Z", "2027-01-04T16:00:00,0Z",
		"2027-01-04t16:00:00z", "2027-01-04 16:00:00Z", " 2027-01-04T16:00:00Z", "2027-01-04T16:00:00Z ",
		"2027-1-4T16:00:00Z", "2027-01-04T9:00:00Z", "2027-02-29T16:00:00Z", "2027-01-04T24:00:00Z", "2027-01-04T16:00:60Z",
	} {
		if got, ok := when.Parse(id); ok {
			t.Errorf("%q parsed as %v", id, got)
		}
	}
}

// R-7J1W-0KGA
func TestZone(t *testing.T) {
	for _, name := range []string{"America/Chicago", "America/Phoenix", "Europe/London", "UTC"} {
		l, ok := when.Zone(name)
		if !ok || l == nil || l.String() != name {
			t.Fatalf("%s: %v %v", name, l, ok)
		}
		at := utc(7, 1, 12, 0)
		if at.In(l).Format(time.RFC3339) != at.In(zone(t, name)).Format(time.RFC3339) {
			t.Fatalf("%s is another zone", name)
		}
	}
	for _, name := range []string{"", "Local", "America/Nowhere", "../etc/passwd", "Central Time"} {
		if l, ok := when.Zone(name); ok || l != nil {
			t.Fatalf("%q: %v %v", name, l, ok)
		}
	}

	// Whether a name with more slashes is found depends on where the zones are.
	slashes := func(n int) string { return "America" + strings.Repeat("/", n) + "Chicago" }
	longest := slashes(50)
	want, err := time.LoadLocation(longest)
	l, ok := when.Zone(longest)
	if len(longest) != 64 || ok != (err == nil) || ok && l.String() != want.String() || !ok && l != nil {
		t.Fatalf("%d bytes: %v %v", len(longest), l, ok)
	}
	for _, name := range []string{slashes(51), slashes(4000)} {
		if l, ok := when.Zone(name); ok || l != nil {
			t.Fatalf("%d bytes: %v %v", len(name), l, ok)
		}
	}
}

// R-QBUE-OPUJ
func TestName(t *testing.T) {
	for name, want := range map[string]string{
		"America/New_York":               when.EasternTime,
		"America/Chicago":                when.CentralTime,
		"America/Denver":                 when.MountainTime,
		"America/Los_Angeles":            when.PacificTime,
		"America/Phoenix":                "Phoenix" + when.CityTime,
		"America/Port_of_Spain":          "Port of Spain" + when.CityTime,
		"America/Argentina/Buenos_Aires": "Buenos Aires" + when.CityTime,
		"UTC":                            "UTC" + when.CityTime,
		"Africa/Asmera":                  "Asmara" + when.CityTime,
		"America/Godthab":                "Nuuk" + when.CityTime,
		"Asia/Ashkhabad":                 "Ashgabat" + when.CityTime,
		"Asia/Calcutta":                  "Kolkata" + when.CityTime,
		"Asia/Chungking":                 "Chongqing" + when.CityTime,
		"Asia/Dacca":                     "Dhaka" + when.CityTime,
		"Asia/Katmandu":                  "Kathmandu" + when.CityTime,
		"Asia/Macao":                     "Macau" + when.CityTime,
		"Asia/Rangoon":                   "Yangon" + when.CityTime,
		"Asia/Saigon":                    "Ho Chi Minh City" + when.CityTime,
		"Asia/Ho_Chi_Minh":               "Ho Chi Minh City" + when.CityTime,
		"Asia/Thimbu":                    "Thimphu" + when.CityTime,
		"Asia/Ujung_Pandang":             "Makassar" + when.CityTime,
		"Asia/Ulan_Bator":                "Ulaanbaatar" + when.CityTime,
		"Atlantic/Faeroe":                "Faroe" + when.CityTime,
		"Europe/Kiev":                    "Kyiv" + when.CityTime,
		"Pacific/Ponape":                 "Pohnpei" + when.CityTime,
		"Pacific/Truk":                   "Chuuk" + when.CityTime,
	} {
		if got := when.Name(zone(t, name)); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// R-HYUF-2AMK
func TestAt(t *testing.T) {
	for _, tc := range []struct {
		zone string
		at   time.Time
		want when.Moment
	}{
		{"America/Chicago", utc(1, 4, 16, 0), when.Moment{Date: "Monday, January 4", Time: "10:00–11:00 AM", Start: "10:00 AM", Zone: when.CentralTime}},
		{"America/Chicago", utc(1, 4, 17, 0), when.Moment{Date: "Monday, January 4", Time: "11:00 AM–12:00 PM", Start: "11:00 AM", Zone: when.CentralTime}},
		{"America/Chicago", utc(1, 4, 18, 0), when.Moment{Date: "Monday, January 4", Time: "12:00–1:00 PM", Start: "12:00 PM", Zone: when.CentralTime}},
		{"America/New_York", utc(1, 5, 4, 0), when.Moment{Date: "Monday, January 4", Time: "11:00 PM–12:00 AM", Start: "11:00 PM", Zone: when.EasternTime}},
		{"Asia/Kolkata", utc(1, 4, 20, 0), when.Moment{Date: "Tuesday, January 5", Time: "1:30–2:30 AM", Start: "1:30 AM", Zone: "Kolkata" + when.CityTime}},
	} {
		if got := when.At(tc.at, zone(t, tc.zone)); got != tc.want {
			t.Errorf("%v in %s: %+v, want %+v", tc.at, tc.zone, got, tc.want)
		}
	}
}

// R-W5XG-8ERV
func TestEnds(t *testing.T) {
	end := utc(1, 5, 6, 30)
	for _, tc := range []struct {
		zone string
		now  time.Time
		want when.Until
	}{
		{"America/Chicago", utc(1, 5, 4, 30), when.Until{Time: "12:30 AM", Tomorrow: true}},
		{"America/Chicago", utc(1, 5, 6, 0), when.Until{Time: "12:30 AM"}},
		{"America/Phoenix", utc(1, 5, 4, 30), when.Until{Time: "11:30 PM"}},
		{"America/Chicago", utc(1, 4, 5, 0), when.Until{Time: "12:30 AM"}},  // January 3 there, two days before
		{"America/Chicago", utc(1, 6, 12, 0), when.Until{Time: "12:30 AM"}}, // January 6 there, the day after
	} {
		if got := when.Ends(end, tc.now, zone(t, tc.zone)); got != tc.want {
			t.Errorf("%s at %v: %+v, want %+v", tc.zone, tc.now, got, tc.want)
		}
	}
}

// R-W75C-M6IK
func TestLeftUntil(t *testing.T) {
	now := utc(1, 4, 16, 0)
	for left, want := range map[time.Duration]when.Left{
		3 * time.Hour:                   {Hours: 2},
		2 * time.Hour:                   {Hours: 2},
		110 * time.Minute:               {Hours: 2},
		110*time.Minute - 1:             {Hours: 1, Minutes: 49},
		110*time.Minute - time.Second:   {Hours: 1, Minutes: 49},
		61 * time.Minute:                {Hours: 1, Minutes: 1},
		60 * time.Minute:                {Hours: 1},
		60*time.Minute - time.Second:    {Minutes: 59},
		40*time.Minute + 59*time.Second: {Minutes: 40},
		2 * time.Minute:                 {Minutes: 2},
		time.Minute:                     {Minutes: 1},
		30 * time.Second:                {Minutes: 1},
		0:                               {Minutes: 1},
		-3 * time.Hour:                  {Minutes: 1},
	} {
		if got := when.LeftUntil(now.Add(left), now); got != want {
			t.Errorf("%v: %+v, want %+v", left, got, want)
		}
	}
}

// R-I2I4-7LUN
func TestTomorrow(t *testing.T) {
	chicago := zone(t, "America/Chicago")
	local := func(m time.Month, d, h, minute int) time.Time { return time.Date(2027, m, d, h, minute, 0, 0, chicago) }
	for _, tc := range []struct {
		name   string
		t, now time.Time
		l      *time.Location
		want   bool
	}{
		{"a minute over midnight", local(1, 5, 0, 1), local(1, 4, 23, 59), chicago, true},
		{"nearly two days", local(1, 5, 23, 59), local(1, 4, 0, 0), chicago, true},
		{"the same day", local(1, 4, 23, 59), local(1, 4, 0, 0), chicago, false},
		{"two days after", local(1, 6, 0, 0), local(1, 4, 23, 59), chicago, false},
		{"the day before", local(1, 3, 12, 0), local(1, 4, 12, 0), chicago, false},
		{"a month on, one day later in it", local(2, 5, 12, 0), local(1, 4, 12, 0), chicago, false},
		{"over the end of a month", local(2, 1, 9, 0), local(1, 31, 9, 0), chicago, true},
		{"over the end of a year", time.Date(2028, 1, 1, 9, 0, 0, 0, chicago), local(12, 31, 9, 0), chicago, true},
		{"over a day of 23 hours", local(3, 15, 0, 0), local(3, 14, 0, 0), chicago, true},
		{"over a day of 25 hours", local(11, 8, 0, 0), local(11, 7, 0, 0), chicago, true},
		{"one day in Chicago", utc(1, 5, 5, 0), utc(1, 4, 20, 0), chicago, false},
		{"two days in UTC", utc(1, 5, 5, 0), utc(1, 4, 20, 0), time.UTC, true},
	} {
		if got := when.Tomorrow(tc.t, tc.now, tc.l); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

// R-I3Q0-LDLC
func TestChoices(t *testing.T) {
	want := func(selected string) []when.Choice {
		return []when.Choice{
			{ID: "America/New_York", Name: when.EasternTime, Selected: selected == "America/New_York"},
			{ID: "America/Chicago", Name: when.CentralTime, Selected: selected == "America/Chicago"},
			{ID: "America/Denver", Name: when.MountainTime, Selected: selected == "America/Denver"},
			{ID: "America/Los_Angeles", Name: when.PacificTime, Selected: selected == "America/Los_Angeles"},
		}
	}
	for _, name := range []string{"America/New_York", "America/Chicago", "America/Denver", "America/Los_Angeles"} {
		got := when.Choices(zone(t, name))
		if !reflect.DeepEqual(got, want(name)) {
			t.Fatalf("%s: %+v", name, got)
		}
		// What a caller does to one answer never shows in the next.
		got[0] = when.Choice{}
	}
	phoenix := append(want(""), when.Choice{ID: "America/Phoenix", Name: "Phoenix" + when.CityTime, Selected: true})
	for range 2 {
		if got := when.Choices(zone(t, "America/Phoenix")); !reflect.DeepEqual(got, phoenix) {
			t.Fatalf("%+v", got)
		}
	}
	// A zone sent under an old name keeps it as its id.
	calcutta := append(want(""), when.Choice{ID: "Asia/Calcutta", Name: "Kolkata" + when.CityTime, Selected: true})
	if got := when.Choices(zone(t, "Asia/Calcutta")); !reflect.DeepEqual(got, calcutta) {
		t.Fatalf("%+v", got)
	}
}

// R-E6GD-NXO2
func TestGridDaysAndHours(t *testing.T) {
	chicago := zone(t, "America/Chicago")
	g := when.Grid{Open: 9, Close: 17, First: time.Monday, Last: time.Friday, Zone: chicago}
	dates := func(g when.Grid, now time.Time) []string {
		var got []string
		for _, day := range g.Days(now) {
			if day.Location() != chicago || !day.Equal(time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, chicago)) {
				t.Fatalf("not midnight in the zone: %v", day)
			}
			got = append(got, day.Format("Mon 01-02"))
		}
		return got
	}
	// Sunday evening in Chicago, already Monday in UTC. The last day, 21 days
	// on, is a Sunday too, and daylight saving starts in between.
	want := []string{
		"Mon 03-01", "Tue 03-02", "Wed 03-03", "Thu 03-04", "Fri 03-05",
		"Mon 03-08", "Tue 03-09", "Wed 03-10", "Thu 03-11", "Fri 03-12",
		"Mon 03-15", "Tue 03-16", "Wed 03-17", "Thu 03-18", "Fri 03-19",
	}
	if got := dates(g, utc(3, 1, 3, 0)); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	// From a weekday, today and the day 21 days on are both among them.
	if got := dates(g, time.Date(2027, 3, 1, 23, 59, 0, 0, chicago)); !reflect.DeepEqual(got, append(want, "Mon 03-22")) {
		t.Fatal(got)
	}
	// The week runs from Monday to Sunday, so Sunday is the last day of a range.
	sunday := utc(3, 1, 3, 0)
	for _, tc := range []struct {
		first, last time.Weekday
		want        []string
	}{
		{time.Monday, time.Sunday, []string{
			"Sun 02-28", "Mon 03-01", "Tue 03-02", "Wed 03-03", "Thu 03-04", "Fri 03-05", "Sat 03-06",
			"Sun 03-07", "Mon 03-08", "Tue 03-09", "Wed 03-10", "Thu 03-11", "Fri 03-12", "Sat 03-13",
			"Sun 03-14", "Mon 03-15", "Tue 03-16", "Wed 03-17", "Thu 03-18", "Fri 03-19", "Sat 03-20", "Sun 03-21",
		}},
		{time.Saturday, time.Sunday, []string{"Sun 02-28", "Sat 03-06", "Sun 03-07", "Sat 03-13", "Sun 03-14", "Sat 03-20", "Sun 03-21"}},
		{time.Sunday, time.Sunday, []string{"Sun 02-28", "Sun 03-07", "Sun 03-14", "Sun 03-21"}},
		{time.Tuesday, time.Wednesday, []string{"Tue 03-02", "Wed 03-03", "Tue 03-09", "Wed 03-10", "Tue 03-16", "Wed 03-17"}},
	} {
		if got := dates(when.Grid{First: tc.first, Last: tc.last, Zone: chicago}, sunday); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v to %v: %v", tc.first, tc.last, got)
		}
	}

	monday := time.Date(2027, 1, 4, 0, 0, 0, 0, chicago)
	for hour, start := range map[int]time.Time{0: utc(1, 4, 6, 0), 9: utc(1, 4, 15, 0), 23: utc(1, 5, 5, 0)} {
		if got, ok := g.Hour(monday, hour); !ok || !got.Equal(start) {
			t.Fatalf("hour %d: %v %v", hour, got, ok)
		}
	}
	for _, hour := range []int{-1, 24, 25} {
		if got, ok := g.Hour(monday, hour); ok {
			t.Fatalf("hour %d: %v", hour, got)
		}
	}
	// 2 AM is skipped in Chicago; in Lord Howe 2:00 to 2:29 is, so 2:00 is never shown.
	if got, ok := g.Hour(time.Date(2027, 3, 14, 0, 0, 0, 0, chicago), 2); ok {
		t.Fatal(got)
	}
	howe := zone(t, "Australia/Lord_Howe")
	if got, ok := (when.Grid{Zone: howe}).Hour(time.Date(2026, 10, 4, 0, 0, 0, 0, howe), 2); ok {
		t.Fatal(got)
	}

	// An hour shown twice is the earlier one, east of Greenwich or west of it.
	for name, tc := range map[string]struct{ day, want time.Time }{
		"America/Chicago": {utc(11, 7, 0, 0), utc(11, 7, 6, 0)},
		"Europe/London":   {utc(10, 31, 0, 0), utc(10, 31, 0, 0)},
	} {
		l := zone(t, name)
		day := time.Date(2027, tc.day.Month(), tc.day.Day(), 0, 0, 0, 0, l)
		twice := when.Grid{Open: 0, Close: 24, First: time.Monday, Last: time.Sunday, Zone: l}
		if got, ok := twice.Hour(day, 1); !ok || !got.Equal(tc.want) {
			t.Errorf("hour 1 in %s: %v %v", name, got, ok)
		}
		before := tc.want.Add(-24 * time.Hour)
		if !twice.CanOpen(tc.want, before) || twice.CanOpen(tc.want.Add(time.Hour), before) {
			t.Errorf("%s opens another hour 1 than the earlier", name)
		}
		// The hour after it is shown once, two hours on.
		if got, ok := twice.Hour(day, 2); !ok || !got.Equal(tc.want.Add(2*time.Hour)) {
			t.Errorf("hour 2 in %s: %v %v", name, got, ok)
		}
	}

	now := time.Date(2027, 1, 4, 12, 0, 0, 0, chicago)
	for start, want := range map[time.Time]bool{
		utc(1, 5, 15, 0):                  true,  // 9 AM, the first hour
		utc(1, 5, 14, 0):                  false, // 8 AM
		utc(1, 5, 22, 0):                  true,  // 4 PM, the last hour
		utc(1, 5, 23, 0):                  false, // 5 PM, the closing hour
		utc(1, 4, 17, 0):                  false, // earlier today
		utc(1, 1, 17, 0):                  false, // a day gone by
		utc(1, 5, 15, 0).Add(time.Second): false,
	} {
		if got := g.CanOpen(start, now); got != want {
			t.Errorf("CanOpen(%v) = %v", start, got)
		}
	}
}

// R-I65T-CX2Q
func TestHourAcrossDaylightSaving(t *testing.T) {
	chicago := zone(t, "America/Chicago")
	g := when.Grid{Open: 9, Close: 17, Zone: chicago}
	for _, tc := range []struct{ day, want time.Time }{
		{time.Date(2027, 3, 12, 0, 0, 0, 0, chicago), utc(3, 12, 16, 0)},
		{time.Date(2027, 3, 15, 0, 0, 0, 0, chicago), utc(3, 15, 15, 0)},
		{time.Date(2027, 11, 5, 0, 0, 0, 0, chicago), utc(11, 5, 15, 0)},
		{time.Date(2027, 11, 8, 0, 0, 0, 0, chicago), utc(11, 8, 16, 0)},
		// The day of the change itself, whose midnight has the other offset.
		{time.Date(2027, 3, 14, 0, 0, 0, 0, chicago), utc(3, 14, 15, 0)},
	} {
		if got, ok := g.Hour(tc.day, 10); !ok || !got.Equal(tc.want) {
			t.Errorf("%v: %v %v, want %v", tc.day, got, ok, tc.want)
		}
	}
}

// R-CUWA-QVQZ
func TestCanOpen(t *testing.T) {
	chicago := zone(t, "America/Chicago")
	g := when.Grid{Open: 9, Close: 17, First: time.Monday, Last: time.Friday, Zone: chicago}
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, chicago)
	at := func(y int, m time.Month, d, h, minute int) time.Time {
		return time.Date(y, m, d, h, minute, 0, 0, chicago)
	}
	for _, start := range []time.Time{at(2026, 12, 28, 13, 0), at(2027, 1, 15, 16, 0), at(2027, 1, 18, 9, 0)} {
		if !g.CanOpen(start, now) || !g.CanOpen(start.UTC(), now.UTC()) {
			t.Errorf("%v cannot be opened", start)
		}
	}
	refused := []time.Time{at(2026, 12, 28, 12, 0), at(2027, 1, 19, 9, 0)}
	for d := range 22 {
		refused = append(refused, at(2026, 12, 28+d, 17, 0), at(2026, 12, 28+d, 9, 30))
	}
	for h := range 24 {
		refused = append(refused, at(2027, 1, 2, h, 0))
	}
	for _, start := range refused {
		if g.CanOpen(start, now) {
			t.Errorf("%v can be opened", start)
		}
	}

	g = when.Grid{Open: 0, Close: 24, First: time.Monday, Last: time.Sunday, Zone: chicago}
	for _, start := range []time.Time{at(2026, 12, 28, 13, 0), at(2027, 1, 2, 23, 0), at(2027, 1, 3, 0, 0)} {
		if !g.CanOpen(start, now) {
			t.Errorf("%v cannot be opened with every hour of every day", start)
		}
	}
}

// R-8ROF-9Z5K
func TestNotice(t *testing.T) {
	// Assigning to an unnamed struct holds the fields to these names, types and order.
	var fields struct {
		Days int
		Zone *time.Location
	} = when.Notice{Days: 2}
	if fields.Days != 2 || fields.Zone != nil {
		t.Fatal(fields)
	}
	chicago := zone(t, "America/Chicago")
	at := func(y int, m time.Month, d, h, minute, s int) time.Time {
		return time.Date(y, m, d, h, minute, s, 0, chicago)
	}
	lastOfTuesday, wednesday, noon := at(2026, 12, 29, 23, 59, 59), at(2026, 12, 30, 0, 0, 0), at(2026, 12, 29, 12, 0, 0)
	for _, tc := range []struct {
		days       int
		start, now time.Time
		want       bool
	}{
		{2, at(2026, 12, 31, 0, 0, 0), lastOfTuesday, true},
		{2, at(2026, 12, 30, 23, 0, 0), lastOfTuesday, false},
		{2, at(2026, 12, 31, 23, 0, 0), wednesday, false},
		{2, at(2027, 1, 1, 0, 0, 0), wednesday, true},
		{2, at(2026, 12, 1, 12, 0, 0), wednesday, false},
		{1, at(2026, 12, 30, 0, 0, 0), lastOfTuesday, true},
		{1, at(2026, 12, 30, 23, 0, 0), wednesday, false},
		{0, noon.Add(time.Second), noon, true},
		{0, noon, noon, false},
		{0, at(2026, 12, 29, 11, 0, 0), noon, false},
	} {
		if got := (when.Notice{Days: tc.days, Zone: chicago}).Met(tc.start, tc.now); got != tc.want {
			t.Errorf("%d days, %v at %v: %v", tc.days, tc.start, tc.now, got)
		}
	}
}

// R-92SS-U0H3
func TestNoticeAcrossDaylightSaving(t *testing.T) {
	chicago, santiago := zone(t, "America/Chicago"), zone(t, "America/Santiago")
	at := func(l *time.Location, m time.Month, d, h int) time.Time { return time.Date(2027, m, d, h, 0, 0, 0, l) }
	wholeDay := func(l *time.Location, m time.Month, d int) []time.Time {
		times := []time.Time{at(l, m, d+1, 0).Add(-time.Second)}
		for h := range 24 {
			times = append(times, at(l, m, d, h))
		}
		return times
	}
	for _, tc := range []struct {
		l     *time.Location
		nows  []time.Time
		start time.Time
		want  bool
	}{
		{chicago, wholeDay(chicago, 3, 13), at(chicago, 3, 15, 0), true},
		{chicago, wholeDay(chicago, 3, 13), at(chicago, 3, 14, 23), false},
		{chicago, wholeDay(chicago, 11, 6), at(chicago, 11, 8, 0), true},
		{chicago, wholeDay(chicago, 11, 6), at(chicago, 11, 7, 23), false},
		{santiago, []time.Time{at(santiago, 9, 3, 12)}, at(santiago, 9, 4, 23), false},
	} {
		for _, now := range tc.nows {
			if got := (when.Notice{Days: 2, Zone: tc.l}).Met(tc.start, now); got != tc.want {
				t.Errorf("%v at %v: %v", tc.start, now, got)
			}
		}
	}
}

// R-940P-7S7S
func TestNoticeInItsZone(t *testing.T) {
	chicago := zone(t, "America/Chicago")
	utc := func(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, time.UTC) }
	for _, tc := range []struct {
		zone       *time.Location
		start, now time.Time
		want       bool
	}{
		{chicago, utc(2026, 12, 31, 15), utc(2026, 12, 30, 3), true},
		{time.UTC, utc(2026, 12, 31, 15), utc(2026, 12, 30, 3), false},
		{chicago, utc(2027, 1, 1, 5), time.Date(2026, 12, 30, 0, 0, 0, 0, chicago), false},
	} {
		for _, l := range []*time.Location{time.UTC, chicago, zone(t, "Asia/Tokyo")} {
			if got := (when.Notice{Days: 2, Zone: tc.zone}).Met(tc.start.In(l), tc.now.In(l)); got != tc.want {
				t.Errorf("in %v, %v at %v: %v", tc.zone, tc.start.In(l), tc.now.In(l), got)
			}
		}
	}
}
