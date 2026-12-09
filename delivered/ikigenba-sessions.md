# sessions — the time ledger of agent sessions

This document describes one new ikigenba service, `sessions`, and the client command that feeds it. Every agent session a person runs, in Claude Code, Codex CLI or Grok CLI, becomes rows in the stack on the host they work against: when each turn happened, where, in which tool, with which model, and how many tokens, and nothing that was said. From those rows the service computes how much of a person's attention each kind of work took, which is the denominator of the business's top measure, recurring income per person-hour, and the headline of the delivery pillar beneath it. Decided with the owner on 2026-11-01 in a KPI discussion in the biz folder; the KPI framing itself is not yet written into `/mnt/projects/biz/docs/` and is deferred below. The rules it keeps are `/mnt/projects/biz/docs/dashboards.md`, `engagement.md` and `platform.md`; where this document and those disagree, those win. How it is built is the delivering agent's. `ikigenba-sessions-decisions.md` will be the delivery log. Not yet delivered.

## Why

The business claims that a very small team delivers what used to take a large one, and that the loop measuring how we build is the core of the business. The one input that claim turns on, hours of a person's attention, is recorded nowhere. The first rsi cycle (`rsi/2026-10-13.md` in the ikigenba repo) reconstructed one delivery's time from 205 Claude transcripts and 475 Codex rollouts by hand, and found the owner away or idle for a quarter of the wall time and waiting on builds for nearly half. That measurement cannot be repeated every week by hand, and a KPI that is measured once is a story, not a KPI.

Nearly all of the owner's working time passes through an agent, in Claude Code locally and over SSH, Codex CLI and Grok CLI, all on machines the owner controls, never through a browser session. So the session files those tools write are close to a complete ledger of the business's working time. Each file carries a session id, a working directory, a timestamp on every turn, the model, and token counts; checked 2026-11-01 for all three tools. What the business works on is already sorted by folder, biz for planning, the ikigenba and sites-root repositories for building, channel and intro-video for publishing, and the owner will keep shaping how they work so the folder says what the work was. A folder rule and the first command of a session therefore give the kind of work for free, with no tagging at the moment of work.

The same ledger is product. A customer stack that runs ikigenba records its office's sessions on its own host, and the customer sees where their people's agent time goes by kind, which is close to the KPI material the standing fee runs on (`engagement.md`, The standing fee). Nothing leaves their host, which keeps the promise that the only thing leaving a customer's stack is a usage count.

## Outcomes

### The service

1. **`sessions` is a suite app** built on appkit like the rest: one binary behind the host's nginx, identity from `auth`, its trail to `telemetry`, its tools on the MCP gateway, and a page on `home`. It ships in the suite and runs on every space the suite is deployed to, so a customer stack has its own and our stack has ours.
2. **It stores turns, not transcripts.** A turn is one record: the session it belongs to, the parent session when the tool ran it as a subagent of another, the host and the person who pushed it, the working directory, the tool (Claude Code, Codex CLI or Grok CLI), the model, the moment it happened, whose turn it was (the person, the agent, or a tool result), and the token counts the tool reported, split as the tool splits them (input, cached input, output, reasoning). No text of any prompt, answer, thought, tool call or tool result is ever stored, with one exception: when a session's first prompt is a command, the command name and its argument are kept, so a `/deliver` session can be tied to the decisions document it delivered. A session is the set of its turns plus what is derived from them.
3. **The person is an ikigenba account.** Rows are written as the account whose token pushed them, never as a free-text login name. A person sees their own sessions; the space's operators see everyone's.
4. **Attention is derived, not pushed.** For every turn of the person's, the time since the agent last answered, or since the session began, capped at an away limit, is that turn's attention. A session's attention is the sum; a headless run, which has one prompt and no later turn of the person's, has none. The away limit is a setting of the service, fifteen minutes to start, and changing it recomputes every figure, because the turns are kept. Wall time, agent time and token totals are derived the same way, and subagent sessions roll up into the session that ran them.
5. **Cost in dollars is derived from a price table** held by the service: a price per million tokens of each kind, per model, with the date it took effect. Tokens are stored; dollars are computed, so a price change or a new model never touches a row. The table is edited through tools and starts with the models the three tools use today.
6. **Kind is derived from a rule table** held by the service and edited through tools. A rule matches a host, a working directory prefix, and optionally the first command, and names a kind; the most specific match wins, and a session that matches nothing is `untagged`. Our stack's first table has six kinds: `plan` for the biz folder, `build` for the ikigenba and sites-root repositories and their worktrees, `publish` for the channel and intro-video folders, `operate`, `sell`, and `customer`, the last three with no rule yet, since the folders that would carry them do not exist. The untagged share is a number the page shows, so a rule set that has stopped matching how the owner works is seen, not silent.
7. **Tools, for scripts and agents alike:** push a batch of turns and learn, per session, the latest turn the service already holds, so a pusher can resume without local state; list sessions by period, person, kind, tool, host and first command, with each session's derived figures; total attention, wall, agent time, tokens and dollars by week or month, grouped by kind, person, tool or first command, so a delivery's cost is one call; read and edit the kind rules and the price table; read and set the away limit. Every tool answers data; the page and any dashboard present it.
8. **Pushes are idempotent.** A turn pushed twice is one turn. A batch may hold hundreds of turns from many sessions, and a session still running may be pushed in pieces as it grows.
9. **The page on `home`** shows the business total for this week and the last eight by kind, with the untagged share, and nothing per person. It is read-only; every change goes through a tool.
10. **Every write is an event in telemetry,** as for every service.

