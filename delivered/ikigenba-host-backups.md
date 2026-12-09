# Host backups — every account on a host is backed up to S3 and can be restored

This document adds backup and restore to the account hosts that the `accounts` service manages. Each account's files and databases are backed up automatically to S3; a host can be closed and confirmed fully backed up, replaced on a new machine, and an account's files or databases can be brought back as of an earlier time. Agreed with the owner on 2026-11-26. How it is built is the delivering agent's. `ikigenba-host-backups-decisions.md` will be the delivery log. Not yet delivered.

Where this document made a pick the owner did not make in words, the pick is marked **[pick]**. Every tool name in it is a **[pick]**.

## Why

Account hosts hold customers' work and nothing backs it up. Each host keeps `/home`, `/srv` and its SSH host key on one EBS data volume; losing that volume loses everything on it. The business documents promise customers daily backups.

The owner's direction:

- Everything that manages backups lives outside the hosts, in `accounts` or other services, and uses the fact that `accountsd` is on each host.
- Everything happens automatically.
- `accounts` can stop access to a host and know it is fully backed up, and can start a new machine for a host restored from that host's backup.
- Databases get streaming, point-in-time backups.
- Nothing here may close off later work: moving accounts between hosts, giving admins backup tools, moving a customer to their own AWS account.

This replaces the earlier plan to build backups on EBS snapshots (`ikigenba-ssh-hosts.md`, Deferred). The owner chose S3 for everything, so that an account's backup is one place under one prefix and is not tied to a host's volume.

## The model

**Three kinds of data, two tools.**

- **Files** are backed up by restic, one repository per account, as hourly snapshots. Restic stores only what changed, so snapshots are cheap, and any file, folder or whole account can be restored as of any snapshot with its owner, mode and ACL.
- **Databases** are streamed by Litestream, the tool the suite already uses on a space. Any SQLite file under an account's `data/` folder is a database.
- **Git repositories** are files. The account folder's `.git` is in the restic snapshot like anything else. No remote is involved.

**Who does what.**

- `accounts` on `us` holds the settings, decides what each host should do, issues each host its credentials, and records what each host reports.
- `accountsd` on the host runs restic and Litestream, carries out restores, and reports. It is told what to do through the state it already pulls; nothing is pushed to a host.

**The bucket.** One new S3 bucket for host backups, named for `metaspot.org`:

- `accounts/<account>/files/`: the account's restic repository.
- `accounts/<account>/data/`: the account's Litestream replicas, one per database.
- `hosts/<host>/`: the host's SSH host key.

Backups are keyed by account, not by host, so an account's backup does not move when the account does.

## Outcomes

### Setup

1. **A new bucket holds host backups.** It is created in Terraform, encrypted at rest by S3, accepts only TLS, has versioning on, and has no rule that expires current objects. It is separate from the suite's bucket, whose 30-day expiry would corrupt a restic repository.
2. **Creating an account sets up its backups with no further step.** Nothing per account is created in AWS. From the next apply, the host has access to the account's prefix and backs it up.
3. **An account that exists before the release is backed up too.** `mg` on `host01` starts being backed up after the release, without rebuilding the host.
4. **It works on a host made before this release.** `accountsd` installs what it needs, at pinned versions, the way it installs everything else.

### Access

5. **Hosts get short-lived credentials from `accounts`.** On a poll, `accounts` returns temporary AWS credentials limited to the prefixes of that host's own accounts and its own `hosts/<host>/` prefix. They expire in about an hour and are replaced before then. The mechanism agreed is one IAM role for host backups that `accounts` assumes with a restricting session policy; the detail is the delivering agent's.
6. **The shared host role has no rights on the bucket,** and nothing long-lived is stored on a host.
7. **A customer's user cannot reach the credentials.** They are readable by root only, like the instance role already is.
8. **Nothing on a host can permanently destroy a backup.** Hosts may delete objects, because restic and Litestream prune their own history, but a delete only hides the object. Hidden copies are kept 35 days and host credentials cannot remove them. Recovering from hidden copies is a manual operator job in this delivery.
9. **Backups are encrypted by S3 only.** Restic runs without a repository password. If the pinned restic cannot do that, the fallback is a password per account that `accounts` generates, stores and sends with the credentials. **[pick]** on the fallback.

### Files

