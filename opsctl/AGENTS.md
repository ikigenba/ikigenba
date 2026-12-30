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

**Who deletes what.** litestream prunes its replicas, keeping two to three days of history and always a database's newest snapshot, however old. opsctl deletes its own archives 30 days older than the one it just wrote, never the newest. The bucket deletes no backup by age; it may clear the parts of unfinished uploads. A removed service's leftovers, under its own name and under `snapshots/<service>/`, and a replica moved aside to `damaged/`, are deleted by hand; a destroyed space's by `devctl space destroy --delete-backups`.

**Going back to release-131 or an earlier one** is safe for the data, but its opsctl never deletes an old archive, so they pile up where the bucket has no age rule, and its `opsctl restore` has no guard and can leave a replica damaged. Run no restore of a service with a database there.

**litestream stays at 0.5.17**, which first boot installs. 0.5.21 fixes the numbering after a reset, but was two weeks old on 2026-12-30 and does not repair a replica that has already lost files. Upgrading is separate work, not yet done.

**Never run `litestream reset` and never delete a `.<db>-litestream` directory on a host**, except in "Starting a replica afresh" below, where the replica is empty first. litestream then takes its place from level 0 of the replica alone. When level 0 ends below another level, new changes get numbers an older snapshot already covers, and a later restore silently returns old data. litestream's own log line advises exactly this, "Run 'litestream reset <db>' or delete the .sqlite-litestream directory and restart": do not follow it. `opsctl restore` also replaces that directory, but first brings level 0 up to the newest number or refuses.

**Never run `litestream sync` by hand on a host whose apps are running.** In litestream 0.5.17, a sync request that waits or has a timeout can drop the lock that protects changes not yet shipped. The next change can then be missing from the replica until the next daily snapshot, and a restore in between succeeds without it. Nothing is logged. `opsctl retire` runs it only after stopping the apps, with litestream stopped right after.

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

   A file is named `<min>-<max>.ltx`, 16 hexadecimal digits each. Take the unbroken run that ends at the highest local number, each file starting one above the end of the file before, and from it the first, lowest file. That file must start no more than one above the highest number the replica holds at any level. If it starts later, stop: changes are missing between the two and this repair does not apply; start the replica afresh, as below. The highest local number must also be no lower than the highest the replica holds at any level. If it is lower, stop: the local files carry numbers an older snapshot already covers, and copying one would leave a later restore returning old data. Start the replica afresh, as below.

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

**When a restore is refused with "the replica is damaged".** An earlier restore, or a reset made by hand, numbered its changes under an older snapshot, and any restore of this replica could bring that snapshot back over newer data. Every form of `opsctl restore` is refused. Refused at `source`, nothing was stopped or changed. Refused at `stop`, the data is as it was but the units it names were left stopped; once the replica is afresh, run `sudo opsctl restart crm`. Do not wait and try again: once the new changes pass the snapshot's number the refusal ends, but the damage does not, and a restore then returns old data. The refusal "the replica's newest changes are at level <n> only" comes at `stop` and has the same way out. `opsctl snapshot` reads the same replica, so it can carry the same old data and is no check of it.

- **The database is still on the host.** It is the good copy. Start the replica afresh.
- **The database is gone.** Get the state you want into a snapshot first: one `opsctl snapshot` wrote before the damage, or one made by hand from an earlier moment, both below. Then do steps 1 to 3 of starting afresh and run `sudo opsctl restore crm --from <uri>`, which works on the empty replica and starts `litestream.service`. Later changes are lost.

Do not repair it by copying the snapshot to level 0. Until litestream has shipped again a plain restore would then silently return the snapshot's data, and `--at` a moment when the later changes were live returns the snapshot's data for as long as that history is kept.

