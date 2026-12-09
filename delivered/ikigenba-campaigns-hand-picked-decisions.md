# Decisions log: ikigenba-campaigns-hand-picked

Document: `~/Documents/ikigenba-campaigns-hand-picked.md`. Branch: `wip-funnel` in `/mnt/projects/ikigenba/wip-funnel`. Dashboard: `/mnt/projects/sites-root/spa-prospects` on `main`. Started 2026-10-29. The user answered preflight with "go", so every open item below is the orchestrator's decision.

Entries marked **[review]** are the ones the human should look at first.

## Preflight

### P1 Engagements 1-3 channels **[review]**
- Unsettled: the document says "the channels the owner names"; none were named.
- Options: `mail`; `email`; both.
- Choice: both `mail` and `email`. The first campaign should exercise every channel, and channels are fixed at creation, so the wider set costs nothing later.
- Landed: at the finish line, on `us`.

### P2 Who creates the campaign on `us`
- Unsettled: "by the owner or at the owner's word during delivery".
- Choice: the orchestrator's finish-line agent creates it with `create_campaign`, name `Engagements 1-3`, channels from P1.

### P3 The phone step
- Unsettled: the finish line opens one member's link from a phone; no human is available after preflight.
- Options: skip; open the link from an outside client on the developer's machine; wait for the human.
- Choice: open the link from the developer's machine with an ordinary HTTP client against the `us` host, which is an outside visitor as far as `campaigns` can tell. The phone open is left to the human as a repeat, not a gate.

### P4 Dashboard scope
- Unsettled: `spa-prospects` lives in another repository with its own rule that its code comes only from a dispatched Codex build.
- Choice: in scope. The invocation authorizes editing its mockups, dispatching its build, committing on `main` in `sites-root`, and publishing through `sites` after the services are live.

### P5 Deploy to `us`
- Choice: the invocation authorizes the release cut and the deploy to `us`, as the document's finish line names it.

### P6 Add-many tool name
- Unsettled: document item 7 names no tool.
- Choice: `add_members`, taking `campaign` and `candidates` (a list of candidate ids). No size limit of its own. Answers one result per distinct id: `added`, `member` (already present), or `unknown`; for an added one, the channels whose piece was not made and why, as `add_member` reports today.

### P7 First-visit event **[review]**
- Unsettled: document item 13 names no event or payload.
- Choice (revised after the campaigns report): event `campaign.member.opened`, singular like the three existing events (`campaign.member.added`, `campaign.member.rejected`, `campaign.piece.delivered`). Attributes `campaign`, `candidate` and `at`, the first visit's time as RFC 3339 UTC text, every key present and every value a string as the siblings do. `at` is carried because the backfill (P8) emits long after the visit, so the bus envelope's own time is not the first visit. candidates records `at`. Fired once per member per campaign, guarded by a durable marker on the member row (engagement is computed, not kept, so a marker is new). Told with no user, like the guest tracking route. Additive; the previous release accepts only events a release names, so it ignores this one.
- Consequence: the "three events" wording and the pinned `Emits()` set in campaigns D05/D09/D02/D03, and "fifteen tools" in D01/D08/D10 and `campaigns/AGENTS.md`, change to four and sixteen; the build-inputs step edits `AGENTS.md`.
- Landed: campaigns D05, candidates events design (ids recorded when design lands).

### P8 Backfill mechanism **[review]**
- Unsettled: document item 15 says every campaign use whose member has a recorded visit is reported to `candidates` once; no mechanism.
- Options: a migration that emits events (migrations do not reach the bus); a one-off `campaigns` CLI subcommand run once on the host; an automatic once-at-start sweep guarded by a marker.
- Choice (revised after the campaigns report): a sweep at serve start, following candidates' idempotent `StartFill` precedent. No sub-project has a one-off CLI subcommand, and campaigns D02 says a command emits nothing to the bus, so a subcommand would break that contract for one run. At start, campaigns emits `campaign.member.opened` for every member with a recorded visit and no marker, setting the marker as it goes; the marker is the same one the once-per-member rule uses, so the sweep and the live path cannot double-emit. The sweep runs on every start and does nothing once caught up. Nobody has to run anything on the host. The previous release ignores the marker column (expand only).
- Rejected: a migration (migrations cannot reach the bus); a CLI subcommand (contradicts D02 and has no precedent).

### P9 First-visit display
- Choice: as the document says, in the `candidate` tool's campaign history entry (`opened`, absent until set; P13 fixes the name) and on the dashboard card beside the campaign and last delivery. Copy lives in the assets and the dashboard mockup.

