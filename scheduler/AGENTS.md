# scheduler

An app of the Ikigenba platform: someone who visits the owner's site schedules a video call with him, at `scheduler.<host>`. One Go binary serves on the listening socket it is passed as descriptor 3 (`/run/ikigenba/scheduler.sock` on a host), behind the host's nginx. The owner opens hours on his screen or through an agent; a visitor picks one, gives a name and an email address, and confirms from an email within two hours; the call then goes on the owner's Google Calendar, the visitor gets an email with the link, a reminder the day before and the link once more 15 minutes before the call, and either side can cancel. When the owner moves the event, the call follows it and the visitor is emailed the new time. The visitor is no guest on the owner's event, and Google sends them nothing; the scheduled email has links that add the call to a calendar of their own. Two people never get the same hour, which the database itself enforces.

A visitor can book an open hour only when its date in the owner's zone, Central, is at least `SCHEDULER_NOTICE_DAYS` after today's there. That is 2, so never today or tomorrow in Central time. The rule applies when an hour is picked and when the details are sent; a hold made in time can still be confirmed and corrected after midnight, so that midnight takes nothing from a visitor halfway through. An hour a cancelled or moved call or an ended hold frees comes back under the same rule. A visitor is shown only the hours that can be booked, while the owner's screen and the tools show every hour and its state.

It is unlike the other apps in three ways. Its visitors are strangers with no credential: the manifest sets `guests = true`, and the calls under `/visitor/`, which the pages on the owner's own site make, are theirs, as are the old addresses that forward to those pages. Its owner's screen and tools are for one person, named by a setting, not for every signed-in user. And its pages wear the owner's own site's look, not the suite's style or chrome, so it has no banner, tools page or about screen.

The visitor's pages are on the owner's own site, under `https://michaelgreenly.dev/schedule/`, in that site's repository, and every email to a visitor links there. The scheduler draws none of them. Its old addresses, `/`, `/details`, `/confirm`, `/cancel` and `/video-call.ics`, forward there and stay for good (`D09-pages`), because emails sent by earlier releases link to them.

It calls two siblings, telemetry and campaigns, and outside the suite only Google: the owner's Calendar and Gmail's send, both as his account, through a service account that acts for him (see Google access). It keeps its records in its own SQLite database, `state/scheduler.db` resolved against the working directory and opened through appkit's `db` package; it is the only writer of it. It emits nothing on the bus and accepts nothing from it.

A visitor who opened a tracking link before scheduling brings its code, which the site's page sends with the details and the scheduler keeps with the call. It tells campaigns when such a call is confirmed, moved or cancelled, by the booking's id and times and never who the visitor is, and tries again every two minutes until campaigns answers (`D15-tracking`). `list_times` and `cancel_call` show what the code stands for. Scheduling never waits for campaigns or fails because of it, and nothing a visitor or the owner sees on a page, in an email or on the calendar shows a code.

**A call follows its event.** The owner moves a call by moving its event in Google Calendar; there is no other way. The time the event covers is blocked from the first pass that finds it there, and no other time but the call's old hour, until the move is followed. The move is followed 15 minutes after that pass, so that a slip can be undone: until then the call keeps its old time, and moved back within them it brings nobody an email. Then the event's start is the call's own everywhere, the old hour is free, and the visitor gets the email with the new time and later the email 15 minutes before it, and a reminder when it is not yet the day of the call. An event made longer or shorter changes only what is blocked and sends nothing. The rules are in `D07-calls`; what may surprise:

- A move is followed at the next pass, without the wait, when the old or the new start is at most 15 minutes away. A deleted event cancels its call at the next pass too, always without a wait, so that slip can't be undone.
- A call moved off the hour, or outside the days and hours of the settings, is in `list_times` but not on the owner's screen, which draws whole hours.
- A call moved to the start of another waits until that one is gone. Two calls swapped for each other never settle: move one of them elsewhere first, and wait until it is followed. A hold gives way and ends as taken.
- An event made an all-day one is not followed, though it blocks its day, nor is one moved to a time gone by or after the call's own start.
- The end shown to the visitor, in the emails and the calendar links, is always one hour after the start, whatever the event's length.

The email 15 minutes before a call has a run of its own, every 30 seconds, because the pass that sends the others is too slow for it. It waits for no other email, is tried until the call starts and never after, and goes out twice at most for each start a call is given, when nobody knows whether the first got through. A call confirmed less than 15 minutes ahead gets none: its scheduled email has just brought the link. A move followed less than 15 minutes ahead still brings it. Once it is sent, a scheduled email, one with a new time or a reminder still waiting is dropped. The rules, their reasons and the few cases in which one arrives twice or for a call just cancelled are in `D07-calls`.

**The emails go out with nobody approving each one.** This is the owner's deliberate exception to the rule campaigns states, and it covers the eight emails design names and no other: to the visitor, the one that asks them to confirm, the scheduled one, the one with a new time, the reminder, the one 15 minutes before the call and the one for a call the owner cancelled; and to the owner, his notices of a call scheduled and cancelled. The first two go again to an address that asks for another time. No test or fixture sends an email or writes to a calendar: tests reach a fake Google only. A check by hand with the real Google uses only addresses the owner controls.

**No Meet link ever appears in this repository, which is public, in a log or in a report**: a link lets anyone ask to join the owner's calls. That goes for the standing one, the secret `SCHEDULER_MEET_URL`, and as much for a call's own, which Google makes when the call is confirmed and `bookings.meet_url` keeps. The owner sees a call's own link only as the Join button of its event, never in the event's text or place. `SCHEDULER_MEET_URL` serves only the calls whose `bookings.meet_url` is empty, those made before each call got its own or while that change was undone, so the standing link itself has to keep working until the last of them is over. It can go in a later release after that, once nobody will go back to a release that still requires it. Design, tests and fixtures use made-up ones, such as `https://meet.example.com/abc-defg-hij`.

