package pages

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

func (h *handler) getCalendar(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("zone")
	h.calendar(w, r, h.zone(name), "calendar", name != "", time.Time{})
}

// taken answers the calendar to a visitor who cannot have the hour he asked
// for, on which that hour is not bookable even if the engine does not know yet.
func (h *handler) taken(w http.ResponseWriter, r *http.Request, v visit) {
	h.calendar(w, r, v.zone, "calendar-taken", true, v.start)
}

// calendar answers the calendar in zone, by the page called name while an hour
// other than gone is bookable.
func (h *handler) calendar(w http.ResponseWriter, r *http.Request, zone *time.Location, name string, chosen bool, gone time.Time) {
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
		ZoneChosen: chosen,
		Zones:      when.Choices(zone),
	}
	weekdays, weeks, bookable := visitor.Weeks(hours, now, zone, gone)
	data.Weekdays = weekdays
	for _, week := range weeks {
		var shown calendarWeek
		for _, day := range week.Days {
			d := calendarDay{Weekday: day.Weekday, Date: day.Date}
			for _, s := range day.Slots {
				address := ""
				if s.ID != "" {
					address = urls.Details("", s.ID, zone.String(), "")
				}
				d.Slots = append(d.Slots, slot{Time: s.Time, URL: address})
			}
			shown.Days = append(shown.Days, d)
		}
		data.Weeks = append(data.Weeks, shown)
	}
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

// statePage answers for a booking whose link leads to nothing more, and
// reports false for a hold or a call still to come.
func (h *handler) statePage(w http.ResponseWriter, r *http.Request, b store.Booking) bool {
	now := h.cfg.Now()
	name := ""
	switch visitor.State(b, now) {
	case visitor.StateExpired:
		name = "expired"
	case visitor.StateTimeTaken:
		name = "time-taken"
	case visitor.StateCancelled:
		name = "cancelled"
	case visitor.StateCallOver:
		name = "call-over"
	case visitor.StateUnderWay:
		h.scheduled(w, r, b)
		return true
	default:
		return false
	}
	h.page(w, r, http.StatusOK, name, linkPage{site: h.site(now), CalendarURL: urls.Calendar("", b.Zone)})
	return true
}

func (h *handler) scheduled(w http.ResponseWriter, r *http.Request, b store.Booking) {
	h.page(w, r, http.StatusOK, "scheduled", scheduledPage{site: h.site(h.cfg.Now()), When: when.At(b.Start, h.zone(b.Zone))})
}

// linkFailed answers an error met on the way to a link's booking.
func (h *handler) linkFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		h.notFound(w, r)
		return
	}
	h.wentWrong(w, r)
}

func (h *handler) getConfirm(w http.ResponseWriter, r *http.Request) {
	b, err := h.cfg.Calls.Find(r.Context(), r.URL.Query().Get("k"))
	if err != nil {
		h.linkFailed(w, r, err)
		return
	}
	h.confirmed(w, r, b)
}

// confirmed answers what the confirm link of a booking shows.
func (h *handler) confirmed(w http.ResponseWriter, r *http.Request, b store.Booking) {
	if h.statePage(w, r, b) {
		return
	}
	if b.State != store.Held {
		h.scheduled(w, r, b)
		return
	}
	h.page(w, r, http.StatusOK, "confirm", confirmPage{
		site:       h.site(h.cfg.Now()),
		When:       when.At(b.Start, h.zone(b.Zone)),
		ConfirmURL: urls.Confirm("", b.Link),
		CancelURL:  urls.Cancel("", b.Link),
	})
}

func (h *handler) postConfirm(w http.ResponseWriter, r *http.Request) {
	b, err := h.cfg.Calls.Confirm(r.Context(), r.URL.Query().Get("k"))
	if err != nil {
		h.linkFailed(w, r, err)
		return
	}
	h.confirmed(w, r, b)
}

func (h *handler) getCancel(w http.ResponseWriter, r *http.Request) {
	b, err := h.cfg.Calls.Find(r.Context(), r.URL.Query().Get("k"))
	if err != nil {
		h.linkFailed(w, r, err)
		return
	}
	if h.statePage(w, r, b) {
		return
	}
	h.page(w, r, http.StatusOK, "manage", managePage{
		site:      h.site(h.cfg.Now()),
		When:      when.At(b.Start, h.zone(b.Zone)),
		CancelURL: urls.Cancel("", b.Link),
	})
}

func (h *handler) postCancel(w http.ResponseWriter, r *http.Request) {
	b, err := h.cfg.Calls.CancelLink(r.Context(), r.URL.Query().Get("k"))
	if err != nil && !errors.Is(err, store.ErrNotCancellable) {
		h.linkFailed(w, r, err)
		return
	}
	// One that could not be cancelled has a state page of its own.
	if !h.statePage(w, r, b) {
		h.wentWrong(w, r)
	}
}

// getEntry answers a call that is not over as a file for the visitor's own
// calendar. The browser names it by the address, so no header does.
func (h *handler) getEntry(w http.ResponseWriter, r *http.Request) {
	b, err := h.cfg.Calls.Find(r.Context(), r.URL.Query().Get("k"))
	if err != nil {
		h.linkFailed(w, r, err)
		return
	}
	now := h.cfg.Now()
	switch visitor.State(b, now) {
	case visitor.StateScheduled, visitor.StateUnderWay:
	default:
		h.confirmed(w, r, b)
		return
	}
	keepPrivate(w)
	file := entry.File(mails.Entry(h.cfg.Settings, b), now)
	begin(w, http.StatusOK, entryType, len(file))
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, bytes.NewReader(file))
	}
}