**Starting a replica afresh.** The old replica moves to a prefix nothing restores from, and litestream begins again at number 1 with a whole copy of the live database. The app keeps running; every database on the host is unreplicated while litestream is stopped. Until step 5 has passed, run no `opsctl restore` or `opsctl activate` of anything: a restore of `crm` can fail after it has removed the live database, and either can start litestream too early. Broken off, go on from the step that was not finished; if litestream has started before step 4, by a reboot for instance, begin again at step 1 with the same `<date>`.

1. Stop litestream.

   ```
   sudo systemctl stop litestream.service
   ```

2. Move the replica aside, the snapshots at `0009/` first, to a prefix of its own named after today. The service's archives stay where they are. `--copy-props metadata-directive` keeps the time each file was made and asks for no permission the host lacks.

   ```
   sudo aws s3 mv --region us-east-2 --copy-props metadata-directive --recursive s3://ikigenba.dev/sbx/crm/0009/ s3://ikigenba.dev/sbx/damaged/crm/<date>/0009/
   sudo aws s3 mv --region us-east-2 --copy-props metadata-directive --recursive --exclude '*' --include '000?/*' s3://ikigenba.dev/sbx/crm/ s3://ikigenba.dev/sbx/damaged/crm/<date>/
   ```

3. See that the replica is empty. The listing must print its heading and nothing else; if it names a file, run step 2 again. Never go on with a file left.

   ```
   sudo litestream ltx -level all 's3://ikigenba.dev/sbx/crm/?region=us-east-2'
   ```

4. Clear litestream's place and start it.

   ```
   sudo litestream reset /var/opt/ikigenba/crm/state/crm.db
   sudo systemctl start litestream.service
   ```

5. Within one `backup.service_wal_seconds` period the listing of step 3 shows a level 0 file that starts at 1. Then compare a restore to a scratch file with the live database, as in step 4 of the repair above.

`--at` a moment before the move is refused from now on; the files moved aside still hold it, as below. Nothing deletes them: remove them by hand once no earlier moment is wanted, or `devctl space destroy --delete-backups` does with the space.

```
sudo aws s3 rm --region us-east-2 --recursive s3://ikigenba.dev/sbx/damaged/crm/<date>/
```

**Getting an earlier moment into a separate file.** This only reads the replica, damaged or not, and the live database is not touched.

```
sudo mktemp -d /var/tmp/crm-earlier.XXXXXX
sudo litestream restore -o <directory>/crm.db -timestamp <moment> /var/opt/ikigenba/crm/state/crm.db
```

On a damaged replica this is right for a moment before the damage. For a later one it returns, without a word, the data of the level 9 file with the highest number; what was written after the damage is only in the live database. For a replica moved aside, or on a host whose `/etc/litestream.yml` does not name the database, write `<directory>/litestream.yml` and put `-config <directory>/litestream.yml` straight after `litestream restore`. Naming the replica by its URL instead is refused for a moment before the move.

```
dbs:
  - path: /var/opt/ikigenba/crm/state/crm.db
    replica:
      url: s3://ikigenba.dev/sbx/damaged/crm/<date>/
      region: us-east-2
      force-path-style: true
```

To put such a file back as the service's database, make it a snapshot with the files of an archive, `<archive>` being one from `sudo aws s3 ls --region us-east-2 s3://ikigenba.dev/sbx/crm/` and `<now>` a time spelt as the archives are, and restore `--from` that. A damaged replica must be moved aside first.

```
sudo aws s3 cp --region us-east-2 s3://ikigenba.dev/sbx/crm/<archive> <directory>/files.tar.zst
sudo tar --zstd -xpf <directory>/files.tar.zst -C <directory>
sudo mv <directory>/crm.db <directory>/state/crm.db
sudo chown --reference=<directory>/state <directory>/state/crm.db
sudo chmod 600 <directory>/state/crm.db
sudo tar --zstd -cf <directory>/snapshot.tar.zst -C <directory> state
sudo aws s3 cp --region us-east-2 <directory>/snapshot.tar.zst s3://ikigenba.dev/sbx/snapshots/crm/<now>.tar.zst
```

Delete the scratch directory afterwards by its literal path.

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
