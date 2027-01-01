# D12-on-a-space

What scheduler brings to a space: its manifest, its nginx fragment, and what it expects of the host.

opsctl reads `etc/manifest.toml` on a space and the sandbox reads it on a developer's machine; `scheduler manifest` prints the same text (`D02-cli`). The settings are in `[env]`, so changing one is a release; `AGENTS.md` says how, and what a change leaves behind. Each value has to be one a start accepts (`D01-layout-and-run-seam`), or the scheduler refuses to start. The description is for people and agents to read, so its words are the source's and no requirement fixes them.

## Who gets through nginx

The manifest lets guests through (`guests = true`): nginx passes a request without a credential to the scheduler with no identity headers, but not at `/mcp` or `/api/`, which always take a credential. It sets `X-Real-IP` to the client's address. That is how a guest reaches the old addresses that forward to the owner's site (`D09-pages`): their paths need nothing of their own here.

The table `[pages]` names the one other origin whose pages may call the scheduler, the owner's site, and the path they may call, `/visitor/` (`D14-visitor-calls`). opsctl and the sandbox make of it what nginx tells browsers: at that path it answers their preflight requests, grants that origin and no credentials, asks auth nothing, and passes the client's address as `X-Real-IP` and no identity. The calendar file is below that path too, so its link opens for anyone who has it. Everywhere else a browser keeps the site's pages out, the owner's screen and `/mcp` among them. The origin has to be that of `SCHEDULER_SITE_URL`, or nobody can book; both stand in the one requirement that fixes the manifest, so they change together.

The fragment answers the bus's two paths, `/events` and `/declarations`, 404 at the public name. Only the events app asks there, over the host's socket (`D03-serve`), and nothing outside the host should.

## What nginx does with an answer

nginx writes each request's address, its query included, in the host's access log. So the log holds the secrets in the scheduler's own old addresses, whenever a link from an earlier release is opened, and of the calls only that of the calendar file, whose secret a browser can send in no other way. The secret in a link sent now comes after a `#` and is in no log.

nginx gives up on an answer after its default 60 seconds, and the fragment does not change that: a Confirm, the longest work there is, ends inside them. It waits for Gmail's answer until at most 45 seconds after it began, and may then take the event off the calendar again (`D07-calls`), one deletion of at most ten seconds (`D06-google`). A Confirm that first waits for another to finish can take longer; its visitor's page then gets nginx's failure while the Confirm goes on, and pressing again finds how it ended.

## Secrets and Google

The standing Meet link, which only calls without a link of their own still use (`D08-mails`), and the Google key are in `secrets`, as `SCHEDULER_MEET_URL` and `SCHEDULER_GOOGLE_KEY`: opsctl delivers them on a space from the secrets the operator pushes, and the sandbox reads its own from the developer's secret store. They are there because the repository is public, the link lets anyone ask to join the owner's calls, and the key lets its holder act in Google as the owner. Neither value is ever written in this repository.

Before visitors see an open time, the owner's Workspace domain must allow the service account the two scopes `D06-google` names. `AGENTS.md` says how that access is made, what can stop it, and how the key is replaced or shut off.

In a sandbox the app is the same, but its Google is a stand-in and its key a throwaway one (`D13-sandbox`). What turns the stand-in on, `IKIGENBA_SANDBOX`, is a variable the sandbox gives every app; neither this manifest nor opsctl gives it, so a space has the real Google.

What no test here can prove is checked with real accounts on the space; `AGENTS.md` lists it under Live tests, and under Deploy what the operator does before the app works.

## REQUIREMENTS

- R-SFTV-BUKG: The `internal/cli` package MUST export the string constants `Manifest` and `NginxConf`, the bytes of `manifest.toml` and `nginx.conf` in the root package's `Etc()`, `NginxConf` being `"location = /events { return 404; }\nlocation = /declarations { return 404; }\n"`.
- R-SH1R-PMB5: `cli.Manifest` MUST be a TOML document that holds exactly these keys and values: at the top `app = "scheduler"`, `description` a string on one line that is not empty, `default = false`, `mcp = true`, `guests = true` and `secrets = ["SCHEDULER_GOOGLE_KEY", "SCHEDULER_MEET_URL"]`; in `[env]` `SCHEDULER_OWNER_NAME = "Michael Greenly"`, `SCHEDULER_OWNER_EMAIL = "mike@michaelgreenly.dev"`, `SCHEDULER_OWNER_PHONE = "(218) 380-7803"`, `SCHEDULER_HOURS = "9-17"`, `SCHEDULER_DAYS = "monday-friday"`, `SCHEDULER_TIME_ZONE = "America/Chicago"`, `SCHEDULER_GOOGLE_ACCOUNT = "mike@michaelgreenly.dev"`, `SCHEDULER_NOTICE_DAYS = "2"`, `SCHEDULER_REQUESTS_PER_HOUR = "5"`, `SCHEDULER_MAX_HOLDS = "5"`, `SCHEDULER_EMAILS_PER_DAY = "30"` and `SCHEDULER_SITE_URL = "https://michaelgreenly.dev/schedule/"`; in `[database]` `engine = "sqlite"` and `path = "state/scheduler.db"`; in `[resources]` `memory_max = "128M"`; in `[home]` `group = "application"`; and in `[pages]` `origin = "https://michaelgreenly.dev"` and `path = "/visitor/"`.
