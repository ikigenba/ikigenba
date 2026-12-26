# D01-layout-and-run-seam

scheduler lets someone who visits the owner's site schedule a video call with him: one Go binary behind the host's nginx that shows a visitor the hours the owner opened, holds the one they pick for two hours, schedules it once they confirm from an email, puts it on the owner's Google Calendar with the visitor as guest, reminds the visitor the day before, and lets either side cancel. The owner opens, closes, sees and cancels on one screen and through four MCP tools at `/mcp`. The bookings, opened hours and outgoing mail live in the app's own SQLite database, `state/scheduler.db` (`D04-store`). It reaches Google itself, Calendar as the calendar account and Gmail as the sending account, with tokens it takes from its one sibling, connections (`D06-google`, `D07-calls`). It emits nothing on the bus and accepts nothing from it.

This document is the ground the others stand on: the packages, the seam the process is run through, the settings, the addresses and the binary's wiring.

The module is `github.com/ikigenba/ikigenba/scheduler`, its `main` package at `cmd/scheduler`, which is wiring only. It depends on one module besides the standard library, appkit at a published release, and uses its `db`, `version`, `services`, `identity`, `mcp`, `telemetry` and `connections`.

## Packages

- the root package, named `scheduler`: what the module embeds, `Assets`, `Etc` and `Migrations`.
- `internal/cli`: the run seam (this document), the commands (`D02-cli`), the serve path (`D03-serve`), `cli.Manifest` and `cli.NginxConf` (`D12-on-a-space`).
- `internal/settings`: the settings, the owner and what a usable email address is (this document).
- `internal/urls`: every address scheduler builds (this document).
- `internal/server` and `internal/web`: a listener's life and the route table (`D03-serve`).
- `internal/store`: the records (`D04-store`).
- `internal/when`: hours, zones and how a moment is written, with no database and nothing of the app imported (`D05-when`).
- `internal/google`: the Calendar and Gmail client (`D06-google`).
- `internal/calls`: the engine: holding, confirming, cancelling, and the background pass (`D07-calls`).
- `internal/mails`: the emails and the calendar event's words (`D08-mails`).
- `internal/pages`: the visitor's and the owner's pages (`D09-pages`).
- `internal/tools`: the MCP tools (`D10-tools`).
- `internal/trail`: the telemetry trail (`D11-trail`).

Which package imports which is guidance, not contract.

## The run seam

`cli.Run` takes a context and a `cli.Process` carrying everything the program would otherwise take from the `os` package and the network. `HTTP` is the client every request to Google goes through: a test hands one whose transport answers as a fake Google does, so nothing reaches Google and no setting names its address. `Now` is the only clock, `After` the timer the background pass waits on, `Rand` the source of every id and secret. connections is reached through the socket the services file names. There is no `Banner`, because no page carries the suite's chrome (`D09-pages`).

A nil `HTTP` is the client `cli.DefaultHTTP` returns, whose ten-second limit bounds each whole exchange: every request and answer here is small, and a visitor is waiting.

## Settings

Everything the owner might change is a setting, read once at start from the environment. The Meet link is a secret; the rest are in the manifest's `[env]`:

- `SCHEDULER_OWNER_NAME`, `SCHEDULER_OWNER_EMAIL`, `SCHEDULER_OWNER_PHONE`: the owner as visitors see him. The email is also the one account that may use the owner's screen and the tools.
- `SCHEDULER_MEET_URL`: his standing Meet link.
- `SCHEDULER_HOURS`: the hours of a day he can open, `9-17`, and `SCHEDULER_TIME_ZONE`, the zone they are in.
- `SCHEDULER_CALENDAR_ACCOUNT` and `SCHEDULER_SENDING_ACCOUNT`: the suite accounts whose Google Calendar and Gmail are used.
- `SCHEDULER_REQUESTS_PER_HOUR`, `SCHEDULER_MAX_HOLDS`, `SCHEDULER_EMAILS_PER_DAY`: the limits on strangers. 5, 5 and 30 are a first guess, to be changed with use.

