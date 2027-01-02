# scheduler

An app of the Ikigenba platform: someone who visits the owner's site schedules a video call with him, at `scheduler.<host>`. One Go binary serves on the listening socket it is passed as descriptor 3 (`/run/ikigenba/scheduler.sock` on a host), behind the host's nginx. The owner opens hours on his screen or through an agent; a visitor picks one, gives a name and an email address, and confirms from an email within two hours; the call then goes on the owner's Google Calendar, the visitor gets an email with the link, a reminder the day before and the link once more 15 minutes before the call, and either side can cancel. The owner moves a call or changes its length on his screen or through an agent, and a move brings the visitor an email with the new time. The visitor is no guest on the owner's event, and Google sends them nothing; the scheduled email has links that add the call to a calendar of their own. Two people never get the same time (`D04-store`).

A visitor can book an open hour only when its date in the owner's zone, Central, is at least `SCHEDULER_NOTICE_DAYS` after today's there. That is 2, so never today or tomorrow in Central time. The rule applies when an hour is picked and when the details are sent; a hold made in time can still be confirmed and corrected after midnight, so that midnight takes nothing from a visitor halfway through. An hour a cancelled or moved call or an ended hold frees comes back under the same rule. A visitor is shown only the hours that can be booked, while the owner's screen and the tools show every hour and its state.

It is unlike the other apps in three ways. Its visitors are strangers with no credential: the manifest sets `guests = true`, and the calls under `/visitor/`, which the pages on the owner's own site make, are theirs, as are the old addresses that forward to those pages. Its owner's screen and tools are for one person, named by a setting, not for every signed-in user. And its pages wear the owner's own site's look, not the suite's style or chrome, so it has no banner, tools page or about screen.

The visitor's pages are on the owner's own site, under `https://michaelgreenly.dev/schedule/`, in that site's repository, and every email to a visitor links there. The scheduler draws none of them. Its old addresses, `/`, `/details`, `/confirm`, `/cancel` and `/video-call.ics`, forward there and stay for good (`D09-pages`), because emails sent by earlier releases link to them.

It calls two siblings, telemetry and campaigns, besides the events app, which takes its events for the bus, and outside the suite only Google: the owner's Calendar and Gmail's send, both as his account, through a service account that acts for him (see Google access). It keeps its records in its own SQLite database, `state/scheduler.db` resolved against the working directory and opened through appkit's `db` package; it is the only writer of it. On the bus it emits `call.scheduled`, `call.moved` and `call.cancelled` and accepts nothing.

A visitor who opened a tracking link before scheduling brings its code, which the site's page sends with the details and the scheduler keeps with the call. When any call, with a code or without, is scheduled, moved or cancelled, an event tells the bus its booking's id, code and times, never who the visitor is or who changed it (`D17-call-events`), and campaigns counts calls from these events. The scheduler's part ends there: it waits for no answer, and a lost event is not sent again. `list_times`, `cancel_call`, `move_call` and `set_call_length` ask campaigns what the code stands for (`D15-tracking`). Scheduling never waits for campaigns or fails because of it, and nothing a visitor or the owner sees on a page, in an email or on the calendar shows a code.

**The scheduler goes by its own records** (owner, 2026-12-31). They say which hours are open and which are taken, so it needs the calendar only to see that a time is free when he acts, and does not guard against what he changes there. It reads the owner's calendar only when he opens hours, moves a call, makes one longer or looks at his screen or `list_times`, and it refuses a change when something is there. Nothing a visitor does reads the calendar, and nothing the owner changes in Google Calendar changes a call, so he does everything to a call through the scheduler: on his screen, or with `cancel_call`, `move_call` and `set_call_length`. The rules are in `D07-calls`; what may surprise:

- An appointment he adds over an open hour shows on his screen and in `list_times`, but visitors can still book the hour until he closes it.
- A move or a new length writes the event anew, with the title, the text and the times of the call, so what he edited in it is gone, and an event he deleted is back.
- When Google's answer to a move or a new length is lost, he is told that the calendar may show it while the call stays as it was. Doing it again puts both in step.
- A call moved outside the days and hours of the settings, or beyond the three weeks, is in `list_times` but not on his screen.

**Nothing runs on a timer but one alarm**, set to the earliest moment something is due: an email or another try at one, another try at taking an event off the calendar, the end of a hold that left an event behind, or another try after the database failed. With nothing due the scheduler does nothing.

**Each email has a trigger of its own, and the sender does the rest** (`D16-sender`). Receipt can't be guaranteed, so doubt and retry are settled in that one place and everything else assumes it does its job (owner, 2026-12-31). Whatever makes an email due hands it over once; the sender alone tries again, for up to a day, and at most once more when nobody knows whether it went out. No email waits for another and nothing cancels one. So one can come late or out of order, the one 15 minutes before a call even after the call has begun. That one is not sent for a call confirmed less than 15 minutes ahead, whose scheduled email has just brought the link, but a call moved that close gets it at once.

**A reminder goes out as long as the call is to come** (owner, 2027-01-01). It is due 24 hours before the start. When that moment passed while the scheduler was stopped, it goes out at the start of the scheduler, and when a move, or a late confirmation, puts the call closer than that, at once, also on the day of the call. What day the call is on makes no difference: the email's words are made to fit when it goes out, never the other way round (owner, 2027-01-01). It names the day and never says "today" or "tomorrow", so its words are true whenever it is sent. None is handed over for a call that has begun or was cancelled.

Accepted: the mark that a visitor's email was not sent can stand when it need not, and the owner then writes to someone who already has the time. An email from before a move that is refused or given up after it still sets the mark. A sent email clears it only when it says what the call says now, so one that waited while the call's length or the email's text changed leaves it standing until a later email with the time and link goes out.

Accepted too, each rare or small:

- When Gmail has taken the scheduled email and the database then fails to record the call, the visitor has to press Confirm again and gets a second one.
- When the answer to a deletion is lost and Google applies it only after the event was put back, the event is gone while the call stands. Moving the call to the time it has puts it back.
- When the host's clock is set back, a waiting email goes out only once the clock has caught up. When it is set forward, the alarm can come late by as much, unless a request wakes the scheduler sooner.
- When the database fails just as a correction replaces a hold that is running out, the trail lacks its `booking.cancelled`.
- A call that ends on another day shows its clock times without naming that day.

**The emails go out with nobody approving each one.** This is the owner's deliberate exception to the rule campaigns states, and it covers the eight emails design names and no other: to the visitor, the one that asks them to confirm, the scheduled one, the one with a new time, the reminder, the one 15 minutes before the call and the one for a call the owner cancelled; and to the owner, his notices of a call scheduled and cancelled. The first two go again to an address that asks for another time. No test or fixture sends an email or writes to a calendar: tests reach a fake Google only. A check by hand with the real Google uses only addresses the owner controls.

