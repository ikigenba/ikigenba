# Self-service accounts — invites, account admins and tools on the box

This document changes the `accounts` service and its host daemon `accountsd`. Today only someone signed in to the space can add a user or a key to an SSH account, so every new person and every key rotation needs an operator. After this change an account has admins, an admin invites a person with a link, the person enrolls themselves with a username and a public key, and users and admins manage keys and users from the host itself through a local MCP server. Agreed with the owner on 2026-11-24. How it is built is the delivering agent's. The work is done in the worktree `/mnt/projects/brain/code/ikigenba/wip1`. `ikigenba-self-service-accounts-decisions.md` will be the delivery log. Not yet delivered.

Where this document made a pick the owner did not make in words, the pick is marked **[pick]**.

## Why

The owner set out to add `bugs` to a fresh `acme` account and asked how a new user, who has no access to the space, gets their key onto the host. They cannot. Someone signed in to the space has to take the public key by hand and call `add_user`. The same holds for a second key or a rotated one. That does not scale past the owner's own experiments, and it means an account's own people cannot run their account.

## What is there today

- Every signed-in user of the space reads and changes every host, account and user (`accounts/specs/design/D09-on-a-space.md`, People). There are no roles. A customer has full control or none.
- The pages are read-only and carry no form; a guest is sent to sign in (`D06-pages`). Every change goes through a tool (`D07-tools`).
- `add_user(account, user, key)` creates a user with one key; `add_key` and `remove_key` change keys; `lock_user`, `unlock_user` and `delete_user` end and restore access. A user holds at most 10 keys (`valid.MaxKeysPerUser`), and the last key may be removed centrally (`D04-store`).
- A login name is unique across every account and host while its row exists (`D17-names-keys-sizes`).
- sshd reads keys from `/etc/ssh/authorized_keys/%u`, a root-owned directory, so a user cannot add a key from their own home (`D15-machine`).
- `accountsd` pulls its host's desired state by long poll, applies it and reports. It is never pushed, and it sends accounts nothing but reports. It proves which instance it is with a presigned STS request (`D11-protocol`, `D12-host-identity`, `D13-daemon-endpoints`, `D14-accountsd`). The daemon paths are the only ones that answer a guest.
- Locking expires the Linux account and stops the person's slices, which ends every process of their sessions, and locks run first in each cycle (`D15-machine`).
- At the time of writing the dev space holds one host, `host03` (`t4g.medium`, 20 GB root, 20 GB data, running), and one account, `acme`, active on it with no users. A fresh key for bugs is at `~/.ssh/id_ed25519_host03_bugs` on the owner's machine. `host03`, `acme`, `bugs` and `daffy` exist only for testing and are disposable: the delivery may break, delete and recreate them as it needs.

## Outcomes

### Admins

1. **An admin is a user of an account with an admin flag.** There is no separate list. An admin's powers cover their own account and nothing else.
2. **Admins promote and demote other users of their account.**
3. **An admin cannot lock, delete or demote themselves.** So an account never loses its last admin from the box: the last one cannot remove themselves.
4. **The space keeps full control.** A central tool sets or clears the admin flag on any user **[pick]**, and the existing central tools keep working on every user, admin or not.

### Invites

5. **A person joins by an invite link.** The link holds a token. Whoever made the invite shares the link themselves, over whatever channel they have. accounts sends no mail and stores no address of the person invited.
6. **One invite makes one user.** Opening the link costs nothing. The invite is used up only by a successful submission, so a link preview fetched by a mail or chat app does not burn it, and a submission refused for a taken name or a bad key leaves it usable.
7. **An invite expires and can be revoked.** It lasts 72 hours **[pick]**. Whoever could have made it can revoke it before then. An account holds at most 20 unused invites **[pick]**; one more is refused.
8. **The invite is the approval.** A successful submission creates the user at once. There is no queue of requests, no approve or deny step and so nothing to notify an admin about.
9. **An invite made by an admin creates an ordinary user.** An admin promotes them afterwards, so a leaked link never makes an admin.
10. **Only the space mints an admin invite.** A central tool makes an invite whose user is created as an admin. This is how an account gets its first admin without an operator handling a key. No tool on the box can make one.

### The enrollment page

11. **The page is served by accounts and answers a guest.** It is the one exception to the pages being read-only and to guests being sent to sign in. The delivery picks its address.
12. **The form takes a username and one public key.** The username passes the same check as `add_user`'s and must be unused across the whole system. The key passes the same check as `add_user`'s. The account is fixed by the invite and is shown, not chosen.
13. **A refused username gets one answer [pick].** "That username is not available" covers taken, reserved and malformed alike, so the page does not say which names exist. A link whose token is unknown, used, expired or revoked gets one answer too, whichever it is.
14. **Submissions are rate limited per address [pick].** The limit is the delivery's to choose.
15. **After a successful submission the page says how to sign in:** the user name and the account's DNS name, and that access begins once the host has applied the change.

### Tools on the box

16. **A local MCP server ships on every host.** It is a binary installed with `accountsd`, speaking MCP over stdio, configured for Claude first. ChatGPT follows later as a second configuration over the same binary.
17. **The binary holds no authority.** It talks to `accountsd` over a unix socket. `accountsd` reads the caller's uid from the socket, which the caller cannot fake, and maps it to a user and an account. No secret is stored on the host for this.
18. **`accountsd` forwards the request to accounts** under the host identity it already proves. accounts applies it only when the account is placed on that host, the user is an active user of that account, and the user's tier allows the tool. The change then reaches the host as desired state like any other.
19. **All data stays in accounts.** The admin flag, the invites and every user and key live in accounts' store. The host keeps no record of its own.
20. **Accepted risk:** the host becomes a write path into accounts. Someone with root on a host could act as any admin of the accounts placed on it. They could already do anything to those accounts' files and sessions. accounts never lets a host touch an account placed elsewhere.

