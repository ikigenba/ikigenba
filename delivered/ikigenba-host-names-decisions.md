# Host names — delivery log

Delivery log for `ikigenba-host-names.md`. Worktree `wip1`, branch `wip1`, started 2026-11-25 at commit `8ad2096f`. Decisions marked **[look]** are the ones to read first.

## Sequence

The document gives no Sequence. Derived order:

1. `accounts`: assets, design, build inputs, build, sandbox. One step; everything else depends on it.
2. `infra`: comment corrections in `dns.tf` and `iam.tf`. Independent of step 1; runs alongside it.
3. `~/Documents/ikigenba-ssh-hosts.md`: the two overturned sentences corrected. Independent.
4. Finish line: land on `main`, suite release, deploy to `us`, the eight checks.

## Decisions

### Preflight (confirmed by the owner, 2026-11-25, "Yes, go")

- **P1. Finish line 3, sudo.** Customer users have no sudo today (`sudo -n true` as `mike` on host04: "a password is required"). "sudo works as before" is read as "still refused, as before".
- **P2. One release, not two. [look]** Unsettled: the root rule says a provider adds in one release and callers use it in the next. Options: (a) send the domain in release N, use it in N+1; (b) both in one release. Chosen (b): the daemon ships inside accounts and self-updates to the digest accounts names, the daemon's decoder ignores unknown members, and outcome 6 makes a daemon with no domain leave its hostname alone, so an old and new mix works in both directions.
- **P3. Outcome 12.** The two sentences in `ikigenba-ssh-hosts.md` and the comments in `infra/dns.tf` and `infra/iam.tf` are corrected. Comments only; no `terraform apply` expected.
- **P4. The disposable host.** Created on `us` through the gateway, checks 4 to 7 run on it, then deleted; the data volume `delete_host` retains is deleted too.
- **P5. Authorized by the finish line:** landing `wip1` on `main`, tagging the suite release, pushing `main` and the tag, deploying to `us`.
- **P6. Deferred, untouched:** the plugin's version; telling customers the host's name.

### Before assets and design (orchestrator, from the sub-project and release reports)

- **A1. Where the new store state lives.** Unsettled: a host needs a Route 53 change id and the hostname it last reported; `hosts` has neither. Options: `ALTER TABLE hosts`; a new table in a new migration `0005`. Chosen the new table, as `0003_bans.sql` and `0004_invites.sql` did: every migration after `0001` only creates, and `release-99` must still run on the new schema.
- **A2. Existing hosts (outcomes 4 and 9).** Unsettled: how `host04` gets its record with no hand step. Options: a one-off operation at deploy; the engine reconciling, on its normal pass, every live host that has an address and no record of its own. Chosen the engine reconcile: it is the "normal means" the document asks for and also heals a record lost later. A conflict found this way is shown as a reason on the host and never fails or stops a running host; only at creation does a taken name fail the operation (outcome 10).
- **A3. The state member.** `DesiredState` gains `domain`; empty means leave the hostname alone (outcome 6). `Report` gains `hostname`, the static hostname the host has. Applied is the reported hostname equal to `<host>.<domain>`.
- **A4. Keeping the name (outcome 5).** `hostnamectl set-hostname` when the static name differs, plus a cloud-init drop-in holding exactly `preserve_hostname: true`, written by the exact-bytes rule the other host files follow. The scratch-host test showed the drop-in is what keeps the name when cloud-init's state is lost.
- **A5. When the part runs.** The hostname part is not held back by the pacing that skips later parts on a new host with no volume and no user, so a new host has its name by its first in-sync report (outcome 3).
- **A6. What is shown (outcomes 13 and 14).** Tools: the host answers gain `dns_name`, the member name accounts already use, and the host read's report gains `hostname`. Pages: the landing host table and the host card show the DNS name; the report section shows the reported hostname.
- **A7. Stop and start.** The Elastic IP stays with the instance, so no record step is added to stop or start.
- **A8. The release is `release-100`.** `us` runs `release-99` at `8ad2096f`; a suite release is an annotated tag `release-<N>` on `main`, nothing is bumped. Deploy is `devctl deploy us release-100`; rollback target `release-99`.

### On resume (2026-11-25, after the Finish line was amended)

- **R1. P1 and P4 reread.** `host04`, `mgd` and `mike` are gone. P1 applies to `bugs` on the old host; P4's disposable host is now two, the old host and the new one. Kept data volumes are not deleted by this delivery (the amended Finish line keeps them and reports their ids), which overrides P4's "deleted too".
- **R2. Old host's size.** The document names none. Chosen `t4g.small`, root 20 GB, data 10 GB, the smallest accounts accepts; the new host the same.
- **R3. The design run was killed mid-way** with D04 in repair. A fresh Opus agent verified and finished it rather than restarting the design.

### From design (design agents' decisions, accepted)

- **D1.** The domain a host is told is `HostsInUse().Domain`, in AWS and sandbox modes alike; no length bound is added for it.
- **D2.** The hostname part runs before root growth and the data volume. The cloud-init drop-in is `/etc/cloud/cloud.cfg.d/99-ikigenba.cfg`.
- **D3.** A bad name is refused from inside the part with `ErrInvalidState`, not earlier.
- **D4.** The reason a page shows falls back to the host's record reason, so a running host can show one. Tools always answer `dns_name`; there is no empty case.
- **D5.** A memory bound no test can observe stays design guidance in D04, not a requirement, as D04 already does.
- **D6. [look]** The `draft-design` check that writes stubs of the declared surface and runs the gates against them was not run by either design run. Accepted: the build run compiles the same surface and files an issue on any contradiction.
- **D7.** In `ikigenba-ssh-hosts.md` the overturned Rejected bullet is struck through with a note, not removed.

