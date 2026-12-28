// Package urls builds every address scheduler gives out.
package urls

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/ikigenba/ikigenba/appkit/services"
)

// CrossOrigin is the line a form posted from another origin is refused with.
const CrossOrigin string = "This form was sent from another site, so nothing was changed."

func scheme(r *http.Request) string {
	if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "http") {
		return "http"
	}
	return "https"
}

func origin(r *http.Request) string { return scheme(r) + "://" + r.Host }

// Auth returns the authentication service's base address.
func Auth(r *http.Request, servicesPath string) string {
	if u := entryURL(servicesPath, "auth"); u != "" {
		return strings.TrimRight(u, "/")
	}
	host := r.Host
	if i := strings.LastIndexByte(host, ':'); i >= 0 && decimal(host[i+1:]) {
		host = host[:i]
	}
	const own = "scheduler."
	if len(host) >= len(own) && strings.EqualFold(host[:len(own)], own) {
		host = host[len(own):]
	}
	return scheme(r) + "://auth." + host
}

func decimal(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// SignIn returns the address that signs a person in and brings them back to r's.
func SignIn(r *http.Request, servicesPath string) string {
	return Auth(r, servicesPath) + "/?return=" + url.QueryEscape(origin(r)+r.RequestURI)
}

// SameOrigin reports whether a browser says r was sent from scheduler's own page.
func SameOrigin(r *http.Request) bool {
	values := r.Header.Values("Origin")
	return len(values) == 1 && values[0] == origin(r)
}

func entryURL(servicesPath, name string) string {
	list, err := services.Read(servicesPath)
	if err != nil {
		return ""
	}
	e, _ := list.Find(name)
	return e.URL
}

// Own returns scheduler's own public address, or empty when the host gives none.
func Own(servicesPath string) string {
	return strings.TrimRight(entryURL(servicesPath, "scheduler"), "/")
}

// Calendar returns the calendar's address, in zone when it is not empty.
func Calendar(base, zone string) string {
	if zone == "" {
		return base + "/"
	}
	return base + "/?zone=" + url.QueryEscape(zone)
}

// Details returns the address of the form for one hour; fix is the correcting
// secret of the hold it replaces, or empty.
func Details(base, hour, zone, fix string) string {
	u := base + "/details?time=" + url.QueryEscape(hour) + "&zone=" + url.QueryEscape(zone)
	if fix != "" {
		u += "&fix=" + url.QueryEscape(fix)
	}
	return u
}

// Confirm returns the address of a booking's confirm page.
func Confirm(base, link string) string { return base + "/confirm?k=" + url.QueryEscape(link) }

// Cancel returns the address of a booking's cancel page.
func Cancel(base, link string) string { return base + "/cancel?k=" + url.QueryEscape(link) }

// Entry returns the address of the calendar file for a booking.
func Entry(base, link string) string { return base + "/video-call.ics?k=" + url.QueryEscape(link) }

// SiteEntry returns the address of the page for a booking's calendar file on the
// owner's site. The link comes after the #, which a browser sends to no server.
func SiteEntry(site, link string) string { return site + "calendar/#k=" + url.QueryEscape(link) }

// SiteFailed returns the address of that page when scheduler could not answer.
func SiteFailed(site string) string { return site + "calendar/#failed" }
