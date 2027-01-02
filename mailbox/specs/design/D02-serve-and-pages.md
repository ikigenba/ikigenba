# D02-serve-and-pages

The serve path, from `cli.Run` with no arguments to the process being gone; the route table and the identity every route takes; what mailbox tells telemetry; and its three pages. `D01-layout-and-run-seam` has the process, the settings and the exit codes, `D03-store` the records, and `D04-http` what the six paths of the HTTP interface answer.

## The start

The settings are checked first, then that systemd passed in exactly one socket, as descriptor 3. Without it mailbox refuses to start and leaves nothing behind, since it binds nothing itself and a run by hand is most likely a mistake. The variables that announce the socket speak to this process alone, so they are taken out of the environment once they are read. A socket that cannot be taken or a database that cannot be opened ends the start with one line that says why, before systemd is told that mailbox is ready. By then the records are settled too, as `D03-store` says, and a database that cannot be settled counts as one that cannot be opened. A start waits for nothing outside the process.

## The routes

The request's `URL.Path` alone decides, which is the path with its percent-encoding undone. Nothing cleans it further, so `//api/wait` is not `/api/wait`.

- The six paths of the HTTP interface, `/api/register`, `/api/end`, `/api/send`, `/api/watch`, `/api/wait` and `/api/list`, go to `internal/api`, which also answers a wrong method there.
- Every other path, other ones under `/api/` included, goes to `internal/pages`.

Every route needs a user. nginx asks auth about each request and lets no guest through: under `/api/` a caller without a credential gets 401, and anywhere else a guest is sent to sign in. So a request that arrives without a user id is a fault of the host, and is answered with appkit's 500.

## The pages

There are three: the landing page, which says what mailbox is for and where its interface is described, the about screen, and the not-found page. They are the same for every user, show no mailbox and no message, and change nothing. They do not touch the database, so they work while it fails. The stylesheet, script and fonts they share with the suite come from appkit, under `/_appkit/`.

The banner links to the person's profile and to signing out, both at auth. The services file says where auth is. Without an entry for it the address is made from the request's own host, on which auth is mailbox's neighbour: `mailbox.example.com` gives `auth.example.com`.

## The trail

appkit's four events are all there is: one when a run starts, one when it stops, and two for each request. They carry a request's path but not its query or body, so no message text, session id or process is in the trail. Who waited and who sent is seen in the requests' users and paths. A wait's first event is recorded when it arrives and its second when it is answered, which can be half an hour later.

An event telemetry can't be given is lost silently, so that a serving mailbox writes to standard error only what ends it.

## Stopping

Open waits are let go the moment the stop is asked for, each answered with no messages, and the clients come back to the next process. So a restart does not wait for them. That is why `server.Serve` calls `stop` before it waits for the requests in progress and not after: a wait would otherwise use up the whole allowance and be cut off. The other requests share one allowance, `DRAIN_SECONDS` from the moment the stop is asked for. One that takes longer is cut off, and the exit code says so.

A listener that fails ends the run in the same way, waits let go and the rest given the allowance, but as a failure.

The last events may take what is left of `DRAIN_SECONDS` or, if that is longer, `MAILBOX_LAST_EVENTS_SECONDS` from when the stop began or, if later, the last connection was closed, so that the trail still says why mailbox stopped also when unfinished requests have used up the allowance. A stop can therefore last that much longer than `DRAIN_SECONDS` at most, and it ends sooner, once appkit has delivered the events or given up on them.

## Bounds

A request's line and headers are bounded at about 1 MiB, the default of Go's HTTP server, and nginx's own smaller limits come first. Once the line has arrived the headers have at most `MAILBOX_HEADER_SECONDS` to follow, or the connection is closed, and less on a new connection, where the time runs from when it was accepted; that time does not count against the answer, so a held wait is untouched. The pages read no body, and each holds one rendered page of a few kilobytes and the services file while it is answered. What a call of the interface holds is in `D04-http`. At most appkit's fixed queue of events waits for telemetry. No timer or poll of the serve path runs while nothing happens.

