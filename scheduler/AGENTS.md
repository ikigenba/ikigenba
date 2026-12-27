# scheduler

An app of the Ikigenba platform: someone who visits the owner's site schedules a video call with him, at `scheduler.<host>`. One Go binary serves on the listening socket it is passed as descriptor 3 (`/run/ikigenba/scheduler.sock` on a host), behind the host's nginx. The owner opens hours on his screen or through an agent; a visitor picks one, gives a name and an email address, and confirms from an email within two hours; the call then goes on the owner's Google Calendar with the visitor as guest, a reminder goes out the day before, and either side can cancel. Two people never get the same hour, which the database itself enforces.

It is unlike the other apps in three ways. Its visitors are strangers with no credential: the manifest sets `guests = true`, and every page but the owner's is theirs. Its owner's screen and tools are for one person, named by a setting, not for every signed-in user. And its pages wear the owner's own site's look, not the suite's style or chrome, so it has no banner, tools page or about screen.

It calls one sibling, connections, for Google access tokens, and outside the suite only Google: the Calendar API as the calendar account and Gmail's send as the sending account. It keeps its records in its own SQLite database, `state/scheduler.db` resolved against the working directory and opened through appkit's `db` package; it is the only writer of it. It emits nothing on the bus and accepts nothing from it.

**The emails go out with nobody approving each one.** This is the owner's deliberate exception to the rule campaigns states, and it covers the six emails design names and no other. No test or fixture sends an email or writes to a calendar: tests reach a fake Google only. A check by hand with a real connection uses only addresses the owner controls.

**The Meet link never appears in this repository**, which is public: the link lets anyone ask to join the owner's calls. It is the secret `SCHEDULER_MEET_URL`; design, tests and fixtures use a made-up one, `https://meet.example.com/abc-defg-hij`.

This sub-project is spec-driven: `specs/design/` defines the contract, and the build run writes the Go source, the tests, `go.mod` and `go.sum`, the migrations under `migrations/` (`0001_scheduler.sql`), which the root package embeds, and everything under `etc/` (`etc/manifest.toml` and the nginx fragment `etc/nginx.conf`). It never writes `assets/`, `share/`, this `AGENTS.md`, the `Makefile` or `.golangci.yml`. `state/` is where a running scheduler keeps `scheduler.db`; it is created at run time and never committed. There are no stories. See the `spec` and `build-spec` skills. Everything below is what the build run computes the gap and runs the gates against; it is written outside the run and read-only to it.

## Assets

`assets/` holds the pages and the emails, Go templates that each open with a comment naming the data they take, and the pages' stylesheet, script, font and the font's licence. The `.html` files are `html/template` and parse into one set; the `.txt` templates are the emails' plain text and subjects and the calendar event's title and description, `text/template`, and parse into another. They are written by the user or the delivering agent and are inputs to the spec: the build run reads them and never writes them. They follow the owner's site, not the repository's `design/`. That site's address, navigation, social links and place are written in the templates, not settings: a change to them is an edit to the assets. The code executes them by template name; it never writes markup of its own. Go's `embed` reaches only files at or below the embedding package's directory, so the module's root package (the directory holding `go.mod`) embeds `assets/`, and design names what it exports.

Every word a person or an agent reads, and every class, id and attribute, lives in exactly one place, a template under `assets/` or a named copy constant in the source; a test and a requirement never spell one. Design names each template and the data it receives, never its text, hooks, markup or styles. A test proves a page or an email by executing the named template with the data the design says and comparing, or by checking that a value the test supplied appears in the body; it never looks for a word or a tag. A change to copy or markup is an edit to the asset alone. A needed template that is missing or wrong, or a template that cannot show a state the design names, is an issue: the run files it in `specs/issues/` and never edits the asset to close it.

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

**No id-shaped literal in a fixture.** The grep cannot tell a requirement tag from any other string of that shape: such a literal anywhere in a `*_test.go` file counts as a covered id. No fixture carries one: not a header value, a query parameter, a form field, a tool argument, a name, a note, a URL, a fake Google's or a fake connections' answer, or an expected body.

## Test discipline

These rules govern the unit tests: everything `go test ./...` runs.

- Offline: no network beyond loopback and Unix sockets, and no real credentials.
- Deterministic: time, randomness, and environment are injected; no test sleeps to wait for something.
- No fixed ports: a test binds `127.0.0.1:0` or a Unix socket in a temporary directory.
- Isolated: a test touches only its own temporary directory, never the developer's home, config, or real state.