### P10 Dashboard lag
- Choice: no special lag state. Services change additively, so the published dashboard keeps working until the new one is published.

### P11 Release number
- Choice: the next after the latest release tag on `main` at cut time (`release-79` as of preflight).

### P12 Campaigns list tool for the picker
- Resolved by inspection: `campaigns` already answers the live campaigns with id, name and channels. No new list tool.

### P13 candidates: first-visit record and filter fields
- Unsettled: document items 9, 10 and 14 give behavior but no field names; candidates has an `opens` table and `Open` type already (prospect-list opens), so naming needs care.
- Choice: migration `0029` adds `opened TEXT NOT NULL DEFAULT ''` to `campaign_uses` (expand only; the previous release names no column beyond its own). `store.CampaignUse` gains `Opened time.Time`; the `candidate` tool's campaign entry gains `opened`, absent when zero, beside `added`, `rejected` and `delivered`. The store method name is design's, but it must not be `Open*` so it does not read as a prospect-list open. The write keeps the earliest time; a repeat changes nothing; an opened that arrives before the add still creates the use, like the other three writes. The recorded time is the payload's `at` when it parses as RFC 3339, else the event's own `Time`.
- Filter fields on `ProspectListFilters` and `FilterArgs`: `campaign_any` (`"yes"` or `"no"`, absent means either); `campaign` (a campaign id) with `campaign_not` (bool, default false: in; true: not in), `campaign_not` meaningful only with `campaign`; `opened` (`"yes"` or `"no"`, absent means either). "In a campaign" means a use with a non-zero added time and a zero rejected time; a use created by an out-of-order reject or deliver with no add is not "in". A business with no uses is in no campaign and has opened nothing. When `campaign` is set, `opened` reads that campaign's use alone, whichever way `campaign_not` points; otherwise any use. The existing `min_campaign_age_days` is untouched and still counts a rejected use (recorded departure: the new filters do not, by document item 10).
- Assets: `candidates/assets/candidate.html` campaigns card gains an Opened column; `candidates/assets/prospect_list.html` filters view gains three entries. The previous release ignores unknown filter members and drops them on its own edit of a list, the same known limit `min_campaign_age_days` already has.

## Steps

Dependency order derived at preflight. The document has no Sequence section.

- **S1 campaigns** (app: design, build inputs, build, sandbox). `add_members`; `campaign.member.opened` with marker; start sweep backfill. No assets, no stories. Depends on nothing.
- **S2 candidates** (app: assets, design, build inputs, build, sandbox). Accept the event, record `opened`, show it in the tool and the card, three filters. Depends on S1 only for the cross-service sandbox exercise; design and build run beside S1 since P7 fixes the event contract.
- **S3a spakit** (kit in `sites-root/spakit`, spec-driven: design, build-spec, tag). A new `spakit/campaigns` module (generated `tools.ts`, hand-written `outputs.ts`, `index.ts`, package export and build entry) and the regenerated `candidates` module with the new filter fields and `opened` on `CampaignUse`. Generation reads a live service's tool list, so the build waits for S1 and S2 to be up in the sandbox; it generates from the sandbox, not `us`, since the sandbox runs the same commit that ships (decision S3a-1 below). Tagged `v0.5.0` (a new module is a feature, not a patch). Design can start as soon as S1 and S2 designs fix the tool shapes.
- **S3b spa-prospects** (dashboard in `sites-root`: mockups committed first on `main`, `AGENTS.md`/`README.md` edit, kit pin to `v0.5.0`, brief, dispatched Codex build, publish). Mockups run beside S1 and S2 now. The build waits for S3a. Publish waits for S4's deploy (document item 18).
- CORS: opsctl's nginx grants the `https://sites.<host>` origin on every service block (opsctl D06, R-RZ2U-D6NV), so the dashboard reaching `campaigns` needs no change in campaigns or infra.
- **S4 release** (land `wip-funnel` on `main`, tag `release-79`, push, `devctl deploy us release-79`, confirm status). Depends on S1 and S2 verified in the sandbox.
- **S5 finish line** (create Engagements 1-3 on `us`; publish the dashboard; drive the finish-line checks; confirm pre-existing campaigns unchanged). Depends on S3b and S4.

Parallelism: S1, S2 and S3b's mockups run at the same time; nothing is serialized by choice.

