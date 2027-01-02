// Package web is the route table: which handler answers a path, and what every
// route takes.
package web

import (
	"net/http"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
)

// Config supplies the handlers and the writer of the request events.
type Config struct {
	API, Pages http.Handler
	Telemetry  *telemetry.Writer
}

// Handler routes by the path as it is, for signed-in users alone, and records
// every request.
func Handler(cfg Config) http.Handler {
	routes := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/register", "/api/end", "/api/send", "/api/watch", "/api/wait", "/api/list":
			cfg.API.ServeHTTP(w, r)
		default:
			cfg.Pages.ServeHTTP(w, r)
		}
	})
	return telemetry.Middleware(cfg.Telemetry, identity.Require(routes))
}
