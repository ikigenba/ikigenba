# mailbox

An app of the Ikigenba platform: a mailbox for each session of an agent or a person, served at `mailbox.<host>`. One Go binary serves on the listening socket it is passed as descriptor 3 (`/run/ikigenba/mailbox.sock` on a host), behind the host's nginx. A session is the identity. It registers on a host, with a name or without one, and is reached at `name@host` or at its session id, `id@host`; a name is a label that one live session holds at a time. It sends texts to other sessions and waits for its own messages in one held request that is answered the moment a message arrives. A message is handed over until the session confirms it, which it does by waiting again with the last number it saw. When a session ends, its unread messages are deleted and every session that watched it is sent an exit signal. Everything belongs to the signed-in user: a user sees, sends to, watches and waits on only their own sessions. The address a message comes from is what its sender registered, not proof of who sent it.

**It has no MCP tools.** Every other service that agents use offers them tools through the gateway; mailbox is reached over plain HTTP alone, under `/api/`, by a client program on each machine, because MCP gave no way to wake an idle agent on every client without losing something. nginx checks `/api/` with auth and answers a caller without a credential 401 and one whose token auth refuses 403, never a redirect to sign in; the client sends a personal access token from auth. `README.md` describes the HTTP interface for whoever writes a client, and is meant to be enough on its own.

mailbox calls no sibling but telemetry, which its trail goes to, and outside the suite it reaches nothing. It neither emits nor accepts an event on the bus. It keeps its sessions, names, messages and watches in its own SQLite database, `state/mailbox.db` resolved against the working directory and opened through appkit's `db` package; it is the only writer of it. Its manifest sets `guests = false`, so nginx lets no request without a credential through. Its pages are the three the suite asks of a service: a landing page at `/` that says what it is for, an about screen at `/about` and a not-found page. They show no mailbox and no message, carry no form of their own and change nothing. On a host it runs as `bin/mailbox` of its release with `/var/opt/ikigenba/mailbox` as its working directory and its environment from `/etc/opt/ikigenba/mailbox/env`; a developer runs the same binary from the checkout. The module path is `github.com/ikigenba/ikigenba/mailbox`. It requires appkit (`github.com/ikigenba/ikigenba/appkit`) and uses appkit's packages `page` (the banner and footer, and the shared static files under `/_appkit/`), `identity` (the caller nginx authenticated, required on every route), `telemetry` (the event contract, the request middleware and the writer mailbox's events go through), `db` (the database's handle and its migrations), `paging` (the listing tokens), `services` (the services file) and `version` (the identity `main` reads). It requires no other module. The contract is the documents in `specs/design/`. This file restates none of it. mailbox is an app, so it has no stories: its intent is the brief that delivered it, or what was agreed in conversation, together with its templates under `assets/`, and the design is the record.

This sub-project is spec-driven: `specs/design/` defines the contract, and the build run writes the Go source, the tests, `go.mod`'s requirements and `go.sum`, the migrations under `migrations/`, which the root package embeds, and everything under `etc/` (`etc/manifest.toml` and the nginx fragment `etc/nginx.conf`). It never writes `assets/`, `share/`, `README.md`, this `AGENTS.md`, the `Makefile` or `.golangci.yml`. `state/` is where a running mailbox keeps `mailbox.db`; it is created at run time and never committed. The migration `0001_mailbox.sql` has run on a production space and is frozen, and so is `0002_sessions.sql` from its first deploy to one; the next is `0003`, and since the release before has to run on the same schema, it removes nothing that release uses. See the `spec` and `build-spec` skills. Everything below is what the build run computes the gap and runs the gates against; it is written outside the run and read-only to it.

## Assets

