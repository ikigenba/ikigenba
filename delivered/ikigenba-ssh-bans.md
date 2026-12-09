# SSH bans — fail2ban on the hosts becomes visible, liftable and less eager

This document changes the `accounts` service and one requirement of `opsctl`. Today the daemon on every SSH host writes a fail2ban jail that bans an address after five failed sign-ins and doubles the ban each time it recurs, up to a week. Nothing shows a ban and no tool lifts one. After this change the jail bans for ten minutes flat, each host reports its current bans, an agent can lift a ban or allowlist an address with a tool, and the spaces' own jail stops escalating too. Agreed with the owner on 2026-11-18. How it is built is the delivering agent's. `ikigenba-ssh-bans-decisions.md` will be the delivery log. Not yet delivered.

Where this document made a pick the owner did not make in words, the pick is marked **[pick]**.

## Why

The delivery of `ikigenba-ssh-hosts.md` ended with the owner locked out of `bugs@acme.metaspot.org`. The exercise's own refusal tests ran from the owner's address, fail2ban banned it, and `bantime.increment` had grown the ban to 80 minutes. The only way to see the ban or lift it was a shell on the host over SSM. A customer whose person fumbles a key will hit the same wall, and they have no SSM.

## What is there today

- The daemon writes `/etc/fail2ban/jail.d/ikigenba.local` on each host (`accounts/specs/design/D15-machine.md`, R-C4ZH-10F7; `accounts/internal/linux/hardening.go`): `mode = aggressive`, `maxretry = 5`, `findtime = 10m`, `bantime = 10m`, `bantime.increment = true`, `bantime.maxtime = 1w`.
- opsctl writes the same bytes on every space (`opsctl/specs/design/D19-hardening.md`, R-LL17-9S3M).
- accounts holds each host's desired state; `accountsd` pulls it, applies it and reports each cycle. A user change bumps the host's version and shows pending until the host reports that version applied (accounts `D04-store`). Operations are AWS state machines for hosts and accounts (`D10-operations`) and are not used here.
- Both ends of the daemon protocol ignore members they do not know and read absent ones as zero, and the daemon updates itself before it applies (`D11-protocol`, `D14-accountsd`).

## Outcomes

### The jail on hosts

1. **The hosts' jail is `mode = normal`, `maxretry = 5`, `findtime = 10m`, `bantime = 10m`, with no `bantime.increment` and no `bantime.maxtime`.** `enabled`, `backend` and `banaction` stay as they are. A running host picks the change up on its next cycle: the daemon rewrites the file and reloads fail2ban.
2. **In `normal` a wrong key for an existing user never bans.** sshd logs that failure as one `Connection closed by authenticating user` line per connection, which `normal` does not count (opsctl D19 measured it). Bans still land on unknown user names and on users sshd does not admit. This is intended: keys cannot be guessed, and a customer setting up a key should not meet ten minutes of silent timeouts. Accepted cost: a bot hammering a real user name is slowed only by sshd's own limits.

### The jail on spaces

3. **opsctl's jail drops `bantime.increment` and `bantime.maxtime` and changes nothing else.** It keeps `mode = aggressive`: a space has no customers, and a wrong key against its admin login is worth a ten-minute ban. Spaces get no tools, no visible bans and no allowlist.

### Visible bans

4. **Each daemon report carries the host's current bans:** for each, the address, when it was banned and when it expires. The report keeps the newest 200 and the total count **[pick]**, bounded and sorted like the report's other lists.
5. **The `host` tool and the host page show them,** with the total when it exceeds what is listed. The page stays read-only. Bans seen in reports are not events, as periodic reports are not today.

### Unban

6. **A tool lifts a ban: `unban_ip(ip, host?)` [pick for the name].** With a host it applies to that host; with none, to every running host. The address is one IPv4 or IPv6 address, parsed strictly and stored in canonical form, because it reaches a command on the host; a CIDR is refused **[pick]**.
7. **An unban is a pending change, not an operation.** The tool adds the address to the host's desired state and bumps its version, and answers at once. The daemon lifts the ban of every address listed, which is safe to repeat. accounts drops the entry once the host reports that version applied. The agent sees the host go pending then in sync, and the ban leave the report.
8. **A host that is not running is refused when named, and skipped when none is named [pick].** A ten-minute ban does not outlive a stop, so there is nothing to queue. A host holds at most 50 unbans not yet applied **[pick]**; one more is refused.
9. **Unbanning an address that is not banned succeeds.** The latest report can be a cycle old, so the tool never checks it.

### Allowlist

