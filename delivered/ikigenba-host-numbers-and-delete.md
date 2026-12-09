# Host numbers and delete — reuse the lowest free number, and let a delete take the data with it

This document changes the `accounts` service in two ways. A new host takes the lowest number no live host is using, so names are reused. And `delete_host` can be told not to keep the host's data volume, with a tool to delete a volume that was kept, so a full teardown needs no work by hand in AWS. Agreed with the owner on 2026-11-25. How it is built is the delivering agent's. `ikigenba-host-numbers-and-delete-decisions.md` will be the delivery log. Not yet delivered.

Where this document made a pick the owner did not make in words, the pick is marked **[pick]**.

It amends `ikigenba-ssh-hosts.md`, which says hosts are named "in order, never reused" (The model) and "No tool deletes a folder or a data volume" (outcome 13). Both are overturned for hosts here (see Outcomes, 6, 8 and 15).

## Why

We are improving how an account is set up, and that means creating and tearing down a host, an account and a user many times over. Two things make each round slower and messier than it should be.

Names only count up. After four rounds the only host is `host04`, and the next would be `host05`, though nothing else exists. The owner wants the name to say what is there: with no hosts, the next one is `host01`.

A delete always keeps the data volume. On 2026-11-25 the owner tore down `host04` completely, and the last step was deleting `vol-0255fb4c8fc234f63` with the AWS CLI because no tool can. Keeping the data is the right default for a customer's host. It is the wrong one for a host that was only ever a test.

## Outcomes

### Host numbers

1. **A new host takes the lowest number no live host holds,** starting at 1. With `host01` and `host03` live, the next is `host02`; with none, `host01`.
2. **A host holds its number until its delete has finished.** A host that is provisioning, failed, stopped or still deleting holds it; only a deleted host does not. **[pick]**
3. **A data volume kept from a deleted host does not hold the number.** The volume keeps its `Host` tag, so a kept volume and a later live host can carry the same name. Nothing may confuse the two: a new host never adopts, attaches, deletes or explains away a resource of an earlier host of the same name.
4. **The next host created on `us` is `host01`.** The existing database, which has given out numbers 1 to 4 and will give out a few more in the host names delivery, and has no live host, needs no reset and no fix by hand to get there.
5. **Everything else about a name is unchanged:** its form (`host` and the number, at least two digits), its DNS name `<host>.<hosts domain>`, and the rule that a DNS name already taken fails the create and is never overwritten (`ikigenba-host-names.md`, outcome 10).
6. **The written rule changes with it.** `ikigenba-ssh-hosts.md` and the accounts design, which say a host name is never reused, are corrected.

### Deleting a host

7. **`delete_host` takes an optional choice to keep the host's data, default yes.** Left out, a delete does exactly what it does today: the data volume is kept and tagged orphaned. **[pick]** for the argument's name.
8. **With keep set to no, the delete leaves nothing of the host in AWS:** the instance, the address, the DNS records and the data volume are all gone when the operation finishes, and the stray scan finds nothing to report.
9. **"The host's data" means every copy accounts knows of.** Today that is the data volume alone; there are no snapshots. When backups arrive (deferred in `ikigenba-ssh-hosts.md`), the same choice covers the host's snapshots, so a no still leaves nothing. This delivery builds no backups.
10. **A delete that removes data is as safe to interrupt as any other.** It resumes after a restart of accounts, repeats harmlessly, and a volume already gone counts as done. It deletes only volumes that are the host's own, found the way a delete finds them today.
11. **The answer and the trail say which was chosen.** The tool's answer, the page and the telemetry event for the delete show whether the data was kept or deleted, and the tool's description says a no cannot be undone. **[pick]**
12. **The refusals do not change.** A delete is still refused while the host holds an account that is not being removed, whatever the choice. So a customer's data cannot be deleted without first removing their users and their account.
13. **A failed host can be deleted either way,** including one whose create never got as far as a data volume.

