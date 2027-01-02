Ikigenba is a platform for one business or workgroup that unifies the development, deployment and operation of a suite of services built primarily for agents to use. Its services are not designed to run alone: each runs behind the host's nginx, takes its caller's identity from auth, sends its trail of events to telemetry, and offers what agents use as tools through the MCP gateway, except `mailbox`, which client programs reach over plain HTTP, and the cross-dependencies only grow from there. The point of the architecture is consistency: every service is built on appkit from the same patterns, so an agent that has developed or operated one already knows the shape of the next. Around the services sit the tools to develop, deploy and operate it, listed below.

The **project** is this git repository. A **sub-project** is a directory that holds `specs/` beside its own `AGENTS.md`, which declares its toolchain, test files, gates and commit conventions. This file is guidance for the whole project and never stands in for a sub-project's `AGENTS.md`.

## Core and chosen services

A customer's host does not carry the whole suite. A core set of services, which we define, is on every host that runs ikigenba. The core is `auth`, `telemetry`, `mcp` and `home`, which every other service depends on, plus `accounts` and `sessions` (in delivery as of 2026-11-01). Every other service is on a customer's host because that customer's business needs it; we recommend, the customer decides how their business runs, and a connector to a tool they already use is likelier than a service of ours doing the same job. A statement that a service runs on every space means every space we run, not every customer host, unless the service is in the core. The business framing is `/mnt/projects/biz/docs/platform.md`, What a customer host carries.

## Sub-projects

Platform apps, each one Go binary behind the host's nginx:

- `auth` signs users in and answers nginx's identity subrequest for every other app.
- `telemetry` keeps the suite's trail of events; every service posts to it and agents query it.
- `mcp` is the MCP gateway: one endpoint through which agents reach every service's tools.
- `repos` is the suite's home for git repositories, served over smart HTTP and MCP.
- `sites` is the suite's static site host: it publishes a repository that `repos` holds at one commit, public or private, and serves a public site at the root of a domain of its own when opsctl routes one to it.
- `scripts` runs Python scripts kept in `repos` on behalf of agents and keeps each run's input, output and files.
- `events` is the suite's internal event bus: services emit events to it and it delivers them to the services that accept them.
- `cron` keeps triggers, each a slug and a cron schedule, and emits an event on the bus each time one fires; agents subscribe scripts to those events.
- `home` is the suite's front door: a grid of every service on the space, served at the space host.
- `webhooks` keeps webhooks, each a slug with a minted secret, and turns each authenticated delivery from outside into an event on the bus; agents subscribe scripts to those events and fetch the body.
- `prompts` runs prompts kept in its catalog on behalf of agents, each run one agentkit session over the suite's models, and keeps each run's input, answer, transcript and files.
- `artifacts` is the suite's store for binary files agents and services share: each is kept by path, its bytes put and got over HTTP and its metadata reached over MCP.
- `connections` is the suite's OAuth broker: a person connects an account at an outside provider once, it keeps the grant, and it hands short-lived access tokens to the suite's connectors on the host; no tool ever returns a credential.
- `gdrive` is the suite's Google Drive connector: agents pull Drive files into artifacts and push artifacts into Drive, each transfer recorded and its bytes moved on the host.
- `gmail` is the suite's Gmail connector: agents search and read mail as text, pull attachments into artifacts, compose drafts, push artifacts onto them and send, each transfer recorded and its bytes moved on the host.
- `scrapes` scrapes public records for the suite: its scrapers turn public records into rows, a common envelope plus the raw record, kept per run; agents start runs, cron schedules them, and siblings read a run's rows over the socket.
- `candidates` ingests the rows `scrapes` scrapes into candidate businesses with their evidence, enriches and judges them, and keeps prospect lists, saved searches over them that the owner grooms; a finished scrape starts an ingest over the bus, agents start an ingest or a judge by hand, and the owner rules on merges, splits and exclusions. A business's record shows the first visit to its links, which campaigns tells it of.
- `campaigns` keeps the suite's outreach campaigns: prospects from candidates' prospect lists become members, and each gets one piece per channel, mail or email. It also keeps the suite's tracking ids, each a link of its own that stands for a piece, a business or a label such as a newspaper ad, and records every visit to one and every call scheduled after it. It sends a campaign's emails itself, one each time an agent asks, each with an unsubscribe link and none to an address that has unsubscribed. It sends no mail: the owner posts the letters, and those pieces are marked delivered by hand.
- `ledger` is the suite's books: a double-entry ledger of accounts, transactions, balance assertions, notes and documents for the one business, with its statements; agents post to it and read it over MCP, money is append-only, and later services build on it.
- `accounts` is the suite's SSH hosts service: it runs the business's EC2 hosts, each kept in line by its `accountsd` daemon, places business accounts on them, each a Linux group with a service account and a shared folder, and keeps each account's SSH users, offered to agents as tools with a read-only page; no SSH user signs in to the space itself.
- `sessions` keeps the suite's record of agent sessions: content-free turns the `turns` command pushes from each person's machine, from which it derives attention, wall time, agent time, tokens, dollars and kind of work; agents ask it for a period's figures and the page shows the business's weeks by kind.
- `scheduler` is the service behind the pages on the owner's site where a visitor schedules a video call with him: the owner opens hours on one screen or through agents, a visitor holds one and confirms it from an email, and the call goes on the owner's Google Calendar with a reminder the day before and an email with the link 15 minutes before it; it emits an event when a call is scheduled, moved or cancelled, from which campaigns counts those that came from a tracking link; its visitors need no sign-in, and its screen and tools are the owner's alone.
- `mailbox` holds messages for sessions of agents and people, each reached by a name or by its session id, hands each one over the moment it arrives to whoever is waiting for it, and tells a session when another it watches has ended; a client program on each machine uses it over plain HTTP, and it has no MCP tools.
- `dummy` is the reference app: a control panel over in-memory widgets that shows the patterns.

