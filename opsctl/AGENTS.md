# opsctl

opsctl is the operator's CLI on a host; it bootstraps and manages that one deployment. It is a Go binary that ships inside the suite release unpacked on a Linux host, run from `/opt/ikigenba/releases/<sha>/opsctl/bin/opsctl`, with `/usr/local/bin/opsctl` a link to `/opt/ikigenba/current/opsctl/bin/opsctl` that every activate re-creates. The host runs one complete deployment of the platform, and opsctl runs there as root, typically over ssh, by humans and agents. A project runs many such hosts over time, each created and torn down independently, and opsctl reasons only about the one it runs on. It is a command-line program with stories. The module path is `github.com/ikigenba/ikigenba/opsctl`. The contract is `specs/design/`; this file restates none of it.

## Layout

- `specs/` is the contract: `stories/` and `design/`.
- `cmd/opsctl` is the binary. `internal/` is everything else, one package per concern.
- `bootstrap.md` tells an agent how to bring a fresh host to the point where a release can be unpacked on it; `setup.md` picks up from there: with the release unpacked, it sets the config keys, runs `init`, and activates the release, all by the absolute path of the release's own opsctl.
- The build run writes the Go source, the tests, `go.mod` and `go.sum`. `Makefile`, `.golangci.yml`, the two documents above and this file are its inputs and read-only to it. See the `spec` and `build-spec` skills.

## Toolchain

- Go 1.26 or later.
- The modules `go.mod` requires, in the module cache: `github.com/aws/aws-sdk-go-v2` with its `config`, `service/route53`, `service/s3` and `service/ssm` modules. `go.sum` is committed and the gates run offline.
- `golangci-lint` v2, configured by `.golangci.yml` here.
- GNU `make`, for the developer targets; no gate runs through it.

Prefer the standard library, then a widely used public module; adding one needs approval, the user's or a delivery's.

Host tools such as nginx, certbot, systemctl, Litestream and archive utilities are observed on a host, never invoked on the gate machine. Tests go through the injected D01 boundaries and process fixtures; a tool's presence proves neither its protocol nor a successful operation.

## Host

opsctl runs on a space's host, as root, from the release it belongs to: `/opt/ikigenba/releases/<sha>/opsctl/bin/opsctl`. `/usr/local/bin/opsctl` is a link to `/opt/ikigenba/current/opsctl/bin/opsctl`, re-created on every activate, so plain `opsctl` is always the running release's. It is not designed to run on the developer's machine, and there is no permanent test host.

## Backups on a host

**Who deletes what.** litestream prunes its replicas, keeping two to three days of history and always a database's newest snapshot, however old. opsctl deletes its own archives 30 days older than the one it just wrote, never the newest. The bucket deletes no backup by age; it may clear the parts of unfinished uploads. A removed service's leftovers, under its own name and under `snapshots/<service>/`, are deleted by hand; a destroyed space's by `devctl space destroy --delete-backups`.

**Never run `litestream reset` and never delete a `.<db>-litestream` directory on a host**, but for the one case below. litestream then takes its place from level 0 of the replica alone. When level 0 ends below another level, new changes get numbers an older snapshot already covers, and a later restore silently returns old data. litestream's own log line advises exactly this, "Run 'litestream reset <db>' or delete the .sqlite-litestream directory and restart": do not follow it. `opsctl restore` also replaces that directory, but first repairs level 0 or refuses.

**Repairing a database that logs "LTX file is missing".** Its replica has lost the level-0 files litestream resumes from, so nothing new is shipped. The repair puts one file back, with litestream running and nothing restarted. The example is `crm`, whose database is `state/crm.db`, on a space whose `backup.s3_uri` is `s3://ikigenba.dev/sbx/`; `opsctl config get backup.s3_uri` and `opsctl config get aws.region` give the host's values.

1. Find the databases that log it; `db=` names each. Repair one at a time.

   ```
   sudo journalctl -u litestream.service --since '15 minutes ago' --grep 'LTX file is missing'
   ```