**Google is faked, never called.** No test reaches Google. A test hands `cli.Process.HTTP`, or `google.Config.HTTP`, a client whose transport answers every request as a fake Google does: a calendar that keeps the events inserted, answers 409 to an id it has and 404 to one it has not, and a Gmail that keeps each message sent. The fake records every request it receives, so a test proves a call, or its absence, by them, and a sent email by reading the message. It can be told to fail, to lose an answer after acting, or to hold one until the test lets it go.

**connections is faked on a socket.** It is never started by a test: a test writes a services file whose `connections` entry names a Unix socket on which a fake answers `GET /token/google` with the token, refusal or failure the test chooses, and records the identity headers it received.

**Two at once is proved with two at once.** A test of two people wanting one hour, or two presses of Confirm, runs the calls in goroutines it starts together and asserts what is left, with `-race`; it also proves the schema refuses the double booking by writing it through `DB.Write`, as design says.

**The run seam carries the process.** scheduler binds nothing itself; it serves on the listener it is passed. Arguments, environment lookup and removal, the pid, the inherited listener, the output streams, the clock, the pause between delivery attempts, the timer of the background pass, the HTTP client for Google, the random source and the working directory come in through the run seam design declares (`cli.Run` with `cli.Process`), and tests inject them. A `Run`-level test sets the version string to one of its own and `Dir` to a temporary directory of its own, so the database lands there and never in the checkout. A test never reads or changes the real environment, clock, or randomness, and never leaves the inherited-listener step unset, since that would take the test process's real descriptor 3. The one exception is the working directory: a test that proves what an empty `Dir`, or the root package's `Assets`, `Etc` or `Migrations` does whatever the working directory is may `t.Chdir` into a temporary directory of its own, and such a test does not call `t.Parallel`. A test learns that the server is ready the way systemd does: it binds a Unix datagram socket in a short temporary directory (`os.MkdirTemp("", ...)`, since a Unix socket path is limited to 108 bytes and `t.TempDir()` can exceed it), names it in `NOTIFY_SOCKET`, and waits for `READY=1` with a deadline that fails the test. A test waits on the clock in two places only, because there the deadline is the behavior: a drain test, which keeps that wait to a few seconds, and the test of a connections that never answers, which sets `google.Config.TokenWait` to milliseconds. The gates run offline as an ordinary user, with no systemd.

**The state is an isolated directory.** Each test gives scheduler a working directory inside a test-owned temporary directory, so the database is the test's own. A test that needs a store opens its own database with appkit's `db.Open` at a path in its own temporary directory, with the root package's `Migrations()` and a clock it controls, closes the handle when it ends, and builds the store over that handle with `store.New`. Tests may create filesystem fixtures inside that temporary tree (a regular file named `state`, a file at `state/scheduler.db` that is not a database, a database a test's own `db.Open` made and then changed through `DB.Write`, hours and bookings a test's own store recorded); nothing touches `/var/opt/ikigenba/scheduler`, the checkout's `state/` or a shared file. A database failure is provoked with `SetFailing(true)` on the handle the store the test handed the server or handler was built over, or by closing that handle, as design names, never by corrupting the file or removing permissions. Tests prove scheduler's use of the database, its schema, its store and its wiring, never SQLite's own guarantees (atomicity, durability, locking) and never appkit's `db` contract (opening, migrations, transactions, `db status`), which appkit's own tests prove; they prove what a store holds by reopening its path, never by reading tables. The one exception is the write design names to prove the unique indexes.

**Time is driven, not waited out.** Every time scheduler keeps or compares comes from the injected `Now`: a test advances the clock it handed in to end a hold, bring a reminder due or age a count, and fires the timer it handed in as `After` to run a pass. A test that sleeps is a bug. A test waits for something it started to finish (an email reaching the fake, an event reaching a capture) with a deadline that fails the test. A test of zones and daylight saving names its dates and zones; none depends on the machine's zone.

**Events come from the test's own sink.** Where a test observes the events scheduler records, it hands scheduler's writer appkit's `telemetry.Capture`, or a services file whose `telemetry` entry names a Unix socket the test holds, as design names. Every test builds its own database; no test depends on state another test made or on the order the tests run in.

