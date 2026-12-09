# SSH hosts — accounts moves its SSH users off the space onto hosts it runs

This document changes the `accounts` service, with ripples in `infra`, `devctl` and `opsctl`. Today accounts makes business groups and SSH users on the space it runs on, so customers' sessions share `us.ikigenba.dev` with the whole suite. After this change accounts runs a fleet of EC2 machines, **hosts**, in the ikigenba AWS account, places each business **account** on one host, and keeps its **users** there. People sign in as `<user>@<account>.metaspot.org`. `us` keeps no SSH users of its own. This is SSH offered as a hosted service. Agreed with the owner on 2026-11-17. How it is built is the delivering agent's. `ikigenba-ssh-hosts-decisions.md` will be the delivery log. Not yet delivered.

Where this document made a pick the owner did not make in words, the pick is marked **[pick]**.

## Why

`ikigenba-accounts.md` put customers' folders and people on the space as a staging step. That puts every customer's shell sessions, their agents and their files on the host that runs the suite for everyone, which is where we least want them. A host of their own, or one shared with a few other small businesses, gives each customer room to grow (AWS resizes a machine in a minute), takes interactive users off our production host, and turns the staging step into something we can offer as a service. Most customers bring a handful of people, so a few small hosts carry many of them.

## The model

Three things:

- **A user** is a person: `bugs`, `daffy`. A user belongs to exactly one account. Someone who works with two businesses has two users.
- **An account** is one customer business: `acme`. It is today's group: a slug that names a Linux group, a service account and the shared folder `/srv/<account>`. It lives on exactly one host, with all its users. Creating it reserves `<account>.metaspot.org`.
- **A host** is one EC2 machine that one or more accounts live on. Hosts are named `host01`, `host02`, … by accounts, each taking the lowest number no live host holds, so a deleted host's name is reused (`ikigenba-host-numbers-and-delete.md`, decided 2026-11-25). A host has the DNS name `<host>.<hosts domain>` (`ikigenba-host-names.md`, decided 2026-11-25).

```
host01  (EC2 instance i-…, EIP 3.14.0.10)
└── account acme  → /srv/acme
    ├── user bugs   → /home/bugs
    └── user daffy  → /home/daffy

acme.metaspot.org  A  3.14.0.10
```

Bugs signs in with `ssh bugs@acme.metaspot.org`. Operators reach a host through SSM Session Manager by its instance id.

## Outcomes

### DNS

1. **The `metaspot.org` hosted zone moves into the ikigenba account,** owned by `infra/` beside the root zone. The domain's registration stays in `mgmt`; only its name servers change. The static records move with it unchanged: the apex A record (the parked page on `us`), the apex MX and TXT (Google mail), `dnd` and `eastmark`. This is a prerequisite done by the owner (see Prerequisites).
2. **Only accounts use `metaspot.org` subdomains** from now on. accounts writes only `A` records for `<account>.metaspot.org`; `infra` owns every other record in the zone. The existing site names (`dnd`, `eastmark`) stay until they are retired separately; accounts refuses any name that already has a record of any type.
3. **An account's name points at its host's Elastic IP** from the moment the host has one; removing the account deletes the record and frees the name.

### Where it runs

4. **Only `us` operates hosts.** accounts still ships on every space, but its host and account tools work only on a space whose opsctl configuration names the hosts domain (`metaspot.org`), the zone and the launch template; elsewhere they refuse, saying the space is not configured, and the page says so. Nothing in the code names a space. The sandbox runs accounts on an in-memory cloud and an in-memory host, as it runs on an in-memory host today.
5. **`us` gets its AWS rights from devctl,** as the apex does: `devctl hosts set <space>` tags the space as the one hosts operator and attaches the managed policy `<domain>-hosts-operator` to its role; `devctl hosts clear` removes both. At most one space holds it. `space create`, `space replace` and the apex commands preserve it, deriving it from the tag, so the role's policies never disagree with AWS.

### infra

