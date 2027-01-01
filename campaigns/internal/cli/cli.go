// Package cli implements campaigns' command and injected process seam.
package cli

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ikigenba/ikigenba/appkit/artifacts"
	"github.com/ikigenba/ikigenba/appkit/candidates"
	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/campaigns"
	"github.com/ikigenba/ikigenba/campaigns/internal/checks"
	"github.com/ikigenba/ikigenba/campaigns/internal/email"
	"github.com/ikigenba/ikigenba/campaigns/internal/links"
	"github.com/ikigenba/ikigenba/campaigns/internal/pages"
	"github.com/ikigenba/ikigenba/campaigns/internal/server"
	"github.com/ikigenba/ikigenba/campaigns/internal/settings"
	"github.com/ikigenba/ikigenba/campaigns/internal/standin"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
	"github.com/ikigenba/ikigenba/campaigns/internal/web"
)

// Exit codes distinguish success, service failure and usage errors.
const (
	ExitSuccess      = 0
	ExitServerFailed = 1
	ExitUsage        = 2
)

// Usage describes the command to a person.
const Usage string = "Usage: campaigns [--version|manifest|--help|db status]\n\nKeep outreach campaigns and track their visits.\nWith no arguments, serve on the socket systemd passes in.\ndb status reports database migrations.\n--version prints the release identity; manifest prints deployment settings.\n--help prints this help.\n\nExit codes: 0 success, 1 server or database failure, 2 usage error.\n"

// Manifest is the deployment contract.
const Manifest = "app = \"campaigns\"\ndescription = \"" + pages.Description + "\"\ndefault = false\nmcp = true\nguests = true\nsecrets = [\"CAMPAIGNS_GOOGLE_KEY\"]\n\n[env]\nCAMPAIGNS_DEFAULT_DESTINATION = \"https://michaelgreenly.dev/\"\nCAMPAIGNS_LINK_PREFIX = \"https://michaelgreenly.dev/c/?t=\"\nCAMPAIGNS_GOOGLE_ACCOUNT = \"mike@michaelgreenly.dev\"\nCAMPAIGNS_OWNER_NAME = \"Michael Greenly\"\nCAMPAIGNS_UNSUBSCRIBE_PAGE = \"https://michaelgreenly.dev/unsubscribe/\"\n\n[database]\nengine = \"sqlite\"\npath = \"state/campaigns.db\"\n\n[resources]\nmemory_max = \"128M\"\n\n[home]\ngroup = \"application\"\n\n[pages]\norigin = \"https://michaelgreenly.dev\"\npath = \"/visitor/\"\n"

// NginxConf hides the bus's and the scheduler's routes from public ingress.
const NginxConf = "location = /events { return 404; }\nlocation = /declarations { return 404; }\nlocation = /calls { return 404; }\nlocation = /tracking { return 404; }\n"

// reconcileBatch bounds one write of the repair made at every start.
const reconcileBatch = 500

// Process supplies every host-dependent operation used by Run.
type Process struct {
	Args                   []string
	LookupEnv              func(key string) (string, bool)
	Unsetenv               func(key string) error
	Pid                    int
	Stdout                 io.Writer
	Stderr                 io.Writer
	Version                string
	Inherit                func(fd uintptr) (net.Listener, error)
	Now                    func() time.Time
	Sleep                  func(ctx context.Context, d time.Duration)
	SweepAfter, CheckAfter func(d time.Duration) <-chan time.Time
	HTTP                   *http.Client
	Rand                   io.Reader
	Dir                    string
	Sink                   telemetry.Sink
	EventSink              events.Sink
	Banner                 func(u page.User) page.Banner
	MCP                    func(w *telemetry.Writer) *mcp.Server
}

type lockedReader struct {
	mu sync.Mutex
	r  io.Reader
}

func (r *lockedReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.r.Read(p)
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}
func diagnostic(w io.Writer, s string) {
	_, _ = w.Write([]byte("campaigns: " + strings.ReplaceAll(s, "\n", " ") + "\n"))
}

