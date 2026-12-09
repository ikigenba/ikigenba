# campaigns — hand-picked members, campaign filters, and the first visit

This document describes one change across `campaigns`, `candidates` and `spa-prospects`: a campaign is filled by hand, a few businesses at a time, from prospect lists the owner has groomed; prospect lists can be filtered by campaign; and a campaign tells `candidates` when a business first opens a link. Decided with the owner on 2026-10-29. It replaces the standing-list model that `/mnt/projects/biz/docs/outreach.md` carried from 2026-10-22, and the `campaigns` design of 2026-10-20 (`~/Documents/ikigenba-campaigns.md`, delivered in `release-52`) stands except where this document says otherwise. The domain language is `/mnt/projects/biz/docs/funnel.md`, Stages. How it is built is the delivering agent's. `ikigenba-campaigns-hand-picked-decisions.md` will be the delivery log. Not yet delivered.

## Why

The plan of 2026-10-22 was one standing prospect list with wide filters, drained week by week into a new campaign each week. Grooming real lists showed the data is not good enough for that (`funnel.md`, The prospect lists are not usable yet), and the owner's way of working has settled into something else. A prospect list is a working set: a way to cut 90,000 candidates down to a size worth spending paid enrichment on, groomed by rejecting, re-enriching and re-filtering until what is left is worth approaching. Several such lists are open at once, by industry or by region, and none of them is the record of anything. The record is the campaign. The owner reads the lists and the cards, and moves the businesses that fit into the campaign one at a time or a few at a time. The campaign lives for months and takes new members whenever the lists turn some up.

The first campaign is **Engagements 1-3**, whose goal is to close paid engagements with the first three customers. Everything below is what that campaign needs and the service does not yet give.

Most of it is already there. A campaign holds candidates directly, by ID, and the prospect list a member came from is only a note on the member. Pieces are made per member per channel when the member is added, so the members added this week are exactly the planned pieces, and marking a channel delivered touches nothing already sent. What is missing is the picking from the screen, the filters that let a prospect list look at a campaign, and one fact `candidates` cannot see today: whether the business ever opened what it was sent.

## Outcomes

### The model

1. **A prospect list is a working set.** Its job is to reduce the pool to what is worth grooming and enriching, and it stays capped at 100 members. It is never the record of who was approached, and nothing about outreach depends on any one list existing. Several lists at once is the normal way of working.
2. **A campaign is the record of who we approach for one goal.** It holds its members directly, lives as long as the goal does, and takes members in batches whenever the owner adds them. It has no size limit; where a page or a tool answers members, it pages them.
3. **Channels are per campaign,** fixed when it is created, as today. Every member gets one planned piece per channel when added. Which members have been sent what is read off the pieces, as today: the planned pieces of a channel are the next batch, and delivering a channel delivers only those.
4. **A second touch is a second campaign.** A business is in a campaign once and gets one piece per channel from it. To reach it again, the owner builds a prospect list from the first campaign, grooms it, and adds the members to a new campaign.

### Picking from the screen

5. **The owner adds members from a prospect list by selecting them.** In `spa-prospects`, any set of rows in an open prospect list can be selected and added to a campaign the owner picks from a list of the campaigns that exist. The whole current list is one such selection, so the add-a-whole-list path is the same action.
6. **The owner adds one business from its card** the same way, picking the campaign.
7. **`campaigns` gains one tool that adds a list of businesses,** by candidate ID, to a campaign, and answers one result per business: added, already a member, unknown, and for each one added which pieces were made and which could not be, as the single add reports today. A business in the list twice, or already in the campaign, changes nothing and is reported so. The add-a-whole-list and add-one tools stay.
8. **The dashboard reaches `campaigns` for this and for nothing else:** the list of campaigns for the picker, and the add. Everything else it shows still comes from `candidates`, and it still offers nothing the tools do not. The kit's rule that each app's types are generated from its own tools holds for `campaigns` as it did for `candidates`.

### Campaign filters on prospect lists

9. **Three new filters,** read from the campaign history `candidates` already keeps per business:
   - **In any campaign:** yes, no, or either.
   - **In a campaign:** in, or not in, one campaign named by ID. A list "in campaign X" with other filters stacked on it is how a second-touch list is made.
   - **Opened a link:** yes, no, or either. Where the list names a campaign, it means a link from that campaign; otherwise a link from any campaign.
