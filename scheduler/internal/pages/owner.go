package pages

import (
	"errors"
	"net/http"
	"net/url"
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
	cancelCallPath = ownerPath + "/cancel"
)

// The states of a cell with nothing opened; the others are the engine's.
const (
	cellNone  = "none"
	cellEmpty = "empty"
)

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
	data := ownerPage{
		site:     h.site(now),
		Zone:     when.Name(h.owner),
		TimesURL: timesPath,
		Google:   h.cfg.Calls.Google().State,
	}
	var mondays []time.Time
	for _, day := range h.grid.Days(now) {
		if m := monday(civil(day, h.owner)); len(mondays) == 0 || !m.Equal(mondays[len(mondays)-1]) {
			mondays = append(mondays, m)
		}
	}
	if len(mondays) > 0 {
		// From the day before, so that no change of the clocks hides an hour.
		hours, err := h.cfg.Calls.Hours(r.Context(), noon(mondays[0].AddDate(0, 0, -1), h.owner))
		if err != nil {
			h.wentWrong(w, r)
			return
		}
		known := make(map[int64]calls.Hour, len(hours))
		for _, hour := range hours {
			known[hour.Start.Unix()] = hour
		}
		for _, m := range mondays {
			data.Weeks = append(data.Weeks, h.ownerWeek(m, known, r.URL.Query().Get("call"), now))
		}
	}
	h.page(w, r, http.StatusOK, "owner", data)
}

func (h *handler) ownerWeek(first time.Time, known map[int64]calls.Hour, call string, now time.Time) ownerWeek {
	week := ownerWeek{ID: first.Format(time.DateOnly)}
	var days []time.Time
	for i := afterMonday(h.grid.First); i <= afterMonday(h.grid.Last); i++ {
		date := first.AddDate(0, 0, i)
		days = append(days, noon(date, h.owner))
		week.Days = append(week.Days, ownerDay{Weekday: date.Weekday().String(), Month: date.Month().String(), Day: date.Day()})
	}
	for n := h.grid.Open; n < h.grid.Close; n++ {
		row := ownerRow{Hour: time.Date(2000, time.January, 1, n, 0, 0, 0, time.UTC).Format("3 PM")}
		for _, day := range days {
			start, ok := h.grid.Hour(day, n)
			if !ok {
				row.Cells = append(row.Cells, cell{State: cellNone})
				continue
			}
			c := cell{ID: when.ID(start), When: when.At(start, h.owner)}
			hour := known[start.Unix()]
			switch {
			case hour.Booking != nil && (hour.State == calls.Held || hour.State == calls.Scheduled):
				b := *hour.Booking
				c.State, c.Name, c.NotSent = hour.State, b.Name, b.NotSent
				c.URL = ownerPath + "?call=" + url.QueryEscape(b.ID)
				if b.ID == call {
					c.Selected = true
					week.Selected = h.person(b, now)
				}
			case hour.Opened:
				c.State = hour.State
			case h.grid.CanOpen(start, now):
				c.State = cellEmpty
			default:
				c.State = cellNone
			}
			row.Cells = append(row.Cells, c)
		}
		week.Hours = append(week.Hours, row)
	}
	return week
}

func (h *handler) person(b store.Booking, now time.Time) *person {
	p := &person{
		Name:      b.Name,
		Email:     b.Email,
		Phone:     b.Phone,
		PhoneDial: settings.Dial(b.Phone),
		Note:      b.Note,
		When:      when.At(b.Start, h.owner),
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
		p.CancelURL = cancelCallPath + "?call=" + url.QueryEscape(b.ID)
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
	change, id := h.cfg.Calls.CloseTimes, ""
	if len(opens) == 1 {
		change, id = h.cfg.Calls.OpenTimes, opens[0]
	} else {
		id = closes[0]
	}
	start, ok := when.Parse(id)
	if !ok || len(opens) == 1 && !h.grid.CanOpen(start, h.cfg.Now()) {
		redirect(w, http.StatusSeeOther, ownerPath)
		return
	}
	if _, err := change(r.Context(), []time.Time{start}); err != nil {
		h.wentWrong(w, r)
		return
	}
	redirect(w, http.StatusSeeOther, h.weekURL(start))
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

// noon is a moment sure to be on a civil date in zone: a change of the clocks
// can skip midnight.
func noon(date time.Time, zone *time.Location) time.Time {
	year, month, day := date.Date()
	return time.Date(year, month, day, 12, 0, 0, 0, zone)
}