### Kept volumes

14. **A tool lists the data volumes kept from deleted hosts,** each with its id, the host it came from, its size and when the host was deleted. The page shows them too. **[pick]** for the tool names and the page's layout.
15. **A tool deletes one kept volume, named by its id.** It is marked destructive, cannot be undone, and is recorded in telemetry like any other change. It is as safe to interrupt and repeat as a host delete.
16. **A kept volume is one accounts' own record explains:** the data volume of a host it deleted and kept the data of. The list comes from that record, and the delete refuses any other volume, a live host's included. A volume in AWS that the record does not explain stays a stray: reported, never listed here and never deleted.

## Sequence

1. `infra`: the hosts-operator policy gains the right to delete a volume tagged `Kind=host-data`, and nothing wider; it serves both a delete that removes data and the kept-volume tool. Today it has none (`iam.tf` grants attach, detach and modify, and says "No delete"), though `ikigenba-ssh-hosts.md`, outcome 7, lists it. Applied before deploy.
2. `accounts`: design, build, sandbox.
3. Finish line.

Steps 1 and 2 are independent of one another.

This starts after the host names delivery (`ikigenba-host-names.md`) has landed, on the same worktree, since both change the same design documents.

## Prerequisites

- An SSO session for the ikigenba account. Active when this was agreed.
- The owner approved, on 2026-11-25, that the delivery applies the `infra` change, deploys the release to `us`, and creates and deletes real hosts there to test it.
- The host names delivery has reached its finish line, which leaves no host running and the kept data volumes of the hosts it deleted.

## Finish line

The next suite release is on `us`. Through the MCP gateway an agent:

1. Creates a host and sees it named `host01`, running and in sync, with `host01.metaspot.org` resolving to it.
2. Creates a second and sees `host02`.
3. Deletes `host01` with keep set to no. Its instance, address, DNS record and data volume are gone, and the AWS account holds no volume tagged for it.
4. Creates a host and sees `host01` again, in sync, with a new empty data volume and no SSH or DNS trace of the earlier one.
5. Restarts accounts during a delete with keep set to no; the delete resumes and finishes with nothing left behind.
6. Deletes `host02` with no choice given. Its data volume remains, tagged orphaned.
7. Lists the kept volumes, sees `host02`'s along with those the host names delivery left, deletes every one, and sees the list empty.
8. Deletes the remaining `host01` with keep set to no. The AWS account now holds no host and no host volume.
9. Leaves a full setup standing for the owner: creates a host, which is `host01`; places the account `mgd` on it; adds the user `mike` as its admin with a key the delivery generates at `~/.ssh/id_ed25519_host01_mike`; adds a `mgd-mike` entry for it to `~/.ssh/config` **[pick]**; and confirms `ssh mike@mgd.metaspot.org` works from the developer's machine.

The report gives what each tool answered and the ids of every AWS resource left running. The owner then tears that setup down by hand with the new tools, which is the first real use of them.

## Deferred

- **Backups** themselves, still deferred as in `ikigenba-ssh-hosts.md`.
- **Choosing a host's number at creation.**
- **Reattaching a kept volume to a new host.**

## Rejected

- **Resetting the counter by hand, or resetting the database, between rounds.** It fixes the name once and comes back every round.
- **Deleting the data by default.** The safe choice has to be the one made by leaving the argument out.
- **Listing and deleting any volume in AWS tagged as an orphaned host volume,** which would also cover one left by a database reset. accounts never deletes what its record cannot explain.
- **A separate tool that deletes a host's data.** One call with one choice is what a teardown needs, and a second tool is a second way to destroy data.
- **Finishing at `main` with a sandbox exercise only.** The sandbox's cloud is in memory and cannot prove the new IAM right or a real volume delete.
- **A second confirming argument, or allowing it only on a host that never held an account,** before a delete may remove data. The refusal while the host holds an account, and the keep default, are the protection; the owner chose no more on 2026-11-25.
