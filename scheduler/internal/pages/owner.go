package pages

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const (
	ownerPath      = "/owner"
	timesPath      = ownerPath + "/times"
	movePath       = ownerPath + "/move"
	lengthPath     = ownerPath + "/length"
	cancelCallPath = ownerPath + "/cancel"
)

// cellNone is the state of a cell with nothing opened that cannot be; the others
// are the engine's.
const cellNone = "none"

// admitOwner reports whether the owner himself sent the request, from this
// site, and otherwise answers it.
func (h *handler) admitOwner(w http.ResponseWriter, r *http.Request) bool {
	caller, _ := identity.FromContext(r.Context())
	switch {
	case caller.UserID == "":
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			redirect(w, http.StatusFound, urls.SignIn(r, h.cfg.ServicesPath))
		} else {
			redirect(w, http.StatusSeeOther, ownerPath)
		}
	case !h.cfg.Settings.IsOwner(caller):
		h.page(w, r, http.StatusForbidden, "not-owner", h.linkPage())
	case r.Method == http.MethodPost && !urls.SameOrigin(r):
		write(w, r, http.StatusForbidden, plainType, []byte(urls.CrossOrigin+"\n"))
	default:
		return true
	}
	return false
}

func (h *handler) getOwner(w http.ResponseWriter, r *http.Request) {
	now := h.cfg.Now()
	mondays := h.mondays(now)
	hours, google, err := h.cfg.Calls.Look(r.Context(), from(mondays, h.owner))
	if err != nil {
		h.wentWrong(w, r)
		return
	}
	query := r.URL.Query()
	weeks, selected := h.weeks(mondays, hours, query.Get("call"), now)
	out, err := h.outcome(r.Context(), query)
	if err != nil {
		h.wentWrong(w, r)
		return
	}
	data := ownerPage{
		site:     h.site(now),
		Zone:     when.Name(h.owner),
		TimesURL: timesPath,
		Calendar: google.Calendar.State,
		Gmail:    google.Gmail.State,
		Weeks:    weeks,
	}
	switch {
	case out == nil:
	case selected != nil && out.Action != actionOpen:
		selected.Outcome = out
	default:
		out.Hidden = out.Action != actionOpen
		data.Outcome = out
	}
	h.page(w, r, http.StatusOK, "owner", data)
}

// mondays are those of the weeks the screen shows.
func (h *handler) mondays(now time.Time) []time.Time {
	var mondays []time.Time
	for _, day := range h.grid.Days(now) {
		if m := monday(civil(day, h.owner)); len(mondays) == 0 || !m.Equal(mondays[len(mondays)-1]) {
			mondays = append(mondays, m)
		}
	}
	return mondays
}

// from is the midnight that begins the first Monday the screen shows.
func from(mondays []time.Time, zone *time.Location) time.Time {
	y, m, d := mondays[0].Date()
	return time.Date(y, m, d, 0, 0, 0, 0, zone)
}

// weeks lays hours out as the screen shows them, with the details of the booking
// call on the first week that shows it, which are returned too, nil for none.
func (h *handler) weeks(mondays []time.Time, hours []calls.Hour, call string, now time.Time) (weeks []ownerWeek, selected *person) {
	known := make(map[int64]calls.Hour, len(hours))
	for _, hour := range hours {
		known[hour.Start.Unix()] = hour
	}
	for _, m := range mondays {
		week, shown := h.ownerWeek(m, known, call, now)
		if shown != nil && selected == nil {
			selected = h.person(*shown, now)
			week.Selected = selected
		}
		weeks = append(weeks, week)
	}
	return weeks, selected
}

// ownerWeek lays one week out. shown is the booking call when the week shows it.
func (h *handler) ownerWeek(first time.Time, known map[int64]calls.Hour, call string, now time.Time) (week ownerWeek, shown *store.Booking) {
	week.ID = first.Format(time.DateOnly)
	var days []time.Time
	for i := afterMonday(h.grid.First); i <= afterMonday(h.grid.Last); i++ {
		date := first.AddDate(0, 0, i)
		days = append(days, date)
		week.Days = append(week.Days, ownerDay{Weekday: date.Weekday().String(), Month: date.Month().String(), Day: date.Day()})
	}
	for n := h.grid.Open; n < h.grid.Close; n++ {
		row := ownerRow{Hour: hourOfDay(n)}
		for _, day := range days {
			start, ok := h.grid.Hour(day, n)
			if !ok {
				row.Cells = append(row.Cells, cell{State: cellNone})
				continue
			}
			c := cell{ID: when.ID(start), When: h.hourAt(start)}
			hour, found := known[start.Unix()]
			switch {
			case found:
				c.State, c.Busy = hour.State, hour.Busy
			case h.grid.CanOpen(start, now):
				c.State = calls.Empty
			default:
				c.State = cellNone
			}
			if b := hour.Booking; b != nil {
				c.Name, c.NotSent, c.URL = b.Name, b.NotSent, callURL(ownerPath, b.ID)
				if b.ID == call {
					c.Selected, shown = true, b
				}
			}
			row.Cells = append(row.Cells, c)
		}
		week.Hours = append(week.Hours, row)
	}
	return week, shown
}