6. **`infra` gains the static pieces:** the `metaspot.org` zone (outcome 1); a launch template for hosts (newest AL2023 arm64 image read at creation, gp3 root, IMDSv2 required, credits unlimited, user data that installs and starts the daemon); a security group admitting port 22 from anywhere and nothing else; an instance role and profile for hosts holding only the SSM Session Manager actions (no S3, no secrets, no Route 53); and the managed policy `<domain>-hosts-operator`.
7. **`<domain>-hosts-operator`** allows exactly what accounts needs: EC2 run, describe, stop, start, terminate and modify-attribute on instances it tags; EIP allocate, associate, disassociate and release; EBS create, attach, detach, modify and delete on volumes it tags; `iam:PassRole` on the hosts' role only; and Route 53 `ChangeResourceRecordSets` on the `metaspot.org` zone limited to `A` records, with list and get-change. The permissions boundary widens to allow it.

### accounts

8. **accounts owns the whole service** and calls AWS directly through the AWS SDK for Go (an added dependency of the app; the owner approved it). Its database is the source of truth for hosts, accounts and users. opsctl takes no part in it.
9. **Tools** (the delivering agent names them): create, list, read, stop, start, resize (type, root size, data size) and delete a host; create an account on a host, list and read accounts, remove an account; and today's user tools, add with a key, add and remove a key, lock, unlock, delete, list, each now scoped to an account. Group membership tools go away: a user's account is fixed when they are added.
10. **Long operations are asynchronous with visible states.** A tool records the request and returns at once; a host shows `provisioning`, `running`, `stopping`, `stopped`, `starting`, `resizing`, `deleting` or `failed` with the reason, and a failed operation can be retried. A user or key change shows `pending` until the host reports it applied.
11. **Every AWS operation is interruptible and resumes.** Each operation is a state machine whose next step is recorded before the AWS call that makes it. Every call is idempotent: client tokens on creates, every resource tagged with the operation and host at creation, and a lookup by tag before any create, so a retry finds what an interrupted attempt made. On start and on a timer accounts reconciles every unsettled operation against what AWS holds and continues it or fails it cleanly. A resource tagged as ours that no record explains is reported, never deleted.
12. **Names are one namespace across the service.** Account slugs and user names are unique across every host, never only on one, so an account can later move to any host without a clash. They follow today's rule (valid Linux names, 1 to 32 bytes), and a system name (`root`, `ec2-user`, …) or a reserved DNS label (`www`, `mail`, `api`, …) is refused. **[pick]** for the exact reserved list, which the delivering agent fixes and records.
13. **Removing things never destroys customer data.** A user is locked before being deleted; deleting removes the account and home (unchanged). Removing an account is refused while it has users; an empty account loses its group, service account and DNS name, and `/srv/<account>` stays on the data volume. Deleting a host is refused while it has accounts; an empty host is terminated and its EIP released, and its data volume is kept, tagged orphaned, for the owner to delete by hand. No tool deletes a folder or a data volume.
14. **The page** lists hosts with their state, health and latest report, the accounts on each, and each account's users with their state and last sign-in. It stays read-only.
15. **Every change and every host state change is an event in telemetry:** each tool call as today, and a host going silent, coming back in sync, or failing to apply. Periodic reports are not events.

### Hosts

