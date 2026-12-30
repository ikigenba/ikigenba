# D11-backup-model

A service's ordinary files and its declared SQLite database have separate backup
owners. The backup package generates the host's shared Litestream configuration;
command orchestration determines when services stop or start. Replication period
edge cases (zero, empty, or absent periods on a host that declares databases)
remain outside the contract until a policy decision lands.

The bucket every replica points at is the account's one bucket, named after the
root domain, so its name has dots in it and cannot be addressed as a hostname
over TLS. The generated file therefore tells Litestream to address every
replica path-style (`force-path-style: true`), unconditionally: the emitted key
is part of the file's shape, not something derived from the bucket name.

Retention is Litestream's job for the replicas and opsctl's for the archives
(D12, D13). The bucket deletes nothing by age, so it is no backstop: what these
two leave behind stays. The generated file turns Litestream's retention on and
keeps snapshots for two and a half database periods, so three snapshots at the
daily period. The value follows from `backup.service_db_seconds`, or from
Litestream's own 24-hour snapshot default when that is unset, and has no
setting of its own. Litestream never deletes a database's newest snapshot,
however old, so a database that stops changing, or a host that stops running,
keeps one. A restore to a moment before everything Litestream still keeps is
refused (D14). Two to three days of history is the owner's choice of
2026-12-29: thirty days, as the archives have, would have taken the bucket from
about 12 GB to about 117 GB.

Between snapshots Litestream ships changes as small files at level 0 and merges
them into larger ones, level by level, from level 1 up to at most level 8;
level 9 holds the snapshots. Two optional keys set the pace:
`backup.service_wal_merge_seconds` is one merge period per level, and
`backup.service_wal_prune_seconds` is how often Litestream looks for level-0
files it no longer needs. Their defaults, 300, 1800 and 10800 seconds for the
merges and 300 for the look, suit changes shipped every five minutes, where
Litestream's own shorter periods would mostly ask the bucket about nothing new.
Both are written into every generated file, defaults included, so an existing
host gets them at its next activate, whose `litestream` step restarts
Litestream because the bytes changed (D18). How long a level-0 file is kept
once merged stays Litestream's own default, five minutes.

Every period is written with its unit, `300s`. Litestream 0.5.17 reads these
settings as Go durations and takes a bare number as nanoseconds, so `300`
would mean almost no time at all. It also ignores a key it does not know
without a word, so a misspelt setting looks like a working one. That is why two
requirements pin the bytes of a whole file. Two and a half periods is written
with a half second where the period is odd, and a value longer than the longest
Go duration is refused when Litestream reads the file.

Litestream numbers its changes and keeps its place in the metadata directory
beside the database. Deleting that directory, or running `litestream reset`,
makes it take its place from level 0 of the replica alone. When level 0 ends
below another level, it gives new changes numbers the older files already
cover, and a later restore can return old data without any error. A service
restore replaces the metadata, which is why it has a guard that brings level 0
up to the newest number first, and refuses a replica that is already damaged
this way (D14). Nothing guards a reset made by hand.

A declared database's `path` is relative to the service's data directory,
`/var/opt/ikigenba/<service>/`, the app's working directory (D08), so the
generated file names each database there, while the manifest that declares it
is read from the service's package directory (D08): on a released host the
manifests are those of the release `current` names, so an app a release
dropped, a data-only service, has no manifest and contributes no database,
and on a per-app host they are under `/opt/<service>/etc/`. Discovery is
unchanged by whether a service can run: backup and snapshot still take a
service known only by its data directory, while restore accepts only an app
of the release it restores against, or an installed app on a per-app host
(D14). A restore before the first activate has no `current`, so it generates
the file from the manifests of the release it runs from, the one operation
here that is handed its services rather than discovering them.

Neither services file, `/run/ikigenba/services.json` nor a per-app host's
`/var/lib/ikigenba/services.json`, is backed up: it is generated from the
store, the host's apps, and which apps are disabled, like the nginx
configuration and the unit files, so a restored host writes it again (D15,
R-9JTU-C7U1).

## REQUIREMENTS