2. List the local level-0 files and what the replica holds.

   ```
   sudo ls /var/opt/ikigenba/crm/state/.crm.db-litestream/ltx/0/
   sudo litestream ltx -level all /var/opt/ikigenba/crm/state/crm.db
   ```

   A file is named `<min>-<max>.ltx`, 16 hexadecimal digits each. Take the unbroken run that ends at the highest local number, each file starting one above the end of the file before, and from it the first, lowest file. That file must start no more than one above the highest number the replica holds at any level. If it starts later, stop: changes are missing between the two and this repair does not apply. The highest local number must also be no lower than the highest the replica holds at any level. If it is lower, stop: the local files carry numbers an older snapshot already covers, and copying one would leave a later restore returning old data.

3. Copy that one file to level 0 of the replica under the same name.

   ```
   sudo aws s3 cp --region us-east-2 /var/opt/ikigenba/crm/state/.crm.db-litestream/ltx/0/<file> s3://ikigenba.dev/sbx/crm/0000/<file>
   ```

4. Wait for litestream's next tries; it retries by itself, more slowly the longer it has failed. The repair worked when all three hold: the error of step 1 no longer appears and the log says `replica sync recovered`; the listing of step 2 shows level 0 reaching the highest local number; and the replica restored to a scratch file matches the live database.

   ```
   sudo mktemp -d /var/tmp/ltx-check.XXXXXX
   sudo litestream restore -o <directory>/crm.db /var/opt/ikigenba/crm/state/crm.db
   ```

   Compare the two by content, with this run once on each path. The app may have written since the last ship, so when they differ wait one `backup.service_wal_seconds` period, restore to a new file and compare again at a quiet moment. Then delete the scratch directory by its literal path.

   ```
   sudo python3 -c 'import sqlite3,sys,hashlib; h=hashlib.sha256(); [h.update(s.encode()) for s in sqlite3.connect("file:"+sys.argv[1]+"?mode=ro",uri=True).iterdump() if "_litestream" not in s]; print(h.hexdigest())' <path>
   ```

To undo it, delete the object copied in step 3, and only that one. Do so only while litestream has shipped nothing after it, since later files continue from it.

```
sudo aws s3 rm --region us-east-2 s3://ikigenba.dev/sbx/crm/0000/<file>
```

**When a restore is refused with "level 0 is newer than the snapshot above it".** An earlier restore may have numbered its changes under an older snapshot, or the host crashed while shipping a backlog; the listing cannot tell which. The refusal changed nothing. `opsctl snapshot` reads the same replica, so it can carry the same old data and is no check of it.

- **The database is still on the host.** Do not restore; the live database is the good copy. To run as before, start the units again: `sudo systemctl start litestream.service` and `sudo opsctl restart crm`. To repair the replica, do this in order, `<min>-<max>.ltx` being the level 9 file with the highest number in `sudo litestream ltx -level all /var/opt/ikigenba/crm/state/crm.db`:

  ```
  sudo systemctl stop litestream.service
  sudo aws s3 cp --region us-east-2 s3://ikigenba.dev/sbx/crm/0009/<min>-<max>.ltx s3://ikigenba.dev/sbx/crm/0000/<max>-<max>.ltx
  sudo litestream reset /var/opt/ikigenba/crm/state/crm.db
  sudo systemctl start litestream.service
  sudo opsctl restart crm
  ```

  Go on to the reset only when the copy succeeded. This is the one safe use of `reset`: level 0 already holds the highest number, so litestream continues above it with a whole copy of the database. Every database on the host is unreplicated while litestream is stopped. Then compare a restore to a scratch file with the live database, as in step 4 above.
- **The database is gone.** Restore `--at` a moment before the snapshot's time, or `--from` a snapshot known to be good. Later changes are lost.
- **It is known to be a crash and not damage.** Make the `aws s3 cp` copy above by hand, with litestream stopped, then run the plain restore. On a damaged replica this returns the old data, so do it only when sure.