### S3a-1 Where the kit generates its types from
- Unsettled: spakit's documented generate command reads the live service on `us` with the developer's token, but `us` does not have the new tools until S4 deploys, and the dashboard build needs the kit first.
- Options: wait for the deploy, then generate from `us` (serializes S3a and S3b behind S4, roughly an hour of idle time); generate from the sandbox's service with the sandbox token.
- Choice: generate from the sandbox. The sandbox runs the commit that becomes `release-79`, so the tool list is the one `us` will serve. The finish-line agent confirms the published kit's tool descriptors against `us` after deploy.

## S2 candidates

### S2-1 Assets
- Landed: `a08f797f` on `wip-funnel`. `candidate.html`: Opened column, `td.campaign-opened`, row fields `.Opened`/`.OpenedText`. `prospect_list.html`: `dd#filter-campaign-any`, `dd#filter-campaign-in`, `dd#filter-opened`; `FiltersView` fields `.CampaignAny`, `.Campaign`, `.CampaignNot`, `.Opened`.

### S2-2 `design/README.md` lists the card's columns **[review]**
- Unsettled: the root `design/README.md` describes the candidates card's columns and filters, which now gain entries. It is under `design/`, so changing it is a marked decision.
- Choice: the build-inputs agent for S2 adds the Opened column and the three filters to those lines, documentation only, no style change.

## S3a spakit

### S3a-2 Kit scope and inputs
- From the kit report: `specs/issues/` is empty; D2-tools and D1 name candidates as the one app; `package.json` exports and `vite.config.ts` entries are build inputs the build run cannot write; the generator is run by hand and takes any endpoint with `IKIGENBA_TOKEN`.
- Choice: one design change (D1 line on entries and exports, D2 paragraph and requirements for `campaigns`: held fixture, generated module, `campaigns` and `campaign` reads and `add_members` write with hand-written outputs, not exported from main; candidates `FilterArgs`/`ProspectListFilters` gain the four fields and `CampaignUse` gains optional `opened`, ids re-minted). The build-inputs agent edits `package.json`, `vite.config.ts` and `AGENTS.md`, and runs `npm run generate` for `campaigns` and `candidates` against the sandbox (S3a-1) before the build is dispatched; the held `campaigns` fixture is the captured sandbox `tools/list` with hints from the service's source, as candidates' was. Version `0.5.0`, tagged on green `main` and pushed with `main` to `repos.us.ikigenba.dev`.
- Waits for: S1 design (the `add_members` answer shape) and S1/S2 built in the sandbox (generation).

## S3b spa-prospects

### S3b-1 Mockups
- Landed: `525bf35` on `main` in `sites-root` (not pushed). New states `list-add`, `list-added`, `card-add`; `list-edit` gains the three filters; `card` gains a Campaigns section and an add button; `app.css` gains one rule for the picker inside the card panel (the shared `.side > form { display: contents }` flattened it). `AGENTS.md` names `campaigns`' `campaigns` and `add_members`.
- Decision: with no row selected, Add acts on every company shown, as Enrich does (the document says the whole list is one selection). The card shows the campaign name resolved from the campaigns list the dashboard already fetched, with the id as `title`, or the bare id when no live campaign has it.
- Left: the root `sites-root/AGENTS.md` still says "over the `candidates` service"; the S3b build-inputs edit updates it to "over the `candidates` and `campaigns` services".

## S1 campaigns

### S1-1 Citation form for the hand-picked document
- From: the S1 design agent. "doc N" already means `~/Documents/ikigenba-campaigns.md` throughout campaigns' design.
- Choice: "hand-picked outcome N", with a header line in each changed design file naming `/home/mgreenly/Documents/ikigenba-campaigns-hand-picked.md`, matching candidates' "page text outcome N" style. The same form applies in candidates' design. Delivery-log citations stay "delivery log Pn".