10. **A member rejected from a campaign never matches that campaign.** For these filters, being in a campaign means added and not rejected there. There is no switch. A business rejected from its only campaign looks as if it was never in one and can come back through a fresh list; a business the owner never wants back is excluded, which already keeps it out of every list.
11. **The existing filter, not used in a campaign in the last so many days, is unchanged.** It answers a different question, whether the business was contacted recently, and a rejection there still counts as used, as decided at delivery of `release-52`.
12. **The dashboard offers the three filters** beside the ones it has, with the campaign picked by name from the same list of campaigns the add uses, and the ID sent to `candidates`.

### The first visit

13. **`campaigns` emits an event the first time any link of a member's pieces is visited,** once per member per campaign, naming the campaign and the business. Later visits to that member's links emit nothing. Visits stay recorded in `campaigns` as today; the event is a fact for `candidates`, not a move of the data.
14. **`candidates` records the first visit on the business's campaign history,** with its time, and the `candidate` tool and the card show it beside the campaign and the last delivery. The opened-a-link filter reads it.
15. **Members whose links were visited before this ships are counted.** When the change is live, every campaign use whose member has a recorded visit is reported to `candidates` once, so the first campaign's history is whole and the filter is right from the start.

### Everything else

16. **Tools change additively.** No field a dashboard reads is renamed, removed or changed in type, and no input is made stricter. The dashboard may lag the services.
17. **Nothing else changes:** the campaign's definition, pieces and their states, the merge list, tokens and the tracking route, the material, the events already emitted, the hard rule on sending, and every prospect list rule not named above.
18. **It ships as the next suite release, deployed to `us`,** with the dashboard tagged and published after the services are live, and the previous release runs on the new schema.

## Finish line

The next suite release is on `us`. The campaign **Engagements 1-3** exists there, created by the owner or at the owner's word during delivery, with the channels the owner names. From `spa-prospects` the owner selects several members of one of their groomed prospect lists and adds them to it in one action, and adds one more from its card; the campaign page shows them with one planned piece per channel. A prospect list filtered "in campaign Engagements 1-3" shows exactly those members and no one rejected from it; the same list with "not in" shows none of them. One of those members' links is opened from a phone, and the member's card shows the first visit with its time; a list filtered "opened a link" shows that member and not the others. The report gives what each tool answered and confirms that the members and pieces of every campaign that existed before the release are as they were.

## Deferred

- **Replies and conversations as filters.** A business that answered belongs to the CRM, which does not exist yet. Until it does, the owner rejects the member from the campaign, which keeps it out of the campaign filters, or excludes it.
- **Material versions on a piece.** A piece records when it was delivered, not which version of the letter it carried. The delivery date is enough while material changes rarely.
- **Rendering pieces, QR codes and merging templates,** as before.
- **Automated sending,** under the hard rule, as before.
- **Follow-ups within a campaign:** a schedule that produces a task for the owner. A second touch is a second campaign for now.

## Rejected

- **Campaigns referencing a prospect list and reading members from it.** A prospect list is a live search sized at 100 and its members change every time it is opened; a campaign needs a fixed record of who was approached. The list stays a pick source only.
- **Batches as a thing of their own.** Which members went out together is the delivery time on their pieces. A batch record would say the same thing twice.
- **Channel per batch.** Channels are per campaign; a different channel set is a different campaign.
- **A switch to include a campaign's rejected members in its filter.** Exclude is the tool for a business that must never come back; the filter stays simple.
- **The dashboard looping the single add for a selection.** One tool call that answers per business tells the owner in one place which members got no mail or email piece.
- **`candidates` learning campaign names through events.** The dashboard has the names from `campaigns`, where it goes for the add anyway, and `candidates` holds IDs as it does today.
- **Raising the prospect list cap** so a whole campaign fits one list. Lists are for grooming and deciding what to enrich; a campaign is read on its own page.
- **Moving visits into `candidates`.** The first visit is the one fact a filter needs; the rest stays where it is recorded.