`assets/` holds mailbox's markup: Go `html/template` files, each opening with a comment naming the data it receives: `landing.html`, `about.html` and `notfound.html`. Every page is shown only to a signed-in user; nginx sends a guest to sign in. They are written by the user or the delivering agent, following the repository's `design/`, and are inputs to the spec: the build run reads them and never writes them. The code parses them into the set appkit's `page.Templates` returns and executes them by template name; it never writes markup of its own, not even a fragment or an error page. Go's `embed` reaches only files at or below the embedding package's directory, so the module's root package (the directory holding `go.mod`) embeds `assets/`, and design names what it exports.

Every word a person or an agent reads, and every class, id and attribute, lives in exactly one place, a template under `assets/` or a named copy constant in the source; a test and a requirement never spell one. Design names each template and the data it receives, never its text, hooks, markup or styles. A test proves a page by executing the named template with the data the design says and comparing, or by checking that a value the test supplied appears in the body; it never looks for a word or a tag. A change to copy or markup is an edit to the asset alone. A needed template that is missing or wrong, or a template that cannot show a state the design names, is an issue: the run files it in `specs/issues/` and never edits the asset to close it.

mailbox holds no copy of the stylesheet, fonts, or licences; appkit's `page` package embeds and serves them. `share/icon.svg` is mailbox's icon, shown in the banner's trail and on home: Tabler's `mailbox` outline, without its class, width, height, or invisible bounding path, as `design/README.md` asks of a service icon. The build run never writes it. `devctl build` packs it beside `bin/` and `etc/`.

## Toolchain

- Go 1.26 (`go version` must report 1.26+)
- a C compiler `cgo` can use (`gcc`, say): `go test -race` needs it, and without one gate 4 fails with `go: -race requires cgo`. The release build itself is cgo-free, which gate 3 proves.
- the modules `go.mod` requires, in the Go module cache; `go.sum` is committed, and the gates themselves run offline. The build run makes `go.mod` with `go mod init github.com/ikigenba/ikigenba/mailbox`, sets the one requirement below and its `go.sum` lines, and moves to another release only when this file names one:
  - appkit `v0.33.0`, set with `go get github.com/ikigenba/ikigenba/appkit@v0.33.0`: a release that exports the `db`, `paging` and `version` packages, and whose `page.Banner` carries the trail, the home link and the tools flag, with `Release` and `Commit`. See Adopting appkit below.

  appkit and the modules it pulls in are mailbox's only dependencies.
- `golangci-lint` v2 (config: `.golangci.yml` in this directory)
- a POSIX shell at `/bin/sh`: the one exec'ing test starts the binary through it.
- GNU `make`: the developer targets in the `Makefile` (see Build); no gate runs through it

**The SQLite driver is appkit's.** mailbox stores its state in SQLite through appkit's `db` package, which brings `modernc.org/sqlite`: pure Go, so the release build stays cgo-free (gate 3), and already approved for the repository. mailbox neither requires nor imports it directly. Adding any other external dependency needs approval first, the user's or a delivery's.

### Adopting appkit

appkit is required only at a published release, here `v0.33.0`, fetched through the ordinary module proxy and checked against the checksum database (see the root `AGENTS.md`); the build run sets it with `go get github.com/ikigenba/ikigenba/appkit@v0.33.0`.

`go get` alone leaves `go.sum` without the lines of the modules appkit brings, and the gates then fail on `modernc.org/sqlite`. So once the source imports appkit's packages, and again whenever an import is added, run `go mod tidy` and commit `go.mod` and `go.sum` as it leaves them. Not before: with no import yet it removes the requirement. It needs the network, as `go get` does; the gates don't.

No `replace` directive, no `go.work`, no local module cache stands in for it.

## Test files

The sub-project's tests are all `*_test.go` files in the module: the root package, `cmd/mailbox` and everything under `internal/`. This is the file set the canonical gap greps for requirement ids:

```
grep -rhoE 'R-[A-Z0-9]{4}-[A-Z0-9]{4}' --include='*_test.go' . | sort -u
```

`specs/`, `assets/` and `share/` hold no `*_test.go`, so the design documents never enter the test side of the grep.