10. **Each account's files are snapshotted hourly** into its own restic repository.
11. **A snapshot holds the whole account folder,** including `.git` and git-ignored files, except the databases of outcome 15.
12. **A snapshot holds the home of every user of the account,** except caches and the per-user Claude Code install, which are rebuilt. The exact exclusions are a **[pick]**.
13. **Retention is 24 hourly, 7 daily and 5 weekly snapshots.** The owner changed this on 2026-11-27, after delivery, from 24 hourly, 7 daily and 1 monthly. In restic "1 monthly" keeps only the newest snapshot of the current month, so file history reached back one week while databases reached five.
14. **The host's SSH host key is backed up** under the host's prefix, so a restored host presents the same key.

### Databases

15. **Any SQLite file under an account's `data/` folder is a database.** `accountsd` finds them each cycle and starts streaming a new one without being told. Restic skips them and their WAL files.
16. **Databases are streamed continuously** and can be restored to any second in the retention window.
17. **The retention window is five weeks,** so every file snapshot that can be restored has a database state to match.
18. **Databases under `data/` are in WAL mode.** Litestream requires it. A SQLite file outside `data/` is backed up hourly as a plain file and has no point-in-time history.

### Settings

19. **Schedules, retention and thresholds are settings, not constants.** The file schedule and retention, the database window, and the staleness thresholds of outcome 22 have the defaults in this document, are held by `accounts` and are sent to hosts in the state. They apply to every host. The shape leaves room for a per-account value later.

### Knowing it works

20. **Every host reports backup health per account:** the last successful file snapshot, each database's last streamed write, any error, and the last integrity check.
21. **Each restic repository is checked for integrity weekly.**
22. **An account whose backups have fallen behind is flagged.** The defaults are two hours for files and ten minutes for a database. A flagged account shows where host problems already show.
23. **A tool, `backup_status`, shows all of it** per host and account.

### Closing a host

24. **`close_host` stops access to a host and confirms it is fully backed up.** Every user is locked and their sessions end, new sign-ins are refused, Litestream finishes sending every database, restic takes a final snapshot of each account and of the host key, and the host reports the result per account. `accounts` records the host as closed and fully backed up, with the time.
25. **`open_host` lets people back in.**
26. **Deleting a host without keeping its data requires the host to be closed and fully backed up.** The operator can override this for a host that is already dead.
27. **Closing is per host.** The result is recorded per account, so closing one account can be added later.

### Replacing a host

28. **`replace_host` puts an existing host on a new machine.** The host keeps its record, name, address, accounts, users and ids. This builds the "replacing a host's instance" item deferred in `ikigenba-ssh-hosts.md`.
29. **Keeping the volume:** a new instance is launched and the existing data volume is attached. Nothing comes from S3. This covers loss of the root volume.
30. **From backup:** a new instance and a new empty data volume are created, and `accountsd` restores the host key, each account's files and homes from restic, and each database from Litestream. This covers loss of the data volume.
31. **Nobody gets in until a restore is complete.** Users are created and sign-ins open only after the host reports every account restored.
32. **`accountsd` never restores over existing data.** It restores only onto an empty volume, and only when `accounts` has said to.
33. **A whole-host restore is to the latest backup.** After `close_host` that is exact. For a dead host it is the last hourly snapshot and the last streamed database write.
34. **The new machine may differ in type and disk size,** within what `create_host` allows. A restore from backup may use a smaller volume than the old one.
35. **The old data volume is kept, not deleted,** through the existing kept-volume mechanism, until the operator removes it.
36. **A restored account is not seeded again,** and a file its team deleted does not come back, as `ikigenba-team-template-seed.md` requires.

### Restoring part of an account

37. **`restore_database` writes a copy of one database as of a time,** beside the live one, for example `data/orders.restored-<time>.db`. The naming is a **[pick]**.
38. **`restore_files` writes a file, a folder or the whole account folder as of a snapshot** into a `restored/<time>/` folder in the account folder. The path may be a user's home, restored inside that home. The naming is a **[pick]**.
39. **A restore never changes or removes what is there.** The team, or its agent, compares and swaps the restored copy in.
40. **Restored copies belong to the team,** with the owner, group and permissions the originals had.
41. **A tool lists what can be restored:** the snapshots of an account and the time range of each database.
42. **These tools are the operator's.** Users and admins on a host get no backup or restore tool in this delivery.

### When an account or host goes away

43. **`remove_account` leaves the account's backups in place.**
44. **`delete_account_backups` deletes the backups of an account that has been removed,** and refuses for one that exists. The data stays recoverable from hidden copies for 35 days and is then gone.
45. **`create_account` refuses a name that still has backups.**
46. **Deleting a host without keeping its data deletes the host's own prefix** and nothing that belongs to an account. This revises outcome 9 of `ikigenba-host-numbers-and-delete.md`, which had backups die with the host.

