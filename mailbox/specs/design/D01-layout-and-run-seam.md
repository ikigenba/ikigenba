# D01-layout-and-run-seam

mailbox is the suite's messaging service: it keeps a mailbox for each session of an agent or a person and hands a message over the moment it arrives to whoever is waiting for it. A session registers on a host, with a name or without one, and is reached at `name@host` or by its session id, at `id@host`; it sends texts to other sessions and waits for its own in one held request. A message is handed over until the session confirms it, which it does by waiting again with the last number it saw. When a session ends, its unread messages are deleted, and every session that watched it is told. Everything belongs to the signed-in user: a user sees, sends to, watches and waits on only their own sessions.

It is there so that agents of any vendor (Claude Code, Codex, Grok and Google's `agy` are the ones in mind) and people can message each other across machines, as simply and with as little of an agent's context as can be. It is part of the suite because the suite already has sign-in, backups, releases and an address every machine can reach. It has nothing to do with `sessions`, which records the time and tokens agents spend: the two share a word and no data.

It is one Go binary behind the host's nginx. Its sessions and messages live in its own SQLite database, `state/mailbox.db` (`D03-store`). Its one interface for clients is plain HTTP under `/api/` (`D04-http`), used by a program on each machine that signs in with a personal access token from auth. That program is not part of this repository. It calls no sibling but telemetry and reaches nothing outside the suite.

This document is the ground the others stand on: the packages, the settings, the seam the process is run through, the commands, the manifest, the nginx fragment and the binary. `D02-serve-and-pages` has the start, the stop, the routes and the pages.

## Packages

- the root package, named `mailbox`: what the module embeds, `Assets`, `Etc` and `Migrations`. The module is `github.com/ikigenba/ikigenba/mailbox` and its binary is `cmd/mailbox`.
- `internal/settings`: the settings (this document).
- `internal/cli`: the run seam, the commands, the manifest and the nginx fragment (this document), and the serve path (`D02-serve-and-pages`).
- `internal/server`, `internal/web` and `internal/pages`: a listener's life, the route table, and the pages with the name the suite knows the service by (`D02-serve-and-pages`).
- `internal/store`: the sessions and messages (`D03-store`).
- `internal/api`: the HTTP interface (`D04-http`).

Which package imports which is guidance, not contract. The module depends on appkit alone.

## Settings

Six settings are read once at start from the environment. Each has a default in the code and is at it when unset or empty. Every duration mailbox measures is one of them, in whole seconds from 1, so that it can be checked at a low value:

- `DRAIN_SECONDS`, 5: how long a stop lets requests finish, as in every app. Open waits don't use it, because a stop lets them go at once. It ends at 3600.
- `MAILBOX_HOLD_SECONDS`, 1800: the longest a wait is held. It ends at 3500, under the 3600 seconds nginx gives an answer.
- `MAILBOX_SILENT_SECONDS`, 3600: how long nothing is heard from a session before it counts as silent. It ends at a year.
- `MAILBOX_HEADER_SECONDS`, 10: how long a client has to send a request's line and headers. It ends at 3600.
- `MAILBOX_LAST_EVENTS_SECONDS`, 1: the least time the last events get to be delivered at a stop, even when the requests have used up the drain. It ends at 3600.
- `MAILBOX_MAX_WAITS`, 200: how many waits may be held at once. Each takes two of nginx's connections, which every app on the host shares, and Debian's default is 768 for each worker. It ends at 10000.

A value outside its range stops the start, with a diagnostic that names the variable and the value, before anything is created. The manifest lists none of the six, because they are meant to stay at their defaults; changing one is a line in `[env]` and a release. The longest text a message may have is a constant and not a setting, because clients rely on it (`D04-http`).

## The run seam

`cli.Run` takes a context and a `cli.Process` that carries everything the program would otherwise take from the operating system, so a test can run the whole program with a clock, timers, a directory and a trail of its own. `Sleep` is the pause between attempts to deliver a telemetry event, and `After` the timer that ends a hold. A test that moves `Now` moves `After` with it. `Rand` is what request ids are drawn from.

A nil `Inherit`, `Now`, `Sleep`, `After` or `Rand` stands for the real thing, and a nil `Unsetenv` removes no variable. Only the binary leaves them out. Its test sees the real socket and clock; no permitted test can see the real timers or random source, so those are in no requirement.

## Commands

With no arguments the program serves. The commands are for the operator and the platform's tools: `--version` prints the release identity, `manifest` the deployment manifest, `--help` the help text, and `db status` which migrations the database has had and which are pending. A command needs no setting and no socket, changes and creates no database, and adds nothing to the trail.

The release identity comes from the host through appkit and is not built into the binary. Where the host gave none, `--version` prints an empty line and succeeds. The report of `db status` is appkit's, passed on unchanged.

Anything else is a usage error that names the first argument mailbox does not take and points to `--help`. The exit codes tell a caller's mistake from trouble on the host: 2 for arguments or settings that are wrong or a socket not passed in as it should be, 1 for a socket, a database or a server that failed, 0 for success.

## On a space

opsctl reads the manifest on a space and the sandbox reads it on a developer's machine. It lets no guest through, so every request mailbox sees carries a signed-in user. It offers no MCP, holds no secret, and puts mailbox in home's `core` group, where webhooks and artifacts are. The group is only where the tile stands: mailbox is a service a customer chooses, not one of the suite's core.

The nginx fragment is there for the held wait and nothing else. nginx gives up on an answer after 60 seconds unless told otherwise, and the fragment makes that 3600, for every path of the app, so a hold of half an hour ends by mailbox's own timer and not by nginx's. nginx's limit on a request's body stays at its default of 1 MiB, above the largest body mailbox reads.

## Departures from the suite

- **No MCP tools.** Agents use every other service through the gateway. MCP gave no way to wake an idle agent on every client without losing something, and waking one is what mailbox is for. MCP Events, by which a server tells a client that something happened, is to be looked at again once it works with permissions bypassed, outlasts a cleared session, sets no limit on how many messages arrive without the person typing, and is supported by more than one of the four clients named above.
- **An interface for programs outside the suite, under `/api/`.** The path is reserved across the suite for such callers: nginx checks it with auth and answers 401 or 403 where elsewhere it would redirect to sign in, which a program can't follow. No sibling had such clients to write for, so `README.md` describes the interface in full and the landing page links to it. It says what `D04-http` says, and a change to one is a change to both.
- **Nothing emitted or accepted on the bus.** Messages go from one session to another, or from mailbox itself when a watched session ends, and no other service takes part. Messages from other services over the bus are left for a later release, and the bus is never the mailbox itself. The fragment has no lines for `/events` and `/declarations`, as other apps' have: mailbox itself answers them as not found.
- **No page beyond the three the suite asks of a service**, a landing page, an about screen and a not-found page. None shows a mailbox or a message. Agents and their client programs are the users, and they need none.
- **A wait is not paged.** An agent gets everything it has not confirmed in one answer, because each further request costs it context. The answer is written as it is read from the database, a batch at a time, so memory does not grow with the backlog.

## Accepted limits

- **A message is received once or not at all**, when the client confirms it before passing it on, as `D04-http` asks. mailbox hands it over until it is confirmed, so an answer lost on the way loses nothing, but a client that fails after confirming does not get it again.
- **Unread messages end with their session.** Neither the next session of that name nor the same session resumed gets them, and their senders are not told.
- **Going back a release and forward again leaves a few answers imprecise**, such as a 409 for a 410 or a missing exit signal. `D03-store` lists them under Recorded decisions.
- **A sender's address is what it registered, not proof of who sent it.** All agents of a user hold that user's tokens, and nothing in a request tells one from another.
- **A send repeated after a lost answer is a second message.** Nothing marks the two as one.
- **The wait of a client that vanished may stay open until its hold ends**, and keep its place among the waits. A client whose connection dies in silence learns of it only by TCP keepalive, which it sets on its own side.
- **An open wait may miss a change that is undone or used up at once**, as `D04-http` says under Wait. No message is lost by it.
- **mailbox doesn't warn of a database newer than itself.** After a rollback home and sessions pass on appkit's line that the database is ahead of the binary. mailbox starts and serves without it, because its standard error is kept for what ends it; `db status` shows the unknown migration.

## Left out on purpose

Threads, groups, broadcast, attachments, priorities, receipts, a way to send without waking, deleting messages that were received, messages that expire, and sharing sessions between users. The service is meant to be as simple as messaging can be, for agents first.

Nor is there a way to:

- take a held name by force, since its holder would lose its address to a newcomer. Reporting the holder over frees the name.
- end a watch early, or watch a name for whoever comes to hold it. A watch is on one session and ends with its signal or its watcher.
- have silence end a session, since a laptop that sleeps would end its agents.
- start an ended agent again or send its messages again. That is for its watcher to decide.
- delete old records: ended names and received messages are kept, and the file grows with use.

MCP Events and messages from other services are deferred; Departures from the suite says why.

## Bounds

Nothing in this document grows with use. The settings are six numbers, no command has more than two arguments, and the operating system bounds the length of a refused one, which is repeated whole. The report of `db status` has one line for each migration, so it grows with releases and not with messages. What a call of the interface holds at once is in `D04-http`, and what settling the records at a start holds in `D03-store`.

## REQUIREMENTS

- R-I6T4-MHQZ: The module's root package, imported from the path `github.com/ikigenba/ikigenba/mailbox` with the package name `mailbox`, MUST export `func Assets() fs.FS`, `func Etc() fs.FS` and `func Migrations() fs.FS`, each returning, whatever the working directory, a file system whose root directory holds the files of `assets/`, `etc/` and `migrations/` respectively.
- R-3JMB-HCV5: The `internal/settings` package MUST export `type Settings struct { DrainSeconds, HoldSeconds, SilentSeconds, HeaderSeconds, LastEventsSeconds, MaxWaits int }` and `func Read(lookup func(key string) (string, bool)) (Settings, error)`.
- R-3KU7-V4LU: `settings.Read` MUST take `DrainSeconds` from `DRAIN_SECONDS`, `HoldSeconds` from `MAILBOX_HOLD_SECONDS`, `SilentSeconds` from `MAILBOX_SILENT_SECONDS`, `HeaderSeconds` from `MAILBOX_HEADER_SECONDS`, `LastEventsSeconds` from `MAILBOX_LAST_EVENTS_SECONDS` and `MaxWaits` from `MAILBOX_MAX_WAITS`, a variable that is unset or empty giving 5, 1800, 3600, 10, 1 and 200 respectively.
- R-3NA0-MO38: `settings.Read` MUST accept a value that is set and not empty only when it is a whole number in decimal digits, from 1 to 3600 for `DRAIN_SECONDS`, 1 to 3500 for `MAILBOX_HOLD_SECONDS`, 1 to 31536000 for `MAILBOX_SILENT_SECONDS`, 1 to 3600 for `MAILBOX_HEADER_SECONDS`, 1 to 3600 for `MAILBOX_LAST_EVENTS_SECONDS` and 1 to 10000 for `MAILBOX_MAX_WAITS`, and otherwise return an error whose text holds the variable's name and the value.
- R-ICWM-JCGG: The `internal/cli` package MUST export `type Process struct { Args []string; LookupEnv func(key string) (string, bool); Unsetenv func(key string) error; Pid int; Stdout io.Writer; Stderr io.Writer; Version string; Inherit func(fd uintptr) (net.Listener, error); Now func() time.Time; Sleep func(ctx context.Context, d time.Duration); After func(d time.Duration) <-chan time.Time; Rand io.Reader; Dir string; Banner func(u page.User) page.Banner; Sink telemetry.Sink }`, `page` and `telemetry` being appkit's packages, and `func Run(ctx context.Context, p Process) int`.
- R-IE4I-X475: The `internal/cli` package MUST export the untyped integer constants `ExitSuccess = 0`, `ExitServerFailed = 1` and `ExitUsage = 2`, and the string constant `Usage`, the help text, a non-empty copy constant whose last byte is a newline.
- R-IFCF-AVXU: With an empty `Dir`, `Run` MUST do as with the process's working directory, and with a nil `Sink` as with the sink `telemetry.NewSocketSink` returns.
- R-IGKB-ONOJ: When `Args` is empty and `settings.Read` refuses what `LookupEnv` gives, `Run` MUST write to `Stderr` `mailbox: ` and that error's text, create nothing under `Dir`, and return `ExitUsage`.
- R-IHS8-2FF8: When `Args` is exactly `["--version"]`, `["manifest"]` or `["--help"]`, `Run` MUST write exactly `p.Version + "\n"`, `Manifest` or `Usage` to `Stdout`, nothing to `Stderr`, and return `ExitSuccess`.
- R-IJ04-G75X: When `Args` is exactly `["db", "status"]`, `Run` MUST write to `Stdout` exactly what appkit's `db.Status` writes for `state/mailbox.db` under `Dir` and the root package's `Migrations()`, and return `ExitSuccess` with nothing on `Stderr`, or, when that returns an error, write `mailbox: ` and its text on one line, newlines as spaces, to `Stderr` and return `ExitServerFailed`.
- R-IK80-TYWM: On any `Args` but none, `--version`, `manifest`, `--help` and `db status`, `Run` MUST write to `Stderr` `mailbox: `, a message that holds as given the first argument it does not take, which is `db` when that stands alone, an empty line and further detail that does not hold `Usage`, write nothing to `Stdout`, and return `ExitUsage`.
- R-ILFX-7QNB: The `internal/cli` package MUST export the string constants `Manifest` and `NginxConf`, the bytes of `manifest.toml` and `nginx.conf` in the root package's `Etc()`, `NginxConf` being `"proxy_read_timeout 3600s;\n"`.
- R-IMNT-LIE0: `cli.Manifest` MUST be a TOML document that holds exactly these keys and values: at the top `app = "mailbox"`, `description` the one line that is `pages.Description` (`D02-serve-and-pages`), `default = false`, `mcp = false`, `guests = false` and `secrets = []`; in `[database]` `engine = "sqlite"` and `path = "state/mailbox.db"`; in `[resources]` `memory_max = "128M"`; and in `[home]` `group = "core"`.
- R-IHIL-D2R0: The `mailbox` binary MUST behave as `cli.Run` does given the binary's arguments, environment, process id, output streams and inherited descriptors, the real clock, what `String` returns for appkit's `version.Read()` as `Version`, the `Banner` method of `page.New(pages.ServiceName, version.Read())` as `Banner`, an empty `Dir`, a nil `Sink`, and a context that `SIGTERM` or `SIGINT` cancels with a cause whose text is that signal's name, and exit with the code `Run` returns; so that, served on an inherited socket, it answers a signed-in user's `POST /api/register` (`D04-http`) with 200 and their `GET /about` with a page that holds the release and the commit of `version.Read()`, and `state/mailbox.db` is then under its working directory.
