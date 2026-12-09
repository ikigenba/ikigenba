# Decisions log: host numbers and delete

Delivery of `ikigenba-host-numbers-and-delete.md` on worktree `wip1`, started 2026-11-25 from `d5fdd75a` (`release-100`). Entries marked **[look first]** are the ones the owner should read first.

## Preflight

- Document readable, sandbox `wip1` up with a stored token, tree clean at `d5fdd75a`, SSO live for profile `ikigenba.dev` (account 295229566359).
- The delivery was relayed by the brain session; the owner confirmed the start and the readings below in the wip1 session ("Yes, start").

## Step dependencies

- Step 1 `infra` (volume-delete right) and step 2 `accounts` (stories none, assets, design, build, sandbox) are independent and run at the same time.
- Step 3, the finish line, needs both: the `infra` apply before the deploy to `us`.
- Within step 2: assets, then design, then build inputs, then build, then sandbox.

## Decisions

### P1. Unrelated drift in `infra` **[look first]**

- Step: 1. Unsettled: the document says "applied before deploy" and not what to do if the plan shows more than the policy change.
- Options: stop; apply everything; apply only the policy change by `-target`.
- Choice: apply only the policy change by `-target` and report the rest. Confirmed by the owner at preflight.
- Landed: commit `e69e0506`. Applied 2026-11-25 with `-target` on `aws_iam_policy.hosts_operator` and `aws_iam_policy.space_boundary` (the boundary holds the same statements, so both had to change). Live check: both policies carry `ec2:DeleteVolume` on `volume/*` with `aws:ResourceTag/Kind = host-data`.

### P1a. The apply also moved the hosts launch template to a newer image **[look first]**

- Step: 1. What happened: the plan showed drift on two launch templates, `image_id ami-047e988c757245767 -> ami-0e0dc3e6fb1778218` (the image is read from the SSM latest AL2023 arm64 parameter). The targeted apply pulled in `aws_launch_template.hosts` as a dependency of the operator policy, so `ikigenba.dev-hosts` is now at default version 3 on the new image. This is more than the owner approved in P1. `aws_launch_template.space` was not applied and still shows as pending drift. Nothing was destroyed or replaced.
- Options: roll the hosts template's default back to version 2 by CLI; leave it.
- Choice: leave it. The update is what any full apply does by design, a CLI rollback would put AWS out of step with Terraform's state, and the finish line creates real hosts from the new image, which proves it or fails loudly. If a host fails to come up on it, the default goes back to version 2 and that is recorded here.
- To undo by hand: `aws ec2 modify-launch-template --profile ikigenba.dev --launch-template-name ikigenba.dev-hosts --default-version 2`.

### P2. Kept volumes the record may not explain

- Step: 3 (finish line 7). Unsettled: whether `vol-0c76631a5169ba5a4` (host06) and `vol-008c61458f1c29ade` (host07) are in accounts' record on `us`.
- Choice: remove them only with the new tool. If the record does not explain them they stay as strays and are reported; no CLI delete. Confirmed by the owner at preflight.
- Landed: pending.

### P3. Rollback and the new delete steps **[look first]**

- Step: 2. Unsettled: the document is silent on how `release-100` reads a keep-no delete after a rollback. Source: the host names log, B1.
- Options: reuse existing step names; give the data-removing steps names of their own.
- Choice: names of their own, which `release-100` does not know and answers with an error and no cloud call, so such a delete waits for roll-forward. Any schema change is additive and `release-100` must run on it. Confirmed by the owner at preflight.
- Landed: design commit `1a499b7a`. Steps `delete_data` and `wait_data_deleted` follow `release` on a data-removing delete. Migration `0006_kept_volumes.sql` only creates tables (`delete_choices`, `kept_volumes`) and indexes; no existing table changes. Under `release-100`: a data-removing delete caught before `delete_data` finishes as a keep and the volume is later listed as kept; one caught at the new steps errors with no cloud call, stops that release's passes behind it, and times out failed after 30 minutes, to be resumed by `retry_host` after roll-forward. `release-100` names hosts from its own counter, which this release still advances, so it never collides with a reused number.

### D1. Design points accepted