## Recorded decisions

- **No MCP tools** (departure: every other service agents use has them). MCP gave no way to wake an idle agent on every client without losing something, so mailbox is reached over HTTP alone and `/mcp` is the not-found page.
- **No bus events.** mailbox emits and accepts none, so `/events` and `/declarations` are the not-found page too.
- **No page beyond those the suite asks of a service.** A client program is how mailbox is used, and nothing was asked for that a person would do on a page.
- **No event of mailbox's own.** The request events show that it is used and how it answers, and anything more would put who talks to whom in the trail.

## REQUIREMENTS

- R-3OHX-0FTX: The `internal/server` package MUST export `func Serve(ctx context.Context, ln net.Listener, h http.Handler, header, drain time.Duration, stop func(ctx context.Context)) error` and `type DrainError struct { Unfinished int }`, whose pointer has the method `Error() string`.
- R-5GFV-1AHM: The `internal/web` package MUST export `type Config struct { API, Pages http.Handler; Telemetry *telemetry.Writer }`, `telemetry` being appkit's package, and `func Handler(cfg Config) http.Handler`.
- R-5HNR-F28B: The `internal/pages` package MUST export `const ServiceName = "mailbox"` and the copy constant `const Description string`, one non-empty line that holds no `"`, no `\` and no control character.
- R-5IVN-STZ0: The `internal/pages` package MUST export `type LandingData struct { Banner page.Banner }`, `type AboutData struct { Banner page.Banner; Description string }` and `type NoticeData struct { Banner page.Banner }`, `page` being appkit's package.
- R-5LBG-KDGE: The `internal/pages` package MUST export `type Config struct { Banner func(u page.User) page.Banner; ServicesPath string }` and `func Handler(cfg Config) http.Handler`.
- R-5MJC-Y573: `server.Serve` MUST call `stop` exactly once, as soon as `ctx` is done or `ln` fails and before it waits for the requests in progress, with a context that is done once `drain` has passed from then.
- R-5NR9-BWXS: `server.Serve` MUST return the listener's error when `ln` failed before `ctx` was done, otherwise a `*DrainError` whose `Unfinished` is how many requests were still being answered when `drain` had passed and were cut off, and nil when there were none.
- R-N0BQ-SWQB: `server.Serve` MUST close a connection on which a request's line has arrived while no earlier request was being answered and whose headers are not whole within `header` of that, the request never reaching `h`, and once they are whole `header` MUST NOT limit how long the answer takes; a serving `cli.Run` MUST do the same with `MAILBOX_HEADER_SECONDS` as the time.
- R-6IRY-Y7VK: The handler `web.Handler(cfg)` returns MUST choose who answers a request by its `URL.Path` alone, uncleaned and whatever the method: `cfg.API` for exactly `/api/register`, `/api/end`, `/api/send`, `/api/watch`, `/api/wait` and `/api/list`, and `cfg.Pages` for every other, `/api/`, `/api/wait/`, `/mcp`, `/events` and `/declarations` among them.
- R-5Q72-3GF6: The handler `web.Handler(cfg)` returns MUST answer a request to any path that carries no user id as appkit's `identity.Require` does, reaching neither `cfg.API` nor `cfg.Pages`, and hand every other on with its caller in the context, where `identity.FromContext` finds it.
- R-5REY-H85V: With `Args` empty and the settings accepted, `cli.Run` MUST serve on the socket at descriptor 3, which it takes through `Inherit`, when `LISTEN_PID` is `Pid` and `LISTEN_FDS` is 1, having removed `LISTEN_PID`, `LISTEN_FDS` and `LISTEN_FDNAMES` through `Unsetenv`; otherwise it MUST write a diagnostic to `Stderr`, create nothing under `Dir` and return `ExitUsage`.
- R-DQ9B-PDX1: When the socket cannot be taken or `state/mailbox.db` under `Dir` cannot be opened or its records cannot be settled (`D03-store`), `cli.Run` MUST write one line to `Stderr` that says why, send nothing to `NOTIFY_SOCKET` and return `ExitServerFailed`.
- R-5TUR-8RN9: Once it can serve, `cli.Run` MUST send one datagram, `READY=1`, to the socket `NOTIFY_SOCKET` names when that is set.
- R-5V2N-MJDY: A serving `cli.Run` MUST answer as `web.Handler` does over the HTTP interface of `D04-http`, with its records in `state/mailbox.db` under `Dir`, its times from `Now`, its holds timed by `After` and its hold, silence and number of open waits from the settings, and over the pages, with `Process.Banner` and the services file that `IKIGENBA_SERVICES` names in `LookupEnv`.
- R-5WAK-0B4N: Once `ctx` is done, `cli.Run` MUST take no more connections, answer every open wait at once with no messages, and let the other requests it is answering go on for up to `DRAIN_SECONDS` before it cuts them off.
- R-5XIG-E2VC: Once it serves, `cli.Run` MUST write nothing to `Stdout`, and return `ExitServerFailed`, with one line on `Stderr` that says why, when its listener fails or a stop cuts off requests it was still answering, and `ExitSuccess`, with nothing on `Stderr`, after every other stop, one with waits open included.
- R-5YQC-RUM1: The first event of a run that serves MUST be its one `service.started`, whose `version` is `Process.Version`, and the last, while `Process.Sink` takes its events, its one `service.stopping`, whose `reason`, when the run was stopped, is the text of the cause its context was cancelled with, for the `mailbox` binary the name of the signal, `SIGTERM` or `SIGINT`.
- R-N1JN-6OH0: While a call of `Process.Sink`'s `Deliver` never returns, `cli.Run` MUST return once both `DRAIN_SECONDS` have passed since the stop began, which is when it was asked for or the listener failed, and `MAILBOX_LAST_EVENTS_SECONDS` have passed since the stop began or, if later, the last connection was closed, and not before.
- R-5ZY9-5MCQ: Each request the handler `web.Handler(cfg)` returns answers, one without a user id included, MUST record through `cfg.Telemetry` one `request.started`, before the request is answered, and one `request.finished`, with the request's id and user and the attributes appkit's `telemetry.Middleware` gives them, and a run MUST record no event but these, `service.started` and `service.stopping`.
- R-6165-JE3F: The handler `pages.Handler(cfg)` returns MUST answer a `GET` of `/` and of `/about` with 200, `Content-Type: text/html; charset=utf-8` and what the template `landing` with a `LandingData`, or `about` with an `AboutData` whose `Description` is `pages.Description`, writes, the templates being those of the root package's `Assets()` parsed into appkit's `page.Templates()`, and `Banner` what `cfg.Banner` returns for the request's user, its `Trail` empty on `/` and on `/about` the one level named `about` at `/about`; a `HEAD` the same without the body; and any other method with 405 and `Allow: GET, HEAD`.
- R-62E1-X5U4: The user `pages.Handler(cfg)` hands `cfg.Banner` MUST have the request's `X-User-Email` as `Email` and, as `ProfileURL` and `LogoutURL`, auth's address followed by `/` and by `/logout`, that address being the `URL` of the entry `auth` in the services file at `cfg.ServicesPath`, read anew for each page, and, when there is no such entry, `auth.` before the request's `Host` without its port and a leading `mailbox.`, with the scheme `http` when `X-Forwarded-Proto` is `http` and `https` otherwise.
- R-64TU-OPBI: The handler `pages.Handler(cfg)` returns MUST answer a path that begins with appkit's `page.StaticPrefix` as `page.Static()` does, and every other path but `/` and `/about`, whatever the method, with 404, `Content-Type: text/html; charset=utf-8` and, except to a `HEAD`, what the template `notfound` with a `NoticeData` writes, its `Banner` made as the landing page's is.