## Test files

The test files are every `*_test.go` under `cmd/` and `internal/`. The canonical gap greps them for ids:

```
grep -rhoE 'R-[A-Z0-9]{4}-[A-Z0-9]{4}' --include='*_test.go' cmd internal | sort -u
```

**No id-shaped literal in a fixture.** opsctl neither mints nor emits `PREFIX-XXXX-XXXX` values, so no test literal can be mistaken for a requirement tag.

## Test discipline

These rules govern everything `go test ./...` runs. Tests are offline (loopback only, no real credentials), deterministic (time, randomness and environment are injected; nothing sleeps to wait), bind no fixed port (`127.0.0.1:0` or a Unix socket in a temporary directory), and touch only their own temporary directory, never the developer's home, config or real state.

**No root and no host paths in the gates.** Commands invoked through `cli.Run` resolve host paths under `cli.Deps.Root` (D01), and the root check reads `cli.Deps.EUID`. Domain operations keep that boundary, paths sent through `host.Env.Execute` included. Tests supply a temporary root, an explicit effective uid, process, cloud and DNS fixtures, and deterministic time; they never depend on the gate process's real effective uid or call real cloud, DNS, service or certificate systems. The gates run as an ordinary user.

## Live tests

A live test is the only kind that reaches an external service. It is a `*_live_test.go` file behind `//go:build live` with `TestLive*` functions, which `go test ./...` never runs and `make live` runs as `go test -tags live -count=1 -run '^TestLive' ./...`. It proves lightly that the whole is glued together, about one per external service, leaving behavior, edge cases and error paths to the unit tests; it carries the id it proves and the gap counts it; the code under test runs locally and only the external service is real; it reads credentials from the environment, fails rather than skips when one is missing, and no credential appears in the repository or in test output. It runs only as gate 5. opsctl has none yet: its external system is the host itself, and there is no throwaway space to run against.

## Gates

Run from `opsctl/`, in order; every command must exit 0. No skipped tests and no disabled linters. A per-finding suppression (`//nolint` and the like) is a skip the run never adds; a finding it cannot fix or believes wrong is filed as an issue.

1. `test -z "$(gofmt -l .)"` (fix with `make fmt`)
2. `go build ./...`
3. `go test -race ./...`
4. `GOLANGCI_LINT_CACHE="$(git rev-parse --absolute-git-dir)/golangci-lint" golangci-lint run --allow-parallel-runners`; the cache lives in this worktree's git directory so worktrees never share it, and parallel runners let several sub-projects lint at once (`make lint` runs this form)
5. `make live`, only when the phase's diff against the last phase commit adds or modifies a `*_live_test.go` file; otherwise it is not run and not counted. A missing credential is then a missing tool: file an issue, never pass or skip.

## Commit conventions

```
<imperative summary of the phase, <=50 chars>

<optional: one or two lines on what changed and why>

Requirements: R-XXXX-XXXX, R-YYYY-YYYY
```

The `Requirements:` trailer lists the phase's ids so history stays greppable by id.

## Build

`make build` builds the binary from the checkout; `make install` runs `go install ./cmd/opsctl`; `make fmt` formats; `make test` and `make lint` run those gates. `make deploy` builds a linux/arm64 binary and installs it on `DEPLOY_HOST` as `DEPLOY_USER` over ssh, for trying a change on a host without a release; the file it puts at `/usr/local/bin/opsctl` lasts only until the next activate re-creates the link. The gates themselves call the Go tool directly.

## Releasing

opsctl has no version of its own and no release of its own: it ships inside the suite release, built with `devctl build <sha|tag>` and put on a host with `devctl deploy <space> <sha|tag>`, and `opsctl version` prints its release's display string (label and short sha, or the short sha). There is no version literal to set, and nothing is injected at build time. Building and unpacking a release are devctl's, and the build run neither reads nor tests that machinery.
