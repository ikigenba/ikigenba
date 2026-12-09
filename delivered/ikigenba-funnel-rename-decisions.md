# Funnel rename — decisions log

Document: /home/mgreenly/Documents/ikigenba-funnel-rename.md
Branch: wip-funnel (worktree /mnt/projects/ikigenba/wip-funnel)

## Marked decisions (look here first)

- **D2 (marked: departs from strict expand/contract-in-one-release)**: additive schema plus dual socket names this release; contraction in a later release that renames nothing visible. The user agreed at preflight.

## Preflight

- Checks passed: the document is readable, the sandbox is active, the token is stored, and the tree is clean on wip-funnel.
- At preflight the user agreed to the plan. The user noted that `us` has no activity except what this delivery produces.

## Decisions

### D1 — prospect list id prefix
- Step: preflight. Source: open item in the document ("new id prefix").
- Options:
  - `pl_`
  - `pls_`
  - `plist_`
- Choice: `pl_`. It is short and matches the length of `coh_`.
- Existing `coh_` lists on `us` are re-identified in the migration, and campaign member references are rewritten in the same migration.
- User agreed.

### D2 — staging and expand/contract within one release (marked)
- Step: preflight. Source: open item in the document ("how the change is staged", expand/contract).
- Options:
  - (a) Two releases (rejected by the document).
  - (b) One release that drops the old schema and names (breaks rollback).
  - (c) One release that is additive, with contraction later.
- Choice: (c).
  - Schema: the migration adds new tables and columns and copies the data. The old ones stay unused, so the release-52 binaries run on the new schema.
  - Socket API: candidates serves both the old and new socket names, and campaigns calls only the new ones.
  - Gateway MCP tools: renamed outright, with no aliases, because the finish line forbids old words in listings.
  - Bus events: event types and payloads are renamed, and subscribers accept both forms this release.
  - Contraction (dropping the old tables, socket names and event forms) happens in a later release with no visible rename.
- User agreed.

### D3 — `us` data safety
- Before deploying, take a snapshot of the counts:
  - candidates
  - scrape runs
  - enrichments
  - the six lists and their members
  - the campaign's members, pieces and links
- Rehearse the migration on a copy of the `us` databases before deploying.

### D4 — appkit
- Release a new appkit version first only if appkit carries an old word that shows in the suite. Leave plain-English uses alone.

### D5 — sequence and dependencies
- S0 (in parallel): inventory, plus an appkit check, plus a check that `us` is at release-52 and a snapshot of its counts.
- S1 scrapes, collect → scrape. Independent, so it runs in parallel.
- S2 candidates and S3 campaigns: assets, then a joint design pass, then build inputs, then build. S3 depends on S2's socket contract.
- S4: data migration rehearsal on a copy of `us`. Depends on S2 and S3.
- S5: docs, design index, home grid and gateway descriptions. Can run in parallel with S2 and S3.
- S6: sandbox check, then land on `main`, then the release, then deploy to `us`, then verify the finish line.

## Steps

### D6 — uptime constraint (user, mid-delivery)
- The user clarified that the suite on `us` stays up and running at every step. Brief cutovers are allowed.
- Effect: D2's additive, rollback-safe staging stands. The deploy plan must keep every service serving except for the per-service restart cutover.

## Steps log

### S5 — shared docs (delivered: 85564ccd)
- Root AGENTS.md service lines and design/ (index, README, mockups) updated. `candidates-cohort.html` renamed to `candidates-prospect-list.html`.
- Home and the mcp gateway show each service's manifest description, which the S1 and S2 steps own.
- Follow-up: once S2's assets land, design/ is brought in line with its final hooks and the enrichments/judgments split.

### D7 — appkit client release needed (marked: library version)
- Source: the S5 report.
- appkit's candidates client calls the `cohort` tool with the argument `{"cohort":…}`. appkit's scrapes client reads the row field `collected`.
- Choice: an appkit step S7 adds the new-name paths and keeps the old ones until contraction, following D2:
  - `ProspectList(ctx, id)` calls the tool `prospect_list` with the argument `{"prospect_list": id}`. `Members` stays.
  - `Row.Scraped` reads `scraped`, falling back to `collected`.
