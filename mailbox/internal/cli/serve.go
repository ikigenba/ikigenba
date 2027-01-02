package cli

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/mailbox"
	"github.com/ikigenba/ikigenba/mailbox/internal/api"
	"github.com/ikigenba/ikigenba/mailbox/internal/pages"
	"github.com/ikigenba/ikigenba/mailbox/internal/server"
	"github.com/ikigenba/ikigenba/mailbox/internal/settings"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
	"github.com/ikigenba/ikigenba/mailbox/internal/web"
)

func (p Process) serve(ctx context.Context, s settings.Settings) int {
	if p.Inherit == nil {
		p.Inherit = inherit
	}
	if p.Now == nil {
		p.Now = time.Now
	}
	if p.After == nil {
		p.After = time.After
	}
	if !p.passed() {
		return p.refused("one listening socket is needed as descriptor 3\n\nrun it under systemd, which passes the socket in")
	}
	ln, err := p.Inherit(3)
	if err != nil {
		return p.failed("cannot take the socket: " + err.Error())
	}
	defer func() { _ = ln.Close() }()
	// A stop asked for meanwhile is for the server, which then stops at once.
	d, err := db.Open(context.WithoutCancel(ctx), db.Config{Path: p.database(), Migrations: mailbox.Migrations(), Now: p.Now})
	if err != nil {
		return p.failed("cannot open the database state/mailbox.db: " + err.Error())
	}
	defer func() { _ = d.Close() }()
	records := store.New(d, store.Config{Now: p.Now, Silent: seconds(s.SilentSeconds)})
	if err := records.Settle(context.WithoutCancel(ctx)); err != nil {
		return p.failed("cannot settle the records in state/mailbox.db: " + err.Error())
	}

	// Without a Stderr the writer says nothing of an event it cannot deliver.
	trail := telemetry.New(telemetry.Config{Service: pages.ServiceName, Version: p.Version, Sink: p.Sink, Now: p.Now, Sleep: p.Sleep, Rand: p.Rand})
	trail.Ready()
	calls := api.New(api.Config{Store: records, After: p.After, Hold: seconds(s.HoldSeconds), MaxWaits: s.MaxWaits})
	servicesPath, _ := p.LookupEnv(services.Variable)
	h := web.Handler(web.Config{
		API:       calls,
		Pages:     pages.Handler(pages.Config{Banner: p.Banner, ServicesPath: servicesPath}),
		Telemetry: trail,
	})
	p.ready()

	var drained time.Time
	err = server.Serve(ctx, ln, h, seconds(s.HeaderSeconds), seconds(s.DrainSeconds), func(allowance context.Context) {
		drained, _ = allowance.Deadline()
		calls.Stop()
	})
	var cut *server.DrainError
	var reason string
	if err == nil || errors.As(err, &cut) {
		reason = context.Cause(ctx).Error()
	} else {
		reason = err.Error()
	}
	last, cancel := context.WithTimeout(context.Background(), max(time.Until(drained), seconds(s.LastEventsSeconds)))
	defer cancel()
	trail.Shutdown(last, reason)
	if err != nil {
		return p.failed(err.Error())
	}
	return ExitSuccess
}

func seconds(n int) time.Duration { return time.Duration(n) * time.Second }

// passed says whether systemd passed this process one socket. The variables that
// say so are for this process alone, so none is left for another.
func (p Process) passed() bool {
	pid, _ := p.LookupEnv("LISTEN_PID")
	count, _ := p.LookupEnv("LISTEN_FDS")
	if p.Unsetenv != nil {
		for _, key := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
			_ = p.Unsetenv(key)
		}
	}
	return pid == strconv.Itoa(p.Pid) && count == "1"
}

// ready tells systemd, when it asked to be told, that connections are answered.
// When that fails systemd ends the start itself.
func (p Process) ready() {
	address, _ := p.LookupEnv("NOTIFY_SOCKET")
	if address == "" {
		return
	}
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: address, Net: "unixgram"})
	if err != nil {
		return
	}
	_, _ = c.Write([]byte("READY=1"))
	_ = c.Close()
}

// inherit takes the listener that was passed in as the descriptor.
func inherit(fd uintptr) (net.Listener, error) {
	f := os.NewFile(fd, "the inherited socket")
	defer func() { _ = f.Close() }()
	return net.FileListener(f)
}