// Run executes a command or serves until ctx is cancelled.
func Run(ctx context.Context, p Process) int {
	if len(p.Args) > 0 {
		return command(ctx, p)
	}
	s, err := settings.Read(p.LookupEnv)
	if err != nil {
		_, _ = p.Stderr.Write([]byte("campaigns: " + err.Error() + "\n"))
		return ExitUsage
	}
	pid, _ := p.LookupEnv("LISTEN_PID")
	fds, _ := p.LookupEnv("LISTEN_FDS")
	n, _ := strconv.Atoi(fds)
	if pid != strconv.Itoa(p.Pid) || n < 1 {
		_, _ = p.Stderr.Write([]byte("campaigns: no socket was passed in\n\nrun it under systemd, with a listening socket passed in\n"))
		return ExitUsage
	}
	if n > 1 {
		_, _ = fmt.Fprintf(p.Stderr, "campaigns: %s sockets were passed in, expected 1\n\nrun it under systemd, with a listening socket passed in\n", fds)
		return ExitUsage
	}
	if p.Unsetenv != nil {
		for _, key := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
			_ = p.Unsetenv(key)
		}
	}
	ln, err := p.Inherit(3)
	if err != nil {
		diagnostic(p.Stderr, err.Error())
		return ExitServerFailed
	}
	defer func() { _ = ln.Close() }()
	stderr := &lockedWriter{w: p.Stderr}
	d, err := db.Open(ctx, db.Config{Path: filepath.Join(p.Dir, "state", "campaigns.db"), Migrations: campaigns.Migrations(), Now: p.Now, Service: pages.ServiceName, Stderr: stderr})
	if err != nil {
		diagnostic(p.Stderr, "cannot open database state/campaigns.db: "+err.Error())
		return ExitServerFailed
	}
	defer func() { _ = d.Close() }()
	rnd := &lockedReader{r: p.Rand}
	st := store.New(d, store.Config{Now: p.Now, Rand: rnd})
	for more := true; more; {
		if more, err = st.Reconcile(ctx, reconcileBatch); err != nil {
			diagnostic(p.Stderr, "cannot bring database state/campaigns.db up to date: "+err.Error())
			return ExitServerFailed
		}
	}
	bus := p.EventSink
	if bus == nil {
		bus = events.NewSocketSink()
	}
	w := telemetry.New(telemetry.Config{Service: pages.ServiceName, Version: p.Version, Sink: p.Sink, Stderr: stderr, Now: p.Now, Sleep: p.Sleep, Rand: rnd})
	em := events.New(events.Config{Service: pages.ServiceName, Sink: links.Sink(bus, st), Stderr: stderr, Now: p.Now, Sleep: p.Sleep, Rand: rnd, Telemetry: w, Emits: trail.Emits()})
	path, _ := p.LookupEnv(services.Variable)
	var cc *candidates.Client
	var ac *artifacts.Client
	if list, e := services.Read(path); e == nil {
		if entry, ok := list.Find("candidates"); ok {
			cc = candidates.NewClient(candidates.ClientConfig{Service: entry, Telemetry: w})
		}
		if entry, ok := list.Find("artifacts"); ok {
			ac = artifacts.NewClient(artifacts.ClientConfig{Service: entry, Telemetry: w})
		}
	}
	checker := checks.New(p.HTTP, s.DefaultDestination)
	google := p.HTTP
	if _, sandboxed := p.LookupEnv("IKIGENBA_SANDBOX"); sandboxed {
		google = standin.Client(filepath.Join(p.Dir, "state", "sandbox-google"), s.GoogleTokenURL, s.GoogleSendURL)
	}
	sender := email.New(email.Config{HTTP: google, Key: s.GoogleKey, Account: s.GoogleAccount, Name: s.OwnerName, Page: s.UnsubscribePage, TokenURL: s.GoogleTokenURL, SendURL: s.GoogleSendURL, Scope: s.GoogleScope, Timeout: s.GoogleTimeout(), Now: p.Now})
	w.Ready()
	h := web.Handler(web.Config{Banner: p.Banner, MCP: p.MCP(w), ServicesPath: path, Store: st, Telemetry: w, Events: em, Candidates: cc, Artifacts: ac, Settings: s, Unknown: links.NewLimiter(p.Now), Pages: checker, Email: sender})
	if socket, _ := p.LookupEnv("NOTIFY_SOCKET"); socket != "" {
		if c, e := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: socket, Net: "unixgram"}); e == nil {
			_, _ = c.Write([]byte("READY=1"))
			_ = c.Close()
		}
	}
	work, cancel := context.WithCancel(ctx)
	swept := every(work, p.SweepAfter, time.Hour, func() {
		<-links.StartSweep(work, links.Config{Store: st, Telemetry: w, Events: em, DefaultDestination: s.DefaultDestination}, stderr)
	})
	checked := every(work, p.CheckAfter, time.Minute, func() {
		<-checks.StartPass(work, st, checker)
	})
	finish := func() {
		cancel()
		<-swept
		<-checked
	}
	defer finish()
	err = server.Serve(ctx, ln, h, s.Drain(), func(c context.Context) {
		finish()
		_ = em.Flush(c)
		reason := ""
		if cause := context.Cause(ctx); cause != nil {
			reason = cause.Error()
		}
		w.Shutdown(c, reason)
		em.Shutdown(c)
	})
	if err != nil {
		diagnostic(p.Stderr, err.Error())
		return ExitServerFailed
	}
	return ExitSuccess
}

// every runs one piece of background work each time a timer of its own fires,
// asking for the next timer only once the work has ended. The channel it
// returns closes when ctx has ended it.
func every(ctx context.Context, after func(time.Duration) <-chan time.Time, d time.Duration, work func()) <-chan struct{} {
	if after == nil {
		after = time.After
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-after(d):
			}
			if ctx.Err() == nil {
				work()
			}
		}
	}()
	return done
}

func command(ctx context.Context, p Process) int {
	if len(p.Args) == 1 {
		switch p.Args[0] {
		case "--version":
			_, _ = fmt.Fprintln(p.Stdout, p.Version)
			return ExitSuccess
		case "manifest":
			_, _ = io.WriteString(p.Stdout, Manifest)
			return ExitSuccess
		case "--help":
			_, _ = io.WriteString(p.Stdout, Usage)
			return ExitSuccess
		}
	}
	if len(p.Args) == 2 && p.Args[0] == "db" && p.Args[1] == "status" {
		err := db.Status(ctx, db.Config{Path: filepath.Join(p.Dir, "state", "campaigns.db"), Migrations: campaigns.Migrations()}, p.Stdout)
		if err != nil {
			diagnostic(p.Stderr, err.Error())
			return ExitServerFailed
		}
		return ExitSuccess
	}
	arg := p.Args[0]
	if len(p.Args) > 1 {
		switch arg {
		case "db":
			arg = p.Args[1]
			if arg == "status" && len(p.Args) > 2 {
				arg = p.Args[2]
			}
		case "--version", "manifest", "--help":
			arg = p.Args[1]
		}
	}
	kind := "command"
	if strings.HasPrefix(arg, "-") {
		kind = "option"
	}
	_, _ = fmt.Fprintf(p.Stderr, "campaigns: unknown %s '%s'\n\nsee 'campaigns --help' for usage\n", kind, arg)
	return ExitUsage
}