- Released as an appkit minor version before the candidates and campaigns builds consume it.
- Names settled now so all steps agree:
  - scrapes row field `scraped`
  - candidates tools `prospect_lists`, `prospect_list`, `create_prospect_list`, `edit_prospect_list`, `delete_prospect_list`, `reject`, `unreject`, `ingest`, `judge`
  - route `/prospect-lists/<id>`
- Serialization cost: candidates and campaigns builds that use the new client wait on the appkit release, about one short build plus a tag. The rejected alternative: each service keeps a local client for this release. That departs from precedent.

### D8 — S2/S3 contract choices (accepted from the coordinator)
- Id mapping: `coh_X` becomes `pl_X`, keeping the same suffix. The alternative was a fresh id plus a mapping table; keeping the suffix lets the two databases migrate independently.
- Candidates tools accept `coh_` ids this release.
- Old tool names: served on the socket only, through a local legacy `mcp.Server` route in candidates. The gateway lists only the new names. The alternative, an appkit "unlisted tool" feature, was rejected because it widens the library scope.
- The appkit `ProspectList` call falls back to `cohort` with `coh_`+suffix when candidates answers "Unknown tool". This is added to D7.
- Campaigns: `add_cohort` becomes `add_prospect_list`. Each member records `prospect_list`.
- Event `campaign.member.added`: the field `cohort` becomes `prospect_list`, and candidates accepts both. Pass kind `enrich_cohort` becomes `enrich_target`, and the `rebuild` kind goes.
- Pages: `/cohorts/<id>` redirects to `/prospect-lists/<id>`.
- Cutover gaps are avoided by deploy order: candidates, then campaigns (and scrapes in either order). The remaining gap, rollback hiding post-upgrade writes, is accepted because `us` has no outside activity.

### D9 — how the appkit release is cut mid-delivery (marked)
- Source: the skill's rule that a release is cut only at a commit where every started step is complete. wip-funnel holds half-finished S1, S2 and S3 work.
- Options:
  - (a) Wait until everything is built. This deadlocks, because campaigns needs the client.
  - (b) Cherry-pick only the appkit commits onto main, fast-forward main, and tag.
- Choice: (b).
  - main then holds only complete work.
  - At the finish, wip-funnel is rebased onto main, which drops the duplicated appkit commits, and then landed with `git fetch . wip-funnel:main`.

### S7 — appkit v0.30.0 (delivered)
- wip-funnel commits: 7d7d6fa8 (design) and 7818cd68 (build).
- main fast-forwarded to 38d62078 with the cherry-picks. Tag `appkit/v0.30.0` pushed; it resolves through proxy.golang.org.
- `ProspectList` falls back only on the exact "Unknown tool" error. `Row.Scraped` reads `scraped`, falling back to `collected`.
- The `prospect_list` answer must match the shape of `cohort`. This was told to S2.

### S0 — recon (delivered)
- Snapshot: /home/mgreenly/Documents/ikigenba-funnel-rename-snapshot.md
  - 43053 candidates
  - 266508 enrichments
  - six cohorts of 30 members each
  - camp_9360b2b78c28c8b2 with 30 members, 60 pieces, 60 links
- `us` confirmed at release-52 (4603cb1).
- Deploy:
  - tag `release-53` on main, push, then `devctl deploy us release-53`
  - check with `devctl space status us`; roll back with `devctl rollback us`
  - apps restart one at a time and the socket queues requests meanwhile

### D10 — "next scheduled scrape" on the finish line (marked)
- The next natural fire is scrape_fmcsa on 2026-11-02.
- Options:
  - (a) Wait until then.
  - (b) Start the scrape by hand.
  - (c) Temporarily reschedule the `scrape_fmcsa` cron trigger to fire a few minutes after deploy, then restore its original schedule.