10. **Each host has an allowlist: `allow_ip(host, ip)` and `disallow_ip(host, ip)` [pick for the names].** An entry is a single address or a CIDR no wider than /24 for IPv4 and /48 for IPv6, stored canonical. A host holds at most 50 entries **[pick]**. Allowing an entry already held, or disallowing one not held, succeeds and changes nothing.
11. **The list is part of the host's desired state.** The daemon writes it into the jail as `ignoreip`, with loopback (`127.0.0.1/8` and `::1`) always there, and reloads fail2ban when the file changes. Like a user change, an edit shows pending until the host applies it, and one made while the host is stopped applies when it starts.
12. **No allowlisted address stays banned [pick for the mechanism].** `ignoreip` does not lift a ban already in place, so each cycle the daemon lifts the ban of any banned address the list covers. Allowing an address therefore also unbans it, CIDRs included, with no second tool call.
13. **The list is shown in full** in the `host` tool and on the host page, as accounts' record holds it, and the report carries the list the host actually applied, so the two can be compared.
14. **Accepted risk:** an allowlisted address gets unlimited attempts against every account on that host. Sign-in is public key only.
15. **Per host only.** No suite-wide and no per-account list.

### The trail

16. **`change.finished` gains an `ip` attribute,** always present and empty for every other tool. Each call of the three tools is one `change.finished` with its tool, host, address, result and caller. With no host named, `unban_ip` records one event with an empty host **[pick]**. The trail's secrecy rule gains the addresses a tool was given; it still carries nothing read from a report.

### One release

17. **Everything lands in one suite release.** No expand-then-contract split is needed. An old accounts ignores the report's new members. A new daemon handed an old accounts' state during a rollback reads an empty allowlist for one cycle and then rolls itself back. An old daemon never applies a new state before updating, except when its update fails; then it reports the version applied without having unbanned, and the entry is dropped. Accepted: the agent sees the ban still in the report and calls again.

## Sequence

1. `opsctl`: the jail's bytes (outcome 3): design, build, gates.
2. `accounts`: assets (`host.html` gains the bans and the allowlist), design, build, sandbox. It touches at least `D04-store`, `D06-pages`, `D07-tools`, `D08-trail`, `D11-protocol`, `D15-machine` and `D16-sandbox`, and adds a migration.
3. Finish line.

Steps 1 and 2 are independent.

In the sandbox the hosts are memory machines, so the memory machine holds bans and an allowlist, and the delivery chooses how a ban is made to appear there so the sandbox walk can show one listed, lifted and allowlisted.

## To prove on a real host

- `fail2ban-client get sshd banip --with-time` printed `ip  start + secs = end` on host01. Whether it is the right source for the report, and its exact form, is the delivery's to settle.
- Which sign-in failures `normal` counts on AL2023's fail2ban, checked against host01's journal before the finish-line exercise relies on unknown user names.
- That lifting a ban by `fail2ban-client set sshd unbanip` answers success for an address that is not banned.

## Finish line

The change is fully deployed: the work is landed on `main` and pushed, the next suite release is built and deployed to `us`, opsctl's hardening has been applied there, and host01's daemon has updated itself and is in sync. Then:

1. On `us`: the jail has no `bantime.increment` and no `bantime.maxtime` line, still says `mode = aggressive`, and fail2ban is active.
2. On host01, over SSM: the jail holds outcome 1's settings and fail2ban is active.
3. From the developer's machine: six sign-ins as an unknown user. The ban shows in `host` and on the page with its expiry, and `ssh bugs@acme.metaspot.org` times out.
4. Through the MCP gateway an agent calls `unban_ip` with that address and no host. host01 goes pending then in sync, the ban leaves the report, and bugs signs in.
5. Six failed sign-ins as `bugs` with a wrong key produce no ban (outcome 2).
6. The agent calls `allow_ip` on host01 with that address. The jail's `ignoreip` holds it beside loopback, `host` and the page show it, and six more unknown-user sign-ins produce no ban.
7. The agent calls `disallow_ip`. The jail, the report, `host` and the page show it gone.
8. telemetry holds one `change.finished` for each of the three calls, with the address and the caller.

Nothing is left behind: no allowlist entry, no ban, no pending change on host01.

The report gives what each tool answered, the report's ban and allowlist member names, the caps chosen, and what the three proofs above found.

## Deferred

- **A suite-wide allowlist,** applied to every host.
- **A ban as an event** in telemetry, or an alert when a known person's address is banned.
- **Visible bans, an unban or an allowlist on spaces.**

## Rejected

- **Keeping `aggressive` on hosts,** as it is or with a higher `maxretry`. It bans people for fumbling a key and buys no security on a key-only host.
- **Moving spaces to `normal`.** No customers sign in there.
- **An unban as an operation** with an id and a failed state. Operations are AWS state machines; an unban is one repeatable command.
- **A new event per fact** (`ip.unbanned` and the like) beside `change.finished`, which would record each call twice.
- **Recording no address in the trail.** Who lifted or allowlisted which address is the audit question.
- **Keeping the owner's address allowlisted on host01** after the exercise. It goes stale unseen, and a ban now costs ten minutes or one tool call.
- **Running the exercise's failed sign-ins from `us`.** It would not prove the lockout that happened.
- **Splitting the change over two releases.** Outcome 17.