This sub-project is spec-driven: `specs/design/` defines the contract, and the build run writes the Go source, the tests, `go.mod` and `go.sum`, the migrations under `migrations/` (`0001_scheduler.sql`, `0002_drop_accounts.sql`, `0003_own_email.sql`, `0004_time_taken.sql`, `0005_fix.sql`, `0006_meet_link.sql`, `0007_tracking.sql`, `0008_starting_email.sql` and `0009_moved_at.sql`; the first eight have run on the owner's space and are frozen, and the ninth is new: it adds when a move was first found, whether the call has followed one, which hold a correction replaced, whether the scheduler took an event off itself and whether Gmail refused a waiting email, marks the scheduled emails already refused, and makes two triggers: `bookings_moved` empties the time a move was first found whenever `bookings.moved` changes, and `bookings_not_sent` marks a scheduled email refused when an earlier release marks only its booking), which the root package embeds, and everything under `etc/` (`etc/manifest.toml` and the nginx fragment `etc/nginx.conf`). It never writes `assets/`, `share/`, this `AGENTS.md`, the `Makefile` or `.golangci.yml`. `state/` is where a running scheduler keeps `scheduler.db`; it is created at run time and never committed. There are no stories. See the `spec` and `build-spec` skills. Everything below is what the build run computes the gap and runs the gates against; it is written outside the run and read-only to it.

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

**Google is faked, never called.** No test reaches Google. A test hands `cli.Process.HTTP`, or `google.Config.HTTP`, a client whose transport answers every request as a fake Google does: a calendar that keeps the events inserted, answers 409 to an id it has and 404 to one it has not, makes a conference when an insert or a patch asks for one, with a different link for each event and request id, answers a patch, and answers a get with the event as it is; one the owner or the scheduler deleted stays, with the status `cancelled`, its id still answers 409, and a patch that sets the status `confirmed` restores it with the link it had; a Gmail that keeps each message sent; and a token endpoint that checks the signed statement and gives a token, or refuses. The fake records every request it receives, so a test proves a call, or its absence, by them, and a sent email by reading the message. It can be told to fail, to lose an answer after acting, to fail before a request has left, as a refused connection or one still being made does, to hold one until the test lets it go, or to leave a conference pending, have it fail or make none.

**The real transport is replaced, never used.** The test that proves which Google a run without `HTTP` reaches puts its own transport in place of `http.DefaultTransport` and restores it when it ends. No other test leaves `cli.Process.HTTP` nil in a run that serves without `IKIGENBA_SANDBOX`.

**A connection is real where the connection is what counts.** Whether a message may have gone out (`D06-google`) can be proved with `google.Config.HTTP` over a server the test holds on loopback, HTTP/2 among them, with a transport that leads Google's addresses there. It still reaches nothing outside.

**The key is made by the test.** A test that needs a service account's key makes an RSA key when it runs, from the real random source, which is the one use of it: nothing a test asserts depends on its value. No key is written in this repository, a made-up one no more than a real one. Its account and addresses are made up.

**campaigns is faked by its socket.** Where a test needs campaigns, its services file has a `campaigns` entry whose Unix socket the test holds in a temporary directory. The fake records each request and answers as the test says: that it knows a code or doesn't, with a failure, with something that is no answer, or not at all until the test lets it go. No request carries anything a visitor typed, which the record proves.

**connections is only watched.** Where a test proves that scheduler asks connections for nothing, its services file has a `connections` entry whose socket records what reaches it.

**Two at once is proved with two at once.** A test of two people wanting one hour, or two presses of Confirm, runs the calls in goroutines it starts together and asserts what is left, with `-race`.

**The run seam carries the process.** scheduler binds nothing itself; it serves on the listener it is passed. Arguments, environment lookup and removal, the pid, the inherited listener, the output streams, the clock, the pause between delivery attempts, the timer of the background pass, of the runs that send the email 15 minutes before a call, of the wait for a call's Meet link, of Confirm's wait for Gmail's answer and of the wait for an answer of campaigns', the HTTP client for Google, the random source and the working directory come in through the run seam design declares (`cli.Run` with `cli.Process`), and tests inject them. A `Run`-level test sets the version string to one of its own and `Dir` to a temporary directory of its own, so the database lands there and never in the checkout. A test never reads or changes the real environment, clock, or randomness, and never leaves the inherited-listener step unset, since that would take the test process's real descriptor 3. The one exception is the working directory: a test that proves what an empty `Dir`, or the root package's `Assets`, `Etc` or `Migrations` does whatever the working directory is may `t.Chdir` into a temporary directory of its own, and such a test does not call `t.Parallel`. A test learns that the server is ready the way systemd does: it binds a Unix datagram socket in a short temporary directory (`os.MkdirTemp("", ...)`, since a Unix socket path is limited to 108 bytes and `t.TempDir()` can exceed it), names it in `NOTIFY_SOCKET`, and waits for `READY=1` with a deadline that fails the test. A test waits on the clock in one place only, because there the deadline is the behavior: a drain test, which keeps that wait to a few seconds. The gates run offline as an ordinary user, with no systemd.

**The state is an isolated directory.** Each test gives scheduler a working directory inside a test-owned temporary directory, so the database is the test's own. A test that needs a store opens its own database with appkit's `db.Open` at a path in its own temporary directory, with the root package's `Migrations()` and a clock it controls, closes the handle when it ends, and builds the store over that handle with `store.New`. The one test that proves the records outlive a change of schema first opens its database with a file system of its own holding only the earlier migrations. Tests may create filesystem fixtures inside that temporary tree (a regular file named `state`, a file at `state/scheduler.db` that is not a database, a database a test's own `db.Open` made and then changed through `DB.Write`, hours and bookings a test's own store recorded); nothing touches `/var/opt/ikigenba/scheduler`, the checkout's `state/` or a shared file. A database failure is provoked with `SetFailing(true)` on the handle the store the test handed the server or handler was built over, by closing that handle or, where `SetFailing` cannot produce the case, with an SQL trigger the test makes in its own database, never by corrupting the file or removing permissions. Tests prove scheduler's use of the database, its store and its wiring, never SQLite's own guarantees (atomicity, durability, locking) and never appkit's `db` contract (opening, migrations, transactions, `db status`), which appkit's own tests prove; they prove what a store holds by reopening its path, never by reading tables.

**Time is driven, not waited out.** Every time scheduler keeps or compares comes from the injected `Now`: a test advances the clock it handed in to end a hold, bring a reminder due or age a count, and fires the timer it handed in as `After` to run a pass or a round of the email 15 minutes before a call (`D07-calls`). The wait for a call's Meet link uses `After` too, and a test's delivers that one at once; so does the wait for an answer of campaigns', which a test ends by delivering it, and Confirm's wait for Gmail's answer, which a test delivers only to have it run out, since the email then counts as one whose fate is unknown. Where one `After` serves several, it tells them apart by the duration. A test that sleeps is a bug. A test waits for something it started to finish (an email reaching the fake, an event reaching a capture) with a deadline that fails the test. A test of zones and daylight saving names its dates and zones; none depends on the machine's zone.

**Events come from the test's own sink.** Where a test observes the events scheduler records, it hands scheduler's writer appkit's `telemetry.Capture`, or a services file whose `telemetry` entry names a Unix socket the test holds. Every test builds its own database; no test depends on state another test made or on the order the tests run in.

**Environment variables, set by the test.** appkit's constructors read `IKIGENBA_SERVICES` (`services.Variable`) from the process environment; it is the one environment read scheduler cannot route through the run seam, and in the binary only `main` makes it. A test that reaches such a read, directly or through a scheduler constructor, first sets that variable with `testing.T.Setenv` to a services file it wrote or to the empty string, so the developer's environment never decides a result. It is the only variable an in-process test sets for scheduler's own code; `DRAIN_SECONDS` reaches `Run` through the `LookupEnv` the test gives it. The exec'ing test also sets `IKIGENBA_COMMIT` and `IKIGENBA_RELEASE` with `testing.T.Setenv`, so it may call appkit's `version.Read()` and the identity's `String()` under the same two values it composes into the child's environment; the commit it sets is longer than seven characters, so a `main` that skipped shortening would fail. Any test that sets a variable with `testing.T.Setenv` does not call `t.Parallel`.

**Process-wide state is not shared.** A test that changes process-wide state, such as the standard `log` package's output, restores it when it ends and does not call `t.Parallel`, so no other test's line lands in its buffer.

**Identity comes from headers the test sets.** appkit's `identity.Require` wraps `/mcp` and `identity.Optional` the pages; the calls under `/visitor/` take no identity. A test sets the identity headers to be the owner or another signed-in user, or omits `X-User-Id` to be a guest. It sets `Host`, `X-Forwarded-Proto` and `X-Real-IP` the way nginx does, and `Origin` the way a browser does on the owner's forms and on the visitor's calls. What appkit's middleware and writer do is appkit's contract; scheduler's tests prove only that its handlers are wired to them, by use.

**MCP through appkit's client.** A test drives `/mcp` the way a client would: it serves the handler it built on loopback or a Unix socket and calls it with appkit's `mcp.Client`, passing the caller whose identity headers the client forwards. Raw HTTP to `/mcp` is for what the client cannot send (a missing identity header, `server/discover`), never a substitute for the client. Assertions are on the `mcp.Result` and `mcp.ToolInfo` the client returns. scheduler's tests never re-prove appkit's transport.

**Pages are raw HTTP.** A test drives every page as a browser would: raw HTTP requests on the handler it built, served with `httptest` or on a Unix socket, and never follows a redirect. It drives the visitor's calls (`D14-visitor-calls`) the same way: raw requests with a JSON body, `Origin` set as a browser on the owner's site sets it, or left out, and compares the decoded JSON, never its bytes. The gates have no browser, so a test asserts what a response carries and never what a page of the site would do with it.

**No test reads the checkout.** A test opens no file of this directory — no `.go` file, not `go.mod` or `go.sum`, nothing under `etc/`, `share/` or `assets/` — and never parses or inspects source. It proves what the design declares by using it. Handing `cmd/scheduler` to `go build` is not the test reading it.

**One exec'ing test of the binary, and only one.** No test starts a process: tests under `internal/` never start scheduler. The wiring in `cmd/scheduler` can be proved no other way, so exactly one test that execs the binary is admissible, and it lives in `cmd/scheduler`. It builds the binary into a temporary directory and runs it with `--version`, with `manifest`, with `bogus`, and bare with no socket passed in. For the serve case it stands in for systemd: it makes a Unix socket in a short temporary directory, passes it as `exec.Cmd.ExtraFiles[0]` (descriptor 3 in the child), and starts the child through `/bin/sh -c 'LISTEN_PID=$$ LISTEN_FDS=1 exec "$0"' <binary>`, because `LISTEN_PID` must be the child's own pid and `exec` keeps the shell's. The child runs in a test-owned temporary working directory, where it creates `state/scheduler.db`. A child that serves always has `IKIGENBA_SANDBOX` in its environment, so its Google is the stand-in (`D13-sandbox`) and it reaches none. Its environment is one the test composes, never the developer's, with non-empty `IKIGENBA_COMMIT` and `IKIGENBA_RELEASE`; the test computes the release and commit it expects with `version.Read()` and the display string with its `String()` after setting the same two values with `t.Setenv`, so no test spells a version. Separately it runs `--version` with neither variable in the child's environment and expects exactly one empty line. The test waits for `READY=1`, calls `list_times` over the socket, then stops the child with `SIGTERM`, and in a second run with `SIGINT`, asserting what design states. The binary's `--version` output and `service.started` both carry that display string. Any other test that builds, execs, waits on, or signals a process is a bug.

## Live tests

There are none. Google's paths, parameters, statuses and scopes are the ones its published documentation and discovery documents state, and the unit tests stand in for it with a fake. What only real accounts can show is checked by hand on a space, with addresses the owner controls, before visitors are sent to scheduler and again after a change to what it concerns. The scheduler got its service account after the checks of 2026-12-26, and with it mail from the owner's own account; a result that this puts in doubt is marked to be repeated. The checks of 2026-12-27 were made on release-124, whose pages and emails had other words; a result given here still holds, and what the new pages and emails need is marked to be checked again. All of them were made before the visitor's pages moved to the owner's site and the emails linked there.

- Someone signed out of Google opens the Meet link on a phone and on a computer, asks to join and is let in. The emails tell visitors to do just that, so visitors are not sent to scheduler while it fails. On 2026-12-26 it worked from a private window on a computer. A phone was among the owner's steps on 2026-12-27; he reported no fault, but not that he tried it.
- The first email arrives in the inbox of an address outside the owner's domain, says two hours, and its link opens the page with the Confirm button and schedules nothing by itself. Passed on 2026-12-27 on release-125; the owner went through the visitor's steps from an address outside his domain and found everything good.
- The scheduled email arrives as soon as a call is confirmed, in the inbox of an address outside the owner's domain, and in Gmail it shows no Yes, No or Maybe. Passed on 2026-12-27, by the owner. Google sends the visitor nothing, at booking or at cancelling: passed on 2026-12-27.
- Each calendar link in it adds the right hour, for a visitor in a zone other than Central too, and none asks the visitor to accept: Google's, Outlook's with a personal and with a work account, and the Apple file on an iPhone and on a Mac. On 2026-12-27 the Google and Outlook links and the Apple file, decoded, held the right hour, with the entry's new words. The owner had the links among his steps that day and reported no fault, but not which calendars he opened.
- Every email comes from the owner's account, and a reply to it goes to the owner alone. On 2026-12-27 the scheduled email came from his account with a `Reply-To` of him alone; the others are to be tested.
- The emails reach the inbox, not the spam folder, and a received one's headers show a DKIM signature that passes for the domain they come from. The owner's notices, which he now sends to himself, show up in his inbox. On 2026-12-27 SPF, DKIM and DMARC passed at an address outside the domain. The inbox is to be repeated: on 2026-12-26 it passed, but from another account and only to an address of the same domain.
- An event the owner adds to his calendar takes an open hour away and its removal gives the hour back; deleting a call's event cancels the call and the visitor is told. Passed on 2026-12-27. The email that tells the visitor is to be seen again with its new words.
- The reminder arrives a day before the call with the right time in the visitor's zone, and a hold nobody confirms frees its hour after two hours. On 2026-12-27, with the limits lifted, the reminder came within a minute of confirming a call for the next day, its time and words right. With the real limits it went out once on 2026-12-29, a minute after the day-before mark, with the right day, hour and zone, and arrived at an address outside the owner's domain. A hold left unconfirmed freed its hour after two hours that same day.
- A call is requested, confirmed and put on the calendar with no guests, its event showing the visitor's details, the longest note among them, all through the service account. That the event has no guests passed on 2026-12-27; the longest note is to be tested.
- A call scheduled before the scheduler sent its own scheduled email has the visitor as a guest; cancelling one still works, and Google tells the guest. Passed on 2026-12-27; none is left.
- The owner cancels a call on his screen. Not tested live; the visitor's link, `cancel_call` and deleting the event passed on 2026-12-27. The page the visitor's link opens, and Cancel on the confirm page, which gives the time up at once, passed on 2026-12-27 on release-125.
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
- A hold whose event an earlier release made, with the standing link in its text and place, is confirmed with a link of its own, and the event loses the standing one from both. To be tested.
- A call scheduled before keeps the standing link on its event. Passed on 2026-12-29: the event of a call still to come was the same after the deploy of release-130 as before it.
- A call's event the owner moves keeps its link. Passed on 2026-12-31 on release-138: the join link in the email with the new time was the event's own. A meeting joined from a moved event is to be tested.
- Someone signed out of Google who opens a call's own link reaches the page that offers to ask to join. On 2026-12-29 it did on a computer, with the link of a test event made with the scheduler's access before any release made one, while a made-up link did not. A call's own did too, on a computer, the same day on release-130. No phone has been tried.
- The owner books a call, joins it from the Join button of its event in his calendar, and lets in someone signed out of Google. On 2026-12-30 he held a test call, joined from his phone as the host and from another laptop as the guest, and reported that it worked; he did not say whether the guest was signed out, or that he used the Join button.

Since a call keeps the tracking link it came from, with a test id of campaigns' and an address the owner controls:

- A call scheduled from a browser that opened the id's link shows against the id once confirmed, and as cancelled once cancelled, and `list_times` names the id. Passed on 2026-12-30 on release-133, a correction of the details before confirming included.
- A call scheduled without a code goes as before, and campaigns hears nothing of it. Passed on 2026-12-30 on release-133.
- A call whose event the owner moves, and moves back, shows the right start against the id each time. To be tested live; on 2026-12-31 it was seen in a sandbox only, with campaigns' answer to the first move lost.

Since the visitor gets an email 15 minutes before a call, with a call at an address the owner controls, for a later hour of the same day with the notice lifted, confirmed more than 15 minutes ahead and cancelled before it starts:

- The email arrives about 15 minutes before the start, with the right time and zone, and its links to join and to cancel are the call's own. Passed on 2026-12-30 on release-134, at an address of the owner's domain: one email, 17 seconds after the 15-minute mark, in the visitor's zone, Eastern, its Meet link that of the scheduled email and of the event, and its cancel link cancelled the call on the site. Only the notice was lifted, and it was restored as soon as the call was confirmed, which the call outlived because its hour was within the real days and hours.

Since a call follows its event, with a call at an address the owner controls:

- Its event is moved to another open hour: that hour can no longer be booked within two minutes, and once the 15 minutes are over the email with the new time arrives, the old hour can be booked again, and the cancel link shows the new time. The owner gets no email. Passed on 2026-12-31 on release-138: the new hour was blocked within a minute, and the email came 16 minutes after the move, its subject, heading and links right. The visitor's cancel then removed the event and freed the hours. The reminder and the email 15 minutes before, after a move, are to be tested live; in a sandbox that day both followed the new time, also when those for the old one had gone out, and a move undone in time sent nothing.
- Its event is made longer: the added time can no longer be booked, and nobody gets an email. Passed on 2026-12-31 on release-138: made an hour longer, it blocked that hour, and nothing was sent in the 19 minutes it was watched.
- Gmail clearly refuses the scheduled email at Confirm: the page says something went wrong, no call is scheduled and no event is left on the calendar, and pressing again once Gmail takes the email schedules the call with one event and one link. Seen in a sandbox on 2026-12-31, which shows it at will (below); still to be tested live, where it takes a real refusal. Nor has anybody opened a meeting from the link of an event restored so.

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

2. Test. A call for an hour tomorrow, in the visitor's zone, that is less than 24 hours away gets its reminder at the next pass, within two minutes of the scheduled email, so the reminder can be checked the same day. A call for today gets no reminder, but does get the email 15 minutes before it when it was confirmed at least that long ahead.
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

scheduler ships in the suite release: `devctl build <sha|tag>` builds it with every other app, its part of the release holding `bin/scheduler`, `etc/` and `share/icon.svg`, and `devctl deploy <space> <sha|tag>` deploys that release. Its two secrets, `SCHEDULER_MEET_URL` and `SCHEDULER_GOOGLE_KEY`, are put in the developer's secret store and pushed with `devctl secrets push <space> scheduler` before the first deploy that needs them, which is otherwise refused. Of its services file it uses auth, campaigns and telemetry, and runs without campaigns, whose calls then wait to be told; the emails' links are built on `SCHEDULER_SITE_URL`. It reaches Google outbound. The host's backup archives `state/` whole, so `scheduler.db` is taken with it; it holds the visitors' names, addresses, phone numbers, notes and links. nginx's access log on the host holds the address of every request, its query included, and so the secrets in the scheduler's old addresses and in those of the calendar files that were opened. The secret in a link to the owner's site is after its `#` and reaches no log.

**Never go back past the release that brings `bookings.meet_url`** (`0006_meet_link.sql`) while a call with a link of its own, or a hold whose event has one, is still to come. An older release runs on the database as it is, but does not know the column and sends every call the standing link, so that visitor would get another link than the one on the owner's calendar. This holds for every release below, whatever else it needs.

**Before undoing the release that brings `0009_moved_at.sql`**, let the waiting emails with a new time go out: the one before does not know their kind and drops them, so a visitor would not be told that way that the call has moved. The trail shows each one sent as a `mail.finished` of the kind `moved`. If one can't go out, tell that visitor yourself. Nothing else is needed: that release runs on the database as it is, and a call that has followed its event keeps its new time. While it runs, no call follows its event:

- A move it finds itself brings the owner its email asking him to move the event back or cancel the call, and the visitor nothing; release-123 and earlier don't notice a move at all. A move found but not yet followed when the release was undone brings nobody an email.
- The event of a call to come blocks nothing but the call's own hour, so visitors can book the other time a moved or lengthened one covers.
- Confirm schedules the call even when Gmail refuses its email. A hold whose Confirm failed so before, its event taken off again, reads as taken at the next one, and its visitor has to pick a time again. A release that makes no link for each call schedules it instead without an event, and its next pass cancels the call as if the owner had deleted it, telling the visitor.

Once a later release runs again, it drops an email to the owner about a move that still waits, and follows a move that still stands: 15 minutes after its first pass finds it, or, when it was already found before the release was undone and `bookings.moved` has not changed since, 15 minutes after that. The triggers of `0009_moved_at.sql` stay in the database and work while the earlier release runs. `bookings_moved` empties `bookings.moved_at` whenever that release notes, changes or ends a move, so no move is followed on the time of another. `bookings_not_sent` marks a scheduled email Gmail refuses meanwhile, so that it doesn't hold the reminder back, but not while another email of that call is marked refused already: then it does, until it is sent or dropped, or marked at a later refusal. All this holds for every release further back.

**Undoing the release that brings `0008_starting_email.sql`** needs nothing: the one before runs on the database as it is, and every scheduled call and its reminder the day before go on as they were. Only the email 15 minutes before a call stops. Once a later release runs again, each call still to come gets it, one that starts within 15 minutes at once, unless it was sent already. The same holds for every release further back.

**Undoing the release that brings `0007_tracking.sql`** needs nothing: the one before runs on the database as it is and ignores the code the site's page sends. A hold it makes, a corrected one among them, has no code, so its call is never counted against a tracking link. A call that already had one keeps it, and what became of it meanwhile is told once a later release runs, a confirmation or a cancellation made meanwhile with a time that is only near. The same holds for every release further back, but a call cancelled by release-123 or an earlier one goes on counting in campaigns as scheduled.

**Undoing the release that first makes a link for each call** goes to the one before it and no further. That one runs on the database as it is, reads a call's own link and makes none, so every call already scheduled keeps its link, and the calls it schedules itself get the standing link, which they keep once the later release runs again. One case is to be looked at afterwards: a hold whose event the later release put on the calendar but Google gave no link. The earlier release schedules it with the standing link, which the owner's event then does not show.

**Going back to release-128**, the last without that column, needs nothing more than that. Its notice is 48 hours, not days, under the name `SCHEDULER_NOTICE_HOURS`, which lifting the notice for a test then has to use. It sends the site the hours that can't be booked too, without an `id`, and the site's pages leave them out.

**Going back to release-127**, the last that drew visitor pages, needs nothing more than that: it has the calls under `/visitor/`, runs on the database as it is, and its emails link to the site as this one's do. No link that was sent breaks, and a hold is corrected there as here.

**Going back to release-126**, the one before the emails linked to the owner's site, needs nothing more than that either, as long as that release has the calls under `/visitor/`: the site's pages go on working, so every link already sent does. An email still waiting goes out with that release's links, which work there and are forwarded later. A browser keeps no forward.

**Before going back to release-123 or earlier**, let the waiting emails go out, and do what going back to release-125 asks. Those releases do not know the visitor's "scheduled" email and drop any still waiting, so a visitor whose call was confirmed while Gmail refused would get no link, and nothing would show it. They have no calendar file either, so the Apple links already sent show the not-found page while one of them runs.

**Going back to release-125** needs one thing first, since that release has none of the calls under `/visitor/` that the site's pages make: pages that forward are published there again. The old one at `schedule/`, which goes to the scheduler's `/`, is enough to book a call. The emails sent since link to `schedule/confirm/`, `schedule/cancel/` and `schedule/calendar/`, so each of those must forward too, to `/confirm`, `/cancel` and `/video-call.ics`, with the `k` after its `#` as the query `?k=`; without them those links are dead while that release runs. It runs on the database as it is, and the links in emails that release or an earlier one sent work. It does not know the secret a browser was given to correct a hold, so for the two hours such a hold lasts "fix your address" and Back lead to the calendar instead of the filled-in form; the email and its link are not touched. A hold it makes has no such secret, so once a release after release-127 runs again that hold can't be corrected, only confirmed or cancelled by its email; release-126 and release-127 still correct it by its link. Before a later release runs again, publish the site's own pages: forwarding ones and the scheduler's old addresses would send a browser back and forth without end. All this holds for every earlier release too.

**Going back to release-124** needs nothing more than that. It runs on the database as it is and sends every email still waiting, with its own words; a scheduled email waiting to be sent again goes out as its email for an address that already has a time. The links in emails already sent keep working, those to the site by the pages that forward, but show that release's pages: a time that was taken before it was confirmed reads as cancelled, and a call that has started as not found.

Before the first deploy the Google side is set up (see Google access). DKIM signing is on for the domain of the owner's account, in the Workspace admin console, with its key in the domain's DNS; without it the emails are likelier to be taken for spam. Then the owner opens his first hours; nothing is open until he does. Nothing opens hours by itself later either, and the site tells a visitor who finds none that new times open next week, which is true only if he opens some.

Visitors are given `michaelgreenly.dev/schedule`. A release whose emails link to pages there is deployed only once those pages are live and work with the release that is running.

## In a sandbox

A sandbox's scheduler has a stand-in Google (`D13-sandbox`) and never the real key. `sandbox up` reads its key from the entry `SCHEDULER_LOCALHOST_GOOGLE_KEY`, not `SCHEDULER_GOOGLE_KEY`. When `up` says that entry is missing, make a throwaway key; the real one never goes there:

```
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 2>/dev/null | jq -Rsc '{client_email: "scheduler@stand-in.example.com", private_key_id: "stand-in", private_key: .}' | secret set SCHEDULER_LOCALHOST_GOOGLE_KEY
```

The stand-in is the folder `~/.local/state/ikigenba/sandbox/<name>/apps/scheduler/state/sandbox-google`, `<name>` from `sandbox ls`. The scheduler makes it at its first pass, just after its start. In that folder:

- **Read an email**, for the links in it; the highest number is the newest. They lead to the real site, `https://michaelgreenly.dev/schedule/`, as `/` and the scheduler's other old addresses do in a sandbox too, and its pages ask the real scheduler, which does not know the link. So open them only in a browser that takes both names for this machine, as the site's own `AGENTS.md` says, or make the call under `/visitor/` (`D14-visitor-calls`) with the secret, the link's `k`:

  ```
  python3 -c 'import email, email.policy, sys; print(email.message_from_binary_file(sys.stdin.buffer, policy=email.policy.default).get_body(("plain",)).get_content())' < mails/000001.eml
  ```

- **Make a conflict**: write a file into `events/`, its name any id and `.json`:

  ```
  echo '{"start": {"dateTime": "2027-01-07T16:00:00Z"}, "end": {"dateTime": "2027-01-07T17:00:00Z"}}' > events/conflict1.json
  ```

- **Delete a call's event as the owner would**: remove its file from `events/`, or give it the `status` `cancelled`, as Google keeps a deleted one. The file's name is the booking's id, which `list_times` gives.
- **Move a call's event as the owner would**: give its file another start. The next pass blocks the new time, and the first one at least 15 minutes later emails the visitor, or the next pass does when either start is at most 15 minutes away. Moved back before that, it sends nothing. A clock of your own (below) saves the wait. With another end alone the event only gets longer or shorter, which sends nothing:

  ```
  jq '.start.dateTime = "2027-01-07T18:00:00Z" | .end.dateTime = "2027-01-07T19:00:00Z"' events/<id>.json > moved.json && mv moved.json events/<id>.json
  ```

- **Have Google give no Meet link**: put one word in the file `meet`. `pending` leaves the link in the making, `failed` has Google fail to make it, and `none` has it ignore that one was asked for. Confirm then says something went wrong, after a few seconds under `pending`, and the time stays held. After `rm meet` Confirm works, with one event and one link:

  ```
  echo pending > meet
  ```

- **Make the event an earlier release would have made for a hold**: before Confirm is pressed, write it under the held booking's id, with the hold's own hour and a made-up standing link. Confirm then gives it a link of its own and takes the standing one out of its text and place:

  ```
  echo '{"start": {"dateTime": "2027-01-07T16:00:00Z"}, "end": {"dateTime": "2027-01-07T17:00:00Z"}, "location": "https://meet.example.com/abc-defg-hij", "description": "Join: https://meet.example.com/abc-defg-hij"}' > events/<id>.json
  ```

- **Delete a hold's event as the owner would, before a second Confirm**: press Confirm once with `failed` in `meet`, which leaves the event without a link, then mark the event cancelled, as Google keeps a deleted one. The next Confirm says the time is taken. An event the scheduler took off itself, because Gmail refused the email of a Confirm, is `cancelled` too, but the next Confirm restores it. Removing the file instead lets the event be inserted again, which Google does not:

  ```
  jq '.status = "cancelled"' events/<id>.json > gone.json && mv gone.json events/<id>.json
  ```

- **Have Google refuse**: `echo token > refuse`, or `calendar`, `gmail` or `outage`, or several words. An email address there, `echo dana@example.com > refuse`, has Gmail refuse for good the messages to it and no other. Written after the confirmation has arrived and before Confirm is pressed, it makes Confirm say something went wrong, as `gmail` does: the time stays held, the event is left `cancelled`, and after `rm refuse` Confirm restores it with its link and schedules the call. Written once the call is scheduled and before a move is followed, it leaves the call marked as one whose email was not sent. `rm refuse` ends it.

- **Have a call come from a tracking link**: campaigns is the sandbox's own and no stand-in. Make a tracking id with its tools, send its code as `tracking` in the `POST` to `/visitor/hold`, and confirm; its tools then show the call. To see that everything goes on without campaigns, stop `sandbox-<name>-campaigns.socket` and `sandbox-<name>-campaigns.service` together first, since the socket alone starts the service again; start the socket afterwards, and the call is told once, within two minutes.

- **See the email 15 minutes before a call**: it is looked for every 30 seconds and goes out from 15 minutes before the start on, so it can be had once an hour: with a notice of 0, a call for the next hour, confirmed before a quarter to. `outage`, `gmail` or `token` in `refuse` holds it back, and once `refuse` is gone it is sent within 30 seconds, or not at all when the call has started. A clock of your own (below) saves the wait. The stand-in answers at once and can't lose an answer. To see either, at Confirm too, build a `main` of your own, as below for midnight, that hands `cli.Run` an HTTP client which delays or loses Gmail's answer. On 2026-12-30 a scheduler stopped in the middle of a send sent the email once, and one that got no answer twice stopped after two emails. On 2026-12-31 a Confirm whose answer from Gmail was lost scheduled the call and left the email to be tried again. What happens when the store fails to record what became of it is proved in the unit tests only.

A change to the calendar or to `refuse` shows after the next pass, within two minutes, or at once in what asks Google itself, such as a request for a time or Confirm. `meet` counts at once, also in a Confirm that is still waiting for its link. `gmail` alone shows only once an email is due, so ask for a time or press Confirm after writing it. The email 15 minutes before a call is tried again every 30 seconds. The newest 50 emails are kept, and at most 50 events. An event the scheduler deletes stays as a file with the `status` `cancelled`; when there are 50, a new event takes the place of a cancelled one, and is refused when there is none. `sandbox wipe` removes it all.

No setting shifts the clock. To see midnight, build a `main` of your own inside the worktree that hands `cli.Run` a shifted `Now`, run it in place of the sandbox's binary, and never commit it. On 2026-12-29 the notice was seen so just before and after midnight Central, for visitors in Chicago, Tokyo and Auckland: the day fell away for all three at once, a time picked before and sent after was refused, and holds made before were confirmed and corrected after.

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

Visitors see that something went wrong, in place of the calendar and the form and when they send their details or confirm; opening an email's link and cancelling still work. The owner's screen says Google is refusing the scheduler, and `list_times` gives the state and Google's reason in `google`. No call is cancelled, and emails wait. Only the scheduled email of a Confirm does not: when Gmail clearly refuses it, Confirm fails, the event is taken off again, and the time stays held, so the visitor can press Confirm again. When Gmail gives no answer, the call is scheduled and the email waits. The one 15 minutes before a call is tried all the same, every 30 seconds until the call starts. Once the cause is gone, the next pass, within two minutes, carries on by itself; nothing is restarted. What can stop it, none of which comes with time alone:

- The key, the service account or the project was deleted or disabled, or Google disabled the key because it found it published. Usually `invalid_grant` or `disabled_client`.
- The delegation was removed, or lacks one of the two permissions. Usually `unauthorized_client` or `access_denied`.
- The Calendar API or the Gmail API was turned off in the project: 403 on a calendar call or on `messages.send`, while the token is still given.
- `mike@` was suspended, or lost Calendar or Gmail.
- The host's clock is wrong by more than a few minutes: `invalid_grant`, with a description that speaks of the token's times.

The state `working` does not prove that Gmail works. Only sending an email shows that Gmail refuses, so when the refused email is no longer wanted, as when its hold ends or, for the email 15 minutes before a call, the call starts, the state goes back to `working` until the next email is refused. After a Confirm that Gmail refused it does so within two passes when no other email is due, because that Confirm leaves none waiting. The trail keeps each refusal as a `google.called` with the operation `messages.send` and the status, and each attempt at an email 15 minutes before a call as a `mail.finished` of the kind `starting`, its result `sent`, `failed` or `unknown`.

The state `unavailable` is different: Google did not answer, or answered that it was asked too much. It usually passes by itself.

### Meet links

The two permissions are enough to make a Meet link for each call. When Google gives none, only that call is concerned: its visitor sees that something went wrong, the time stays held for them, Confirm can be pressed again, and the state stays `working`.

Seen with real events on 2026-12-29:

- A patch repeated once with the same request id keeps the event's link; a second repeat does not (below). One with a new request id replaces it, so an event that has a link is never asked for another.
- An edit without `conferenceDataVersion` keeps the link, and so does moving the event.
- The `createRequest` can be missing from an event that has its link, so the link itself is what counts.
- A patch that asks for a link and sets `location` to null does both, and repeated once it keeps the link.
- A deleted event can still be read, with the status `cancelled` and its old link.
- Meet's page for someone signed out says that Gemini will analyze the conversation unless the host turns that off. That is a setting of the owner's Google account, not of the scheduler.

Seen with real events on 2026-12-31:

- Repeating a request id is safe once only: the second repeat makes another link.
- A deleted event is restored by a patch with `sendUpdates=none`, the status `confirmed`, the texts, the start and the end, without `conferenceDataVersion`. It keeps its Meet link. Repeating the patch, or deleting and restoring the event again, works too.
- The same patch with `"date": null` in the start and the end, which is what the scheduler sends, works for an event with times and for one made an all-day one, which gets its times back. Both keep their link.
- An all-day event is listed as taking its day.
- A restored event without a link gets one when asked under a new request id.
- Not seen: a meeting opened from the link of a restored event.

From Google's documentation, read on 2026-12-29, and not from a test of ours:

- An insert or a patch without `conferenceDataVersion=1` ignores what it says of a conference.
- A conference may be made only after the answer: its status is pending, then success or failure. A request with the id of the one before it is ignored, which our test found true of the first repeat only, so after a failure a new id is needed.
- A patch leaves a field it does not name as it is.
- The id of a deleted event still answers 409.

### Replacing the key

The new key works before the old one goes, so nothing stops meanwhile.

1. Google's organization policy `iam.managed.disableServiceAccountKeyCreation` blocks making keys. Lift it for the project `ikigenba-505917` alone. That takes the Organization Policy Administrator role.
2. Make a new key for the service account, as JSON, and put the policy back at once.
3. Store it on one line: `jq -c '{client_email, private_key_id, private_key}' <file> | secret set SCHEDULER_GOOGLE_KEY`. Then delete the file.
4. `devctl secrets push <space> scheduler`, then `devctl deploy <space> <the release it runs>`: only a deploy gives the app its new secrets. A key that is not whole makes the scheduler refuse to start, saying that `SCHEDULER_GOOGLE_KEY` is wrong and never what it holds.
5. Check that `list_times` answers `google` with the state `working`.
6. Delete the old key from the service account. The ids tell them apart: `private_key_id` is the one in use.

### Shutting it off

If the key leaks, delete it from the service account first and replace it after. No new token can then be had with it, but one already given may last up to an hour. To shut off all of the scheduler's access, delete its line under Manage Domain Wide Delegation, or disable the service account; Google does not say whether either ends a token already given. The scheduler keeps running, and visitors see that something went wrong.

## Changing a setting

`D01-layout-and-run-seam` lists the settings. All but the standing Meet link and the Google key are in `etc/manifest.toml`, whose keys and values, but for the words of `description`, a requirement of `D12-on-a-space` fixes: replace that requirement under a new id, build, release and deploy. The standing Meet link is changed in the secret store, then `devctl secrets push <space> scheduler` and a deploy; the key's steps are under Google access. What a change leaves behind:

- **The site's address** (`SCHEDULER_SITE_URL`): its origin must be the `origin` of the manifest's `[pages]` table, in the same requirement. The links in emails already sent keep the old address, so the pages there must stay or forward, and the new ones be live before the release. When the two origins differ, nobody can book there: a browser keeps the answers from the page, or the scheduler refuses every `POST`.
- **The Google account**: change it only when no scheduled call is to come. The next pass looks for each call's event on the new calendar, does not find it, and cancels the call as if the owner had deleted it, telling the visitor. The old events stay on the old calendar. The new account must belong to the same Workspace domain, or the delegation has to be made in its own, and a new domain needs DKIM.
- **The standing Meet link** (`SCHEDULER_MEET_URL`): a call with a link of its own keeps it. For the others, scheduled emails already sent, the entries visitors added to their own calendars and the owner's events keep the old link; the reminders, the emails 15 minutes before a call, the emails with a new time, a scheduled email sent again and the file of a calendar link opened later show the new one.
- **The hours, the days or the zone** (`SCHEDULER_HOURS`, `SCHEDULER_DAYS`, `SCHEDULER_TIME_ZONE`): hours already open stay open to visitors, but one outside the new hours or days is neither on the owner's screen nor in reach of `close_times`, so close those first. A call there is still in `list_times`.
- **The notice** (`SCHEDULER_NOTICE_DAYS`): holds and calls stay as they are; from the restart on, open hours are shown to visitors and can be booked by the new number of days. 0 lets a visitor book any hour still to come, and a call for the same day gets no reminder, nor one confirmed less than 15 minutes ahead the email 15 minutes before it.

The two-hour hold, the three weeks, the reminder's 24 hours, the 15 minutes of the email before a call and the 15 minutes before a move is followed are not settings but rules in the design (`D04-store`, `D05-when`, `D07-calls`), and changing one is a design change.
