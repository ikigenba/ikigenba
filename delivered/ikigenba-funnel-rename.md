# funnel rename

This document describes the rename and restructure of the funnel services to the stage names agreed in `/mnt/projects/biz/docs/funnel.md` (Stages and Change of direction, 2026-10-16). It is step 3 of the plan recorded there: everything built since then was built under the old names, and this pass brings the code, its documents and the data on `us` into line, in one pass, with the site running and nothing lost. It touches `candidates`, `campaigns`, `scrapes` and whatever sits between them. Agreed with the owner on 2026-10-20. The design of the code is up to the delivering agent; this document records what was decided and why. `ikigenba-funnel-rename-decisions.md` will be the delivery log.

## Why

There is one domain language, shared by the code, the documents and the agents, and a name is right when it makes sense to someone who has never seen the code. Today an agent reading the tools finds cohorts, assessments, a rebuild and a resolution, while the funnel says prospect lists, judgments, ingest. Each delivery since the names changed has added more on the old vocabulary, and campaigns just added a whole service that says cohort. The pass gets more expensive every release it waits, and the prospects dashboard and the booking service would both be built on whichever names exist when they start.

## Decisions

### The names

1. **The stage names are the names, everywhere a name appears.** A verb for the work and a noun for the data it produces, as `funnel.md` records them: scrape and scrapes, ingest and candidates, enrich and enrichments, judge and judgments, prospect and prospects. The noun names the data in tables, tools and their answers, pages, events, the services' own documents and the specs. The cost of renaming is not a consideration, and "the code already says so" is not a reason.
2. **The old words go.** Cohort, assessment, resolve and resolution, rebuild, qualify, scoring and score, shortlist, and collect in the sense of scraping. After the pass none of them is answered by any tool, shown on any page, carried by any event or used in any service's documents, except in delivery logs, which are history. Where one of them is a plain English word in some other sense, it stays.
3. **Candidate, prospect, lead, customer** are the names a business carries as it moves through the funnel. A business in a prospect list is a prospect. A business in a campaign is still a prospect until it responds.

### Prospect lists

4. **A cohort becomes a prospect list.** The saved search the owner grooms, with its filters, sort order, size and standing rejects, is a prospect list, and its members are prospects. Everything `cohorts.md` describes still holds; only the name changes. The tools are named after it: list the prospect lists, open one with its members and rejects, create, edit and delete one, and reject and un-reject a prospect, with reject and un-reject keeping the names they have.
5. **Prospect lists get a new kind of id,** one that says what it is, and the existing lists on `us` are given new ids. Candidate ids never change, which is the hard rule campaigns and tracking links rest on, and nothing here touches them.
6. **Campaigns speak the same name.** A campaign's members are added from a prospect list, each recorded with which list it came from, and the real campaign on `us` that points at a cohort today points at that same list under its new id afterwards. Nothing about the campaign's members, pieces, links or visits changes.
7. **Excluding a business from every list** keeps its name, exclude and include.

### Ingest and judge

8. **Resolution is ingest.** The work that turns a scrape run's rows into candidates, deciding which business each row describes, is ingest, in the tools, the passes and the specs.
9. **Rebuild becomes ingest started by hand.** The tool that runs ingest by hand takes a scraper and ingests its current run, or takes nothing and ingests every scraper's current run. Over everything it does what rebuild does today: every current run ingested, every derived enrichment recomputed, and every candidate judged, since a rule change is the reason to run it. Over one scraper it is the same stage the automatic ingest runs, and the chain follows as `funnel.md` says it runs. The word rebuild goes.
10. **Judge can be started by hand.** A tool starts a judge pass over every active candidate, the same pass the daily schedule starts. The stages promised this and nothing offers it today.
11. **Scoring is judging.** The two judgments, how sure we are the candidate is a real business operating today and the revenue guess with how much we trust it, are judgments; the pass that forms them is a judge pass; the spec that describes the rules is about judging.

### Enrichments and judgments

12. **Assessments are judgments.** Wherever a candidate's assessment is stored, answered or shown, it is its judgments.
13. **The candidate's answer separates what enrich produced from what judge produced.** Today the brief's text and other facts are answered inside the assessment beside the judgments. The answer, and the candidate page, instead give the enrichments, each fact with where it came from, and the judgments, each with its evidence, as two things. What a prospect list shows about each member is unchanged.
14. **An enrichment run over a prospect list or one candidate is named for that,** not for cohorts.

### Scrapes

15. **A row is scraped, not collected.** The time a row was taken from its source, and the service's description of itself, say scrape. The rest of `scrapes` already speaks the stage names and does not change.

### Documents in the repo

16. **The services' own documents and specs say the new names,** including the design index, each service's description on the home grid and in the gateway, and every tool's description. A spec named for an old word is renamed. The record of why a thing was built the way it was is kept; only the words change.

### Data on `us`

17. **Nothing is lost and the site stays up.** Every scrape run, candidate, link, enrichment, judgment, prospect list with its rejects, exclusion, owner's ruling, pass record, campaign, member, piece and visit on `us` is there after the pass as it was before, under the new names. The owner's six lists open with the same members in the same order. The real campaign shows its list. Scheduled scrapes, the event chain and the daily judge keep running through the change.

## Prerequisites

- `candidates`, `campaigns` and `scrapes` on `us` at release-52, which is where they are.
- No dashboard built on `candidates` or `campaigns` tools, which is the case; the only published dashboard is the dummy proof of concept.

## Finish line

On `us`, after the release, every tool the gateway lists for `candidates`, `campaigns` and `scrapes` speaks the stage names and no tool, answer, page or description says cohort, assessment, rebuild, resolve or collect. The owner's six prospect lists open with the same members as before the release, under new ids. The real campaign points at its prospect list and its thirty members, sixty pieces and links are unchanged. The `candidate` tool answers enrichments and judgments as two things. Ingest and judge each run by hand over everything and finish. The next scheduled scrape finishes and its ingest, enrich and judge follow on their own. Candidate counts, scrape runs and enrichment counts match the numbers taken before the release.

## After the release, in the business folder

Not the delivering agent's work. Once the release is on `us`, a business session rewrites `cohorts.md` as `prospects.md` in the new names and drops its warning note, marks `vertical.md` history, updates the stage table and removes the "until step 3 lands" paragraph in `funnel.md`, and adds a note to the `~/Documents` candidates designs that the specs in the repo are the live description.

## Deferred

- The prospects dashboard and the web kit's generated types for `candidates`, which are built after this pass on the new names.
- Automatic email sending, booking and anything else new. This pass adds no capability beyond the two hand-started tools in decisions 9 and 10.
- Any change to what a judgment or an enrichment contains.

## Rejected

- Keeping `coh_` ids on the existing lists and using a new prefix only for new ones. It leaves the old name in the data forever for the sake of six rows and one campaign.
- A bare `lists` family of tools. It collides with the merge list in campaigns and says nothing to an agent reading the tool names.
- Renaming pass to run, or run to pass. A candidates pass is a sweep over the corpus; a scrapes run is one scraper's output, kept. They are different things and both names are fine.
- Doing the rename service by service across several releases. Campaigns and candidates speak to each other by these names, and a half-renamed funnel is worse for an agent than either whole state.

## Still open

- Nothing from the owner. What the new id prefix is, how the change is staged so the site stays running, and how the expand-then-contract rule is honoured for tables, the client between campaigns and candidates, and any persisted payload are the delivering agent's to settle.