**No Meet link ever appears in this repository, which is public, in a log or in a report**: a link lets anyone ask to join the owner's calls. That goes for the standing one, the secret `SCHEDULER_MEET_URL`, and as much for a call's own, which Google makes when the call is confirmed and `bookings.meet_url` keeps. The owner sees a call's own link only as the Join button of its event, never in the event's text or place. `SCHEDULER_MEET_URL` serves only the calls whose `bookings.meet_url` is empty, those scheduled by a release that made none, so the standing link itself has to keep working until the last of them is over. It can go in a later release after that, once nobody will go back to a release that still requires it. Design, tests and fixtures use made-up ones, such as `https://meet.example.com/abc-defg-hij`.

This sub-project is spec-driven: `specs/design/` defines the contract, and the build run writes the Go source, the tests, `go.mod` and `go.sum`, the migrations under `migrations/`, which the root package embeds, and everything under `etc/` (`etc/manifest.toml` and the nginx fragment `etc/nginx.conf`). It never writes `assets/`, `share/`, this `AGENTS.md`, the `Makefile` or `.golangci.yml`. `state/` is where a running scheduler keeps `scheduler.db`; it is created at run time and never committed. There are no stories.

The migrations up to `0010_length_and_message.sql` have run on the owner's space and are frozen; the next is `0011`. The tenth adds only a call's length, 60 minutes by default, and for a waiting email its message, when it was handed over and how often its fate was unknown. It drops nothing, not even the columns and the two triggers only the release before still uses, since that release has to run on the same schema.

See the `spec` and `build-spec` skills. Everything below is what the build run computes the gap and runs the gates against; it is written outside the run and read-only to it.

## Assets

`assets/` holds the owner's screen, the pages around it and the emails, Go templates that each open with a comment naming the data they take, and the pages' stylesheet, font and the font's licence. The `.html` files are `html/template` and parse into one set; the `.txt` templates are the emails' plain text and subjects, the words of the owner's calendar event (`event.txt`) and those of the entry a visitor can add to a calendar of their own (`entry.txt`), `text/template`, and parse into another. They are written by the user or the delivering agent and are inputs to the spec: the build run reads them and never writes them. They follow the owner's site, not the repository's `design/`. That site's address, navigation, social links and place are written in the templates, not settings: a change to them is an edit to the assets. The code executes them by template name; it never writes markup of its own. Go's `embed` reaches only files at or below the embedding package's directory, so the module's root package (the directory holding `go.mod`) embeds `assets/`, and design names what it exports.

Every word a person or an agent reads, and every class, id and attribute, lives in exactly one place, a template under `assets/` or a named copy constant in the source; a test and a requirement never spell one. No page or email speaks as "I" or "we" (owner, 2026-12-27), but for the navigation taken from the owner's site. Design names each template and the data it receives, never its text, hooks, markup or styles. A test proves a page or an email by executing the named template with the data the design says and comparing, or by checking that a value the test supplied appears in the body; it never looks for a word or a tag. A change to copy or markup is an edit to the asset alone. A needed template that is missing or wrong, or a template that cannot show a state the design names, is an issue: the run files it in `specs/issues/` and never edits the asset to close it.

`share/icon.svg` is scheduler's icon, shown on home: Tabler's `calendar-event` outline, without its class, width, height, or invisible bounding path, as `design/README.md` asks of a service icon. The build run never writes it. `devctl build` packs it beside `bin/` and `etc/`.

## Toolchain

- Go 1.26 (`go version` must report 1.26+)
- a C compiler `cgo` can use (`gcc`, say): `go test -race` needs it, and without one gate 4 fails with `go: -race requires cgo`. The release build itself is cgo-free, which gate 3 proves.
- the modules `go.mod` requires, in the Go module cache; `go.sum` is committed, and the gates themselves run offline. The build run creates `go.mod` and moves to another release only when this file names one:
  - appkit `v0.32.1`, set with `go get github.com/ikigenba/ikigenba/appkit@v0.32.1`, fetched through the ordinary module proxy and checked against the checksum database (see the root `AGENTS.md`). No `replace` directive, no `go.work`, no local module cache stands in for it.

  appkit and the modules it pulls in are scheduler's only dependencies. Google is reached with the standard library.
- `golangci-lint` v2 (config: `.golangci.yml` in this directory)
- a POSIX shell at `/bin/sh`: the one exec'ing test starts the binary through it.
- GNU `make`: the developer targets in the `Makefile` (see Build); no gate runs through it

**The SQLite driver is appkit's.** scheduler stores its state in SQLite through appkit's `db` package, which brings `modernc.org/sqlite`: pure Go, so the release build stays cgo-free (gate 3), and already approved for the repository. scheduler neither requires nor imports it directly. Adding any other external dependency needs approval first, the user's or a delivery's.

## Test files

The sub-project's tests are all `*_test.go` files in the module: the root package, `cmd/scheduler` and everything under `internal/`. This is the file set the canonical gap greps for requirement ids:

```
grep -rhoE 'R-[A-Z0-9]{4}-[A-Z0-9]{4}' --include='*_test.go' . | sort -u
```

`specs/`, `assets/` and `share/` hold no `*_test.go`, so the design documents never enter the test side of the grep.

**No id-shaped literal in a fixture.** The grep cannot tell a requirement tag from any other string of that shape: such a literal anywhere in a `*_test.go` file counts as a covered id. No fixture carries one: not a header value, a query parameter, a form field, a tool argument, a name, a note, a URL, a fake Google's answer, or an expected body.

## Test discipline

These rules govern the unit tests: everything `go test ./...` runs.

- By use: a test uses the scheduler at its public seams, which are what design has a package export, the run seam, the binary, HTTP, and what reaches the fakes and the trail. It never reads the code.
- No more than design requires: a test proves only what the text of a requirement states. What design tells in its prose alone needs no test, one test may prove several requirements, and one that proves nothing a requirement states, or only what another test already proves, is removed.
- Offline: no network beyond loopback and Unix sockets, and no real credentials.
- Deterministic: time, randomness, and environment are injected; no test sleeps to wait for something.
- No fixed ports: a test binds `127.0.0.1:0` or a Unix socket in a temporary directory.
- Isolated: a test touches only its own temporary directory, never the developer's home, config, or real state.

**Google is faked, never called.** No test reaches Google. A test hands `cli.Process.HTTP`, or `google.Config.HTTP`, a client whose transport answers every request as a fake Google does: a calendar that keeps the events inserted, answers an insert of an id it has with 409, and a get, a patch or a deletion of one it does not know with 404, makes a conference when an insert or a patch asks for one, with a different link for each event and request id, takes a patch that changes an event's title, text, place or times, also of one made an all-day event, and keeps its link, and answers a get with the event as it is; one the owner or the scheduler deleted stays, with the status `cancelled`, its id still answers 409, and a patch that sets the status `confirmed` restores it with the link it had; a Gmail that keeps each message sent; and a token endpoint that checks the signed statement and gives a token, or refuses. The fake records every request it receives, so a test proves a call, or its absence, by them, and a sent email by reading the message. It can be told to fail any request, a patch among them, to lose its answer after acting, to fail before a request has left, as a refused connection or one still being made does, to hold it until the test lets it go, or to leave a conference pending, have it fail or make none.

