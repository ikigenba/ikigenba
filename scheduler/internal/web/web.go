// Package web assembles scheduler's routes and the identity each one takes.
package web

import (
	"net/http"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
)

// Config supplies what the routes share. Pages answers every path but /mcp.
type Config struct {
	MCP       *mcp.Server
	Pages     http.Handler
	Calls     *calls.Engine
	Settings  settings.Settings
	Telemetry *telemetry.Writer
	Now       func() time.Time
}

// Handler registers the tools once and dispatches by path alone, without
// cleaning it. Every signed-in caller is handed to the engine first, which
// learns the user ids of the two Google accounts that way.
func Handler(cfg Config) http.Handler {
	tools.Register(cfg.MCP, tools.Config{Calls: cfg.Calls, Settings: cfg.Settings, Now: cfg.Now})
	mcpHandler := identity.Require(cfg.MCP)
	routes := identity.Optional(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, ok := identity.FromContext(r.Context()); ok && c.UserID != "" {
			// What cannot be learned now is learned from a later request.
			_ = cfg.Calls.Learn(r.Context(), c)
		}
		if r.URL.Path == "/mcp" {
			mcpHandler.ServeHTTP(w, r)
			return
		}
		cfg.Pages.ServeHTTP(w, r)
	}))
	return telemetry.Middleware(cfg.Telemetry, routes)
}