- Choice: (c). It exercises the real chain from cron to scrape to ingest, enrich and judge, where (b) skips cron. (a) leaves the delivery open for two weeks.

### D11 — migration rehearsal source
- Options:
  - (a) Install litestream 0.5.17 locally and restore the candidates and campaigns replicas, read-only from S3.
  - (b) `devctl golden capture`, which writes to the bucket.
- Choice: (a). It is read-only against `us` storage. The litestream binary is a local tool, not a project dependency.
- Scrapes run files are not replicated. The scrapes migration is rehearsed on sandbox data only.

### D12 — restart order and start timeout
- campaigns may restart before candidates (name order), which overrides the order in D8.
- This is acceptable:
  - appkit's ProspectList falls back to `cohort` on an old candidates.
  - No member adds happen during the deploy, so the event-field gap is empty.
  - Links answering 404 for a few seconds counts as an allowed cutover.
- systemd's default start timeout is about 90s. The rehearsal measures how long the candidates migration takes.
  - If it is over 30s, redesign it to run in batches, or move the copy out of the startup path.
  - opsctl is not changed unless that fails.

### S1 — scrapes (built; sandbox check pending)
- Commits: ae7b7e48, 9d6deceb, fc61dcbb, 3cfc6964, 9fb4aa70, daf70135, 0967a431. Gates pass and no issues are open.
- The tools answer `scraped`. The sibling read path sends both `scraped` and `collected`. Run files are written with both columns.
- Telemetry event `scrape.collected` is renamed to `scrape.walked`, with no alias because it is telemetry, not the bus. Store `Collect` is renamed to `Build`.
- The unused catalog column `collected` is kept, because migration 0002 is frozen.
- Contraction later: drop `collected` from the read path and from run files.
- The S1 coordinator's own decisions are accepted as reported.

### S2/S3 — candidates and campaigns (built; sandbox check pending)
- candidates commits: edf33587 (assets), 9c56c702 (design), 40bf9363 (build).
- campaigns commits: c7ca3d22 (assets), 25af9374 (design), 263d2588 (build).
- Build inputs in d5e2525a, on appkit v0.30.0. Gates pass and no issues were filed.
- Migrations: candidates 0017 took 0.065s on a 154MB database; campaigns 0002.
- Coordinator decisions accepted:
  - full and per-scraper ingest share pass kind `ingest`, with the scope in `passes.scraper`
  - pass records rewritten in place
  - campaigns writes `''` into the old `cohort` column
  - the `rescored` attribute is dropped, because `judged` carries the same count
- Q1 (does a `pass.*` subscriber exist?): S0 found the only script, `funnel`, has no subscriptions. Dropping `rescored` is safe.
- Q2 (appkit doc comments still say "cohort"): left for the contraction release, because they don't show in the suite.

### S5b — design/ aligned with the built assets (delivered: 0716549f)
- Added a `candidates-page.html` mockup. The enrichments/judgments split is shown.

### D13 — duplicate `id="filters"` in candidates' prospect_list.html
- The duplicate already existed in release-52's cohort.html. The rename did not introduce it.
- Choice: leave it out of this delivery and note it as a follow-up. This avoids an asset change unrelated to the rename, and the document limits scope to the words.

### S4/S6a — rehearsal and sandbox exercise (passed except the scrape chain)
- Restoring the `us` replicas, then migrating:
  - candidates m17 took 0.16s and the app was ready in 0.32s
  - all six lists became `pl_` ids with exact members, order and rejects
  - the campaign kept 30 members on pl_937742dc015df7af, 60 pieces, and byte-identical links
  - all counts match
- Release-52 binaries start on the migrated databases.
- No old words appear in any tool, answer, description or page. `/cohorts` redirects.
- Hand runs finished: `ingest {}` took 83s and judged 43053, `judge` took 13s, and `ingest fmcsa` chained enrich and judge.
- The hand scrape stalled on host IO pressure (full avg10 about 80, limit 10). The host's own pressure is constantly high at low load, so it won't clear on its own.
- Evidence: /tmp/scratch.f7972y/w/