**The real transport is replaced, never used.** The test that proves which Google a run without `HTTP` reaches puts its own transport in place of `http.DefaultTransport` and restores it when it ends. No other test leaves `cli.Process.HTTP` nil in a run that serves without `IKIGENBA_SANDBOX`.

**A connection is real where the connection is what counts.** Whether a message may have gone out (`D06-google`) can be proved with `google.Config.HTTP` over a server the test holds on loopback, HTTP/2 among them, with a transport that leads Google's addresses there. It still reaches nothing outside.

**The key is made by the test.** A test that needs a service account's key makes an RSA key when it runs, from the real random source, which is the one use of it: nothing a test asserts depends on its value. No key is written in this repository, a made-up one no more than a real one. Its account and addresses are made up.

**campaigns is faked by its socket.** Where a test needs campaigns, its services file has a `campaigns` entry whose Unix socket the test holds in a temporary directory. The fake records each request and answers as the test says: that it knows a code or doesn't, with a failure, with something that is no answer, or not at all until the test lets it go. No request carries anything a visitor typed, which the record proves.

**connections is only watched.** Where a test proves that scheduler asks connections for nothing, its services file has a `connections` entry whose socket records what reaches it.

**Two at once is proved with two at once.** A test of two people wanting one hour, or two presses of Confirm, runs the calls in goroutines it starts together and asserts what is left, with `-race`.

**The run seam carries the process.** scheduler binds nothing itself; it serves on the listener it is passed. Arguments, environment lookup and removal, the pid, the inherited listener, the output streams, the clock, the pause between delivery attempts, the timer of every wait, the HTTP client for Google, the random source and the working directory come in through the run seam design declares (`cli.Run` with `cli.Process`), and tests inject them. A `Run`-level test sets the version string to one of its own and `Dir` to a temporary directory of its own, so the database lands there and never in the checkout. A test never reads or changes the real environment, clock, or randomness, and never leaves the inherited-listener step unset, since that would take the test process's real descriptor 3. The one exception is the working directory: a test that proves what an empty `Dir`, or the root package's `Assets`, `Etc` or `Migrations` does whatever the working directory is may `t.Chdir` into a temporary directory of its own, and such a test does not call `t.Parallel`. A test learns that the server is ready the way systemd does: it binds a Unix datagram socket in a short temporary directory (`os.MkdirTemp("", ...)`, since a Unix socket path is limited to 108 bytes and `t.TempDir()` can exceed it), names it in `NOTIFY_SOCKET`, and waits for `READY=1` with a deadline that fails the test. A test waits on the clock in one place only, because there the deadline is the behavior: a drain test, which keeps that wait to a few seconds. The gates run offline as an ordinary user, with no systemd.

**The state is an isolated directory.** Each test gives scheduler a working directory inside a test-owned temporary directory, so the database is the test's own. A test that needs a store opens its own database with appkit's `db.Open` at a path in its own temporary directory, with the root package's `Migrations()` and a clock it controls, closes the handle when it ends, and builds the store over that handle with `store.New`. Tests may create filesystem fixtures inside that temporary tree (a regular file named `state`, a file at `state/scheduler.db` that is not a database, a database a test's own `db.Open` made and then changed through `DB.Write`, hours and bookings a test's own store recorded); nothing touches `/var/opt/ikigenba/scheduler`, the checkout's `state/` or a shared file. A database failure is provoked with `SetFailing(true)` on the handle the store the test handed the server or handler was built over, by closing that handle or, where `SetFailing` cannot produce the case, with an SQL trigger the test makes in its own database, never by corrupting the file or removing permissions. Tests prove scheduler's use of the database, its store and its wiring, never SQLite's own guarantees (atomicity, durability, locking) and never appkit's `db` contract (opening, migrations, transactions, `db status`), which appkit's own tests prove; they prove what a store holds by reopening its path, never by reading tables, but for the fixture that follows.

**One fixture stands for the release before.** The tests of R-AKBZ-J7JI and R-5B5D-Y92J, and no others, may hold, as literal SQL, the rows that release writes and the statements with which it reads its opened hours and bookings. Its schema is made by the migrations it has, which the test takes from `Migrations()` through a file system of its own that leaves out the later ones. That release's code is not here, so nothing else can show that every block is whole after an upgrade and after going back. The fixture names no release and is made anew when a later migration is added. A single row that another test puts into its own database through `DB.Write`, such as an email left waiting without a message, is no such fixture.

**Time is driven, not waited out.** Every time scheduler keeps or compares comes from the injected `Now`, and the `After` a test hands in matches it: a timer delivers when the test's clock has moved on by its duration and not before, so that one set for a wrong moment shows. A test moves the clock to end a hold, to bring an email or another try at one due, to age a count, or to let the wait for Gmail's or campaigns' answer run out. For the wait for a call's Meet link, which it can tell by its duration, its `After` may move the clock on itself and deliver at once. A test that sleeps is a bug. A test waits for something it started to finish (an email reaching the fake, an event reaching a capture) with a deadline that fails the test. A test of zones and daylight saving names its dates and zones; none depends on the machine's zone.

**Events come from the test's own sink.** Where a test observes the events scheduler records, it hands scheduler's writer appkit's `telemetry.Capture`, or a services file whose `telemetry` entry names a Unix socket the test holds. Events for the bus reach `cli.Process.EventSink`, or an emitter the test built, and there a test hands in appkit's `events.Capture`, or a sink of its own that refuses, fails or holds an event until the test lets it go, or a services file whose `events` entry names a Unix socket the test holds. Every test builds its own database; no test depends on state another test made or on the order the tests run in.

**Environment variables, set by the test.** appkit's constructors read `IKIGENBA_SERVICES` (`services.Variable`) from the process environment; it is the one environment read scheduler cannot route through the run seam, and in the binary only `main` makes it. A test that reaches such a read, directly or through a scheduler constructor, first sets that variable with `testing.T.Setenv` to a services file it wrote or to the empty string, so the developer's environment never decides a result. It is the only variable an in-process test sets for scheduler's own code; `DRAIN_SECONDS` reaches `Run` through the `LookupEnv` the test gives it. The exec'ing test also sets `IKIGENBA_COMMIT` and `IKIGENBA_RELEASE` with `testing.T.Setenv`, so it may call appkit's `version.Read()` and the identity's `String()` under the same two values it composes into the child's environment; the commit it sets is longer than seven characters, so a `main` that skipped shortening would fail. Any test that sets a variable with `testing.T.Setenv` does not call `t.Parallel`.

