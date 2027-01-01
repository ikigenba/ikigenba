package when_test

import (
	"slices"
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

// R-H9R4-L2DT
func TestIDs(t *testing.T) {
	start := time.Date(2027, 1, 4, 10, 0, 0, 0, zone(t, "America/Chicago"))
	if got := when.ID(start); got != "2027-01-04T16:00:00Z" {
		t.Fatal(got)
	}
	if got, ok := when.Parse("2027-01-04T16:00:00Z"); !ok || !got.Equal(start) || got.Location() != time.UTC {
		t.Fatal(got, ok)
	}
	for _, id := range []string{
		"", "2027-01-04T16:00:00", "2027-01-04T16:00:00+00:00", "2027-01-04T10:00:00-06:00", "2027-01-04T16:00:00.000Z",
		"2027-01-04t16:00:00z", " 2027-01-04T16:00:00Z", "2027-01-04T9:00:00Z", "12027-01-04T16:00:00Z",
		"2027-02-29T16:00:00Z", "2027-01-04T24:00:00Z",
	} {
		if got, ok := when.Parse(id); ok || !got.IsZero() {
			t.Errorf("%q parsed as %v %v", id, got, ok)
		}
	}
}

// R-6VEM-8E2J
func TestZone(t *testing.T) {
	// Whether a name with more slashes is found depends on where the zones are.
	slashes := func(n int) string { return "America" + strings.Repeat("/", n) + "Chicago" }
	for _, name := range []string{"America/Chicago", "UTC", "America/Nowhere", slashes(64 - len("AmericaChicago"))} {
		want, err := time.LoadLocation(name)
		l, ok := when.Zone(name)
		if ok != (err == nil) || ok && l.String() != want.String() || !ok && l != nil {
			t.Errorf("%s: %v %v", name, l, ok)
		}
	}
	for _, name := range []string{"", "Local", slashes(65 - len("AmericaChicago"))} {
		if l, ok := when.Zone(name); ok || l != nil {
			t.Errorf("%q: %v %v", name, l, ok)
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

// R-4O13-PNML
func TestAt(t *testing.T) {
	for _, tc := range []struct {
		zone       string
		start, end time.Time
		want       when.Moment
	}{
		{"America/Chicago", utc(1, 4, 16, 0), utc(1, 4, 17, 0), when.Moment{Date: "Monday, January 4", Time: "10:00–11:00 AM", Start: "10:00 AM", Zone: when.CentralTime}},
		{"America/Chicago", utc(1, 4, 17, 0), utc(1, 4, 18, 0), when.Moment{Date: "Monday, January 4", Time: "11:00 AM–12:00 PM", Start: "11:00 AM", Zone: when.CentralTime}},
		{"America/Chicago", utc(1, 4, 20, 0), utc(1, 4, 20, 45), when.Moment{Date: "Monday, January 4", Time: "2:00–2:45 PM", Start: "2:00 PM", Zone: when.CentralTime}},
		// Another day in UTC alone.
		{"America/Chicago", utc(1, 4, 23, 0), utc(1, 5, 1, 30), when.Moment{Date: "Monday, January 4", Time: "5:00–7:30 PM", Start: "5:00 PM", Zone: when.CentralTime}},
		// Another day, and the same half of it.
		{"America/Chicago", utc(1, 5, 5, 0), utc(1, 6, 4, 0), when.Moment{Date: "Monday, January 4", Time: "11:00 PM–10:00 PM", Start: "11:00 PM", Zone: when.CentralTime}},
		{"America/New_York", utc(1, 5, 4, 0), utc(1, 5, 5, 0), when.Moment{Date: "Monday, January 4", Time: "11:00 PM–12:00 AM", Start: "11:00 PM", Zone: when.EasternTime}},
		// The clock skips from 2 to 3 within the hour.
		{"America/Chicago", utc(3, 14, 7, 0), utc(3, 14, 8, 0), when.Moment{Date: "Sunday, March 14", Time: "1:00–3:00 AM", Start: "1:00 AM", Zone: when.CentralTime}},
	} {
		if got := when.At(tc.start, tc.end, zone(t, tc.zone)); got != tc.want {
			t.Errorf("%v to %v in %s: %+v, want %+v", tc.start, tc.end, tc.zone, got, tc.want)
		}
	}
}

// The other tests use the other functions and methods the requirement declares.
//
// R-4LLA-Y457
func TestTomorrowAndEnds(t *testing.T) {
	end := utc(1, 5, 6, 30)
	for _, tc := range []struct {
		zone string
		now  time.Time
		want when.Until
	}{
		{"America/Chicago", utc(1, 5, 4, 30), when.Until{Time: "12:30 AM", Tomorrow: true}},
		{"America/Chicago", utc(1, 4, 6, 0), when.Until{Time: "12:30 AM", Tomorrow: true}},
		{"America/Chicago", utc(1, 5, 6, 0), when.Until{Time: "12:30 AM"}},
		{"America/Phoenix", utc(1, 5, 4, 30), when.Until{Time: "11:30 PM"}},
		{"Australia/Adelaide", utc(1, 4, 12, 0), when.Until{Time: "5:00 PM", Tomorrow: true}},
		{"America/Chicago", utc(1, 4, 5, 0), when.Until{Time: "12:30 AM"}},  // January 3 there, two days before
		{"America/Chicago", utc(1, 6, 12, 0), when.Until{Time: "12:30 AM"}}, // January 6 there, the day after
	} {
		l := zone(t, tc.zone)
		if got := when.Tomorrow(end, tc.now, l); got != tc.want.Tomorrow {
			t.Errorf("Tomorrow in %s at %v: %v", tc.zone, tc.now, got)
		}
		if got := when.Ends(end, tc.now, l); got != tc.want {
			t.Errorf("Ends in %s at %v: %+v, want %+v", tc.zone, tc.now, got, tc.want)
		}
	}
	chicago := zone(t, "America/Chicago")
	for _, tc := range []struct {
		day, now time.Time
		want     bool
	}{
		{utc(11, 8, 6, 0), utc(11, 7, 5, 0), true},    // after a day of 25 hours
		{utc(2, 1, 18, 0), utc(1, 31, 18, 0), true},   // the first of the next month
		{utc(13, 1, 18, 0), utc(12, 31, 18, 0), true}, // January 1, 2028
		{utc(2, 5, 18, 0), utc(1, 4, 18, 0), false},   // a month and a day on
		{utc(13, 5, 18, 0), utc(1, 4, 18, 0), false},  // a year and a day on
	} {
		if got, until := when.Tomorrow(tc.day, tc.now, chicago), when.Ends(tc.day, tc.now, chicago); got != tc.want || until.Tomorrow != tc.want {
			t.Errorf("%v at %v: Tomorrow %v, Ends %+v", tc.day, tc.now, got, until)
		}
	}
}

// R-78TI-FV86
func TestLeftUntil(t *testing.T) {
	now := utc(1, 4, 16, 0)
	for left, want := range map[time.Duration]when.Left{
		3 * time.Hour:       {Hours: 2},
		110 * time.Minute:   {Hours: 2},
		110*time.Minute - 1: {Hours: 1, Minutes: 49},
		60 * time.Minute:    {Hours: 1},
		60*time.Minute - 1:  {Minutes: 59},
		30 * time.Second:    {Minutes: 1},
		-3 * time.Hour:      {Minutes: 1},
	} {
		if got := when.LeftUntil(now.Add(left), now); got != want {
			t.Errorf("%v: %+v, want %+v", left, got, want)
		}
	}
}

// R-I3Q0-LDLC
func TestChoices(t *testing.T) {
	four := []when.Choice{
		{ID: "America/New_York", Name: when.EasternTime},
		{ID: "America/Chicago", Name: when.CentralTime},
		{ID: "America/Denver", Name: when.MountainTime},
		{ID: "America/Los_Angeles", Name: when.PacificTime},
	}
	for i, choice := range four {
		want := slices.Clone(four)
		want[i].Selected = true
		got := when.Choices(zone(t, choice.ID))
		if !slices.Equal(got, want) {
			t.Errorf("%s: %+v", choice.ID, got)
		}
		// What a caller does to one answer never shows in the next.
		clear(got)
	}
	want := append(slices.Clone(four), when.Choice{ID: "America/Phoenix", Name: when.Name(zone(t, "America/Phoenix")), Selected: true})
	if got := when.Choices(zone(t, "America/Phoenix")); !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}

// R-7DP3-YY6Y
func TestHour(t *testing.T) {
	for _, tc := range []struct {
		zone string
		day  time.Time // only its date counts
		hour int
		want time.Time // zero when the clock never shows the hour
	}{
		{"America/Chicago", utc(3, 12, 0, 0), 10, utc(3, 12, 16, 0)},
		{"America/Chicago", utc(3, 14, 23, 0), 10, utc(3, 14, 15, 0)}, // the day the clock goes forward
		{"America/Chicago", utc(3, 14, 0, 0), 2, time.Time{}},
		{"Australia/Lord_Howe", utc(10, 3, 0, 0), 2, time.Time{}},  // there only 2:00 to 2:29 are skipped
		{"America/Chicago", utc(11, 7, 0, 0), 1, utc(11, 7, 6, 0)}, // shown twice, as in London
		{"Europe/London", utc(10, 31, 0, 0), 1, utc(10, 31, 0, 0)},
		{"America/Chicago", utc(11, 7, 0, 0), 2, utc(11, 7, 8, 0)},
		{"America/Chicago", utc(1, 4, 0, 0), 24, time.Time{}},
		{"America/Chicago", utc(1, 4, 0, 0), -1, time.Time{}},
	} {
		got, ok := when.Grid{Zone: zone(t, tc.zone)}.Hour(tc.day, tc.hour)
		if !got.Equal(tc.want) || ok == tc.want.IsZero() {
			t.Errorf("hour %d on %v in %s: %v %v", tc.hour, tc.day, tc.zone, got, ok)
		}
	}
}

// R-1XXJ-C3DC
func TestDays(t *testing.T) {
	chicago := zone(t, "America/Chicago")
	// Sunday evening in Chicago, already Monday in UTC. The last day, 21 days
	// on, is a Sunday too, and daylight saving starts in between.
	now := utc(3, 1, 3, 0)
	for _, tc := range []struct {
		first, last time.Weekday
		want        []string
	}{
		{time.Tuesday, time.Wednesday, []string{"Tue 03-02", "Wed 03-03", "Tue 03-09", "Wed 03-10", "Tue 03-16", "Wed 03-17"}},
		// The week runs from Monday to Sunday, so Sunday is its last day.
		{time.Saturday, time.Sunday, []string{"Sun 02-28", "Sat 03-06", "Sun 03-07", "Sat 03-13", "Sun 03-14", "Sat 03-20", "Sun 03-21"}},
	} {
		var got []string
		for _, day := range (when.Grid{First: tc.first, Last: tc.last, Zone: chicago}).Days(now) {
			got = append(got, day.In(chicago).Format("Mon 01-02"))
			if clock := day.In(chicago).Format(time.TimeOnly); clock != "00:00:00" {
				t.Errorf("%v begins at %s", day, clock)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%v to %v: %v", tc.first, tc.last, got)
		}
	}
	// The first moment of a day whose midnight the clock skips, and of one whose
	// midnight it shows twice.
	for name, first := range map[string]time.Time{"America/Santiago": utc(9, 5, 4, 0), "America/Havana": utc(11, 7, 4, 0)} {
		g := when.Grid{First: time.Monday, Last: time.Sunday, Zone: zone(t, name)}
		if days := g.Days(first.Add(-12 * time.Hour)); len(days) != when.AheadDays+1 || !days[1].Equal(first) {
			t.Errorf("%s: %v", name, days)
		}
	}
}

// R-1XXJ-C3DC
func TestCanOpen(t *testing.T) {
	chicago := zone(t, "America/Chicago")
	at := func(m time.Month, d, h, minute int) time.Time { return time.Date(2027, m, d, h, minute, 0, 0, chicago) }
	office := when.Grid{Open: 9, Close: 17, First: time.Monday, Last: time.Friday, Zone: chicago}
	always := when.Grid{Open: 0, Close: 24, First: time.Monday, Last: time.Sunday, Zone: chicago}
	monday, saturday := at(1, 4, 12, 0), at(11, 6, 12, 0)
	for _, tc := range []struct {
		g      when.Grid
		t, now time.Time
		want   bool
	}{
		{office, at(1, 4, 13, 0), monday, true},
		{office, at(1, 5, 9, 0).UTC(), monday, true},
		{office, at(1, 5, 16, 0), monday, true},
		{office, at(1, 25, 9, 0), monday, true}, // 21 days on
		{office, at(1, 4, 11, 0), monday, false},
		{office, at(1, 4, 12, 0), monday, false},
		{office, at(1, 5, 8, 0), monday, false},
		{office, at(1, 5, 17, 0), monday, false},
		{office, at(1, 5, 9, 30), monday, false},
		{office, at(1, 9, 10, 0), monday, false}, // a Saturday
		{office, at(1, 26, 9, 0), monday, false},
		{always, utc(11, 7, 6, 0), saturday, true},
		{always, utc(11, 7, 7, 0), saturday, false}, // 1 AM the second time
	} {
		if got := tc.g.CanOpen(tc.t, tc.now); got != tc.want {
			t.Errorf("%v at %v: %v", tc.t, tc.now, got)
		}
	}
}

// R-JI3K-9LN1
func TestNotice(t *testing.T) {
	// Assigning to an unnamed struct holds the fields to these names, types and order.
	var fields struct {
		Days int
		Zone *time.Location
	} = when.Notice{Days: 2}
	if fields.Days != 2 || fields.Zone != nil {
		t.Fatal(fields)
	}
	chicago, tokyo := zone(t, "America/Chicago"), zone(t, "Asia/Tokyo")
	at := func(m time.Month, d, h int) time.Time { return time.Date(2027, m, d, h, 0, 0, 0, chicago) }
	noon := at(1, 5, 12)
	for _, tc := range []struct {
		days       int
		start, now time.Time
		want       bool
	}{
		{2, at(1, 7, 0), at(1, 6, 0).Add(-time.Second), true},
		{2, at(1, 7, 23), at(1, 6, 0), false},
		{2, at(3, 15, 0), at(3, 13, 23), true},  // over a day of 23 hours
		{2, at(11, 7, 23), at(11, 6, 0), false}, // on a day of 25 hours
		{0, noon.Add(time.Second), noon, true},
		{0, noon, noon, false},
		{0, at(1, 5, 11), noon, false},
	} {
		n := when.Notice{Days: tc.days, Zone: chicago}
		for _, l := range []*time.Location{chicago, tokyo} {
			if got := n.Met(tc.start.In(l), tc.now.In(l)); got != tc.want {
				t.Errorf("%d days, %v at %v: %v", tc.days, tc.start.In(l), tc.now.In(l), got)
			}
		}
	}
}
