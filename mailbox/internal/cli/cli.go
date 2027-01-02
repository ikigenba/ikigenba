// Package cli runs the program: its commands, and the service on the socket it is
// passed.
package cli

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/mailbox"
	"github.com/ikigenba/ikigenba/mailbox/internal/pages"
	"github.com/ikigenba/ikigenba/mailbox/internal/settings"
)

// The exit codes: a caller's mistake is told from trouble on the host.
const (
	ExitSuccess      = 0
	ExitServerFailed = 1
	ExitUsage        = 2
)

// Usage is the help text.
const Usage string = `Usage: mailbox [command]

Keep a mailbox for each session of an agent or a person, and hand a message over
the moment it arrives. With no command, serve on the socket systemd passes in.

Commands:
  manifest    print the deployment manifest
  db status   print the applied and the pending migrations

Options:
  --help      print this help
  --version   print the release

Exit codes:
  0  success
  1  the socket, the database or the server failed
  2  wrong arguments or settings, or no socket was passed in
`

// Manifest is the deployment manifest, etc/manifest.toml.
const Manifest string = `app = "mailbox"
description = "` + pages.Description + `"
default = false
mcp = false
guests = false
secrets = []

[database]
engine = "sqlite"
path = "state/mailbox.db"

[resources]
memory_max = "128M"

[home]
group = "core"
`

// NginxConf is the nginx fragment, etc/nginx.conf.
const NginxConf string = "proxy_read_timeout 3600s;\n"

// Process is everything the program takes from the operating system. A nil
// Inherit, Now, Sleep, After or Rand stands for the real one.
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
	Banner    func(u page.User) page.Banner
	Sink      telemetry.Sink
}

// Run does what the arguments ask for, or with none serves until ctx is done, and
// returns the exit code.
func Run(ctx context.Context, p Process) int {
	switch {
	case slices.Equal(p.Args, []string{"--version"}):
		return p.print(p.Version + "\n")
	case slices.Equal(p.Args, []string{"manifest"}):
		return p.print(Manifest)
	case slices.Equal(p.Args, []string{"--help"}):
		return p.print(Usage)
	case slices.Equal(p.Args, []string{"db", "status"}):
		if err := db.Status(ctx, db.Config{Path: p.database(), Migrations: mailbox.Migrations()}, p.Stdout); err != nil {
			return p.failed(err.Error())
		}
		return ExitSuccess
	}
	if len(p.Args) > 0 {
		return p.refused("cannot take the argument '" + stray(p.Args) + "'\n\nsee 'mailbox --help' for what it takes")
	}
	s, err := settings.Read(p.LookupEnv)
	if err != nil {
		return p.refused(err.Error())
	}
	return p.serve(ctx, s)
}

// stray is the first argument of a refused command line that no command takes, or
// db when that stands alone.
func stray(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	switch args[0] {
	case "--version", "manifest", "--help":
		return args[1]
	case "db":
		if args[1] == "status" {
			return args[2]
		}
		return args[1]
	}
	return args[0]
}

func (p Process) database() string { return filepath.Join(p.Dir, "state", "mailbox.db") }

func (p Process) print(product string) int {
	_, _ = io.WriteString(p.Stdout, product)
	return ExitSuccess
}

// refused says what the caller did wrong.
func (p Process) refused(text string) int {
	_, _ = io.WriteString(p.Stderr, "mailbox: "+text+"\n")
	return ExitUsage
}

// failed says on one line what failed on the host.
func (p Process) failed(text string) int {
	_, _ = io.WriteString(p.Stderr, "mailbox: "+strings.ReplaceAll(text, "\n", " ")+"\n")
	return ExitServerFailed
}