**Process-wide state is not shared.** A test that changes process-wide state, such as the standard `log` package's output, restores it when it ends and does not call `t.Parallel`, so no other test's line lands in its buffer.

**Identity comes from headers the test sets.** appkit's `identity.Require` wraps `/mcp` and `identity.Optional` the pages; the calls under `/visitor/` take no identity. A test sets the identity headers to be the owner or another signed-in user, or omits `X-User-Id` to be a guest. It sets `Host`, `X-Forwarded-Proto` and `X-Real-IP` the way nginx does, and `Origin` the way a browser does on the owner's forms and on the visitor's calls. What appkit's middleware and writer do is appkit's contract; scheduler's tests prove only that its handlers are wired to them, by use.

**MCP through appkit's client.** A test drives `/mcp` the way a client would: it serves the handler it built on loopback or a Unix socket and calls it with appkit's `mcp.Client`, passing the caller whose identity headers the client forwards. Raw HTTP to `/mcp` is for what the client cannot send (a missing identity header, `server/discover`), never a substitute for the client. Assertions are on the `mcp.Result` and `mcp.ToolInfo` the client returns. scheduler's tests never re-prove appkit's transport.

**Pages are raw HTTP.** A test drives every page as a browser would: raw HTTP requests on the handler it built, served with `httptest` or on a Unix socket, and never follows a redirect. It drives the visitor's calls (`D14-visitor-calls`) the same way: raw requests with a JSON body, `Origin` set as a browser on the owner's site sets it, or left out, and compares the decoded JSON, never its bytes. The gates have no browser, so a test asserts what a response carries and never what a page of the site would do with it.

**No test reads the checkout.** A test opens no file of this directory — no `.go` file, not `go.mod` or `go.sum`, nothing under `etc/`, `share/` or `assets/` — and never parses or inspects source. It proves what the design declares by using it. Handing `cmd/scheduler` to `go build` is not the test reading it.

**One exec'ing test of the binary, and only one.** No test starts a process: tests under `internal/` never start scheduler. The wiring in `cmd/scheduler` can be proved no other way, so exactly one test that execs the binary is admissible, and it lives in `cmd/scheduler`. It builds the binary into a temporary directory and runs it with `--version`, with `manifest`, with `bogus`, and bare with no socket passed in. For the serve case it stands in for systemd: it makes a Unix socket in a short temporary directory, passes it as `exec.Cmd.ExtraFiles[0]` (descriptor 3 in the child), and starts the child through `/bin/sh -c 'LISTEN_PID=$$ LISTEN_FDS=1 exec "$0"' <binary>`, because `LISTEN_PID` must be the child's own pid and `exec` keeps the shell's. The child runs in a test-owned temporary working directory, where it creates `state/scheduler.db`. A child that serves always has `IKIGENBA_SANDBOX` in its environment, so its Google is the stand-in (`D13-sandbox`) and it reaches none. Its environment is one the test composes, never the developer's, with non-empty `IKIGENBA_COMMIT` and `IKIGENBA_RELEASE`; the test computes the release and commit it expects with `version.Read()` and the display string with its `String()` after setting the same two values with `t.Setenv`, so no test spells a version. Separately it runs `--version` with neither variable in the child's environment and expects exactly one empty line. The test waits for `READY=1`, calls `list_times` over the socket, then stops the child with `SIGTERM`, and in a second run with `SIGINT`, asserting what design states. The binary's `--version` output and `service.started` both carry that display string. Any other test that builds, execs, waits on, or signals a process is a bug.

## Live tests

There are none. Google's paths, parameters, statuses and scopes are the ones its published documentation and discovery documents state, and the unit tests stand in for it with a fake. What only real accounts can show is checked by hand on a space, with addresses the owner controls, before visitors are sent to scheduler and again after a change to what it concerns. Each result names its day; those of 2026-12-27 came before the visitor's pages moved to the owner's site.

- Someone signed out of Google opens the Meet link on a phone and on a computer, asks to join and is let in. The emails tell visitors to do just that, so visitors are not sent to scheduler while it fails. On 2026-12-26 it worked from a private window on a computer. A phone was among the owner's steps on 2026-12-27; he reported no fault, but not that he tried it.
- The first email arrives in the inbox of an address outside the owner's domain, says two hours, and its link opens the page with the Confirm button and schedules nothing by itself. Passed on 2026-12-27 on release-125; the owner went through the visitor's steps from an address outside his domain and found everything good.
- The scheduled email arrives as soon as a call is confirmed, in the inbox of an address outside the owner's domain, and in Gmail it shows no Yes, No or Maybe. Passed on 2026-12-27, by the owner. Google sends the visitor nothing, at booking or at cancelling: passed on 2026-12-27.
- Each calendar link in it adds the right hour, for a visitor in a zone other than Central too, and none asks the visitor to accept: Google's, Outlook's with a personal and with a work account, and the Apple file on an iPhone and on a Mac. On 2026-12-27 the Google and Outlook links and the Apple file, decoded, held the right hour. The owner had the links among his steps that day and reported no fault, but not which calendars he opened.
- Every email comes from the owner's account, and a reply to it goes to the owner alone. On 2026-12-27 the scheduled email came from his account with a `Reply-To` of him alone; the others are to be tested.
- The emails reach the inbox, not the spam folder, and a received one's headers show a DKIM signature that passes for the domain they come from. The owner's notices, which he now sends to himself, show up in his inbox. On 2026-12-27 SPF, DKIM and DMARC passed at an address outside the domain. The inbox is to be repeated: on 2026-12-26 it passed, but from another account and only to an address of the same domain.
- The email that tells a visitor the owner cancelled arrives, with its words right. To be tested.
- The reminder arrives a day before the call with the right time in the visitor's zone, and a hold nobody confirms frees its hour after two hours. With the real limits it went out once on 2026-12-29, with the right day, hour and zone, and arrived at an address outside the owner's domain. That email still said "tomorrow": the present words, and a reminder sent late, at a start of the scheduler or a move, were checked in the sandbox on 2027-01-01 and not live. A hold left unconfirmed freed its hour after two hours that same day.
- A call is requested, confirmed and put on the calendar with no guests, its event showing the visitor's details, the longest note among them, all through the service account. That the event has no guests passed on 2026-12-27; the longest note is to be tested.
- The owner cancels a call on his screen. Not tested live; the visitor's link and `cancel_call` passed on 2026-12-27. The page the visitor's link opens, and Cancel on the confirm page, which gives the time up at once, passed on 2026-12-27 on release-125.
- An address that has a hold and asks for another time gets the first email again, one that has a call the scheduled email again, and neither the page nor its "fix your address" gives access to the first booking. Passed on 2026-12-27.
- Each link of an old email shows how the booking stands: confirmed, cancelled, expired, under way and over. Confirmed and cancelled passed on 2026-12-27; so did expired, after a real two hours; under way and over were seen in a sandbox.
- Every page and email a visitor sees, on a phone and on a computer. Compared with the approved mockups in a sandbox at both widths, and found good by the owner, on 2026-12-27.