16. **Defaults, each overridable at creation and changeable later:** `t4g.medium`; a 20 GB gp3 root volume holding the OS only; a 50 GB gp3 data volume holding `/home` and `/srv`. Types are limited to the arm64 `t4g`, `m7g`, `c7g` and `r7g` families, so the daemon is one build and a resize never changes architecture. Changing type stops and starts the host, and the tool says so; volumes only grow, online.
17. **A host keeps its identity across stop, start and resize:** the same Elastic IP, the same data volume, and the same SSH host keys, which live on the data volume so that even a replacement instance presents them.
18. **Accounts on one host are isolated** as today's groups are (private homes, `/srv/<account>` writable only by its group, no forwarding, no sudo, nothing of the system readable that should not be), and each account gets **a systemd slice of its own** with an equal CPU weight and a memory ceiling, with today's per-person cap inside it, so one busy business slows only itself. Disk quotas are deferred.
19. **Each host is hardened as `us` is today:** opsctl's sshd rules from `D19-hardening` and the ssh-hardening delivery, ported, not shared: keys only, no root, no passwords, short grace, few tries, idle drop, forwarding off for users; automatic blocking of repeated failed logins; unattended security updates. sshd admits only the users accounts places; there is no admin SSH login, `ec2-user` included. Operators use SSM Session Manager.

### The daemon

20. **Each host runs a daemon, `accountsd` [pick], a second binary in the `accounts` module (`cmd/accountsd`),** built for arm64 in the same release. It is the host's operator: on start and on every cycle it lays down the hardening, the shell group, the slices, the data volume's mounts and host keys, and the account's groups, folders, users and keys.
21. **It pulls; it is never pushed.** It long-polls accounts at `accounts.<space host>` on a path that nginx passes without auth's subrequest, and proves who it is with a presigned `sts:GetCallerIdentity` request, which accounts executes to learn the caller's role and instance id. A daemon can read only its own host's desired state.
22. **It reconciles; it never replays.** Each cycle fetches the host's whole desired state and makes the host match. Every step checks before it acts and every file write is atomic, so an interruption at any point is repaired by the next cycle. A user absent from the desired state is locked, never deleted; only a user the desired state marks deleted is removed. A failed or empty fetch changes nothing. When accounts cannot be reached the host keeps its last applied state and sign-ins keep working.
23. **It updates itself.** accounts serves the daemon binary of its own release; the host's first boot fetches it, and the daemon replaces itself whenever accounts reports a different version, a rollback included. The protocol between them changes by expand then contract like any other interface.
24. **It reports** each cycle: identity (instance id, type, AMI, OS and kernel, uptime, daemon version), the desired-state version applied or the error that stopped it, load average, CPU, memory used and available, swap, root and data volume use in bytes and inodes, active SSH sessions, memory and CPU per account slice, failed systemd units, pending security updates and whether a reboot is needed, and each user's last sign-in. A running host from which nothing has been heard for 5 minutes is shown as silent.

### `us`

25. **`us` keeps no SSH users.** The `acme` group and user `bugs` on `us` are test data and are removed. Our own company becomes an account on a host like any customer, when the owner chooses.
26. **What stays on `us`:** key-only sshd, fail2ban, unattended updates, closed state directories, IMDSv2, port 22 open for our admin SSH.
27. **What goes, by expand then contract:** this release's accounts stops calling opsctl and stops using its old tables; the next release removes the shell group and its sshd rules, the pooled limits, the sudo rule for accounts, opsctl's `group` and `user` commands and their backup (`opsctl` D20 to D22), and accounts' old tables.

## Sequence

1. Prerequisites below, by the owner.
2. `infra`: zone, launch template, security group, hosts' role, operator policy, boundary; applied before deploy.
3. `devctl`: `hosts set` and `hosts clear`, and preservation in create, replace and the apex commands.
4. `opsctl`: the configuration keys that turn the feature on (outcome 4).
5. `accounts`: assets, design, build, sandbox, including `accountsd`.
6. Finish line.

Steps 2 to 4 are independent of one another; 5 depends on the interfaces of 2 and 4.

## Prerequisites

- **The `metaspot.org` zone is moved** by the owner: a new zone in `infra/` with the apex A, MX, TXT, `dnd` and `eastmark` records; the registration's name servers in `mgmt` pointed at it; the old zone deleted from `~/projects/metaspot/mgmt` after the TTL has passed and mail is confirmed working.
- **The Elastic IP quota** (`L-0263D0A3`, 5 per region by default and shared with the spaces) is raised enough for the spaces plus a few hosts.
- The monthly budget in `infra/locals.tf` is reviewed for the added hosts.
- An SSO session for the ikigenba account, and `us` running the release before this one.