**Environment variables, set by the test.** appkit's constructors read `IKIGENBA_SERVICES` (`services.Variable`) from the process environment; it is the one environment read scheduler cannot route through the run seam, and in the binary only `main` makes it. A test that reaches such a read, directly or through a scheduler constructor, first sets that variable with `testing.T.Setenv` to a services file it wrote or to the empty string, so the developer's environment never decides a result. It is the only variable an in-process test sets for scheduler's own code; `DRAIN_SECONDS` reaches `Run` through the `LookupEnv` the test gives it. The exec'ing test also sets `IKIGENBA_COMMIT` and `IKIGENBA_RELEASE` with `testing.T.Setenv`, so it may call appkit's `version.Read()` and the identity's `String()` under the same two values it composes into the child's environment; the commit it sets is longer than seven characters, so a `main` that skipped shortening would fail. Any test that sets a variable with `testing.T.Setenv` does not call `t.Parallel`.

**Process-wide state is not shared.** A test that changes process-wide state, such as the standard `log` package's output, restores it when it ends and does not call `t.Parallel`, so no other test's line lands in its buffer.

**Identity comes from headers the test sets.** appkit's `identity.Require` wraps `/mcp`, and `identity.Optional` everything else. A test sets the identity headers to be the owner, the sending account or another signed-in user, or omits `X-User-Id` to be a guest. It sets `Host`, `X-Forwarded-Proto` and `X-Real-IP` the way nginx does, and `Origin` the way a browser does on the owner's forms. What appkit's middleware and writer do is appkit's contract; scheduler's tests prove only that its handlers are wired to them, by use.

**MCP through appkit's client.** A test drives `/mcp` the way a client would: it serves the handler it built on loopback or a Unix socket and calls it with appkit's `mcp.Client`, passing the caller whose identity headers the client forwards. Raw HTTP to `/mcp` is for what the client cannot send (a missing identity header, `server/discover`), never a substitute for the client. Assertions are on the `mcp.Result` and `mcp.ToolInfo` the client returns. scheduler's tests never re-prove appkit's transport.

**Pages are raw HTTP.** A test drives every page as a browser would: raw HTTP requests on the handler it built, served with `httptest` or on a Unix socket, and never follows a redirect. No test runs `scheduler.js`: the gates have no browser, so a test asserts what a response carries and never what a script would do with it.

**No test reads the checkout.** A test opens no file of this directory — no `.go` file, not `go.mod` or `go.sum`, nothing under `etc/`, `share/` or `assets/` — and never parses or inspects source. It proves what the design declares by using it. Handing `cmd/scheduler` to `go build` is not the test reading it.

**One exec'ing test of the binary, and only one.** No test starts a process: tests under `internal/` never start scheduler. The wiring in `cmd/scheduler` can be proved no other way, so exactly one test that execs the binary is admissible, and it lives in `cmd/scheduler`. It builds the binary into a temporary directory and runs it with `--version`, with `manifest`, with `bogus`, and bare with no socket passed in. For the serve case it stands in for systemd: it makes a Unix socket in a short temporary directory, passes it as `exec.Cmd.ExtraFiles[0]` (descriptor 3 in the child), and starts the child through `/bin/sh -c 'LISTEN_PID=$$ LISTEN_FDS=1 exec "$0"' <binary>`, because `LISTEN_PID` must be the child's own pid and `exec` keeps the shell's. The child runs in a test-owned temporary working directory, where it creates `state/scheduler.db`. Its environment is one the test composes, never the developer's, with non-empty `IKIGENBA_COMMIT` and `IKIGENBA_RELEASE`; the test computes the release and commit it expects with `version.Read()` and the display string with its `String()` after setting the same two values with `t.Setenv`, so no test spells a version. Separately it runs `--version` with neither variable in the child's environment and expects exactly one empty line. The test waits for `READY=1`, makes the requests design names for the binary, over the socket, then stops the child with `SIGTERM`, and in a second run with `SIGINT`, asserting what design states. It calls the tools design names. The binary's `--version` output, the MCP `serverInfo` and `service.started` all carry that display string. Any other test that builds, execs, waits on, or signals a process is a bug.

## Live tests

There are none. Google's paths, parameters, statuses and scopes are the ones its published documentation and discovery documents state, and the unit tests stand in for it with a fake. What only real accounts can show is checked by hand on a space, with addresses the owner controls, before visitors are sent to scheduler and again after a change to what it concerns:

