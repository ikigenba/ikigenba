package pages

import (
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// The comment that opens each template under assets/ says what its data means.

// site is what every page takes.
type site struct {
	Owner settings.Owner
	Year  int
}

// linkPage is the data of expired and notfound.
type linkPage struct {
	site
	CalendarURL string
}

type cancelledPage struct {
	linkPage
	WasScheduled bool
}

type notOwnerPage struct {
	site
	Email, CalendarURL string
}

type calendarPage struct {
	site
	ZoneURL    string
	ZoneChosen bool
	Zones      []when.Choice
	Weekdays   []string
	Weeks      []calendarWeek
	JustTaken  bool
}

type calendarWeek struct{ Days []calendarDay }

type calendarDay struct {
	Weekday, Date string
	Slots         []slot
}

type slot struct{ Time, URL string }

type detailsPage struct {
	site
	When                   when.Moment
	CalendarURL, SubmitURL string
	fields
	problems
}

// fields is what the details form holds.
type fields struct{ Name, Email, Phone, Note string }

// problems is why the details form is shown again.
type problems struct{ NameMissing, EmailInvalid, OverLimit bool }

type checkEmailPage struct {
	site
	When          when.Moment
	Until         when.Until
	Email, FixURL string
}

type confirmPage struct {
	site
	When                               when.Moment
	Until                              when.Until
	ConfirmURL, CancelURL, CalendarURL string
	Failed, Unavailable                bool
}

type scheduledPage struct {
	site
	When                         when.Moment
	MeetURL, MeetText, ManageURL string
}

type managePage struct {
	site
	When      when.Moment
	CancelURL string
}

type ownerPage struct {
	site
	Zone, TimesURL, Google string
	Weeks                  []ownerWeek
}

type ownerWeek struct {
	ID       string
	Days     []ownerDay
	Hours    []ownerRow
	Selected *person
}

type ownerDay struct {
	Weekday, Month string
	Day            int
}

type ownerRow struct {
	Hour  string
	Cells []cell
}

type cell struct {
	State, ID string
	When      when.Moment
	Name, URL string
	Selected  bool
	NotSent   bool
}

// person is the call whose details are showing.
type person struct {
	Name, FirstName, Email, Phone, PhoneDial, Note string
	When                                           when.Moment
	Until                                          *when.Until
	NotSent                                        bool
	CancelURL                                      string
}