### What each tier can do

21. **Every user manages their own keys:** list, add and remove. This is what makes rotation safe: add the new key, sign in with it, remove the old one. The cap stays 10 **[pick]**.
22. **A user cannot remove their own last key from the box [pick].** Doing so would lock them out with no way back but an admin. The central `remove_key` keeps allowing it.
23. **An admin also manages their account's users:** list users, make and revoke invites, list unused invites, lock, unlock **[pick]**, delete, promote and demote. Outcome 3 limits what they can do to themselves. Delete follows the central rule that a user is locked first **[pick]**.
24. **A lock or delete from the box kills live sessions,** as a central one does. It takes effect when the host next applies its state, which the long poll makes prompt.
25. **No root tier.** Tools on the box for operators of the whole system are not built. The central MCP covers that need. It is sorted out if and when it is wanted.
26. **The tool list fits the caller.** One binary and one socket serve both tiers; a user who is not an admin is not offered the admin tools **[pick]**, and accounts refuses them regardless.

### The trail

27. **Every change is recorded with who made it.** A change made from the box names the host user who made it, since there is no space user. An enrollment names the invite it used. Minting, revoking and using an invite are each recorded. The trail never carries a token, a key or any part of either.

## Sequence

1. `accounts`: the admin flag, invites, the central tools for both, the enrollment page and its guest route. It touches at least `D03-serve`, `D04-store`, `D06-pages`, `D07-tools`, `D08-trail`, `D09-on-a-space` and `D17-names-keys-sizes`, and adds a migration.
2. The box path: the endpoint a host forwards a request to, the socket and uid check in `accountsd`, and the MCP binary with its installation and configuration. It touches at least `D11-protocol`, `D13-daemon-endpoints`, `D14-accountsd`, `D15-machine` and `D16-sandbox`.
3. Finish line.

Step 2 depends on step 1's store and rules. Step 1 is useful alone: with it, the space invites and people enroll.

## To prove on a real host

- How Claude Code is installed for a user on a host, and where it reads an MCP configuration that applies without the user setting it up. Nothing installs it today, and the skeleton directory for new homes is empty by requirement (`D15-machine`, R-C67D-ES5W). The answer has to cover users that already exist as well as new ones.
- That the socket's peer uid is the SSH user's own when the MCP binary is started by an agent inside their session, under the session's slice.
- How a host's forwarded request avoids the identity header's replay rule, which refuses two headers made in the same second (`D14-accountsd`).

## Finish line **[pick]**

The change is fully deployed: the work is landed on `main` and pushed, the next suite release is built and deployed to `us`, and `host03`'s daemon has updated itself and is in sync. `acme` on `host03` starts with no users. Then:

1. Through the MCP gateway an agent mints an admin invite for `acme`.
2. The owner opens the link signed out, submits `bugs` with the key at `~/.ssh/id_ed25519_host03_bugs`, and signs in as `bugs@acme.metaspot.org`. The link no longer works.
3. Submitting the same username through a second invite is refused with outcome 13's answer, and that invite still works afterwards.
4. On the host, as bugs, an agent using the local MCP makes an invite. The owner enrolls `daffy` with it. daffy is not an admin.
5. As daffy: the admin tools are not offered. daffy adds a second key, signs in with it, removes the first, and is refused when removing the last.
6. As bugs: lock daffy while daffy is signed in. daffy's session ends and a new sign-in is refused. Unlock restores it.
7. As bugs: locking, deleting and demoting bugs are each refused.
8. As bugs: promote daffy, and daffy can now make an invite. Demote daffy, and cannot.
9. An invite revoked before use, and one left past its expiry, are each refused with the same answer.
10. telemetry holds each of these changes with the user or invite behind it, and no token or key.

The delivery ends in production with `bugs` and `daffy` both working: each is an active user of `acme` who can sign in with their own key, bugs an admin and daffy not. No unused invite and no pending change is left on `host03`.

The report gives what each tool answered, the page's address, the tool names, the caps and limits chosen, and what the three proofs above found.

## Deferred

- **accounts mailing the invite** to an address the admin gives.
- **A root tier on the box.**
- **ChatGPT configuration** for the local MCP.
- **A pending-request flow** with approve and deny, should invites alone prove too loose.

## Rejected

- **An open form at the account's name,** with no invite. Anyone could flood an account with requests, hold usernames hostage, and learn which names exist.
- **A link consumed when it is opened.** Link previews would burn it before the person clicked.
- **A link that enrolls many people.** It is the open form again with a password on it.
- **Approval as a second step after the invite.** It brings back the queue and the question of how an admin learns of a request, to guard a link that is already single use, short lived and revocable.
- **A separate admins list** beside the users. An admin needs a login on the box to use the tools anyway.
- **A database or credentials on the host.** A second source of truth to keep in step, and something to steal.
- **Letting a user edit `~/.ssh/authorized_keys`.** It would bypass accounts' record and its key checks.
- **A separate service for the enrollment page.** It would call accounts for every check and own nothing.

## Separate improvements noted in the same session

Not part of this delivery. Recorded so they are not lost.

- **The accounts pages do not refresh themselves.** A provisioning host looked stale until the page was reloaded. The pages have no refresh, polling or event stream.
- **A new host should take the lowest unused number.** Today names come from a counter that only goes up, so after `host01` and `host02` were deleted the next host was `host03`. Deleted hosts keep their rows and their retained data volumes, so reusing a number has to deal with both.
