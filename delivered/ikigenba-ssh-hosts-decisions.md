# ikigenba-ssh-hosts — decisions log

Delivery of `ikigenba-ssh-hosts.md` on worktree `wip1` (branch `wip1`), sandbox `wip1`. Started 2026-11-17. Entries marked **[LOOK]** are the ones the human should read first.

## Preflight

### P1. User answers at preflight
- `terraform apply` for the infra step: authorized unattended, after a sub-agent reviews the plan.
- host01, its EIP and volumes stay running after the finish line.
- `~/.ssh/id_ed25519_acme_bugs` and `~/.ssh/id_ed25519_acme_daffy` may be overwritten.
- The acme group comes off `us` (no data to keep); read as covering its test user bugs.
- "You are authorized to deliver it whatever that entails": read as covering setting opsctl config keys on `us` over ssh as `ec2-user` by name, and the orchestrator's stated defaults (P3).
- Prerequisites (zone move, budget, EIP quota, `us` on the prior release) were not confirmed by the user; the delivery verifies them itself (step 0).

### P2. Steps and dependencies
Source: document Sequence. Steps:
- 0 prerequisites check (read-only).
- 2 infra, 3 devctl, 4 opsctl: independent, run together.
- 5a accounts assets: no dependency, runs with 2–4.
- 5b accounts design/build-inputs/build/sandbox: needs the names step 2 and 4 settle (zone, launch template, instance profile/role, operator policy, config keys).
- devctl build change for the `accountsd` arm64 binary: part of step 3, needed before the suite release.
- 6 finish line: land on main, devctl release, suite release, deploy to `us`, `devctl hosts set us`, exercise.
Serial cost: 5b waits on 2 and 4 settling names (design only, short); rejected alternative was fixing names now without infra/opsctl precedent.

### P3. Orchestrator defaults stated at preflight (stand unless the user overrode them; none were) **[LOOK]**
- Reserved DNS labels, system names, tool names, event names: picked by the delivery from precedent (outcomes 9, 12, 15).
- Daemon name `accountsd` (outcome 20).
- Slice values: CPU weight and memory ceiling from `ikigenba-accounts-decisions.md` M1 (outcome 18).
- accounts passes the hosts' instance profile at RunInstances; `iam:PassRole` in the operator policy (outcome 6).
- Daemon identity: presigned `sts:GetCallerIdentity`, no extra permission on the hosts' role (outcome 21).
- `accountsd` arm64 binary ships in the suite release; accounts serves it; `devctl build` builds it (outcome 23).
- accounts moves to appkit v0.32.0 (version choice).
- `ikigenba-accounts.md` left untouched; superseded spec text in the repo rewritten by design.
- The contract half of outcome 27 is next release; `us` keeps the shell group, sudo rule and opsctl group/user commands until then.

### P4. Unattended command rule (user, mid-run)
No command may trigger an approval prompt. Every assignment, including Codex dispatches, carries: rm only with literal absolute paths or "${VAR:?}" guards, never globs, bare variables or command substitution, never `rm /tmp/scratch.*`; temp files via mktemp and remove only that path; a denied command is reported, not retried in variants. If a sub-agent gets stuck on an approval, the orchestrator resolves it; failing that, it stops the sub-agent and starts a fresh one with better instructions to finish the work (user, mid-run).

## Steps

### Step 0. Prerequisites (verified 2026-11-17, read-only)
SSO valid (account 295229566359, us-east-2, profile ikigenba.dev). `us` runs release-91 = 31f47fc1 = worktree HEAD; next suite release is release-92. EIP quota 5, 1 in use: room for host01.