// hourAt describes the hour from start as the owner reads it.
func (h *handler) hourAt(start time.Time) when.Moment {
	return when.At(start, start.Add(time.Hour), h.owner)
}

// hourOfDay spells an hour of the day.
func hourOfDay(n int) string {
	return time.Date(2000, time.January, 1, n, 0, 0, 0, time.UTC).Format("3 PM")
}

// callURL is the address at path for the booking id.
func callURL(path, id string) string { return path + "?call=" + url.QueryEscape(id) }

func (h *handler) person(b store.Booking, now time.Time) *person {
	p := &person{
		Name:      b.Name,
		Email:     b.Email,
		Phone:     b.Phone,
		PhoneDial: settings.Dial(b.Phone),
		Note:      b.Note,
		When:      when.At(b.Start, b.End(), h.owner),
		NotSent:   b.NotSent,
	}
	if words := strings.Fields(b.Name); len(words) > 0 {
		p.FirstName = words[0]
	}
	if b.State == store.Held {
		until := when.Ends(b.HoldEnds, now, h.owner)
		p.Until = &until
	}
	if b.State == store.Scheduled && b.Start.After(now) {
		p.MoveURL, p.LengthURL, p.CancelURL = callURL(movePath, b.ID), callURL(lengthPath, b.ID), callURL(cancelCallPath, b.ID)
	}
	start := b.Start.In(h.owner)
	p.MoveDate, p.MoveFirst = start.Format(time.DateOnly), now.In(h.owner).Format(time.DateOnly)
	for n := range 24 {
		p.MoveHours = append(p.MoveHours, moveHour{Value: strconv.Itoa(n), Hour: hourOfDay(n), Selected: n == start.Hour()})
	}
	for n := calls.LengthStep; n <= calls.MaxLength; n += calls.LengthStep {
		p.Lengths = append(p.Lengths, length{Value: n, Hours: n / 60, Minutes: n % 60, Selected: n == b.Minutes})
	}
	return p
}

func (h *handler) postTimes(w http.ResponseWriter, r *http.Request) {
	form, err := readForm(r)
	if err != nil {
		h.notFound(w, r)
		return
	}
	opens, closes := form["open"], form["close"]
	if len(opens)+len(closes) != 1 {
		redirect(w, http.StatusSeeOther, ownerPath)
		return
	}
	start, ok := when.Parse(append(opens, closes...)[0])
	if !ok || len(opens) == 1 && !h.grid.CanOpen(start, h.cfg.Now()) {
		redirect(w, http.StatusSeeOther, ownerPath)
		return
	}
	var refused []time.Time
	if len(opens) == 1 {
		_, refused, err = h.cfg.Calls.OpenTimes(r.Context(), []time.Time{start})
	} else {
		_, err = h.cfg.Calls.CloseTimes(r.Context(), []time.Time{start})
	}
	switch {
	case errors.Is(err, calls.ErrUnread):
		redirect(w, http.StatusSeeOther, openOutcome(resultUnread, start))
	case err != nil:
		h.wentWrong(w, r)
	case len(refused) > 0:
		redirect(w, http.StatusSeeOther, openOutcome(resultBusy, start))
	default:
		redirect(w, http.StatusSeeOther, h.weekURL(start))
	}
}

func (h *handler) postCancelCall(w http.ResponseWriter, r *http.Request) {
	if _, err := readForm(r); err != nil {
		h.notFound(w, r)
		return
	}
	b, err := h.cfg.Calls.CancelCall(r.Context(), r.URL.Query().Get("call"))
	switch {
	case err == nil, errors.Is(err, store.ErrNotCancellable):
		redirect(w, http.StatusSeeOther, h.weekURL(b.Start))
	case errors.Is(err, store.ErrNotFound):
		redirect(w, http.StatusSeeOther, ownerPath)
	default:
		h.wentWrong(w, r)
	}
}

// weekURL is the owner's screen at the week an hour is in.
func (h *handler) weekURL(start time.Time) string {
	return ownerPath + "#week-" + monday(civil(start, h.owner)).Format(time.DateOnly)
}
