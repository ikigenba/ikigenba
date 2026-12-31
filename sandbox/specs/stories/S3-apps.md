# Stories — apps

What `up` does with the checkout's apps: which directories it takes for apps, how it builds them, where each one runs, what each one is given, and every manifest or secret it refuses. The stories share one setting unless they say otherwise: the worktree is `/home/me/src/ikigenba/wip`, its sandbox is `wip` on port `7400`, its data is under `/home/me/.local/state/ikigenba/sandbox/wip/`, the developer is `me` with `XDG_CONFIG_HOME` and `XDG_STATE_HOME` unset, and the checkout holds two apps, `auth` and `dummy`, whose manifests are below. An app is an immediate subdirectory of the checkout root holding `etc/manifest.toml`; its directory name is the app's name, and its `main` package is `cmd/<app>/` inside it. Every other immediate subdirectory `cmd/<x>/` of an app is one of the app's extra commands, named `<x>`: `up` builds it as it builds the app, with the same `go build` settings, environment and working directory, right after the app's own build and in name order among the app's extra commands, and its binary lands beside the apps' at `<data>/bin/<x>`, staged and moved into place as theirs are and removed by `down` as theirs are. After a successful `up`, `<data>/bin/` holds exactly the programs that `up` built: the binary of an app or extra command gone from the checkout is removed. A failed build of an extra command is reported as the build of its app and has the same consequences. An extra command is only built: it has no unit, socket, route, env file or services entry, and `up` and `url` print nothing for it. Only an app has extra commands; a directory that is not an app is never built, whatever its `cmd/` holds. Every program `up` builds, app or extra command, has a name of its own; a name claimed by more than one program is refused while `up` checks the apps, before any manifest is read. When more than one name is claimed by more than one program, the first by program name is reported. Each app runs as a socket unit and a service unit, `sandbox-wip-<app>.socket` and `sandbox-wip-<app>.service`. Manifests are checked in app-name order, and `up` reports the first fault it finds and stops there. Every refusal in this group is found while `up` checks the checkout, before a port is taken and before anything is built, so nothing has changed: no app is built, no file, unit or registry entry is written (a sandbox not yet known stays unknown), nothing is started or restarted, and a sandbox that is already up keeps running its previous build unchanged. An app's secrets come from the developer's secret store, the one the `secret` command reads, and from nowhere else. Each secret a manifest lists has a source variable: the secret's own name, except that `GOOGLE_CLIENT_ID` has `GOOGLE_LOCALHOST_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` has `GOOGLE_LOCALHOST_CLIENT_SECRET`, for whichever app lists them; no other name is translated. The secret's value is that of the entry named for the source variable, which `up` reads by running `secret get <variable>`, once for each source variable some app's manifest lists, in name order, whichever and however many apps list it. `secret get` prints a value byte for byte, a value is commonly stored with one trailing line feed, and `up` drops exactly that one. The environment `sandbox up` runs with is never a source of secrets: a variable set there, whether named after a source variable or after a secret, is ignored. Secrets are read while `up` checks the checkout, after every manifest and before a port is taken.

`auth/etc/manifest.toml`:

```toml
app = "auth"
default = false
secrets = ["GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET"]

[env]
WORKSPACE_DOMAIN = "michaelgreenly.dev"

[database]
engine = "sqlite"
path = "state/auth.db"
```

`dummy/etc/manifest.toml`:

```toml
app = "dummy"
description = "Demo widgets to list and create"
default = false
mcp = true
secrets = []
```

The developer has stored, once, for every sandbox alike, an entry in their secret store for each of Google's two, typing `1234-abc.apps.googleusercontent.com` and `GOCSPX-example` at the prompts:

```
$ secret set GOOGLE_LOCALHOST_CLIENT_ID
$ secret set GOOGLE_LOCALHOST_CLIENT_SECRET
```

## A developer brings up every app the checkout holds

The checkout holds more than apps: other sub-projects, documentation, tools. `up` takes exactly the immediate subdirectories of the checkout root that hold `etc/manifest.toml`, and nothing else. A directory without one is not an app, whatever it holds, and a manifest deeper than one level down does not make an app either.

Command:

```
$ sandbox up
```

Output:

```
auth   http://auth.wip.localhost:7400
dummy  http://dummy.wip.localhost:7400
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip` or any directory below it.
- `auth/etc/manifest.toml` and `dummy/etc/manifest.toml` hold the manifests above, and `auth/cmd/auth/` and `dummy/cmd/dummy/` are `main` packages that build.
- `sandbox/` and `docs/` sit beside them and hold no `etc/manifest.toml`; `tools/widget/etc/manifest.toml` exists, one level deeper than an app.
- The developer's secret store holds the entries `GOOGLE_LOCALHOST_CLIENT_ID` and `GOOGLE_LOCALHOST_CLIENT_SECRET` as above.

Postconditions:

- `auth` and `dummy` were each built with `go build` from their `cmd/<app>/` and are running as `sandbox-wip-auth.service` and `sandbox-wip-dummy.service`, behind `sandbox-wip-auth.socket` and `sandbox-wip-dummy.socket`.
- Nothing was built, started, or routed for `sandbox/`, `docs/`, or `tools/widget/`.

## A developer brings up an app that has an extra command

An app can hold more than one command under its `cmd/`. Here dummy's `cmd/` holds `dummy/` and `dummyd/`, both `main` packages. `up` builds `dummy`, then `dummyd`, and `dummyd`'s binary ends beside the apps' binaries; nothing runs it, so `up` prints what it prints without it. A later `up` rebuilds it with its app, and `down` removes it with the apps' binaries.

Command:

```
$ sandbox up
```

Output:

```
auth   http://auth.wip.localhost:7400
dummy  http://dummy.wip.localhost:7400
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip` or any directory below it.
- `auth/etc/manifest.toml` and `dummy/etc/manifest.toml` hold the manifests above; `auth/cmd/` holds only `auth/`, and `dummy/cmd/` holds `dummy/` and `dummyd/`, each a `main` package that builds.
- The developer's secret store holds the entries `GOOGLE_LOCALHOST_CLIENT_ID` and `GOOGLE_LOCALHOST_CLIENT_SECRET` as above.

Postconditions:

- `auth`, `dummy` and `dummyd` were built, in that order, each with `go build` from its own `cmd/` directory, with the same settings, environment and working directory: `dummyd`'s build ran from `dummy/` as `dummy`'s did.
- `/home/me/.local/state/ikigenba/sandbox/wip/bin/` holds `auth`, `dummy` and `dummyd`.
- `auth` and `dummy` run as `sandbox-wip-auth.service` and `sandbox-wip-dummy.service`. No unit, socket, route, env file or services file entry exists for `dummyd`, and nothing runs it.

## A developer brings up a sandbox after removing an extra command

An extra command gone from its app's `cmd/` since the last `up` is not built, and its binary leaves the sandbox: after a successful `up`, `<data>/bin/` holds exactly the programs that `up` built.

Command:

```
$ sandbox up
```

Output:

```
auth   http://auth.wip.localhost:7400
dummy  http://dummy.wip.localhost:7400
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is inside `/home/me/src/ikigenba/wip`.
- `wip` is up on `7400` from an `up` run when `dummy/cmd/` held `dummy/` and `dummyd/`, so `/home/me/.local/state/ikigenba/sandbox/wip/bin/` holds `auth`, `dummy` and `dummyd`.
- `dummy/cmd/dummyd/` has since been removed from the worktree; `auth` and `dummy` build.

Postconditions:

- `/home/me/.local/state/ikigenba/sandbox/wip/bin/dummyd` is gone; `bin/` holds exactly `auth` and `dummy`, the new builds.
- `auth` and `dummy` run their new builds, as in any redeploy.

## A developer brings up an app whose extra command does not compile

An extra command is part of its app's build: its failure is reported as the app's, naming the app, with go's output quoted, and has the same consequences as a failed build of the app itself. The builds stop there, no unit or generated file is written, and nothing is started, so a sandbox that was already up keeps running its previous build.

Command:

```
$ sandbox up
```

Output:

```
sandbox: build dummy: exit status 1

> # github.com/ikigenba/ikigenba/dummy/cmd/dummyd
> cmd/dummyd/main.go:12:2: undefined: serve
```

Exits 1. The text is on stderr; stdout is empty.

Preconditions:

- The current directory is inside `/home/me/src/ikigenba/wip`.
- `wip` is known with port `7400` and is up.
- `auth` and `dummy` build; `dummy/cmd/` also holds `dummyd/`, and `dummy/cmd/dummyd/main.go` does not compile.

Postconditions:

- `wip` is still up, every unit running its previous build. No unit was started, restarted or stopped, and nginx was not reloaded.
- No binary under `/home/me/.local/state/ikigenba/sandbox/wip/bin/`, unit file, generated file or registry entry changed.

## A developer brings up apps with edits they have not committed

The sandbox runs the checkout as it is on disk. Uncommitted changes, staged or not, and files git does not track are all built in; nothing asks for a clean tree, a commit, or a tag.

Command:

```
$ sandbox up
```

Output:

```
auth   http://auth.wip.localhost:7400
dummy  http://dummy.wip.localhost:7400
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/cmd/dummy/main.go` has edits that are not committed, and `dummy/internal/widgets/new.go` is a file git does not track; both build.
- No tag points at `HEAD`.

Postconditions:

- `sandbox-wip-dummy.service` runs a `dummy` built from the files as they are on disk, the uncommitted edits and the untracked file included.
- Every app's `IKIGENBA_COMMIT` is the sha `git rev-parse HEAD` prints in the worktree followed by `-dirty`.
- Nothing in the checkout or in git changed: nothing was committed, stashed, tagged, or reset.

## A developer brings the sandbox up again and the apps keep their data

Each app runs in its own working directory under the sandbox's data, `/home/me/.local/state/ikigenba/sandbox/wip/apps/<app>/`, and keeps what it stores in `state/` there. A manifest's `[database] path`, such as auth's `state/auth.db`, is relative to that directory. Rebuilding and restarting the apps leaves that directory alone.

Command:

```
$ sandbox up
```

Output:

```
auth   http://auth.wip.localhost:7400
dummy  http://dummy.wip.localhost:7400
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is inside `/home/me/src/ikigenba/wip`.
- `wip` is up from an earlier `up`.
- `auth` has written `/home/me/.local/state/ikigenba/sandbox/wip/apps/auth/state/auth.db`, and `dummy` has written files under `/home/me/.local/state/ikigenba/sandbox/wip/apps/dummy/state/`.

Postconditions:

- Both apps were rebuilt and their services restarted.
- `/home/me/.local/state/ikigenba/sandbox/wip/apps/auth/state/auth.db` and every file under `/home/me/.local/state/ikigenba/sandbox/wip/apps/dummy/state/` are exactly as they were.
- Each restarted service's working directory is still its app's directory under `/home/me/.local/state/ikigenba/sandbox/wip/apps/`.

## An app reads the environment the sandbox gives it

An app learns everything it knows about the sandbox from its environment: the sandbox's name, which commit of the worktree it runs, its own public origin, the bare-localhost origin, which hands a browser back to the app its `state` names, auth by default, when the checkout holds `auth` (for an app that needs an OAuth redirect Google accepts), where the services file is, and how long it has to drain. These names are the same in every sandbox, and no app needs to know which apps are in the checkout to read them. The app has no `PORT`: it is handed its socket by systemd, as on a host. dummy declares no secrets and no `[env]`, so it gets the sandbox's variables alone.

Command:

```
$ tr '\0' '\n' < /proc/"$(systemctl --user show -p MainPID --value sandbox-wip-dummy.service)"/environ | sort
```