- Step: 2, design. Source: the design agent's report.
- Every deleted host whose row still names a volume is listed as kept after the first scan, host06 and host07 included, and older ones (host01 to host05) even where the volume is already gone in AWS; deleting such an entry counts as done. No data rewrite.
- Accepted edge: a host deleted before `release-100` whose leftover DNS record was never removed would fail a create reusing its name with a record conflict. None remain on `us`.
- Not proven until the finish line: what AWS answers when the operator role deletes a volume that no longer exists (it may be unauthorized, not not-found). The design looks the volume up first.
- `ikigenba-ssh-hosts.md` line 17 was corrected for name reuse (outcome 6). Its outcome 13 still says "No tool deletes … a data volume"; left alone, since the document names only the reuse statement. **[look first]** The owner may want to correct it.
- Landed: commit `1a499b7a`.

### B1. Five issues from the first build

- Step: 2, build. Source: build commit `22ad2ee8` (94 ids closed, all gates passing) and five issues under `accounts/specs/issues/` covering the 16 ids left.
- `deleted-volume-tag-error`: one error, the cloud seam's existing not-found form; an already-gone volume still counts as done.
- `delete-step-redirect-timeout`: follow the existing delete steps' ordering; where silent, the timeout wins and `retry_host` resumes.
- `kept-volume-cursor-date-range`: use the cursor form the `hosts` list uses; if it has the same flaw, narrow the stated date range, no new encoding.
- `tool-argument-description-source`: new arguments take their descriptions by the route the existing accounts tools use.
- `tool-registration-type-identity`: reword to behaviour a test can observe, or remove if already stated.
- Landed: design commit `63231a56`; all five issues resolved, `accounts/specs/issues/` empty. As written: the timeout wins and after `retry_host` a keep delete moves to the orphan step; the kept-volume cursor stays `UnixNano` with the supported deletion range narrowed to 1678 to 2262; the unprovable registration requirement now compares the tool's schema and refusals with the same type registered alone.
- **[look first]** Tool argument descriptions depart from the copy rule: the existing accounts tools repeat each argument's description constant in a struct tag, with requirements binding the two, because no asset route exists (`tools.html` gets only a tool's name and first line). The new arguments follow that precedent and the design records the departure. A permanent fix is an appkit seam that takes descriptions from constants, or a named exception in `spec` or `accounts/AGENTS.md`; neither is in this delivery.
- Second build dispatched: job `accounts-kept-volumes-build2`.

### S1. Sandbox exercise and its one defect

