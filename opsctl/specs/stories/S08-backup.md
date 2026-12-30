# Stories — backup

A host is disposable; what it holds is not. Everything worth keeping goes to
one S3 prefix that belongs to this host and no other, and comes back from
there. Nothing else on the host reads or writes that prefix, and the host's
own role can reach no other space's. The bucket is the one the account has,
named after the root domain, and the prefix is the space's label:
`s3://ikigenba.dev/sbx/` for the space `sbx`. A bucket name with dots in it
cannot be addressed as a hostname over TLS, so everything on the host that
reaches it — opsctl itself and litestream through the file opsctl generates —
addresses it path-style.

Two different things are kept, so there are two pairs of commands for keeping
them; a snapshot, below, is a third artifact. A **service** is an app the
current release holds, under `/opt/ikigenba/current/<name>/`, together with
its data under `/var/opt/ikigenba/<name>/`, or that data alone; the **host**
is the machine's own configuration, its certificate, and its **accounts**: the
business groups of `S12-groups.md`, the users of `S13-users.md`, and the sshd
host keys that let a client recognise the machine. What is kept of a
service is its data and nothing else: its `state/` and its database. What the
release brought under `/opt/ikigenba/releases/<sha>/<name>/` comes back by
activating a release, and its environment file,
`/etc/opt/ikigenba/<name>/env`, is generated, so a host writes it again
rather than carrying a stale copy forward. A service backup never reads
`/etc/`; a service restore writes there only the service's environment file;
and a host restore never touches `/opt/`, `/etc/opt/`, or `/var/opt/`. A host
restore does write outside `/etc/ikigenba/` and `/etc/letsencrypt/`: it puts
the accounts back, so it writes `/home/<name>/`, `/srv/<slug>/`,
`/etc/ssh/authorized_keys/`, the sshd host keys under `/etc/ssh/`, and, through
the host's own account tools, `/etc/passwd`, `/etc/group`, `/etc/shadow` and
`/etc/gshadow`. No other account is ever read or written: not `ec2-user`, not
the suite's `ikigenba`, no system account, and no home but a user's. Data
and releases change independently: `opsctl activate` and `opsctl rollback`
(`S10-releases.md`) never read or write a backup or a service's `state/`, and
nothing here touches `/opt/ikigenba/`. The one exception is the cutover, the
first activate on a host laid out per app (`S10-releases.md`), which takes a
snapshot of every service as `opsctl snapshot` does, and so reads each
service's `state/`, before it removes anything.

A host about to be discarded has one more thing to do: `opsctl retire`
stops everything, lets litestream ship what it holds, and takes the service
and host backups one last time, so a destroy loses nothing the timers had not
yet copied.

A **snapshot** is the one artifact that carries a service's data whole:
`opsctl snapshot` writes a service's `state/` together with a consistent copy
of its database, and `opsctl restore --from` puts one back.
It is how a space is given data it never made — a golden set, or another
space's data — and nothing on the host takes one on a timer.

Nothing here fits in memory, and nothing needs to. A service's `state/`, its
database and the archives that carry them can each be larger than the memory
the host allots the command, and every backup, snapshot and restore here, the
host's included, streams them whatever their size: what a run reads goes on
as it is read, and what it fetches is written to disk or passed over as it
arrives. A restore puts what arrives on disk beside its destination and swaps
it in whole once all of it has arrived and been checked. What a run holds at
once is fixed copy buffers, one upload part, and each entry's metadata, never
its contents. A command here that could not run in that much is a defect, not
a sizing problem.

The top-level usage gains five lines under `Commands:`:

```
  backup    back up a service's files to S3
  host      back up and restore the host's own configuration
  restore   restore a service from its backups
  retire    stop every service and take the host's final backup
  snapshot  copy a service's files and database to S3 as one tarball
```

Configuration keys:

| key | value |
|---|---|
| `aws.region` | the region the backup bucket lives in, e.g. `us-east-2` |
| `backup.s3_uri` | the prefix this host backs up to, e.g. `s3://ikigenba.dev/sbx/` |
| `backup.host_files_seconds` | how often the host's own configuration is copied; `0` or unset means never |
| `backup.service_files_seconds` | how often every service's files are copied; `0` or unset means never |
| `backup.service_db_seconds` | how often a declared database is snapshotted whole |
| `backup.service_wal_seconds` | how often a declared database's committed changes are shipped |
| `backup.service_wal_prune_seconds` | how often litestream looks for shipped change files it no longer needs; unset means `300` |
| `backup.service_wal_merge_seconds` | how often shipped changes are merged into larger files, one period for each of litestream's levels from 1 up, comma-separated without spaces; unset means `300,1800,10800` |

`backup.service_wal_prune_seconds` takes a positive number of whole seconds,
and `backup.service_wal_merge_seconds` one to eight of them, each greater than
the one before. Any other value is refused by whatever command would generate
`/etc/litestream.yml` from it, naming the key, and the file is left as it was.

## Two mechanisms, and where the line between them falls

A service's files are copied on a timer: `opsctl backup` tars its `state/`
from `/var/opt/ikigenba/<name>/` and writes one object. That is a walk of the filesystem, and it is
honest about being one — it holds whatever was on disk while it ran.

A SQLite database cannot be backed up that way. Copying the file while a
writer is mid-transaction yields a torn file, and its `-wal` companion is a
separate moving target that is meaningless without the exact database it
belongs to. Worse, the application's own connection checkpoints and resets the
WAL on its own schedule, so anything that only runs on a timer finds the
history it needed already folded away.

So a declared database is replicated by `litestream`, which runs continuously
as `litestream.service`. Being resident is the whole point: it holds a read
transaction open so the WAL cannot be reset past what it has not yet shipped,
and it takes `wal_autocheckpoint` away from SQLite so it decides when frames
are folded back. A one-shot run has no mark to hold and would lose
transactions between invocations.

`litestream` is on the host the way `nginx` and `certbot` are: it comes with
the launch template, and `init` checks for it on PATH rather than installing
it. opsctl drives it and never fetches it.

The two mechanisms therefore do not overlap. For a service that declares a
database, `opsctl backup` **excludes** the database file, its `-wal` and
`-shm`, and litestream's own `.<name>-litestream` metadata directory. Those
objects are litestream's and reach S3 by its path, not by the tarball's.

A restore crosses that line, which is why `opsctl restore` stops units and
`opsctl backup` never does. The files step replaces the whole of `state/`, and
the database, its `-wal` and `-shm`, and the metadata directory live there and
are not in the tarball — so that step deletes exactly what litestream has
open, while the service's own process is holding the same file. Both have to be down
before the files land, and the database is rebuilt before either comes back.

A restore is a brief outage, deliberately. It is longer than an upgrade's:
`opsctl activate` restarts only each app's service while its socket keeps
listening, so an upgrade refuses no request, but a restore stops the socket
too, and a request that arrives while it is down is answered with an error by
nginx. That is accepted.

One litestream covers the whole host, so taking it down for one service's
restore stops replication for every database on it. **That window is accepted,
and a litestream unit per database is deliberately not the answer.** Nothing is
damaged by it: a checkpoint folds WAL frames into the database file rather than
discarding them, so every committed transaction stays on disk, and no other
service's files are read or written by a restore. What the window costs is that
those transactions are not yet in S3.

For every database but the restored one, litestream closes the window itself
when it comes back. It finds its place from its metadata directory beside the
database and ships what was committed while it was gone, whether or not an
application reset the WAL meanwhile. The only thing the gap costs is the
ability to restore to an instant inside it. `--at` can name such an instant,
and litestream answers with the closest point it holds at or before it, so a
restore aimed into a gap lands earlier than it was aimed.

The restored database is another case, because its metadata directory goes with
the rest of `state/`. litestream then takes its place from the replica, and
from level 0 alone. It ships each change as a small file at level 0, merges
those into larger files at the levels above, keeps its snapshots at level 9,
and deletes the small files once they are merged, so level 0 can end below the
newest change the replica holds. litestream would then give the restored
database's changes numbers an older snapshot already covers, and a later
restore would return old data without a word. **So every restore of a service
with a database, plain, `--at` or `--from`, looks at the replica first.** When
level 0 is behind and yet holds a change made after that snapshot, the damage is
already done, and the restore refuses in every form, before it stops anything.
Otherwise it looks again once litestream is stopped and before anything of the
service is changed. When level 0 is behind, it copies the newest snapshot to
level 0 under its highest number, and litestream carries on above that with a
whole copy of the restored database. Damage seen only at that second look is
refused there, the data untouched and the units left stopped. When no snapshot
holds the newest changes, level 0 cannot be repaired that way and the restore
refuses, with the service's data as it was.

Until litestream has shipped the restored database, at most one
`backup.service_wal_seconds` period after it starts, the replica still ends at
the state before the restore. The restore does not wait for that, so a second
restore inside that period, or a host lost in it, gets the earlier state back.

What is left is losing the host *during* a restore an operator is running by
hand. That is the accepted risk.

**The two clocks are not synchronised, and are not meant to be.** A restore
takes the newest files at or before the moment asked for and, separately, the
database at that moment itself — so the database is typically newer than the
files around it. The database is what matters; a
missing file is a missing file. An app that needs an artifact to be
transactionally consistent with its rows must keep that artifact **in** the
database.

There is no incremental. SQLite has no incremental backup primitive, and
litestream's compaction merges files it has already shipped rather than
creating a recovery point that did not exist. What can be restored from is a
snapshot and the committed changes after it, and nothing else.

## What is backed up, and what is not

- `/etc/ikigenba/` and `/etc/letsencrypt/` — the host's own configuration,
  the custom domains `opsctl domain` keeps in the configuration store among
  it (`S14-domains.md`), and every certificate lineage, the host's and each
  custom domain's — by `opsctl host backup`, under `host/`, as
  `<timestamp>.tar.zst`.
- The host's accounts, by `opsctl host backup`, under `host/`, as
  `<timestamp>.accounts.tar.zst` beside the configuration object of the same
  run: every business group, its slug, its gid, its service account's uid and
  its members; every user, their name, uid, the gid of their private group,
  their state, `active` or `locked`, and their business groups;
  `/etc/ssh/authorized_keys/<name>` and `/home/<name>/` for each user;
  `/srv/<slug>/` for each business group; and the sshd host keys
  `/etc/ssh/ssh_host_*`, private and public. Every file keeps its numeric
  owner and group, its mode, and its POSIX ACLs, the default ACL on
  `/srv/<slug>/` and what files under it inherited from it included.
- Never `ec2-user`, its home, or any account that is neither a business
  group's nor a user's.
- Every service's `state/`, from `/var/opt/ikigenba/<service>/state/`, under
  the service's own name, by `opsctl backup`. In the tarball it is
  `state/...`, named relative to the service.
- Every declared database, under the service's own name, by `litestream`.
- A snapshot of a service — its `state/` and a copy of its database — under `snapshots/<service>/`, by `opsctl snapshot`, only when
  someone runs it.
- Never `cache/`, wherever it is: it is, by the name, reconstructible.
- Never `/opt/ikigenba/` and never a service's `etc/`: the releases there,
  each app's tree with its `etc/` among them, come back by unpacking and
  activating a release again. An older tarball or snapshot that holds an
  `etc/` still restores; its `etc/` is ignored.
- Never `/etc/opt/ikigenba/`: each service's environment file is generated
  from its manifest, its parameter, the configuration store, and the current
  release, and the command that puts the service in place writes it again.
- Never `/etc/nginx/` and never a unit file: both are generated from the
  configuration store and the current release, so a restored host writes
  them again rather than carrying stale copies forward.
- Never `/run/ikigenba/services.json`: it is generated from the configuration
  store, the current release, and which apps are disabled, so a restored host
  writes it again as well.
- Never `/var/www/acme`, the webroot the CA's HTTP-01 challenges are answered
  from (`S05-nginx.md`): `opsctl nginx apply` creates it when it is missing.

A service is discovered, never registered. On a released host, one where
`/opt/ikigenba/current` exists, a service is an app the release `current`
names — a directory `/opt/ikigenba/current/<name>/` holding `bin/<name>` and
`etc/manifest.toml` — or any `/var/opt/ikigenba/<name>/` holding a `state/`.
An `/opt/<name>/` makes no service there. A service that only keeps state, an
app the current release no longer holds, is a **data-only** service: it has
no units and no manifest, and backup, snapshot, and retire archive its
`state/` all the same. These stories are written for a released host; on a
host still laid out per app (`S07-apps.md`), with no `current`, every command
here keeps that layout's rules: any `/opt/<name>/` holding an `etc/` is a
service too, a manifest is `/opt/<name>/etc/manifest.toml`, a restore takes
an installed app and writes its environment file as that layout's apps have
it, and the services file is `/var/lib/ikigenba/services.json`. A `state/` left
under `/opt/<name>/` by itself is never a service. A per-app host keeps
these rules whichever opsctl runs the command. A fresh host, with no
`current` and no app laid out under `/opt/<name>/`, is different: there a
restore run by the opsctl inside a release,
`/opt/ikigenba/releases/<sha>/opsctl/bin/opsctl`, restores against that
release, as `devctl space create` does between `init` and the first
`activate`, and a restore by an opsctl outside any release is refused.

A service **declares a database** when its manifest in the current release,
`/opt/ikigenba/current/<name>/etc/manifest.toml`, or, for a restore before
the first activate, in the release it runs from, holds a
`[database]` table naming the `engine` and the `path`, relative to the
service's working directory `/var/opt/ikigenba/<name>/`, of the database that
engine owns:

```toml
[database]
engine = "sqlite"
path = "state/crm.db"
```

This mirrors the split `S05-nginx.md` already makes: a service is *discovered* by
what is on disk, and gets more than the baseline only if its manifest asks for
it. There, being an app in the current release is what earns a server block.
Here, a `[database]` table is what earns replication. A data-only service,
which has no manifest, or a manifest that declares no database, has its whole
`state/` in the tarball and nothing else.

