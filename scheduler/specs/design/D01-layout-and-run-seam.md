# D01-layout-and-run-seam

scheduler lets someone who visits the owner's site schedule a video call with him. It is one Go binary behind the host's nginx: it gives the pages on that site the hours the owner opened, holds the one a visitor picks for two hours, schedules it once they confirm from an email, puts it on the owner's Google Calendar with a Meet link of its own, and lets either side cancel. The visitor gets the link by email, a reminder the day before and the link again 15 minutes before the call. The owner opens and closes hours and sees, moves, lengthens and cancels calls on one screen and through MCP tools at `/mcp`.

The bookings, opened hours and outgoing mail live in the app's own SQLite database, `state/scheduler.db` (`D04-store`). It reaches Google itself, the owner's Calendar and his Gmail, through a service account that acts as him (`D06-google`, `D07-calls`), and calls two siblings: telemetry, and campaigns, which it asks what a tracking code stands for (`D15-tracking`). On the bus it tells of every call scheduled, moved or cancelled (`D17-call-events`), and it accepts nothing from there.

The scheduler goes by its own records and reads the owner's calendar only when he acts or looks. Work starts from a request, from a moment that comes due or from the start of the process; one timer waits for the earliest due moment.

This document is the ground the others stand on: the packages, the seam the process is run through, the settings, the addresses and the binary.

## Packages

- the root package, named `scheduler`: what the module embeds, `Assets`, `Etc` and `Migrations`. The module is `github.com/ikigenba/ikigenba/scheduler` and its binary is `cmd/scheduler`.
- `internal/cli`: the run seam (this document), the commands (`D02-cli`), the serve path (`D03-serve`), `cli.Manifest` and `cli.NginxConf` (`D12-on-a-space`).
- `internal/settings`: the settings, the owner and what a usable email address is (this document).
- `internal/urls`: the addresses scheduler sends people to, for signing in and on the owner's site, and whether a form came from scheduler's own page (this document).
- `internal/server` and `internal/web`: a listener's life and the route table (`D03-serve`).
- `internal/store`: the records (`D04-store`).
- `internal/when`: hours, zones, the notice a booking needs and how a moment is written (`D05-when`).
- `internal/google`: the Calendar and Gmail client (`D06-google`).
- `internal/standin`: the Google a sandbox has in place of the real one (`D13-sandbox`).
- `internal/campaigns`: the client of campaigns' call about tracking codes (`D15-tracking`).
- `internal/calls`: the engine: holding, confirming, moving, lengthening and cancelling (`D07-calls`), the sender of every email (`D16-sender`), and the call events (`D17-call-events`).
- `internal/mails`: the emails and the words of both calendars, the owner's and the visitor's own (`D08-mails`).
- `internal/entry`: the call as an entry for the visitor's own calendar: two links and a file (`D08-mails`).
- `internal/pages`: the owner's screen and the forwards from the visitor's old addresses to the site (`D09-pages`), and the name the suite knows the service by.
- `internal/visitor`: what the visitor's pages on the owner's own site ask, in JSON (`D14-visitor-calls`).
- `internal/tools`: the MCP tools (`D10-tools`).
- `internal/trail`: the names of what goes to the telemetry trail (`D11-trail`) and on the bus (`D17-call-events`).

Which package imports which is guidance, not contract.

## The run seam

`cli.Run` takes a context and a `cli.Process` that carries everything the program would otherwise take from the operating system and the network, so a test can run the whole program with a clock, a timer, a random source, a directory and a Google of its own. The built program draws the visitors' secrets from the system's cryptographic random source, because whoever could guess one could confirm or cancel someone else's call; no test can tell that from outside, so it is no requirement. A nil `Unsetenv` removes no variable; only the real environment could show that, and no test looks there, so it is no requirement either. A test that moves `Now` moves `After` with it. `HTTP` is the one way to Google, so no setting names an address of Google's. There is no `Banner`, because no page carries the suite's chrome (`D09-pages`).

What a nil `HTTP` stands for, the real Google or a sandbox's stand-in, is in `D13-sandbox`. The client `cli.DefaultHTTP` returns gives each whole exchange ten seconds: every request and answer here is small, and a visitor is waiting.

## Settings

Everything the owner might change is a setting, read once at start from the environment. The standing Meet link and the Google key are secrets; the rest are in the manifest's `[env]`:

