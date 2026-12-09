# Decisions log: ikigenba-team-template-seed

Document: `~/Documents/ikigenba-team-template-seed.md`. Worktree and branch: `/mnt/projects/brain/code/ikigenba/wip1`, `wip1`. Sandbox: `wip1`. Started 2026-11-26.

## Steps and dependencies

1. `accounts` (app): seed files, design, build inputs, build, sandbox. Depends on nothing unreleased (appkit already pinned).
2. Release: land `wip1` on `main`, tag the next `release-N`, push, deploy to `us`. Depends on step 1.
3. Finish line on `us`: create `acme`, add `bugs`, walk the document's items 1 to 7. Depends on step 2.

The steps are a chain; nothing runs in parallel, and no alternative ordering would change that.

## Status

- Step 1: delivered at `cab2508a`.
- Step 2: delivered: `main` = `cab2508a`, tag `release-102` pushed, deployed to `us`.
- Step 3: delivered: finish-line items 1 to 7 pass on `us`; `acme` and `bugs` left standing.

## Decisions

All ten below were put to the user at preflight on 2026-11-26 and approved as proposed ("Yes, proceed"). Where each landed is filled in as it lands.

### P1. Where the seed ships (document open item)

Options: embed in the `accountsd` binary; embed in accounts and send through the protocol; pull beside the binary. Choice: embedded in `accountsd`. A host made before this release gets it through the daemon's self-update and the host fetches nothing. Landed: pending.

### P2. Where the seed files live in the repo (document open item)

Choice: under `accounts/`, copied by the delivery byte-for-byte from `seed/` of `/mnt/projects/brain/code/team-template` at tag `v1`; the build run never writes them. Exact path follows the sibling embed pattern. Landed: `accounts/seed/` (`.gitignore`, `AGENTS.md`, `setup.md`, `data/.keep`), commit `b6f6031a`, byte-identical to template `v1` = `944772b9`.

### S1. How `accountsd` embeds `accounts/seed/` (child's question, seed-files step)

Options: (a) the module's root package embeds `seed/` beside `assets/`, `etc/`, `migrations/` and exposes `Seed()`, and `accountsd` starts importing the root package, which also links the page templates and migrations into the daemon; (b) move the files to `accounts/internal/linux/seed/` and embed from `internal/linux`, a pattern no sibling has. Choice: (a), matching `resources.go`; the cost is some dead bytes in the daemon. Design verifies the import adds no cycle or init side effect; if it does, the question returns here. Embedding must name the dot files or use `all:`. Landed: pending (design).

### P3. How "seeded once" is remembered (document open item)

Options: marker in the folder; marker outside it or state in the accounts record; temp directory then rename. Choice: a marker inside the account folder's `.git` directory, written when the seed starts and completed when the first commit lands. It travels with the data volume and survives a team deleting seeded files. Landed: pending.

### P4. Folders with no marker (document open item)

