package cli

import (
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/pages"
	"github.com/ikigenba/ikigenba/scheduler/internal/server"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/standin"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/visitor"
	"github.com/ikigenba/ikigenba/scheduler/internal/web"
)

// lastWord is the least time the trail has to deliver its last events, so that
// a drain used up by unfinished requests still leaves a service.stopping.
const lastWord = time.Second

const (
	// sandboxVariable is set, to anything, in a sandbox and nowhere else.
	sandboxVariable = "IKIGENBA_SANDBOX"
	// standinName is the folder of the stand-in Google below the working directory.
	standinName = "state/sandbox-google"
)

// lockedReader lets the packages that draw from one source draw one at a time.
type lockedReader struct {
	mu  sync.Mutex
	src io.Reader
}

func (r *lockedReader) Read(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.src.Read(b)
}

func serve(ctx context.Context, p Process, s settings.Settings) int {
	if text := socketProblem(p); text != "" {
		_, _ = p.Stderr.Write([]byte("scheduler: " + text + "\n\nrun it under systemd, with a listening socket passed in\n"))
		return ExitUsage
	}
	if p.Unsetenv != nil {
		for _, key := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
			_ = p.Unsetenv(key)
		}
	}
	ln, err := p.Inherit(3)
	if err != nil {
		return runtimeError(p, "cannot take the listening socket: "+err.Error())
	}
	defer func() { _ = ln.Close() }()
	// A stop asked for during the start is honoured once there is something to
	// stop, so it never reads as a database that cannot be opened.
	d, err := db.Open(context.WithoutCancel(ctx), db.Config{Path: databasePath(p), Migrations: scheduler.Migrations(), Now: p.Now, Service: pages.ServiceName})
	if err != nil {
		return runtimeError(p, "cannot open database "+databaseName+": "+err.Error())
	}
	defer func() { _ = d.Close() }()

	random := &lockedReader{src: p.Rand}
	sink := p.Sink
	if sink == nil {
		sink = telemetry.NewSocketSink()
	}
	after := p.After
	if after == nil {
		after = time.After
	}
	// Neither the writer nor the emitter has a Stderr: a serving scheduler writes
	// nothing there but what ends it.
	w := telemetry.New(telemetry.Config{Service: pages.ServiceName, Version: p.Version, Sink: sink, Now: p.Now, Sleep: p.Sleep, Rand: random})
	emitter := events.New(events.Config{Service: pages.ServiceName, Sink: p.EventSink, Now: p.Now, Sleep: p.Sleep, Rand: random, Telemetry: w, Emits: trail.Emits()})
	w.Ready()

	path, _ := p.LookupEnv(services.Variable)
	st := store.New(d, store.Config{
		Now: p.Now, Rand: random, Notice: s.Notice(), RequestsPerHour: s.RequestsPerHour, MaxHolds: s.MaxHolds, EmailsPerDay: s.EmailsPerDay,
		Write: func(kind string, b store.Booking, now time.Time) ([]byte, error) { return mails.Build(s, kind, b, now) },
	})
	g := google.New(google.Config{HTTP: googleHTTP(p), Key: s.GoogleKey, Account: s.GoogleAccount, Telemetry: w, Now: p.Now, After: after})
	c := campaigns.New(campaigns.Config{ServicesPath: path, Telemetry: w, After: after})
	engine := calls.New(calls.Config{Store: st, Google: g, Campaigns: c, Settings: s, Telemetry: w, Events: emitter, Now: p.Now, After: after})
	h := web.Handler(web.Config{
		MCP:       p.MCP(w),
		Pages:     pages.New(pages.Config{Calls: engine, Settings: s, ServicesPath: path, Now: p.Now}),
		Visitor:   visitor.New(visitor.Config{Calls: engine, Settings: s, Now: p.Now}),
		Calls:     engine,
		Settings:  s,
		Telemetry: w,
		Events:    emitter,
		Now:       p.Now,
	})

	if notify, _ := p.LookupEnv("NOTIFY_SOCKET"); notify != "" {
		notifyReady(notify)
	}
	engine.Start(ctx)
	stopped := false
	stop := func(c context.Context) {
		stopped = true
		// The engine's last events go before the emitter ends, and what that gives
		// up goes to the trail, which ends last.
		engine.Stop(c)
		emitter.Shutdown(c)
		reason := "serving failed"
		if cause := context.Cause(ctx); cause != nil {
			reason = cause.Error()
		}
		shutdown(c, w, reason)
	}
	err = server.Serve(ctx, ln, h, s.Drain(), stop)
	if !stopped {
		// A listener that failed leaves the stopping to Run.
		c, cancel := context.WithTimeout(context.Background(), s.Drain())
		stop(c)
		cancel()
	}
	if err != nil {
		return runtimeError(p, err.Error())
	}
	return ExitSuccess
}

// googleHTTP is the client every request to Google goes through.
func googleHTTP(p Process) *http.Client {
	if p.HTTP != nil {
		return p.HTTP
	}
	if _, sandbox := p.LookupEnv(sandboxVariable); sandbox {
		return standin.Client(filepath.Join(p.Dir, filepath.FromSlash(standinName)))
	}
	return DefaultHTTP()
}

// shutdown ends the trail with reason, giving it what is left of c and never
// less than lastWord.
func shutdown(c context.Context, w *telemetry.Writer, reason string) {
	least, cancelLeast := context.WithTimeout(context.Background(), lastWord)
	defer cancelLeast()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	context.AfterFunc(c, func() { context.AfterFunc(least, cancel) })
	w.Shutdown(ctx, reason)
}

// socketProblem says what is wrong with the sockets passed in, and is empty
// when exactly one was.
func socketProblem(p Process) string {
	pid, _ := p.LookupEnv("LISTEN_PID")
	fds, _ := p.LookupEnv("LISTEN_FDS")
	if pid != strconv.Itoa(p.Pid) || strings.Trim(fds, "0123456789") != "" || strings.Trim(fds, "0") == "" {
		return "no socket was passed in"
	}
	if strings.TrimLeft(fds, "0") != "1" {
		return fds + " sockets were passed in, expected 1"
	}
	return ""
}

func notifyReady(name string) {
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: name, Net: "unixgram"})
	if err != nil {
		return
	}
	_, _ = c.Write([]byte("READY=1"))
	_ = c.Close()
}