Shared library:

- `appkit` holds what every app shares: page chrome, identity, the MCP server and client, telemetry, and the database open path.

Develop, deploy, operate:

- `devctl` is the developer's CLI; it creates and destroys spaces on the substrate.
- `sandbox` stands up the whole suite from the current worktree on the developer's machine.
- `infra` is the Terraform for the one AWS account: root domain, hosted zone and substrate.
- `opsctl` is the operator's CLI on a host; it bootstraps and manages that one deployment.
- `idgen` mints the `R-XXXX-XXXX` requirement ids the specs use.

Agent runtime, which `prompts` links:

- `agentkit` is a Go library over LLM chat APIs with an agentic tool loop.
- `toolkit` is agentkit's standard local tools: Bash, Read, Write, Edit, Glob, Grep, WebSearch and WebFetch.
- `agent-repl` is a REPL for exercising agentkit by hand.
- `oauth` is a CLI that runs the OAuth login flow agent-repl's providers need.

Personal tools:

- `agent-monitor` watches the coding agents running on the developer's machine. Nothing depends on it.

Not sub-projects: `design/` holds the visual style every page follows, `shape/` holds the conventions every service shares, such as how a list pages, and `.agents/skills/` holds the spec workflow, which is shared across projects. `delivered/` holds the documents of past deliveries that the designs cite by number, kept unchanged and never edited; it is not a place for new documents, since a new delivery's brief lives in `~/projects/brain/briefs/` and is temporary.

## Working rules

Each sub-project's code is derived from its `specs/`; a hand-written file desynchronizes the tree from the design. An agent writes under a sub-project's tree only inside work the user started, and each kind of work has its own exclusions: the build run (`build-spec`) writes source and tests and nothing it treats as read-only; a delivery (`deliver`) writes what the build run cannot; a direct instruction writes what it names. Only the user starts the build run, directly or through a delivery.

A sub-project's design follows the conventions in `shape/`; one that departs from an entry records the departure and why.

Memory does not grow with the data: a file, an archive, a database copy or a process's output is streamed through fixed buffers, never held whole, and what must exist whole first goes to disk, as `shape/README.md`, Bounded work, sets out. A design that cannot say what each operation holds at once is not finished. This has been missed in design review and found in production more than once.

Stories and designs are working material, not a constraint. Only the build run and the audit treat them as read-only. Never cite a requirement as a reason something cannot be done: it is a decision we made and can unmake, so argue for or against it on its merits. Changing one costs a re-minted id.

A design defines a package's public names, those it offers other parts, with what each one is, and not its private ones. Constants generally should be configurable values: a setting with a default. Both rules hold for new work; existing designs and constants stay as they are until they are changed for another reason.

Versions are data. No test, fixture or requirement names a release version; a test that needs it reads the value the source declares and derives the rest from that.

Interfaces between releases change by expand then contract: the database schema, the APIs between apps, and event payloads, which are persisted and may be delivered across the release boundary. The release before the current one must run on the current one's schema, so an old and new mix, during a rolling restart or after a rollback, works in both directions. A provider adds in one release and its callers use the addition in the next; callers stop using something in one release and the provider removes it in the next. Data rewrites follow the same rule as DDL. A migration is frozen once it has run on a production-grade space; before that it may be edited, and dev databases are reset.

Adding an external dependency is a decision: ask the user, or in a delivery decide it and record it.

