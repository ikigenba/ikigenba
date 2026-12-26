# D12-on-a-space

What scheduler brings to a space: its manifest, its nginx fragment, and what it expects of the host.

The manifest lets guests through (`guests = true`), so nginx passes a request without a credential to every path but `/mcp`, with no identity headers, and sets `X-Real-IP` to the client's address, as for campaigns. The fragment answers the bus's two paths 404 at the public name, as sessions' does.

The settings are in `[env]`, so changing one is a release; `AGENTS.md` says how, and what a change leaves behind. The Meet link is in `secrets` as `SCHEDULER_MEET_URL`: opsctl delivers it on a space from the secrets the operator pushes, and the sandbox reads it from the developer's secret store. It is there because the repository is public and the link lets anyone ask to join the owner's calls. Its value is never written in this repository.

Before visitors see an open time, each of the two accounts must have a Google connection in connections with the scopes `D06-google` names, and its owner must have opened scheduler once since the first start, which is how it learns their user id. The owner's screen names whichever is missing.

In a sandbox the app is the same, and its accounts are the ones the settings name; without their connections it runs and shows every time taken.

What no test here can prove is checked with real accounts on the space; `AGENTS.md` lists it under Live tests, and under Deploy what the operator does before the app works.

## REQUIREMENTS

- R-LACK-JTAM: The value of `cli.Manifest` MUST be exactly these lines, each ended by one line feed: `app = "scheduler"`, `description = "Lets visitors schedule a video call with the owner."`, `default = false`, `mcp = true`, `guests = true`, `secrets = ["SCHEDULER_MEET_URL"]`, an empty line, `[env]`, `SCHEDULER_OWNER_NAME = "Michael Greenly"`, `SCHEDULER_OWNER_EMAIL = "mike@michaelgreenly.dev"`, `SCHEDULER_OWNER_PHONE = "(218) 380-7803"`, `SCHEDULER_HOURS = "9-17"`, `SCHEDULER_TIME_ZONE = "America/Chicago"`, `SCHEDULER_CALENDAR_ACCOUNT = "mike@michaelgreenly.dev"`, `SCHEDULER_SENDING_ACCOUNT = "bot@michaelgreenly.dev"`, `SCHEDULER_REQUESTS_PER_HOUR = "5"`, `SCHEDULER_MAX_HOLDS = "5"`, `SCHEDULER_EMAILS_PER_DAY = "30"`, an empty line, `[database]`, `engine = "sqlite"`, `path = "state/scheduler.db"`, an empty line, `[resources]`, `memory_max = "128M"`, an empty line, `[home]`, `group = "application"`.
- R-LBKG-XL1B: `settings.Read` MUST accept the values of the manifest's `[env]` together with a `SCHEDULER_MEET_URL` of `https://meet.example.com/abc-defg-hij`.
- R-LCSD-BCS0: The `internal/cli` package MUST export `const NginxConf = "location = /events { return 404; }\nlocation = /declarations { return 404; }\n"`, and the contents of `nginx.conf` in the root package's `Etc()` MUST be exactly its bytes.
