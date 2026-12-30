// Package visitor answers what the pages on the owner's own site ask, in JSON.
package visitor

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/entry"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// MaxBody bounds the body of a call.
const MaxBody = 65536

// The states an answer tells.
const (
	StateCalendar      = "calendar"
	StateCalendarTaken = "calendar-taken"
	StateCalendarFull  = "calendar-full"
	StateDetails       = "details"
	StateCheckEmail    = "check-email"
	StateAlreadyBooked = "already-booked"
	StateTooMany       = "too-many"
	StateHeld          = "held"
	StateScheduled     = "scheduled"
	StateUnderWay      = "under-way"
	StateCallOver      = "call-over"
	StateCancelled     = "cancelled"
	StateExpired       = "expired"
	StateTimeTaken     = "time-taken"
	StateNotFound      = "not-found"
	StateWentWrong     = "went-wrong"
	StateBadRequest    = "bad-request"
	StateRefused       = "refused"
)

// Config supplies what the calls act through.
type Config struct {
	Calls    *calls.Engine
	Settings settings.Settings
	Now      func() time.Time
}

type handler struct {
	cfg   Config
	owner *time.Location
}

// New returns the handler of every call under /visitor/. It looks at no
// identity and no cookie.
func New(cfg Config) http.Handler {
	return &handler{cfg: cfg, owner: cfg.Settings.Location()}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := h.call(r)
	switch {
	case call == nil:
		tell(w, r, StateNotFound)
	case r.Method == http.MethodPost && h.foreign(r):
		tell(w, r, StateRefused)
	default:
		call(w, r)
	}
}

// call is what answers a request's method and path, nil when nothing does.
func (h *handler) call(r *http.Request) http.HandlerFunc {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		switch r.URL.Path {
		case "/visitor/calendar":
			return h.getCalendar
		case "/visitor/video-call.ics":
			return h.getEntry
		}
	case http.MethodPost:
		switch r.URL.Path {
		case "/visitor/details":
			return h.postDetails
		case "/visitor/hold":
			return h.postHold
		case "/visitor/booking":
			return h.postBooking
		case "/visitor/confirm":
			return h.postConfirm
		case "/visitor/cancel":
			return h.postCancel
		}
	}
	return nil
}

// foreign says whether a browser tells that another site's page sent r. One
// that sends no Origin says nothing of the kind.
func (h *handler) foreign(r *http.Request) bool {
	own := h.cfg.Settings.SiteOrigin()
	return slices.ContainsFunc(r.Header.Values("Origin"), func(origin string) bool { return origin != own })
}

// text is a member of a body: a string, or null for an empty one.
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	*t = "" // which null leaves as it is
	return json.Unmarshal(b, (*string)(t))
}

// anything is a member whose type is not judged: a string, or whatever else is
// sent for an empty one.
type anything string

func (a *anything) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) != nil {
		s = ""
	}
	*a = anything(s)
	return nil
}

// asked is what a body says of the hour it is about.
type asked struct{ Time, Zone, Fix text }

// typed is the body of a hold.
type typed struct {
	asked
	Name, Email, Phone, Note text
	Tracking                 anything
}

// read reads a body that is one JSON object into the members of into, and
// reports false once it has answered any other itself.
func read(w http.ResponseWriter, r *http.Request, into any) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	// A null would be read without a complaint, so an object is asked for here.
	if err != nil || len(body) > MaxBody || !bytes.HasPrefix(bytes.TrimLeft(body, " \t\r\n"), []byte("{")) || json.Unmarshal(body, into) != nil {
		tell(w, r, StateBadRequest)
		return false
	}
	return true
}

// zone is the zone of that name, or the owner's when it is unknown.
func (h *handler) zone(name string) *time.Location {
	if zone, ok := when.Zone(name); ok {
		return zone
	}
	return h.owner
}

type choice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Selected bool   `json:"selected"`
}

type calendarAnswer struct {
	State    string   `json:"state"`
	Zone     string   `json:"zone"`
	Zones    []choice `json:"zones"`
	Weekdays []string `json:"weekdays"`
	Weeks    []Week   `json:"weeks"`
}

func (h *handler) getCalendar(w http.ResponseWriter, r *http.Request) {
	h.calendar(w, r, h.zone(r.URL.Query().Get("zone")), StateCalendar, time.Time{})
}

