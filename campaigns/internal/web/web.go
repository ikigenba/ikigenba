// Package web composes campaigns' authenticated and guest routes.
package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/ikigenba/ikigenba/appkit/artifacts"
	"github.com/ikigenba/ikigenba/appkit/candidates"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/campaigns/internal/calls"
	"github.com/ikigenba/ikigenba/campaigns/internal/checks"
	"github.com/ikigenba/ikigenba/campaigns/internal/email"
	"github.com/ikigenba/ikigenba/campaigns/internal/links"
	"github.com/ikigenba/ikigenba/campaigns/internal/pages"
	"github.com/ikigenba/ikigenba/campaigns/internal/settings"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/tools"
)

// Config supplies the shared services of every route.
type Config struct {
	Banner       func(u page.User) page.Banner
	MCP          *mcp.Server
	ServicesPath string
	Store        *store.Store
	Telemetry    *telemetry.Writer
	Events       *events.Emitter
	Candidates   *candidates.Client
	Artifacts    *artifacts.Client
	Settings     settings.Settings
	Unknown      *links.Limiter
	Pages        *checks.Checker
	Email        *email.Sender
}

type addressKey struct{}

// Handler builds the service's routes, registering its tools once.
func Handler(cfg Config) http.Handler {
	tools.Register(cfg.MCP, tools.Config{Store: cfg.Store, Telemetry: cfg.Telemetry, Events: cfg.Events, Candidates: cfg.Candidates, Artifacts: cfg.Artifacts, LinkPrefix: cfg.Settings.LinkPrefix, DefaultDestination: cfg.Settings.DefaultDestination, Pages: cfg.Pages, Email: cfg.Email})
	ps, err := pages.Load()
	if err != nil {
		panic(err)
	}
	ph := identity.Optional(pages.Handler(pages.Config{Banner: cfg.Banner, Pages: ps, ServicesPath: cfg.ServicesPath, Store: cfg.Store, Candidates: cfg.Candidates, MCP: cfg.MCP}))
	lc := links.Config{Store: cfg.Store, Telemetry: cfg.Telemetry, Events: cfg.Events, DefaultDestination: cfg.Settings.DefaultDestination, Unknown: cfg.Unknown, Pages: cfg.Pages}
	lh, vh, ch := links.Handler(lc), links.Visitor(lc), calls.Handler(cfg.Store)
	mh := identity.Require(events.Middleware(cfg.MCP))
	sh := identity.Optional(page.Static())
	accepted := calls.Handlers(cfg.Store)
	dh := events.DeclarationsHandler(cfg.Events, accepted)
	eh := events.DeliveryHandler(accepted)
	return hideAddress(telemetry.Middleware(cfg.Telemetry, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = withAddress(r)
		switch {
		case r.URL.Path == "/events":
			eh.ServeHTTP(w, r)
		case r.URL.Path == "/declarations":
			dh.ServeHTTP(w, r)
		case r.URL.Path == "/mcp":
			mh.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/t/"):
			lh.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/visitor/"):
			vh.ServeHTTP(w, r)
		case r.URL.Path == "/calls" || r.URL.Path == "/tracking":
			ch.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/_appkit/"):
			sh.ServeHTTP(w, r)
		default:
			ph.ServeHTTP(w, r)
		}
	})))
}

// recordedPath is what the trail may hold of a path: one campaigns serves, its
// variable part replaced, or a word for any other, so that a code in an address
// never gets there however it was written.
func recordedPath(path string) string {
	switch path {
	case "/", "/about", "/tools", "/mcp", "/events", "/declarations", "/visitor/visit", "/visitor/unsubscribe", "/calls", "/tracking":
		return path
	}
	switch {
	case strings.HasPrefix(path, "/t/"):
		return "/t/{code}"
	case strings.HasPrefix(path, "/campaigns/"):
		return "/campaigns/{id}"
	case strings.HasPrefix(path, "/_appkit/"):
		return "/_appkit/{file}"
	}
	return "other"
}

// hideAddress hands the middleware beneath, which records the path it is given,
// the recorded path; the address waits in the context for withAddress.
func hideAddress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		came := r.URL
		r = r.WithContext(context.WithValue(r.Context(), addressKey{}, came))
		r.URL = &url.URL{Path: recordedPath(came.Path)}
		next.ServeHTTP(w, r)
	})
}

func withAddress(r *http.Request) *http.Request {
	if came, ok := r.Context().Value(addressKey{}).(*url.URL); ok {
		r = r.WithContext(r.Context())
		r.URL = came
	}
	return r
}