Output: among the lines systemd itself sets, which are not fixed (`LISTEN_FDS`, `LISTEN_FDNAMES`, `LISTEN_PID`, and the user manager's own environment), exactly these lines, where `<commit>` is the worktree's commit as the next story tells it and `<services file>` is the absolute path of `wip`'s services file under `/home/me/.local/state/ikigenba/sandbox/wip/`:

```
DRAIN_SECONDS=5
IKIGENBA_CALLBACK_URL=http://localhost:7400
IKIGENBA_COMMIT=<commit>
IKIGENBA_PUBLIC_URL=http://dummy.wip.localhost:7400
IKIGENBA_SANDBOX=wip
IKIGENBA_SERVICES=<services file>
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- `wip` is up, with `auth` and `dummy`, and `sandbox-wip-dummy.service` is active.

Postconditions:

- Nothing has changed.
- dummy's environment holds no `PORT`, no `IKIGENBA_RELEASE`, and none of auth's secrets or auth's `[env]` entries.
- dummy's working directory is `/home/me/.local/state/ikigenba/sandbox/wip/apps/dummy/`.
- systemd gives `sandbox-wip-dummy.service` 10 seconds to stop before it kills it, longer than the 5 seconds `DRAIN_SECONDS` gives the app to drain.

## An app reads which commit it runs

The developer's point is seeing which code a sandbox runs. Every app is told the worktree's commit in `IKIGENBA_COMMIT`: the full sha `git rev-parse HEAD` prints in the worktree, followed by `-dirty` when `git status --porcelain` prints anything there, untracked files included. sandbox reads it afresh on every `up`, so a new commit, or a tree that has become dirty or clean, reaches every app at the next `up`; until then the apps keep the value of the `up` that started them. Every app of the sandbox gets the same value. A sandbox has no release, so no app is given `IKIGENBA_RELEASE`. sandbox passes the full sha; shortening it for display is the app's business.

Command:

```
$ tr '\0' '\n' < /proc/"$(systemctl --user show -p MainPID --value sandbox-wip-dummy.service)"/environ | grep '^IKIGENBA_COMMIT='
```

Output:

```
IKIGENBA_COMMIT=c604e32a9f1b7d58e03c6b2f4a19d8e7b5c30f61
```

Exits 0. The line is on stdout; stderr is empty.

Preconditions:

- `wip` is up, with `auth` and `dummy`, and `sandbox-wip-dummy.service` is active.
- When the `up` that brought it up ran, `git rev-parse HEAD` in `/home/me/src/ikigenba/wip` printed `c604e32a9f1b7d58e03c6b2f4a19d8e7b5c30f61` and `git status --porcelain` there printed nothing.

Postconditions:

- Nothing has changed.
- auth's `IKIGENBA_COMMIT` holds the same value.
- Had `git status --porcelain` printed anything at that `up`, an untracked file alone included, every app's `IKIGENBA_COMMIT` would be `c604e32a9f1b7d58e03c6b2f4a19d8e7b5c30f61-dirty`.

## auth reads its secrets and its own settings

An app also gets its manifest's `[env]` entries and the secrets its manifest lists, by name, and no others. sandbox takes every secret from the developer's secret store, one path for all of them, from the entry named after the manifest's secret, as production takes it from the variable of that name. The secret store and not the environment, because an agent's shell does not hold the secrets: the developer's shell holds `ANTHROPIC_API_KEY` back from non-interactive shells on purpose, so that `claude -p` uses the subscription, so a variable in the environment `up` runs with cannot be where secrets come from. There are four exceptions to the name. Two are Google's: production signs in through a web OAuth client, whose redirect URIs cannot cover a sandbox's arbitrary port, so a sandbox signs in through a Google Desktop OAuth client, which accepts any `localhost` port, and the developer stores its credentials in the entries `GOOGLE_LOCALHOST_CLIENT_ID` and `GOOGLE_LOCALHOST_CLIENT_SECRET`. The app still receives them as `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET`, so neither app code nor manifest changes. The third is `SCHEDULER_GOOGLE_KEY`, a key that can act as anyone in the owner's domain and so never enters a sandbox: the developer stores a throwaway key in the entry `SCHEDULER_LOCALHOST_GOOGLE_KEY`, the app receives that one as `SCHEDULER_GOOGLE_KEY`, and `up` never reads the entry `SCHEDULER_GOOGLE_KEY`, whether or not it exists. The fourth is `CAMPAIGNS_GOOGLE_KEY`, a key that can send mail as the owner and so never enters a sandbox either: the app receives the throwaway key in the entry `CAMPAIGNS_LOCALHOST_GOOGLE_KEY`, and `up` never reads the entry `CAMPAIGNS_GOOGLE_KEY`. A secret is given only to the app whose manifest declares it, and no variable of the developer's environment reaches an app. Secrets are read each time `up` runs, so a changed entry reaches the app at the next `up`. Secret values reach the app's environment and nowhere else: no output of `sandbox`, no unit file, no command line, and neither the environment of `sandbox` nor that of any program it runs carries them, with one exception: auth's `token create`, which `up` runs to make the sandbox's token, gets exactly the environment auth's service gets, auth's secrets included, since it is auth's own binary reading auth's own settings.

Command:

```
$ tr '\0' '\n' < /proc/"$(systemctl --user show -p MainPID --value sandbox-wip-auth.service)"/environ | sort
```

Output: among the lines systemd itself sets, which are not fixed, exactly these lines, where `<commit>` and `<services file>` are the same values dummy is given:

```
DRAIN_SECONDS=5
GOOGLE_CLIENT_ID=1234-abc.apps.googleusercontent.com
GOOGLE_CLIENT_SECRET=GOCSPX-example
IKIGENBA_CALLBACK_URL=http://localhost:7400
IKIGENBA_COMMIT=<commit>
IKIGENBA_PUBLIC_URL=http://auth.wip.localhost:7400
IKIGENBA_SANDBOX=wip
IKIGENBA_SERVICES=<services file>
WORKSPACE_DOMAIN=michaelgreenly.dev
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- `wip` is up, with `auth` and `dummy`, and `sandbox-wip-auth.service` is active.
- The developer's secret store holds the entries `GOOGLE_LOCALHOST_CLIENT_ID` and `GOOGLE_LOCALHOST_CLIENT_SECRET` as above.
- The `sandbox up` that brought it up ran with an environment exporting:

  ```
  GOOGLE_LOCALHOST_CLIENT_ID=9999-shell.apps.googleusercontent.com
  GOOGLE_LOCALHOST_CLIENT_SECRET=GOCSPX-shell
  GOOGLE_CLIENT_ID=9999-web.apps.googleusercontent.com
  GOOGLE_CLIENT_SECRET=GOCSPX-production
  SIGNING_KEY=unused
  ```

- The user's systemd manager's own environment holds none of these variables.

Postconditions:

- Nothing has changed.
- auth's `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` hold the values of the entries `GOOGLE_LOCALHOST_CLIENT_ID` and `GOOGLE_LOCALHOST_CLIENT_SECRET`, which `up` read with `secret get GOOGLE_LOCALHOST_CLIENT_ID` and `secret get GOOGLE_LOCALHOST_CLIENT_SECRET`, once each.
- Every variable of the environment `up` ran with was ignored as a source of a secret, those named `GOOGLE_LOCALHOST_CLIENT_ID` and `GOOGLE_LOCALHOST_CLIENT_SECRET` included: neither `9999-shell.apps.googleusercontent.com`, `GOCSPX-shell`, `9999-web.apps.googleusercontent.com` nor `GOCSPX-production` is in any app's environment.
- auth's environment holds no `GOOGLE_LOCALHOST_CLIENT_ID`, `GOOGLE_LOCALHOST_CLIENT_SECRET` or `SIGNING_KEY`.
- dummy's environment holds none of these variables.
- auth's working directory is `/home/me/.local/state/ikigenba/sandbox/wip/apps/auth/`, so its database is `/home/me/.local/state/ikigenba/sandbox/wip/apps/auth/state/auth.db`.

## The default app reads its own public origin

Being the default app does not change what an app is told about itself: its `IKIGENBA_PUBLIC_URL` is still its own name's origin, the same as its `url` in the services file, never the sandbox's bare name.

Command:

```
$ tr '\0' '\n' < /proc/"$(systemctl --user show -p MainPID --value sandbox-wip-dummy.service)"/environ | grep '^IKIGENBA_PUBLIC_URL='
```

Output:

```
IKIGENBA_PUBLIC_URL=http://dummy.wip.localhost:7400
```

Exits 0. The line is on stdout; stderr is empty.

Preconditions:

- dummy's manifest sets `default = true`.
- `wip` is up from an `up` run with the checkout in that state, and `sandbox-wip-dummy.service` is active.

Postconditions:

- Nothing has changed.
- No variable in dummy's environment holds the bare URL `http://wip.localhost:7400`.

## An app reads the services file

Every app can find every other app in the sandbox through the file `IKIGENBA_SERVICES` names, written in the platform's published format: one JSON object whose `services` array lists every app of the last `up` in name order, one service to a line. Each service gives its `name`; its `url` in this sandbox; its manifest's `description`, `""` when it has none; its `socket` in this sandbox; `enabled`, always `true`; `mcp`, `false` when the manifest does not set it; and, last, its `group`, `"core"` or `"application"`, from its manifest's `[home]` table, `"application"` when the manifest has no `[home]` table or no `group` in it. `<socket of auth>` and `<socket of dummy>` are `/run/user/<uid>/sandbox/7400/auth.sock` and `/run/user/<uid>/sandbox/7400/dummy.sock`, where `<uid>` is the developer's user id: sockets live in the developer's runtime directory keyed by the sandbox's port, not under the sandbox's data, because a Unix socket path may hold at most 108 bytes.

Command:

```
$ cat "$IKIGENBA_SERVICES"
```

Output:

```
{
  "services": [
    { "name": "auth", "url": "http://auth.wip.localhost:7400", "description": "", "socket": "<socket of auth>", "enabled": true, "mcp": false, "group": "application" },
    { "name": "dummy", "url": "http://dummy.wip.localhost:7400", "description": "Demo widgets to list and create", "socket": "<socket of dummy>", "enabled": true, "mcp": true, "group": "application" }
  ]
}
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- `wip` is up, with `auth` and `dummy`.
- The command runs with an app's environment, where `IKIGENBA_SERVICES` is set as the sandbox sets it.
- Neither `auth/share/icon.svg` nor `dummy/share/icon.svg` exists.

Postconditions:

- Nothing has changed.

## An app reads the services file when an app has an icon and is the default

An app that ships `share/icon.svg` carries an `icon` member after `mcp`, holding the file's bytes verbatim as a JSON string, and its `group` follows it; an app without one has no `icon` member at all. Being the default app does not change a service's `url`: it is always the app's own name in the sandbox.

Command:

```
$ cat "$IKIGENBA_SERVICES"
```

Output:

```
{
  "services": [
    { "name": "auth", "url": "http://auth.wip.localhost:7400", "description": "", "socket": "<socket of auth>", "enabled": true, "mcp": false, "group": "application" },
    { "name": "dummy", "url": "http://dummy.wip.localhost:7400", "description": "Demo widgets to list and create", "socket": "<socket of dummy>", "enabled": true, "mcp": true, "icon": "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 24 24\"><circle cx=\"12\" cy=\"12\" r=\"10\"/></svg>\n", "group": "application" }
  ]
}
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- dummy's manifest sets `default = true`.
- `dummy/share/icon.svg` holds the one line `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="10"/></svg>` and a newline; `auth/share/icon.svg` does not exist.
- `wip` is up from an `up` run with the checkout in that state.
- The command runs with an app's environment, where `IKIGENBA_SERVICES` is set as the sandbox sets it.

Postconditions:

- Nothing has changed.

## An app reads the services file when an app's manifest names its home group

The home page shows an app with the core services or with the applications, and the services file says which. A manifest says so in its `[home]` table, whose one key, `group`, is `"core"` or `"application"`; a `[home]` table without `group` leaves the app with the applications, as no table does.

`auth/etc/manifest.toml` holds the manifest above plus:

```toml
[home]
group = "core"
```

`dummy/etc/manifest.toml` holds the manifest above plus:

```toml
[home]
```

Command:

```
$ cat "$IKIGENBA_SERVICES"
```

Output:

```
{
  "services": [
    { "name": "auth", "url": "http://auth.wip.localhost:7400", "description": "", "socket": "<socket of auth>", "enabled": true, "mcp": false, "group": "core" },
    { "name": "dummy", "url": "http://dummy.wip.localhost:7400", "description": "Demo widgets to list and create", "socket": "<socket of dummy>", "enabled": true, "mcp": true, "group": "application" }
  ]
}
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- auth's and dummy's manifests hold the `[home]` tables above.
- Neither `auth/share/icon.svg` nor `dummy/share/icon.svg` exists.
- `wip` is up from an `up` run with the checkout in that state.
- The command runs with an app's environment, where `IKIGENBA_SERVICES` is set as the sandbox sets it.

Postconditions:

- Nothing has changed.

## A developer keeps their configuration somewhere other than `~/.config`

`up` writes its units to `$XDG_CONFIG_HOME/systemd/user/`. When `XDG_CONFIG_HOME` is unset, empty, or not an absolute path, they are under `/home/me/.config` instead.

Command:

```
$ XDG_CONFIG_HOME=/home/me/cfg sandbox up
```

Output:

```
auth   http://auth.wip.localhost:7400
dummy  http://dummy.wip.localhost:7400
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `wip` is not yet known, and `/home/me/.config/systemd/user/` holds no `sandbox-wip-*` unit.

Postconditions:

- No `sandbox-wip-*` unit was written to `/home/me/.config/systemd/user/`.
- `sandbox-wip-auth.socket`, `sandbox-wip-auth.service`, `sandbox-wip-dummy.socket`, `sandbox-wip-dummy.service`, and `sandbox-wip-nginx.service` are in `/home/me/cfg/systemd/user/`.

## A developer brings up an app that declares its resources

On the platform a manifest's `[resources]` table places the app in a slice and bounds its memory, its Go heap and its CPU weight, and every process the app starts with it. The sandbox accepts the table and checks it by the platform's rule, so a manifest a host would refuse is refused here first. It honours where the table places the app, and whether it asks for delegation, but it does not apply the limits: the sandbox's units carry no memory ceiling, CPU weight or OOM policy and the app is given no `GOMEMLIMIT`, because a developer's user manager need not be able to enforce them and the sandbox is not where an app's load is measured. The table's keys are each optional: `slice`, `"core"` or `"apps"`, `"apps"` when absent; `memory_max`, a string holding a positive whole number of bytes optionally followed by `K`, `M`, or `G`, `"128M"` when absent; `go_memory_limit`, a string of the same form, no larger than `memory_max`, and 75% of `memory_max` when absent; `cpu_weight`, a whole number from 1 to 10000, `100` when absent; `delegate`, a boolean; and `oom_policy`, whose one accepted value is `"continue"`.

`dummy/etc/manifest.toml` holds the manifest above plus:

```toml
[resources]
slice = "apps"
memory_max = "256M"
go_memory_limit = "128M"
cpu_weight = 50
oom_policy = "continue"
```

Command:

```
$ sandbox up
```

Output: what `up` prints for this checkout without the table; the table changes nothing in it.

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- `wip` is up with `auth` and `dummy`, both services active.
- `sandbox-wip-dummy.service` runs in `sandbox-wip-apps.slice`, as it would with no `[resources]`.
- `sandbox-wip-dummy.service` sets no memory ceiling, CPU weight or OOM policy: `systemctl --user show sandbox-wip-dummy.service -p MemoryMax` prints `MemoryMax=infinity`, as it does for an app with no `[resources]`.
- dummy's environment holds no `GOMEMLIMIT`.

## A developer sees where an app runs

Every app's service runs in a slice of its sandbox: `sandbox-wip-core.slice` when its manifest's `[resources]` says `slice = "core"`, and `sandbox-wip-apps.slice` otherwise, including when the manifest has no `[resources]` or no `slice`. Both sit under `sandbox-wip.slice`, so each sandbox's services are grouped apart from every other sandbox's and from the rest of the developer's session. In the three slice names each `-` of the sandbox's name is written `\x2d`, so a sandbox whose name has a dash gets slices of its own rather than nesting inside, or sharing, another sandbox's: sandbox `wip-cgroups` runs its apps in `sandbox-wip\x2dcgroups-apps.slice` and its core services in `sandbox-wip\x2dcgroups-core.slice`, both under `sandbox-wip\x2dcgroups.slice`. The units' own names are unchanged. The slices are not files the sandbox writes: the user's systemd manager makes them when a unit in them starts, and they carry no limits of their own.

Command:

```
$ systemctl --user show sandbox-wip-dummy.service -p Slice
```

Output:

```
Slice=sandbox-wip-apps.slice
```

Exits 0. The line is on stdout; stderr is empty.

Preconditions:

- `wip` is up from an `up` run with dummy's manifest as above, with no `[resources]`, and `sandbox-wip-dummy.service` is active.

Postconditions:

- Nothing has changed.
- No `sandbox-wip*.slice` file is in `/home/me/.config/systemd/user/`.
- Had the worktree been `/home/me/src/ikigenba/wip-cgroups`, whose sandbox is `wip-cgroups`, `systemctl --user show sandbox-wip-cgroups-dummy.service -p Slice` would print `Slice=sandbox-wip\x2dcgroups-apps.slice`.

## A developer sees a core app run in the core slice

The platform's core services, auth among them, say `slice = "core"`, and the sandbox places them as a host does.

Command:

```
$ systemctl --user show sandbox-wip-auth.service -p Slice
```

Output:

```
Slice=sandbox-wip-core.slice
```

Exits 0. The line is on stdout; stderr is empty.

Preconditions:

- `auth/etc/manifest.toml` holds the manifest above plus:

  ```toml
  [resources]
  slice = "core"
  ```

- `wip` is up from an `up` run with the checkout in that state, and `sandbox-wip-auth.service` is active.

Postconditions:

- Nothing has changed.
- `sandbox-wip-dummy.service`, whose manifest has no `[resources]`, runs in `sandbox-wip-apps.slice`.

## A developer sees the sandbox's nginx run in the core slice

The sandbox's nginx stands in front of every app, so it runs with the core services, whatever the apps' manifests say.

Command:

```
$ systemctl --user show sandbox-wip-nginx.service -p Slice
```

Output:

```
Slice=sandbox-wip-core.slice
```

Exits 0. The line is on stdout; stderr is empty.

Preconditions:

- `wip` is up, with `auth` and `dummy`, and `sandbox-wip-nginx.service` is active.

Postconditions:

- Nothing has changed.

## A developer brings up an app that manages its own processes' resources

An app that starts processes of its own and divides its share among them says `delegate = true` in its `[resources]`, and its service is handed its part of the tree to manage, as on a host. An app whose manifest sets `delegate = false`, or does not set it, is not.

Command:

```
$ systemctl --user show sandbox-wip-dummy.service -p Delegate
```

Output:

```
Delegate=yes
```

Exits 0. The line is on stdout; stderr is empty.

Preconditions:

- `dummy/etc/manifest.toml` holds the manifest above plus:

  ```toml
  [resources]
  delegate = true
  ```

- `wip` is up from an `up` run with the checkout in that state, and `sandbox-wip-dummy.service` is active.

Postconditions:

- Nothing has changed.
- `systemctl --user show sandbox-wip-auth.service -p Delegate`, for auth, whose manifest does not set `delegate`, prints `Delegate=no`.
- `sandbox-wip-dummy.service` runs in `sandbox-wip-apps.slice` and sets no memory ceiling.

## A developer brings up an app that welcomes guests

An app that serves guests, visitors who bring no credential, says so with a top-level `guests = true` in its manifest. A request with no credential to such an app's paths other than `/mcp`, `/api`, those under either, and git's smart-HTTP paths then reaches the app with no `X-User-Id` and no `X-User-Email`, instead of being sent to sign in; an `OPTIONS` request is answered by nginx itself on every app's server. An app whose manifest does not set `guests` is treated as `guests = false`. The setting changes nothing `up` prints and nothing in the services file.

Command:

```
$ sandbox up
```

Output:

```
auth   http://auth.wip.localhost:7400
dummy  http://dummy.wip.localhost:7400
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a top-level `guests = true`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- `wip` is up with `auth` and `dummy`, both services active.
- A request with no credential and a method other than `OPTIONS` to a path of `http://dummy.wip.localhost:7400` other than `/mcp`, `/api`, those under either, and git's smart-HTTP paths reaches dummy with no `X-User-Id` and no `X-User-Email` and is not redirected to sign in.
- The services file is what it is for this checkout without `guests`; no service carries a `guests` member.

## A developer brings up an app whose manifest names a port

On the platform an app never chooses a port, and the sandbox holds the same line: it hands each app its socket.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'port' is not allowed; the sandbox gives the app its socket
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a top-level `port = 8080`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose manifest is not valid TOML

A manifest that is not valid TOML is refused with the TOML parser's own description of the fault, which says the line and varies with the fault.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: line 1 (last key "app"): strings cannot contain newlines
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` is not valid TOML: its first line reads `app = "dummy`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose manifest gives a key the wrong type

A key sandbox reads that holds a value of the wrong type is refused in sandbox's own words, which say what the key must be: `app` and `description` a string, `default`, `mcp` and `guests` a boolean, `secrets` an array of strings, `env` a table of strings, `resources` a table, `home` a table, `pages` a table.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'mcp' must be a boolean
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above with `mcp = "yes"` in place of `mcp = true`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose guests setting is not a boolean

`guests` is refused like any other key of the wrong type.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'guests' must be a boolean
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a top-level `guests = "yes"`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose description is not one line

The platform refuses a manifest whose `description` is not one line of text, and the sandbox refuses it too. A `description` is one line of text when it holds no control character (U+0000–U+001F, U+007F): no line break, not even a trailing one, and no tab. An empty `description`, or one of only spaces, is one line. This fault is reported whatever `mcp` is, so an MCP app whose `description` is a line break alone gets this refusal, not the one for an empty description.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'description' must be one line of text
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above with `description = "Demo widgets\nto list and create"` in place of its `description`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an MCP app that does not say what it offers

The platform refuses an app whose manifest sets `mcp = true` but gives no `description` to say what it offers, and the sandbox refuses it too. A `description` that is missing, empty, or only whitespace is empty. An app that does not set `mcp`, or sets `mcp = false`, may leave its `description` out or empty, as auth does. When its manifest has another fault as well, such as a `port`, a key of the wrong type, or a `description` that is not one line, that other fault is the one reported.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'mcp' is true but 'description' is empty; an MCP service must say what it offers
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above without its `description` line; or with `description = ""` or `description = "   "` in its place.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose resources are not valid

The platform refuses a `[resources]` table it cannot apply, and the sandbox refuses it too, in the same words, even for the keys it does not apply.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'resources.cpu_weight' must be a whole number from 1 to 10000
```

Exits 2. The line is on stderr; stdout is empty. Each fault names its key the same way: `'resources.slice' must be "core" or "apps"`; `'resources.memory_max' must be a whole number of bytes, optionally followed by K, M, or G`, for a value such as `"512MB"`, `"1.5G"`, `"50%"`, `"0"`, or an integer; `'resources.go_memory_limit' must be a whole number of bytes, optionally followed by K, M, or G`, for the same values; `'resources.go_memory_limit' must not be larger than 'resources.memory_max'`; `'resources.delegate' must be true or false`, for a value such as `"yes"` or `1`; `'resources.oom_policy' must be "continue"`, for any other value; and, for a key the table does not know, `'resources.cpu_quota' is not allowed; the resources are slice, memory_max, go_memory_limit, cpu_weight, delegate, and oom_policy`. When the table holds more than one fault, the first in the order `slice`, `memory_max`, `go_memory_limit` (its form, then its size against `memory_max`), `cpu_weight`, `delegate`, `oom_policy`, then unknown keys in byte order, is the one reported.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a `[resources]` table with `cpu_weight = 0`, or `20000`, or `"50"`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose manifest still sets `io_weight`

`[resources]` no longer has an IO weight, and a manifest that still sets one is refused like any other key the table does not know.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'resources.io_weight' is not allowed; the resources are slice, memory_max, go_memory_limit, cpu_weight, delegate, and oom_policy
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus:

  ```toml
  [resources]
  io_weight = 50
  ```

- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app that names a slice the platform does not have

An app runs with the core services or with the other apps, and `slice` says which: `"core"` or `"apps"`, exactly, and nothing else.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'resources.slice' must be "core" or "apps"
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a `[resources]` table with `slice = "system"`, or `"Core"`, or `""`, or `1`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose Go memory limit is larger than its memory

The Go heap limit must fit inside the memory the app is given, `memory_max` as the manifest sets it or `"128M"` when it does not set it. A limit equal to `memory_max` is accepted. The sandbox applies neither, but refuses the pair as a host would.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'resources.go_memory_limit' must not be larger than 'resources.memory_max'
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a `[resources]` table with `memory_max = "256M"` and `go_memory_limit = "512M"`; or with `go_memory_limit = "256M"` and no `memory_max`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose home group is neither core nor application

An app shows on home with the core services or with the applications, and `group` says which: `"core"` or `"application"`, exactly, and nothing else. The platform refuses any other value, and the sandbox refuses it too, in the same words.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'home.group' must be "core" or "application"
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a `[home]` table with `group = "Core"`, or `"apps"`, or `""`, or `1`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose home table names a key other than group

`[home]` has one key, `group`, and any other is refused, as an unknown key under `[resources]` is. A `group` that is not valid is reported before an unknown key, and among unknown keys the first in byte order is the one reported.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'home.order' is not allowed; the only home key is group
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus:

  ```toml
  [home]
  order = 1
  ```

- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose home is not a table

`home` is refused like any other key of the wrong type.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'home' must be a table
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a top-level `home = "core"`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app that another site's pages call

An app that serves guests may let the pages of one site outside the suite call it without a sign-in. Its manifest says so in a `[pages]` table: `origin`, the site's origin, `https://` and a lowercase host name with no port, path or wildcard, and `path`, the one path prefix the pages call, which begins and ends with `/`, holds only letters, digits, `-` and `_` between slashes, and is not `/` and not under `/api/` or `/mcp/`. The table holds both or neither, and an empty table means none. The origin is used as written, not turned into a sandbox origin. What nginx then does is in `S4-routing.md`; the table changes nothing `up` prints and nothing in the services file.

Command:

```
$ sandbox up
```

Output:

```
auth   http://auth.wip.localhost:7400
dummy  http://dummy.wip.localhost:7400
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a top-level `guests = true` and:

  ```toml
  [pages]
  origin = "https://www.example.com"
  path = "/visitor/"
  ```

- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- `wip` is up with `auth` and `dummy`, both services active.
- The services file is what it is for this checkout without the table.

## A developer brings up an app whose pages origin is not a site's origin

The platform refuses an `origin` that is anything but `https://` and a lowercase host name, and the sandbox refuses it in the same words. A fault in `[pages]` is reported before one in `[resources]` or `[home]`, and `origin` before `path`.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'pages.origin' must be https:// and a lowercase host name, with no port, path, or wildcard
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a top-level `guests = true` and a `[pages]` table with `path = "/visitor/"` and `origin = "http://www.example.com"`, or `"https://www.example.com/"`, or `"https://www.example.com:443"`, or `"https://*.example.com"`, or `"*"`, or `1`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose pages path is not one it may name

`/api/` and `/mcp/` always require a sign-in, so no pages path may lie under them.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'pages.path' must begin and end with /, with only letters, digits, - and _ between slashes, and not be / or be under /api/ or /mcp/
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a top-level `guests = true` and a `[pages]` table with `origin = "https://www.example.com"` and `path = "/"`, or `"/visitor"`, or `"/api/visitor/"`, or `"/mcp/"`, or `"/visitor/../"`, or `1`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose pages table holds only one key

`origin` and `path` say nothing without each other.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'pages' must have both origin and path
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a top-level `guests = true` and a `[pages]` table with `origin = "https://www.example.com"` alone, or `path = "/visitor/"` alone.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose pages table names a key it does not know

Any key but `origin` and `path` is refused, whatever its value; of several, the first in byte order is the one reported.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'pages.credentials' is not allowed; the pages keys are origin and path
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a top-level `guests = true` and a `[pages]` table with `origin = "https://www.example.com"`, `path = "/visitor/"` and `credentials = true`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app with pages that does not serve guests

A call under the pages path carries no identity, so only an app that serves guests may have the table.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'pages' needs 'guests' to be true
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a `[pages]` table with `origin = "https://www.example.com"` and `path = "/visitor/"`, and no `guests`, or `guests = false`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose resources and home group are both not valid

A manifest's `[resources]` table is checked before its `[home]` table, and only the first fault is reported.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'resources.cpu_weight' must be a whole number from 1 to 10000
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus a `[resources]` table with `cpu_weight = 0` and a `[home]` table with `group = "apps"`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.
- Nothing was said about dummy's home group.

## A developer brings up an app whose manifest names another app

An app's name is its directory's name, and its manifest must agree.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: app 'demo' does not match its directory 'dummy'
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` sets `app = "demo"`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose name the sandbox cannot use

An app's name becomes part of its host name, `<app>.wip.localhost`, and of its unit names, so it must be a DNS label: lowercase letters, digits, and `-`.

Command:

```
$ sandbox up
```

Output:

```
sandbox: 'Dummy_2' is not a usable app name
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `Dummy_2/etc/manifest.toml` exists and sets `app = "Dummy_2"`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app named `nginx`

An app named `nginx` would have the unit `sandbox-wip-nginx.service`, which is the sandbox's own nginx, so `nginx` is not a usable app name, even though it is a valid DNS label.

Command:

```
$ sandbox up
```

Output:

```
sandbox: 'nginx' is not a usable app name
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `nginx/etc/manifest.toml` exists and sets `app = "nginx"`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up two apps that both claim to be the default

Only one app can answer at the sandbox's bare name. Every app claiming it is named, in name order.

Command:

```
$ sandbox up
```

Output:

```
sandbox: more than one default app: auth, dummy
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- Both `auth/etc/manifest.toml` and `dummy/etc/manifest.toml` set `default = true`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose extra command is named like another app

Every program `up` builds lands in the one directory `<data>/bin/`, so no two may share a name. Here auth's `cmd/` holds `dummy/`, an extra command named like the app `dummy`. Every program claiming the name is named by its directory, in the order of their directories' paths. The clash is found while `up` checks the apps, before any manifest is read. When more than one name is claimed by more than one program, the first by program name is reported.

Command:

```
$ sandbox up
```

Output:

```
sandbox: more than one program named 'dummy': auth/cmd/dummy, dummy/cmd/dummy
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `auth/cmd/` holds `auth/` and `dummy/`; `dummy/cmd/` holds only `dummy/`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up two apps that have an extra command of the same name

Two apps' extra commands would land on the same `<data>/bin/<x>`, so `up` refuses them as it refuses an extra command named like an app, while it checks the apps, before any manifest is read.

Command:

```
$ sandbox up
```

Output:

```
sandbox: more than one program named 'worker': auth/cmd/worker, dummy/cmd/worker
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `auth/cmd/` holds `auth/` and `worker/`; `dummy/cmd/` holds `dummy/` and `worker/`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose manifest sets a variable the sandbox owns

The sandbox sets `DRAIN_SECONDS`, every name beginning `IKIGENBA_`, and systemd sets `LISTEN_FDS`, `LISTEN_FDNAMES`, and `LISTEN_PID`. A manifest may not name any of them, either as an `[env]` key or in `secrets`, and the refusal names the variable.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'IKIGENBA_SERVICES' is set by the sandbox
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus an `[env]` table setting `IKIGENBA_SERVICES = "/tmp/services.json"`, or lists `"IKIGENBA_SERVICES"` in `secrets`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose setting holds a line break

The platform refuses a setting whose value holds a NUL, a carriage return or a line feed, and the sandbox refuses those too, along with the characters systemd cannot read from an env file: a byte-order mark (U+FEFF) and a Unicode noncharacter. A line break anywhere in the value is refused, a trailing one included. The refusal names the `[env]` key, never its value.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: etc/manifest.toml: 'BANNER' holds a character an env file cannot hold
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/etc/manifest.toml` holds the manifest above plus an `[env]` table setting `BANNER = "line one\nline two"`, or `BANNER = "line one\r"`, or `BANNER = "a\u0000b"`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose icon is not a regular file

The platform publishes only an icon that is a regular file, and the sandbox holds the same line. Anything else at `share/icon.svg` is refused: a directory, a symbolic link (which is never followed, so a link to a good SVG and a link to nothing are both refused), a socket or a named pipe. An app with nothing at `share/icon.svg` has no icon and is not refused. An app's icon is checked last, after its manifest has passed, and in this order: that it is a regular file, that it can be read, that it is at most 64 KiB, that it is valid UTF-8, and that it is an SVG image. Only the first fault is reported.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: share/icon.svg is not a regular file
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/share/icon.svg` is a directory; or it is a symbolic link, either to `../../auth/share/logo.svg`, a regular file that exists and is a valid SVG image of at most 64 KiB, or to a path that does not exist.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose icon cannot be read

An icon that is a regular file but cannot be read is refused with the operating system's reason.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: share/icon.svg: permission denied
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/share/icon.svg` is a regular file holding a valid SVG image of at most 64 KiB, with mode 000.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose icon is larger than 64 KiB

Every app reads the services file, which carries every icon in it, so the platform holds each icon to 64 KiB (65,536 bytes), and the sandbox does too. An icon of exactly 65,536 bytes is accepted. Size is judged before content, so an icon that is both too large and not an SVG image gets this refusal.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: share/icon.svg is larger than 64 KiB
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/share/icon.svg` is a regular file of 65,537 bytes or more: an SVG image, or anything else.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose icon is not UTF-8

The platform refuses to publish an icon whose bytes are not valid UTF-8, and the sandbox refuses it too: the icon goes into the services file verbatim as a JSON string. A leading UTF-8 byte-order mark is valid UTF-8.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: share/icon.svg is not valid UTF-8
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/share/icon.svg` is an SVG saved in Latin-1, at most 64 KiB: its `<title>` holds `Café`, the `é` the single byte 0xE9.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app whose icon is not an SVG image

The platform refuses an icon that is not an SVG image, and the sandbox refuses it too. An icon is an SVG image when, after one leading UTF-8 byte-order mark is set aside, it is one well-formed XML document, read strictly: its one top-level element is named `svg`, in any namespace or none; no element carries the same attribute twice; and outside that element there is nothing but whitespace, comments, processing instructions (an XML declaration among them) and directives such as a `DOCTYPE`. So an empty file, plain text, an XML declaration naming an encoding other than UTF-8, an unclosed tag, an undefined entity, a duplicate attribute, a root element other than `svg`, a second top-level element, and text after the root element are each refused this way, while an SVG image that begins with a byte-order mark is accepted.

Command:

```
$ sandbox up
```

Output:

```
sandbox: dummy: share/icon.svg is not an SVG image
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `dummy/share/icon.svg` is a regular file of at most 64 KiB, valid UTF-8, that is not an SVG image: the plain text `widget icon`, say, or `<svg xmlns="http://www.w3.org/2000/svg"><circle r="1" r="2"/></svg>`, whose `circle` carries `r` twice.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up two apps whose manifests are both faulty

Manifests are checked in app-name order, and `up` stops at the first fault: only that one is reported. Once it is fixed, the next `up` reports the next.

Command:

```
$ sandbox up
```

Output:

```
sandbox: auth: etc/manifest.toml: 'port' is not allowed; the sandbox gives the app its socket
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- `auth/etc/manifest.toml` holds the manifest above plus a top-level `port = 8080`.
- `dummy/etc/manifest.toml` sets `app = "demo"`.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.
- Nothing was said about dummy's manifest.

## A developer brings up an app whose secrets they have not provided

Every secret a manifest lists must have a value. A secret is missing when the secret store holds no entry named for its source variable, so that `secret get` prints nothing and exits 1, or when the entry's value is empty once one trailing line feed is dropped; sandbox looks nowhere else for it, and a variable of that name in the environment `sandbox up` runs with makes no difference. `up` names every missing secret at once, one line each, sorted by app and then by secret name, each naming the entry it looked for, so the developer can store them all before trying again. A secret listed by several apps is looked up once and is named once for each app that lists it. A secret not translated is looked up under its own name: had dummy also listed `FOO` with no entry `FOO`, the line `dummy FOO from secret FOO` would follow. Had it listed `SCHEDULER_GOOGLE_KEY` with no entry `SCHEDULER_LOCALHOST_GOOGLE_KEY`, the line `dummy SCHEDULER_GOOGLE_KEY from secret SCHEDULER_LOCALHOST_GOOGLE_KEY` would follow, even with an entry `SCHEDULER_GOOGLE_KEY` in the store, so that nobody is led to give a sandbox the real key; `CAMPAIGNS_GOOGLE_KEY` and `CAMPAIGNS_LOCALHOST_GOOGLE_KEY` behave the same way. Had only `GOOGLE_LOCALHOST_CLIENT_SECRET` been missing, only its line would follow. It never prints a secret's value.

Command:

```
$ sandbox up
```

Output:

```
sandbox: secrets missing

auth GOOGLE_CLIENT_ID from secret GOOGLE_LOCALHOST_CLIENT_ID
auth GOOGLE_CLIENT_SECRET from secret GOOGLE_LOCALHOST_CLIENT_SECRET
```

Exits 2. The text is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- auth's manifest lists `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` in `secrets`.
- `secret` is installed and the store can be opened, but it holds no entry `GOOGLE_LOCALHOST_CLIENT_ID` nor `GOOGLE_LOCALHOST_CLIENT_SECRET`, or holds both with empty values. Whether `GOOGLE_LOCALHOST_CLIENT_ID`, `GOOGLE_LOCALHOST_CLIENT_SECRET`, `GOOGLE_CLIENT_ID` or `GOOGLE_CLIENT_SECRET` is set in the environment `sandbox up` runs with, and to what, makes no difference.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app with secrets on a machine without secret

`up` reads secrets only through `secret`, so without it every secret is missing. That is told apart from an entry not found, since storing entries would not help: the fault is the machine's. The runner's error is quoted so the developer sees why; it is shown here as an example. `up` stops looking up at the first lookup that cannot run, and this is reported in place of any secret found missing before it.

Command:

```
$ sandbox up
```

Output:

```
sandbox: read secrets: secret could not be run

> exec: "secret": executable file not found in $PATH
```

Exits 1. The text is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- auth's manifest lists `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` in `secrets`.
- `secret` is not installed, so it cannot be run. Whether `GOOGLE_LOCALHOST_CLIENT_ID` or `GOOGLE_LOCALHOST_CLIENT_SECRET` is set in the environment `sandbox up` runs with makes no difference.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.

## A developer brings up an app with secrets while the secret store cannot be opened

`secret` opens the store with what the machine holds. When it cannot, as when the store was sealed for another machine, it exits non-zero and says why, and every secret is missing. That is told apart from an entry not found, as for a machine without `secret`. What `secret` said is quoted, shown here as an example; it is quoted only when `secret` wrote nothing on stdout, so a secret's value can never be quoted, and had it written anything there the diagnostic would be its first line alone. `up` stops looking up at the first lookup that fails this way, and this is reported in place of any secret found missing before it.

Command:

```
$ sandbox up
```

Output:

```
sandbox: read secrets: exit status 1

> secret: cannot decrypt the bundle
```

Exits 1. The text is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- auth's manifest lists `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` in `secrets`.
- `secret` is installed, but `secret get GOOGLE_LOCALHOST_CLIENT_ID` exits 1, printing nothing on stdout and `secret: cannot decrypt the bundle` on stderr.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.
- `secret get GOOGLE_LOCALHOST_CLIENT_SECRET` was not run.

## A developer brings up the sandbox with a secret longer than the sandbox reads

A secret's value may be at most 65536 bytes. `up` reads at most what `secret` prints for a value that long followed by one line feed, so a value of exactly 65536 bytes is accepted; an entry that prints more is refused, not taken as missing, and its value is not shown, nor any part of it. The refusal names the entry, the app and the secret. Value faults, this one and a character an env file cannot hold, are found entry by entry in name order of source variable, and for each entry its length is checked before its characters; the first fault found is the one reported, and it is reported ahead of any secret found missing. A `secret` that cannot be run, or a store that cannot be opened, is reported ahead of all of these.

Command:

```
$ sandbox up
```

Output:

```
sandbox: secret GOOGLE_LOCALHOST_CLIENT_SECRET, read for auth's GOOGLE_CLIENT_SECRET, is longer than 65536 bytes
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- The developer's secret store holds the entry `GOOGLE_LOCALHOST_CLIENT_ID` as above, and `GOOGLE_LOCALHOST_CLIENT_SECRET` holding a value of 100000 bytes, such as a file stored by mistake.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.
- Nothing `sandbox` printed holds any part of the entry's value.

## A developer brings up the sandbox with a secret that holds a line break

A secret stored with its line ending is easy to miss. The platform refuses a secret whose value holds a carriage return or a line feed, and the sandbox refuses those too, along with a NUL, a byte-order mark (U+FEFF) and a Unicode noncharacter, which systemd cannot read from an env file. One trailing line feed, which a value is commonly stored with, is not part of the value and is dropped first; a line break left anywhere in the value is refused, a trailing one included. The refusal names the entry, the app and the secret, never the value. It is made only for an entry looked up for a secret some app's manifest lists, after that entry's length is checked, and is reported in the order of value faults the over-length story tells: the first fault by name order of source variable, ahead of any secret found missing.

Command:

```
$ sandbox up
```

Output:

```
sandbox: secret GOOGLE_LOCALHOST_CLIENT_SECRET, read for auth's GOOGLE_CLIENT_SECRET, holds a character an env file cannot hold
```

Exits 2. The line is on stderr; stdout is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- The developer's secret store holds the entry `GOOGLE_LOCALHOST_CLIENT_ID` as above, and `GOOGLE_LOCALHOST_CLIENT_SECRET` holding `GOCSPX-example` followed by two line feeds, or by a carriage return and a line feed, so that a line break is left once `up` drops one line feed.
- `wip` is up from an earlier `up`, or is not yet known.

Postconditions:

- Nothing has changed: no app was built, no file, unit or registry entry was written, nothing was started or restarted. If `wip` was up, it still runs its previous build; if it was not yet known, it still is not.
- Nothing `sandbox` printed holds `GOCSPX-example`.

## A developer's secret reaches the app without the line feed it was stored with

A value stored through a shell pipeline ends with a line feed that is not part of it, and `secret get` prints it as stored. `up` drops exactly that one line feed, so the app gets the value as the developer meant it at `secret set`.

Command:

```
$ sandbox up
```

Output:

```
auth   http://auth.wip.localhost:7400
dummy  http://dummy.wip.localhost:7400
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- The developer's secret store holds the entries `GOOGLE_LOCALHOST_CLIENT_ID` and `GOOGLE_LOCALHOST_CLIENT_SECRET` as above, and `secret get GOOGLE_LOCALHOST_CLIENT_SECRET` prints `GOCSPX-example` followed by one line feed.
- The other preconditions of a first `up` hold.

Postconditions:

- `wip` is up with `auth` and `dummy`.
- auth's `GOOGLE_CLIENT_SECRET` is exactly `GOCSPX-example`, with no line feed, and its `GOOGLE_CLIENT_ID` exactly `1234-abc.apps.googleusercontent.com`.

## A developer brings up apps that declare no secrets

When no app's manifest lists a secret, `up` looks up no entry and does not run `secret` at all, so it does not matter whether `secret` is installed, whether the store can be opened, or what its entries hold.

Command:

```
$ sandbox up
```

Output:

```
auth   http://auth.wip.localhost:7400
dummy  http://dummy.wip.localhost:7400
```

Exits 0. The text is on stdout; stderr is empty.

Preconditions:

- The current directory is `/home/me/src/ikigenba/wip`.
- The checkout holds `auth` and `dummy`: auth's manifest is the one above with `secrets = []` in place of its `secrets` line, dummy's is the one above (`secrets = []`), and both `auth/cmd/auth/` and `dummy/cmd/dummy/` build.
- `secret` is not installed; or the secret store holds no entry `GOOGLE_LOCALHOST_CLIENT_ID`, and `GOOGLE_LOCALHOST_CLIENT_SECRET` holds `GOCSPX-example` followed by two line feeds.
- The other preconditions of a first `up` hold.

Postconditions:

- `wip` is up with `auth` and `dummy`.
- `secret` was not run.
- No app's environment holds `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GOOGLE_LOCALHOST_CLIENT_ID` or `GOOGLE_LOCALHOST_CLIENT_SECRET`.