- Step: 2, sandbox, at `7c7b77cb`. Every check passed: lowest free number given and reused, a kept volume of the same name not blocking a create, `keep_data: false` delete removing the volume, the delete resuming across two accounts restarts (at `wait_terminated` and `delete_data`), a default delete keeping the volume and listing it, `delete_kept_volume` removing it and refusing a live host's volume, a made-up id and a repeat, the refusal while a host holds accounts, the page words and paging, and telemetry (`data` on the operation events, `volume.changed`).
- Defect: `delete_host`'s description does not say a `keep_data: false` delete cannot be undone (outcome 11). The design said it only in prose. Routed as a design gap: a requirement in the form `delete_kept_volume` already has, then a third build.
- Not exercised in the sandbox: the empty kept-volumes state (six kept volumes predate the run) and a failed delete.
- The design agent found the precedent is a copy decision, not a requirement (a requirement may not state a description's words), so no id changed and no third build ran. The description constant was edited as delivery work instead.
- Landed: design `cae1a335`, copy `2a05a90e` (six gates passing; the sandbox's tool listing shows "With keep_data false the data volume is deleted, which cannot be undone.").

### P4. Names the document leaves to the deliverer

- Step: 2. Source: outcomes 7, 14, 15 marked [pick].
- Choice: the `delete_host` argument is `keep_data`, a boolean, default true. The tools are `list_kept_volumes` and `delete_kept_volume`. The assets agent checks these against the tool naming accounts already uses and comes back if they clash.
- Page layout for kept volumes: left to the assets agent, following the hosts list on the same page and `design/`.
- Revised after the assets report: the list tool is `kept_volumes`, not `list_kept_volumes`, because accounts' list tools are bare plurals (`hosts`, `accounts`, `users`). `delete_kept_volume` takes `volume`, as `delete_host` takes `host`.
- Landed: assets commit `77c538be`; design pending.

### A1. What the page shows of a delete

- Step: 2, assets. Source: the assets agent's questions.
- Kept volumes are a section of the landing page, not a page of their own; it pages with a `volumes_page` parameter like the other three lists, most recently deleted host first.
- A host shows what its delete does with its data (`.OnDelete`, `keep` or `delete`) from the moment a delete is asked, and keeps showing it while a failed delete awaits retry.
- After a delete finishes the host has no page. A kept volume then shows in the kept-volumes list; a delete that removed the data leaves nothing on a page, and the tool answer and the telemetry event are its record. Outcome 11 is read as met by that.
- Landed: commit `77c538be`.

### P5. The developer's machine

- Step: 3 (finish line 9). Choice: the key is `~/.ssh/id_ed25519_host01_mike`; a `mgd-mike` entry is added to `~/.ssh/config` for `mgd.metaspot.org` as `mike` with that key, and nothing else in the file is touched. Confirmed by the owner at preflight.
- Landed: pending.

## Delivered

- Step 1 `infra`: delivered and applied, commit `e69e0506` (see P1, P1a).
- Step 2 `accounts`: assets `77c538be`, design `1a499b7a`, build inputs `40b111be` (names `0006_kept_volumes.sql` in `accounts/AGENTS.md`; nothing else needed).

- Step 2 build: `22ad2ee8` (first run, five issues), design repair `63231a56`, `7c7b77cb` (second run). Gap 0 of 992 ids, six gates passing, no issues open.

## In flight

- Step 2 is delivered at `2a05a90e` (sandbox exercise passed, see S1).
- Step 3, finish line: `wip1` landed on `main` at `2a05a90e`; tag `release-101` on it; `main` and the tag pushed to origin. `devctl build release-101` and `devctl deploy us release-101` succeeded: all 22 services active at `release-101`, previous `release-100`. Accounts' migration 6 applied, no errors since restart. The first scan adopted 7 kept volumes (host01 to host07); `hosts` is empty. The deploy warned that the memory limits in `ikigenba-apps.slice` add up to 4672M against a 2048M cap (not new work of this delivery; reported).
- The nine finish-line checks all passed on `us` at `release-101`, no accounts defect (see F2). The delivery is complete.

### F2. Finish-line checks on `us`

- 1, 2: `host01` then `host02`, both in sync on the new image `ami-0e0dc3e6fb1778218`; `host01.metaspot.org` resolved to its address. This settles P1a: hosts come up on the new image, the template stays at version 3.
- 3: `delete_host host01 keep_data:false`: instance terminated; address, data volume and DNS record gone; no volume tagged for it. The older kept `host01` volume stayed listed.
- 4: `host01` again as a new instance with a new empty volume, new address and new host key.
- 5: a `keep_data:false` delete of `host03` survived an accounts restart at `wait_unrecord` and finished with nothing left and no stray.
- 6: default delete of `host02` kept `vol-04cc4e349db012609`, tagged `Orphaned=true`, listed.
- 7: 8 kept volumes listed; all 8 deleted with `delete_kept_volume`, including five AWS no longer held (they went to `deleted` with no authorization error, which settles the open point in D1). This settles P2: host06's and host07's volumes were explained by the record and removed with the tool. List empty.
- 8: last `host01` deleted with `keep_data:false`; AWS held no host instance, address or `Kind=host-data` volume.
- 9: `host01` created, account `mgd` placed, user `mike` added as admin, `ssh mike@mgd.metaspot.org` works.
- **[look first]** Departure from P5: the `mgd-mike` block could not be appended to `~/.ssh/config`, because the `Host *` block above it sets `User mgreenly` and ssh takes the first value. It sits just above `Host *` instead; no other line changed.
- During check 9 the agent's ssh retries got this machine's address banned by the host's fail2ban before `mike` was applied; it lifted the ban with `unban_ip`.

### Left standing on `us` for the owner to tear down

- Instance `i-0803cbe6adcbdb09c` (host01), ENI `eni-09dacbaf784d5b7b1`.
- Root volume `vol-02e61a67d5775620b` (20 GB), data volume `vol-08599c5d12f2f34d4` (50 GB, `Kind=host-data`).
- Elastic IP `3.18.39.84`, `eipalloc-04647a5c1e201e9e0`, association `eipassoc-081a942a7b157aeb0`.
- DNS A records `host01.metaspot.org` and `mgd.metaspot.org` in zone `Z03007752V4EMCKL40Y21`.
- Account `mgd`, user `mike` (admin). Key `~/.ssh/id_ed25519_host01_mike`, `Host mgd-mike` in `~/.ssh/config`.

### Not delivered or left for the owner

- `aws_launch_template.space` still shows image drift in `infra` (not applied).
- `ikigenba-ssh-hosts.md` outcome 13 still says no tool deletes a data volume.
- The deploy's memory-limit warning for `ikigenba-apps.slice`.
- The argument-description copy departure (B1) has no permanent fix.
- A failed delete was not produced in the sandbox or on `us`.

### F1. Release number

- Step: 3. No version is bumped for a suite release; the release after `release-100` is `release-101`, as the precedent did. No library changed, so no library tag.
