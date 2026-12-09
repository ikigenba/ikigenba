# Host names — a host calls itself by a name that resolves

This document changes the `accounts` service and its host daemon, with a small ripple in `infra`. Today a host reports its EC2 internal name, such as `ip-172-31-2-153.us-east-2.compute.internal`, and has no DNS name; only accounts have names under `metaspot.org`. After this change a host reports `<host>.metaspot.org`, such as `host04.metaspot.org`, and that name resolves to the host. Agreed with the owner on 2026-11-25. How it is built is the delivering agent's. `ikigenba-host-names-decisions.md` will be the delivery log. Not yet delivered.

Where this document made a pick the owner did not make in words, the pick is marked **[pick]**.

It amends `ikigenba-ssh-hosts.md`, which says "A host has no DNS name of its own" and rejects DNS names for hosts. Both are overturned here (see Outcomes, 12).

## Why

A person signed in to a host asks where they are and gets an EC2 address that means nothing to them. The host already has a name in accounts, `host04`, and the owner wants the machine to use it and wants that name to be real: something that resolves.

The account's name cannot serve. A host carries one or more accounts and a machine has one hostname, so the name has to be the host's.

## Outcomes

### The name on the host

1. **A host's hostname is `<host>.<hosts domain>` in full.** On `host04`, `hostname` prints `host04.metaspot.org` and the short form prints `host04`.
2. **The domain is the hosts domain accounts is already configured with.** In production that is always `metaspot.org`; only tests set another. It has nothing to do with a space's own domain.
3. **A new host has the name as part of its normal setup,** by the time it first reports in sync, with no step by an operator.
4. **Existing hosts get the name the same way,** through the daemon's normal update, with no one-off fix by hand. **[pick]** `host04` was the only one when this was agreed; it was deleted later that day (see Finish line).
5. **The name holds** across a reboot, a stop and start, a resize, and the loss of cloud-init's saved state. See What was observed for why the last case needs care.
6. **A host that is not told the domain leaves its hostname alone.** So does one running an older daemon. A rollback of accounts never renames a host or breaks one.
7. **Nothing else on the host changes.** Sign-in, sudo, the daemon and the host key behave as before.

### DNS

8. **`<host>.<hosts domain>` has an A record pointing at the host's Elastic IP,** from the moment the host has that address. It is unchanged by a stop and start, and it is deleted when the host is deleted.
9. **Existing hosts get the record too,** by the same normal means as outcome 4. **[pick]**
10. **A name that is already taken is never overwritten.** If the record exists when a host is created, creation fails with the reason, like any other failed operation, and nothing of the existing record changes. **[pick]**
11. **Accounts and hosts share the names under the domain.** An account or user name shaped like a host name stays refused, as it is today, so the two can never collide.
12. **The written rule changes with it.** `ikigenba-ssh-hosts.md` and the notes in `infra` that say only account names are written under `metaspot.org` are corrected: accounts writes records for accounts and for hosts, and nothing else.

### What people see

13. **The host tools and the page show each host's DNS name.** **[pick]**
14. **A host reports the hostname it has,** and accounts shows whether the name is applied, the way it shows any other change a host applies or fails to apply. **[pick]**
15. **Sign-in advice does not change.** People are given `<user>@<account>.metaspot.org`, as now. The host's name also answers SSH, with the same host key, but nothing tells customers to use it. **[pick]**

## What was observed

Research by the delivering agent on 2026-11-25, on a scratch host created and deleted for the purpose. It is here so the delivery starts from facts, not as instructions.

- A full dotted name set as the static hostname worked cleanly on the hosts' image. `hostname` printed the full name, the short form the label, and the domain form `metaspot.org`. The name resolved locally with no DNS record. sudo gave no warning, and sshd, the daemon, fail2ban, journald and the SSM agent stayed active with no failed units.
- The name survived a reboot and a stop and start with nothing else done.
- It did not survive a reboot after cloud-init's saved state was removed: the name went back to the EC2 one. With cloud-init told to preserve the hostname, it survived that too.
- Not tested: an SSH sign-in by a customer user on a renamed host.
- From the code: nothing in accounts reads the hostname; the operator role already allows the record; names of the form `host` followed by digits are already refused for accounts and users; the only account on `us` is `mgd`.
- The sandbox has no real machine. It can show the record and what a host is asked to call itself, never the hostname itself.

## Prerequisites

- An SSO session for the ikigenba account, and `us` running the release before this one.
- `infra` applied, if the delivery changes it.

## Finish line

Amended 2026-11-25: the owner tore down `host04`, the `mgd` account and its user after this was agreed, so `us` has no existing host. The delivery makes one. Before deploying, on the release `us` already runs, it creates a host through the MCP gateway (the **old host** below), places the disposable account `acme` on it, adds the user `bugs` with a key it generates at `~/.ssh/id_ed25519_<host>_bugs`, signs in once as `bugs@acme.metaspot.org`, and notes that the host's hostname is its EC2 internal name and that it has no DNS name.

The next suite release is then on `us`. With no one having touched the old host by hand:

1. On the old host, `hostname` prints `<host>.metaspot.org`, and accounts shows the name as applied.
2. `<host>.metaspot.org` resolves, from the developer's machine, to the old host's Elastic IP. `acme.metaspot.org` resolves as before.
3. `bugs` signs in as `bugs@acme.metaspot.org` with no host key warning, and sudo and the accounts tools work for them as before.
4. A new host is created through the MCP gateway. When it first reports in sync its hostname is its full name, and that name resolves to its Elastic IP.
5. The new host is rebooted, then stopped and started. The hostname and the record are the same after each.
6. Creating an account named like a host, such as `host09`, is refused.
7. The new host is deleted. Its record is gone and its name no longer resolves.
8. The host tools and the page show each host's DNS name.

9. The old host is torn down: `bugs` deleted, `acme` removed, the host deleted, and the key pair removed from `~/.ssh`.

Both hosts are disposable throughout. No host is left running. A deleted host's data volume is kept, as every delete keeps it today; the report gives what each check answered and the id of each kept volume. `ikigenba-host-numbers-and-delete.md`, delivered next, adds the tool that removes them.

## Deferred

- **A version for the accounts plugin in Claude Code,** which shows as `unknown`. Unrelated to names; it can ride with a later accounts change.
- **Telling customers the host's name,** or using it anywhere in sign-in instructions.

## Rejected

- **The account's name as the hostname.** A host carries several accounts and has one hostname.
- **The short label alone, `host04`.** The owner wants the full name.
- **A name the machine uses but DNS does not know.** The owner wants it to resolve.
- **A domain fixed in the code.** The configured hosts domain is the same value in production and keeps tests off the real zone.
- **Leaving the EC2 name.**
