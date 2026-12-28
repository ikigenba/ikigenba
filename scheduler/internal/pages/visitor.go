package pages

import (
	"net/http"

	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/urls"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// What a request says goes on to the site only in a form whose length is known,
// so that no visitor makes an answer longer than nginx takes.

// forwardCalendar forwards to the site's calendar, in the zone asked for if any.
func (h *handler) forwardCalendar(w http.ResponseWriter, r *http.Request, zone string) {
	forward(w, r, urls.SiteCalendar(h.cfg.Settings.SiteURL, h.carried(zone)))
}

// forwardDetails forwards to the site's form for one hour. Whether the hour can
// be had, and whether the secret corrects anything, is for that page to say.
func (h *handler) forwardDetails(w http.ResponseWriter, r *http.Request) {
	query, site := r.URL.Query(), h.cfg.Settings.SiteURL
	hour, fix := query.Get("time"), query.Get("fix")
	if _, ok := when.Parse(hour); !ok || fix != "" && !store.IsSecret(fix) {
		// With no link this page says that what was asked for doesn't exist.
		forward(w, r, urls.SiteConfirm(site, ""))
		return
	}
	forward(w, r, urls.SiteDetails(site, hour, h.carried(query.Get("zone")), fix))
}

// forwardLink forwards to the page of the site that address names for the
// request's link. Whether the link names anything is for that page to say.
func (h *handler) forwardLink(w http.ResponseWriter, r *http.Request, address func(site, link string) string) {
	link := r.URL.Query().Get("k")
	if !store.IsSecret(link) {
		link = ""
	}
	forward(w, r, address(h.cfg.Settings.SiteURL, link))
}

// carried is the name of the zone to forward with: the owner's in place of one
// that is unknown, and empty when none was asked for.
func (h *handler) carried(name string) string {
	if name == "" {
		return ""
	}
	if zone, ok := when.Zone(name); ok {
		return zone.String()
	}
	return h.owner.String()
}

// postedZone is the zone a posted form names, and empty when the body is no
// form that can be read.
func postedZone(r *http.Request) string {
	form, err := readForm(r)
	if err != nil {
		return ""
	}
	return form.Get("zone")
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
