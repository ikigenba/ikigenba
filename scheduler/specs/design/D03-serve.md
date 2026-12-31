# D03-serve

The serve path: from `cli.Run` with no arguments to the process being gone, and the route table with the identity each route takes. Behind the routes there is also background work, which reads the calendar, sends the emails and tells campaigns (`D07-calls`, `D15-tracking`); it runs from the start to the stop, whether or not anybody sends a request.

## The start

The settings are checked first (`D01-layout-and-run-seam`), then that systemd passed in exactly one socket, as descriptor 3. Without it the scheduler refuses to start and leaves nothing behind, since it binds nothing itself and a run by hand is most likely a mistake. The variables that announce the socket are taken out of the environment through `Unsetenv` once they are read, as they speak to this process alone. A socket that cannot be taken or a database that cannot be opened ends the start with one line that says why, before anything is told that the scheduler is ready.

A start waits for nothing outside the host. Google may be slow or away, so `READY=1` goes out before the calendar is first read. What a visitor gets until then is in `D14-visitor-calls`. A key that cannot be read stops the start, as any setting does; one Google refuses does not, because only asking Google can show that.

## The routes

The request's `URL.Path` alone decides, which is the path with its percent-encoding undone, so `/%6dcp` is `/mcp`. Nothing cleans it further, so `//mcp` is not.

- `/mcp` is the MCP server, for signed-in callers only. nginx gives every request there an identity, so one without is a fault of the host and not a guest. `D10-tools` says which caller may use the tools.
- A path that begins `/visitor/` is a call from the visitor's pages on the owner's site (`D14-visitor-calls`). Visitors are strangers, so no sign-in is asked for.
- Every other path is answered as `D09-pages` says: the owner's screen, the visitor's old addresses and the not-found page. A guest gets through to it, because it is what sends a guest who asks for the owner's screen to sign in, and what forwards a visitor from an old email.

nginx lets a guest reach every path but `/mcp` (`D12-on-a-space`). All three routes work on the same records, so an hour the owner opens through an agent is on his screen and before visitors at once.

Nothing sets a cookie: the visitor's page keeps what it needs itself, and the owner's sign-in is auth's.

A request's line and headers are bounded at about 1 MiB, the default of Go's HTTP server. On a space nginx's own smaller limits come first. A body's bound belongs to whoever reads it: `D14-visitor-calls`, `D09-pages`, and appkit's MCP server at `/mcp`.

## Stopping

Everything in progress shares one allowance, `DRAIN_SECONDS` from the moment the stop is asked for. Within it a visitor or the owner still gets an answer, and an email on its way to Gmail is seen through, so that the next start knows it went. A request that takes longer is cut off, and the exit code says so. A request to Google that takes longer is cut off too, but that is no failed stop: nobody was left without an answer, and the next start settles what it left behind (`D07-calls`). No new background reading of the calendar is begun, but one already under way may finish. Telling campaigns of a call is not waited for at all, since the next start tells it again (`D15-tracking`).

A Confirm still waiting for its Meet link can be among the requests cut off. Its hold stands, and pressing Confirm again goes on from the event already there (`D07-calls`).

A listener that fails ends the run as a failure too, with the same allowance for what is in progress. Until it ends in failure, a serving scheduler says nothing on standard error. What goes wrong behind the scenes is an event in the trail (`D11-trail`).

## Recorded decisions

- **Ready comes before the first reading of the calendar**, because a start must not wait on Google.
- **No bus paths.** The scheduler emits and accepts no event, so `/events` and `/declarations` are the not-found page on the socket and nginx's 404 at the public name.
- **No `/_appkit/`.** No page uses the suite's shared files, so nothing serves them.
- **connections is never asked.** The scheduler reaches Google through a service account of its own (`D06-google`), so nothing it does depends on an account somebody connected.

## REQUIREMENTS

- R-P45G-3JYJ: The `internal/server` package MUST export `func Serve(ctx context.Context, ln net.Listener, h http.Handler, drain time.Duration, stop func(ctx context.Context)) error` and `type DrainError struct { Unfinished int }`, whose pointer has the method `Error() string`.
- R-P5DC-HBP8: The `internal/web` package MUST export `type Config struct { MCP *mcp.Server; Pages, Visitor http.Handler; Calls *calls.Engine; Settings settings.Settings; Telemetry *telemetry.Writer; Now func() time.Time }`, with exactly these fields in this order, and `func Handler(cfg Config) http.Handler`.
- R-KBEM-LKZF: The handler `web.Handler(cfg)` returns MUST choose who answers a request by its `URL.Path` alone, uncleaned and whatever the method: `cfg.MCP` for exactly `/mcp`, `cfg.Visitor` for a path that begins `/visitor/`, and `cfg.Pages` for every other, `/visitor` among them.
- R-7LNV-R28O: The handler `web.Handler(cfg)` returns MUST refuse a request to `/mcp` that carries no signed-in user as appkit's `identity.Require` does, calling no tool.
- R-SEAQ-VL9B: `cli.Run` MUST make no request to the service `connections` of the services file `IKIGENBA_SERVICES` names.
- R-S7YD-JXK1: With `Args` empty and the settings accepted, `cli.Run` MUST serve on the socket at descriptor 3 when `LISTEN_PID` is `Pid` and `LISTEN_FDS` is 1, and otherwise write a diagnostic to `Stderr`, create nothing under `Dir` and return `ExitUsage`; when that socket cannot be taken or `state/scheduler.db` under `Dir` cannot be opened, it writes one line to `Stderr` that says why and returns `ExitServerFailed`; and no start that ends in one of these ways sends anything to `NOTIFY_SOCKET`.
- R-3NRT-90MS: Once it can serve, `cli.Run` MUST send one datagram, `READY=1`, to the socket `NOTIFY_SOCKET` names when that is set, without waiting for Google to answer.
- R-7O3O-ILQ2: Once `ctx` is done, `cli.Run` MUST take no more connections and let the requests it is answering, and its own to Google in progress, go on for up to `DRAIN_SECONDS` before it cuts them off.
- R-7PBK-WDGR: Once it serves, `cli.Run` MUST write nothing to `Stdout`, and return `ExitServerFailed`, with one line on `Stderr` that says why, when its listener fails or a stop cuts off requests it was still answering, and `ExitSuccess`, with nothing on `Stderr`, after every other stop.
