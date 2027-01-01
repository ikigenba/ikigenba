// Package web assembles scheduler's routes and the identity each one takes.
package web

import (
	"net/http"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
)

// Config supplies what the routes share. Visitor answers every path that begins
// /visitor/, and Pages every other but /mcp and the event bus's /events and
// /declarations, which tells what Events declares.
type Config struct {
	MCP            *mcp.Server
	Pages, Visitor http.Handler
	Calls          *calls.Engine
	Settings       settings.Settings
	Telemetry      *telemetry.Writer
	Events         *events.Emitter
	Now            func() time.Time
}

// Handler registers the tools once and dispatches by path alone, without
// cleaning it.
func Handler(cfg Config) http.Handler {
	tools.Register(cfg.MCP, tools.Config{Calls: cfg.Calls, Settings: cfg.Settings, Now: cfg.Now})
	mcpHandler := identity.Require(cfg.MCP)
	pagesHandler := identity.Optional(cfg.Pages)
	deliveryHandler := events.DeliveryHandler(nil)
	declarationsHandler := events.DeclarationsHandler(cfg.Events, nil)
	return telemetry.Middleware(cfg.Telemetry, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/mcp":
			mcpHandler.ServeHTTP(w, r)
		case r.URL.Path == "/events":
			deliveryHandler.ServeHTTP(w, r)
		case r.URL.Path == "/declarations":
			declarationsHandler.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/visitor/"):
			cfg.Visitor.ServeHTTP(w, r)
		default:
			pagesHandler.ServeHTTP(w, r)
		}
	}))
}