- `SCHEDULER_OWNER_NAME`, `SCHEDULER_OWNER_EMAIL`, `SCHEDULER_OWNER_PHONE`: the owner as visitors see him. The email is also the one account that may use the owner's screen and the tools.
- `SCHEDULER_SITE_URL`: the address on the owner's own site below which the visitor's pages are, `https://michaelgreenly.dev/schedule/`. The visitor's emails link there and the scheduler's old addresses forward there. Its origin is the only one whose pages may send a visitor's call (`D14-visitor-calls`), which is why it must be spelled as a browser spells an origin.
- `SCHEDULER_MEET_URL`: his standing Meet link, only for a call that has none of its own (`D04-store`): one scheduled by a release that made none.
- `SCHEDULER_HOURS`: the hours of a day he can open, `9-17`; `SCHEDULER_DAYS`, the days of the week, `monday-friday`; and `SCHEDULER_TIME_ZONE`, the zone they are in.
- `SCHEDULER_NOTICE_DAYS`: how many days after today, by the owner's calendar, the first day a visitor can book is, 2: the day after tomorrow. 0 means any hour still to come. `D05-when` has the rule.
- `SCHEDULER_GOOGLE_ACCOUNT`: the Google account the scheduler acts for, whose calendar it reads and changes and which sends all its mail. Only this setting names it; no request can.
- `SCHEDULER_GOOGLE_KEY`: the service account's key, on one line (`D06-google`).
- `SCHEDULER_REQUESTS_PER_HOUR`, `SCHEDULER_MAX_HOLDS`, `SCHEDULER_EMAILS_PER_DAY`: the limits on strangers (`D04-store`). 5, 5 and 30 are a first guess, to be changed with use.

All of them are required. `DRAIN_SECONDS`, the space's, is 5 when unset, as in every app. A start with a setting that is missing or wrong is refused with one diagnostic that names it, before anything is created. The diagnostic also says what the value was and what it should have been, but never what the Meet link or the key holds.

## Phone numbers

A phone number is shown as it was typed and dialled from its digits. The owner's of ten digits is an American one and is dialled with `+1`. A visitor's may be from anywhere, so no country is guessed and only a `+` typed in front is kept.

## Addresses

Someone who has to sign in is sent to `auth` and from there back to the page asked for. The services file says where `auth` is. Without it the address is made from the request's own host, on which `auth` is the scheduler's neighbour.

## Bounds

Little here takes outside input. An email address is at most 254 bytes, whoever typed it, and the notice and the three limits end at a million. The sign-in address and the comparison of origins are made from one request's own address and headers, whose size the HTTP server limits, and nothing of them is kept. A request to Google ends after `cli.ExchangeTimeout`.

## Recorded decisions

- **The standing Meet link is a secret, not an `[env]` value.** The repository is public, and the link lets anyone who has it ask to join the owner's calls, so it is never committed. It is delivered as every secret is. A visitor whose call has no link of its own sees it in the emails and in the entry for their own calendar; no diagnostic, log line or telemetry event shows it, or a call's own link, and every example uses a made-up one. Its name follows candidates' app-prefixed secret.
- **One setting names the account for both the calendar and the mail**, and is named for what it is rather than for the calendar.
- **The key is JSON on one line, Google's own file cut to the three members the scheduler uses.** A secret can hold no line break, and JSON writes the key's own as `\n`. That is about 1.9 KB, and with the Meet link about half of the 4 KB one app's secrets may take in Parameter Store. What it goes through on the way, the secret store, opsctl's or the sandbox's escaping in the env file and systemd's reading of it, was tried with a throwaway key on 2026-12-27 and gave back the same bytes. The whole file, made one line, is accepted too.
- **No setting of the scheduler's own has a default in the code** (departure: the suite's apps carry defaults). These settings are the owner's own details, which do not belong in the source, and an app with no owner must not start, so one rule covers them all: unset or empty is refused.
- **The owner is one email address, compared without regard to case with the identity nginx passes.** No other app limits itself to one user. A request with no user id is never the owner, whatever email it carries.
- **`time/tzdata` is imported by `cmd/scheduler`**, so every zone a browser reports loads whether or not the host keeps zone files. No test can see the difference on a machine that has them, so it is no requirement; `AGENTS.md` makes it a gate.
- **No banner, tools page or about screen.** The pages wear the owner's site's look, and nothing was asked for that would need them.
- **The visitor's pages are on the owner's own site.** The emails link to them, and the scheduler's old addresses forward to them (`D09-pages`). The scheduler shows a browser only the owner's screen and the few pages around it.
- **Secrets in the site's addresses come after the `#`**, which a browser sends to no server, so the site's host and its logs never see one.
- **The emails take the site's address from the setting alone**, so none waits for the services file.

## Left out on purpose

