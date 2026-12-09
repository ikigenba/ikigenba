# campaigns

This document describes a new ikigenba service, `campaigns`, and one small change to `candidates` that goes with it. It is the funnel's stage 8, compose, and the tracking half of stage 9, send (`/mnt/projects/biz/docs/funnel.md`, Stages). Agreed with the owner on 2026-10-20. The design of the code is up to the delivering agent; this document records what was decided and why. `ikigenba-campaigns-decisions.md` will be the delivery log.

The domain language is `funnel.md`. The code still says `cohorts` where the funnel says prospect list, and this change is built under the old names like the ones before it; the rename pass brings it into line with everything else. This document says cohort when it means the thing the code offers today.

## Why

A groomed cohort is a live search and never freezes. Something has to be the permanent record of who we contacted, with what, when and by which channel, and of whether they looked. That record is a campaign. It is also where the tracking links come from: every piece we send carries its own link, and every visit to that link is kept against the business it was sent to, so the owner can see per business whether anything we sent was ever opened.

The campaign is its own service with its own database. It outlives the candidates stage, it talks to artifacts, webhooks and later gmail and the CRM, and `candidates` is already the largest service. `candidates` learns of campaigns only through events, so the card can show a business's campaign history and the prospects filter promised in `cohorts.md` can be built.

## Decisions

### The campaign

1. **A campaign is a named thing the owner creates.** It has a name, a freeform description the owner writes and edits, the channels it uses (mail, email or both), the destination its links forward a visitor to, and who created it and when. The description is where the owner says what the campaign is, what was sent and when it was wound down.
2. **A campaign has no status.** Everything that matters is on its pieces. A campaign that has delivered nothing can be deleted; one that has delivered anything is kept forever.

### Members

3. **A member is a business, identified by its candidate ID,** which `candidates` promises never to change. A business is in a campaign once. In the funnel's words it is a prospect until it responds.
4. **Members are added two ways.** From a cohort: every current member of that cohort at that moment, standing rejects and excluded businesses already left out, each recorded with which cohort it came from and when. Adding the same cohort again later adds only businesses not already in the campaign. Or one at a time, by candidate ID, recorded the same way without a cohort. The owner does not have to open the cohort first; the campaign asks `candidates` for the list.
5. **Reject means nothing further, ever.** A rejected member gets nothing more from this campaign: planned pieces are not delivered and no new ones are made. Pieces already delivered stay delivered, and their links keep working and keep recording visits. The rejection records who, when and why, and is not undone; to reach the business again, put it in a later campaign.

### Pieces

6. **A piece is one thing sent to one member by one channel.** When a member is added, the campaign makes one piece per channel the campaign uses. A member with no email address gets no email piece, and the campaign says so when the member is added. A member with no postal address gets no mail piece, the same way.
7. **A piece is planned, delivered or dropped.** Planned is where it starts. Delivered records when, by whom and how: by hand, or by the system once it sends. Dropped is a planned piece the owner chose not to send without rejecting the member. A delivered piece never changes again.
8. **Delivery is marked by hand in this version, for both channels.** The owner can mark one piece delivered, or every planned piece of one channel in the campaign at once, since a batch of letters goes to the post office together. The system sends nothing in this version; the owner sends the email themselves and marks the piece, exactly as with a letter. When the system takes over email, the records do not change, only who marks the piece.

### Material

9. **The campaign records its material as references to artifacts.** The letter template, the email template and anything else the owner wants kept with the campaign live in the artifacts service; the campaign holds the reference and a label for each. Removing a reference does not delete the artifact. The campaign renders nothing.
10. **The campaign produces a merge list.** For one channel, it answers one row per piece with what a template needs: the business's name and other names, address, people and their roles, phone, email, and the piece's link. The owner chooses whether the list covers planned pieces only or every piece. Combining the list with a template, and making a QR code image from a link, is a later problem and not this service's.

### Links and visits