All of them are required. `DRAIN_SECONDS`, the space's, is 5 when unset, as in every app.

## Recorded decisions

- **The Meet link is a secret, not an `[env]` value.** The repository is public, and the link lets anyone who has it ask to join the owner's calls, so it is never committed. It is delivered as every secret is. Visitors who have confirmed see it on the page, in the reminder and on the event; no diagnostic, log line or telemetry event shows it, and every example uses a made-up one. Its name follows candidates' app-prefixed secret.
- **No setting has a default in the code** (departure: the suite's apps carry defaults). These settings are the owner's own details, which do not belong in the source, and an app with no owner must not start, so one rule covers them all: unset or empty is refused.
- **The owner is one email address, compared without regard to case with the identity nginx passes.** No other app limits itself to one user. A request with no user id is never the owner, whatever email it carries.
- **`time/tzdata` is imported by `cmd/scheduler`**, so every zone a browser reports loads whether or not the host keeps zone files. No test can see the difference on a machine that has them, so it is no requirement; `AGENTS.md` makes it a gate.
- **No banner, tools page or about screen.** The pages wear the owner's site's look, and nothing was asked for that would need them.

## Left out on purpose

- **Changing a call's time**, for the visitor or the owner: one cancels, and the visitor schedules again.
- **A Meet link for each call.** Every call uses the standing one; the owner may choose otherwise later.
- **Pages at the owner's own domain.** His site only sends visitors on to the scheduler's address; keeping them on his domain throughout is expected in a later release.
- **Tying a call to the mailing or email that brought the visitor**, a separate, later piece.
- **An email to the owner when a time is held or when open times run out.** He hears of a call only when it is scheduled or cancelled.
- **A puzzle for visitors to solve.** The limits do the work against bots (`D04-store`).

## REQUIREMENTS

- R-6XDG-TRPQ: The module's root package, imported from the path `github.com/ikigenba/ikigenba/scheduler` with the package name `scheduler`, MUST export `func Assets() fs.FS`, returning, on every call and whatever the working directory, a file system whose root directory holds exactly the files of `assets/`: `InterVariable.woff2`, `OFL.txt`, `scheduler.css`, `scheduler.js`; `already-booked.html`, `calendar-full.html`, `calendar.html`, `cancelled.html`, `check-email.html`, `confirm.html`, `details.html`, `expired.html`, `layout.html`, `manage.html`, `not-owner.html`, `notfound.html`, `owner.html`, `scheduled.html`, `weeks.html`; `email-layout.html`; `event.txt`; and, for each of `email-already-booked`, `email-cancelled`, `email-confirm`, `email-owner-cancelled`, `email-owner-scheduled` and `email-reminder`, that name with `.html` and with `.txt`.
- R-F0R5-S945: The root package MUST export `func Etc() fs.FS`, returning, on every call and whatever the working directory, a file system whose root directory holds exactly the regular files `manifest.toml` and `nginx.conf`.
- R-F1Z2-60UU: The root package MUST export `func Migrations() fs.FS`, returning, on every call and whatever the working directory, a file system whose root directory holds exactly the regular file `0001_scheduler.sql`, whose bytes `D04-store` states.
- R-F36Y-JSLJ: The `internal/cli` package MUST export `type Process struct { Args []string; LookupEnv func(key string) (string, bool); Unsetenv func(key string) error; Pid int; Stdout io.Writer; Stderr io.Writer; Version string; Inherit func(fd uintptr) (net.Listener, error); Now func() time.Time; Sleep func(ctx context.Context, d time.Duration); After func(d time.Duration) <-chan time.Time; Rand io.Reader; Dir string; Sink telemetry.Sink; MCP func(w *telemetry.Writer) *mcp.Server; HTTP *http.Client }`, with exactly these fields in this order, `telemetry` and `mcp` being appkit's packages; `Sleep` is the pause of the run's telemetry writer between delivery attempts, `After` the timer of the background pass, and `HTTP` the client of every request to Google.
- R-F4EU-XKC8: The `internal/cli` package MUST export `func Run(ctx context.Context, p Process) int`.
- R-F5MR-BC2X: `Run` MUST treat a nil `Unsetenv` as removing no variable, an empty `Dir` as the process's working directory, a nil `Sink` as the sink `telemetry.NewSocketSink` returns, a nil `After` as `time.After` and a nil `HTTP` as the client `DefaultHTTP` returns.
- R-F6UN-P3TM: The `internal/cli` package MUST export `const ExchangeTimeout = 10 * time.Second` and `func DefaultHTTP() *http.Client`, every call of which returns a new client whose `Timeout` is `ExchangeTimeout`.
- R-F82K-2VKB: `Run` MUST never call `Rand`'s `Read` from two goroutines at the same time.
- R-F9AG-GNB0: Every key `Run` passes to `LookupEnv` MUST be `DRAIN_SECONDS`, one of the eleven `SCHEDULER_` variables this document's settings requirements name, `IKIGENBA_SERVICES`, `LISTEN_PID`, `LISTEN_FDS` or `NOTIFY_SOCKET`.
- R-FAIC-UF1P: When `Run` serves over a `Dir` that holds no entry, its services file being elsewhere, it MUST, by the time it has sent `READY=1`, have created `state/scheduler.db` under `Dir`; `Dir` MUST never hold another entry than `state`, nor `state` one whose name does not begin `scheduler.db`; and an hour opened with `open_times` (`D10-tools`) in one run MUST be answered by `list_times` in a later run given the same `Dir`.
- R-FCY5-LYJ3: Every time `Run` stamps or compares MUST be read from `Now`; so that an hour that is bookable in one run while `Now` returns a time 49 hours before it is not bookable in the same run once `Now` returns a time 47 hours before it.
- R-FE61-ZQ9S: The `internal/settings` package MUST export `type Settings struct { DrainSeconds int64; OwnerName, OwnerEmail, OwnerPhone, MeetURL string; OpenHour, CloseHour int; TimeZone, CalendarAccount, SendingAccount string; RequestsPerHour, MaxHolds, EmailsPerDay int }`, with exactly these fields in this order.
- R-FFDY-DI0H: The `internal/settings` package MUST export `func Read(lookup func(key string) (string, bool)) (Settings, error)`, the types `type Error struct { Name, Value, Want string }` and `type MissingError struct { Name string }`, each pointer with an `Error() string` method, and `const Hidden = "[secret]"`.
- R-FGLU-R9R6: The `internal/settings` package MUST export the copy constants `WantSeconds`, `WantName`, `WantEmail`, `WantPhone`, `WantURL`, `WantHours`, `WantZone` and `WantCount`, each a non-empty string holding no newline: what a refused value should have been.
- R-FHTR-51HV: `settings.Read` MUST read the variables in the order `DRAIN_SECONDS`, `SCHEDULER_OWNER_NAME`, `SCHEDULER_OWNER_EMAIL`, `SCHEDULER_OWNER_PHONE`, `SCHEDULER_MEET_URL`, `SCHEDULER_HOURS`, `SCHEDULER_TIME_ZONE`, `SCHEDULER_CALENDAR_ACCOUNT`, `SCHEDULER_SENDING_ACCOUNT`, `SCHEDULER_REQUESTS_PER_HOUR`, `SCHEDULER_MAX_HOLDS`, `SCHEDULER_EMAILS_PER_DAY` and return an error for the first one it does not accept: a `*MissingError` naming it when it is any but `DRAIN_SECONDS` and is unset or empty, and otherwise a `*Error` whose `Name` is the variable, whose `Value` is its value, or `Hidden` for `SCHEDULER_MEET_URL`, and whose `Want` is that kind of value's `Want` constant.
- R-FJ1N-IT8K: `(*settings.MissingError).Error` MUST return exactly `Name + " is not set"`, and `(*settings.Error).Error` exactly `Name + " is '" + Value + "', not " + Want`; so that no error of `settings.Read` holds the value of `SCHEDULER_MEET_URL`.
- R-FK9J-WKZ9: `settings.Read` MUST accept `DRAIN_SECONDS` exactly when it is unset, empty, or one or more ASCII digits the first of which is not `0`, giving 5 when unset or empty and `math.MaxInt64` when the number is larger than that; `WantSeconds` otherwise.
- R-FLHG-ACPY: `settings.Read` MUST accept `SCHEDULER_OWNER_NAME` exactly when it holds a character that is not white space and no control character (`WantName`); each of `SCHEDULER_OWNER_EMAIL`, `SCHEDULER_CALENDAR_ACCOUNT` and `SCHEDULER_SENDING_ACCOUNT` exactly when `ValidEmail` is true for it (`WantEmail`); `SCHEDULER_OWNER_PHONE` exactly when it holds no control character and 10 to 15 ASCII digits (`WantPhone`); and `SCHEDULER_MEET_URL` exactly when every byte is `0x21` to `0x7E` and `url.Parse` gives it the scheme `https` and a non-empty host (`WantURL`).
- R-FMPC-O4GN: `settings.Read` MUST accept `SCHEDULER_HOURS` exactly when it is `a-b`, `a` and `b` whole numbers in decimal without sign or leading zero, `0 <= a < b <= 24`, `OpenHour` being `a` and `CloseHour` `b` (`WantHours`); `SCHEDULER_TIME_ZONE` exactly when `when.Zone` (`D05-when`) knows it (`WantZone`); and each of `SCHEDULER_REQUESTS_PER_HOUR`, `SCHEDULER_MAX_HOLDS` and `SCHEDULER_EMAILS_PER_DAY` exactly when it is a whole number from 1 to 1000000 in decimal without sign or leading zero (`WantCount`); so that `9-17` is accepted and `17-9`, `9-25`, `09-17` and `9` are not.
- R-FNX9-1W7C: The `internal/settings` package MUST export `func ValidEmail(s string) bool`, true exactly when `s` is at most 254 bytes, every byte is `0x21` to `0x7E`, `s` holds exactly one `@`, the part after it holds a `.` that is neither its first nor its last byte, and `mail.ParseAddress(s)` succeeds with an empty `Name` and an `Address` equal to `s`; so that `dana@example.com` and `dana+x@mail.example.com` are valid and `dana`, `dana@example`, `dana@.com`, `<dana@example.com>`, `a@example.com,b@example.com` and `dana @example.com` are not.
- R-FP55-FNY1: The `internal/settings` package MUST export the methods `func (s Settings) Drain() time.Duration`, `DrainSeconds` seconds or the longest duration when that overflows; `func (s Settings) Location() *time.Location`, the location of `TimeZone`; and `func (s Settings) IsOwner(c identity.Caller) bool`, `identity` being appkit's, true exactly when `c.UserID` is not empty and `strings.EqualFold(c.Email, s.OwnerEmail)` is true.
- R-FQD1-TFOQ: The `internal/settings` package MUST export `type Owner struct { Name, Email, Phone, PhoneDial string }` and `func (s Settings) Owner() Owner`, whose first three fields are `OwnerName`, `OwnerEmail` and `OwnerPhone` and whose `PhoneDial` is `+` and the ASCII digits of `OwnerPhone`, with a `1` before them when there are exactly ten; so that `(218) 555-0100` is dialled `+12185550100`.
- R-FRKY-77FF: The `internal/settings` package MUST export `func Dial(phone string) string`, returning the ASCII digits of `phone` in order, after a `+` when the first character of `phone` that is not white space is `+`; so that `+44 20 7946 0000` gives `+442079460000` and `218-555-0142` gives `2185550142`.
- R-FSSU-KZ64: When `Args` is empty and `settings.Read(p.LookupEnv)` returns an error `err`, `Run` MUST write exactly `"scheduler: " + err.Error() + "\n"` to `Stderr` in one write and nothing to `Stdout`, and return `ExitUsage` (`D02-cli`), calling neither `Inherit` nor `Unsetenv` and creating nothing under `Dir`; so that a start with no `SCHEDULER_OWNER_EMAIL` is refused with `scheduler: SCHEDULER_OWNER_EMAIL is not set`.
- R-FV8N-CINI: The `internal/urls` package MUST export `func Auth(r *http.Request, servicesPath string) string`, `func SignIn(r *http.Request, servicesPath string) string`, `func SameOrigin(r *http.Request) bool`, `func Own(servicesPath string) string`, `func Connections(servicesPath string) string`, `func Calendar(base, zone string) string`, `func Details(base, hour, zone, fix string) string`, `func Confirm(base, link string) string`, `func Cancel(base, link string) string` and `const CrossOrigin string`, a non-empty copy constant holding no newline: the line a form posted from another origin is refused with.
- R-FWGJ-QAE7: `urls.Auth(r, servicesPath)` MUST return the `URL` of the services file's entry `auth`, trailing `/` removed, when `services.Read(servicesPath)` succeeds and holds one with a non-empty `URL`; and otherwise `http` when the first `X-Forwarded-Proto` value is `http` in any case and `https` if not, then `://auth.`, then the request's `Host` without its port and without a leading `scheduler.` in any case; and `urls.SignIn` MUST return `urls.Auth`, then `/?return=`, then the `url.QueryEscape` of that same scheme, `://`, `r.Host` and `r.RequestURI`.
- R-FXOG-424W: `urls.SameOrigin(r)` MUST be true exactly when the request carries one `Origin` value and it equals the scheme `urls.Auth` uses for `r`, `://` and `r.Host`, byte for byte; so that no `Origin`, `null` and a sibling's origin are each false.
- R-FYWC-HTVL: `urls.Own(servicesPath)` and `urls.Connections(servicesPath)` MUST return the `URL` of the services file's entry `scheduler` and `connections` respectively, trailing `/` removed, read at each call, and the empty string when the file cannot be read or has no such entry.
- R-G048-VLMA: `urls.Calendar(base, zone)` MUST return `base + "/"` when `zone` is empty and `base + "/?zone=" + url.QueryEscape(zone)` otherwise; `urls.Details` MUST return `base + "/details?time=" + url.QueryEscape(hour) + "&zone=" + url.QueryEscape(zone)`, followed by `"&fix=" + url.QueryEscape(fix)` when `fix` is not empty; and `urls.Confirm` and `urls.Cancel` MUST return `base + "/confirm?k=" + url.QueryEscape(link)` and `base + "/cancel?k=" + url.QueryEscape(link)`.
- R-G1C5-9DCZ: The `internal/pages` package MUST export `const ServiceName = "scheduler"`.
- R-G2K1-N53O: scheduler's design defines the **display string** of a run of the `scheduler` binary as what `version.Read().String()`, `version` being appkit's package, returns in a process with that run's environment. The `scheduler` binary MUST behave as `cli.Run` does given the binary's arguments, environment, process id and output streams, `Version` the display string, `Rand` `crypto/rand.Reader`, an empty `Dir` and nil `Sink`, `After` and `HTTP`, and exit with what `Run` returns; and sent `SIGTERM` or `SIGINT` while serving it MUST stop as `Run` does when its context is cancelled with a cause whose text is that signal's name.
- R-G3RY-0WUD: When the `scheduler` binary is started with every setting, a listening socket as descriptor 3 by the socket-activation protocol and `NOTIFY_SOCKET` set, from an empty working directory, it MUST create `state/scheduler.db` there before it sends `READY=1`; a `list_times` call made over the socket for the owner MUST return a result whose `_meta` member `io.modelcontextprotocol/serverInfo` is exactly `{"name":"scheduler","version":<the display string>}`; and sent `SIGTERM`, and in another run `SIGINT`, with no request in progress it MUST exit 0 having written nothing to either stream.
