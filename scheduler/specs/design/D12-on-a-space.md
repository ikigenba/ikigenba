# D12-on-a-space

What scheduler brings to a space: its manifest, its nginx fragment, and what it expects of the host.

The manifest lets guests through (`guests = true`), so nginx passes a request without a credential to every path but `/mcp`, with no identity headers, and sets `X-Real-IP` to the client's address, as for campaigns. The fragment answers the bus's two paths 404 at the public name, as sessions' does.

That is how a guest reaches the calendar file (`D14-visitor-calls`) and the old addresses that forward to the owner's site (`D09-pages`): their paths need nothing of their own here.

The table `[pages]` names the one other origin whose pages may call the scheduler, the owner's site, and the path they may call, `/visitor/` (`D14-visitor-calls`). opsctl and the sandbox make of it what nginx tells browsers: at that path it answers their preflight requests, grants that origin and no credentials, asks auth nothing, and passes the client's address as `X-Real-IP` and no identity. Everywhere else a browser keeps the site's pages out, the owner's screen and `/mcp` among them.

nginx writes each request's address, its query included, in the host's access log. So the log holds the secrets in the scheduler's own old addresses, whenever a link from an earlier release is opened, and of the calls only that of the calendar file, whose secret a browser can send in no other way. The secret in a link sent now comes after a `#` and is in no log.

nginx gives up on an answer after its default 60 seconds, and the fragment does not change that: a Confirm, the longest work there is, ends within 50 (`D06-google`). One that first waits for another to finish (`D07-calls`) can take longer; its visitor's page then gets nginx's failure while the Confirm goes on, and pressing again finds how it ended.

The settings are in `[env]`, so changing one is a release; `AGENTS.md` says how, and what a change leaves behind. The standing Meet link, which only calls without a link of their own still use (`D08-mails`), and the Google key are in `secrets`, as `SCHEDULER_MEET_URL` and `SCHEDULER_GOOGLE_KEY`: opsctl delivers them on a space from the secrets the operator pushes, and the sandbox reads its own from the developer's secret store. They are there because the repository is public, the link lets anyone ask to join the owner's calls, and the key lets its holder act in Google as the owner. Neither value is ever written in this repository.

Before visitors see an open time, the owner's Workspace domain must allow the service account the two scopes `D06-google` names. `AGENTS.md` says how that access is made, what can stop it, and how the key is replaced or shut off.

In a sandbox the app is the same, but its Google is a stand-in and its key a throwaway one (`D13-sandbox`). What turns the stand-in on, `IKIGENBA_SANDBOX`, is a variable the sandbox gives every app; neither this manifest nor opsctl gives it, so a space has the real Google.

What no test here can prove is checked with real accounts on the space; `AGENTS.md` lists it under Live tests, and under Deploy what the operator does before the app works.

## REQUIREMENTS

- R-8QGI-W7EV: The value of `cli.Manifest` MUST be exactly these lines, each ended by one line feed: `app = "scheduler"`, `description = "Lets visitors schedule a video call with the owner."`, `default = false`, `mcp = true`, `guests = true`, `secrets = ["SCHEDULER_GOOGLE_KEY", "SCHEDULER_MEET_URL"]`, an empty line, `[env]`, `SCHEDULER_OWNER_NAME = "Michael Greenly"`, `SCHEDULER_OWNER_EMAIL = "mike@michaelgreenly.dev"`, `SCHEDULER_OWNER_PHONE = "(218) 380-7803"`, `SCHEDULER_HOURS = "9-17"`, `SCHEDULER_DAYS = "monday-friday"`, `SCHEDULER_TIME_ZONE = "America/Chicago"`, `SCHEDULER_GOOGLE_ACCOUNT = "mike@michaelgreenly.dev"`, `SCHEDULER_NOTICE_DAYS = "2"`, `SCHEDULER_REQUESTS_PER_HOUR = "5"`, `SCHEDULER_MAX_HOLDS = "5"`, `SCHEDULER_EMAILS_PER_DAY = "30"`, `SCHEDULER_SITE_URL = "https://michaelgreenly.dev/schedule/"`, an empty line, `[database]`, `engine = "sqlite"`, `path = "state/scheduler.db"`, an empty line, `[resources]`, `memory_max = "128M"`, an empty line, `[home]`, `group = "application"`, an empty line, `[pages]`, `origin = "https://michaelgreenly.dev"`, `path = "/visitor/"`.
- R-676I-EN90: `settings.Read` MUST accept the values of the manifest's `[env]` together with a `SCHEDULER_MEET_URL` of `https://meet.example.com/abc-defg-hij` and a `SCHEDULER_GOOGLE_KEY` that `google.ParseKey` accepts.
- R-LCSD-BCS0: The `internal/cli` package MUST export `const NginxConf = "location = /events { return 404; }\nlocation = /declarations { return 404; }\n"`, and the contents of `nginx.conf` in the root package's `Etc()` MUST be exactly its bytes.