An email's plain-text part reaches the visitor as text made from the HTML, not as the `.txt` template's words, probably because Gmail rebuilds the message when it sends it. The links are in it and work.

Since the emails link to the owner's site:

- Each link of a new email opens its page there: confirm, cancel, and Apple's, which goes on to the file. Passed in Chrome on 2026-12-28, and on 2026-12-29 on release-128. The Apple link in Safari on a Mac is to be tested, by the owner. No iPhone has been tried: the owner has none, and the Mac stands in for it.
- A link of an email sent before opens the same page on the site, and no address bar shows the scheduler's name but for the calendar file. Passed on 2026-12-28 and 2026-12-29.
- Each old address leads to its page there: `/details` with a time to the form, and with a time or a secret that cannot be one to the page that says it doesn't exist. Passed on 2026-12-29. `/details` with a hold's `fix`, which fills the form in, was not tried live.
- A secret of 4,000 characters, at `/confirm` and at `/visitor/video-call.ics`, leads there too and not to nginx's error page. Passed on 2026-12-29.

Two requests still get nginx's bare 502, and are left so: a `POST` of about 64 KB or more to an old address, sometimes, and a signed-out `/owner` address of about 4,000 characters or more. Neither changes anything, and no page or email leads to either.

Since the notice is counted in days:

- With the real notice the site shows no hour for today or tomorrow, Central time, and none that is booked. Passed on 2026-12-29 on release-130: an hour opened for the next day stayed off the page while the tools showed it as too soon, and the hours of two test calls left the page once booked. No hour was open for the day itself, whose last one had passed.

Since each call has a Meet link of its own:

- Two calls get two different links, and each call's is the same in its event's Join button, the scheduled email, also when it is sent again, the reminder and the calendar entries. Passed on 2026-12-29 on release-130, in the Google and Outlook links and the Apple file, but for the reminder, whose link was seen only in a sandbox.
- The event holds no link in its text or its place, and has no guest. Passed on 2026-12-29 on release-130.
- An event whose times change keeps its link. Passed on 2026-12-31: the join link in the email with the new time was the event's own. A meeting joined from a moved event, or from one that was deleted and put back, is to be tested.
- Someone signed out of Google who opens a call's own link reaches the page that offers to ask to join. On 2026-12-29 it did on a computer, with the link of a test event made with the scheduler's access before any release made one, while a made-up link did not. A call's own did too, on a computer, the same day on release-130. No phone has been tried.
- The owner books a call, joins it from the Join button of its event in his calendar, and lets in someone signed out of Google. On 2026-12-30 he held a test call, joined from his phone as the host and from another laptop as the guest, and reported that it worked; he did not say whether the guest was signed out, or that he used the Join button.

Since a call keeps the tracking link it came from, with a test id of campaigns' and an address the owner controls:

- A call scheduled from a browser that opened the id's link shows against the id once confirmed, and as cancelled once cancelled, and `list_times` names the id. Passed on 2026-12-30 on release-133, a correction of the details before confirming included.
- A call scheduled without a code goes as before, and campaigns shows nothing of it. Passed on 2026-12-30 on release-133, when campaigns was told directly.
- A call the owner moves, and moves back, shows the right start against the id each time. The move passed on 2027-01-01 on release-143, by `move_call`; moving it back is to be tested.
- Scheduled, moved and cancelled, a call reaches campaigns each time by an event, and a call without a code doesn't pause campaigns' deliveries. Scheduled, moved and cancelled passed on 2027-01-01 on release-143: each brought one event, without a user or a request id, and campaigns showed the one call with its start, its new start and its cancellation, and was never told directly. A call without a code is to be tested.

Since the visitor gets an email 15 minutes before a call, with a call at an address the owner controls, for a later hour of the same day with the notice lifted, confirmed more than 15 minutes ahead and cancelled before it starts:

- The email arrives about 15 minutes before the start, with the right time and zone, and its links to join and to cancel are the call's own. Passed on 2026-12-30 on release-134, at an address of the owner's domain: one email, 17 seconds after the 15-minute mark, in the visitor's zone, Eastern, its Meet link that of the scheduled email and of the event, and its cancel link cancelled the call on the site.

Since the owner moves and lengthens calls through the scheduler, with a call at an address the owner controls:

- He moves it on his screen to another hour: its event moves, the email with the new time arrives with the right time and links, the old hour can be booked again and the new one can't. He gets no email. By `move_call` it passed on 2027-01-01 on release-139: the call kept its event and link, the email carried the right time, and the old hour was offered again and the new one not. Moving on his screen is to be tested.
- The reminder and the email 15 minutes before go by the new time. To be tested.
- `set_call_length` makes it longer: its event gets longer, the next hour can't be booked, and nobody gets an email. Passed on 2027-01-01 on release-139: it took the next hour, lengthened the event and sent nothing. Lengthening on his screen is to be tested.
- With an appointment in the way, opening the hour, moving the call there and lengthening it into the appointment are each refused, and his screen shows the appointment. The three refusals passed on 2027-01-01 on release-139; the screen showing the appointment is to be tested.
- Cancelling a call removes its event and frees every hour it held. Passed on 2027-01-01 on release-139.

Since a refused email fails a Confirm:

- Gmail clearly refuses the scheduled email at Confirm: the page says something went wrong, no call is scheduled and no event is left on the calendar, and pressing again once Gmail takes the email schedules the call with one event and one link. A sandbox shows it at will (below); it is to be tested live.

To see the signed-out visitor reach the Join page without troubling the owner, open the link in ordinary Chrome with a new, empty profile, on a virtual display (Xvfb); Meet refuses headless Chrome. Reaching that page is the proof. Never press Ask to join: it rings the owner. Never put the link on a command line that is logged, or in a report.

Remove the test bookings, events and hours afterwards, and only those: the hours the owner opened for himself stay.

### Lifting the notice for a test

Routine live tests of the scheduler lift the notice, so they run on the nearest times, any day and hour, today included; afterwards it is restored, and checked to be restored. Only a confirming round the owner asks for honours the real limits (owner, 2026-12-27). It is for a test only: while it is lifted, real visitors can book the next hour of whatever is open.

It is done on the space's host with a drop-in under `/run`, which no release and no committed file carries. The unit opsctl writes reads the app's env file with one `EnvironmentFile=`; a drop-in's is read after it, and of two files that set one variable systemd takes the later. An `Environment=` line would not do, since any file overrides it.

