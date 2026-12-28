package pages

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// getCalendar forwards to the site's calendar, in the zone asked for if any.
func (h *handler) getCalendar(w http.ResponseWriter, r *http.Request) {
	zone := r.URL.Query().Get("zone")
	if zone != "" {
		zone = h.zone(zone).String()
	}
	forward(w, r, urls.SiteCalendar(h.cfg.Settings.SiteURL, zone))
}

// forwardLink forwards to the page of the site that address names for the
// request's link. Whether the link names anything is for that page to say.
func (h *handler) forwardLink(w http.ResponseWriter, r *http.Request, address func(site, link string) string) {
	forward(w, r, address(h.cfg.Settings.SiteURL, r.URL.Query().Get("k")))
}

// taken answers the calendar to a visitor who cannot have the hour he asked
// for, on which that hour is not bookable even if the engine does not know yet.
func (h *handler) taken(w http.ResponseWriter, r *http.Request, v visit) {
	if !h.cfg.Calls.Ready() {
		h.wentWrong(w, r)
		return
	}
	now := h.cfg.Now()
	hours, err := h.cfg.Calls.Hours(r.Context(), now)
	if err != nil {
		h.wentWrong(w, r)
		return
	}
	data := calendarPage{
		site:       h.site(now),
		ZoneURL:    urls.Calendar("", ""),
		ZoneChosen: true,
		Zones:      when.Choices(v.zone),
	}
	weekdays, weeks, bookable := visitor.Weeks(hours, now, v.zone, v.start)
	data.Weekdays = weekdays
	for _, week := range weeks {
		var shown calendarWeek
		for _, day := range week.Days {
			d := calendarDay{Weekday: day.Weekday, Date: day.Date}
			for _, s := range day.Slots {
				address := ""
				if s.ID != "" {
					address = urls.Details("", s.ID, v.zone.String(), "")
				}
				d.Slots = append(d.Slots, slot{Time: s.Time, URL: address})
			}
			shown.Days = append(shown.Days, d)
		}
		data.Weeks = append(data.Weeks, shown)
	}
	name := "calendar-taken"
	if !bookable {
		name = "calendar-full"
	}
	h.page(w, r, http.StatusOK, name, data)
}

// visit is what a request for the details page asks for.
type visit struct {
	start time.Time
	zone  *time.Location
	fix   *store.Booking  // the hold a new one replaces
	typed *visitor.Fields // what this browser sent for the hour before
}

// readVisit reports false once it has answered the request itself.
func (h *handler) readVisit(w http.ResponseWriter, r *http.Request) (visit, bool) {
	query := r.URL.Query()
	start, ok := when.Parse(query.Get("time"))
	if !ok {
		h.notFound(w, r)
		return visit{}, false
	}
	v := visit{start: start, zone: h.zone(query.Get("zone")), typed: readTyped(r, start)}
	var err error
	if v.fix, err = h.held(r, query.Get("fix")); err == nil && v.fix == nil {
		if c, none := r.Cookie(holdCookie); none == nil {
			// The browser's own hold counts for its own hour alone.
			if v.fix, err = h.held(r, c.Value); v.fix != nil && !v.fix.Start.Equal(start) {
				v.fix = nil
			}
		}
	}
	if err != nil {
		h.wentWrong(w, r)
		return visit{}, false
	}
	return v, true
}

