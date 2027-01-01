// Package pages answers mailbox's pages: the landing page, the about screen and
// the not-found page.
package pages

import (
	"bytes"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/mailbox"
)

// ServiceName is the name the suite knows the service by.
const ServiceName = "mailbox"

// Description is the service's one line, in the manifest and on the about screen.
const Description string = "Messages between agents and people, each at a name on a host"

// LandingData is what the landing template receives.
type LandingData struct{ Banner page.Banner }

// AboutData is what the about template receives.
type AboutData struct {
	Banner      page.Banner
	Description string
}

// NoticeData is what the notfound template receives.
type NoticeData struct{ Banner page.Banner }

// Config supplies the banner and the services file that says where auth is.
type Config struct {
	Banner       func(u page.User) page.Banner
	ServicesPath string
}

// Handler answers the pages and the files they share with the suite.
func Handler(cfg Config) http.Handler {
	templates := template.Must(page.Templates().ParseFS(mailbox.Assets(), "*.html"))
	static := page.Static()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if strings.HasPrefix(path, page.StaticPrefix) {
			static.ServeHTTP(w, r)
			return
		}
		found := path == "/" || path == "/about"
		if found && r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		banner := cfg.Banner(user(r, cfg.ServicesPath))
		banner.Trail = nil
		status, name, data := http.StatusOK, "landing", any(LandingData{Banner: banner})
		switch {
		case !found:
			status, name, data = http.StatusNotFound, "notfound", NoticeData{Banner: banner}
		case path == "/about":
			banner.Trail = []page.Level{{Name: "about", URL: "/about"}}
			name, data = "about", AboutData{Banner: banner, Description: Description}
		}
		var body bytes.Buffer
		if err := templates.ExecuteTemplate(&body, name, data); err != nil {
			panic(err) // The templates are the binary's own, and the data theirs.
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(body.Len()))
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body.Bytes())
		}
	})
}

// user is the signed-in person with the addresses of their profile and of signing
// out, both at auth.
func user(r *http.Request, servicesPath string) page.User {
	// A file that cannot be read has no entry for auth.
	list, _ := services.Read(servicesPath)
	entry, ok := list.Find("auth")
	auth := entry.URL
	if !ok {
		scheme := "https"
		if r.Header.Get("X-Forwarded-Proto") == "http" {
			scheme = "http"
		}
		host := (&url.URL{Host: r.Host}).Hostname()
		auth = scheme + "://auth." + strings.TrimPrefix(host, ServiceName+".")
	}
	return page.User{Email: r.Header.Get("X-User-Email"), ProfileURL: auth + "/", LogoutURL: auth + "/logout"}
}