### From the build

- **B1. Rollback and the host's record steps. [look]** The build run filed `accounts/specs/issues/host-dns-rollback-checkpoints.md` and left its work uncommitted: the design reused the step names `record` and `wait_record` for a host create, and `release-99` reads those as account steps, so a rollback with a create caught there could finish it wrongly; and a host deleted under `release-99` after a rollback would keep its record. Options: (a) an intermediate release that only adds the table and safe handling, the new steps a release later; (b) one release, with step names of the host's own (`host_record`, `wait_host_record`) that `release-99` does not know and answers with an error and no cloud call, plus the scan removing a deleted host's leftover record. Chosen (b), keeping P2. Cost accepted: a create caught at those steps by a rollback waits until roll-forward (or is deleted), and while it waits `release-99` logs an error for it each pass. Landed in design `12c56661`. On `release-99` the pass stops at such an operation, delaying the ones behind it, and after 30 minutes fails the create as timed out with nothing launched; `retry_host` resumes it after roll-forward.
- **B2.** A deleted host's leftover record: the store keeps a deleted host's row and address, and `host_records` gains a settled flag (in `0005`, still CREATE-only). Each scan checks each unsettled deleted host once, deletes the record only if it is one A record holding that address, then settles it.

## Steps

### infra and the written rule

- `644898df`: comments in `infra/dns.tf`, `infra/iam.tf` and `infra/AGENTS.md`. No `terraform apply`: the operator role already allows A records under the hosts domain.
- `~/Documents/ikigenba-ssh-hosts.md` corrected (outside the repository).

### accounts

- Assets `d498f293`; design `88a7826c`; build inputs `7aadaecc` (`AGENTS.md` names `0005_host_records.sql`) and `918fe230` (landing template comment).

### Old host, before the release (on `release-99`)

- `create_host` through the gateway made `host06` (`i-07dffc9cb59320a62`, Elastic IP `3.143.104.123`, data volume `vol-0c76631a5169ba5a4`), in sync at 20:03Z. `create_account acme`, `add_user bugs` with `~/.ssh/id_ed25519_host06_bugs`.
- Signed in as `bugs@acme.metaspot.org`: `hostname` printed `ip-172-31-47-226.us-east-2.compute.internal`; `host06.metaspot.org` did not resolve; `sudo -n true` answered "a password is required"; the accounts MCP plugin showed connected.
- Design repairs `12c56661` (B1, B2) and `6a2510ac` (the leftover check's memory bound moved to guidance, as D5). Build `d5fdd75a`, third run: gap 0 missing and 0 stale of 930, all six gates pass, no issue open. The first two runs left their work uncommitted behind the issues B1 and the memory bound.
- Sandbox `wip1`: migration `0005` applied on the existing database; the host made before the build got `host06.hosts.test` and its record at startup; a new host answered `dns_name` `host07.hosts.test`, reported that hostname in sync, and had its A record; stop and start kept both; `create_account host09` answered "the name is reserved"; delete removed the record. Pages showed "DNS name host07.hosts.test" and "Hostname host07.hosts.test". The conflict case was not driven there; unit tests cover it.

### Finish line

- `git fetch . wip1:main`; `main` at `d5fdd75a`; tag `release-100`; pushed `main` and the tag; `devctl build release-100`; `devctl deploy us release-100`: every service `d5fdd75 active`.
- **1.** `host06`, untouched by hand: `hostname` printed `host06.metaspot.org`, short form `host06`; accounts showed `report.hostname` `host06.metaspot.org`, version 4 applied 4, health sync; the drop-in held `preserve_hostname: true`.
- **2.** `host06.metaspot.org` resolved to `3.143.104.123`, its Elastic IP, within minutes of the deploy; `acme.metaspot.org` as before.
- **3.** `bugs@acme.metaspot.org` signed in under `StrictHostKeyChecking=yes` with no warning; `sudo -n true` still "a password is required" (P1); the accounts MCP plugin connected.
- **4.** `create_host` through the gateway made `host07` (`i-0c73f61cc940085ab`, `16.58.7.239`). The hostname was `host07.metaspot.org` before its first report; first report 20:58:15Z in sync with that hostname; the name resolved to its Elastic IP.
- **5.** After `aws ec2 reboot-instances` (booted 20:59:10Z) and after `stop_host` and `start_host` (booted 21:04:19Z): hostname `host07.metaspot.org`, record `16.58.7.239`, same each time. The reboot was done with the AWS CLI; accounts has no reboot tool.
- **6.** `create_account host09` answered "the name is reserved".
- **7.** `delete_host host07`: the record left the zone and the name no longer resolves, at the zone's name server or publicly.
- **8.** `hosts` and `host` answer `dns_name`; the landing page lists "DNS name" for each host and the host page shows "DNS name" and, in the report, "Hostname". Pages read on the space host over accounts' socket.
- **9.** `bugs` locked and deleted, `acme` removed (its record gone), `host06` deleted (its record gone), `~/.ssh/id_ed25519_host06_bugs` and its `.pub` removed.
- **Left in AWS:** two kept data volumes, `vol-0c76631a5169ba5a4` (host06, 10 GB) and `vol-008c61458f1c29ade` (host07, 10 GB). No host instance, no host Elastic IP, no host or account record.
- **Not shown on a real host:** a taken name failing a create (outcome 10), the heal's conflict note, and loss of cloud-init's state with the daemon's own drop-in (the drop-in is in place; the scratch-host research showed that drop-in holds the name). Unit tests cover the first two.