## Finish line

The next suite release is on `us`, `infra` applied, and `devctl hosts set us` done. Through the MCP gateway an agent:

1. Creates `host01` and sees it go from `provisioning` to `running` and in sync, with a full health report.
2. Creates `acme` on `host01`; `acme.metaspot.org` resolves to `host01`'s Elastic IP.
3. Adds `bugs` and `daffy` with keys the delivery generates at `~/.ssh/id_ed25519_acme_bugs` and `~/.ssh/id_ed25519_acme_daffy`; each shows pending, then applied.
4. From the developer's machine: `ssh bugs@acme.metaspot.org` works and bugs writes and commits a file in `/srv/acme`; daffy reads and changes it; neither reads the other's home; `ec2-user` and password logins are refused.
5. Locks `daffy` (next connection refused), unlocks (works), locks and deletes (home gone), then re-adds daffy.
6. Stops and starts `host01`: same EIP, same data, same host key (no SSH warning), back in sync. Resizes it to `t4g.large` and grows the data volume, with the same checks.
7. Restarts accounts during a host create and during a resize, and restarts the daemon during an apply; each resumes and settles with no orphaned resource.
8. Confirms SSM Session Manager reaches `host01`, `acme` and `bugs` are gone from `us`, and nothing on `us` was left behind.

`acme` is disposable throughout: the delivery may drop, recreate and reuse it to test anything. After the delivery the owner connects once from Claude Desktop as `bugs@acme.metaspot.org` and runs a session in `/srv/acme`.

The report gives what each tool answered, the reserved names chosen, the slice values, and the IDs of every AWS resource left running (`host01`, its EIP and volumes).

## Deferred

- **Backups,** next release, built on EBS snapshots of the data volumes, which this release tags (`Kind=host-data`, with the host) so a snapshot policy can target them without code changes.
- **Moving an account between hosts.** By hand with a runbook for now; the service-wide namespace means a move never clashes on names. A move changes the host key users see.
- **Disk quotas** per account on a shared data volume. The daemon reports usage.
- **Replacing a host's instance** (new AMI, broken OS) as a tool. The data volume and host keys make it a matter of moving the volume and EIP to a new instance.
- **Per-account resource settings.** Equal weights for now.
- **Retiring the `dnd` and `eastmark` site names** from `metaspot.org`.
- **Our own company's account** on a host, when the owner chooses.

## Rejected

- **Keeping SSH users on `us`, for our own staff or as one more host.** `us` is production for the whole suite; our company is an account like any other.
- **Cross-account access from `us` into the `mgmt` zone.** Moving the zone keeps every AWS action in one account. Moving the registration buys nothing.
- **A space per tenant or dev spaces running hosts.** Only `us` operates hosts; dev spaces would race for real names.
- **opsctl as the API for AWS and for users,** with the truth in AWS tags and S3. Its only gain was working while accounts is down, and an accounts outage never stops customers working: hosts keep their last state.
- **SSM Run Command or SSH from `us` to change users.** A pull daemon converges on its own after any interruption, needs no inbound path and holds no key that reaches every customer.
- **Per-instance tokens or our own CA** for the daemon. AWS-signed identity needs no secret on the host.
- ~~**DNS names for hosts,** in `ikigenba.dev` or `metaspot.org`. SSM reaches them; `metaspot.org` belongs to accounts.~~ Overturned: hosts are named `<host>.<hosts domain>` (`ikigenba-host-names.md`, decided 2026-11-25).
- **One host per account always.** Small customers share.
- **User names unique only per host, or prefixed with the account.** The first breaks moves; the second makes every login read `acme-bugs@acme.metaspot.org`.
- **Everything on one volume.** A separate data volume survives replacement and makes backup one volume.
- **Blocking tools** for long operations.
- **Backups in this release.** The scope is large enough already.
