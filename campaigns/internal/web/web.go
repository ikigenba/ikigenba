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
}

type codeKey struct{}

// Handler builds the service's routes, registering its tools once.
func Handler(cfg Config) http.Handler {
	tools.Register(cfg.MCP, tools.Config{Store: cfg.Store, Telemetry: cfg.Telemetry, Events: cfg.Events, Candidates: cfg.Candidates, Artifacts: cfg.Artifacts, LinkPrefix: cfg.Settings.LinkPrefix, DefaultDestination: cfg.Settings.DefaultDestination, Pages: cfg.Pages})
	ps, err := pages.Load()
	if err != nil {
		panic(err)
	}
	ph := identity.Optional(pages.Handler(pages.Config{Banner: cfg.Banner, Pages: ps, ServicesPath: cfg.ServicesPath, Store: cfg.Store, Candidates: cfg.Candidates, MCP: cfg.MCP}))
	lc := links.Config{Store: cfg.Store, Telemetry: cfg.Telemetry, Events: cfg.Events, DefaultDestination: cfg.Settings.DefaultDestination, Unknown: cfg.Unknown, Pages: cfg.Pages}
	lh, vh, ch := links.Handler(lc), links.Visitor(lc), calls.Handler(cfg.Store)
	mh := identity.Require(events.Middleware(cfg.MCP))
	sh := identity.Optional(page.Static())
	dh := events.DeclarationsHandler(cfg.Events, nil)
	eh := events.DeliveryHandler(nil)
	return hideCode(telemetry.Middleware(cfg.Telemetry, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/events":
			eh.ServeHTTP(w, r)
		case r.URL.Path == "/declarations":
			dh.ServeHTTP(w, r)
		case r.URL.Path == "/mcp":
			mh.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/t/"):
			lh.ServeHTTP(w, withCode(r))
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

// hideCode keeps the code of a link out of the trail: the middleware beneath
// records the path it is handed, so it is handed /t/ alone and the address the
// request came with waits in the context for withCode.
func hideCode(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/t/") {
			came := r.URL
			r = r.WithContext(context.WithValue(r.Context(), codeKey{}, came))
			r.URL = &url.URL{Path: "/t/", RawQuery: came.RawQuery}
		}
		next.ServeHTTP(w, r)
	})
}

func withCode(r *http.Request) *http.Request {
	if came, ok := r.Context().Value(codeKey{}).(*url.URL); ok {
		r = r.WithContext(r.Context())
		r.URL = came
	}
	return r
}
