# D03-serve

The serve path: from `cli.Run` with no arguments to the process being gone, and the route table with the identity each route takes. It is sessions' serve path with a guest side, as campaigns', and one piece of background work, the pass (`D07-calls`).

## The start

`Run` checks the settings, then that exactly one socket was passed in, takes descriptor 3, opens the database, builds the store, the writer, the connections client over the services file's `connections` entry, the Google client, the engine and the handler, sends `READY=1`, starts the engine and serves. It waits for nothing outside the host: until the engine's first pass has ended visitors see every time taken. A missing services file or `connections` entry never stops the start; the accounts then read as broken.

## The routes

Every request goes through appkit's `telemetry.Middleware`. Then, by path alone: `/mcp` is `identity.Require` and the MCP server; everything else is `identity.Optional` and the page handler (`D09-pages`), which serves guests, sends a guest who asks for the owner's part to sign in, and answers its own not-found page. nginx lets a guest reach every path but `/mcp` (`D12-on-a-space`).

The server learns the two Google accounts' user ids here. connections gives tokens by user id and has no lookup by email, so whenever a signed-in request arrives, on any path, the handler tells the engine who sent it, and the engine keeps the id when the email is the calendar account's or the sending account's (`D07-calls`). So `bot@` opens the scheduler once after signing in, and sees only a page.

## Stopping

When the context is done `Run` stops accepting, lets requests in progress and the engine's exchange in progress finish within `DRAIN_SECONDS`, shuts the writer down and closes the database. What a cut-off exchange leaves behind the next start settles (`D07-calls`).

## Recorded decisions

- **The first pass follows `READY=1`** rather than preceding it: Google or connections may be slow, and a start must not wait on them.
- **No bus paths.** scheduler emits and accepts no event, so `/events` and `/declarations` are the not-found page on the socket and nginx's 404 at the public name, as sessions'.
- **No `/_appkit/`.** No page uses the suite's shared files, so nothing serves them.

## REQUIREMENTS

