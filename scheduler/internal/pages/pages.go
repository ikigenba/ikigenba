// Package pages answers the owner's screen, forwards the visitor's old addresses
// to the owner's site, and draws what a page opened before still needs.
package pages

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// ServiceName is the name the suite knows the scheduler by.
const ServiceName = "scheduler"

// maxBody bounds the body of a posted form.
const maxBody = 65536

const (
	htmlType  = "text/html; charset=utf-8"
	plainType = "text/plain; charset=utf-8"
)

// Config supplies what the pages show and act through.
type Config struct {
	Calls        *calls.Engine
	Settings     settings.Settings
	ServicesPath string
	Now          func() time.Time
}

type handler struct {
	cfg       Config
	owner     *time.Location
	grid      when.Grid
	templates *template.Template
	assets    map[string]asset
}

type asset struct {
	contentType string
	body        []byte
}

// New returns the handler of every page; its caller wraps it in identity.Optional.
func New(cfg Config) http.Handler {
	files := scheduler.Assets()
	h := &handler{
		cfg:       cfg,
		owner:     cfg.Settings.Location(),
		templates: template.Must(template.ParseFS(files, "*.html")),
		assets:    make(map[string]asset),
	}
	h.grid = when.Grid{Open: cfg.Settings.OpenHour, Close: cfg.Settings.CloseHour, First: cfg.Settings.FirstDay, Last: cfg.Settings.LastDay, Zone: h.owner}
	for name, contentType := range map[string]string{
		"scheduler.css":       "text/css; charset=utf-8",
		"scheduler.js":        "text/javascript; charset=utf-8",
		"InterVariable.woff2": "font/woff2",
		"OFL.txt":             plainType,
	} {
		body, err := fs.ReadFile(files, name)
		if err != nil {
			panic(err) // the file is embedded, so this is a broken build
		}
		h.assets["/assets/"+name] = asset{contentType: contentType, body: body}
	}
	return h
}

// ServeHTTP decides the owner's part first, so that nothing else about a
// request there is answered to anybody but him.
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path == ownerPath || strings.HasPrefix(path, ownerPath+"/") {
		if !h.admitOwner(w, r) {
			return
		}
	}
	var form url.Values
	if r.Method == http.MethodPost {
		var err error
		if form, err = readForm(r); err != nil {
			h.notFound(w, r)
			return
		}
	}
	if !h.route(w, r, form) {
		h.notFound(w, r)
	}
}

// route answers a request that has a page, and reports false for any other.
func (h *handler) route(w http.ResponseWriter, r *http.Request, form url.Values) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if file, ok := h.assets[r.URL.Path]; ok {
			write(w, r, http.StatusOK, file.contentType, file.body)
			return true
		}
		switch r.URL.Path {
		case "/":
			h.getCalendar(w, r)
		case "/details":
			h.getDetails(w, r)
		case "/confirm":
			h.forwardLink(w, r, urls.SiteConfirm)
		case "/cancel":
			h.forwardLink(w, r, urls.SiteCancel)
		case "/video-call.ics":
			h.forwardLink(w, r, urls.SiteEntry)
		case ownerPath:
			h.getOwner(w, r)
		default:
			return false
		}
		return true
	case http.MethodPost:
		switch r.URL.Path {
		case "/":
			forward(w, r, urls.SiteCalendar(h.cfg.Settings.SiteURL, h.zone(form.Get("zone")).String()))
		case "/details":
			h.postDetails(w, r, form)
		case "/confirm":
			h.postConfirm(w, r)
		case "/cancel":
			h.postCancel(w, r)
		case timesPath:
			h.postTimes(w, r, form)
		case cancelCallPath:
			h.postCancelCall(w, r)
		default:
			return false
		}
		return true
	}
	return false
}

// zone is the zone of that name, or the owner's when it is unknown.
func (h *handler) zone(name string) *time.Location {
	if zone, ok := when.Zone(name); ok {
		return zone
	}
	return h.owner
}

// readForm reads a posted body of at most maxBody bytes. It leaves the query
// out, so that a field is only ever what the form sent.
func readForm(r *http.Request) (url.Values, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, errors.New("the form is too long")
	}
	if len(body) == 0 {
		return url.Values{}, nil
	}
	contentType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, err
	}
	switch contentType {
	case "application/x-www-form-urlencoded":
		return url.ParseQuery(string(body))
	case "multipart/form-data":
		form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(maxBody)
		if err != nil {
			return nil, err
		}
		defer func() { _ = form.RemoveAll() }()
		return form.Value, nil
	}
	return nil, fmt.Errorf("%q is not a form", contentType)
}

func (h *handler) site(now time.Time) site {
	return site{Owner: h.cfg.Settings.Owner(), Year: now.In(h.owner).Year()}
}

// page renders the whole page before it sends any of it.
func (h *handler) page(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	var body bytes.Buffer
	if err := h.templates.ExecuteTemplate(&body, name, data); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	// Nothing stores a page, and no other site learns its address.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "same-origin")
	write(w, r, status, htmlType, body.Bytes())
}

func (h *handler) notFound(w http.ResponseWriter, r *http.Request) {
	h.page(w, r, http.StatusNotFound, "notfound", linkPage{site: h.site(h.cfg.Now()), CalendarURL: urls.Calendar("", "")})
}

// wentWrong answers whatever fails on this side, and never says what did.
func (h *handler) wentWrong(w http.ResponseWriter, r *http.Request) {
	h.page(w, r, http.StatusServiceUnavailable, "went-wrong", h.site(h.cfg.Now()))
}

func write(w http.ResponseWriter, r *http.Request, status int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func redirect(w http.ResponseWriter, status int, location string) {
	w.Header().Set("Location", location)
	w.WriteHeader(status)
}

// forward sends a visitor on to the owner's site. Nothing keeps the answer, so
// that the release running decides each time, and the site is not told the
// address it came from, which may hold a secret.
func forward(w http.ResponseWriter, r *http.Request, address string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	status := http.StatusFound
	if r.Method == http.MethodPost {
		status = http.StatusSeeOther
	}
	redirect(w, status, address)
}

// civil is the calendar date of t in zone, as midnight UTC. Dates are counted
// on it because every UTC day has 24 hours, whatever the zone's clocks do.
func civil(t time.Time, zone *time.Location) time.Time {
	year, month, day := t.In(zone).Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// monday is the Monday of the week, Monday to Sunday, that a civil date is in.
func monday(date time.Time) time.Time {
	return date.AddDate(0, 0, -afterMonday(date.Weekday()))
}

// afterMonday is how many days after its week's Monday a weekday comes.
func afterMonday(day time.Weekday) int { return (int(day) + 6) % 7 }