Choice: a folder that already exists when apply first sees it is never seeded (`mg`, a removed account's leftover folder). Only a folder this apply creates gets a seed. Landed: pending.

### P5. Commit identity (document open item)

Choice: name is the account's service account name, email `<service-account>@<host name>`, passed by `-c` on the one commit and not written to the folder's git config. Landed: pending.

### P6. Seed failure (document open item)

Choice: fails the apply step like any other, shows in the apply report, and the account stays out of `active` until a later apply finishes the seed. Landed: pending.

### P7. Version pin (document open item)

Choice: a constant `v1` beside the embedded files; no template commit recorded or verified; nothing stamped in the folder. Landed: pending.

### P8. Release number (document open item) — MARKED: chooses a version

Choice: the next `release-N` after the latest tag on `main` at release time, deployed to `us` with devctl. Landed: pending.

### P9. Sandbox (document open item)

Choice: the memory machine simulates the seed so the sandbox walk shows the seeded listing and first commit. Landed: pending.

### P10. Finish-line mechanics (document open item)

Choice: the `bugs` key is generated on this machine and a `Match host acme.metaspot.org user bugs` block added to `~/.ssh/config`, in the form `localhost/AGENTS.md` uses. Landed: pending.

### Design landed (step 1)

Commit `de2224e7`: `D01-layout-and-run-seam.md`, `D15-machine.md`. Removed R-CPPR-J410, R-ZJ3E-D4MZ; minted R-ZZWT-ASA7, R-014P-OK0W, R-02CM-2BRL, R-288Q-42K0, R-5WTB-RRWI, R-29GM-HUAP, R-KR34-ANBD, R-KSB0-OF22, R-KTIX-26SR, R-0AVW-QPYG, R-0C3T-4HP5. P1 verified: the daemon self-updates before it applies (D11, D14), so no host rebuild. S1 verified: root package has no init and no cycle. P3 landed as `.git/ikigenba-seed` holding `pending <gid>` or `done`; the folder is built aside at `/srv/.<s>.seed`, marked pending, then renamed into place, so P4 holds because `/srv/<s>` never exists without a marker. P5, P6, P7 landed in D15.

### S2. Commit email host (design agent's choice, confirmed)

Choice: `<service-account>@<host>.<domain>`, or the bare `<host>` when the state has no domain. Landed: D15, `de2224e7`.

### S3. Sandbox visibility of the seed (design agent's question on P9)

Nothing in the sandbox shows a folder's contents. Options: (1) sim-level tests of `State().Seeds` only; (2) the sim writes a sandbox-only listing file under `state/`, as it does for bans; (3) a new report member, a protocol change. Choice: (2). The user approved a sandbox walk that shows the seeded listing and first commit, the bans file is precedent, and it changes no protocol. Landed: pending (design addendum).

### S4. `SeedVersion` value (design agent's departure) — MARKED: departs from the design format

The design format gives values only to copy constants, so the agent declared `SeedVersion` with no value, leaving the builder nothing to derive `v1` from. Choice: the design states the value `v1` and records the departure; tests read the declared constant and never spell it. Landed: pending (design addendum).

### S5. Accepted risks in the seed design — MARKED: look at these

A power loss could keep the `done` marker but lose the commit; a rollback to the old daemon mid-seed could let a later new daemon finish a seed in a folder people can already reach; a build-aside path left for an account removed before the next apply stays on disk. Accepted: each needs a crash inside a window of milliseconds on a rare operation, and closing them costs fsync ordering and cleanup passes the siblings do not have. Landed: D15, `de2224e7`.

### Design amendment landed (step 1)

Commit `6732a88d` (S3, S4 landed). It removed R-014P-OK0W, R-02CM-2BRL, R-KSB0-OF22, R-KTIX-26SR, R-0AVW-QPYG, R-0C3T-4HP5 (minted in `de2224e7`) and R-XS1R-CMGN, and minted R-QTR2-MKXQ, R-QUYZ-0COF, R-H6HF-3CTF, R-QXER-RW5T, R-QYMO-5NWI, R-QZUK-JFN7, R-R12G-X7DW, R-R2AD-AZ4L, R-H7PB-H4K4, R-R4Q6-2ILZ, R-R5Y2-GACO, R-H8X7-UWAT. Sandbox listing: `state/sandbox-seeds`, one `<host> <account> file <path>` line per seed file and one `<host> <account> commit <author> <email> <message>` line. Build inputs: `accounts/AGENTS.md`, commit `821b2830`.

An independent verifier then failed the amendment on three wording points (S6) and raised a fourth risk (S7); repairs in flight.

### S6. Seed file names in a requirement — MARKED: departs from the settled rule

R-ZZWT-ASA7 names the four seed files, against "no requirement spells seed content". Options: remove the names; keep them as a recorded departure. Choice: keep, because without the names no test catches an embed that drops the dot files; the rule becomes "no requirement or test spells the seed's bytes". Landed: pending.

### S7. Fourth accepted risk — MARKED: look at this

An old daemon whose self-update failed creates an unmarked folder, so that account can go active with an empty folder that is never seeded. Accepted: a failed self-update is already an operator-visible fault. Landed: pending (D15).

S6 and S7 landed in `582d77b9` (R-H7PB-H4K4 replaced by R-JD9R-GCEW; `sandbox-seeds` named in `accounts/AGENTS.md`).

### Build landed (step 1)

Commit `9957ffda` (Codex `sol`, job `2026-11-26-0548-codex-accounts-seed-build`): all six gates pass, 1,005 of 1,006 ids matched, one issue filed (S8).

### S8. `SeedVersion` has no test oracle (issue `accounts/specs/issues/seed-version-test-oracle.md`)

R-QTR2-MKXQ declares the constant's value, and no test may spell it, so no test can cover it. Options: (a) let a test spell `v1`, against "versions are data"; (b) drop the constant, against P7; (c) make the requirement's testable claim that `SeedVersion` is a non-empty single-line constant, with the value `v1` left as declared data checked in review. Choice: (c). It keeps P7 and S4 and closes the gap without a test naming a version. Landed: design `9d8f895e` (R-QTR2-MKXQ replaced by R-027W-U4P5), build `3b0f623d` (job `2026-11-26-0605-codex-accounts-seed-build-2`, all gates pass, 1,006 ids matched). That build filed `accounts/specs/issues/stale-seed-version-requirement-id.md`, a stale reference to the old id left in the design; not a decision, repair in flight alongside the sandbox exercise.

### Step 1 delivered

Stale reference fixed in `cab2508a`; gap check 1,006 = 1,006, no open issues. Sandbox exercise passed at `cab2508a` (P9, S3 landed): new account `seedcheck` on `host06` listed the four seed files and one commit `seedcheck seedcheck@host06.hosts.test Initialize account folder`, went active only after the seed, and was not reseeded by a second apply, an added SSH user, or remove-and-recreate. Two checks are not observable in the sandbox because the sim keeps hosts in memory and reseeds on restart (D16): "an existing account is not seeded" and "a restart does not reseed". Both are covered by tests and are checked on `us` against `mg` in step 2. Evidence: `/tmp/scratch.KCnN0g`. Sandbox left with `host06`, `acme`, `beta`.

### Step 2 delivered

P8 landed: latest tag on `main` was `release-101`, so this is `release-102` (annotated tag `6e605b97` on `cab2508a`); suite releases have no version literal, so no bump commit. `git fetch . wip1:main` moved `main` `2a05a90e..cab2508a`; `main` and the tag pushed, nothing else. `devctl deploy us release-102` exited 0 in 2m59s, all 22 services `ok` at `release-102`. P1 confirmed live: the daemon on `host01` updated itself from `sha256:9e5b0ad3…` to `sha256:5c7435f2…` and applied (attempted=5, applied=5, no error) with no host rebuild. `mg` unchanged: `/srv/mg` holds only `.git`, no marker, no commits, same inodes; account active. Evidence: `/tmp/scratch.Z9qIUj`.

Went out with this release, not part of this document: `68c89588` (hosts zone negative-cache time in `infra/dns.tf`), which is not live until Terraform is applied. The deploy warned the apps' memory limits sum to 4672M against a 2048M cap.

### Step 3 delivered

Finish-line items 1 to 7 all pass on `us` at `release-102`. `/srv/acme` holds `.gitignore`, `AGENTS.md`, `setup.md`, `data/.keep`, byte-identical to `accounts/seed/` and template `v1`; one commit `a7a5cd01 acme <acme@host01.metaspot.org> Initialize account folder`; marker `done`; clean tree, no remote. After `bugs` deleted `setup.md` and committed, two applies and an accounts restart did not bring it back; then restored with `git reset --hard a7a5cd0`. `/srv/mg` still unchanged. P10 landed: key `~/.ssh/id_ed25519_host01_bugs` (+`.pub`) and a `Match host acme.metaspot.org user bugs` block in `~/.ssh/config`. Evidence: `/tmp/scratch.8g3uUB`.

Removal: `lock_user` then `delete_user` `{"account":"acme","user":"bugs"}`, `remove_account {"account":"acme"}`; delete the config block and both key files; `ssh-keygen -R acme.metaspot.org`.

### S9. Owner of seeded files — MARKED: departs from the document's wording

The document says seeded files have the same owner, group and permissions as a member-created file. As built (D15), the service account writes the seed, so seeded files are `acme:acme` where a member's file is `bugs:acme`; group, mode and ACL are identical, and files a member rewrites become theirs. No member exists when an account is created, so there is no member to own them. Accepted as meeting the intent; not repaired. Landed: observed on `us`.

### Walk departures (finish-line agent)

`getent hosts acme.metaspot.org` was run while the account was still pending, which item 2 forbids; it resolved, so nothing was cached negatively. The `bugs` commit used `-c user.name/user.email` because `bugs` has no git identity. The "later apply" was forced with a throwaway key added and removed, since `set_admin` causes no apply. `setup.md` was restored by reset, so the delete commit survives only in the reflog, and the three restored files are now owned by `bugs`.

### Exclusions as read (approved)

No skills and nothing beyond the four seed files; no remote or push credentials; setup questions unchanged and seed faults reported, not edited; no later template versions and no record of the seed version; `mg` not seeded or touched; no runtime fetch, clone or team-updatable part.

### Unverified at preflight

Whether `accountsd` self-updates on an existing host. Design checks it first; if it does not hold, a decision is recorded here.
