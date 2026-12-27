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
// cleaning it.
func Handler(cfg Config) http.Handler {
	tools.Register(cfg.MCP, tools.Config{Calls: cfg.Calls, Settings: cfg.Settings, Now: cfg.Now})
	mcpHandler := identity.Require(cfg.MCP)
	pagesHandler := identity.Optional(cfg.Pages)
	return telemetry.Middleware(cfg.Telemetry, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			mcpHandler.ServeHTTP(w, r)
			return
		}
		pagesHandler.ServeHTTP(w, r)
	}))
}