**No id-shaped literal in a fixture.** The grep cannot tell a requirement tag from any other string of that shape: such a literal anywhere in a `*_test.go` file counts as a covered id. mailbox echoes back what callers give it (names, hosts, message texts, user ids and emails, the services file's URLs), so a test that sends an id-shaped value lands one in the test file. No fixture carries one: not a header value, a query parameter, a name, a host, a session id, a process, a message's text, a URL, a services file entry, an event's payload, or an expected body.

## Test discipline

These rules govern the unit tests: everything `go test ./...` runs.

- Offline: no network beyond loopback and Unix sockets, and no real credentials.
- Deterministic: time, randomness, and environment are injected; no test sleeps to wait for something. Clocks, timers and pauses are injected: a test hands in the ones it controls.
- No fixed ports: a test binds `127.0.0.1:0` or a Unix socket in a temporary directory.
- Isolated: a test touches only its own temporary directory, never the developer's home, config, or real state.

**Nothing leaves the suite.** No test reaches anything outside loopback and its own Unix sockets. mailbox calls no sibling but telemetry, and telemetry is a capture or a Unix socket the test holds.

**The run seam carries the process.** mailbox binds nothing itself; it serves on the listener it is passed. Arguments, environment lookup and removal, the pid, the inherited listener, the output streams, the clock, the timers, the pause between delivery attempts, the random source and the working directory come in through the run seam design declares (`cli.Run` with `cli.Process`), and tests inject them. A `Run`-level test sets the version string to one of its own and `Dir` to a temporary directory of its own, so the database lands there and never in the checkout. A test never reads or changes the real environment, clock, or randomness, and never leaves the inherited-listener step unset, since that would take the test process's real descriptor 3. The one exception is the working directory: a test that proves what an empty `Dir`, or the root package's `Assets`, `Etc` or `Migrations` does whatever the working directory is may `t.Chdir` into a temporary directory of its own, and such a test does not call `t.Parallel`. A test learns that the server is ready the way systemd does: it binds a Unix datagram socket in a short temporary directory (`os.MkdirTemp("", ...)`, since a Unix socket path is limited to 108 bytes and `t.TempDir()` can exceed it), names it in `NOTIFY_SOCKET`, and waits for `READY=1` with a deadline that fails the test. A test waits on the real clock only where the injected one cannot reach and the deadline is the behavior: the drain, the time a request's line and headers have to arrive, and the time the last events get at a stop. Every duration mailbox uses is a setting that can be one second, so such a test sets it low and keeps the wait to a few seconds. The gates run offline as an ordinary user, with no systemd.

**The state is an isolated directory.** Each test gives mailbox a working directory inside a test-owned temporary directory, so the database is the test's own. A test that needs a store opens its own database with appkit's `db.Open` at a path in its own temporary directory, with the root package's `Migrations()` and a clock it controls, closes the handle when it ends, and builds the store over that handle, as design names. Tests may create filesystem fixtures inside that temporary tree (a regular file named `state`, a file at `state/mailbox.db` that is not a database, a database a test's own `db.Open` made and then changed through `DB.Write`, sessions and messages a test's own store recorded); nothing touches `/var/opt/ikigenba/mailbox`, the checkout's `state/` or a shared file. A database failure is provoked with `SetFailing(true)` on the handle the store the test handed the server or handler was built over, by closing that handle, as design names, or, where neither can produce the case, with an SQL trigger the test makes in its own database, never by corrupting the file or removing permissions. R-BZTB-ORJO needs such a trigger, because `SetFailing` refuses a transaction before it begins and what is to be proved is a failure midway; so does R-DQ9B-PDX1 for records that cannot be settled, because there `cli.Run` opens the database itself and no test holds its handle. Tests prove mailbox's use of the database, its schema, its store and its wiring, never SQLite's own guarantees (atomicity, durability, locking) and never appkit's `db` contract (opening, migrations, transactions, `db status`), which appkit's own tests prove; they prove what a store holds by reopening its path, never by reading tables, but for the fixture that follows.

**One fixture stands for the release before.** The tests of R-9RLE-TS9B, R-F8FS-MTZE and R-BYLF-AZSZ, and no others but the one named below, may hold, as literal SQL, the rows that release writes, the statements with which it writes them and those with which it reads its addresses and messages. Its schema is made by the migrations it has, which the test takes from `Migrations()` through a file system of its own that leaves out the later ones; its statements are then also run on the whole schema, for what it reads and writes after going back. That release's code is not here, so nothing else can show that records are whole after an upgrade, after going back and after going forward again. The statements are copied as that release has them in `internal/store`, which git history holds. The test of R-DQ9B-PDX1 may use the fixture's rows, because only they give `Settle` something to do and so to fail at. The fixture names no release and is made anew when a later migration is added.

**Time is driven, not waited out.** Every time mailbox stamps, every session's silence and the end of every hold is driven through the injected clock and timers: a test advances the clock it handed in and fires the timers it handed out, never waits real seconds. A held wait is ended by a message, by the test's timer, by the session ending, by the server stopping or by the client going away, never by waiting out the hold. The writer's pause between delivery attempts is the injected one. A test that sleeps to age a record, or to let a wait become open, is a bug. A test waits for something it started to finish (a held request being answered, an event reaching a capture) with a deadline that fails the test.

**Events come from the test's own sink.** Where a test observes the events mailbox records, it hands mailbox's writer appkit's `telemetry.Capture`, or a services file whose `telemetry` entry names a Unix socket the test holds, as design names. Every test builds its own database; no test depends on state another test made or on the order the tests run in.

**Environment variables, set by the test.** appkit's constructors read `IKIGENBA_SERVICES` (`services.Variable`) from the process environment; it is the one environment read mailbox cannot route through the run seam, and in the binary only `main` makes it. A test that reaches such a read, directly or through a mailbox constructor, first sets that variable with `testing.T.Setenv` to a services file it wrote or to the empty string, so the developer's environment never decides a result. It is the only variable an in-process test sets for mailbox's own code; every setting reaches `Run` through the `LookupEnv` the test gives it. The exec'ing test also sets `IKIGENBA_COMMIT` and `IKIGENBA_RELEASE` with `testing.T.Setenv`, so it may call appkit's `version.Read()` and the identity's `String()` under the same two values it composes into the child's environment; the commit it sets is longer than seven characters, so a `main` that skipped shortening would fail. Any test that sets a variable with `testing.T.Setenv` does not call `t.Parallel`.

**Process-wide state is not shared.** A test that changes process-wide state, such as the standard `log` package's output, restores it when it ends and does not call `t.Parallel`, so no other test's line lands in its buffer.

**Identity comes from headers the test sets.** appkit's `identity.Require` wraps every route, so a request reaches any path only with an `X-User-Id` header. A test sets the identity headers to be a signed-in user, or omits `X-User-Id` to exercise the missing-identity answer, and sets `Host` and `X-Forwarded-Proto` the way nginx does. Where it matters it acts as two users, and proves that neither reaches the other's sessions, names or messages. What appkit's middleware and writer do is appkit's contract; mailbox's tests prove only that its handlers are wired to them, by use.

**Everything is raw HTTP.** A test drives `/api/` as a client program would and the pages as a browser would: raw HTTP requests on the handler it built, served with `httptest` or on a Unix socket, with the identity headers, and never follows a redirect.

**The addresses are the test's own.** The banner's profile and sign-out addresses are built on the services file's entry `auth`, as design names, or, with none, on the request's scheme and host. A test chooses them: it writes a services file into its own temporary directory whose entry names a URL, or none, and hands its path in the config or names it in `IKIGENBA_SERVICES` through the `LookupEnv` it gives `Run`.

**No test runs the page's scripts.** Every page carries appkit's feedback script. The gates have no browser and no JavaScript engine, and adding one is an external dependency no one has approved, so a test asserts what a response body carries and never what a script would do with it.

**No test reads the checkout.** A test opens no file of this directory — no `.go` file, not `go.mod` or `go.sum`, nothing under `etc/`, `share/` or `assets/` — and never parses or inspects source. It proves what the design declares by using it. Handing `cmd/mailbox` to `go build` is not the test reading it.

**One exec'ing test of the binary, and only one.** No test starts a process: tests under `internal/` never start mailbox. The wiring in `cmd/mailbox` can be proved no other way, so exactly one test that execs the binary is admissible, and it lives in `cmd/mailbox`. It builds the binary into a temporary directory and runs it with `--version`, with `manifest`, with `bogus`, and bare with no socket passed in. For the serve case it stands in for systemd: it makes a Unix socket in a short temporary directory, passes it as `exec.Cmd.ExtraFiles[0]` (descriptor 3 in the child), and starts the child through `/bin/sh -c 'LISTEN_PID=$$ LISTEN_FDS=1 exec "$0"' <binary>`, because `LISTEN_PID` must be the child's own pid and `exec` keeps the shell's. The child runs in a test-owned temporary working directory, where it creates `state/mailbox.db`. Its environment is one the test composes, never the developer's, with non-empty `IKIGENBA_COMMIT` and `IKIGENBA_RELEASE`; the test computes the release and commit it expects with `version.Read()` and the display string with its `String()` after setting the same two values with `t.Setenv`, so no test spells a version. Separately it runs `--version` with neither variable in the child's environment and expects exactly one empty line. The test waits for `READY=1`, makes the requests design names for the binary, over the socket, then stops the child with `SIGTERM`, and in a second run with `SIGINT`, asserting what design states. The binary's `--version` output and `service.started` both carry that display string, and the pages' footer the release and commit. Any other test that builds, execs, waits on, or signals a process is a bug.

## Live tests

There are none. No test reaches outside the suite, and mailbox calls nothing there.

## Gates

Run from this directory (`mailbox/`), in order; every command must exit 0. No skipped tests, no disabled linters laundering a failure. A per-finding suppression comment (`//nolint` and the like) is a skip: the run never adds one; a finding it cannot fix, or believes is wrong, is filed as an issue.

1. `test -z "$(gofmt -l .)"` — fails if any file is unformatted (fix with `make fmt`)
2. `go build ./...`
3. `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o /dev/null ./cmd/mailbox` — the release build, static and cgo-free, the way `devctl build` builds it, which is why the SQLite driver must be pure Go
4. `go test -race ./...`
5. `GOLANGCI_LINT_CACHE="$(git rev-parse --absolute-git-dir)/golangci-lint" golangci-lint run --allow-parallel-runners` — the cache lives in this worktree's git directory, so worktrees never share it, and `--allow-parallel-runners` lets gates for several sub-projects lint at once; `make lint` runs this form

Gate 5 also flags an undocumented `package main` (`revive`) and an `http.Server` without `ReadHeaderTimeout` (`gosec` G112); both are fixed in code, never suppressed.

## Commit conventions

```
<imperative summary of the phase, <=50 chars>

<optional: one or two lines on what changed and why>

Requirements: R-XXXX-XXXX, R-YYYY-YYYY
```

The `Requirements:` trailer lists the phase's ids so history stays greppable by id.

## Build

`make` builds `bin/mailbox` from the checkout (`make build`). `make fmt` rewrites unformatted files, and `make test` and `make lint` run the test and lint gates. The gates do not go through `make`: they call the Go tool directly, and the one test that needs a binary builds its own into a temporary directory.

## Deploy

mailbox ships in the suite release: `devctl build <sha|tag>` builds it with every other app, its part of the release holding `bin/mailbox`, `etc/` and `share/icon.svg`, and `devctl deploy <space> <sha|tag>` deploys that release. Its services file names telemetry and auth. mailbox is served at `mailbox.<host>`, needs no outbound access and holds no secret. The host's backup archives `state/` whole, so `mailbox.db` is taken with it; it holds the full text of every message but those deleted unread when their session ended.