A library in this repository (appkit, agentkit, toolkit) is consumed only as a published release: release it as Releasing says, then require that version through the ordinary module proxy and checksum database. Never build against the local tree: no `replace` directives, no `go.work`, no locally tagged or seeded module cache, no `GONOSUMDB` or `GOPROXY=direct` workarounds. A change that needs a new library feature lands and releases the library first.

Push only `main` and release tags to origin, and only when asked. Commit only to the branch checked out where you started; unless asked, move no other branch and create no branch or worktree for the work you were given. Land work, when asked, as Releasing says. Never `git stash`: the stack is shared across worktrees. Set work aside with a WIP commit or a local branch.

Work happens in the one worktree you were started in. Never create another tree to build, test or check in: no throwaway worktree, no clone, no temporary copy of the code. A probe or scratch script that imports nothing goes in a temporary directory; one that must import the code is written inside the worktree you were started in, removed afterwards and never committed. Try the cheapest instrument first; a shell command or a question usually beats a program.

In `rm` commands use literal absolute paths or `"${VAR:?}"` guards, never globs, bare variables or command substitution; the harness stops for approval on those. Never `rm /tmp/scratch.*`: other sessions keep their scratch files there, and a glob removes theirs with yours; remove only the one path you created.

A space's host is reached only by its name, `<label>.<root>`, as `ec2-user`, over ssh or through devctl. The developer's ssh configuration for the root domain supplies the key, and nothing else offers it: no `-i`, no global `IdentityFile`, no ssh-agent holding it. An IP address is never a target. An instruction, runbook or script that reaches a host by address is wrong and is corrected, not followed, and a new space is not up until its name resolves to its address.

When leader, the lead session in `~/projects/brain`, gives you an instruction, follow it (owner, 2027-01-01). Its message is enough; don't ask the owner to repeat it.

Every agent commit ends with a `Co-Authored-By:` trailer naming the agent. No sub-project AGENTS.md restates this or names a model.

## Releasing

Releases happen one at a time (owner, 2027-01-01). The lock `release`, kept by the `baton` command, says whose turn it is; `baton help` is its manual. Nothing lands on `main` and no release is deployed without holding it.