### The pusher

11. **The pusher is a separate client command,** not a service, not part of opsctl, and not an agent. It runs on machines that are not spaces, the owner's laptop first, and as an unprivileged user in their own home on hosts, with no sudo, so it can be neither host-side nor privileged. It parses three third-party formats that change on their own schedule, so it is versioned and released on its own cadence, independent of the suite. Its name is the delivering agent's and recorded in the log.
12. **It reads one person's files and pushes to one stack.** It finds the session files of Claude Code, Codex CLI and Grok CLI in the home it runs in, parses them into turns as outcome 2 describes, asks the service what it already holds, and pushes what is new. It never changes or removes a session file; the raw transcripts stay where the tools wrote them, for the rsi cycles that do need their content and read them in place. Its target is the stack of the host it runs on, or, on a machine that is not a space, the space it is configured with. It never knows whose stack it writes to.
13. **It authenticates as the person** with the personal access token `auth` already issues, the same kind `repos` accepts from the shell. No new credential mechanism.
14. **It runs on a user-level timer** every five minutes and on demand, under the person's own account. A machine that was off catches up on its next run. A failed push leaves the service unchanged and is retried next run.
15. **It ships with the suite,** so opsctl installs it on a host at initialization and the timer is enabled for every account `accounts` creates; and it installs by hand on a laptop, with a documented command for the configuration it needs: the space and the token.

### Everything else

16. **Nothing else changes:** no other app, the release and deploy path, backups, and every host rule not named above.
17. **It ships as the next suite release, deployed to `us`.** The release before it runs beside it as the rolling rule requires.

## Prerequisites

A space running the current suite, our admin SSH to it, and a personal access token for the owner's account on `us`. The owner's laptop has session files from all three tools going back to September 2026, which are the first data.

## Finish line

The next suite release is on `us`. The pusher is installed on the owner's laptop and has pushed every Claude Code, Codex CLI and Grok CLI session on it, including the session this document was written in, with no prompt or answer text on `us` beyond the first command of each session that began with one. Through the gateway an agent asks for the week of 2026-10-13 and gets attention, wall, agent time, tokens and dollars for the `/deliver ~/Documents/ikigenba-pagination.md` session that rsi cycle one measured by hand, with its Codex subagents rolled up; its wall time agrees with the cycle file's 8h15m. The owner reads the current week's attention by kind on the page, judges it against their own sense of the week, and the report records both the figure and the owner's verdict. A second push changes nothing. A rule added through a tool moves the matching sessions to their kind without a push. The away limit is changed and the figures move. The report gives the pusher's name, how long the first full push took, the row count on `us`, the untagged share, and the price table as shipped.

## Deferred

- **The KPI framework in the biz folder.** The top ratio, the four pillars (demand, delivery, customer value, economics) and the headline under each were agreed in the same discussion and are not yet written into `/mnt/projects/biz/docs/`. Written with the owner, not by this delivery.
- **Per-person views.** The service stores per-person rows and the page shows the business total. How a colleague's time is shown, and to whom, is decided with the profit-sharing terms, not here.
- **A dashboard over the service** on spakit, when the page is no longer enough.
- **The per-delivery measures** of the delivery pillar beyond cost: rework share, owner interventions per delivery, the spread of hours per step. Each is a later change to this service once the ledger has a few deliveries in it.
- **Folder conventions for `sell` and `operate`.** The owner will set where selling and operating work happens; the rules follow.
- **Customer stacks.** The design holds for them without change, and the monthly pull that collects metered usage from each stack (`engagement.md`) will also collect our own people's totals by kind from stacks they worked on. Both wait for the first customer.
- **Hosts without ikigenba.** An engagement may never need the stack; on such a host the pusher has nowhere to push and our people's time there is a known gap in the ledger, accepted.
- **Work that passes through no agent,** recording video chiefly. Small, and noted rather than tracked.

## Rejected

- **Pushing the session files themselves.** They are large, cycle one alone was 680 transcripts, and they hold every file read and every customer's data touched. Turns without content are small, honest about what leaves a machine, and enough for every figure named here.
- **Computing attention in the pusher.** Then the away limit lives in every installed copy and a change means re-pushing. The turns are kept and the service derives.
- **Pulling from hosts instead of pushing.** A laptop is off when a server-side schedule fires; the machine with the files knows when it has new ones.
- **A REST endpoint for the pusher.** A tool call is already one HTTP POST of JSON with credentials, as `dashboards.md` records; a service's tools are its only API and the first exception would be a second surface to keep compatible. The pusher wraps the call in the JSON-RPC envelope and is done.
- **Pushing through `webhooks`.** That path is for things that cannot speak MCP, such as the site's tracking page.
- **Putting the rows in `telemetry` or `ledger`.** Telemetry is the suite's own request tracing with read-only tools; ledger is the chart of accounts.
- **A pusher running as root reading every home.** It runs as each person, needs no privilege, and the token says who pushed.
- **A language model to classify sessions.** Rules on folder and command can be read and argued with; a model can be added later for what the rules leave untagged.
- **One pusher inside the Claude Desktop or server side of the SSH environment.** The owner uses none of the browser or desktop sessions, so client-side files are complete.
- **The name `worklog`.** `sessions` says what the rows are, and the collision with the sign-in session in `auth` is carried by context.