- R-GFYX-UM9B: The `internal/server` package MUST export `func Serve(ctx context.Context, ln net.Listener, h http.Handler, drain time.Duration, stop func(ctx context.Context)) error` and `type DrainError struct { Unfinished int }`, whose pointer has the method `Error() string`, returning `"stopped with 1 request unfinished"` for 1 and `"stopped with " + strconv.Itoa(e.Unfinished) + " requests unfinished"` otherwise.
- R-CWX0-3BBL: `server.Serve` MUST answer every request received on `ln` with `h`; once `ctx` is done MUST stop accepting, let calls of `h` in progress finish within `drain`, and, once they have finished or `drain` has elapsed, call `stop` once with a context that is done once `drain` has elapsed, and return nil when every such call finished, or a `*server.DrainError` counting those that had not; and when `Accept` fails with an error that is not a temporary `net.Error` before `ctx` is done MUST return an error holding that error's text that is not a `*server.DrainError`.
- R-GIEQ-M5QP: The `internal/web` package MUST export `type Config struct { MCP *mcp.Server; Pages http.Handler; Calls *calls.Engine; Settings settings.Settings; Telemetry *telemetry.Writer; Now func() time.Time }`, with exactly these fields in this order, and `func Handler(cfg Config) http.Handler`, `Pages` being the handler of every path but `/mcp`.
- R-GJMM-ZXHE: A handler `web.Handler(cfg)` MUST answer a request whose `URL.Path` is exactly `/mcp` as appkit's `identity.Require(cfg.MCP)` does, the tools of `D10-tools` having been registered on `cfg.MCP` once, by `tools.Register`, when the handler was built; and MUST answer every other request as `identity.Optional(cfg.Pages)` does.
- R-GKUJ-DP83: A handler `web.Handler(cfg)` MUST, before it answers a request whose first `X-User-Id` value is not empty, on any path, hand that request's caller to `cfg.Calls.Learn` (`D07-calls`), and MUST answer the same whatever `Learn` returns; so that a signed-in `GET /` from the sending account's email teaches its user id, and a guest's request, whatever `X-User-Email` it carries, teaches nothing.
- R-GM2F-RGYS: No answer of a handler `web.Handler(cfg)` MUST carry a `Set-Cookie` header.
- R-GNAC-58PH: When `Args` is empty, the settings are accepted and `LISTEN_PID` is not `Pid` in decimal or `LISTEN_FDS` is unset, empty, `0` or not decimal digits, `Run` MUST write exactly `"scheduler: no socket was passed in\n\nrun it under systemd, with a listening socket passed in\n"` to `Stderr` in one write and return `ExitUsage`; and when `LISTEN_PID` is `Pid` and `LISTEN_FDS` is a number `v` above one, exactly `"scheduler: " + v + " sockets were passed in, expected 1\n\nrun it under systemd, with a listening socket passed in\n"`; writing nothing to `Stdout`, calling no `Inherit` and creating nothing under `Dir`.
- R-GOI8-J0G6: When exactly one socket is passed in, `Run` MUST pass `LISTEN_PID`, `LISTEN_FDS` and `LISTEN_FDNAMES` to `Unsetenv` and serve on what `Inherit` returns for 3, calling it once.
- R-GPQ4-WS6V: When appkit's `db.Open` fails for `state/scheduler.db` under `Dir` with an error `err`, `Run` MUST write exactly `"scheduler: cannot open database state/scheduler.db: "`, `err.Error()` with each newline replaced by a space, and a newline to `Stderr` in one write, accept no connection, send nothing to `NOTIFY_SOCKET`, and return `ExitServerFailed`.
- R-GQY1-AJXK: Once its database is open and its handler built, `Run` MUST send exactly one datagram, `READY=1`, to `NOTIFY_SOCKET` when that is set, before it accepts a connection and whether or not connections or Google answers; so that with `IKIGENBA_SERVICES` unset, or naming a file with no entry, or an `HTTP` whose transport never answers, it is still ready and answers `GET /` 200.
- R-GS5X-OBO9: `Run` MUST call `MCP` exactly once, before `READY=1`, and serve at `/mcp` the server it returns.
- R-6AL4-93H1: `Run` MUST hold visitors to the limits its settings state, `RequestsPerHour`, `MaxHolds` and `EmailsPerDay` each being the limit of that name in `D04-store`; so that of three runs, each with one of `SCHEDULER_REQUESTS_PER_HOUR`, `SCHEDULER_MAX_HOLDS` and `SCHEDULER_EMAILS_PER_DAY` set to 1 and the other two to 1000, once one hold has been made the first refuses another request from the same client address, even after that hold is cancelled, and takes one from another address; the second refuses one from another address, and takes one again once the hold is cancelled; and the third refuses one from another address, even after the hold is cancelled.
- R-6BT0-MV7Q: `Run` MUST serve the pages with the services file at the path `LookupEnv` returns for `IKIGENBA_SERVICES`; so that a guest's `GET /owner` is sent to `urls.SignIn` of that file, at the `URL` of its `auth` entry even when that is not the address the request's `Host` would give, and the owner's screen has the `.ConnectionsURL` that is `urls.Connections` of it.
- R-GTDU-23EY: The first event `Run` hands `Sink` MUST be `service.started`, and when `ctx` is done `Run` MUST record exactly one `service.stopping` whose `reason` is the text of `context.Cause(ctx)`, the last event it hands `Sink`.
- R-GVTM-TMWC: When `ctx` is done and every request and exchange in progress ends within `settings.Settings.Drain()`, `Run` MUST return `ExitSuccess`, having written nothing to `Stdout` or `Stderr`; when `k` requests are still being handled then, their contexts MUST be done and `Run` MUST write `"scheduler: "`, the text of `server.DrainError{Unfinished: k}` and a newline as its last line on `Stderr` and return `ExitServerFailed`; and when the listener fails before `ctx` is done `Run` MUST write one line beginning `scheduler: ` that holds the failure's text and return `ExitServerFailed`.
- R-GX1J-7EN1: `Run` MUST start the engine (`D07-calls`) once it has sent `READY=1`, and MUST stop it once `ctx` is done, before the database is closed; so that, `After` returning a channel the test never fires, one background pass is made with no request sent, and none is begun after `ctx` is done.