1. Write the two files, and restart:

   ```
   sudo mkdir -p /run/systemd/system/ikigenba-scheduler.service.d
   printf 'SCHEDULER_NOTICE_DAYS=0\nSCHEDULER_DAYS=monday-sunday\nSCHEDULER_HOURS=0-24\n' | sudo tee /run/scheduler-test.env
   printf '[Service]\nEnvironmentFile=/run/scheduler-test.env\n' | sudo tee /run/systemd/system/ikigenba-scheduler.service.d/test.conf
   sudo systemctl daemon-reload
   sudo systemctl restart ikigenba-scheduler.service
   ```

2. Test. A call less than 24 hours away, even one for today, gets its reminder as soon as it is confirmed, so the reminder can be checked the same day. It also gets the email 15 minutes before it when it was confirmed at least that long ahead.
3. Cancel the test calls and close every hour opened for the test, before restoring: afterwards one outside the real days or hours is not on the owner's screen, `close_times` cannot reach it, and visitors would still see it if it is far enough ahead to book.
4. Restore, all three settings together:

   ```
   sudo rm /run/systemd/system/ikigenba-scheduler.service.d/test.conf /run/scheduler-test.env
   sudo systemctl daemon-reload
   sudo systemctl restart ikigenba-scheduler.service
   ```

5. Check that it is restored: `systemctl show ikigenba-scheduler.service -p DropInPaths -p EnvironmentFiles` names neither file, the owner's screen shows Monday to Friday and the real hours, and an hour opened for today or tomorrow, Central time, once there is one, shows there as too soon to book; close it again.

A deploy does not end it; only these steps or a reboot of the host does.

## Gates

Run from this directory (`scheduler/`), in order; every command must exit 0. No skipped tests, no disabled linters laundering a failure. A per-finding suppression comment (`//nolint` and the like) is a skip: the run never adds one; a finding it cannot fix, or believes is wrong, is filed as an issue.

1. `test -z "$(gofmt -l .)"` — fails if any file is unformatted (fix with `make fmt`)
2. `go build ./...`
3. `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o /dev/null ./cmd/scheduler` — the release build, static and cgo-free, the way `devctl build` builds it, which is why the SQLite driver must be pure Go
4. `go test -race ./...`
5. `GOLANGCI_LINT_CACHE="$(git rev-parse --absolute-git-dir)/golangci-lint" golangci-lint run --allow-parallel-runners` — the cache lives in this worktree's git directory, so worktrees never share it, and `--allow-parallel-runners` lets gates for several sub-projects lint at once; `make lint` runs this form
6. `go list -deps ./cmd/scheduler | grep -qx time/tzdata` — the binary carries the zone data, so every zone a visitor's browser reports loads on a host that has none; no test can see the difference on a machine that does

Gate 5 also flags an undocumented `package main` (`revive`) and an `http.Server` without `ReadHeaderTimeout` (`gosec` G112); both are fixed in code, never suppressed.

## Commit conventions

```
<imperative summary of the phase, <=50 chars>

<optional: one or two lines on what changed and why>

Requirements: R-XXXX-XXXX, R-YYYY-YYYY
```

The `Requirements:` trailer lists the phase's ids so history stays greppable by id.

## Build

`make` builds `bin/scheduler` from the checkout (`make build`). `make fmt` rewrites unformatted files, and `make test` and `make lint` run the test and lint gates. The gates do not go through `make`: they call the Go tool directly, and the one test that needs a binary builds its own into a temporary directory.

## Deploy

scheduler ships in the suite release: `devctl build <sha|tag>` builds it with every other app, its part of the release holding `bin/scheduler`, `etc/` and `share/icon.svg`, and `devctl deploy <space> <sha|tag>` deploys that release. Its two secrets, `SCHEDULER_MEET_URL` and `SCHEDULER_GOOGLE_KEY`, are put in the developer's secret store and pushed with `devctl secrets push <space> scheduler` before the first deploy that needs them, which is otherwise refused. Of its services file it uses auth, campaigns, events and telemetry, and runs without campaigns and events, though an event the events app can't be given for a few minutes is lost; the emails' links are built on `SCHEDULER_SITE_URL`. It reaches Google outbound. The host's backup archives `state/` whole, so `scheduler.db` is taken with it; it holds the visitors' names, addresses, phone numbers, notes and links. nginx's access log on the host holds the address of every request, its query included, and so the secrets in the scheduler's old addresses and in those of the calendar files that were opened. The secret in a link to the owner's site is after its `#` and reaches no log.

**Undo one release at most.** Every block is whole after that, and further back nothing is promised (`D04-store`).

**Undoing the release that sends a reminder as long as the call is to come** needs no preparation. It adds no migration. The release before applies its old limit: a reminder whose moment has passed goes out only while the call is tomorrow in the visitor's zone, and says "tomorrow".

