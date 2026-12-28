package pages

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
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
	slots := make(map[time.Time][]slot)
	var first, last time.Time
	var bookable, saturday, sunday bool
	for _, hour := range hours {
		if !hour.Opened || !hour.Start.After(now) {
			continue
		}
		s := slot{Time: when.At(hour.Start, zone).Time}
		if hour.State == calls.Open && !hour.Start.Equal(gone) {
			s.URL = urls.Details("", when.ID(hour.Start), zone.String(), "")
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
		data.Weekdays = append(data.Weekdays, time.Weekday((column+1)%7).String())
	}
	if len(slots) > 0 {
		for start := monday(first); !start.After(last); start = start.AddDate(0, 0, 7) {
			var week calendarWeek
			for _, column := range columns {
				date := start.AddDate(0, 0, column)
				week.Days = append(week.Days, calendarDay{Weekday: date.Weekday().String(), Date: date.Format("January 2"), Slots: slots[date]})
			}
			data.Weeks = append(data.Weeks, week)
		}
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
	fix   *store.Booking // the hold a new one replaces
	typed *fields        // what this browser sent for the hour before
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
	var f fields
	switch {
	case v.typed != nil:
		f = *v.typed
	case v.fix != nil:
		f = fields{Name: v.fix.Name, Email: v.fix.Email, Phone: v.fix.Phone, Note: v.fix.Note}
	}
	h.offer(w, r, v, f, problems{})
}

// offer answers the form for an hour the visitor can have or has typed for,
// and the calendar for any other.
func (h *handler) offer(w http.ResponseWriter, r *http.Request, v visit, f fields, p problems) {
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
		fields:    f,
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

// The characters the form holds its fields to.
const (
	maxName  = 100
	maxPhone = 40
	maxNote  = 2000
)

func (h *handler) postDetails(w http.ResponseWriter, r *http.Request, form url.Values) {
	v, ok := h.readVisit(w, r)
	if !ok {
		return
	}
	f := fields{
		Name:  cut(cleanLine(form.Get("name")), maxName),
		Email: cleanLine(form.Get("email")),
		Phone: cut(cleanLine(form.Get("phone")), maxPhone),
		Note:  cut(cleanNote(form.Get("note")), maxNote),
	}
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

// callLasts is how long after its start a call is over.
const callLasts = time.Hour

// statePage answers for a booking whose link leads to nothing more, and
// reports false for a hold or a call still to come.
func (h *handler) statePage(w http.ResponseWriter, r *http.Request, b store.Booking) bool {
	now := h.cfg.Now()
	name := ""
	switch {
	case b.State == store.Expired:
		name = "expired"
	case b.State == store.Cancelled && b.Taken:
		name = "time-taken"
	case b.State == store.Cancelled:
		name = "cancelled"
	case b.State != store.Scheduled || b.Start.After(now):
		return false
	case now.Before(b.Start.Add(callLasts)):
		h.scheduled(w, r, b)
		return true
	default:
		name = "call-over"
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
	if b.State != store.Scheduled || !now.Before(b.Start.Add(callLasts)) {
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