// held returns the booking a secret corrects while it is a hold, and nil
// otherwise.
func (h *handler) held(r *http.Request, secret string) (*store.Booking, error) {
	if secret == "" {
		return nil, nil
	}
	b, err := h.cfg.Calls.FindFix(r.Context(), secret)
	if errors.Is(err, store.ErrNotFound) || err == nil && b.State != store.Held {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// secret is the correcting secret of the hold a new one replaces.
func (v visit) secret() string {
	if v.fix == nil {
		return ""
	}
	return v.fix.Correcting()
}

func (h *handler) getDetails(w http.ResponseWriter, r *http.Request) {
	v, ok := h.readVisit(w, r)
	if !ok {
		return
	}
	var f visitor.Fields
	switch {
	case v.typed != nil:
		f = *v.typed
	case v.fix != nil:
		f = visitor.Fields{Name: v.fix.Name, Email: v.fix.Email, Phone: v.fix.Phone, Note: v.fix.Note}
	}
	h.offer(w, r, v, f, problems{})
}

// offer answers the form for an hour the visitor can have or has typed for,
// and the calendar for any other.
func (h *handler) offer(w http.ResponseWriter, r *http.Request, v visit, f visitor.Fields, p problems) {
	if !h.cfg.Calls.Ready() {
		h.wentWrong(w, r)
		return
	}
	if v.typed == nil && (v.fix == nil || !v.fix.Start.Equal(v.start)) {
		bookable, err := h.open(r, v.start)
		if err != nil {
			h.wentWrong(w, r)
			return
		}
		if !bookable {
			h.taken(w, r, v)
			return
		}
	}
	h.page(w, r, http.StatusOK, "details", detailsPage{
		site:      h.site(h.cfg.Now()),
		SubmitURL: urls.Details("", when.ID(v.start), v.zone.String(), v.secret()),
		Fields:    f,
		problems:  p,
	})
}

// open says whether a visitor can book the hour, Google allowing. An hour that
// has passed is not looked up, since a list from it could be a long one.
func (h *handler) open(r *http.Request, start time.Time) (bool, error) {
	if !start.After(h.cfg.Now()) {
		return false, nil
	}
	hours, err := h.cfg.Calls.Hours(r.Context(), start)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(hours, func(hour calls.Hour) bool {
		return hour.Start.Equal(start) && hour.State == calls.Open
	}), nil
}

func (h *handler) postDetails(w http.ResponseWriter, r *http.Request, form url.Values) {
	v, ok := h.readVisit(w, r)
	if !ok {
		return
	}
	f := visitor.Clean(visitor.Fields{Name: form.Get("name"), Email: form.Get("email"), Phone: form.Get("phone"), Note: form.Get("note")})
	p := problems{NameMissing: f.Name == "", EmailInvalid: !settings.ValidEmail(f.Email)}
	if p.NameMissing || p.EmailInvalid {
		h.offer(w, r, v, f, p)
		return
	}
	b, err := h.cfg.Calls.Request(r.Context(), r.Header.Get("X-Real-IP"), store.Request{
		Start: v.start,
		Name:  f.Name,
		Email: f.Email,
		Phone: f.Phone,
		Note:  f.Note,
		Zone:  v.zone.String(),
		Fix:   v.secret(),
	})
	switch {
	case err == nil:
		now := h.cfg.Now()
		http.SetCookie(w, detailsCookie(holdCookie, b.Fix, b.HoldEnds.Sub(now)))
		http.SetCookie(w, detailsCookie(typedCookie, "", 0))
		h.page(w, r, http.StatusOK, "check-email", checkEmailPage{
			site:   h.site(now),
			Email:  b.Email,
			FixURL: urls.Details("", when.ID(b.Start), b.Zone, b.Fix),
		})
	case errors.Is(err, store.ErrHeld):
		// All of this is the request's own: whoever sent it may not be the one
		// who has the hold.
		http.SetCookie(w, detailsCookie(typedCookie, packTyped(v.start, f), typedFor))
		h.page(w, r, http.StatusOK, "check-email", checkEmailPage{
			site:   h.site(h.cfg.Now()),
			Email:  f.Email,
			FixURL: urls.Details("", when.ID(v.start), v.zone.String(), v.secret()),
		})
	case errors.Is(err, store.ErrAlready):
		h.page(w, r, http.StatusOK, "already-booked", h.site(h.cfg.Now()))
	case errors.Is(err, store.ErrLimit):
		h.page(w, r, http.StatusOK, "too-many", h.site(h.cfg.Now()))
	case errors.Is(err, store.ErrTaken):
		h.taken(w, r, v)
	default:
		h.wentWrong(w, r)
	}
}

func (h *handler) postConfirm(w http.ResponseWriter, r *http.Request) {
	b, err := h.cfg.Calls.Confirm(r.Context(), r.URL.Query().Get("k"))
	h.statePage(w, r, b, err)
}

func (h *handler) postCancel(w http.ResponseWriter, r *http.Request) {
	b, err := h.cfg.Calls.CancelLink(r.Context(), r.URL.Query().Get("k"))
	if errors.Is(err, store.ErrNotCancellable) {
		err = nil // the page says why
	}
	h.statePage(w, r, b, err)
}

// statePage answers how a link's booking stands after a press of a button, or
// the error met on the way to it.
func (h *handler) statePage(w http.ResponseWriter, r *http.Request, b store.Booking, err error) {
	if errors.Is(err, store.ErrNotFound) {
		h.notFound(w, r)
		return
	}
	if err != nil {
		h.wentWrong(w, r)
		return
	}
	now := h.cfg.Now()
	name := ""
	switch visitor.State(b, now) {
	case visitor.StateScheduled, visitor.StateUnderWay:
		h.page(w, r, http.StatusOK, "scheduled", scheduledPage{site: h.site(now), When: when.At(b.Start, h.zone(b.Zone))})
		return
	case visitor.StateCallOver:
		name = "call-over"
	case visitor.StateCancelled:
		name = "cancelled"
	case visitor.StateExpired:
		name = "expired"
	case visitor.StateTimeTaken:
		name = "time-taken"
	default: // still held, which neither button leaves it
		h.wentWrong(w, r)
		return
	}
	h.page(w, r, http.StatusOK, name, linkPage{site: h.site(now), CalendarURL: urls.Calendar("", b.Zone)})
}
