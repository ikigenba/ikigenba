# ikigenba-campaigns decisions log

Document: /home/mgreenly/Documents/ikigenba-campaigns.md
Branch: wip-funnel (worktree /mnt/projects/ikigenba/wip-funnel)
Started: 2026-10-20
Finish line: deployed to `us` and exercised (document's Finish line section).

Marked decisions (`[!]`) are the ones the human should look at first.

## Sequence (derived; the document has none)

1. `campaigns`, new app: assets, design, build inputs, build, sandbox.
2. `candidates` change: campaign history per business, candidate tool and page, cohort filter "not used in a campaign in the last N days". Design depends on campaigns' event names; build runs alongside campaigns' build.
3. Tracking path: campaign tokens recognized on the beacon → webhook → script path (or its replacement). Depends on campaigns' token and link shape.
4. Finish line: land on `main`, bump and tag, deploy to `us`, exercise.

## Decisions

### D1. Merged candidates (preflight; document open item)
Options: campaign follows the merge pointer; campaign keeps the ID it was given.
Choice: the campaign keeps the candidate ID it was given. `candidates` follows the merge pointer when it consumes a campaign event, so history lands on the survivor. Reason: the campaign is a snapshot; resolution belongs to candidates.
Landed: (pending)

### D2. Existing contact tokens on the tracking path (preflight; document open item)
Choice: they keep working. The path tries a campaign token first and falls back to the existing contact resolution.
Landed: (pending)

### D3. Event names and payloads (preflight; document silent)
Choice: the campaigns design names them in house style; payloads carry campaign ID, candidate ID, channel, piece ID and time.
Landed: (pending)

### D4. Campaign reject vs cohort rejects (preflight; ambiguity)
Choice: a campaign reject marks the member rejected inside the campaign; its planned pieces cannot be delivered and bulk delivery skips them. Cohort rejects and exclusions are candidates concepts applied when the cohort list is asked for.
Landed: (pending)

### D5. Unknown token (preflight; document: "lands somewhere sensible")
Choice: visitor lands on a site-level default destination; no visit is recorded.
Landed: (pending)

### D6. Finish-line physical steps (preflight)
Choice: deploy to `us`, create the campaign from the owner's real cohort, prove visits with mobile-like and mail-client-like requests from a shell. The phone scan and email-client open stay with the owner after delivery.

### D7. Tracking page repo (preflight)
Choice: if `~/projects/michaelgreenly-dev` must change, commit there on its current branch and do not publish; the report says so.

### D8. Owner-approved test addresses (preflight; user instruction)
`mgreenly+fake00@gmail.com` through `mgreenly+fake99@gmail.com` are the only addresses any test send may ever go to. This version sends nothing; `fake00` is used only as a fake candidate's email so an email piece exists.

### D9. Models and agents (preflight; defaults)
Stories and design on Opus; discovery and summaries on Sonnet; `build-spec` dispatched to the `sol` Codex agent.

### D10. [!] Tracking path route (step 3; document: "extend or replace is the delivering agent's")
Findings: today the page `michaelgreenly.dev/c/?t=<token>` beacons the bare token to `/t`, which a hand-maintained nginx block on the host proxies to the `mg-dev-track` webhook with the secret injected, then the page redirects to `/`. `webhooks` keeps no user agent, referrer or remote address, bodies live 2 days, and the resolver script (token → CRM contact) is not in any repo here. Contact tokens are 6-char Crockford base32.
Options: (a) extend the beacon chain with a script that calls campaigns (loses UA/referrer/address, async, needs host nginx edit and an owner publish); (b) campaigns serves a public redirect itself; (c) host nginx proxies `/c/` to campaigns (hand-maintained config, breaks contact tokens).
Choice: (b) with the page as the front door, so the printed link stays on michaelgenly.dev as the document settles. `campaigns` exposes a guest route `GET /t/<token>` (manifest `guests = true`, precedent `webhooks` `/in/` and `sites`) that records the visit synchronously from its own request (user agent, referrer from a `r` query parameter the page passes from `document.referrer`, else the Referer header; address from `X-Real-IP`) and answers 302 to the campaign's destination. The page `c/index.html` dispatches by token shape: a campaign token (26 lowercase base32 chars, 128 bits) is forwarded with `location.replace` to the campaigns route; anything else takes today's beacon path unchanged. Campaign tokens are therefore tried first by shape and contact tokens keep working (D2).
Rejected: (a) for weak data and more moving parts; (c) for touching hand-maintained host config.
Consequence: `michaelgreenly-dev` must change (one file, `public/c/index.html`); committed there, not published (D7). The webhook, script and CRM path is untouched.
Landed: michaelgreenly-dev commit 6a77f39 on its `main`, not pushed. Forwards `^[a-z2-7]{26}$` tokens to `https://campaigns.us.ikigenba.dev/t/<token>[?r=<referrer>]`; the host is per-app subdomain per opsctl D06 and is hard-coded to `us`. Publish only after campaigns is live on `us`.

### D11. [!] Unknown token destination (step 1; document: "somewhere sensible")
Choice: a service setting `CAMPAIGNS_DEFAULT_DESTINATION`, default `https://michaelgreenly.dev/`, set in the manifest as other apps' settings are. Unknown tokens 302 there with the same status and headers as a known one; nothing is recorded. Marked: picks a default.

### D12. Token shape (step 1)
Choice: 128 random bits, lowercase Crockford-free base32 (RFC 4648 alphabet, no padding), 26 chars, minted when a piece is made; never reused. Reason: QR-friendly, case-insensitive-safe, distinguishable from 6-char contact tokens by length alone.

### D28 landed: appkit design commit 3904005f (`appkit/candidates`: `Members`, `Candidate`, `Business`, `Member{Excluded}`, `ErrNotFound/ErrUnavailable/ErrStopping`, `*Refusal`, `*HTTPError`); target release appkit/v0.29.0. Build dispatched to Codex sol, job /home/mgreenly/.local/state/dispatch/jobs/2026-10-20-1228-codex-appkit-candidates-client.

### D13. [!] How campaigns calls candidates (step 1; precedent question)
Findings: every sibling-to-sibling call goes through an appkit client over the services-file socket (`appkit/scrapes`, `appkit/prompts` via `mcp.Client`, `appkit/artifacts`). appkit has no candidates client.
Options: (a) a private `mcp.Client` wrapper inside campaigns; (b) a new `appkit/candidates` client, designed, built and released as appkit v0.29.0 before campaigns builds.
Choice: (b), matching precedent (`appkit/prompts` is the model). Adds a library step (step 0) that campaigns' build depends on; its design and build overlap with campaigns' assets and design, so the serial cost is only the gap between appkit's release and campaigns' design finishing, estimated under an hour. Rejected (a) as a quiet local variant of a suite pattern.
Landed: (pending)

### D14. Sequence revision (after discovery)
0. `appkit` candidates client (new): design, build, release `appkit/v0.29.0`. Campaigns' build depends on it.
1. `campaigns` as before; its go.mod requires appkit v0.29.0.
2. `candidates` as before. If step 0's design finds candidates' `cohort`/`candidate` tools lack what the merge list needs (names, address, people and roles, phone, email) or do not already leave out standing rejects and exclusions, that gap joins step 2 and campaigns reads the addition.
3. Tracking page: one-file change in `~/projects/michaelgreenly-dev` (D10).
4. Finish line as before.
No registration edits are needed for a new app (devctl, sandbox, opsctl, home, mcp, auth all discover by manifest). Root `AGENTS.md` gains a sub-project line; `design/` gains mocks and a README paragraph.

### D15. Event names (step 1; D3 made concrete)
Choice: `campaign.member.added`, `campaign.member.rejected`, `campaign.piece.delivered`, following `webhook.<slug>.received` / `cron.<slug>.fired` three-word form. Attributes on every emit: `campaign`, `candidate`, plus `cohort` (may be empty) on added; `reason` on rejected; `piece`, `channel`, `how` on delivered. Exact keys are the campaigns design's to finalize; candidates subscribes by exact name.

### D16. Merge list data (step 1; ambiguity)
Choice: campaigns stores only the candidate ID per member and reads business data from candidates when it produces the merge list, so the list is current. At add time it reads the same data once to decide which channel pieces to make (no email → no email piece; no postal address → no mail piece) and reports that in the add result.

### D17. Excluded businesses in a cohort read (step 0; child question)
Finding: candidates' `cohort` tool always leaves standing rejects out of `members` but includes excluded businesses (marked `excluded: true`) when the cohort's own `show_excluded` filter is on. Members are not paged: the cohort's members are its first `size` (1–100) matches in cohort order, so "every current member" means that set.
Options: (a) client returns `Excluded` and campaigns drops them on add; (b) client drops them; (c) change candidates.
Choice: (a). The flag is part of candidates' published answer; the rule belongs to campaigns. No candidates change.

### D18. Candidates client error style (step 0; child question)
Choice: D24-style sentinels for the words candidates' read tools answer (`ErrNotFound`, `ErrUnavailable`, `ErrStopping`); other refusals as `*Refusal{Text}`, plus `*HTTPError` and wrapped RPC errors as D27. Campaigns refuses an add by unknown ID on `ErrNotFound`.
Also noted for campaigns' design: each cohort member carries the full business record (name, names, street, city, state, zip, county, phone, email, people[{name, role}]), one phone and one email each; a merged candidate answers `status: merged` with `merged_into` and the client does not follow it; every call needs a caller in its context.

### D19. Assets-step choices (step 1; assets agent, accepted)
Landed: commit 816b4825 (campaigns/assets, campaigns/share/icon.svg, design mocks, design/README.md paragraph, icons). Icon: Tabler `speakerphone`. theme.css unchanged.
Accepted: campaign ids `camp_` + 16 hex; every signed-in user sees every campaign (as candidates); members listed in added order, ties by candidate id; delivery method stored `hand`/`system`, shown "by hand"/"by the system"; business names read live from candidates with a muted "unknown" when it does not answer; links to candidate, cohort and artifact pages via `*Page` fields empty when the sibling is absent; templates do not name tools; pages never show address, phone, email, token or link (the merge list carries them); material shows label and path only.

### D20. [!] Artifact id for a material reference (step 1; child question)
Finding: `campaign.html` links material to the artifact page `/art_<id>`, but `appkit/artifacts.Head` answers no id (D22) and only artifacts' MCP `show` does.
Options: (a) add `Show(ctx, path) (Metadata, error)` to `appkit/artifacts` in v0.29.0; (b) private MCP wrapper in campaigns; (c) change the template to link by path to the bytes; (d) no check, no id.
Choice: (a), by D13's precedent. Serial cost: a second appkit design-and-build (D22 addition) after the running appkit build lands, before v0.29.0 is tagged; the campaigns design and build inputs proceed meanwhile, so the added wait is the Show build only (est. 30–60 min). Campaigns checks the path on `add_material`, stores the id, refuses `not_found`/`unavailable`.

### D21. Channels fixed at creation (step 1; child question)
Choice: `edit` cannot change channels; a different channel set is a new campaign. Rejected: adding channels making pieces for existing members.

### D22. [!] Campaigns design choices (step 1; design agent, accepted)
Mail piece needs non-empty Street, City, State and Zip; email piece needs Email. Pieces `piece_` + 16 hex; a member is (campaign, candidate). Link = `CAMPAIGNS_LINK_PREFIX` (default `https://michaelgreenly.dev/c/?t=`) + token; `CAMPAIGNS_DEFAULT_DESTINATION` default `https://michaelgreenly.dev/` (marked: configurable defaults). Delete is a soft delete, refused `invalid` once any piece is delivered, idempotent; a deleted campaign's tokens act as unknown. GET and HEAD on `/t/<token>` record a visit, tokens matched case-insensitively, any other method or non-token path answers as unknown. A token records visits in every piece state and for rejected members. Merge list "planned" scope omits rejected members' pieces; "all" includes them with a `rejected` flag. Repeated reject/drop/deliver/add change nothing and emit nothing. Delivering a dropped piece or a rejected member's piece, or dropping a delivered piece, is refused `invalid`. `engagement` for a piece also pages its visits newest first.

### D23. artifacts Show error form (step 0b; child question)
Finding: artifacts' `show` refuses with bare copy sentences, no code word, so `Show` cannot map `not_found`.
Options: (1) `Show` answers `*Refusal{Text}` only, D27 style; (2) artifacts gains a `not_found` word first (an artifacts release ahead of appkit); (3) artifacts adds an id header to HEAD.
Choice: (1). Campaigns' `add_material` calls `Head` first for a precise `ErrBadPath`/`ErrNotFound`, then `Show` for the id; a Show refusal or transport error after Head passed is `unavailable`. Rejected (2) and (3) for putting an artifacts release ahead of appkit.

### D24. [!] Release appkit v0.29.0 with campaigns assets already on the branch (step 0; skill rule conflict)
Conflict: the skill says a release is cut only where every started step has assets and build landed, and campaigns' assets (816b4825) precede the appkit commits on the branch; but campaigns' build cannot start until appkit v0.29.0 is on the proxy.
Options: (a) land and tag now; (b) cherry-pick the appkit commits onto main (diverges main from the branch); (c) wait (deadlock).
Choice: (a). The campaigns assets are inert on main: no manifest and no `cmd/campaigns`, so no tool discovers or builds the app. Marked as a departure from the skill's release rule.
Landed: `git fetch . wip-funnel:main` → main at 4acadc05; tag `appkit/v0.29.0` at 4acadc05; `main` and the tag pushed to origin.

### D25. Campaigns design choices (step 1; design agent, accepted)
Landed: commit 10b03854, D01–D10 under `campaigns/specs/design/`, 315 ids. Tools: `campaigns`, `campaign`, `merge_list`, `engagement`, `create_campaign`, `edit_campaign`, `add_cohort`, `add_member`, `reject`, `drop`, `deliver`, `deliver_channel`, `add_material`, `delete_campaign`, `remove_material`. Events as D15 with keys: added {campaign, candidate, cohort}; rejected {campaign, candidate, reason}; delivered {campaign, candidate, piece, channel, how}. Telemetry `campaign.visited`. Settings `CAMPAIGNS_DEFAULT_DESTINATION`, `CAMPAIGNS_LINK_PREFIX`.
Accepted extras: repeated `reject` keeps the first reason; a rejected member's planned piece can be dropped; `deliver_channel`/`merge_list` refuse an unused channel `invalid`; re-adding a material path replaces label and id but keeps position and original added time/user; material and `deliver_channel`'s answer come whole, not paged (departure from `shape/` listing, recorded in D04/D07/D08); `/t/` has no identity middleware; pages behind `identity.Optional`.

### D26. Campaigns build inputs (step 1; scaffolding agent, accepted)
Landed: commit 1de9eda4 (campaigns AGENTS.md, Makefile, .golangci.yml identical to candidates', go.mod on appkit v0.29.0, root AGENTS.md line). AGENTS.md prose one line per paragraph (user's Markdown rule) where candidates' is hard-wrapped; a database failure may also be provoked by closing the handle; the exec'ing test calls only `create_campaign` and `campaigns`; the sending hard rule and fake00–fake99 list are stated in AGENTS.md (D8).

### D27. Candidates design choices (step 2; design agent, accepted)
Landed: assets 64654036 (candidate.html `.Campaigns` rows; cohort.html `MinCampaignAgeDays`; mocks), design 2b20b9bf (D01, D03, D04, D06–D12, D14; migration `0016_campaign_uses.sql`, table `campaign_uses`, filter `min_campaign_age_days`).
Filter: passes when never in a campaign or every campaign use is at least N whole UTC days old; "used" = added, a rejection still counts; 0 keeps everyone, negative invalid. Writes follow `merged_into` to the survivor (D1); a merge combines history onto the survivor. Rejection kept on the membership row, first wins (D4). Tool answer and page carry no campaign name and no campaign page URL in the tool answer. Delivery handling: empty ids, unknown candidate or zero time skipped; store failure fails the delivery so the bus retries.
[!] Campaign events emitted while the previous release runs (rollback window) are lost; no backfill. Accepted: the only consumer is history display and a filter; the campaign itself remains the record.
Incident: a sub-agent ran `rm /tmp/scratch.*` against the rules; other sessions' scratch files may be gone. Nothing of this delivery was lost.

### Campaigns sandbox evidence (step 1)
`sandbox up` on the worktree; campaigns at http://campaigns.wip-funnel.localhost:7400, unit active, home grid lists it, gateway describes its 15 tools. D10 table: all rows passed (see the sandbox agent's table in the delivery report). Visits: iPhone UA no referrer, Thunderbird/Outlook UA with `r=`, HEAD, capitalised token, all recorded and 302 to the destination; unknown token, wrong methods, deleted campaign: identical 302 to the default, nothing recorded; forged `X-Real-IP` ignored behind the sandbox nginx. Note: `sandbox up` needs `ANTHROPIC_API_KEY` exported (prompts); agents read it from the shell profile.

### D28. Candidates sandbox data (step 2; child question)
Finding: the sandbox's candidates database is empty; the real scrape runs hold real companies' emails.
Options: (1) D11's stand-in scrapes with five fake carriers; (2) `rebuild` on real runs; (3) post events by hand.
Choice: (1), as D11 designs it; it also proves the merged-candidate row (D1). Rejected (2) to keep real addresses out of a check (D8 spirit) and (3) because it proves only candidates' half.

### D29. Finish-line procedure (step 4; discovery)
Release: annotated tag `release-52` on `main` (message `release-52: campaigns`), no version file to edit, no per-app tags for apps. Deploy: `devctl deploy us release-52` builds from the tag, copies, and runs `opsctl activate` with a rolling restart; a new app's env, units, data dir, nginx route and wildcard DNS/TLS come automatically; candidates' migration 0016 runs at start; events re-reads declarations within ~60 s. Rollback: `devctl rollback us` (one level). Before: `us` at release-51 on every app, all active, WAL (checked 2026-10-20; AWS SSO session live). Prerequisite release-42+ for candidates holds.
Push of `main` and `release-52` to origin is part of the finish line the invocation authorizes.

### Candidates sandbox evidence (step 2)
Stand-in scrapes with five fake carriers; `rebuild` made 5 candidates (one merged into a survivor). V2–V9 passed; V1 partial (no pre-upgrade baseline in an empty sandbox); the "unknown or empty-id event skipped" row rests on tagged tests. Bus: events delivered to candidates in 2–5 ms, subscriber ok, lag 0. Merged carrier's use landed on the survivor (D1). Filter at 30 left the campaigned carriers out, at 0 kept all, negative refused at the schema. Candidate page and cohort page words seen as the templates carry them. Cleanup done; the sandbox keeps the five fake candidates and the throwaway campaigns (one has a delivery).

### D30. [!] What the `us` exercise writes (step 4)
Finding: on `us`, marking a piece delivered or opening its link writes a permanent fact against a real business (delivered pieces never change, a delivered campaign can never be deleted, candidates' filter then treats the business as used), and nothing is actually mailed by this delivery.
Choice: on `us`, the real cohort's campaign is created, its members added and both merge lists produced with their links, but no piece of a real member is marked delivered and no real piece's link is opened; those acts are the owner's, since only they know when a letter went out. The delivered mark, the two visit styles, the candidate page and the filter are proven on `us` against the fake candidate (`mgreenly+fake00@gmail.com`, D8) in its own campaign when one can be made without hand-editing production data; if it cannot, they are proven on the sandbox evidence above and the `us` rows are reported as left to the owner. The tracking page on michaelgreenly.dev is unpublished (D7), so links are proven on `us` against `campaigns.us.ikigenba.dev/t/<token>` directly.
Landed: `main` at 4603cb1d, annotated tag `release-52` at 4603cb1d, both pushed to origin.

### Finish line evidence (step 4)
`devctl deploy us release-52`: rc 0, 140 s (19:24:18–19:26:38 UTC); all 19 apps `4603cb1 release-52 active`, WAL where databased; one warning: `ikigenba-apps.slice` per-app memory_max sums to 4160M against a 2048M slice MemoryMax (pre-existing shape, campaigns adds 128M). Home grid shows campaigns; gateway `services` lists it. Guest on campaigns → 302 sign-in; unknown token → 302 `https://michaelgreenly.dev/`, no-store, empty body.
Real cohort: "Trucking and construction, up to $10M, 90 minutes" (`coh_937742dc015df7af`, most recently edited). Campaign `camp_9360b2b78c28c8b2`: 30 added, 0 present, 0 excluded; 30 mail and 30 email pieces, all planned, 0 opens; both merge lists 30 rows, every link `https://michaelgreenly.dev/c/?t=` + 26 chars, unique. Candidate `cand_022cc750acf31ce8` answer and page show the campaign, cohort, added time, "nothing delivered". A throwaway cohort with the same filters plus `min_campaign_age_days` 30 left all 30 campaigned members out; deleted after. Events catalog: `campaign.member.added` 30, candidates accepting.
Left to the owner (D30): no candidate with `mgreenly+fake00@gmail.com` exists on `us` and candidates are made only by `rebuild` from scrape rows, so the delivered mark, the phone and email-client opens and `engagement` on `us` were not run; they are proven in the sandbox. Publishing michaelgreenly-dev 6a77f39: the owner asked for the push after delivery; pushed to origin 2026-10-20 (789c2f4..6a77f39).
Note: the finish-line agent printed two full tokens of one real member's pieces into its own transcript; nothing opened them.

## Step status

| Step | Assets | Design | Build inputs | Build | Sandbox | Landed |
|---|---|---|---|---|---|---|
| appkit candidates client | n/a | 3904005f | n/a | 10af1d5a (gates pass) | n/a | main 4acadc05, appkit/v0.29.0 |
| appkit artifacts Show | n/a | c48ad537 | n/a | 4acadc05 (gates pass) | n/a | main 4acadc05, appkit/v0.29.0 |
| campaigns | 816b4825 | 10b03854 | 1de9eda4 | 18bfdeb5 (gates pass, 315/315) | passed: every D10 row | main 4603cb1d |
| candidates | 64654036 | 2b20b9bf | 0c805d83 | 4603cb1d (gates pass) | passed V2–V9, V1 partial | main 4603cb1d |
| tracking path | n/a | D10 | n/a | michaelgreenly-dev 6a77f39 | route proven on sandbox and us | pushed to origin on the owner's instruction |
| finish line | n/a | n/a | n/a | n/a | us exercised (fake-candidate rows left to owner) | main 4603cb1d, release-52 deployed to us |