### D14 — writes made during a rollback are lost when re-upgrading (marked)
- Source: the rehearsal (Q1).
- Options:
  - (a) Accept.
  - (b) Add re-sync migrations from the old tables to the new ones on every start.
- Choice: (a). `us` has no outside activity, and a rollback happens only if the deploy fails, before any writes. (b) adds permanent complexity for a gap no one would hit.

### D15 — answer shape of the legacy `cohort` socket tool
- Source: Q2.
- Choice: keep the answer as is (keyed `prospect_list`). The release-52 appkit client reads only `members`, the gateway never lists the tool, and it is removed at contraction.

### D16 — verifying the scrape chain in the sandbox
- Source: Q3.
- Options:
  - (a) Wait for host IO to calm. It is constant, so this would not end.
  - (b) A temporary systemd drop-in that raises SCRAPE_PRESSURE_LIMIT for the sandbox scrapes unit only, outside the repo and removed afterwards.
  - (c) Leave it to the `us` check.
- Choice: (b). The sandbox also rehearses D10, a temporarily rescheduled cron trigger.

### S6b — sandbox check of the scheduled chain (passed)
- Chain: cron `scrape_fmcsa` fired (evt_96c6029c88f73fcf), then run_89ee0dfb068cb8d1 (29s, 16721 rows), then ingest pass_829739cc513019c8 (9s), then enrich pass_3e182296f0f27a45 (47s), then judge pass_0814c0a55425e514 (12s, 43073 judged).
- About 1m38s from fire to the last pass. No old words in any event type or payload.
- Restored afterwards: the temporary trigger deleted, the drop-in removed, and the limit back at 10.

### S6c — finish line (delivered)
- wip-funnel rebased onto main. The duplicate appkit commits dropped, and the tree is identical to 0716549f.
- main is at 751640c6. `release-53` is tagged and pushed together with main.
- `devctl deploy us release-53` exited 0, with services restarted one at a time. All 19 apps are active at release-53.
- The pre-deploy snapshot shows no drift.
- After deploy:
  - all six lists are `pl_` with identical members, order and the 18 rejects
  - the campaign points at pl_937742dc015df7af with 30 members, 60 pieces, and an unchanged links digest
  - `candidate` answers `enrichments` and `judgments` separately
  - no old words in the 42 gateway tools, the descriptions or the pages
- Hand runs: `ingest {}` (pass_3e927c91f37a1d33, 2m26s) and `judge` (pass_e6cbfb6921c7cf9c, 21s) finished.
- Counts match the snapshot. Enrichments grew from 266508 to 352614 after the hand ingest, all of it derived (link_facts and drive_minutes each +43053), as expected.
- D10 scheduled chain:
  - cron fired at 01:22Z (evt_a14a21b76b707ecf)
  - run_2612d664bd8e9125 took 28s
  - ingest pass_3948a73b85dacaef took 16s and added 20 candidates
  - enrich pass_e68ac800977e2991 took 64s
  - judge pass_6c50b5e05a9938a7 took 19s
  - the schedule is restored to `0 6 2 * *`
- Evidence: /tmp/scratch.yoe2cg/

### D17 — old `campaign.member.added` events carrying `cohort` in bus history
- Options:
  - (a) Leave them as persisted history.
  - (b) Rewrite the events service's stored payloads.
- Choice: (a).
  - The document keeps records of history in the old words.
  - The finish line covers the tools of candidates, campaigns and scrapes.
  - candidates still accepts the old field.
  - Rewriting another service's persisted log would be a data rewrite outside scope.

## Follow-ups (not in this delivery)
- Contraction release:
  - drop the old tables and columns (cohorts, assessments, campaigns' old `cohort` column)
  - drop candidates' legacy `cohort` socket route and the `coh_` id acceptance
  - drop the `/cohorts` redirect
  - drop scrapes' `collected` on the read path and in run files
  - drop appkit's `Members` and the `collected` fallback, and fix appkit's doc comments
- D13: the duplicate `id="filters"` in candidates' prospect_list.html, which predates this delivery.
