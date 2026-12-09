# Account hosts — simple protected programs

This document replaces the protected programs design that accounts delivered as `release-114`, `release-115` and `release-116` with a much smaller one. Decided with the owner on 2026-12-07. The earlier document is `ikigenba-protected-programs.md`; where the two disagree, this one holds. How it is built is the delivering agent's. The work is done in the worktree `/mnt/projects/brain/code/ikigenba/wip1`. `ikigenba-simple-protected-programs-decisions.md` is the delivery log.

Where this document made a pick the owner did not make in words, the pick is marked **[pick]**.

## The idea, in three sentences

Every account has one extra user, `_<account>`, that nobody signs in as. Any member can ask accounts to protect a program in the team's `bin/`, which makes it run as that user. The program keeps its data in a folder it closes to everyone else, so the data is reached only through the program.

A protected program is a normal program in the normal `bin/`, with its data in the normal `data/`. The only difference is who owns them.

## Why

The owner, on 2026-12-07, after seeing what `release-114` built:

- "I don't think I like the design or specifically specified it myself."
- "THis is for small close nit teams. It's not for large orgs. I don't like big barriers to installing things. The team is to be trusted."
- "My interest is in protecting the database. Less so on who builds software. This is about unintentional currupotion not protecting against intentional actions. A user that could randomly change the database could get it out of state. That's completely different than a user being able to run the build of an existing repo with a minor change and getting it installed. that's desirable."
- "also I want a stupid (super stupid) simple design. I want as little complexity built into the file/folder setup as possible"

And from 2026-12-04, still holding: "The real reason to do it this way is because it's simple and I can explain it in a sentence or two and the mechanics are not complicated and don't involve a lot of steps. That has an extremely high value." and "so it seems the simple path is every database is fronted by a program".

So the rule is: the data is locked, the software is not. The lock is against accidents, such as an agent running `sqlite3` on the books. It is not against a teammate who means harm, and nothing here should be built to stop one. Where a choice in the build is between fewer parts and a finer control, take fewer parts.

## What is there today

From `release-114` to `release-116`, on every host:

- Each account has a protected user `_<account>`. An account name may be 31 characters at most, and `protected` is refused as one.
- Each account has `/srv/protected/<account>` with `bin/` and `data/`, and a file in `/etc/profile.d` that puts that `bin/` on every user's `PATH`.
- Admin-only tools install and remove protected programs, and make and change groups named `<account>_<name>`. Each program has a group of its own. accounts keeps a record of programs, their data names and groups, shows them on the host's page, and removes data with the last program that uses it.
- Backups and restores cover `/srv/protected/<account>`.

No protected program and no such group exists on any host we run. `mg` on `host01` has `_mg` and an empty `/srv/protected/mg`.

Shown by hand on `host01` on 2026-12-07, as `mike` and `gemini`, and removed afterwards:

- A small program in `/srv/mg/bin`, given to `_mg` and marked setuid by root (`-rwsr-x--- _mg mg`), ran as `_mg` for both members and still knew its real caller.
- It kept its caller's groups, which is how it could reach `/srv/mg` at all: `_mg` is not in the group `mg`.
- It made its own folder in `/srv/mg/data` with access for its owner only, and wrote there for both members.
- Neither member could list the folder, read the file in it or write to it. Neither could change the program file.
- A folder made the ordinary way in `data/` is open to the group. Only a folder made or set with owner-only access is closed. Files inside a closed folder still carry group read and write; they are safe because the folder is closed.
- A member could rename a closed folder and could not delete it.

Not shown: a SQLite database in such a folder and its backup. On 2026-12-04 accounts streamed a WAL database under `data/` that another user owned, with no change to accounts.

## Outcomes