- **Changing a call's time, for the visitor.** They cancel and schedule again.
- **An email to the owner when a time is held or when open times run out.** He hears of a call only when it is scheduled or cancelled.
- **A puzzle for visitors to solve.** The limits do the work against bots (`D04-store`).

## REQUIREMENTS

- R-K3F5-JKUP: The module's root package, imported from the path `github.com/ikigenba/ikigenba/scheduler` with the package name `scheduler`, MUST export `func Assets() fs.FS`, `func Etc() fs.FS` and `func Migrations() fs.FS`, each returning, whatever the working directory, a file system whose root directory holds the files of `assets/`, `etc/` and `migrations/` respectively.
- R-32PU-T51Z: The `internal/cli` package MUST export `type Process struct { Args []string; LookupEnv func(key string) (string, bool); Unsetenv func(key string) error; Pid int; Stdout io.Writer; Stderr io.Writer; Version string; Inherit func(fd uintptr) (net.Listener, error); Now func() time.Time; Sleep func(ctx context.Context, d time.Duration); After func(d time.Duration) <-chan time.Time; Rand io.Reader; Dir string; Sink telemetry.Sink; EventSink events.Sink; MCP func(w *telemetry.Writer) *mcp.Server; HTTP *http.Client }`, `telemetry`, `events` and `mcp` being appkit's packages, where `Sleep` is the pause between attempts to deliver a telemetry event or a bus event, `After` the timer of the wait for the earliest due moment, of a Confirm's wait for Google and of the wait for campaigns' answer, `MCP` gives the server `Run` serves at `/mcp`, on which `Run` itself, not the caller, registers the scheduler's tools, and `HTTP` is the client of every request to Google.
- R-K8VV-QB41: The `internal/cli` package MUST export `func Run(ctx context.Context, p Process) int`.
- R-KA3S-42UQ: The `internal/cli` package MUST export `const ExchangeTimeout = 10 * time.Second`.
- R-KBBO-HULF: The `internal/cli` package MUST export `func DefaultHTTP() *http.Client`, which returns a new client whose `Timeout` is `ExchangeTimeout`.
- R-KCJK-VMC4: With a nil `Sink`, `Run` MUST deliver its telemetry events as with the sink `telemetry.NewSocketSink` returns.
- R-33XR-6WSO: With a nil `EventSink`, `Run` MUST deliver its bus events as with the sink `events.NewSocketSink` returns.
- R-KDRH-9E2T: With a nil `After`, `Run` MUST do as with `time.After`.
- R-KEZD-N5TI: With an empty `Dir`, `Run` MUST do as with the process's working directory.
- R-8KD0-ZCPE: The `internal/settings` package MUST export `type Settings struct { DrainSeconds int64; OwnerName, OwnerEmail, OwnerPhone, MeetURL string; OpenHour, CloseHour int; FirstDay, LastDay time.Weekday; TimeZone, GoogleAccount string; GoogleKey google.Key; NoticeDays, RequestsPerHour, MaxHolds, EmailsPerDay int; SiteURL string }`, with exactly these fields in this order, `google` being `internal/google` (`D06-google`).
- R-LJS6-W2VI: The `internal/settings` package MUST export the methods of `Settings` `Drain() time.Duration`, `Location() *time.Location`, `Notice() when.Notice`, `SiteOrigin() string`, which is `https://` and the host of `SiteURL`, `IsOwner(c identity.Caller) bool`, `identity` being appkit's package, and `Owner() Owner`; `type Owner struct { Name, Email, Phone, PhoneDial string }`, whose `PhoneDial` is `+` and the digits of the owner's phone number, with a `1` before them when there are ten; and `func Dial(phone string) string`, which returns the digits of `phone`, after a `+` when it was typed with one in front.
- R-QIU0-6TKD: `Settings.IsOwner` MUST be true exactly when the caller's `UserID` is not empty and its `Email` equals `OwnerEmail` without regard to case.
- R-FFDY-DI0H: The `internal/settings` package MUST export `func Read(lookup func(key string) (string, bool)) (Settings, error)`, the types `type Error struct { Name, Value, Want string }` and `type MissingError struct { Name string }`, each pointer with an `Error() string` method, and `const Hidden = "[secret]"`.
- R-QL9S-YD1R: The `internal/settings` package MUST export `func ValidEmail(s string) bool`, true exactly when `s` is at most 254 bytes, every byte is `0x21` to `0x7E`, `s` holds exactly one `@`, the part after it holds a `.` that is neither its first nor its last byte, and `mail.ParseAddress(s)` succeeds with an empty `Name` and an `Address` equal to `s`.
- R-LL03-9UM7: The settings MUST come from the environment variables `DRAIN_SECONDS`, `SCHEDULER_OWNER_NAME`, `SCHEDULER_OWNER_EMAIL`, `SCHEDULER_OWNER_PHONE`, `SCHEDULER_MEET_URL`, `SCHEDULER_HOURS`, `SCHEDULER_DAYS`, `SCHEDULER_TIME_ZONE`, `SCHEDULER_GOOGLE_ACCOUNT`, `SCHEDULER_GOOGLE_KEY`, `SCHEDULER_NOTICE_DAYS`, `SCHEDULER_REQUESTS_PER_HOUR`, `SCHEDULER_MAX_HOLDS`, `SCHEDULER_EMAILS_PER_DAY` and `SCHEDULER_SITE_URL`, judged in this order, of which `DRAIN_SECONDS` is 5 when unset or empty and every other is required.
- R-KG7A-0XK7: When `Args` is empty and `Run` refuses a setting, one that is required and unset or empty or one whose value is not accepted, it MUST return `ExitUsage`.
- R-KHF6-EPAW: When `Run` refuses a setting, it MUST create nothing under `Dir`.
- R-KIN2-SH1L: When `Run` refuses a setting, it MUST write to `Stderr` one diagnostic that names the first variable refused, in the order the settings are judged in.
- R-KJUZ-68SA: When `Run` refuses a value that is not accepted, its diagnostic MUST hold what the value should have been, the `Want` of the `*settings.Error` that `settings.Read` returns for it.
- R-KL2V-K0IZ: When `Run` refuses a value that is not accepted, of any variable but `SCHEDULER_MEET_URL` and `SCHEDULER_GOOGLE_KEY`, its diagnostic MUST hold the value.
- R-KMAR-XS9O: When `Run` refuses a value of `SCHEDULER_MEET_URL` or `SCHEDULER_GOOGLE_KEY` that is not accepted, its diagnostic MUST hold `Hidden` in place of the value.
- R-BGBC-8PYQ: A setting's value MUST be accepted only when it is, for the owner's name, not blank; for his phone number, one holding 10 to 15 digits; for an email address, one `ValidEmail` accepts; for the Meet link, an `https` URL with a host; for the site, such a URL that ends in `/`, its scheme and host in lower case, without a port, query or fragment; for the hours, `a-b` with `0 <= a < b <= 24`; for the days, `a-b`, English weekdays in lower case, the second not before the first in a week from Monday; for the zone, one `when.Zone` knows; for the key, one `google.ParseKey` accepts; and for the drain and the limits, a whole number from 1, and for the notice from 0.
- R-7BQH-PY04: The `internal/urls` package MUST export `func Auth(r *http.Request, servicesPath string) string`, `func SignIn(r *http.Request, servicesPath string) string`, `func SameOrigin(r *http.Request) bool`, `func SiteCalendar(site, zone string) string`, `func SiteDetails(site, hour, zone, fix string) string`, `func SiteConfirm(site, link string) string`, `func SiteCancel(site, link string) string`, `func SiteEntry(site, link string) string`, `func SiteFailed(site string) string` and `const CrossOrigin string`, a non-empty copy constant holding no newline: the line a form posted from another origin is refused with.
- R-LONS-F5UA: The addresses of the site's pages MUST be, every value query-escaped and the hour and every secret only after the `#`: `SiteCalendar`, `site`, with `?zone=` and the zone when one is given; `SiteDetails`, that address, `#time=` and the hour, then `&fix=` and the fix when one is given; `SiteConfirm`, `SiteCancel` and `SiteEntry`, `site`, then `confirm/`, `cancel/` or `calendar/`, then `#k=` and the link; and `SiteFailed`, `site` and `calendar/#failed`.
- R-LPVO-SXKZ: `urls.Auth` MUST return the address of `auth` in the services file, without a trailing `/`, or, when that file gives none, the request's own origin with its port and a leading `scheduler.` taken off the host and `auth.` put before it; and `urls.SignIn` that address, then `/?return=`, then the request's own origin, path and query, query-escaped.
- R-LR3L-6PBO: `urls.SameOrigin` MUST be true exactly when the request has one `Origin` and it is the request's **own origin**: the scheme, `http` when `X-Forwarded-Proto` says so and `https` otherwise, `://` and the host the request came to.
- R-KFM5-DA9N: The `scheduler` binary MUST behave as `cli.Run` does given the binary's arguments, environment, process id and output streams, the real clock, what `String` returns for appkit's `version.Read()` as `Version`, an empty `Dir`, nil `Sink`, `After` and `HTTP`, and a context that `SIGTERM` or `SIGINT` cancels, and exit with the code `Run` returns.