// calendar answers the calendar in zone, with state while an hour other than
// gone is bookable.
func (h *handler) calendar(w http.ResponseWriter, r *http.Request, zone *time.Location, state string, gone time.Time) {
	if !h.cfg.Calls.Ready() {
		tell(w, r, StateWentWrong)
		return
	}
	now := h.cfg.Now()
	hours, err := h.cfg.Calls.Hours(r.Context(), now)
	if err != nil {
		tell(w, r, StateWentWrong)
		return
	}
	weekdays, weeks, bookable := Weeks(hours, now, zone, gone)
	if !bookable {
		state = StateCalendarFull
	}
	var zones []choice
	for _, c := range when.Choices(zone) {
		zones = append(zones, choice(c))
	}
	send(w, r, state, calendarAnswer{State: state, Zone: zone.String(), Zones: zones, Weekdays: weekdays, Weeks: weeks})
}

// visit is the hour a body is about.
type visit struct {
	start time.Time
	zone  *time.Location
	fix   *store.Booking // the hold a new one replaces
}

// visit reports false once it has answered the request itself.
func (h *handler) visit(w http.ResponseWriter, r *http.Request, in asked) (visit, bool) {
	start, ok := when.Parse(string(in.Time))
	if !ok {
		tell(w, r, StateNotFound)
		return visit{}, false
	}
	v := visit{start: start, zone: h.zone(string(in.Zone))}
	b, err := h.cfg.Calls.FindFix(r.Context(), string(in.Fix))
	switch {
	case err == nil && b.State == store.Held:
		v.fix = &b
	case err != nil && !errors.Is(err, store.ErrNotFound):
		tell(w, r, StateWentWrong)
		return visit{}, false
	}
	return v, true
}

// secret is the correcting secret of the hold a new one replaces.
func (v visit) secret() string {
	if v.fix == nil {
		return ""
	}
	return v.fix.Fix
}

type detailsAnswer struct {
	State string `json:"state"`
	Fix   string `json:"fix"`
	Fields
	problems
}

// problems is what is wrong with a form.
type problems struct {
	NameMissing  bool `json:"name_missing"`
	EmailInvalid bool `json:"email_invalid"`
}

func (h *handler) postDetails(w http.ResponseWriter, r *http.Request) {
	var in asked
	if !read(w, r, &in) {
		return
	}
	v, ok := h.visit(w, r, in)
	if !ok {
		return
	}
	var f Fields
	if v.fix != nil {
		f = Fields{Name: v.fix.Name, Email: v.fix.Email, Phone: v.fix.Phone, Note: v.fix.Note}
	}
	h.offer(w, r, v, f, problems{})
}

// offer answers the form for an hour the visitor can have, and the calendar for
// any other.
func (h *handler) offer(w http.ResponseWriter, r *http.Request, v visit, f Fields, p problems) {
	if !h.cfg.Calls.Ready() {
		tell(w, r, StateWentWrong)
		return
	}
	if v.fix == nil || !v.fix.Start.Equal(v.start) {
		bookable, err := h.open(r, v.start)
		if err != nil {
			tell(w, r, StateWentWrong)
			return
		}
		if !bookable {
			h.taken(w, r, v)
			return
		}
	}
	send(w, r, StateDetails, detailsAnswer{State: StateDetails, Fix: v.secret(), Fields: f, problems: p})
}