`init`'s sequence gains two steps after `nginx.conf`: `litestream`, which
writes `/etc/litestream.yml` from the declared databases and the four settings
`backup.service_db_seconds`, `backup.service_wal_seconds`,
`backup.service_wal_prune_seconds` and `backup.service_wal_merge_seconds`, and
enables `litestream.service`, and `timers`, which writes the two
service and timer pairs that run the two file backups at their periods. The
same step writes the certificate renewal pair `S06-certificates.md` describes; it
is a timer on the host, so it is written where the timers are, but it has no
period key and is always enabled.

`init` is not the only writer of `/etc/litestream.yml`. The file is a pure
function of the manifests of the current release, or, for a restore before
the first activate, of the release it runs from, and those four settings; a
data-only service has no manifest and gets no entry. It names each declared
database by its path under `/var/opt/ikigenba/<service>/` and replicates it to
`<backup.s3_uri><service>/`. Whatever changes a manifest or a database
regenerates it: `opsctl activate` and `opsctl rollback` do, in their
`litestream` step (see `S10-releases.md`), and `opsctl restore` does before it
starts litestream again. Both leave `litestream.service` alone when the regenerated
file is byte for byte the old one. `init` alone enables the unit; the others
assume it is enabled, because `init` ran before any app reached the host.

Two programs delete old backups, each its own, and nothing else does so by age.

litestream prunes its replicas: the generated file turns its retention on. A
declared database is snapshotted whole every `backup.service_db_seconds`, or
every 24 hours, litestream's default, when that is unset. The file keeps
snapshots for two and a half of those periods, a duration, as litestream
0.5.17, the version first boot installs, takes it: 60 hours at the daily
period, which keeps three snapshots. litestream deletes what is older, but
never a database's newest snapshot, however old it is. There is no setting of
its own; it follows from the period. The consequence is that `restore --at`
reaches back to the oldest kept snapshot, about two to three days at the daily
period. The file also says how often litestream merges the changes it shipped
into larger files and how often it looks for the small ones it no longer
needs, from `backup.service_wal_merge_seconds` and
`backup.service_wal_prune_seconds` or their defaults. How long it keeps a
small file once merged is its own default, five minutes.

opsctl prunes its own archives: once `opsctl backup`, `opsctl host backup` or
`opsctl snapshot` has written a new one, it deletes those of the same service,
or of the host, and of the same kind that are more than 30 days older than it.
The age is read from the names. The newest is never deleted, so a service whose
archives stop being written loses none.

The bucket deletes no backup by age. A rule there could take a database's only
snapshot, or an idle service's last tarball, and leave nothing. It may clear
the parts of uploads that never finished.

Some backups nobody deletes, so a person does, by hand: what a removed service
left under its own name and under `snapshots/<service>/`. What a destroyed
space left goes with `devctl space destroy --delete-backups`.

The generated file also tells litestream to address
the bucket path-style (`force-path-style: true` on every replica), because
the bucket's name has dots in it.

## An operator asks what `backup` can do

Command:

```
$ opsctl backup --help
```

```
$ opsctl backup -h
```

Output:

```
Usage: opsctl backup [SERVICE]

Copy every service's state/, /var/opt/ikigenba/SERVICE/state/, to the prefix
in backup.s3_uri, under the service's own name, or just SERVICE when one is
named.

Never copied: /opt/ikigenba/, which 'opsctl activate' brings; cache/;
anything opsctl generates, the service's environment file among them; and --
for a service that
declares a [database] -- the database file, its -wal and -shm, and its
litestream metadata directory. Those are replicated continuously by
litestream.service. The host's own /etc/ikigenba/ and /etc/letsencrypt/ are
'opsctl host backup'.

A service is an app in the current release, /opt/ikigenba/current/SERVICE/,
or any SERVICE whose state/ is kept under /var/opt/ikigenba/SERVICE/. It
declares its database with a [database] table in etc/manifest.toml naming its
engine and its path. 'opsctl init' writes the timer that runs this at
backup.service_files_seconds.

Once a service's tarball is written, its tarballs older than 30 days are
deleted. The newest is always kept.

Configuration keys:
  aws.region      the region the backup bucket lives in
  backup.s3_uri   the prefix this host backs up to
```

Exits 0. The text is on stdout; stderr is empty. It prints for any user.

Preconditions:

- `opsctl` is installed on the host.

Postconditions:

- Nothing has changed.

## The host backs up its services

`ikigenba-backup-services.timer` runs this every
`backup.service_files_seconds`. One line per service, in name order, so the
timer's mail — or an operator running it by hand — says exactly what was
written.

Command:

```
$ sudo opsctl backup
```

Output:

