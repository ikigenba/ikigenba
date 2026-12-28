// Package urls builds the addresses scheduler sends people to, for signing in
// and on the owner's site, and tells whether a form came from its own page.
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
	if list, err := services.Read(servicesPath); err == nil {
		if e, _ := list.Find("auth"); e.URL != "" {
			return strings.TrimRight(e.URL, "/")
		}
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

// SiteCalendar returns the address of the calendar on the owner's site, in zone
// when it is not empty. site is the address below which the visitor's pages are.
func SiteCalendar(site, zone string) string {
	if zone == "" {
		return site
	}
	return site + "?zone=" + url.QueryEscape(zone)
}

// SiteDetails returns the address of the site's form for one hour; fix is the
// correcting secret of the hold it corrects, or empty. Both come after the #,
// which a browser sends to no server.
func SiteDetails(site, hour, zone, fix string) string {
	u := SiteCalendar(site, zone) + "#time=" + url.QueryEscape(hour)
	if fix != "" {
		u += "&fix=" + url.QueryEscape(fix)
	}
	return u
}

// SiteConfirm returns the address of the site's page that confirms a booking,
// the link after the # too.
func SiteConfirm(site, link string) string { return site + "confirm/#k=" + url.QueryEscape(link) }

// SiteCancel returns the address of the site's page that cancels a booking.
func SiteCancel(site, link string) string { return site + "cancel/#k=" + url.QueryEscape(link) }

// SiteEntry returns the address of the site's page for a booking's calendar file.
func SiteEntry(site, link string) string { return site + "calendar/#k=" + url.QueryEscape(link) }

// SiteFailed returns the address of that page when scheduler could not answer.
func SiteFailed(site string) string { return site + "calendar/#failed" }