### S1-2 The start sweep is lost on deploy day; sweep hourly instead **[review]** (revises P8)
- From: the S1 design agent asked whether the backfill can be lost by deploy order. Checked in events' design: `Next` moves an `ok` subscriber's cursor past events it does not accept, and events re-reads every service's declaration on a 60-second timer (`EVENTS_DECLARATIONS_SECONDS`). opsctl's activate restarts apps one at a time, so for several minutes campaigns' new release runs while candidates' held declaration still lacks `campaign.member.opened`; events emitted then are passed over for good. Restart order does not fix it: a sweep at campaigns' start fires before events has re-asked candidates.
- Options: (a) "deploy candidates first" as a recorded decision (insufficient, see above); (b) re-emit on every start with fresh ids (breaks once-per-member and grows the log each restart); (c) run the sweep one hour after start and hourly after, like events' own hourly sweep timer; (d) a start delay setting (a knob for one deploy).
- Choice: (c). campaigns sweeps for members with a visit and no marker one hour after it starts and every hour after, through an injected timer seam like events' `SweepAfter`, marking as it emits; it does nothing once caught up. The live path still emits and marks at the visit. One hour outlasts an activate (about five minutes) and the 60-second refresh many times over. A restart within the hour postpones the sweep, which is harmless. Known limit, recorded: a live first visit in the minutes between campaigns' restart and events re-asking candidates is emitted, marked and passed over; it is a deploy-day window of about a minute and the document's "first campaign's history whole" is about the backfill, so it is accepted. The D10 "deploy candidates before campaigns" decision is dropped.

### S1-3 Design landed
- `d79a95c2` on `wip-funnel`, all of D01–D10. 79 ids added or re-minted, 28 removed. Migration `0003_opened.sql` adds `members.opened_emitted`; `links.Config` gains `Events`; `Process.SweepAfter` is the hourly sweep's timer seam. Settled by the design agent from existing design: members of deleted campaigns are not swept, rejected members are; `add_members` adds excluded businesses as `add_member` does; a sweep that tells nobody writes no journal line.
- Note: the design agent's commits carry its own model's `Co-Authored-By` trailer, as the harness requires of each agent; the root rule names no model.

### S2-3 Design landed
- `d997f38a` on `wip-funnel`, D01–D14 and a citation in D16; 65 ids added, 50 removed. Store method `MarkCampaignUseOpened`; migration `0029_campaign_opened.sql`; `trail.AcceptedOpened`; six accepted names. Settled by the design agent: schema properties stay plain string and boolean (the existing schema uses no enums); `campaign` must be `camp_` plus 16 lowercase hex; an opened event with a zero envelope time is skipped like the other three; with `campaign` set, `opened` still requires the in-campaign condition, so a rejected member who opened is reachable only with `campaign_not` (as P13 states); known limit recorded that a merge on the previous release loses the merged candidate's first visits.

### S3a-3 campaigns publishes output schemas
- From: the S3a design agent. The sandbox's campaigns service publishes an `outputSchema` for every tool, so the generator types each descriptor's output itself; the brief's "other tools stay `unknown`" assumed candidates' no-schema case. The generated output members are all optional and the closed sets come out as plain strings.
- Options: A, generated types only; B, hand-written `outputs.ts` for `campaigns`, `campaign` and `add_members` under names that do not clash with the generated ones, the other thirteen keeping their generated output types; C, hand-written for three and `unknown` for the rest.
- Choice: B. The three a dashboard renders get exact types (every member present but `next`, readonly, string timestamps) with closed unions wherever campaigns' design closes the set: result kind, skip reason, channel, piece state and how. Names follow D08's Go names (`CampaignList`, `CampaignRead`, `MembersAdd` and their parts). The other thirteen keep the generated types, which are true if loose.
- Also: the hand-written `ProspectListFilters` gains `trend`, `trend_unknown` and `basis`, which candidates already accepts and the kit omitted; the type is re-minted in this change anyway and the kit should mirror the service. The dashboard does not use them.

### S3a-4 Kit design landed
- `aa67a89` on `main` in the spakit repository (spakit is its own git repository nested under `sites-root`, not a path of it). D2 requirements: 95 added, 10 retired; D1 prose. Hand-written types `CampaignList`, `CampaignRead`, `MembersAdd` and parts; the other thirteen campaigns tools keep generated output types. The candidates module also gains descriptors for seven tools added since its last capture (`parks`, `park`, `park_rules`, `edit_park_rules`, `walk`, `add_business`, `set_facts`), which the generator produces anyway.
- Not mirrored, left for a later change: `OrderField` lacks `trend`; `ProspectListOutput` lacks `by_basis` and `changes`. Neither affects this delivery.
- Build inputs for S3a: the `spakit/AGENTS.md` sentences the agent listed, the `package.json` `./campaigns` export, the `vite.config.ts` `campaigns` entry; generation of both modules from the sandbox once S1 and S2 are up.