```
crm: ok (2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
dashboard: ok (2026-09-12T03:00:04Z.tar.zst, 1.1 MiB)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, and the host's role can write
  under that prefix.
- `/opt/ikigenba/current` names a release whose apps are `crm` and
  `dashboard`, and no other `/var/opt/ikigenba/<name>/` holds a `state/`.
  `/opt/ikigenba/current/crm/etc/manifest.toml` declares a `[database]` at
  `state/crm.db`; `dashboard`'s declares none.

Postconditions:

- `<backup.s3_uri><service>/2026-09-12T03:00:04Z.tar.zst` holds that
  service's `state/` and nothing else, for each service: no `etc/`, and
  nothing from `/etc/opt/ikigenba/`.
- `crm`'s object holds no `state/crm.db`, no `state/crm.db-wal`, no
  `state/crm.db-shm`, and nothing under `state/.crm.db-litestream/`.
  `dashboard`'s object holds all of its `state/`.
- Every object of one run carries the same timestamp, so a run is one set.
- Nothing on the host has changed, and no earlier backup was overwritten. A
  service's tarballs more than 30 days older than the new one were deleted, as
  the next story shows; nothing else was.
- Running it again writes a new set under a new timestamp.

## The host cleans up backups older than 30 days

Once every line is printed, the run deletes each service's old tarballs. It
does so only for a service whose new tarball was written: one whose line says
`failed` keeps every backup it has. The clean-up says nothing. `opsctl host
backup` does the same for the host's two kinds of object once both are
written, and `opsctl snapshot` for each service's snapshots.

Command:

```
$ sudo opsctl backup crm
```

Output:

```
crm: ok (2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
```

Exits 0. The line is on stdout; stderr is empty.

Preconditions:

- `<backup.s3_uri>crm/` holds `2026-08-12T03:00:04Z.tar.zst`,
  `2026-08-13T03:00:04Z.tar.zst` and `2026-09-11T03:00:02Z.tar.zst`, and what
  litestream replicated.
- `<backup.s3_uri>snapshots/crm/` and `<backup.s3_uri>dashboard/` hold objects
  older than 30 days.

Postconditions:

- `crm/2026-08-12T03:00:04Z.tar.zst` is gone. The tarball exactly 30 days older
  than the new one, the later ones and the new one are there.
- Nothing litestream wrote was deleted, nor anything under another service's
  name, under `host/` or under `snapshots/`, nor any object whose name is not
  one opsctl gives a tarball.

## A clean-up of old backups fails

The new backup is written, which is what the run is for, so a clean-up that
fails changes neither the lines nor the exit code. It is one line on stderr,
naming the object it could not delete, or the prefix when the listing failed.
The other services are still cleaned up, and the next run tries again.

Command:

```
$ sudo opsctl backup; echo "exit $?"
```

Output:

```
crm: ok (2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
dashboard: ok (2026-09-12T03:00:04Z.tar.zst, 1.1 MiB)
opsctl: crm: old archives not removed: s3://ikigenba.dev/sbx/crm/2026-08-12T03:00:04Z.tar.zst: <S3's refusal>
exit 0
```

Exits 0. The `ok` lines are on stdout; the `opsctl:` line is on stderr.
`opsctl snapshot` prints the same line for a service, and `opsctl host
backup` prints it with `host` in the service's place.

Preconditions:

- `backup.s3_uri` is `s3://ikigenba.dev/sbx/`, and `crm/` and `dashboard/`
  there each hold a tarball more than 30 days older than the new ones.
- S3 refuses to delete `crm`'s.

Postconditions:

- Both new tarballs were written. `crm`'s old tarball is still there, and
  `dashboard`'s is gone.

## An operator backs up one service

An operator about to do something risky to one service wants that service's
files in the bucket now, and has no reason to wait for the timer or to touch
the others.

Command:

```
$ sudo opsctl backup crm
```

Output:

```
crm: ok (2026-09-12T14:22:51Z.tar.zst, 1.2 MiB)
```

Exits 0. The line is on stdout; stderr is empty.

Preconditions:

- `crm` is an app in the current release, or `/var/opt/ikigenba/crm/` holds
  a `state/`.

Postconditions:

- One object was written, under `crm/` and no other prefix. No other
  service was read, and no other service's old tarballs were deleted.

## The host backs up a service that only keeps data

`gmail` was in an earlier release and the current one dropped it: `activate`
stopped and removed its units and kept `/var/opt/ikigenba/gmail/`. Its data
is still the host's to keep, so the run backs it up beside the apps, in name
order. It has no manifest, so it declares no database and litestream does not
replicate it: its tarball holds the whole of its `state/`, any database file
in it included. Nothing writes to it, so the walk is a whole copy.

Command:

```
$ sudo opsctl backup
```

Output:

```
crm: ok (2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
dashboard: ok (2026-09-12T03:00:04Z.tar.zst, 1.1 MiB)
gmail: ok (2026-09-12T03:00:04Z.tar.zst, 3.4 MiB)
```

Exits 0. The lines are on stdout; stderr is empty. `opsctl backup gmail`
alone prints only the `gmail` line.

Preconditions:

- As for the `host backs up its services` story, except that
  `/var/opt/ikigenba/gmail/` holds a `state/` with `state/gmail.db` in it,
  while the current release holds no `gmail`.

Postconditions:

- `<backup.s3_uri>gmail/2026-09-12T03:00:04Z.tar.zst` holds all of
  `gmail`'s `state/`, `state/gmail.db` included, and nothing else. `crm`'s
  and `dashboard`'s objects are as in the `host backs up its services` story.
- What litestream replicated for `gmail` while it was in a release is still
  under `<backup.s3_uri>gmail/`: the clean-up deletes only old tarballs.
- Nothing on the host has changed.

## The host backs up a service it cannot read

One service's failure is a fact about that service, so the run reports it and
still backs up everything else — one run tells the operator every problem —
and the exit code says the report holds a failure.

Command:

```
$ sudo opsctl backup; echo "exit $?"
```

Output:

```
crm: failed: /var/opt/ikigenba/crm/state/outbox: permission denied
dashboard: ok (2026-09-12T03:00:04Z.tar.zst, 1.1 MiB)
exit 1
```

Exits 1. The lines are on stdout; stderr is empty.

Preconditions:

- `/var/opt/ikigenba/crm/state/outbox` cannot be read.

Postconditions:

- `dashboard`'s object was written. No object was written for `crm`, and its
  earlier backups are untouched.
- `crm`'s database is unaffected: litestream is still replicating it, and a
  file the tarball could not read is not a file litestream reads.

## The host backs up a service whose state has not moved yet

On a host still laid out per app, `crm` was laid out while a service's
`state/` still lived under `/opt/<name>/`, and its `state/` is still there.
It is not where a backup reads one, and a backup of
`/opt/crm/state/` would be a backup of the old layout, so the run fails `crm` rather than reading the old path or
leaving it out without a word. The failure names the app. As with any other
service's failure, the run still backs up everything else, and the exit code
says the report holds a failure. A `cache/` left under `/opt/<name>/` with no
`state/` beside it does not make a service fail: `cache/` is never backed up.
On a released host an `/opt/<name>/` makes no service, so this cannot arise
there.

Command:

```
$ sudo opsctl backup; echo "exit $?"
```

Output:

```
crm: failed: /opt/crm/state has not moved
dashboard: ok (2026-09-12T03:00:04Z.tar.zst, 1.1 MiB)
exit 1
```

Exits 1. The lines are on stdout; stderr is empty. `opsctl backup crm` alone
prints only the `crm` line and exits 1.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, and the host's role can write
  under that prefix.
- The host is laid out per app: there is no `/opt/ikigenba/current`, and
  `crm` and `dashboard` are installed under `/opt/<name>/`.
- `/opt/crm/` holds `bin/`, `etc/`, `share/`, and `state/`, and
  `/var/opt/ikigenba/crm/` does not exist.
- `dashboard`'s `state/` is under `/var/opt/ikigenba/dashboard/`.

Postconditions:

- `dashboard`'s object was written. No object was written for `crm`, and its
  earlier backups are untouched.
- Nothing on the host has changed: nothing under `/opt/crm/` was moved or
  removed, and `/var/opt/ikigenba/crm/` was not created.

## An operator backs up a service that is not there

Command:

```
$ sudo opsctl backup gmail
```

Output:

```
opsctl: no service 'gmail'
```

Exits 1. The line is on stderr; stdout is empty.

Preconditions:

- The current release holds no `gmail`, and `/var/opt/ikigenba/gmail/` does
  not exist or holds no `state/`. An `/opt/gmail/` does not make `gmail` a
  service on a released host.

Postconditions:

- Nothing has changed. No object was written.

## An agent backs up a host with nowhere to put it

Command:

```
$ sudo opsctl backup
```

Output:

```
opsctl: backup.s3_uri not set
```

Exits 1. The line is on stderr; stdout is empty. With `aws.region` unset the
line is `opsctl: aws.region not set`. `opsctl host backup`,
`opsctl restore`, and `opsctl snapshot` say the same.

Preconditions:

- `backup.s3_uri` is unset or empty.

Postconditions:

- Nothing has changed. Nothing was read and no object was written.

## An operator asks what `host` can do

The host's own configuration is not a service and is not shaped like one:
there is one of it, it lives under `/etc/`, and restoring it replaces what the
machine is rather than what an app holds. Its accounts are the same kind of
thing: they are who may sign in to the machine, not what an app holds. Both
get their own noun for that reason.

Command:

```
$ opsctl host --help
```

```
$ opsctl host -h
```

Output:

```
Usage: opsctl host <subcommand>

Back up and restore the host itself, under 'host/' in backup.s3_uri: its
configuration, /etc/ikigenba/ and /etc/letsencrypt/, and its accounts, every
business group with /srv/SLUG and every user with /home/NAME and their keys,
together with sshd's host keys. No other account is backed up. Nothing under
/opt, /etc/opt, or /var/opt is touched either way -- that is 'opsctl backup'
and 'opsctl restore'.

Subcommands:
  backup    write the configuration and the accounts to S3
  restore   put back the newest backup, recreating its groups and users

'opsctl init' writes the timer that runs the backup at
backup.host_files_seconds.

Once a backup is written, those older than 30 days are deleted. The newest is
always kept.

Configuration keys:
  aws.region      the region the backup bucket lives in
  backup.s3_uri   the prefix this host backs up to
```

Exits 0. The text is on stdout; stderr is empty. It prints for any user.

Preconditions:

- `opsctl` is installed on the host.

Postconditions:

- Nothing has changed.

## The host backs up its own configuration

`ikigenba-backup-host.timer` runs this every `backup.host_files_seconds`.
The configuration store is reconstructible — `devctl space create` writes
every key — but the certificate is not: the CA rate-limits how often it will
issue the same names, so a host rebuilt often can find itself unable to get
one back. Nor are the accounts: the people who sign in, their keys, their
homes, and each business's folder exist only on the host, and a client that
has signed in before knows the host by its sshd host keys.

The run samples one timestamp and writes two objects with it. The accounts
come first, on their own line; their object holds homes and folders, so its
size is given in MiB, as a service's is. Then the configuration, on the line
the host has always printed. An opsctl from before accounts were kept looks
only for `<timestamp>.tar.zst` under `host/`, so it restores the configuration
of a newer backup and passes over the accounts object beside it.

Command:

```
$ sudo opsctl host backup
```

Output:

```
accounts: ok (2026-09-12T03:00:04Z.accounts.tar.zst, 86.3 MiB)
host: ok (2026-09-12T03:00:04Z.tar.zst, 48.2 KiB)
```

Exits 0. The lines are on stdout; stderr is empty. A host with no business
group and no user still writes the accounts object, holding an empty manifest
and the sshd host keys.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, and the host's role can write
  under that prefix.
- The host has the business groups `acme` and `beta` (`S12-groups.md`) and
  the users `alice`, active, in `acme`, and `bob`, locked, in `acme` and
  `beta` (`S13-users.md`).

Postconditions:

- `<backup.s3_uri>host/2026-09-12T03:00:04Z.accounts.tar.zst` holds the
  accounts: a manifest naming `acme` and `beta` with their gids, their service
  accounts' uids and their members, and `alice` and `bob` with their uids, the
  gids of their private groups `alice` and `bob`, their states and their
  business groups; `/etc/ssh/authorized_keys/alice` and
  `/etc/ssh/authorized_keys/bob`; `/home/alice/` and `/home/bob/`;
  `/srv/acme/` and `/srv/beta/`; and every `/etc/ssh/ssh_host_*` file. Every
  file keeps its numeric owner and group, its mode, and its POSIX ACLs.
- `<backup.s3_uri>host/2026-09-12T03:00:04Z.tar.zst` holds `/etc/ikigenba/`
  and `/etc/letsencrypt/`, with their modes, and nothing more than it did
  before accounts were kept.
- Nothing of `ec2-user`'s, of `ikigenba`'s, or of any other account is in
  either object, nor any home but `alice`'s and `bob`'s.
- Nothing under `/opt/`, `/etc/opt/`, or `/var/opt/` was read: no
  environment file is in the backup. Nothing on the host has changed. No
  earlier object was overwritten. Those of either kind more than 30 days older
  than the new ones were deleted, so an accounts object is kept as long as the
  configuration object beside it.
- A configuration object written by this run always has its accounts object
  beside it: the accounts are written first, and a run whose accounts object
  is not written writes no configuration object either.

## The host cannot back up its accounts

A configuration object without its accounts beside it would restore a host
whose people were lost without a word, so when the accounts cannot be
written the configuration is not written either, and the run says both.

Command:

```
$ sudo opsctl host backup
```

Output:

```
accounts: failed: /home/alice/notes: input/output error
host: failed: accounts not written
opsctl: host backup failed
```

Exits 1. The step lines are on stdout; the diagnostic is on stderr.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, and the host's role can write
  under that prefix.
- `/home/alice/notes` cannot be read.

Postconditions:

- No object was written under `<backup.s3_uri>host/`: neither an accounts
  object nor a configuration object. Earlier objects are untouched.
- Nothing on the host has changed.

## An operator gives a rebuilt host its certificate and its people back

`/etc/letsencrypt/` comes back rather than being re-issued, which is the
point. The configuration store comes back with it, so a host restored this way
is configured as the old one was — including any key set by hand that
`space create` would not know to write. The accounts come back with them, so
the people who signed in to the old host sign in to the new one with the keys
they had, find their homes and their businesses' folders as they left them,
and are not warned by ssh that the host has changed.

The restore takes the newest `<timestamp>.tar.zst` under `host/`, as it
always has, and then the `<timestamp>.accounts.tar.zst` with the same
timestamp. It reads both whole and checks every name and id the manifest
holds against the host before it changes anything, so the first two lines are
the two objects and nothing has been written when either fails. Then it puts
`/etc/ikigenba/` and `/etc/letsencrypt/` back as before. Then it creates the
group `shell` if the host has none, as `init`'s hardening does
(`S11-hardening.md`). It recreates each business group, in slug order, the way
`opsctl group add` makes one over a folder already there (`S12-groups.md`):
`/srv/<slug>/` is unpacked first, and the group and its service account are
made over it with the gid and uid the backup holds. Then each user, in name
order, with the uid and private-group gid the backup holds, in `shell` and in
their business groups, with `/home/<name>/` unpacked as it was, owners
included, rather than made fresh, and their key file put back; a user who was
locked is locked again, as `opsctl user lock` leaves one (`S13-users.md`).
Last, the sshd host keys are put back with their modes, sshd's configuration
is checked with `sshd -t`, and sshd is reloaded, so it offers the old host's
keys to the next client; a session already open stays open. A host key the
new host has and the backup lacks is left in place.

An active user gets lingering and `turns.timer` exactly when `opsctl user add`
would give them: when `/etc/systemd/user/turns.timer` is installed. `devctl
space create` runs this restore before `opsctl init`, which is what installs
that file, so on a rebuilt space it is not there yet, and the `users` line says
the timers were not started. They come at that following `init`, which gives
every active user lingering and `turns.timer` once it has written the file
(`S04-init.md`). When the file is installed, the line names the users alone, and each active user has
lingering enabled and `turns.timer` enabled and active in their own manager. A
locked user never gets either.

Command:

```
$ sudo /opt/ikigenba/releases/<sha>/opsctl/bin/opsctl host restore
```

```
$ sudo opsctl host restore
```

Output:

```
source: ok (host/2026-09-12T03:00:04Z.tar.zst, 48.2 KiB)
accounts: ok (host/2026-09-12T03:00:04Z.accounts.tar.zst, 86.3 MiB)
files: ok (/etc/ikigenba, /etc/letsencrypt, 31 files)
groups: ok (acme, beta)
users: ok (alice, bob locked; turns.timer not installed, no timers started)
ssh: ok (3 host keys, sshd reloaded)
```

Exits 0. The lines are on stdout; stderr is empty. A backup whose manifest
names no group gives `groups: ok (none)`, and one that names no user gives
`users: ok (none)`.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, and the host's role can read
  under that prefix.
- `<backup.s3_uri>host/` holds at least one backup, and the newest,
  `2026-09-12T03:00:04Z.tar.zst`, has `2026-09-12T03:00:04Z.accounts.tar.zst`
  beside it, written by the run of "The host backs up its own configuration".
- The host is fresh: it has no business group, no member of `shell` and no
  group `shell`, no account or group named `acme`, `beta`, `alice` or `bob`,
  and no account or group holding any uid or gid the manifest names.
  `/etc/systemd/user/turns.timer` does not exist.

Postconditions:

- `/etc/ikigenba/` and `/etc/letsencrypt/` are exactly what the newest backup
  holds, with their modes. Anything that was there and is not in the backup
  is gone.
- The group `shell` exists. `acme` and `beta` are business groups, each with
  the gid and service-account uid the backup holds, with `/srv/acme/` and
  `/srv/beta/` holding what the backup holds, with their numeric owners,
  modes and ACLs, and each folder with the owner, group, mode, setgid and
  default ACL of a new group's folder. Each folder is a repository members
  commit to as themselves, as `opsctl group add` leaves an adopted one.
- `alice` and `bob` are users with the uids and private-group gids the backup
  holds, in `shell` and exactly their business groups. `/home/alice/` and
  `/home/bob/` hold what the backup holds, owners and modes intact, and
  `/etc/ssh/authorized_keys/alice` and `/etc/ssh/authorized_keys/bob` hold
  the keys the backup holds, owned by root. `alice` can sign in with her key;
  `bob` is locked and cannot sign in. `opsctl user list` shows both as the old
  host's would have, but for `last_sign_in`, which this host's journal does
  not yet hold.
- Lingering is not enabled for either user, and no timer was started.
- Every `/etc/ssh/ssh_host_*` file is the backup's, with its mode; sshd's
  configuration passed `sshd -t`, and sshd was reloaded and offers those keys.
  A host key file the backup does not hold is as it was.
- `ec2-user`, `ikigenba`, every other account and group the host had, and
  every home but `alice`'s and `bob`'s are as they were.
- Nothing under `/opt/`, `/etc/opt/`, or `/var/opt/` was touched, no unit of
  the suite's was started or stopped, and nginx was not reloaded. `opsctl
  init` is what makes the host act on the configuration just restored.
- No object under `<backup.s3_uri>` was written or deleted.
- The custom domains come back with `/etc/ikigenba/`, and their lineages with
  `/etc/letsencrypt/`. After the following `opsctl init`, whose `nginx.conf`
  step applies nginx and creates `/var/www/acme`, the host serves its custom
  domains without obtaining anything — a primary name answers `404` until a
  release that holds `sites` is activated (`S05-nginx.md`) — and the next
  `certbot renew` finds the webroot it answers their challenges from.

## An operator restores a host from a backup that holds no accounts

A backup written before accounts were kept has no
`<timestamp>.accounts.tar.zst` beside its configuration object. The restore
does what it did before such objects existed and says, on the line where the
accounts would be named, that there are none. That is not a failure: the
backup is whole for what it was written to hold. The restore does not look
for an accounts object of any other timestamp.

Command:

```
$ sudo opsctl host restore
```

Output:

```
source: ok (host/2026-09-12T03:00:04Z.tar.zst, 48.2 KiB)
accounts: ok (none in this backup)
files: ok (/etc/ikigenba, /etc/letsencrypt, 31 files)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, and the host's role can read
  under that prefix.
- The newest backup under `<backup.s3_uri>host/` is
  `2026-09-12T03:00:04Z.tar.zst`, and there is no
  `2026-09-12T03:00:04Z.accounts.tar.zst`.

Postconditions:

- `/etc/ikigenba/` and `/etc/letsencrypt/` are exactly what the backup holds,
  as in the previous story.
- No group, user, home, folder, key file or sshd host key was written or
  changed, the group `shell` was not created, and sshd was not reloaded.
- No object under `<backup.s3_uri>` was written or deleted.

## An operator restores accounts onto a host that already uses their ids

A uid or gid is how every file in a home and a folder names its owner, so an
account that came back under another number would own nothing it had. The
restore therefore never renumbers. Before it changes anything it checks each
business group and user the manifest names: a name the host already has, with
the same kind and the same ids, is kept, and anything else that collides
stops the restore. The line names the first collision, groups before users and
each in name order, so the operator can clear it and run the command again.

Command:

```
$ sudo opsctl host restore
```

Output:

```
source: ok (host/2026-09-12T03:00:04Z.tar.zst, 48.2 KiB)
accounts: failed: uid 1002 of bob is carol's on this host
opsctl: host restore failed at accounts
```

Exits 1. The step lines are on stdout; the diagnostic is on stderr. The other
collisions read, on the `accounts` line:

- `accounts: failed: gid 1004 of acme is carol's on this host`, for a gid the
  manifest gives a business group or a user's private group, held on this
  host by a group of another name;
- `accounts: failed: alice on this host has uid 1005, not 1001`, and the same
  with `gid`, for a name the host has as the same kind of account with other
  ids;
- `accounts: failed: acme on this host is not a business group` and
  `accounts: failed: alice on this host is not a user`, for a name the host
  has as an account or group of another kind, a system account or an account
  not in `shell` for instance.

Preconditions:

- As for "An operator gives a rebuilt host its certificate and its people
  back", except that the host has an account `carol`, not named in the
  backup, whose uid is `1002`, the uid the manifest gives `bob`.

Postconditions:

- Nothing has changed: `/etc/ikigenba/` and `/etc/letsencrypt/` are as they
  were, no group, account, home, folder, key file or sshd host key was written,
  and sshd was not reloaded. `carol` is as she was.
- No object under `<backup.s3_uri>` was written or deleted.

## An operator runs a host restore again

A restore may be run again on the host it already ran on, after one that
stopped partway or simply to make sure. Every group and user the backup names
is now on the host with its own name and ids, so the check keeps them, and the
run makes each what the backup holds again: memberships, lock state, key file,
and the contents of each home and folder. The lines are those of the first run.

Command:

```
$ sudo opsctl host restore
```

Output:

```
source: ok (host/2026-09-12T03:00:04Z.tar.zst, 48.2 KiB)
accounts: ok (host/2026-09-12T03:00:04Z.accounts.tar.zst, 86.3 MiB)
files: ok (/etc/ikigenba, /etc/letsencrypt, 31 files)
groups: ok (acme, beta)
users: ok (alice, bob locked; turns.timer not installed, no timers started)
ssh: ok (3 host keys, sshd reloaded)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- "An operator gives a rebuilt host its certificate and its people back" has
  run on this host, and since then `alice` was added to `beta`, `bob` was
  unlocked, and a file was added under `/home/alice/`.
- The host also has a user `dave`, in `acme`, whom the backup does not name.

Postconditions:

- Everything the first run's postconditions say: `alice` is in `acme` alone,
  `bob` is locked again, and `/home/alice/` and every other home and folder
  hold what the backup holds. No group or account was made a second time, and
  no uid or gid changed.
- `dave` is as he was: still a user, still in `acme`, his home and key file
  untouched. `opsctl group members acme` names him beside `alice` and `bob`.

## An operator restores a host whose sshd refuses the restored host keys

The host keys are the last thing the restore puts back, and sshd reads them
with the rest of its configuration, so `sshd -t` may refuse the whole once
they are in place. A configuration sshd refuses is never left to be loaded:
the restore puts back the host keys that were there before, does not reload
sshd, and stops with sshd's own words quoted, as `init` does for a
configuration that fails its check (`S11-hardening.md`). The steps before it
completed and stay in place, so the people are back and a run of the restore
once the configuration is fixed finishes the job.

Command:

```
$ sudo opsctl host restore
```

Output:

```
source: ok (host/2026-09-12T03:00:04Z.tar.zst, 48.2 KiB)
accounts: ok (host/2026-09-12T03:00:04Z.accounts.tar.zst, 86.3 MiB)
files: ok (/etc/ikigenba, /etc/letsencrypt, 31 files)
groups: ok (acme, beta)
users: ok (alice, bob locked; turns.timer not installed, no timers started)
ssh: failed: sshd -t: exit status 255
opsctl: host restore failed at ssh

> Unable to load host key: /etc/ssh/ssh_host_ed25519_key
> sshd: no hostkeys available -- exiting.
```

Exits 1. The step lines are on stdout; the `opsctl:` line, the empty line and
sshd's quoted output are on stderr.

Preconditions:

- As for "An operator gives a rebuilt host its certificate and its people
  back", except that sshd's configuration fails `sshd -t` with the restored
  host keys in place: the backup's `/etc/ssh/ssh_host_ed25519_key`, the one
  host key sshd offers, is one sshd cannot load.

Postconditions:

- Every `/etc/ssh/ssh_host_*` file is the one that was there before the
  restore, with its mode, and sshd was not reloaded, so it offers the keys it
  offered before. A host key file the backup does not hold was left in place.
- `/etc/ikigenba/`, `/etc/letsencrypt/`, the groups, the users, their homes
  and their key files are restored, as in "An operator gives a rebuilt host
  its certificate and its people back".
- No object under `<backup.s3_uri>` was written or deleted.

## An operator asks for a period of zero

A period of `0` — or a key that was never set — is how a space says it
wants no backups of that kind; the periods are opsctl keys `devctl space
create` sets from its own defaults. The unit pair is still written, so an operator
can run one by hand with `systemctl start`, but the timer is left disabled and
stopped and fires nothing.

Command:

```
$ sudo opsctl config set backup.service_files_seconds=0
$ sudo opsctl init
$ systemctl is-enabled ikigenba-backup-services.timer; echo "exit $?"
```

Output:

```
disabled
exit 1
```

Preconditions:

- `opsctl init` reports the host ready.

Postconditions:

- `ikigenba-backup-host.timer` is enabled and active at its period;
  `ikigenba-backup-services.timer` is written, disabled, and not running.
  `ikigenba-renew-certificate.timer` is enabled and active whatever the
  periods say: there is no key that turns renewal off.
- `ikigenba-backup-host.service` runs `opsctl host backup` as root and
  `ikigenba-backup-services.service` runs `opsctl backup` as root; changing a
  period is `opsctl config set` followed by `opsctl init`, because a timer is
  generated from the store and an edit to one would be overwritten by the
  next `init`.
- A space whose periods are all `0` and which has no service declaring a
  database writes nothing on its own, so its prefix stays empty and it can be
  a restore target but never a source of backups.

## An operator asks what `retire` can do

`opsctl backup` never stops a unit, so it cannot capture a database: the
database is litestream's, and litestream ships on its own clock. A host that
is about to be thrown away needs both clocks stopped and read to the end.
That is one verb rather than a flag on `backup`, because it is the one
command here that interrupts service.

Command:

```
$ opsctl retire --help
```

```
$ opsctl retire -h
```

Output:

```
Usage: opsctl retire

Take a host's final backup before it is discarded. Stop every app's socket and
service, sockets first so no request starts a service again, then
litestream.service so it ships every committed change it holds, then copy
every service's files and the host's own configuration and accounts to
backup.s3_uri exactly as 'opsctl backup' and 'opsctl host backup' would.

Nothing is deleted or disabled. The units are left stopped; on a host kept
after all, a reboot or 'opsctl restart APP' brings every enabled app back, and
a disabled app stays down until 'opsctl enable'.

Configuration keys:
  aws.region      the region the backup bucket lives in
  backup.s3_uri   the prefix this host backs up to
```

Exits 0. The text is on stdout; stderr is empty. It prints for any user.

Preconditions:

- `opsctl` is installed on the host.

Postconditions:

- Nothing has changed.

## An operator takes a host's final backup

`devctl space destroy` runs this over ssh before it terminates a space. Each line is one step; the backup lines are the same
lines `opsctl backup` and `opsctl host backup` print, the `accounts` line
before the `host` line, and every object of the run carries one timestamp.

Stopping litestream is what finishes and closes its WAL stream, and that
was verified against 0.5.17 rather than assumed. On stop it has 30 seconds
by default (`shutdown-sync-timeout`) to finish the stream: one more sync of
the database, the frames not yet shipped uploaded with retries, then the
read lock released. The stream is continuous while it runs, so what remains
to finish at stop is at most one WAL period of committed changes, normally
a small upload. Should the stream not close in time, nothing is lost: every
committed change is in the database file on disk, and the tarball this
command writes next holds it; only the replica in S3 is behind. The packaged
unit sets no stop timeout, so systemd's default 90 seconds covers the close.
A second stop signal during the wait skips it.

Command:

```
$ sudo opsctl retire
```

Output:

```
services: ok (crm, dashboard stopped)
litestream: ok (stopped, crm.db synced)
crm: ok (2026-09-12T14:22:51Z.tar.zst, 1.2 MiB)
dashboard: ok (2026-09-12T14:22:51Z.tar.zst, 1.1 MiB)
accounts: ok (2026-09-12T14:22:51Z.accounts.tar.zst, 86.3 MiB)
host: ok (2026-09-12T14:22:51Z.tar.zst, 48.2 KiB)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, and the host's role can write
  under that prefix.
- `/opt/ikigenba/current` names a release whose apps are `crm` and
  `dashboard`, and no other `/var/opt/ikigenba/<name>/` holds a `state/`.
  Their sockets are listening, and their services are active.
  `/opt/ikigenba/current/crm/etc/manifest.toml` declares a `[database]` at
  `state/crm.db`; `dashboard`'s declares none. `litestream.service` is active
  and replicating `crm.db`.

Postconditions:

- `ikigenba-crm.socket`, `ikigenba-crm.service`,
  `ikigenba-dashboard.socket`, `ikigenba-dashboard.service`, and
  `litestream.service` are inactive. The sockets were stopped first, so no
  request reached an app after the run began and none could start a service
  again while the backups were taken. Nothing was disabled, masked, or
  removed; the timers are as they were, and a reboot brings every enabled
  app back.
- litestream was stopped after the services, so no writer was open when it
  shut down, and its shutdown sync shipped every WAL frame it held. The
  replica in S3 holds `crm.db` as of the last committed transaction.
- `<backup.s3_uri>crm/2026-09-12T14:22:51Z.tar.zst`,
  `<backup.s3_uri>dashboard/2026-09-12T14:22:51Z.tar.zst`,
  `<backup.s3_uri>host/2026-09-12T14:22:51Z.accounts.tar.zst`, and
  `<backup.s3_uri>host/2026-09-12T14:22:51Z.tar.zst` exist, with the same
  contents and exclusions the two backup commands write: the accounts object
  holds the host's business groups and users, their homes, folders and key
  files, and the sshd host keys, and nothing of `ec2-user`'s.
- When the accounts cannot be written, the run prints the `accounts: failed:`
  and `host: failed: accounts not written` lines of "The host cannot back up
  its accounts", writes no object under `host/`, and exits 1; the service
  lines and objects are as they would be otherwise, and the units stay
  stopped. No earlier object
  was deleted or overwritten.
- A host with no services prints only the `services: ok (none)`,
  `litestream: ok (stopped)`, `accounts:`, and `host:` lines.
- An app disabled with `opsctl disable` was already inactive, so the
  `services` line names it `already inactive, disabled` — `services: ok
  (crm already inactive, disabled; dashboard stopped)` — and it is backed
  up like any other; it stays disabled, so a host kept after all leaves it
  down after a reboot until `opsctl enable` brings it back.

## A host's final backup takes a service that only keeps data

A data-only service has no units to stop and no database litestream holds,
so the first two steps do not name it; its files are taken with the others,
in name order, on the `opsctl backup` line it would get.

Command:

```
$ sudo opsctl retire
```

Output:

```
services: ok (crm, dashboard stopped)
litestream: ok (stopped, crm.db synced)
crm: ok (2026-09-12T14:22:51Z.tar.zst, 1.2 MiB)
dashboard: ok (2026-09-12T14:22:51Z.tar.zst, 1.1 MiB)
gmail: ok (2026-09-12T14:22:51Z.tar.zst, 3.4 MiB)
accounts: ok (2026-09-12T14:22:51Z.accounts.tar.zst, 86.3 MiB)
host: ok (2026-09-12T14:22:51Z.tar.zst, 48.2 KiB)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- As for the previous story, except that `/var/opt/ikigenba/gmail/` holds a
  `state/`, while the current release holds no `gmail`.

Postconditions:

- Everything the previous story's postconditions say, and
  `<backup.s3_uri>gmail/2026-09-12T14:22:51Z.tar.zst` holds all of `gmail`'s
  `state/`, as `opsctl backup` writes it.

## A host's final backup cannot read one service

As with `opsctl backup`, one service's failure is reported and the rest of
the run proceeds, so the operator sees every problem at once. The units stay
stopped: the run's job was to stop them, and whoever ran it decides whether
the host lives on.

Command:

```
$ sudo opsctl retire; echo "exit $?"
```

Output:

```
services: ok (crm, dashboard stopped)
litestream: ok (stopped, crm.db synced)
crm: failed: /var/opt/ikigenba/crm/state/outbox: permission denied
dashboard: ok (2026-09-12T14:22:51Z.tar.zst, 1.1 MiB)
accounts: ok (2026-09-12T14:22:51Z.accounts.tar.zst, 86.3 MiB)
host: ok (2026-09-12T14:22:51Z.tar.zst, 48.2 KiB)
exit 1
```

Exits 1. The lines are on stdout; stderr is empty.

Preconditions:

- As for the `operator takes a host's final backup` story, and
  `/var/opt/ikigenba/crm/state/outbox` cannot be read.

Postconditions:

- Every unit is inactive. `dashboard`'s object and the host's two objects
  were written; no object was written for `crm`, and its earlier backups are
  untouched. `crm.db` was shipped in full before the files step ran.

## A host's final backup finds a service whose state has not moved yet

On a host still laid out per app, as with a service it cannot read, a `crm`
whose `state/` is still under `/opt/crm/` fails its own line, the one `opsctl backup` prints for it, and the
rest of the run proceeds. The units stay stopped, as they do when any service
fails.

Command:

```
$ sudo opsctl retire; echo "exit $?"
```

Output:

```
services: ok (crm, dashboard stopped)
litestream: ok (stopped)
crm: failed: /opt/crm/state has not moved
dashboard: ok (2026-09-12T14:22:51Z.tar.zst, 1.1 MiB)
accounts: ok (2026-09-12T14:22:51Z.accounts.tar.zst, 86.3 MiB)
host: ok (2026-09-12T14:22:51Z.tar.zst, 48.2 KiB)
exit 1
```

Exits 1. The lines are on stdout; stderr is empty.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, and the host's role can write
  under that prefix.
- The host is laid out per app: there is no `/opt/ikigenba/current`. Two
  services are installed under `/opt/<name>/`, their sockets are listening,
  and their services are active. Neither manifest declares a `[database]`.
- `/opt/crm/` holds `bin/`, `etc/`, `share/`, and `state/`, and
  `/var/opt/ikigenba/crm/` does not exist. `dashboard`'s `state/` is under
  `/var/opt/ikigenba/dashboard/`.

Postconditions:

- Every unit is inactive. `dashboard`'s object and the host's two objects
  were written; no object was written for `crm`, and its earlier backups are
  untouched.
- Nothing under `/opt/crm/` was moved or removed, and
  `/var/opt/ikigenba/crm/` was not created.

## An operator asks what `snapshot` can do

A backup cannot stand a service up somewhere else on its own: its tarball
leaves the database out, because litestream owns it. A snapshot is the
service's data in one object, database included, so it can be put back on any
space. It is taken while the service runs: nothing is stopped. It carries no
credential: the service's secret values are in its environment file, which is
never copied, so a snapshot can be copied anywhere without taking a space's
secrets with it. A database's own rows, token hashes among them, are data and
travel.

Command:

```
$ opsctl snapshot --help
```

```
$ opsctl snapshot -h
```

Output:

```
Usage: opsctl snapshot [SERVICE]

Copy every service's state/, /var/opt/ikigenba/SERVICE/state/, and the
database of a service that declares a [database], to snapshots/<service>/
under the prefix in backup.s3_uri, or just SERVICE when one is named. Every
snapshot of one run carries the same timestamp.

The database copy is rebuilt from the replica litestream.service keeps, so
nothing is stopped; it may trail the live database by the changes litestream
has not yet shipped. Never copied: /opt/ikigenba/, which 'opsctl activate'
brings; cache/; anything opsctl generates, the environment file that holds the
service's secrets among them; and the database's -wal and -shm and its
litestream metadata directory.

'opsctl restore SERVICE --from URI' puts a snapshot back.

Once a service's snapshot is written, its snapshots older than 30 days are
deleted. The newest is always kept.

Configuration keys:
  aws.region      the region the backup bucket lives in
  backup.s3_uri   the prefix this host backs up to
```

Exits 0. The text is on stdout; stderr is empty. It prints for any user.

Preconditions:

- `opsctl` is installed on the host.

Postconditions:

- Nothing has changed.

## An agent snapshots every service on a host

`devctl golden capture` runs this over ssh to capture a space's data whole.
One line per service, in name order, as `opsctl backup` prints them, but each
names the full URI it wrote, because that URI is what `opsctl restore --from`
takes. Every object of one run carries the same timestamp, so a run is one
set, and the services' data agree with one another as closely as one run can
make them.

Command:

```
$ sudo opsctl snapshot
```

Output:

```
crm: ok (s3://ikigenba.dev/sbx/snapshots/crm/2026-09-12T14:22:51Z.tar.zst, 1.3 MiB)
dashboard: ok (s3://ikigenba.dev/sbx/snapshots/dashboard/2026-09-12T14:22:51Z.tar.zst, 1.1 MiB)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, `backup.s3_uri` is
  `s3://ikigenba.dev/sbx/`, and the host's role can read and write under that
  prefix.
- `/opt/ikigenba/current` names a release whose apps are `crm` and
  `dashboard`, both running, and no other `/var/opt/ikigenba/<name>/` holds a
  `state/`. `/opt/ikigenba/current/crm/etc/manifest.toml` declares a
  `[database]` at `state/crm.db`, and litestream has replicated it under
  `<backup.s3_uri>crm/`; `dashboard`'s declares none.

Postconditions:

- `<backup.s3_uri>snapshots/crm/2026-09-12T14:22:51Z.tar.zst` holds `crm`'s
  `state/` and nothing else, and `state/crm.db` in it is a whole, consistent
  database: what the replica held when the run read it, which may trail the
  live database by the changes litestream had not yet shipped. It holds no
  `state/crm.db-wal`, no `state/crm.db-shm`, and nothing under
  `state/.crm.db-litestream/`.
- `<backup.s3_uri>snapshots/dashboard/2026-09-12T14:22:51Z.tar.zst` holds
  all of `dashboard`'s `state/` and nothing else: with no
  database declared there is no replica to read and no copy to make.
- No unit was stopped or started, and `crm`'s live database, its `-wal`, and
  its replica are as litestream left them. Nothing on the host has changed.
- No backup was deleted or overwritten, and no earlier snapshot was
  overwritten. A service's snapshots more than 30 days older than the new one
  were deleted. Running it again writes a new set under a new timestamp.

## An operator snapshots one service

Command:

```
$ sudo opsctl snapshot crm
```

Output:

```
crm: ok (s3://ikigenba.dev/sbx/snapshots/crm/2026-09-12T14:22:51Z.tar.zst, 1.3 MiB)
```

Exits 0. The line is on stdout; stderr is empty.

Preconditions:

- As for the previous story.

Postconditions:

- One object was written, under `snapshots/crm/` and no other prefix. No other
  service was read.

## An agent snapshots a service that only keeps data

A data-only service declares no database, since it has no manifest, so its
snapshot is its whole `state/`, as `dashboard`'s is, and no replica is read
for it — not even what litestream shipped while it was in a release. It is
taken beside the others in name order.

Command:

```
$ sudo opsctl snapshot
```

Output:

```
crm: ok (s3://ikigenba.dev/sbx/snapshots/crm/2026-09-12T14:22:51Z.tar.zst, 1.3 MiB)
dashboard: ok (s3://ikigenba.dev/sbx/snapshots/dashboard/2026-09-12T14:22:51Z.tar.zst, 1.1 MiB)
gmail: ok (s3://ikigenba.dev/sbx/snapshots/gmail/2026-09-12T14:22:51Z.tar.zst, 3.4 MiB)
```

Exits 0. The lines are on stdout; stderr is empty. `opsctl snapshot gmail`
alone prints only the `gmail` line.

Preconditions:

- As for the `agent snapshots every service` story, except that
  `/var/opt/ikigenba/gmail/` holds a `state/` with `state/gmail.db` in it,
  while the current release holds no `gmail`.

Postconditions:

- `<backup.s3_uri>snapshots/gmail/2026-09-12T14:22:51Z.tar.zst` holds all of
  `gmail`'s `state/`, `state/gmail.db` included, and nothing else.
- Nothing on the host has changed. No backup was deleted, and of the earlier
  snapshots only those more than 30 days older than the new one were.

## A snapshot finds a service with no replica yet

A service declares a database that litestream has not replicated — a database
just added to a manifest, or replication that never started. There is nothing
to copy the database from, and a snapshot without its database is a backup
under another name, so that service fails and nothing is written for it. As
with `opsctl backup`, one service's failure is reported and the rest of the run
proceeds, and the exit code says the report holds a failure.

Command:

```
$ sudo opsctl snapshot; echo "exit $?"
```

Output:

```
crm: failed: no replica under the prefix
dashboard: ok (s3://ikigenba.dev/sbx/snapshots/dashboard/2026-09-12T14:22:51Z.tar.zst, 1.1 MiB)
exit 1
```

Exits 1. The lines are on stdout; stderr is empty. A service whose files
cannot be read fails the same way, with the line `opsctl backup` prints for it:
`crm: failed: /var/opt/ikigenba/crm/state/outbox: permission denied`. `opsctl
snapshot crm` alone prints only the `crm` line and exits 1.

Preconditions:

- `/opt/ikigenba/current/crm/etc/manifest.toml` declares a `[database]`,
  and `<backup.s3_uri>crm/` holds nothing litestream wrote.

Postconditions:

- `dashboard`'s object was written. Nothing was written under
  `<backup.s3_uri>snapshots/crm/`, and `crm`'s earlier snapshots are untouched.
- Nothing on the host has changed.

## An operator snapshots a service whose state has not moved yet

A snapshot reads a service's files as `opsctl backup` does, so on a host
still laid out per app a `crm` whose `state/` is still under `/opt/crm/`
fails the same way and with the same line.

Command:

```
$ sudo opsctl snapshot crm; echo "exit $?"
```

Output:

```
crm: failed: /opt/crm/state has not moved
exit 1
```

Exits 1. The lines are on stdout; stderr is empty. `opsctl snapshot` without
a service prints this line for `crm` beside the other services' lines, as
`opsctl backup` does.

Preconditions:

- The host is laid out per app: there is no `/opt/ikigenba/current`.
- `/opt/crm/` holds `bin/`, `etc/`, `share/`, and `state/`, and
  `/var/opt/ikigenba/crm/` does not exist.

Postconditions:

- Nothing was written under `<backup.s3_uri>snapshots/crm/`, and `crm`'s
  earlier snapshots are untouched.
- Nothing on the host has changed: no unit was stopped, nothing under
  `/opt/crm/` was moved or removed, and `/var/opt/ikigenba/crm/` was not
  created.

## An operator snapshots a service that is not there

Command:

```
$ sudo opsctl snapshot gmail
```

Output:

```
opsctl: no service 'gmail'
```

Exits 1. The line is on stderr; stdout is empty.

Preconditions:

- The current release holds no `gmail`, and `/var/opt/ikigenba/gmail/` does
  not exist or holds no `state/`. An `/opt/gmail/` does not make `gmail` a
  service on a released host.

Postconditions:

- Nothing has changed. No object was written.

## An operator asks what `restore` can do

Command:

```
$ opsctl restore --help
```

```
$ opsctl restore -h
```

Output:

```
Usage: opsctl restore SERVICE [--at <timestamp> | --from <uri>]

Replace /var/opt/ikigenba/SERVICE/state/ with a backup, and, when SERVICE
declares a [database], replace that database with what litestream holds.
Without --at or --from both halves are the newest there is. With --from,
everything comes from the one snapshot at that URI instead, database included.
SERVICE must be an app in the current release: its
/opt/ikigenba/current/SERVICE/etc/manifest.toml says what it declares, and
nothing under /opt/ikigenba/ is touched. An etc/ that an older backup or
snapshot holds is ignored. A SERVICE that is not in the current release is
refused.

On a host laid out per app, with no /opt/ikigenba/current, SERVICE must be
installed under /opt/SERVICE/ instead, whichever opsctl runs the restore, and
one that is not, or whose state/ or environment file is still under
/opt/SERVICE/, is refused. On a fresh host, with neither
/opt/ikigenba/current nor any app under /opt/, the opsctl inside a release,
/opt/ikigenba/releases/<sha>/opsctl/bin/opsctl, restores against that
release: SERVICE must be one of its apps, and its manifest there says what it
declares. Any other opsctl refuses to run there at all.

The environment file, /etc/opt/ikigenba/SERVICE/env, is never backed up. The
restore writes it as 'opsctl activate' does, from the parameter
/<host.name>/SERVICE, the manifest, the configuration keys below, and the
commit and label of the release it restores against, reading the parameter
before anything is stopped.

SERVICE's socket and service are stopped for the restore, socket first so no
request starts the service again mid-restore, and started again after it; so
is litestream.service, because the files step deletes the database the app and
litestream both hold open. A restore is a brief outage. An app whose socket
was already stopped is left stopped, unless an earlier failed restore stopped
it: a successful retry on the same running host starts it again. A disabled
app stays disabled: neither of its units is enabled or started. A failed
restore leaves them all stopped.

Before litestream.service comes back, /etc/litestream.yml is regenerated from
the manifests of the release the restore runs against, as 'opsctl activate'
does.

Options:
  --at <timestamp>    restore the service as it was at this RFC 3339 moment
  --from <uri>        restore the service from the snapshot at this s3:// URI

--at governs both halves: the files come from the newest tarball written at or
before that moment, and the database is rebuilt to the moment itself. The two
are not the same instant, because the tarball is written on a timer and the
database is replicated continuously. A moment after the database's last change
gives its newest state.

--from takes state/ and the database from a snapshot 'opsctl snapshot' wrote,
and takes nothing from the backups or litestream's replica. It cannot be
combined with --at.

Configuration keys:
  aws.region      the region the backup bucket lives in; passed to the app as AWS_REGION
  backup.s3_uri   the prefix this host backs up to
  host.name       the fully-qualified name this host answers at
  apps.drain_seconds  how long the app may drain when stopped (default 5)
  backup.service_db_seconds  how often a declared database is snapshotted whole
  backup.service_wal_seconds  how often a declared database's committed changes are shipped
  backup.service_wal_prune_seconds  how often litestream looks for shipped changes to delete (default 300)
  backup.service_wal_merge_seconds  how often shipped changes are merged, one period per level (default 300,1800,10800)
  hosts.domain    the domain hosts are named under; passed to the app
  hosts.zone_id   the hosted zone id of hosts.domain; passed to the app
  hosts.launch_template  the launch template hosts are launched from; passed to the app
  hosts.instance_profile  the instance profile hosts run with; passed to the app
```

Exits 0. The text is on stdout; stderr is empty. It prints for any user.

Preconditions:

- `opsctl` is installed on the host.

Postconditions:

- Nothing has changed.

## An operator puts a service back as it was

The app is running, so the restore stops its socket and its service, and
litestream with them, before the files land; all three come back once the
database is in place. The service is started explicitly, as `activate` starts
it, so an app the restored data breaks shows here rather than at its first
request. The `secrets` step reads this host's parameter for `crm` before
anything is stopped, and the `files` step writes the environment file from it,
the manifest in the current release, and that release's commit and label, as
`opsctl activate` would; the tarball holds no environment file. The `db` line is
the database's own newest point, which is later than the tarball's: the tarball
is written on a timer and the database is replicated continuously. The
`litestream` line is `/etc/litestream.yml` regenerated from the current
release's manifests; a restore changes no manifest, so here the file is unchanged and
the line says so.

Command:

```
$ sudo opsctl restore crm
```

Output:

```
source: ok (crm/2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
secrets: ok (3 keys)
stop: ok (ikigenba-crm.socket, ikigenba-crm.service, litestream.service)
files: ok (/etc/opt/ikigenba/crm/env, /var/opt/ikigenba/crm/state, 12 files)
db: ok (/var/opt/ikigenba/crm/state/crm.db, newest 2026-09-12T09:07:11Z)
litestream: ok (unchanged)
start: ok (litestream.service, ikigenba-crm.socket, ikigenba-crm.service)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- `aws.region` is `us-east-2` and `backup.s3_uri` is set, and the host's
  role can read under that prefix.
- `<backup.s3_uri>crm/` holds at least one tarball and litestream has
  replicated `crm`'s database there. The replica's level 0 holds its newest
  change.
- `/opt/ikigenba/current` names the release
  `c604e32a4b1f9d07e5c38a26b1d4f0e97a3c5b18`, whose `label` is `r142`.
- `crm` is in the current release:
  `/opt/ikigenba/current/crm/etc/manifest.toml` is the one `S07-apps.md`
  shows, `/opt/ikigenba/current/crm/bin/crm` exists, and its units are the
  ones `activate` wrote, naming `/etc/opt/ikigenba/crm/env`.
  `/sbx.ikigenba.dev/crm` holds every name the manifest's `secrets` lists.
- `ikigenba-crm.socket` is listening.

Postconditions:

- `/var/opt/ikigenba/crm/state/` is what the newest tarball holds, and then
  `/var/opt/ikigenba/crm/state/crm.db` is what litestream restored. Anything
  that was there and is in neither is gone. Had the tarball been an older one
  holding an `etc/`, that `etc/` would have been ignored.
- `/etc/opt/ikigenba/crm/env` is what `opsctl activate` would write from
  this host's parameter and the manifest in the current release: mode
  `0600`, every secret the manifest names, its `[env]`, `DRAIN_SECONDS`,
  `IKIGENBA_SERVICES=/run/ikigenba/services.json`,
  `IKIGENBA_COMMIT=c604e32a4b1f9d07e5c38a26b1d4f0e97a3c5b18`,
  `IKIGENBA_RELEASE=r142`, `AWS_REGION=us-east-2`, and an
  `IKIGENBA_HOSTS_*` line for each `hosts.*` key that is set, in the order
  `S10-releases.md` gives. Had the current release no label, there would be
  no `IKIGENBA_RELEASE` line. The values are never printed.
- Nothing under `/opt/ikigenba/` was written: the code and the manifest on
  the host are the release's business, not the restore's.
- `ikigenba-crm.socket` is listening, `ikigenba-crm.service` is active, and
  `litestream.service` is running, replicating the restored database to
  `<backup.s3_uri>crm/` as before. The app was down for the length of the
  restore and for no longer; a request that arrived meanwhile found no socket
  and was answered by nginx with an error.
- `/etc/litestream.yml` is byte for byte as it was: no manifest changed.
- `/run/ikigenba/services.json` has been rewritten from the store, the
  current release, and which apps are disabled. No line reports it.
- No unit was enabled or disabled, and nginx was not reloaded.
- The restore itself deleted no object under `<backup.s3_uri>`, and wrote none,
  since the replica's level 0 held its newest change; the story of a replica
  whose level 0 is behind shows the one object it can write. What litestream
  ships once it is running again is litestream's business, not the restore's.
- Until that first ship, at most one `backup.service_wal_seconds` period, the
  replica still ends at the state before the restore.

## An operator puts a service back as it was at a moment

Something went wrong during the day and the operator knows roughly when. `--at`
names the moment, and both halves answer to it: the files are the newest
tarball written at or before it, and the database is rebuilt to the moment
itself. The `db` line reports the moment asked for rather than a newest.

Command:

```
$ sudo opsctl restore crm --at 2026-09-11T18:00:00Z
```

Output:

```
source: ok (crm/2026-09-11T03:00:02Z.tar.zst, 1.2 MiB)
secrets: ok (3 keys)
stop: ok (ikigenba-crm.socket, ikigenba-crm.service, litestream.service)
files: ok (/etc/opt/ikigenba/crm/env, /var/opt/ikigenba/crm/state, 12 files)
db: ok (/var/opt/ikigenba/crm/state/crm.db, at 2026-09-11T18:00:00Z)
litestream: ok (unchanged)
start: ok (litestream.service, ikigenba-crm.socket, ikigenba-crm.service)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, and the host's role can read
  under that prefix.
- `<backup.s3_uri>crm/` holds a tarball written at or before
  `2026-09-11T18:00:00Z`, and litestream's objects there cover that moment.
- `ikigenba-crm.socket` is listening.

Postconditions:

- Everything the ordinary restore's postconditions say, except that
  `/var/opt/ikigenba/crm/state/` is the `2026-09-11T03:00:02Z` tarball's and `/var/opt/ikigenba/crm/state/crm.db`
  is the database as it stood at `2026-09-11T18:00:00Z`.
- Backups written after that moment were read past and not deleted, and
  `<backup.s3_uri>crm/` holds what it held before, but for the one object the
  restore writes when the replica's level 0 is behind.
- litestream replicates forward from the restored database. The history it
  wrote after the requested moment is litestream's to reconcile, and the
  restore does not remove it.

## An operator asks for a moment with no backup before it

The tarball is one half that can be missing: the files begin at the first
timer run. A moment before the first tarball has nothing to restore the files
from, and the restore stops before it stops anything.

Command:

```
$ sudo opsctl restore crm --at 2026-08-01T00:00:00Z
```

Output:

```
source: failed: crm: no backup at or before 2026-08-01T00:00:00Z
opsctl: restore crm failed at source
```

Exits 1. The failed step is on stdout; the diagnostic is on stderr.

Preconditions:

- `<backup.s3_uri>crm/` holds tarballs, and the oldest is newer than
  `2026-08-01T00:00:00Z`.

Postconditions:

- Nothing has changed. No unit was stopped and nothing under `/opt/ikigenba/`,
  `/etc/opt/ikigenba/crm/`, or `/var/opt/ikigenba/crm/` was written.

## An operator asks for a moment after the last change

A database that has been idle has no change near the moment asked for, and its
state then is its newest state. So a moment after the last change, one in the
future included, restores the newest, and the `db` line reports the moment
asked for as always.

Command:

```
$ sudo opsctl restore crm --at 2026-09-12T12:00:00Z
```

Output:

```
source: ok (crm/2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
secrets: ok (3 keys)
stop: ok (ikigenba-crm.socket, ikigenba-crm.service, litestream.service)
files: ok (/etc/opt/ikigenba/crm/env, /var/opt/ikigenba/crm/state, 12 files)
db: ok (/var/opt/ikigenba/crm/state/crm.db, at 2026-09-12T12:00:00Z)
litestream: ok (unchanged)
start: ok (litestream.service, ikigenba-crm.socket, ikigenba-crm.service)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- As for the ordinary restore. The last change litestream shipped for `crm` is
  from `2026-09-12T09:07:11Z`, and the newest tarball at or before the moment
  is `2026-09-12T03:00:04Z.tar.zst`.

Postconditions:

- Everything the ordinary restore's postconditions say:
  `/var/opt/ikigenba/crm/state/crm.db` is the database's newest state.

## An operator asks for a moment before the database's history

The files reach back 30 days and the database only two or three, so a moment
can have a tarball and no database. That is known before anything is stopped:
the restore asks litestream whether it can rebuild the moment, and refuses at
`source` when it cannot, rather than leave the service without its database.
When no tarball is old enough either, the missing tarball is what the line
names, as in the story above.

Command:

```
$ sudo opsctl restore crm --at 2026-09-01T18:00:00Z
```

Output:

```
source: failed: crm: no database backup at or before 2026-09-01T18:00:00Z
opsctl: restore crm failed at source
```

Exits 1. The failed step is on stdout; the diagnostic is on stderr.

Preconditions:

- `<backup.s3_uri>crm/` holds a tarball written before `2026-09-01T18:00:00Z`,
  and the oldest state litestream keeps there is newer than that.

Postconditions:

- Nothing has changed. No unit was stopped and nothing under `/opt/ikigenba/`,
  `/etc/opt/ikigenba/crm/`, or `/var/opt/ikigenba/crm/` was written.
- No object under `<backup.s3_uri>` was written or deleted.

## An operator restores over a replica whose level 0 is behind

The replica is whole, but its newest change is no longer at level 0, where
litestream looks for its place once its metadata is gone. The restore puts it
back there before it changes anything, and prints nothing about it. `--at` and
`--from` do the same.

Command:

```
$ sudo opsctl restore crm
```

Output:

```
source: ok (crm/2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
secrets: ok (3 keys)
stop: ok (ikigenba-crm.socket, ikigenba-crm.service, litestream.service)
files: ok (/etc/opt/ikigenba/crm/env, /var/opt/ikigenba/crm/state, 12 files)
db: ok (/var/opt/ikigenba/crm/state/crm.db, newest 2026-09-12T09:07:11Z)
litestream: ok (unchanged)
start: ok (litestream.service, ikigenba-crm.socket, ikigenba-crm.service)
```

Exits 0. The lines are on stdout; stderr is empty. `newest` is the time of
the earliest file left that holds the newest change, never that of the
restore's copy.

Preconditions:

- As for the ordinary restore, except that the highest number under
  `<backup.s3_uri>crm/` is `0000000000000a3f`, the snapshot
  `0009/0000000000000001-0000000000000a3f.ltx` ends at it, and `0000/` holds
  nothing or ends lower, with no change made after that snapshot. A file that
  only reached the bucket after it, because litestream shipped it late, does not
  count.

Postconditions:

- Everything the ordinary restore's postconditions say, except that the
  restore wrote one object,
  `<backup.s3_uri>crm/0000/0000000000000a3f-0000000000000a3f.ltx`, a copy of
  that snapshot. The snapshot is still there, and nothing was deleted.
- litestream numbers the restored database's changes above
  `0000000000000a3f`, so once they are shipped a later restore returns them.

## An operator restores over a replica whose level 0 cannot be repaired

Only a snapshot can stand in at level 0. When the newest change is in a merged
file and in no snapshot, going on would let a later restore return old data,
so the restore stops where it is, before it touches the service's data.
`--at` and `--from` are refused the same way.

Command:

```
$ sudo opsctl restore crm; echo "exit $?"
```

Output:

```
source: ok (crm/2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
secrets: ok (3 keys)
stop: failed: crm: the replica's newest changes are at level 1 only; level 0 cannot be repaired from it
opsctl: restore crm failed at stop

ikigenba-crm.socket, ikigenba-crm.service, and litestream.service were left stopped
exit 1
```

Exits 1. The step lines are on stdout; the diagnostic is on stderr. The level
is the lowest that holds the newest change. A replica that can no
longer be listed by then, or a copy S3 refuses, fails the same step with its own
reason.

Preconditions:

- `ikigenba-crm.socket` is listening.
- The highest number under `<backup.s3_uri>crm/` is that of a file in `0001/`,
  and neither `0000/` nor `0009/` holds a file that ends at it.

Postconditions:

- `/var/opt/ikigenba/crm/state/`, its database and litestream's metadata
  included, and `/etc/opt/ikigenba/crm/env` are as they were.
- `ikigenba-crm.socket`, `ikigenba-crm.service`, and `litestream.service` are
  stopped, and none was enabled or disabled. No database on this host is being
  replicated until litestream is started: `systemctl start
  litestream.service` and `opsctl restart crm` bring both back on the data
  that was there.
- No object under `<backup.s3_uri>` was written or deleted.

## An operator restores over a damaged replica

A restore that did not look at the replica first, or a litestream reset made by
hand, may have left changes numbered under an older snapshot. Level 0 then ends
below the snapshot yet holds changes made after it, and litestream would return
the snapshot's old data without a word. So the restore is refused, before
anything is stopped or changed, and the service runs on. `--at` any moment the
replica reaches back to and `--from` any snapshot are refused with the same
line: they could still give the
right data themselves, but would leave a replica from which the next plain
restore silently brings the old snapshot back. How the replica is made good
again, and how an earlier moment's data is got out of it meanwhile, is in
opsctl's `AGENTS.md`.

What counts is when a change was made, not when it reached the bucket: a host
that is still shipping a backlog under a snapshot, or was lost while doing so,
leaves a healthy replica and is not refused.

Not every damage is caught. Once the new numbers have passed the old snapshot's,
the replica looks like any other, and a restore can return old data until a
newer snapshot covers it. The same holds when `0000/` has been emptied from
outside, which litestream never does. And once a damaged replica has been repaired by copying
the snapshot to level 0 by hand, `--at` a moment when the later changes were live
returns the snapshot's data.

Command:

```
$ sudo opsctl restore crm; echo "exit $?"
```

```
$ sudo opsctl restore crm --at 2026-09-12T02:00:00Z; echo "exit $?"
```

```
$ sudo opsctl restore crm --from s3://ikigenba.dev/sbx/snapshots/crm/2026-09-11T14:22:51Z.tar.zst; echo "exit $?"
```

Output:

```
source: failed: crm: the replica is damaged: level 0 is newer than the snapshot above it
opsctl: restore crm failed at source
exit 1
```

Exits 1. The step line is on stdout; the diagnostic is on stderr. A replica that
cannot be listed, or a file of it that cannot be read, fails the same step with
its own reason. Damage that shows only once litestream is stopped is refused with
the same reason at the `stop` step, and that refusal leaves the units stopped.

Preconditions:

- `ikigenba-crm.socket` is listening and `litestream.service` is running.
- The highest number under `<backup.s3_uri>crm/` is that of a snapshot in
  `0009/` made at `2026-09-12T04:00:00Z`. `0000/` ends lower, and its last file
  was made at `2026-09-12T09:07:11Z`.

Postconditions:

- Nothing has changed. No unit was stopped, no parameter was read, and nothing
  under `/opt/ikigenba/`, `/etc/opt/ikigenba/crm/`, or
  `/var/opt/ikigenba/crm/` was written.
- No object under `<backup.s3_uri>` was written or deleted, so the same restore
  is refused again, and so is any other.

## An operator puts back a service that keeps no database

With no `[database]` in the manifest there is nothing for litestream to have
replicated, and the whole of `state/` was in the tarball. The `db` line is
absent rather than reported as skipped: a line claiming a database was handled
would be a lie about what is on disk. litestream is absent from the `stop:` and
`start:` lines for the same reason, and there is no `litestream` line at all:
this service gave it nothing to hold, so the restore has no cause to take it
down, no cause to regenerate its configuration, and no cause to say it did.

Command:

```
$ sudo opsctl restore dashboard
```

Output:

```
source: ok (dashboard/2026-09-12T03:00:04Z.tar.zst, 1.1 MiB)
secrets: ok (0 keys)
stop: ok (ikigenba-dashboard.socket, ikigenba-dashboard.service)
files: ok (/etc/opt/ikigenba/dashboard/env, /var/opt/ikigenba/dashboard/state, 40 files)
start: ok (ikigenba-dashboard.socket, ikigenba-dashboard.service)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- `dashboard` is in the current release, and
  `/opt/ikigenba/current/dashboard/etc/manifest.toml` declares no
  `[database]` and no secrets.
- `ikigenba-dashboard.socket` is listening.

Postconditions:

- `/var/opt/ikigenba/dashboard/state/` is exactly what the tarball holds, and
  is the whole of it. `/etc/opt/ikigenba/dashboard/env` is what `opsctl
  activate` would write: no secrets, the manifest's `[env]`,
  `DRAIN_SECONDS`, `IKIGENBA_SERVICES`, `IKIGENBA_COMMIT`,
  `IKIGENBA_RELEASE` when the current release has a label, `AWS_REGION`, and an
  `IKIGENBA_HOSTS_*` line for each `hosts.*` key that is set. No litestream
  call was made, `/etc/litestream.yml` was
  not regenerated, and `litestream.service` was left running throughout, still
  replicating every other service's database.
- `ikigenba-dashboard.socket` is listening and `ikigenba-dashboard.service`
  is active again.

## An operator restores a service that was already stopped

A restore puts a service's data back; it does not decide whether the service
should be running. An app is stopped when its socket is: a service that is
inactive behind a listening socket is only idle, and the next request starts
it. An operator who stopped `crm` on purpose — its socket and its service,
mid-incident or to hold it down while they look at it — gets it back stopped, and the report
says so rather than leaving them to find out. litestream is a different matter:
the restore took it down for its own reasons, so the restore puts it back.

Command:

```
$ sudo opsctl restore crm
```

Output:

```
source: ok (crm/2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
secrets: ok (3 keys)
stop: ok (litestream.service; ikigenba-crm.socket, ikigenba-crm.service already inactive)
files: ok (/etc/opt/ikigenba/crm/env, /var/opt/ikigenba/crm/state, 12 files)
db: ok (/var/opt/ikigenba/crm/state/crm.db, newest 2026-09-12T09:07:11Z)
litestream: ok (unchanged)
start: ok (litestream.service; ikigenba-crm.socket, ikigenba-crm.service left inactive)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- `crm` is in the current release, and `ikigenba-crm.socket` and
  `ikigenba-crm.service` are both inactive.

Postconditions:

- Everything the ordinary restore's postconditions say, and: the socket and
  the service are still inactive and neither was started, so no request can
  reach `crm`. `litestream.service` is running again.
- No unit was enabled or disabled. Whether `crm` comes up at the next boot is
  what it was before the restore.

## An operator restores a disabled app

A disabled app stays disabled through a restore, as through every operation
but `opsctl enable`. The restore puts its data back and cycles litestream,
and leaves both of the app's units disabled and stopped, so its names go on
answering `503`. Repairing an app's data while it is held down is a reason to
have disabled it.

Command:

```
$ sudo opsctl restore crm
```

Output:

```
source: ok (crm/2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
secrets: ok (3 keys)
stop: ok (litestream.service; ikigenba-crm.socket, ikigenba-crm.service already inactive, disabled)
files: ok (/etc/opt/ikigenba/crm/env, /var/opt/ikigenba/crm/state, 12 files)
db: ok (/var/opt/ikigenba/crm/state/crm.db, newest 2026-09-12T09:07:11Z)
litestream: ok (unchanged)
start: ok (litestream.service; ikigenba-crm.socket, ikigenba-crm.service left disabled)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- `crm` is in the current release and disabled: both its units are disabled
  and inactive.

Postconditions:

- Everything the ordinary restore's postconditions say about `/opt/ikigenba/`,
  `/etc/opt/ikigenba/crm/env`, `/var/opt/ikigenba/crm/`, and litestream.
- Both of `crm`'s units are still disabled and inactive; neither was enabled
  or started, `/run/ikigenba/crm.sock` does not exist, and nginx was not
  reloaded, so `crm`'s names still answer `503`.
- `/run/ikigenba/services.json` has been rewritten, and still gives `crm`
  `"enabled": false`.
- A retry after a failed restore of a disabled app leaves it disabled too: a
  failed restore stops units but never disables them, and a disabled app is
  never one the restore stopped.

## An operator retries a restore that failed

`crm` was running when the operator first ran the restore. That attempt stopped
it and litestream, put the files in place, and then failed at `db` — no
snapshot under the prefix, the shape the "files but no database" story below
shows — and left both units stopped. The operator puts the cause right, or the
replica appears, and runs the same command again on the same running host. The
retry finds `crm`'s socket and service inactive, but the operator did not stop
them:
the earlier failed restore did, so once the restore succeeds the retry starts it
again and the outage the first attempt began ends here. A restore cut short
after it began to stop units, by a lost connection or a kill, is run again the
same way.

Command:

```
$ sudo opsctl restore crm
```

Output:

```
source: ok (crm/2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
secrets: ok (3 keys)
stop: ok (litestream.service; ikigenba-crm.socket, ikigenba-crm.service already inactive)
files: ok (/etc/opt/ikigenba/crm/env, /var/opt/ikigenba/crm/state, 12 files)
db: ok (/var/opt/ikigenba/crm/state/crm.db, newest 2026-09-12T09:07:11Z)
litestream: ok (unchanged)
start: ok (litestream.service, ikigenba-crm.socket, ikigenba-crm.service)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- The previous restore of `crm` on this boot failed after stopping
  `ikigenba-crm.socket` and `ikigenba-crm.service`; the socket was listening
  before it. Nothing has restarted
  the host since.
- Whatever made it fail has been put right: litestream's objects for `crm`
  are now under `<backup.s3_uri>crm/`.

Postconditions:

- Everything the ordinary restore's postconditions say: `crm`'s socket is
  listening, its service is active again, and `litestream.service` is
  running, replicating the restored database.
- When the first attempt had already repaired the replica's level 0, the retry
  finds it level and copies nothing, or copies a newer snapshot when litestream
  has shipped one since.
- An app the operator had stopped on purpose before the first attempt would
  instead have been left inactive, as in the previous story: the retry starts
  only what a restore stopped.
- No unit was enabled or disabled. After a reboot the enabled units come up
  on their own, so a retry then finds it listening and treats it as the
  ordinary case.

## An operator restores a service with no backups

Command:

```
$ sudo opsctl restore gmail
```

Output:

```
source: failed: no backups for gmail under s3://ikigenba.dev/sbx/
opsctl: restore gmail failed at source
```

Exits 1. The failed step is on stdout; the diagnostic is on stderr.

Preconditions:

- `gmail` is in the current release, and `<backup.s3_uri>gmail/` holds no
  object.

Postconditions:

- Nothing has changed. No unit was stopped, and nothing under `/opt/ikigenba/`,
  `/etc/opt/ikigenba/gmail/`, or `/var/opt/ikigenba/gmail/` was written.

## A restore finds files but no database

The tarball and the database reach S3 by two different paths, so one can be
there without the other — a prefix staged by hand, a service whose litestream
replication never started, a `[database]` added to a manifest after the last
backup. The files are restored before the database is looked for, so the steps
that ran say so and the restore stops where it failed.

Nothing is started again. `crm` would come up on the tarball's files with no
database under them, which is a worse state than being down, and litestream
would be asked to replicate a database that is not there. Leaving both stopped
is what makes the failure visible and safe to re-run, and the diagnostic says
so, because an operator who reads only the error still has to know the app
and litestream are down. The `litestream` step comes after `db`, so `/etc/litestream.yml`
was not regenerated either: a database that is not on disk is not written
into the configuration.

Command:

```
$ sudo opsctl restore crm; echo "exit $?"
```

Output:

```
source: ok (crm/2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
secrets: ok (3 keys)
stop: ok (ikigenba-crm.socket, ikigenba-crm.service, litestream.service)
files: ok (/etc/opt/ikigenba/crm/env, /var/opt/ikigenba/crm/state, 12 files)
db: failed: no snapshot under the prefix
opsctl: restore crm failed at db

ikigenba-crm.socket, ikigenba-crm.service, and litestream.service were left stopped
exit 1
```

Exits 1. The `ok` and `failed` step lines are on stdout; the diagnostic is on stderr.

Preconditions:

- `<backup.s3_uri>crm/` holds a tarball, and litestream has replicated
  nothing for `crm`.
- `crm` is in the current release, and
  `/opt/ikigenba/current/crm/etc/manifest.toml` declares a `[database]`.
- `ikigenba-crm.socket` is listening.

Postconditions:

- `/var/opt/ikigenba/crm/state/` is the tarball's, `/etc/opt/ikigenba/crm/env`
  is written as in the ordinary restore, and there is no database at `/var/opt/ikigenba/crm/state/crm.db`: the tarball
  never held one.
- `ikigenba-crm.socket`, `ikigenba-crm.service`, and `litestream.service` are
  all stopped, and none was enabled or disabled. No database on this host is being
  replicated until one of them is started. `/etc/litestream.yml` and
  `/run/ikigenba/services.json` are as they were before the restore.
- Nothing was rolled back. The host is left where an operator can look at it,
  and re-running the restore once the database objects are in place finishes
  the job and starts both.

## An operator restores a service that is not in the current release

A restore puts a service's data back under the app that is already there. It
takes what the service declares, its database and its secrets, from the
app's manifest in the current release, because a backup holds no `etc/`, and
it writes the environment file the app's unit reads. A service the current
release does not hold has neither, so the restore refuses at the `source`
step, before it reads a backup or stops anything. That is true of a release
that never held `crm` and of a data-only `crm`, one a later release dropped
with only `/var/opt/ikigenba/crm/state/` left. `--at` and `--from` are refused
the same way.

Command:

```
$ sudo opsctl restore crm
```

Output:

```
source: failed: crm is not in the current release
opsctl: restore crm failed at source
```

Exits 1. The failed step is on stdout; the diagnostic is on stderr.

Preconditions:

- `/opt/ikigenba/current` names a release, and it holds no `crm`.
  `/var/opt/ikigenba/crm/` may or may not exist; an `/opt/crm/` left on the
  host changes nothing.

Postconditions:

- Nothing has changed. No unit was stopped, `litestream.service` was not
  touched, and nothing under `/opt/ikigenba/`, `/etc/opt/ikigenba/crm/`, or
  `/var/opt/ikigenba/crm/` was created or written.
- No object under `<backup.s3_uri>` was read, written, or deleted.
- After an `activate` of a release that holds `crm`, the same restore runs as
  the ordinary restore does.

## An agent restores a service before the first activate

`devctl space create` gives a new space its data before any app runs there:
after `init` and before the first `activate`, it runs the restore with the
opsctl inside the release it is about to activate, by absolute path. There is
no `current`, so that opsctl restores against its own release, found from its
own location: `crm`'s manifest is
`/opt/ikigenba/releases/c604e32a4b1f9d07e5c38a26b1d4f0e97a3c5b18/crm/etc/manifest.toml`,
and the environment file is written as `activate` writes it for that release.
The release has no `label` file yet, since `activate` writes it, so the
environment file carries no `IKIGENBA_RELEASE`.
Otherwise it is the ordinary restore, with one difference: it starts nothing
that was not already running. `crm` has no units yet, so there is none to stop
or start, and the `stop` and `start` lines name only `litestream.service`,
which `init` left running. `/etc/litestream.yml` now names `crm`'s database,
so the `litestream` line names it.

Command:

```
$ sudo /opt/ikigenba/releases/c604e32a4b1f9d07e5c38a26b1d4f0e97a3c5b18/opsctl/bin/opsctl restore crm
```

Output:

```
source: ok (crm/2026-09-12T03:00:04Z.tar.zst, 1.2 MiB)
secrets: ok (3 keys)
stop: ok (litestream.service)
files: ok (/etc/opt/ikigenba/crm/env, /var/opt/ikigenba/crm/state, 12 files)
db: ok (/var/opt/ikigenba/crm/state/crm.db, newest 2026-09-12T09:07:11Z)
litestream: ok (state/crm.db)
start: ok (litestream.service)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- The host is fresh and `init` has run: there is no `/opt/ikigenba/current`,
  no app is installed under `/opt/<name>/`, no app has units, and
  `litestream.service` is running.
- The release is unpacked at
  `/opt/ikigenba/releases/c604e32a4b1f9d07e5c38a26b1d4f0e97a3c5b18/`, with
  no `label` file, and its `crm/etc/manifest.toml` declares a
  `[database]` at `state/crm.db` and three secrets.
- `aws.region`, `backup.s3_uri`, and `host.name` are set; `<backup.s3_uri>crm/`
  holds a tarball and litestream's objects for `crm`; `/sbx.ikigenba.dev/crm`
  holds every name the manifest's `secrets` lists.

Postconditions:

- `/var/opt/ikigenba/crm/state/` is what the newest tarball holds, and
  `/var/opt/ikigenba/crm/state/crm.db` is what litestream restored.
- `/etc/opt/ikigenba/crm/env` is written as `activate` writes it for that
  release with no label: mode `0600`, every secret the manifest names, its
  `[env]`, `DRAIN_SECONDS`, `IKIGENBA_SERVICES=/run/ikigenba/services.json`,
  `IKIGENBA_COMMIT=c604e32a4b1f9d07e5c38a26b1d4f0e97a3c5b18`, no
  `IKIGENBA_RELEASE` line, then `AWS_REGION` with `aws.region`'s value and an
  `IKIGENBA_HOSTS_*` line for each `hosts.*` key that is set, as `activate`
  writes them. An `activate` of the release with a label writes the file
  again with one.
- `/etc/litestream.yml` is generated from that release's manifests, and
  `litestream.service` is running again, replicating `crm.db`.
- No app unit was written, started, or enabled; `/opt/ikigenba/current` and
  `/opt/ikigenba/previous` do not exist, and nothing under `/opt/ikigenba/`
  was written. The first `activate` of that release starts `crm` on the
  restored data.

## An agent restores a service that is not in the release it runs from

The release the restore runs against is the only source of what the service
declares, so an app that release does not hold is refused at the `source`
step, before a backup is read or anything is stopped.

Command:

```
$ sudo /opt/ikigenba/releases/c604e32a4b1f9d07e5c38a26b1d4f0e97a3c5b18/opsctl/bin/opsctl restore crm
```

Output:

```
source: failed: crm is not in release c604e32
opsctl: restore crm failed at source
```

Exits 1. The failed step is on stdout; the diagnostic is on stderr.

Preconditions:

- The host is fresh: there is no `/opt/ikigenba/current` and no app
  installed under `/opt/<name>/`.
- The release at
  `/opt/ikigenba/releases/c604e32a4b1f9d07e5c38a26b1d4f0e97a3c5b18/` holds no
  `crm/`.

Postconditions:

- Nothing has changed. No unit was stopped, `litestream.service` was not
  touched, and nothing under `/etc/opt/ikigenba/crm/` or
  `/var/opt/ikigenba/crm/` was created or written.
- No object under `<backup.s3_uri>` was read, written, or deleted.

## An operator restores on a fresh host with an opsctl outside any release

A fresh host has no `current` and no app installed one by one, so an opsctl
that belongs to no release — one `make deploy` put at `/usr/local/bin/opsctl`,
say — has nothing to restore against. It refuses before any step and names
the opsctl that can: the one inside the release, with `<sha>` written as is.

Command:

```
$ sudo opsctl restore crm
```

Output:

```
opsctl: restore needs a release; run /opt/ikigenba/releases/<sha>/opsctl/bin/opsctl restore crm
```

Exits 1. The line is on stderr; stdout is empty.

Preconditions:

- There is no `/opt/ikigenba/current` and no app installed under
  `/opt/<name>/`.
- The running opsctl is not inside `/opt/ikigenba/releases/`.

Postconditions:

- Nothing has changed. No object under `<backup.s3_uri>` was read.

## An operator restores a service that is not installed

On a host still laid out per app, the restore takes what the service declares
from the installed manifest and writes the environment file the installed
unit reads. A service that is not installed has neither, so the restore
refuses at the `source` step, before it reads a backup or stops anything, and
names the app. That is true of a host that has never run `crm` and of one
where `crm` is gone and only `/var/opt/ikigenba/crm/state/` is left. A service is installed when
`/opt/<name>/etc/manifest.toml` names its `app` and `/opt/<name>/bin/<name>`
exists. `--at` and `--from` are refused the same way.

Command:

```
$ sudo opsctl restore crm
```

Output:

```
source: failed: crm is not installed
opsctl: restore crm failed at source
```

Exits 1. The failed step is on stdout; the diagnostic is on stderr.

Preconditions:

- The host is laid out per app: there is no `/opt/ikigenba/current`, and
  other apps are installed under `/opt/<name>/`. Which opsctl runs the
  restore makes no difference: one inside a release refuses the same way.
- `crm` is not installed: there is no `/opt/crm/`, or it holds no
  `etc/manifest.toml` naming `crm` or no `bin/crm`.
  `/var/opt/ikigenba/crm/` may or may not exist.

Postconditions:

- Nothing has changed. No unit was stopped, `litestream.service` was not
  touched, and nothing under `/opt/crm/`, `/etc/opt/ikigenba/crm/`, or
  `/var/opt/ikigenba/crm/` was created or written.
- No object under `<backup.s3_uri>` was read, written, or deleted.
- Once `/opt/crm/bin/crm` exists and `/opt/crm/etc/manifest.toml` names
  `crm`, the same restore runs as the ordinary restore does.

## An operator restores a service whose state has not moved yet

On a host still laid out per app, `crm` was laid out while a service's
`state/` still lived under `/opt/<name>/`, and its `state/` is still there,
so its unit still runs it from there. A restore writes `state/` only to `/var/opt/ikigenba/crm/state/`
and does not rewrite units, so restoring now would put the data where the
running app does not look. The restore refuses at the `source` step, before it
stops anything, naming the app. A `cache/` left under `/opt/crm/` with no
`state/` beside it is no reason to refuse, and the restore leaves it alone. On
a released host an `/opt/<name>/` makes no service, so this cannot arise
there.

Command:

```
$ sudo opsctl restore crm
```

Output:

```
source: failed: /opt/crm/state has not moved
opsctl: restore crm failed at source
```

Exits 1. The failed step is on stdout; the diagnostic is on stderr.

Preconditions:

- The host is laid out per app: there is no `/opt/ikigenba/current`.
- `crm` is installed, and `/opt/crm/` holds `bin/`, `etc/`, `share/`, and
  `state/`. Its environment file is still `/opt/crm/etc/env`; an app whose
  `state/` and environment file have both not moved is refused for its
  `state/`.
- `ikigenba-crm.socket` is listening.
- `/var/opt/ikigenba/crm/` does not exist.

Postconditions:

- Nothing has changed. No unit was stopped, and `crm` is still running as it
  was.
- Nothing under `/opt/crm/` was written or removed, and
  `/var/opt/ikigenba/crm/` was not created.
- No object under `<backup.s3_uri>` was written or deleted.

## An operator restores a service whose environment file has not moved yet

On a host still laid out per app, `crm` was laid out after its data moved
under `/var/opt/ikigenba/` but before its environment file left
`/opt/crm/etc/`, so its unit still names
`/opt/crm/etc/env`. A restore writes the environment file only to
`/etc/opt/ikigenba/crm/env` and does not rewrite units, so the app would come
back on a file the restore did not write. The restore refuses at the `source`
step, before it stops anything, as it refuses an app whose `state/` has not
moved. On a released host every unit is `activate`'s and names
`/etc/opt/ikigenba/<name>/env`, so this cannot arise there.

Command:

```
$ sudo opsctl restore crm
```

Output:

```
source: failed: /opt/crm/etc/env has not moved
opsctl: restore crm failed at source
```

Exits 1. The failed step is on stdout; the diagnostic is on stderr.

Preconditions:

- The host is laid out per app: there is no `/opt/ikigenba/current`.
- `crm` is installed, its `state/` is under `/var/opt/ikigenba/crm/`, and
  `/opt/crm/` holds no `state/`.
- `crm`'s unit names `/opt/crm/etc/env`, which exists, and
  `/etc/opt/ikigenba/crm/` does not exist.
- `ikigenba-crm.socket` is listening.

Postconditions:

- Nothing has changed. No unit was stopped, and `crm` is still running as it
  was, from `/opt/crm/etc/env`.
- Nothing under `/opt/crm/` or `/var/opt/ikigenba/crm/` was written or
  removed, and `/etc/opt/ikigenba/crm/` was not created.
- No object under `<backup.s3_uri>` was written or deleted.

## An agent restores a service from a snapshot

`devctl seed` runs this over ssh to give a space data it never made. It has
first copied a snapshot — from a golden set, or from another space — under
this space's own prefix, at `seed/<service>/`, because the host can read
nothing outside it. Everything comes from that one object: the files and the
database are one moment, the moment the snapshot was taken, and nothing is taken from this
space's backups or its replica. The replica is only looked at, as in every
restore, so that litestream can carry on in it, and a damaged one is refused.
Otherwise the restore is the ordinary one, step for step: `crm` is in this host's current release, its
manifest there says what it declares, and the `secrets` step reads this host's own parameter
for it before anything is stopped, so the `files` step writes the environment
file from this host's values. The source space's secrets never reach this
one. An older snapshot that holds an `etc/` restores the same way, its `etc/`
ignored. The snapshot may come from an older release; the app brings its schema
forward itself when it starts, as after any restore.

Command:

```
$ sudo opsctl restore crm --from s3://ikigenba.dev/sbx/seed/crm/2026-09-12T14:22:51Z.tar.zst
```

Output:

```
source: ok (s3://ikigenba.dev/sbx/seed/crm/2026-09-12T14:22:51Z.tar.zst, 1.3 MiB)
secrets: ok (3 keys)
stop: ok (ikigenba-crm.socket, ikigenba-crm.service, litestream.service)
files: ok (/etc/opt/ikigenba/crm/env, /var/opt/ikigenba/crm/state, 13 files)
db: ok (/var/opt/ikigenba/crm/state/crm.db, from snapshot)
litestream: ok (unchanged)
start: ok (litestream.service, ikigenba-crm.socket, ikigenba-crm.service)
```

Exits 0. The lines are on stdout; stderr is empty.

Preconditions:

- `aws.region` and `backup.s3_uri` are set, `backup.s3_uri` is
  `s3://ikigenba.dev/sbx/`, and the host's role can read under that prefix.
- The object at the URI is a snapshot of `crm` that `opsctl snapshot` wrote.
- `crm` is in the current release, and its units are the ones `activate`
  wrote, naming `/etc/opt/ikigenba/crm/env`.
- `host.name` is `sbx.ikigenba.dev`, and `/sbx.ikigenba.dev/crm` holds every
  name the manifest lists in `secrets`.
- `ikigenba-crm.socket` is listening.

Postconditions:

- `/var/opt/ikigenba/crm/state/` is exactly what the snapshot holds,
  `/var/opt/ikigenba/crm/state/crm.db` included. Anything else that was there
  and is not in the snapshot is gone.
- `/etc/opt/ikigenba/crm/env` is what `opsctl activate` would write from
  this host's parameter, the manifest, and the current release, as in the
  ordinary restore.
- Everything else the ordinary restore's postconditions say: nothing under
  `/opt/ikigenba/` written, the units back as they were, `/etc/litestream.yml`
  regenerated, `/run/ikigenba/services.json` rewritten, no unit enabled
  or disabled, nginx not reloaded.
- litestream replicates the restored database to `<backup.s3_uri>crm/` from
  the `start` line on. The history it held for the database this restore
  replaced is litestream's to reconcile, and the restore does not remove it.
- The restore deleted no object under `<backup.s3_uri>`, and wrote none unless
  the replica's level 0 was behind; the snapshot is still where it was. A
  `<backup.s3_uri>crm/` that holds nothing litestream wrote does not fail it.
- The stop, start, disabled, retry, not-in-the-release, not-installed, and
  not-moved cases
  behave as the ordinary restore's stories show, with the `source` and `db` lines above. A
  snapshot of a service that declares no `[database]` restores as the
  no-database story shows: no `db` line, and litestream is not touched.

## An agent restores from a snapshot that is not there

The source is read before anything is stopped, so a URI that names nothing
costs nothing.

Command:

```
$ sudo opsctl restore crm --from s3://ikigenba.dev/sbx/seed/crm/2026-09-12T14:22:51Z.tar.zst
```

Output:

```
source: failed: s3://ikigenba.dev/sbx/seed/crm/2026-09-12T14:22:51Z.tar.zst: no such object
opsctl: restore crm failed at source
```

Exits 1. The failed step is on stdout; the diagnostic is on stderr. A URI the
host's role cannot read — one outside `backup.s3_uri`, such as a golden set's
own `s3://ikigenba.dev/golden/...` — fails at the same step:
`source: failed: <uri>: <S3's refusal>`.

Preconditions:

- No object exists at the URI, or the host's role cannot read it.

Postconditions:

- Nothing has changed. No unit was stopped and nothing under `/opt/ikigenba/`,
  `/etc/opt/ikigenba/crm/`, or `/var/opt/ikigenba/crm/` was written.

## An agent restores from a snapshot whose secret has never been pushed

The secrets are read before anything is stopped, so a space that lacks one of
the service's secrets refuses the restore, as it would refuse the activate.
Every restore writes the environment file, so a restore without `--from`
fails at the same step in the same words, after its own `source` line.

Command:

```
$ sudo opsctl restore crm --from s3://ikigenba.dev/sbx/seed/crm/2026-09-12T14:22:51Z.tar.zst
```

Output:

```
source: ok (s3://ikigenba.dev/sbx/seed/crm/2026-09-12T14:22:51Z.tar.zst, 1.3 MiB)
secrets: failed: crm: no value for 'CRM_API_KEY' in /sbx.ikigenba.dev/crm
opsctl: restore crm failed at secrets
```

Exits 1. The step lines are on stdout; the diagnostic is on stderr.

Preconditions:

- `crm` is in the current release, its manifest there names `CRM_API_KEY`, and
  `/sbx.ikigenba.dev/crm` does not hold it, or the parameter does not exist
  at all.

Postconditions:

- Nothing has changed. No unit was stopped and nothing under `/opt/ikigenba/`,
  `/etc/opt/ikigenba/crm/`, or `/var/opt/ikigenba/crm/` was written.

## An operator runs restore with no service, or more than one

Command:

```
$ sudo opsctl restore
```

Output:

```
opsctl: restore needs SERVICE

see 'opsctl restore --help' for usage
```

Exits 2. The text is on stderr; stdout is empty. More than one operand gives
`opsctl: restore takes one SERVICE`, an `--at` that is not an RFC 3339
timestamp gives `opsctl: --at takes an RFC 3339 timestamp`, a `--from` that is
not an `s3://` URI gives `opsctl: --from takes an s3:// URI`, and `--at` and
`--from` together give `opsctl: --at and --from cannot be combined`.

Preconditions:

- `opsctl` is running as root.

Postconditions:

- Nothing has changed.

## An operator runs `host` with no subcommand, or one that does not exist

Command:

```
$ sudo opsctl host
```

Output:

```
opsctl: no host subcommand given

see 'opsctl host --help' for usage
```

Command:

```
$ sudo opsctl host status
```

Output:

```
opsctl: unknown host subcommand 'status'

see 'opsctl host --help' for usage
```

Both exit 2. The text is on stderr; stdout is empty.

Preconditions:

- `opsctl` is running as root.

Postconditions:

- Nothing has changed.