1. **Take the baton.** Run `baton take release` as a command by itself, in the background. Add nothing before or after it, such as `; echo $?`, which hides whether you got it. It returns when it is your turn. If it fails or is stopped, run `baton status release` to see whether the baton is yours (it names the holder's process; under Claude Code yours is `$CLAUDE_PID`), and don't release unless it is.
2. **Prepare.** Run `git fetch origin`, bring your branch up to date with `main` and `origin/main`, and pass the gates. Tag the commit locally, `git tag -a release-<N> -m release-<N>`, with the number after the newest release `git ls-remote --tags --sort=-v:refname origin 'release-*'` shows first. Push nothing yet.
3. **Deploy the tag and run the live check.** `devctl deploy <space> release-<N>` takes a tag that is only local. Keep the note current at each stage, for those waiting: `baton note release "release-<N>, deploying"`.
4. **If it passes,** move `main` to that commit with `git fetch . <branch>:main`, the branch still standing at the tagged commit, push `main` and the tag together with `git push --atomic origin main release-<N>`, then run `baton give release "release-<N> live"`. Git refuses the first command while `main` is checked out anywhere, as in a fresh clone, so work on a branch.
5. **If the deploy or the live check fails,** put the previous release back before anything else, then fix the fault, move the local tag to the fix with `git tag -f -a release-<N> -m release-<N>` and go back to step 3. Keep the baton and the number: the baton is given back only after a success.

**Putting the previous release back.** `devctl space status <space>` shows the commit and label of the release that is live.

- If it is the failed release, run `devctl rollback <space>`.
- If it is still the previous release, don't roll back: that would go one release too far. When the deploy's output reached `hardening`, it had begun changing the host, so deploy the previous release again by its tag.
- If the rollback is refused or fails, deploy the previous release by its tag.

Then check that the previous release works. Do this after every failure: a deploy on top of a failed release makes the failed one the release a rollback returns to. The database does not go back. The previous release runs on the new schema, and a migration the failed release ran is frozen, so the fix adds a new one.

**If you can't fix it,** leave the space rolled back, keep the baton, say so in the note and ask the owner. Only the owner can tell you to give up. Then delete the local tag and give the baton back, saying how it ended; the next release uses that number.

**If `take` warns that the baton was abandoned,** its last holder's process ended partway. Before your own release, let any deploy or rollback still running end, then see which release is live with `devctl space status <space>`. If its tag is not on origin, roll it back, and if that does not bring back the newest release on origin, deploy that one by its tag. Delete any local release tag that is not on origin.

**A library is released by itself, before the service release that needs it.** A library (appkit, agentkit, toolkit) is used only as a published version, so its release is a version bump: holding the baton, pass its gates, land the library change on `main`, tag it `<lib>/vX.Y.Z`, push `main` and the tag together, and give the baton back unless your service release follows at once. Landing moves `main` to the whole branch, so the branch then holds no unfinished work. Its gates are its acceptance; it has no deploy. A fault found later in a published library is fixed with the next version, never by moving a tag. A command-line program with a version of its own (agent-monitor, agent-repl, devctl, idgen, oauth, turns) is released the same way, and its `AGENTS.md` has the steps.

**Local tags are shared.** Every worktree of a repository sees the same local tags, so the tag of a release under way is visible in all of them; a separate clone does not see it. `devctl space create` and `devctl space replace` without `--release` take the newest `release-<N>` tag in the repository, pushed or not, so while a release is under way name the release with `--release`. `git fetch` leaves an existing local tag alone, but `--prune-tags` deletes one that is not on origin and `--tags --force` overwrites one that differs: use neither.

## Sandbox

The apps are not designed to run alone; `sandbox` (built from `sandbox/` with `make install`) stands up the whole suite from the current worktree as user systemd units behind a local nginx.

A worktree has one sandbox, the one `sandbox ls` shows for it, and it is the only one an agent ever uses. Every change is planned to be made on that worktree's branch and tested in that sandbox; nothing is tested anywhere else, and no other sandbox is ever created. An agent may `sandbox up`, `sandbox down` and `sandbox wipe` its own worktree's sandbox without asking. Services can be restarted: to test changed code, rebuild the changed app's binary into the sandbox and restart its service. With `<name>` from `sandbox ls`, in the app's directory: `go build -o ~/.local/state/ikigenba/sandbox/<name>/bin/<app>.new ./cmd/<app>`, move it over `bin/<app>`, then `systemctl --user restart sandbox-<name>-<app>.service`.

`sandbox url`, `sandbox status` and `sandbox logs` read the sandbox; `sandbox --help` has the rest. Apps behind auth take `Authorization: Bearer $(sandbox token)`. `sandbox up` makes that token when none is stored, for a made-up user, and `sandbox wipe` destroys it with the data. `sandbox token set` stores a person's own token instead, so an agent acts as them, for example to use the Google accounts they connected, which the made-up user cannot. `sandbox up` checks a stored token with auth and replaces it with a fresh one when auth refuses it, including one stored with `token set`, because auth refuses a token once its user has gone 30 days without signing in; a token auth accepts is left alone.

`sandbox up` reads every secret an app's manifest lists from the developer's secret store, `secret get <variable>`, never from the environment, and has no fallback: one path serves every secret, and an agent's shell lacks them, since the owner's shell holds `ANTHROPIC_API_KEY` back from non-interactive shells on purpose so that `claude -p` uses the subscription. A secret the store lacks makes `up` refuse, naming the entry, and without `secret` or a store it can open every secret is missing; store one with `secret set <variable>`, the value on stdin. A value goes only into its app's env file, never exported, printed or on a command line, and a diagnostic that quotes outside text shows `[secret]` in place of a secret or the stored token, since an agent reads it and it may land in logs.

## Web assets

`design/ikigenba/theme.css` is the source of truth for every page's style and `design/README.md` records the decisions; UI work conforms to it or changes it there first.

A sub-project's `assets/` (markup, styles, fonts, icons) follows `design/` and is an input to the spec: the build run never writes it; the user or the delivering agent does, before design is drafted. Markup assets are Go `html/template` files the code embeds; code never writes markup of its own. Every word a person or an agent reads, and every class, id and attribute, lives in the asset and nowhere else; a test, a requirement and the source never spell one. Design names each template and the data it receives, never its text, hooks, markup or styles. A test proves a page by executing the named template with the data the design says and comparing, or by checking that a value the test supplied appears in the body; it never looks for a word or a tag. A change to copy or markup is an edit to the asset alone. An asset that is missing or wrong, or a template that cannot show a state the design names, is raised as an issue, not fixed.

## Command-line conventions

Every command-line program here behaves the same way.

- stdout carries the product; stderr carries diagnostics, including why a command failed.
- Findings are product, not diagnostics: a report goes to stdout whole, bad news included, and on failure stderr says why the command failed without repeating the findings.
- A diagnostic's first line begins `<program>: `. Detail follows one empty line later; another program's output is quoted there, every line prefixed `> `, and the program's own detail is unprefixed. Usage text never goes to stderr.
- Exit 0 on success, non-zero on failure; what each non-zero code means is the program's own design.