### S1-4 Build landed
- `782daa55` (`campaigns/AGENTS.md`), `ad6e74a4` (Codex build, 26 files under `campaigns/`). Dispatch job `~/.local/state/dispatch/jobs/2026-10-29-1915-codex-campaigns-build`, exit 0. All five gates exit 0; gap empty (370 ids in design and tests); no issue filed.
- Sandbox exercise deferred until the candidates build lands, because `sandbox up` compiles every app from the worktree and candidates is mid-build there.

### S2-4 Build landed
- `72b0c321` (`candidates/AGENTS.md`), `67b12f81` (`design/README.md`, per S2-2), `ea1fac25` (Codex build, 51 files under `candidates/`). Dispatch job `~/.local/state/dispatch/jobs/2026-10-29-1920-codex-candidates-opened-build`, exit 0. Five gates exit 0; gap empty (1,542 ids); no issue filed.

### S3a-5 Kit build inputs landed
- `ae193c0` on spakit `main`: `package.json` export, `vite.config.ts` entry, `AGENTS.md` sentences. The sandbox endpoints are `http://<app>.wip-funnel.localhost:7400/mcp` (http, not https).

### Sandbox
- `sandbox up` at `ea1fac25` succeeded (orchestrator ran it, exporting the two secrets the user's bashrc carries, since the non-interactive shell lacked them). The sandbox exercise for S1 and S2 and the kit's generation run against it in parallel.

### Sandbox exercise S1+S2: passed
- At `ea1fac25`. Sixteen tools with `add_members` after `add_member`; four emitted and six accepted declarations; `add_members` answered `[added, added (no_email skip), member, unknown, unknown]` for `[A, C, A, B, bad, bad]` and all `member` on repeat; two link visits produced one `campaign.member.opened` in the trail with `at` the first visit, and candidates showed `opened` on the use and the page's `td.campaign-opened`; the in / not in / opened / any filters matched and a campaign reject moved the member from in to not-in; `campaign_not` without `campaign` refused; the pre-existing campaign `camp_9360b2b78c28c8b2` answers 30 members and 60 planned pieces as its counts say. Not driven: the hourly sweep and the backfill of pre-release visits (unit tests `TestRunIntegrationHourlySweep`, `TestSweepDoesNotRetellLiveFirstOpen`, `TestTwoSweepsAndVisitsShareOneMarker` cover them); the finish line checks the backfill on `us` an hour after deploy.

## S4 release
- Cut at `ea1fac25`: S1 and S2 are complete (assets, design, build, sandbox). S3a and S3b live in other repositories and ship after the services (document item 18).

### S4-1 `main` moved; ship as `release-80` **[review]**
- From: the release agent. `origin/main` is `16f837cc` with 27 commits since `release-78` (the `wip-accounts` work: accounts app, SSH hardening, fail2ban), tagged `release-79` by the user at 18:54 and already active on `us`. `wip-funnel` (`ea1fac25`) does not contain it, so landing is not a fast-forward.
- Options: rebase `wip-funnel` (rewrites 9 commits already cited by sha in this log); merge `origin/main` into `wip-funnel` (precedent: "Merge main into wip-accounts" exists on main); wait for the user.
- Choice: merge `origin/main` into `wip-funnel` with a merge commit, re-run the campaigns and candidates gates and a `sandbox up` with a light re-check (sixteen tools, six accepted names, one `add_members` round trip) on the merged tree, then land, tag `release-80` and deploy. P11 already said "the next after the latest release tag at cut time", so the number is `release-80`. The deploy lands on top of the accounts release; `previous` on `us` becomes `release-79`.

### S4-2 Released and deployed
- Merge `32badb32` ("Merge main into wip-funnel", no conflicts; the merge touched `accounts`, `opsctl`, `infra` and the root AGENTS.md only). Gates on the merged tree: campaigns and candidates five each exit 0; accounts builds; opsctl builds and tests. Sandbox re-check at the merge: 16 tools, six accepted names.
- `main` = `32badb32`; tag `release-80` (`554028ef`), pushed. `devctl deploy us release-80` 01:00:55Z–01:03:34Z, exit 0; all 21 apps `32badb3 release-80 active`; `current 32badb3, previous 16f837c`. Journals clean. Gateway: campaigns 16 tools with `add_members`; the one pre-existing campaign `camp_9360b2b78c28c8b2` unchanged (30 members, 50 planned pieces on page one, 0 delivered, 0 opened). Unknown token answers 302.
- Backfill on `us`: the only pre-existing campaign has 0 opened members, so the hourly sweep (first run about 02:03Z) has nothing to tell; nothing to verify beyond a clean journal.
- Note: `devctl space logs --since 10m` is rejected by journalctl; `--since -10m` works.

### S3a-6 Kit built and released
- Generated modules committed alone as `724af45` (the build run then had a clean tree). Codex build `4cf6069` (job `~/.local/state/dispatch/jobs/2026-10-29-1955-codex-spakit-build`, exit 0): gap empty, 202 tests, four gates exit 0. Release commit `4b6370dd`, tag `v0.5.0` (`bd6e378b`), pushed to `repos.us.ikigenba.dev/spakit.git`.
- Note: `npm ci` runs a `prepare` build that fails before `src/campaigns/index.ts` exists; `npm ci --ignore-scripts` is the workaround during such a build.

## S5 finish line

### S5-1 How the dashboard steps are driven **[review]**
- Unsettled: the finish line says the owner adds members "from spa-prospects" and opens a link "from a phone". No human is available, and the published dashboard authenticates by the browser session cookie, which an agent does not hold.
- Choice: the finish-line agent drives the same calls the dashboard makes, through the services' tools on `us` with the operator's token (`campaigns` list for the picker, `add_members` for the selection, `add_members` with one id for the card, `candidate`, the prospect-list filters), opens the link from this machine as an outside client (P3), and verifies the published dashboard separately: the served bundle is byte-identical to the built `dist/`, whose page-state tests prove the new states against the mockups. The clicks themselves are left to the human as a repeat, not a gate.
- Groomed list: the finish-line agent picks the most recently edited open prospect list on `us` that has members and is not excluded-only, and names it in the report. Engagements 1-3 is created with channels `mail` and `email` (P1). The members added and the link opened are real records on `us`, as the document's finish line asks.

### S5-2 Services-side finish line on `us`: passed
- Engagements 1-3 created as `camp_c5d51552bada7e0f` (channels mail and email, destination as the existing campaign's). Groomed list: `pl_89ebd1f377517254` "Manufacturing" (35 members; the more recent `junk` list skipped as a test list). Selection `add_members` of three: all `added`, each skipping `email` with `no_email`; card add of one more: `added`. Four members, one planned mail piece each; the repeat answered `member`. In-campaign list matched exactly the four; after rejecting `cand_f5e25615d9111deb` it matched three and the not-in list took the rejected one. Link of Schneider (`cand_966e3ff098d973f9`, token ending `atsiqm`) opened from this machine at 01:07:51Z; `engagement` opens 1; candidates shows `opened` 01:07:51Z on the use; `opened: "yes"` list shows Schneider alone, `"no"` the other two. Pre-existing campaign unchanged. Check list deleted. Journals clean; the hourly sweep had not run yet (due about 02:03Z; nothing to tell).
- Not exercised: the email channel (none of the four has an email), the `michaelgreenly.dev/c/` tracking page (the `/t/` route was opened directly), the dashboard clicks and the phone (S5-1).

### S3b-2 Dashboard built and published
- sites-root `c9b868b` (root AGENTS.md names campaigns); spa-prospects `42133da` (pin `v0.5.0`), `cee41f0` (Codex build, job `~/.local/state/dispatch/jobs/2026-10-29-2007-codex-spa-prospects-hand-picked`, exit 0: lint, 103 tests, build, `cmp app.css` all exit 0), `042288c` (toolchain line names `v0.5.0`; orchestrator's one-line edit). Brief at `~/Documents/spa-prospects-hand-picked-brief.md`. Decided in the brief: the picker reads `campaigns` with `limit: 500`; a rejected card entry reads "Added …" then delivered and opened when present, then the rejected tag, date and reason.
- Pushed `main` of both repositories. `sites.publish` answered commit `cee41f06…`, published 01:18:31Z. The served `index.html` and bundle `assets/index-D0I-AyWZ.js` are byte-identical to the local `dist/`.

## Completion
- Every step delivered: S1, S2 (release-80 on `us`), S3a (spakit `v0.5.0`), S3b (dashboard published at `cee41f0`), S4, S5 (services side; the clicks and the phone left to the human per S5-1).
- Stopped: every task id in the session's task directory was sent a stop; all had already exited. No dispatch unit is running; the four dispatch jobs of this delivery have exited. The sandbox for `wip-funnel` is left running at port 7400 (not started by this operation; it was up at preflight).
- Not delivered, by the document: nothing. Left to the human as a repeat: the dashboard clicks and the phone open; the hourly sweep's first run on `us` (about 02:03Z) has nothing to tell.
