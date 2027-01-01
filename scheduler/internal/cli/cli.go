// Package cli implements the service's commands and process seam.
package cli

import (
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
)

// Exit codes distinguish success, runtime failure and invalid invocation.
const (
	ExitSuccess      = 0
	ExitServerFailed = 1
	ExitUsage        = 2
)

// ExchangeTimeout bounds one whole request to Google and its answer.
const ExchangeTimeout = 10 * time.Second

// databaseName is where the database lives below the working directory, as
// diagnostics spell it.
const databaseName = "state/scheduler.db"

// Usage is the service's help text.
const Usage = `Usage: scheduler [--version|manifest|--help|db status]

Lets visitors schedule a video call with the owner.

With no arguments, serve on the inherited listening socket.
  --version  Print the release identity.
  manifest   Print the deployment manifest.
  --help     Print this help.
  db status  Report applied and pending database migrations.

Exit codes: 0 success; 1 server or database failure; 2 invalid usage or settings.
`

// Manifest is the deployment manifest printed by the manifest command.
const Manifest = `app = "scheduler"
description = "Lets visitors schedule a video call with the owner."
default = false
mcp = true
guests = true
secrets = ["SCHEDULER_GOOGLE_KEY", "SCHEDULER_MEET_URL"]

[env]
SCHEDULER_OWNER_NAME = "Michael Greenly"
SCHEDULER_OWNER_EMAIL = "mike@michaelgreenly.dev"
SCHEDULER_OWNER_PHONE = "(218) 380-7803"
SCHEDULER_HOURS = "9-17"
SCHEDULER_DAYS = "monday-friday"
SCHEDULER_TIME_ZONE = "America/Chicago"
SCHEDULER_GOOGLE_ACCOUNT = "mike@michaelgreenly.dev"
SCHEDULER_NOTICE_DAYS = "2"
SCHEDULER_REQUESTS_PER_HOUR = "5"
SCHEDULER_MAX_HOLDS = "5"
SCHEDULER_EMAILS_PER_DAY = "30"
SCHEDULER_SITE_URL = "https://michaelgreenly.dev/schedule/"

[database]
engine = "sqlite"
path = "state/scheduler.db"

[resources]
memory_max = "128M"

[home]
group = "application"

[pages]
origin = "https://michaelgreenly.dev"
path = "/visitor/"
`

// NginxConf hides the suite's internal bus paths at the public host.
const NginxConf = "location = /events { return 404; }\nlocation = /declarations { return 404; }\n"

// Process carries the process boundary and runtime dependencies. A nil HTTP is
// the stand-in Google in a sandbox and the client of DefaultHTTP elsewhere, and
// a nil Sink or EventSink is the socket of telemetry or of the event bus.
type Process struct {
	Args      []string
	LookupEnv func(key string) (string, bool)
	Unsetenv  func(key string) error
	Pid       int
	Stdout    io.Writer
	Stderr    io.Writer
	Version   string
	Inherit   func(fd uintptr) (net.Listener, error)
	Now       func() time.Time
	Sleep     func(ctx context.Context, d time.Duration)
	After     func(d time.Duration) <-chan time.Time
	Rand      io.Reader
	Dir       string
	Sink      telemetry.Sink
	EventSink events.Sink
	MCP       func(w *telemetry.Writer) *mcp.Server
	HTTP      *http.Client
}

// DefaultHTTP returns a new client for Google, bounded by ExchangeTimeout.
func DefaultHTTP() *http.Client { return &http.Client{Timeout: ExchangeTimeout} }

// Run executes a command or serves until the context is cancelled.
func Run(ctx context.Context, p Process) int {
	if len(p.Args) == 0 {
		s, err := settings.Read(p.LookupEnv)
		if err != nil {
			_, _ = p.Stderr.Write([]byte("scheduler: " + err.Error() + "\n"))
			return ExitUsage
		}
		return serve(ctx, p, s)
	}
	if len(p.Args) == 1 {
		var product string
		switch p.Args[0] {
		case "--version":
			product = p.Version + "\n"
		case "manifest":
			product = Manifest
		case "--help":
			product = Usage
		default:
			return usageError(p, p.Args[0])
		}
		_, _ = io.WriteString(p.Stdout, product)
		return ExitSuccess
	}
	if p.Args[0] == "db" && p.Args[1] == "status" && len(p.Args) == 2 {
		err := db.Status(ctx, db.Config{Path: databasePath(p), Migrations: scheduler.Migrations()}, p.Stdout)
		if err != nil {
			return runtimeError(p, err.Error())
		}
		return ExitSuccess
	}
	arg := p.Args[0]
	switch arg {
	case "db":
		arg = p.Args[1]
		if arg == "status" {
			arg = p.Args[2]
		}
	case "--version", "manifest", "--help":
		arg = p.Args[1]
	}
	return usageError(p, arg)
}

func databasePath(p Process) string { return filepath.Join(p.Dir, filepath.FromSlash(databaseName)) }

func usageError(p Process, arg string) int {
	kind := "command"
	if strings.HasPrefix(arg, "-") {
		kind = "option"
	}
	_, _ = p.Stderr.Write([]byte("scheduler: unknown " + kind + " '" + arg + "'\n\nsee 'scheduler --help' for usage\n"))
	return ExitUsage
}

func runtimeError(p Process, text string) int {
	_, _ = p.Stderr.Write([]byte("scheduler: " + strings.ReplaceAll(text, "\n", " ") + "\n"))
	return ExitServerFailed
}