### D1. metaspot.org zone move **[LOOK]**
Unsettled: the document's prerequisite (owner moves the zone) is not done; the zone is still in the mgmt account (~/projects/metaspot/mgmt), delegated to ns-1903.awsdns-45.co.uk, ns-274.awsdns-34.com, ns-653.awsdns-17.net, ns-1529.awsdns-63.org. Blocks the finish line.
Options: (a) stop and leave it to the owner; (b) the delivery does the move under the user's "whatever that entails".
Choice: (b). Infra creates the zone carrying every non-NS/SOA record of the old zone verbatim (apex A to us, Google MX, TXT, dnd, eastmark); after apply and a record-by-record comparison, a separate agent switches the registrar's name servers in mgmt. The old zone is kept, not deleted, so rollback is a name-server switch back; the owner deletes it after TTL and a mail check, as the document says. Touches mail and the mgmt repository/registrar.
Landed: records compared equal (old Z03917382H7JCX6JDFEP4 vs new Z03007752V4EMCKL40Y21, excluding NS/SOA); registrar switched with `aws route53domains update-domain-nameservers --profile mgmt` (mgmt manages it by CLI per mgmt/outputs.tf; no commit), operation f87385bf-0934-4ebb-8004-1f7fce9db5ab SUCCESSFUL. Registry propagation pending at report time; re-checked before the finish-line exercise. Old zone kept for the owner to delete after the 3600 s parent TTL and a mail check. User confirmed mid-run: "you do what's needed to deliver it; you have access to projects/metaspot".

### D2. Budget figure **[LOOK]**
Unsettled: prerequisite "budget reviewed"; infra/locals.tf budget_monthly_usd = 75, document gives no figure.
Options: keep 75; 125; higher. Choice: 125 (host01 ~ $35/mo: t4g.medium, EIP, 20+50 GB gp3; headroom for one more host). Landed: infra step, pending.