- Someone signed out of Google opens the Meet link on a phone and on a computer, asks to join and is let in. The pages and the reminder promise this, so visitors are not sent to scheduler while it fails. On 2026-12-26 it worked from a private window on a computer; a phone is not tested.
- The invitation arrives and is usable at an address that is not Google's. Not tested: the owner has no such address and chose on 2026-12-26 not to wait for one.
- A reply to an email goes to both reply addresses. If Gmail keeps only one, the design changes to the owner's alone. On 2026-12-26 a received email's headers named both, the owner's first.
- The emails reach the inbox, not the spam folder, and a received one's headers show a DKIM signature that passes for the sending account's domain. On 2026-12-26 it passed and the emails reached the inbox, but only at an address of the same domain; one outside it is not tested.
- An event the owner adds to his calendar takes an open hour away and its removal gives the hour back; deleting a call's event cancels the call and the visitor is told. All seen on 2026-12-26.
- `scheduler.js` shows the visitor's own zone and the zone list works by mouse, touch and keyboard, in a browser. Checked on 2026-12-26 in headless Chrome and Firefox; Safari and touch are not tested.
- The reminder arrives a day before the call with the right time in the visitor's zone, and a hold nobody confirms frees its hour after two hours. Not tested live, by the owner's choice on 2026-12-26 not to wait for either; the unit tests cover both.
- The owner cancels a call on his screen. Not tested live; the visitor's link, `cancel_call` and deleting the event were, on 2026-12-26.

An email's plain-text part reaches the visitor as text made from the HTML, not as the `.txt` template's words, probably because Gmail rebuilds the message when it sends it. The links are in it and work; only its wording differs, such as "press the button" where there is a link.

Remove the test bookings, events and hours afterwards, and only those: the hours the owner opened for himself stay.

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

scheduler ships in the suite release: `devctl build <sha|tag>` builds it with every other app, its part of the release holding `bin/scheduler`, `etc/` and `share/icon.svg`, and `devctl deploy <space> <sha|tag>` deploys that release. Its one secret, `SCHEDULER_MEET_URL`, is put in the developer's secret store, where the sandbox reads it, and pushed with `devctl secrets push <space> scheduler` before the first deploy, which is otherwise refused. Its services file names auth, telemetry, connections and scheduler itself, whose URL the emails' links are built on. It reaches Google outbound. The host's backup archives `state/` whole, so `scheduler.db` is taken with it; it holds the visitors' names, addresses, phone numbers, notes and links.

What Google and the two accounts need, once for a space:

1. The Google Cloud project of the suite's OAuth client, the one connections uses, has the Calendar API enabled, besides the Gmail API; without it every calendar call is refused and the calendar account reads as broken. Its Google app is marked Internal, so both accounts belong to its Workspace organisation, and Google neither asks for the app's verification nor ends their grants after a week, as it does for an external app in testing.
2. DKIM signing is on for the sending account's domain, in the Workspace admin console, with its key in the domain's DNS; without it the emails are likelier to be taken for spam.
3. Each account signs in to the suite and connects Google in connections. A connection made before connections asked for the Calendar permission has to be made again.
4. Each account opens scheduler once, signed in, after the first start, so that it learns the account's user id (`D03-serve`). The sending account sees only that the page is not its own.

Until all but DKIM is done visitors see every time taken, and the owner's screen names the account that is missing. The same happens when a connection breaks later: reconnecting it in connections is the whole repair, and the next pass, within minutes, notices. Then the owner opens his first hours; nothing is open until he does.

Visitors are given `michaelgreenly.dev/schedule`, a page of the owner's site, in its own repository, that sends them on to `https://scheduler.us.ikigenba.dev/`. It is published only once the live checks above pass on `us`, those marked not tested aside.

## Changing a setting

`D01-layout-and-run-seam` lists the settings. All but the Meet link are in `etc/manifest.toml`, whose text a requirement of `D12-on-a-space` fixes: replace that requirement under a new id, build, release and deploy. The Meet link is changed in the secret store, then `devctl secrets push <space> scheduler` and a deploy. What a change leaves behind:

- **The calendar account**: change it only when no scheduled call is to come. The next pass looks for each call's event on the new calendar, does not find it, and cancels the call as if the owner had deleted it, telling the visitor. The old events stay on the old calendar.
- **Either account**: the new one needs steps 3 and 4 above, and a new sending domain step 2.
- **The Meet link**: invitations already sent keep the old link; the pages and reminders show the new one.
- **The hours or the zone**: hours already open stay open to visitors, but one outside the new hours is neither on the owner's screen nor in reach of `close_times`, so close those first.

The two-hour hold, the 48 hours' notice, the three weeks, the reminder's 24 hours and Monday to Friday are not settings but rules in the design (`D04-store`, `D05-when`, `D07-calls`), and changing one is a design change.
