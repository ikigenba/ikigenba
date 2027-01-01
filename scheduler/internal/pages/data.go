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

// linkPage is the data of a page that leads to nothing but the calendar.
type linkPage struct {
	site
	CalendarURL string
}

type ownerPage struct {
	site
	Zone, TimesURL, Calendar, Gmail string
	Outcome                         *outcome
	Weeks                           []ownerWeek
}

// outcome is what became of something the owner pressed.
type outcome struct {
	Action, Result string
	Hours          []when.Moment
	Name           string
	When           when.Moment
	Hidden         bool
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
	Busy      bool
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
	Outcome                                        *outcome
	MoveURL, LengthURL, CancelURL                  string
	MoveDate, MoveFirst                            string
	MoveHours                                      []moveHour
	Lengths                                        []length
}

// moveHour is an hour of the day a call can be moved to.
type moveHour struct {
	Value, Hour string
	Selected    bool
}

// length is a length a call can have.
type length struct {
	Value, Hours, Minutes int
	Selected              bool
}