11. **One token per piece,** minted when the piece is made. A token is random, never reused and not derivable from the campaign or the business. The link is the one the site already serves, the tracking page on michaelgreenly.dev with the token, so a letter's QR code and an email's link are the same kind of thing and resolve the same way.
12. **A visitor who opens a link is recorded and then lands on the campaign's destination.** The destination is set per campaign and can be changed. A link whose token names nothing still lands the visitor somewhere sensible and reveals nothing.
13. **Every visit is kept.** The piece, when, and what the request shows: user agent, referrer and remote address. Nothing is deduplicated or discarded; a scanner's pre-fetch and a real visit are both kept, so they can be told apart later if it matters.
14. **Engagement is read off the visits.** Per piece and per member: whether any link was opened, how many times, first and last. Per campaign: how many members have opened anything. The `campaigns` service answers these through its tools; the CRM, when it exists, reads from here.
15. **The existing tracking plumbing is reused where it fits.** Today the tracking page fires a beacon, a webhook accepts it and a script resolves the token to a contact. Campaign tokens must be recognized along that path or a replacement of it; the delivering agent decides which, and nothing in use may stop working. The site's source is `~/projects/michaelgreenly-dev`, a repo of its own served by `sites`; if the page or the site must change, the delivery says so and the owner publishes it.

### What candidates learns

16. **`campaigns` emits events** when a member is added, rejected, or has a piece delivered, as every service emits its events.
17. **`candidates` records campaign use on the business.** From those events, each business keeps which campaigns it was put in and when, and when something was last delivered to it. The `candidate` tool and the candidate page show it as the history `cohorts.md` described.
18. **The cohort filter "not used in a campaign in the last so many days"** is added to `candidates`, as `cohorts.md` promised once campaigns existed. Used means added to a campaign. Like every filter on a fact that can be unknown, a business never in a campaign is included.

### Sending, and the hard rule

19. **This version sends no email and no mail.** Automated email is a later change on the same records.
20. **Hard rule, for this version and every later one.** `campaigns`, `candidates` and anything built on them may send an email only when a human has explicitly approved that specific send, in production. That approval is never given, and never assumed, in a sandbox, a smoke test, a check script or any development work; there is no flag, setting or environment that lets it happen there. If sending ever needs testing, the only addresses a test message may go to are a short list of addresses we own, agreed with the owner first. The gmail connector's own rules are unchanged; it sends real mail, which is its job. The rule is on the callers.

### Tools and pages

21. **Every action exists first as a tool,** reached by agents through the MCP gateway and later by the dashboard, which uses the tools and nothing else (`dashboards.md`). The actions are the ones above: create, edit and delete a campaign; list campaigns and open one with its members, pieces, material and engagement; add members from a cohort or one at a time; reject a member; drop a piece; mark pieces delivered, one or a channel at a time; add and remove material; produce the merge list; and read engagement for a member or a piece.
22. **The pages are listings only.** A page of campaigns, a page per campaign showing its definition, material, members with their pieces and engagement, and the service's tools and about pages, like every service. Changes go through the tools.
23. **Doing anything twice by accident does no harm,** except that creating a campaign twice makes two, which deleting the empty one tidies.

## Prerequisites

- `candidates` on `us` with its cohort tools, which exist (release-42 onward).
- The artifacts, webhooks, events and sites services, which exist.
- The tracking page on michaelgreenly.dev, which exists.

## Finish line

On `us`, the owner creates a campaign, adds the members of their real cohort, gets a merge list for mail with a working link per piece, marks the pieces delivered, and opens one link from a phone's QR scanner and one from an email client. Both visits show against the right member, with their counts and times. The business's candidate page shows the campaign, and a cohort with the new filter leaves it out.

## Deferred

- The system sending email through the gmail connector, under the hard rule.
- Follow-ups: a schedule that produces a task for the owner, never an automatic send.
- Leads and the CRM. A click makes a lead in the funnel's words; recording that anywhere but `campaigns` waits for the CRM.
- Rendering pieces, QR code images, and combining the merge list with a template.
- Returned mail and bounced email as facts on a piece.
- Undoing a rejection.
- Telling a scanner's pre-fetch from a real visit.

## Rejected

- Building campaigns inside `candidates`.
- One token per business per campaign. A business that gets a letter and an email would have one link that could not say which was opened.
- A status on the campaign.
- Freezing or "accepting" a cohort. The campaign is the snapshot; the cohort stays a live search.

## Still open

- What a campaign holds for a business whose candidate was later merged into another. `candidates` keeps the old ID pointing at the survivor; whether the campaign follows the pointer or keeps the ID it was given is for the delivering agent to settle with the candidates design.
- What becomes of the contact tokens the tracking path resolves today, once campaign tokens travel it.