// taken answers the calendar to a visitor who cannot have the hour he asked
// for, which leaves that hour out even if the engine does not know yet.
func (h *handler) taken(w http.ResponseWriter, r *http.Request, v visit) {
	h.calendar(w, r, v.zone, StateCalendarTaken, v.start)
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

type checkEmailAnswer struct {
	State string `json:"state"`
	Email string `json:"email"`
	Fix   string `json:"fix"`
}

func (h *handler) postHold(w http.ResponseWriter, r *http.Request) {
	var in typed
	if !read(w, r, &in) {
		return
	}
	v, ok := h.visit(w, r, in.asked)
	if !ok {
		return
	}
	f := Clean(Fields{Name: string(in.Name), Email: string(in.Email), Phone: string(in.Phone), Note: string(in.Note)})
	p := problems{NameMissing: f.Name == "", EmailInvalid: !settings.ValidEmail(f.Email)}
	if p.NameMissing || p.EmailInvalid {
		h.offer(w, r, v, f, p)
		return
	}
	b, err := h.cfg.Calls.Request(r.Context(), r.Header.Get("X-Real-IP"), store.Request{
		Start:    v.start,
		Name:     f.Name,
		Email:    f.Email,
		Phone:    f.Phone,
		Note:     f.Note,
		Zone:     v.zone.String(),
		Fix:      v.secret(),
		Tracking: string(in.Tracking),
	})
	switch {
	case err == nil:
		send(w, r, StateCheckEmail, checkEmailAnswer{State: StateCheckEmail, Email: b.Email, Fix: b.Fix})
	case errors.Is(err, store.ErrHeld):
		// All of this is the request's own: whoever sent it may not be the one
		// who has the hold.
		send(w, r, StateCheckEmail, checkEmailAnswer{State: StateCheckEmail, Email: f.Email, Fix: v.secret()})
	case errors.Is(err, store.ErrAlready):
		tell(w, r, StateAlreadyBooked)
	case errors.Is(err, store.ErrLimit):
		tell(w, r, StateTooMany)
	case errors.Is(err, store.ErrTaken):
		h.taken(w, r, v)
	default:
		tell(w, r, StateWentWrong)
	}
}

type bookingAnswer struct {
	State string  `json:"state"`
	Zone  string  `json:"zone"`
	When  *moment `json:"when,omitempty"`
}

type moment struct {
	Date  string `json:"date"`
	Time  string `json:"time"`
	Start string `json:"start"`
	Zone  string `json:"zone"`
}

func (h *handler) postBooking(w http.ResponseWriter, r *http.Request) {
	var in struct{ Secret text }
	if !read(w, r, &in) {
		return
	}
	b, err := h.cfg.Calls.Find(r.Context(), string(in.Secret))
	h.booking(w, r, b, err)
}

func (h *handler) postConfirm(w http.ResponseWriter, r *http.Request) {
	var in struct{ Secret text }
	if !read(w, r, &in) {
		return
	}
	b, err := h.cfg.Calls.Confirm(r.Context(), string(in.Secret))
	h.booking(w, r, b, err)
}

func (h *handler) postCancel(w http.ResponseWriter, r *http.Request) {
	var in struct{ Secret text }
	if !read(w, r, &in) {
		return
	}
	b, err := h.cfg.Calls.CancelLink(r.Context(), string(in.Secret))
	if errors.Is(err, store.ErrNotCancellable) {
		err = nil // its state says why
	}
	h.booking(w, r, b, err)
}

// booking answers how the booking an engine call returned stands.
func (h *handler) booking(w http.ResponseWriter, r *http.Request, b store.Booking, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		tell(w, r, StateNotFound)
		return
	case err != nil:
		tell(w, r, StateWentWrong)
		return
	}
	answer := bookingAnswer{State: State(b, h.cfg.Now()), Zone: b.Zone}
	switch answer.State {
	case StateHeld, StateScheduled, StateUnderWay:
		m := moment(when.At(b.Start, h.zone(b.Zone)))
		answer.When = &m
	}
	send(w, r, answer.State, answer)
}

// getEntry answers a call that is not over as a file for the visitor's own
// calendar, and sends the browser to a page of the site otherwise. That page
// sends it back here for a call it finds scheduled, so after a failure it is
// not told the link; nor is it of one that can be none, which may be too long
// for an answer's header.
func (h *handler) getEntry(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "same-origin")
	link := r.URL.Query().Get("k")
	if !store.IsSecret(link) {
		redirect(w, urls.SiteEntry(h.cfg.Settings.SiteURL, ""))
		return
	}
	b, err := h.cfg.Calls.Find(r.Context(), link)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		redirect(w, urls.SiteFailed(h.cfg.Settings.SiteURL))
		return
	}
	now := h.cfg.Now()
	if err == nil {
		switch State(b, now) {
		case StateScheduled, StateUnderWay:
			file := entry.File(mails.Entry(h.cfg.Settings, b), now)
			begin(w, http.StatusOK, "text/calendar; charset=utf-8", len(file))
			if r.Method != http.MethodHead {
				_, _ = io.Copy(w, bytes.NewReader(file))
			}
			return
		}
	}
	redirect(w, urls.SiteEntry(h.cfg.Settings.SiteURL, link))
}

func redirect(w http.ResponseWriter, location string) {
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusFound)
}

// tell answers a state that has no other member.
func tell(w http.ResponseWriter, r *http.Request, state string) {
	send(w, r, state, struct {
		State string `json:"state"`
	}{state})
}

// send answers the members of a state.
func send(w http.ResponseWriter, r *http.Request, state string, answer any) {
	body, err := json.Marshal(answer)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	status := http.StatusOK
	switch state {
	case StateNotFound:
		status = http.StatusNotFound
	case StateWentWrong:
		status = http.StatusServiceUnavailable
	case StateBadRequest:
		status = http.StatusBadRequest
	case StateRefused:
		status = http.StatusForbidden
	}
	w.Header().Set("Cache-Control", "no-store")
	begin(w, status, "application/json", len(body))
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// begin sends all of an answer that comes before its body.
func begin(w http.ResponseWriter, status int, contentType string, length int) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(length))
	w.WriteHeader(status)
}