- R-JKH0-KRY9: Package `internal/backup` MUST export `Regenerate(ctx context.Context, env host.Env, store config.Store) (changed bool, err error)`.
- R-JLOW-YJOY: Package `internal/backup` MUST export `SetupReplication(ctx context.Context, env host.Env, store config.Store) error`.
- R-JMWT-CBFN: Package `internal/backup` MUST export `DatabaseFiles(database apps.Database) []string`.
- R-JO4P-Q36C: For a valid database declaration, `DatabaseFiles` MUST return, in order, its service-relative `Path`, that path with `-wal` appended, that path with `-shm` appended, and the sibling directory whose basename is `.` followed by the database filename followed by `-litestream`; the fourth entry denotes the entire metadata directory subtree.
- R-HLWS-EFZW: `Regenerate` MUST use `apps.Discover` under `env.Root` and include exactly one database entry for each discovered service with a non-nil manifest database, including services without a binary or unit; absent manifests and manifests without databases contribute no entry, while a discovery failure MUST return an error identifying the affected service where available, and a non-nil `ManifestError` MUST return, for the first service in ascending name order whose `ManifestError` is non-nil, an error whose `Error()` is exactly `<name>: etc/manifest.toml: <reason>` when `apps.ParseManifest` rejects that service's manifest bytes, `<reason>` being that rejection's `Error()`, so an installed `repos` whose manifest holds `io_weight = 50` gives `repos: etc/manifest.toml: 'resources.io_weight' is not allowed; the resources are slice, memory_max, go_memory_limit, cpu_weight, delegate, and oom_policy`, and otherwise an error identifying that service and its manifest failure, each before changing `/etc/litestream.yml`.
- R-D0O4-CTXV: Given a configured nonempty `aws.region`, a valid `backup.s3_uri` naming this host's S3 prefix, and decimal whole-second values from 1 through 9223372036 inclusive for `backup.service_db_seconds` and `backup.service_wal_seconds`, `Regenerate` MUST generate `/etc/litestream.yml` with top-level `region` equal to the region, `snapshot.interval` equal to the database period expressed in seconds, `sync-interval` equal to the WAL period expressed in seconds, and a `socket` block with `enabled` true, `path` equal to `/var/run/litestream.sock` resolved under `env.Root`, and `permissions` equal to `0600`; `dbs` entries MUST appear in service-name order with `path` equal to the service's declared database path resolved against its data directory (D08 R-CVSI-TQZ3), `/var/opt/ikigenba/<service>/`, and under `env.Root`, and a single `replica` map whose `url` is the host prefix followed by `<service>/` and whose `force-path-style` is `true`, emitted for every replica regardless of the bucket's name; it MUST emit an empty `dbs` sequence when no database is declared.
- R-ARX7-ORL6: Every configuration produced by `Regenerate` MUST set top-level `retention.enabled` to true and `snapshot.retention` to two and a half database periods written in whole seconds, as `snapshot.interval` is (R-D0O4-CTXV): for a database period of `<P>` whole seconds, with `<Q>` the integer quotient of `5×<P>` by 2, written in decimal without leading zeros, the value MUST be `<Q>s` when `5×<P>` is even and `<Q>.5s` when it is odd, so `86400` gives `216000s`, `3600` gives `9000s`, and `1` gives `2.5s`; when `backup.service_db_seconds` is absent, empty, or zero, the value MUST be `216000s`, two and a half of Litestream's 24-hour default snapshot period, whether or not a database is declared, the rest of that case on a host declaring databases remaining outside the contract as R-RR46-VI3R states. `snapshot.retention` MUST appear in the one top-level `snapshot` map, beside `snapshot.interval` when that is set. It MUST NOT set the key `l0-retention` or any per-database snapshot or retention setting, MUST omit explicit credential values, and MUST name only the shared `litestream.service` as the replication unit through `SetupReplication`; it MUST NOT generate a replication unit per database or any one-shot replication schedule. A database period above 3689348814 whole seconds, whose two and a half periods exceed the longest duration Litestream 0.5.17 accepts, remains outside this contract pending a policy decision.
- R-AT54-2JBV: Every configuration produced by `Regenerate`, whether or not a database is declared, MUST set top-level `l0-retention-check-interval` from `backup.service_wal_prune_seconds` and top-level `levels` from `backup.service_wal_merge_seconds`, a comma-separated list of periods, `levels` being a sequence of one map per period, in the list's order, each holding only `interval`; each period MUST be written as its whole seconds in decimal without leading zeros followed by `s`, so `0060` gives `60s`. An absent or empty `backup.service_wal_prune_seconds` MUST give what `300` gives, and an absent or empty `backup.service_wal_merge_seconds` what `300,1800,10800` gives, each independently of the other. Neither key is one of the replication periods R-RR46-VI3R governs.
- R-AUD0-GB2K: Before writing `/etc/litestream.yml`, `Regenerate` MUST reject a present nonempty `backup.service_wal_prune_seconds` that is not wholly decimal digits with a value from 1 through 9223372036, and a present nonempty `backup.service_wal_merge_seconds` that is not one through eight entries separated by single commas, each entry wholly decimal digits with a value from 1 through 9223372036 and greater in value than the entry before it, returning `false` and an error whose text contains the key's name, and leaving the file as it was, absent included; so `0`, `-1`, `1.5`, `300s`, and `9223372037` are rejected for either key, `300,1800` for the first, and `300,`, `,300`, `300,,1800`, `300, 1800`, `300,300`, `1800,300`, `0,300`, and `1,2,3,4,5,6,7,8,9` for the second, while `1,2,3,4,5,6,7,8` is accepted.
- R-AWST-7UJY: With `env.Root` the absolute path `<root>`, `aws.region` set to `us-east-2`, `backup.s3_uri` to `s3://ikigenba.dev/sbx/`, `backup.service_db_seconds` to `86400`, `backup.service_wal_seconds` to `300`, `backup.service_wal_prune_seconds` and `backup.service_wal_merge_seconds` absent, and exactly one discovered service declaring a database, `crm` with the path `state/crm.db`, `Regenerate` MUST leave `/etc/litestream.yml` under `env.Root` holding exactly the bytes of the escaped string `"region: 'us-east-2'\nsnapshot:\n  interval: 86400s\n  retention: 216000s\nsync-interval: 300s\nsocket:\n  enabled: true\n  path: '<root>/var/run/litestream.sock'\n  permissions: 0600\nretention:\n  enabled: true\nl0-retention-check-interval: 300s\nlevels:\n  - interval: 300s\n  - interval: 1800s\n  - interval: 10800s\ndbs:\n  - path: '<root>/var/opt/ikigenba/crm/state/crm.db'\n    replica:\n      url: 's3://ikigenba.dev/sbx/crm/'\n      force-path-style: true\n"`, `<root>` replaced by that path.
- R-AY0P-LMAN: With the host of R-AWST-7UJY but `backup.service_db_seconds` set to `3601`, `backup.service_wal_seconds` to `5`, `backup.service_wal_prune_seconds` to `60`, and `backup.service_wal_merge_seconds` to `20,600`, `Regenerate` MUST leave `/etc/litestream.yml` under `env.Root` holding exactly the bytes of the escaped string `"region: 'us-east-2'\nsnapshot:\n  interval: 3601s\n  retention: 9002.5s\nsync-interval: 5s\nsocket:\n  enabled: true\n  path: '<root>/var/run/litestream.sock'\n  permissions: 0600\nretention:\n  enabled: true\nl0-retention-check-interval: 60s\nlevels:\n  - interval: 20s\n  - interval: 600s\ndbs:\n  - path: '<root>/var/opt/ikigenba/crm/state/crm.db'\n    replica:\n      url: 's3://ikigenba.dev/sbx/crm/'\n      force-path-style: true\n"`, `<root>` replaced by that path.
- R-JT0B-9654: `Regenerate` MUST produce identical bytes for identical database declarations, configured region, prefix, and periods, regardless of manifest enumeration order or unrelated manifest fields; it MUST leave an existing byte-identical configuration untouched and return `false, nil`, and otherwise replace the configuration completely and return `true, nil` only after the complete new file is visible, without exposing a partially written configuration.
- R-JU87-MXVT: `Regenerate` MUST limit its mutations to `/etc/litestream.yml` under `env.Root`, MUST NOT control a unit or read, create, modify, or delete database files, metadata, service data, or S3 objects, and MUST return configuration-read, configuration-write, or context-cancellation failures as errors without reporting a successful change.
- R-JVG4-0PMI: `SetupReplication` MUST call `Regenerate` and, only on success, execute `systemctl enable litestream.service` followed by `systemctl restart litestream.service` when configuration changed or `systemctl start litestream.service` when unchanged; it MUST return an error on an execution error or nonzero process exit and perform no later action after a failure, and MUST NOT roll back a successfully generated configuration on a subsequent unit failure.
- R-TLV0-1ZLH: The init setup sequence MUST invoke `SetupReplication` after nginx configuration and before timer setup, and a service restore of a declared database MUST regenerate the file from the manifests of the release it restores against or, on a per-app host, the installed manifests, through `Regenerate`, or, before the first activate, through `RegenerateServices` with what `apps.DiscoverRelease` returns for its release (D14), neither enabling or disabling `litestream.service`, with database restore regenerating while Litestream is stopped and starting it after successful database restoration even when configuration bytes were unchanged.
- R-GQJK-DQKP: Package `internal/backup` MUST export `RegenerateServices(ctx context.Context, env host.Env, store config.Store, services []apps.Service) (changed bool, err error)`.
- R-GRRG-RIBE: `RegenerateServices` MUST do what `Regenerate` does, every requirement of this design on `Regenerate`'s inputs, validation, errors, output bytes, and effects included, with `services` in place of the services `apps.Discover` returns and without calling `apps.Discover`, so `Regenerate(ctx, env, store)` and `RegenerateServices(ctx, env, store, s)` with `s` what `apps.Discover(env.Root)` returns give the same result; a service with a nil `Manifest`, a data-only service among them, MUST contribute no entry.
- R-RR46-VI3R: Before writing `/etc/litestream.yml`, `Regenerate` MUST reject a present nonempty replication period that contains anything other than decimal digits or whose whole-second value exceeds 9223372036, returning `false` and an error identifying the key; negative, fractional, malformed and overflowing values MUST therefore cause no file change. It MUST likewise reject a present nonempty `backup.s3_uri` unless it is an absolute `s3://` URI with nonempty bucket, no userinfo, port, opaque form, query or fragment, and no `.` or `..` object-prefix path component, returning `false` and an error identifying `backup.s3_uri` before file changes. Zero, empty or absent replication periods for hosts declaring databases, and empty or absent prefixes, remain outside this partial contract pending the recorded policy issue.

