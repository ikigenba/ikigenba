package server_test

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/server"
)

// R-P45G-3JYJ: each conversion compiles only for exactly this shape.
func TestExportedShapes(_ *testing.T) {
	func(func(ctx context.Context, ln net.Listener, h http.Handler, drain time.Duration, stop func(ctx context.Context)) error) {
	}(server.Serve)
	e := server.DrainError(struct{ Unfinished int }{2})
	func(interface{ Error() string }) {}(&e)
}