### D4. accounts assets (step 5a, delivered: commits 0d308f5b, 11cca4e8)
Unsettled (assets agent's questions): status words, removed-user display, host page, defaults in copy.
Choice: health sync/pending/error/silent/none; account states pending/active/removing; a deleted user awaiting removal shows "removing"; a host page at /hosts/<name> (precedent has only a landing; the full report of outcome 24 does not fit a row — departure); three paged lists on the landing, extending design/README.md's two-list form to three page parameters (departure, design/ unchanged); defaults (type, root GB, data GB) come in as data, not copy.

### D5. devctl build ships extra commands (step 3, stories)
Unsettled: how `devctl build` carries accountsd. Choice: a generic rule — every `cmd/<x>` of an app other than `cmd/<app>` is built static linux/arm64 and shipped as `<app>/bin/<x>` in the release; the release-87 fixture stays at eight apps. Rejected: an accounts-specific special case (no precedent, not reusable). Landed: devctl stories S4, pending commit.

### D6. devctl hosts stories (step 3) **[LOOK: departs from apex]**
Unsettled: devctl coordinator's picks P-a..P-e. Choice, all confirmed: `hosts set` on a second space refuses (`devctl: '<A>' is the hosts operator`, exit 1) instead of moving like apex does — a misdirected move would strip `us` of its AWS rights; the operator tag sits on the space's IAM role and is carried across recreate; destroy then create loses it (rerun `hosts set`); no `hosts show`; policy name is `ikigenba.dev-hosts-operator`. accountsd ships at `<sha>/accounts/bin/accountsd`, on a space `/opt/ikigenba/current/accounts/bin/accountsd`. The sandbox sub-project takes the same extra-command rule (added to step 3's scope).

### Step 2. infra — applied, commit be252dfb
12 created, 3 changed in place, 0 destroyed. Zone metaspot.org Z03007752V4EMCKL40Y21 (NS ns-1265.awsdns-30.org, ns-1763.awsdns-28.co.uk, ns-493.awsdns-61.com, ns-560.awsdns-06.net); launch template ikigenba.dev-hosts lt-03d79d14e41e95ff7; SG sg-0297a14c7c8b1dea3; role/instance profile ikigenba.dev-hosts; policy ikigenba.dev-hosts-operator, mirrored in boundary ikigenba.dev; budget 125; EIP quota request 034c150825ad463ba72fd65a1ad68210dgwH6NXO pending. Space launch template also moved to the newest AMI (new launches only).
Tag contract accounts follows: Kind=host on instance, volume, ENI at RunInstances and on the EIP at AllocateAddress; Kind=host-data on the data volume at CreateVolume; Kind can't change later, so orphaned is its own key (Orphaned=true); never the Space tag; launch only from the hosts' template, families t4g/m7g/c7g/r7g; Route 53 writes only A records below the apex, never dnd or eastmark.

### D7. Host bootstrap and the daemon's URL
Unsettled: infra's question — the template has no user data; how does a host learn accounts' URL? Options: (a) generic user data in the template reading an `AccountsURL` instance tag via IMDS; (b) accounts passes UserData at RunInstances. Choice (a): the template stays the one bootstrap (outcome 6), accounts only tags. Settled paths: accounts serves the daemon binary at `<AccountsURL>/accountsd` unauthenticated; the daemon protocol sits under `/accountsd/`. User data installs /usr/local/bin/accountsd and enables accountsd.service; the daemon does the rest.

Landed: infra commit 2c1482b4, launch template version 2 (default), user data infra/templates/hosts-first-boot.sh. Daemon contract: accountsd takes no arguments and reads its base URL from `ACCOUNTS_URL` (/etc/accountsd.env); `<AccountsURL>/accountsd` serves the arm64 binary over HTTPS, no auth, no redirect (the download insists on an ELF header). Tag conditions: at create any key but Space with the required Kind; later any key but Kind/Space/Domain on hosts resources only — accepted, no exact allowlist.

### D8. DeleteVolume
Unsettled: infra allowed DeleteVolume on Kind=host-data (outcome 7) but outcome 13 says no tool deletes a data volume. Choice: drop it; outcome 13 is explicit and least privilege. Landed: infra 2c1482b4. The document (read-only) still lists EBS delete in outcome 7; left as is, this entry records the reading.

Step 2 infra: DELIVERED (be252dfb, 2c1482b4).

### D9. opsctl hosts config (step 4)
Keys hosts.domain, hosts.zone_id, hosts.launch_template, hosts.instance_profile, set with `opsctl config set`, no per-key checks. Reach accounts the way apps.drain_seconds reaches DRAIN_SECONDS: written into every app's env file as AWS_REGION (from aws.region), IKIGENBA_HOSTS_DOMAIN, IKIGENBA_HOSTS_ZONE_ID, IKIGENBA_HOSTS_LAUNCH_TEMPLATE, IKIGENBA_HOSTS_INSTANCE_PROFILE, only when set; take effect at the next init or activate. Unsettled: AWS_REGION to every app, and pass-through without validation. Choice: accept both; accounts decides whether the feature is configured. Commits 764217d0, 59e3d177 (stories); design and build in progress.

Step 4 opsctl: DELIVERED. Commits 764217d0, 59e3d177 (stories), 4ba75a25, ba2ac1d0 (design; build found an init-equivalence conflict, R-S1WV-B9FH -> R-8B7E-V6D8), 4c63c4f4 (setup.md), a40df7f0 (D11 spec: R-1EI4-N6ZY retired for R-TFST-27FX), 60b74eb1, 01b6f1b8 (build, Codex). Gates on 01b6f1b8 pass (gofmt, build, go test -race, golangci-lint 0 issues); 865 design ids all tagged, no issues open. NUL/CR/LF in a value refused per app.

### D10. Accounts step started in parallel with opsctl's build
Accounts design started once opsctl's key names settled, without waiting for opsctl's build; the env names are the contract.

### D11. opsctl activate refuses extra files in bin/
Unsettled (devctl design found it): D18 R-1EI4-N6ZY makes activate/rollback fail with `<app>: bin holds more than <app>`, so a release carrying accounts/bin/accountsd cannot activate. Options: (a) opsctl allows extra regular files in bin/; (b) ship accountsd elsewhere in the release (e.g. accounts/share/). Choice (a): bin/ is where executables belong and modes are already enforced there (R-DH3O-BBGQ); still refuse directories, symlinks, non-regular files. Assigned to the opsctl step. accounts locates the daemon beside its own executable (space: /opt/ikigenba/current/accounts/bin/accountsd; sandbox: ~/.local/state/ikigenba/sandbox/wip1/bin/accountsd).

### D12. devctl/sandbox picks (step 3)
Accepted: hosts set works on a stopped space (IAM only); `no role for` when the space has none; policy ARN found by IAM name lookup; extra compiles use -buildmode=exe (departure: a non-main cmd/<x> fails the build). sandbox: extra commands into the same flat bin/, duplicate program names refused, `up` prunes stale binaries and is the only builder. devctl commits so far cf56c82a, 5ad122de, 1c7d757e.

Step 3 devctl + sandbox: DELIVERED. devctl stories cf56c82a, 5ad122de; design 1c7d757e, b0b85e8f, 4ad1833e (fixes for two build-filed issues); code 5694d5d1, 001897ac (Codex). sandbox stories 2cd907eb, design 6f1d31bb, code 32704a56. Gates: devctl gofmt/build/race tests/lint pass, gap 605/605, no issues; sandbox all 5 gates pass. Departures: hosts set refuses on a second space (apex moves); hosts clear works on the role alone; -buildmode=exe; a symlinked dir under cmd/ counts as an extra command in the sandbox; bad command names exit 2 `<app>: cmd/<x> is not a usable command name`. Minor gaps: S9's final rewrap checked mechanically only; no `x-`/`a.b` name-validation test.

### D13. accounts design (step 5b, commit 814a799f, D01–D17) **[LOOK: departs from document wording]**
Q1: outcome 21 says an nginx path without the auth subrequest; design instead sets manifest `guests = true` so accounts' location passes through auth's /check/open (admits requests with no credentials, adds no identity headers). Options: (a) guests via /check/open (precedent webhooks, sites); (b) a separate nginx location, needing opsctl and sandbox nginx changes (a fragment location can't proxy portably: unix socket on a space, upstream in the sandbox). Choice (a); cost: daemon paths depend on auth being up, hosts keep their last state meanwhile. `/accountsd` must still answer 200 with no redirect.
Q2: account row can't show failed placement; choice: asset edit adding the failed-to-place state and reason, and the landing comment says hosts are in creation order (seq).
accounts locates accountsd beside its own executable (os.Executable, EvalSymlinks once; D01 R-Z1EE-DHAQ).

### D14. accounts build issues (step 5b, build b6267be8)
Codex build closed 532+/195- to 27+/0-, all 6 gates pass, and filed 18 issues (validator confirmed). Choice: apply the coordinator's 18 recommended design fixes (17 contract slips: diagnostics list, NotFound after host delete, delete_host refusal order, unpaginated DescribeAddresses, key-blob wording, text precision, replay window bounded by Freshness then STS expiry, same Now(), report JSON nil/object, exclusivity counts pending/running/stopping/stopped, stored body filtered, sandbox-cloud error order, bounded caller read, one Emit per call, tools refuse when unconfigured, chown/key hardening/lock order for unmanaged users, resize read-only check). R-SIJA (PAM/cgroup placement) needs a live host: demoted to D09 finish-line verification prose, no id; checked on host01 at the finish line.
Not done: accounts/AGENTS.md:71 omits daemon.Process.RootCAs; a sub-agent's edit was denied by the permission classifier and is not retried. **[LOOK]**

Step 5 accounts: DELIVERED. Design 814a799f, 05861518, 7cb02c92, 50d47206; assets 0d308f5b, 11cca4e8, 36c23b75, 27dd0152; build inputs bb9f6783; build b6267be8, 648fa3ff, d1b64f3e (Codex). 616 ids, gap empty, 6 gates pass at d1b64f3e. Sandbox walked twice: host to running/in sync ~52 s; stop/start/resize keep IP and data volume; shrink refused; restarts mid-create and mid-resize resume with no strays; account pending to active 16 s, `www` refused; user ops 3–7 s; unauthenticated GET /accountsd 200, ELF, no redirect; telemetry events seen; page words "No hosts yet", "running | in sync", "No account slices reported."

### D15. accounts picks **[LOOK]**
Reserved labels: www, mail, api, auth, ns/ns1/ns2, dnd, eastmark and others, `^host[0-9]+$`, any label starting `_`. 69 system names from AL2023 (checked against `getent` at the finish line). 19 tools: hosts, host, create_host, stop_host, start_host, resize_host, retry_host, delete_host, accounts, account, create_account, remove_account, users, add_user, add_key, remove_key, lock_user, unlock_user, delete_user. Events: change.finished, operation.started/finished, host.changed, account.changed, host.silent, host.synced, host.apply_failed, resource.unexplained. Slices: acct.slice CPUWeight=50; per account CPUWeight=100, MemoryHigh=1.5G, MemoryMax=2G, TasksMax=512; per person MemoryHigh=600M, MemoryMax=1G, TasksMax=256. Timings: report every cycle, silent after 5 min, long poll 45 s, reconcile 1 min, stray scan 1 h. Resize: t4g small–2xlarge, m7g/c7g/r7g medium–16xlarge; root 20–100 GB, data 10–1024 GB, grow only, ≤4 grows/volume/24 h. Failed placement shows `failed` + reason; remove_account clears it, no retry tool.
Departures: guests=true (D13); operations resume after restart (gdrive/gmail fail them); client tokens plus tag lookup (devctl: tag lookup only); persisted fake cloud for the sandbox; three lists plus a host page; account slugs must be DNS labels; IMDS blocked for non-root on hosts; daemon version is a digest.

### Step 6. Finish line (delivered)
Root AGENTS.md accounts line 3ddc02bd. devctl v0.13.0 (805c61e6, tag pushed, workflow 44254281046 green, installed). acme group and bugs removed from us with release-91 tools (lock_user, delete_user, remove_group; /srv/acme kept by design). release-92 at 805c61e6 deployed to us; tarball carries accounts/bin/accountsd. us config: hosts.domain, hosts.zone_id, hosts.launch_template, hosts.instance_profile set, `opsctl init`. `devctl hosts set us` ok. /accountsd 200 ELF aarch64 unauthenticated. metaspot.org delegation propagated (afilias, 1.1.1.1, 8.8.8.8).
Exercise defects: A XFS label `ikigenba-data` over 12 chars; B reserved names missing `stapunpriv` — fixed in 9ef07520 (R-0RPX-5CWH label `ikigenbadata`, R-0VDM-AO4K 70 names) and 55236e94, release-93 deployed, host01 self-updated its daemon. C `git` missing on the image (apply fails at `runuser -u acme -- git init`): repair in progress, sweeping all host prerequisites.
Further defects, each a design change then a Codex build, gates green: C git missing and at/atd present (23f79a8e, df7d7218, release-94); D session hook had no PATH for busctl, userdel exit 8 while a session ended (ef384d90, 5a148e25, release-95); E ~1 login in 10 landed in logind's scope — shell-member skip before every pam_systemd line plus a hook that waits for its scope (058ef733, a32f24c2, release-96).
FINISH LINE MET on release-96: main = origin/main = a32f24c2; tags devctl/v0.13.0, release-92..96 pushed; us runs release-96, 22 apps active. Exercise all eight points pass plus verifier: host01 in sync (19/19 applied); acme.metaspot.org -> 13.185.37.58; bugs and daffy applied; real ssh works, shared /srv/acme commits, homes isolated, ec2-user and password refused; lock/unlock/delete/re-add; stop/start/resize (t4g.large, data 60->70 GB) same EIP, data, host key; restarts mid-create/stop/resize and daemon mid-apply resume, no orphans or unexplained; SSM Online, session works; nothing of acme on us. 70 reserved names cover host01's getent. Slices as D15; 41 of 41 logins placed in acct-acme-<user>.slice.
AWS left running: i-05411bd8e87806973 (t4g.large), eipalloc-0ee7a26b81a0cfe9c 13.185.37.58, vol-0d47c18bb7d3d6a13 (20 GB root), vol-0eeb6fa0d64c8bdcb (70 GB data), acme.metaspot.org A in Z03007752V4EMCKL40Y21. acme, bugs, daffy left active on host01 for the owner's Claude Desktop connect.
### D17. /srv/acme on us
Left behind by remove_group (no tool deletes a folder). Choice: removed by the orchestrator (`sudo rm -rf /srv/acme` on us by name) under the user's "acme can be removed from us, there's no data to keep"; it held only `.agents` and the `.claude` link.

### D16. Exercise debris
host02 (created for the restart test) left data volume vol-03aec6aa9d8343169 Orphaned=true by design; deleting it after the exercise with the operator's SSO credentials is approved (no tool deletes data volumes; this is test debris, not a customer's).

### D3. EIP quota
Unsettled: prerequisite says raised; it is 5 with 1 used. Choice: request 10 after the infra apply; not blocking (host01 fits). Landed: pending.