- R-1A4E-92DE: Before publishing replication configuration, `Regenerate` MUST reject a database-bearing discovered service whose directory name is empty, `.` or `..`, contains slash or NUL, or equals `host`, `deploy`, `snapshots`, or `seed`, returning an error identifying the service and leaving the previous configuration untouched; other service names MUST NOT be rejected solely because `apps.ValidateName` rejects them, since database-only services need no app unit.
- R-AZ8L-ZE1C: When no discovered service declares a database, with a configured nonempty `aws.region` and valid `backup.s3_uri`, both replication periods (`backup.service_db_seconds` and `backup.service_wal_seconds`) absent, empty, or zero, and `backup.service_wal_prune_seconds` and `backup.service_wal_merge_seconds` absent or empty, `Regenerate` MUST succeed with an empty `dbs` sequence, configured top-level `region`, `retention.enabled` true, `snapshot.retention` equal to `216000s` (R-ARX7-ORL6), top-level `l0-retention-check-interval` equal to `300s`, top-level `levels` holding the intervals `300s`, `1800s`, and `10800s` in that order (R-AT54-2JBV), and no `snapshot.interval` or `sync-interval` setting; `SetupReplication` and `SetupTimers` with both file-backup periods zero MUST leave both backup timers disabled and stopped and MUST produce no S3 object, while preserving the always-enabled certificate renewal timer.