**Undoing the release that brings the call events** needs no preparation. It adds no migration, so the release before opens its database. That release tells campaigns again, directly and at its start, of calls with a code that changed meanwhile. Hearing that twice does no harm, but an event still waiting for campaigns can arrive after a newer direct telling and put back an older start, until that call is told again; a cancellation is never undone. This is accepted (campaigns' `D14-calls`).

**Before undoing the release that brings migration `0010`**, compare the events of the calls to come, on the owner's calendar, with `list_times`. The release before acts on the calendar again: it cancels a call whose event was deleted by hand and tells the visitor, and it follows an event moved by hand. `set_call_length` with the length the call already has puts its event back as the scheduler has it; it reads no calendar and sends no email. For a call with no Meet link of its own, that also rewrites the event's description without the standing link an older release put there. Let waiting emails of the kinds `starting`, `moved` and `reminder` go out first. That release drops a waiting `starting`, the one 15 minutes before a call, and writes the others anew from the call as it then is, so a call moved twice would bring two emails with the same time, and a reminder from before a move would tell the new time. Every try leaves a `mail.finished` with the email's kind, failed ones too, so wait for one whose result is `sent` or `given-up`. Any other waiting email it also writes itself, by its own rules. While it runs every call shows as one hour long, but the length stays in the records and the call's event blocks the rest of its time. It can also take a hold whose Confirm Gmail refused, or that corrected another, for one whose time was taken, and that visitor has to pick again.

Before the first deploy the Google side is set up (see Google access). DKIM signing is on for the domain of the owner's account, in the Workspace admin console, with its key in the domain's DNS; without it the emails are likelier to be taken for spam. Then the owner opens his first hours; nothing is open until he does. Nothing opens hours by itself later either, and the site tells a visitor who finds none that new times open next week, which is true only if he opens some.

Visitors are given `michaelgreenly.dev/schedule`. A release whose emails link to pages there is deployed only once those pages are live and work with the release that is running.

## In a sandbox

A sandbox's scheduler has a stand-in Google (`D13-sandbox`) and never the real key. `sandbox up` reads its key from the entry `SCHEDULER_LOCALHOST_GOOGLE_KEY`, not `SCHEDULER_GOOGLE_KEY`. When `up` says that entry is missing, make a throwaway key; the real one never goes there:

```
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 2>/dev/null | jq -Rsc '{client_email: "scheduler@stand-in.example.com", private_key_id: "stand-in", private_key: .}' | secret set SCHEDULER_LOCALHOST_GOOGLE_KEY
```

The stand-in is the folder `~/.local/state/ikigenba/sandbox/<name>/apps/scheduler/state/sandbox-google`, `<name>` from `sandbox ls`. The scheduler makes it at its first request to Google; opening the owner's screen or asking `list_times` is one. In that folder:

- **Read an email**, for the links in it; the highest number is the newest. They lead to the real site, `https://michaelgreenly.dev/schedule/`, as `/` and the scheduler's other old addresses do in a sandbox too, and its pages ask the real scheduler, which does not know the link. So open them only in a browser that takes both names for this machine, as the site's own `AGENTS.md` says, or make the call under `/visitor/` (`D14-visitor-calls`) with the secret, the link's `k`:

  ```
  python3 -c 'import email, email.policy, sys; print(email.message_from_binary_file(sys.stdin.buffer, policy=email.policy.default).get_body(("plain",)).get_content())' < mails/000001.eml
  ```

- **Put an appointment in the owner's way**: write a file into `events/`, its name any id and `.json`. His screen and `list_times` show it the next time they are asked, and opening that hour, moving a call there and lengthening one into it are refused. A visitor can still book the hour when it is open:

  ```
  echo '{"start": {"dateTime": "2027-01-07T16:00:00Z"}, "end": {"dateTime": "2027-01-07T17:00:00Z"}}' > events/conflict1.json
  ```

- **Change a call's event as the owner would in Google**: edit its file, whose name is the booking's id, which `list_times` gives. The call stays as it was, and a move or a new length writes the event anew. To delete it, mark it `cancelled`, as Google keeps a deleted one; a move, a new length or a second Confirm puts it back with its link. Removing the file makes it an event Google does not know: a move or a new length is then refused, while Confirm inserts a new one, which Google would not:

  ```
  jq '.status = "cancelled"' events/<id>.json > gone.json && mv gone.json events/<id>.json
  ```

- **Have Google give no Meet link**: put one word in the file `meet`. `pending` leaves the link in the making, `failed` has Google fail to make it, and `none` has it ignore that one was asked for. Confirm then says something went wrong, after a few seconds under `pending`, and the time stays held. After `rm meet` Confirm works, with one event and one link:

  ```
  echo pending > meet
  ```

- **Make the event an earlier release would have made for a hold**: before Confirm is pressed, write it under the held booking's id, with the hold's own hour and a made-up standing link. Confirm then gives it a link of its own and takes the standing one out of its text and place:

  ```
  echo '{"start": {"dateTime": "2027-01-07T16:00:00Z"}, "end": {"dateTime": "2027-01-07T17:00:00Z"}, "location": "https://meet.example.com/abc-defg-hij", "description": "Join: https://meet.example.com/abc-defg-hij"}' > events/<id>.json
  ```

- **Have Google refuse**: `echo token > refuse`, or `calendar`, `gmail` or `outage`, or several words. An email address there, `echo dana@example.com > refuse`, has Gmail refuse for good the messages to it and no other. Written after the confirmation has arrived and before Confirm is pressed, it makes Confirm say something went wrong, as `gmail` does: the time stays held, the event is left `cancelled`, and after `rm refuse` Confirm restores it with its link and schedules the call. Written once the call is scheduled and before a move, it marks the call as one whose email was not sent, until an email with the time and link goes out. `calendar` or `outage` has a move, a new length and an opening fail, and keeps a cancelled call's event standing until a later try. `rm refuse` ends it.

- **Have a call come from a tracking link**: campaigns is the sandbox's own and no stand-in. Make a tracking id with its tools, send its code as `tracking` in the `POST` to `/visitor/hold`, and confirm; its tools then show the call. To see that everything goes on without campaigns, stop `sandbox-<name>-campaigns.socket` and `sandbox-<name>-campaigns.service` together first, since the socket alone starts the service again; start the socket afterwards, and campaigns has the call once its deliveries have run. The events app keeps the event meanwhile and, after a set number of tries, pauses campaigns' deliveries until an agent resumes them with its tools.

- **See the email 15 minutes before a call**: with a notice of 0, confirm a call for the next hour before a quarter to, or move a call to an hour that starts within 15 minutes, which brings the email at once. A clock of your own (below) saves the wait.

- **Lose or delay an answer**: the stand-in answers at once and can't. Build a `main` of your own, as below for the clock, that hands `cli.Run` an HTTP client which delays or loses Google's answer.

What is in the folder counts at the next request to Google. An email that failed is tried again 2 minutes later, then after twice the wait each time, up to an hour, and a restart changes none of that. Taking an event off the calendar has the same waits, but is also tried at each start. The newest 50 emails are kept, and at most 50 events. An event the scheduler deletes stays as a file with the `status` `cancelled`; when there are 50, a new event takes the place of a cancelled one, and is refused when there is none. `sandbox wipe` removes it all.

No setting shifts the clock. To see midnight, a reminder or an email given up after a day, build a `main` of your own inside the worktree that hands `cli.Run` its own `Now`, run it in place of the sandbox's binary, and never commit it. A clock that is only shifted does with the real `After`; one that runs faster needs an `After` that waits as much less, or the alarm comes too late.

The owner's screen and tools need a caller with the owner's email address, which the sandbox's own token does not have. The app's socket takes the caller from the headers nginx would set, so ask there, `<port>` from `sandbox ls`:

```
curl -s --unix-socket /run/user/$(id -u)/sandbox/<port>/scheduler.sock -H 'X-User-Id: tester' -H 'X-User-Email: mike@michaelgreenly.dev' -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H 'MCP-Protocol-Version: 2025-06-18' -H 'Mcp-Method: tools/call' -H 'Mcp-Name: list_times' -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_times","arguments":{}}}' http://scheduler/mcp
```

`GET http://scheduler/owner` with the first two headers is his screen.

## Google access

The scheduler acts in Google as `mike@michaelgreenly.dev`, the account `SCHEDULER_GOOGLE_ACCOUNT` names, for his calendar and for every email. Nobody signs in for it. It holds the key of a service account, signs a short statement with it saying whom it acts for, and Google gives it a token for an hour (`D06-google`). A password change or an ended sign-in does not touch this.

What makes it work, all outside this repository:

- The Google Cloud project `ikigenba-505917`, with the Calendar API and the Gmail API turned on.
- The service account `scheduler@ikigenba-505917.iam.gserviceaccount.com`, client id `112415778094995617339`. It has no role in the project, and one key.
- Domain-wide delegation: in the Workspace admin console, under Security, Access and data control, API controls, Manage Domain Wide Delegation, that client id is allowed exactly `https://www.googleapis.com/auth/calendar.events.owned` and `https://www.googleapis.com/auth/gmail.send`. A change there usually works within minutes and can take 24 hours.
- The key, the secret `SCHEDULER_GOOGLE_KEY`, in three places and no others: the owner's secret store on his computer, the scheduler's entry in Parameter Store, and its env file on the host. It has no end date.

**The key is the strongest secret here.** Google lets whoever holds it act as anyone in the domain, within the two permissions. It is never printed, logged, committed or put in a report, and a sandbox never gets it.

### When Google refuses

Visitors still see the open hours, ask for one and cancel, since that goes by the scheduler's own records. Confirm needs Google: it says something went wrong, schedules nothing and leaves the time held, so the visitor can press it again. When Gmail gives no answer instead of a refusal, the call is scheduled and the sender has the email. While Calendar refuses, the owner can't open hours, move a call or change its length, but he can close hours and cancel. His screen says which of Calendar and Gmail is refusing, and `list_times` gives the `state` of each in `calendar` and `gmail`, with Google's reason in `refusal`. No call is cancelled.

Emails wait, and each is given up when it has failed for a day (`D16-sender`). The email that asks a visitor to confirm can so arrive after the hold has ended. A call whose visitor was not sent the time and link is marked on his screen and by `link_not_sent`; the owner calls or writes to them. A reminder given up shows only in the trail, as a `mail.finished` with the result `given-up`.

Once the cause is gone, nothing has to be restarted: a waiting email, or an event still to be removed, goes at its next try, which can be up to an hour away. What can stop the access, none of which comes with time alone:

- The key, the service account or the project was deleted or disabled, or Google disabled the key because it found it published. Usually `invalid_grant` or `disabled_client`.
- The delegation was removed, or lacks one of the two permissions. Usually `unauthorized_client` or `access_denied`.
- The Calendar API or the Gmail API was turned off in the project: 403 on a calendar call or on `messages.send`, while the token is still given.
- `mike@` was suspended, or lost Calendar or Gmail.
- The host's clock is wrong by more than a few minutes: `invalid_grant`, with a description that speaks of the token's times.

Each state tells how the last contact went, and is `unknown` before the first of a run. Showing the screen asks Calendar, but only sending an email tests Gmail. So after the cause is gone `gmail` goes on saying `refusing` until the next email goes out, and `working` says no more than that the last contact went well. The trail has each request as a `google.called` with its status, each try at an email as a `mail.finished`, and each change of a state as an `account.changed`.

The state `unavailable` is different: Google did not answer, or answered that it was asked too much. It usually passes by itself.

### Meet links

The two permissions are enough to make a Meet link for each call. When Google gives none, only that call is concerned: its visitor sees that something went wrong, the time stays held for them, Confirm can be pressed again, and the state stays `working`.

What Google was seen to do with links and with events that were deleted, moved or put back is in `D06-google`, with what its documentation says. Two things are not there:

- An edit without `conferenceDataVersion` keeps the event's link.
- Meet's page for someone signed out says that Gemini will analyze the conversation unless the host turns that off. That is a setting of the owner's Google account, not of the scheduler.

### Replacing the key

The new key works before the old one goes, so nothing stops meanwhile.

1. Google's organization policy `iam.managed.disableServiceAccountKeyCreation` blocks making keys. Lift it for the project `ikigenba-505917` alone. That takes the Organization Policy Administrator role.
2. Make a new key for the service account, as JSON, and put the policy back at once.
3. Store it on one line: `jq -c '{client_email, private_key_id, private_key}' <file> | secret set SCHEDULER_GOOGLE_KEY`. Then delete the file.
4. `devctl secrets push <space> scheduler`, then `devctl deploy <space> <the release it runs>`, holding the baton as the root `AGENTS.md`, Releasing, says, until step 5 has passed: only a deploy gives the app its new secrets. A key that is not whole makes the scheduler refuse to start, saying that `SCHEDULER_GOOGLE_KEY` is wrong and never what it holds.
5. Check that `list_times` answers `calendar` with the state `working`; it asks Google itself, with a token that carries both permissions.
6. Delete the old key from the service account. The ids tell them apart: `private_key_id` is the one in use.

### Shutting it off

If the key leaks, delete it from the service account first and replace it after. No new token can then be had with it, but one already given may last up to an hour. To shut off all of the scheduler's access, delete its line under Manage Domain Wide Delegation, or disable the service account; Google does not say whether either ends a token already given. The scheduler keeps running, and a visitor who presses Confirm sees that something went wrong.

## Changing a setting

`D01-layout-and-run-seam` lists the settings. All but the standing Meet link and the Google key are in `etc/manifest.toml`, whose keys and values, but for the words of `description`, a requirement of `D12-on-a-space` fixes: replace that requirement under a new id, build, release and deploy. The standing Meet link is changed in the secret store, then `devctl secrets push <space> scheduler` and a deploy; the key's steps are under Google access. What a change leaves behind:

- **The site's address** (`SCHEDULER_SITE_URL`): its origin must be the `origin` of the manifest's `[pages]` table, in the same requirement. The links in emails already sent keep the old address, so the pages there must stay or forward, and the new ones be live before the release. When the two origins differ, nobody can book there: a browser keeps the answers from the page, or the scheduler refuses every `POST`.
- **The Google account**: change it best when no call is to come. Calls stay scheduled, but their events stay on the old calendar: a move or a new length is refused, and cancelling a call leaves its event there, to be removed by hand. The new account must belong to the same Workspace domain, or the delegation has to be made in its own, and a new domain needs DKIM.
- **The standing Meet link** (`SCHEDULER_MEET_URL`): a call with a link of its own keeps it. For the others, emails already handed over to the sender, sent or still waiting, the entries visitors added to their own calendars and the owner's events keep the old link; the emails handed over after the change and the file of a calendar link opened later show the new one. A move or a new length rewrites such a call's event description without the old link.
- **The hours, the days or the zone** (`SCHEDULER_HOURS`, `SCHEDULER_DAYS`, `SCHEDULER_TIME_ZONE`): hours already open stay open to visitors, but one outside the new hours or days is neither on the owner's screen nor in reach of `close_times`, so close those first. A call there is still in `list_times`.
- **The notice** (`SCHEDULER_NOTICE_DAYS`): holds and calls stay as they are; from the restart on, open hours are shown to visitors and can be booked by the new number of days. 0 lets a visitor book any hour still to come, and a call confirmed less than 24 hours ahead gets its reminder at once, beside the scheduled email, but one confirmed less than 15 minutes ahead doesn't get the email 15 minutes before it.

The two-hour hold, the three weeks, the moments of the reminder and of the email 15 minutes before a call, the steps and the longest length of a call, and the sender's delays and its limit of a day are not settings but rules in the design (`D04-store`, `D05-when`, `D07-calls`, `D16-sender`), and changing one is a design change.