1. **Every account has a protected user, `_<account>`,** made with the account and removed with it. No person can sign in as it. This is as built today.
2. **Any member of an account can protect a program.** They name a file in their account's `/srv/<account>/bin`. accounts gives the file to `_<account>` and marks it to run as that user, runnable by the account's members and nobody else. It is a tool on a running host, with no rebuild and no new release of accounts. Admins have no part in it.
3. **Every member of the account can run every protected program** **[pick]**. There are no groups per program.
4. **The tool protects one regular file directly inside the account's own `bin/`,** and nothing else. It cannot be used to change a file anywhere else, a file of another account, or what a link points at **[pick]**.
5. **A protected program is upgraded the way any program is installed,** by putting the new file in its place, and then protecting it again. Its data is untouched **[pick]**.
6. **A program stops being protected when a member deletes it.** accounts offers no tool for that **[pick]**.
7. **accounts knows nothing about a program's data.** The program makes its own folder under `/srv/<account>/data` and closes it. accounts makes no data folder, keeps no record of data and never deletes any.
8. **Data in such a folder is backed up and restored like the rest of the account's data,** though no member can read it: databases in WAL mode are streamed, files are taken on the usual schedule.
9. **A host that is replaced or restored comes back with its protected programs still protected** and their data still closed, each owned as before.
10. **Each use of the tool is in the trail,** with the member who called it and the file. accounts keeps no other record of protected programs and shows none on the host's page **[pick]**. `ls -l` on `bin/` is the listing.
11. **Removing an account removes its protected user, programs and data** with the rest of the account, after the last backup.
12. **Everything else `release-114` added is removed:** `/srv/protected` and all under it, the `PATH` file, the tools that install and remove programs, the tools for groups and the groups themselves, the record of programs, data names and groups, their part of the host's page, and removing data with a program. `protected` is an ordinary account name again **[pick]**. The 31-character limit on an account name stays, since the protected user's name needs it.
13. **Existing hosts lose the removed pieces at their next apply.** Nothing needs carrying over, since no protected program exists anywhere.
14. **A failure in any of this for one account does not stop a host's apply for the others.**

## What accounts does not do

These are a program's own business. They are written here so nobody builds them into accounts.

- **A script cannot be a protected program.** Linux does not start a script as its owner. accounts does not check for this.
- **A program must close its own data folder,** by making it with access for its owner only. The team folder gives the group access to anything made the ordinary way.
- **A program must not trust what its caller hands it** beyond its arguments and input, the environment included.
- **A program runs with its caller's groups and memory limit.**
- **Levels of access are separate programs,** as `ledger` and `ledger-viewer` over the same data. Any member can run either; the second exists so an agent that should only read is handed the one that cannot write.
- **Deleting protected data is the program's to offer.** No member can delete a closed folder that has anything in it.
- **A member can delete or replace a protected program and can rename its data folder.** That is accepted: the team is trusted.

## Finish line

Proven on scratch hosts, never by experiment on `host01`: one made on `release-116` and upgraded, and one made new. On them:

- An ordinary member, not an admin, protects a program they put in the team's `bin/`. It then runs as `_<account>` for that member and for a second member, by name.
- The program makes its data folder under `data/`. Neither member can list, read or write it directly.
- The tool refuses a file outside the account's `bin/`, a link, and a file of another account.
- A WAL database in the closed folder is streamed, and restores from S3 with every row.
- A member puts a new build in the program's place and protects it again. The data is still there.
- A host replaced from its backups comes back with the program owned by `_<account>` and still marked, and its data closed and complete.
- A member of a second account on the same host cannot run the first account's program or read its data.
- Removing the account removes the protected user, the program and the data after a last backup.
- On the upgraded host `/srv/protected`, the `PATH` file, and the group and install tools are gone, and each account still has its protected user.

Then deployed to `us`, which applies it to `host01`: `mg` still has `_mg`, `/srv/protected` and the `PATH` file are gone, and nothing else on `mg` has changed.

Before reporting done, everything the scratch hosts created that costs money, or would later, is removed, and an account-wide listing confirms it. The owner accepts the spend while the work is built and tested and wants none to linger after.

## After delivery

- `account-hosts.md` in the brain repository is brought up to date by brain, from the delivery's report.
- The team's data rules, `data/data.md` on `mg` and the owner's position in `business/company/direction.md` that agents use `sqlite3` directly, are rewritten to "every database is fronted by a program". Not part of this delivery.
- `ledger` and `ledger-viewer` for `mg` are built on `mg` by a coder there. Not part of this delivery.
- The Go role on `mg` gains the release step for a protected program: install as usual, then protect. Not part of this delivery.

## Deferred

- Groups that limit who may run a program. They come back when a team needs them.
- A tool to delete protected data.
- SELinux. It is permissive on the hosts today; enforcing it would need this proven again.

## Rejected

- **The `release-114` design:** a separate protected folder, admin-only install, a group per program and a record of programs and data in accounts. It works and was proven. The owner did not want its barriers for a small trusted team: "I don't like big barriers to installing things. The team is to be trusted."
- **Only admins protecting a program.** Who builds and installs software is not what is being guarded.
- **A programs folder members cannot write.** It stops a member replacing a program, which is an intentional act and not the accident this guards against.
- **accounts making or tracking data folders.** The program can do it, so accounts need not know.