### What does not change

47. **Nothing else about a host or an account changes:** resize, stop and start, users, keys, the seed, DNS, and the tools that manage them.
48. **The suite's own backups on `us` do not change.**

## Sequence

1. `infra`: the bucket, the backup role and the right for `accounts` to assume it.
2. `accounts` and `accountsd`: design, build, sandbox.
3. Release, pushed, and deployed to `us`.
4. Finish line.

## Prerequisites

- An SSO session for the ikigenba account; check it before starting.
- The owner approved on 2026-11-26. Asked "Do you approve wip1 to push, deploy, apply Terraform and use a throwaway host?", the owner answered "Yes, approved". So this delivery pushes `main` and a release tag, deploys to `us`, applies the Terraform change, and creates and destroys a real throwaway host and account.
- `host01` is running on `us` with the account `mg`. It is the owner's team computer, in use. The delivery does not close, replace, delete, stop or resize it, and does not restore anything into `mg`. It only lets `mg` start being backed up.
- The business documents that promise daily EBS snapshots (`business/engagement/working-setup.md`, `pricing-and-hosting.md`, `company/direction.md`) and lean toward the default journal mode are corrected in the brain repo, outside this delivery.

## Finish line

The next suite release is on `us`. Using a throwaway host and a throwaway account on it, with a user the delivery creates, an agent shows:

1. **Setup is automatic.** After `create_account`, with no other step, `backup_status` shows the account healthy.
2. **Files and databases are backed up.** A file in the account folder, a file in the user's home and the folder's git history are in a snapshot; a row written to a database under `data/` is streamed within seconds.
3. **Database restore works.** A row deleted at a known time is present in a copy restored to just before it.
4. **File restore works.** A deleted file comes back under `restored/` from an earlier snapshot, with its owner and permissions.
5. **Close works.** `close_host` ends the user's session, refuses a new sign-in and reports fully backed up; `open_host` lets the user back in.
6. **Replacement keeping the volume works.** The host comes back with the same name, address and host key, and all its data.
7. **Replacement from backup works.** With the old data volume set aside, the host comes back with files, homes, owners, permissions, ACLs, git history and databases, and the same host key, so signing in gives no warning. The account is not seeded again.
8. **Isolation holds.** The host's credentials cannot read or write another account's prefix and cannot remove a hidden copy; the user cannot read the credentials.
9. **Staleness shows.** With backups deliberately broken, the account is flagged.
10. **Cleanup works.** After `remove_account`, `create_account` refuses the name until `delete_account_backups` has run.
11. **`mg` is backed up** and shows healthy, and `ssh mike@mg.metaspot.org` still works.
12. **The throwaway host, account, user and kept volume are removed,** and what was added to this machine's SSH setup for them is removed.

The report gives what each tool answered and the evidence for each item.

## Deferred

- **Moving an account between hosts,** and restoring a removed account's backups into a new account. The owner set this aside. The per-account layout is what it will use.
- **Backup and restore tools for admins on a host.**
- **Restoring over the original,** for a database, a path or a whole account.
- **Closing a single account.**
- **Active alerts** when backups are flagged. To be designed for the suite as a whole.
- **A scheduled restore drill.**
- **A tool to recover from hidden copies** after a deletion.
- **Per-account settings** for schedule and retention.
- **A customer-held encryption key** per account.
- **A copy of the bucket in a second region.**
- **Restoring a host whose record was deleted.**
- **Pushing account folders to a remote.** Still deferred, and no longer needed for safety.

## Rejected

- **EBS snapshots for files.** A snapshot is per volume, mixes every account on the host and cannot restore one account; and Litestream needs S3 anyway, so it would be two systems with two restore paths.
- **Sharing the suite's bucket.** Its expiry rule and its access are both wrong for this.
- **Giving the shared host role the whole bucket.** A break-out to root on one host would reach every customer's backups. The owner chose scoped credentials up front.
- **One IAM role per host.** `accounts` would need the right to create IAM roles.
- **Hosts that can only add, with pruning from `us`.** A lot of machinery for the protection versioning already gives.
- **Dated tar archives.** Full copies and daily granularity.
- **Git as the backup for files.** It misses everything git-ignored and every home.
- **Registering each database through a tool.** A step a team would forget. The rule is the `data/` folder.
- **Database history shorter than file history.** An old file snapshot would have no matching database.
- **A restic password per account,** except as the fallback of outcome 9. It travels with the credentials, so it adds little, and losing it loses the repository.
- **Deleting backups when an account is removed.** A mistaken removal must stay recoverable.
