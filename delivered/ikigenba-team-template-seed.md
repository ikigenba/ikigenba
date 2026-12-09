# Team template seed — a new account's folder starts with the team template

This document changes the `accounts` service in one way. When it creates an account, the account's shared folder `/srv/<account>` is seeded once from the public template repository, so the first agent to start there finds instructions and a setup walk-through instead of an empty folder. Agreed with the owner on 2026-11-26. How it is built is the delivering agent's. `ikigenba-team-template-seed-decisions.md` will be the delivery log. Not yet delivered.

Where this document made a pick the owner did not make in words, the pick is marked **[pick]**.

## Why

The owner is building toward the team computer: a shared Linux machine where each person and each agent on a team has an SSH login and they all work in one shared folder, with the same context, tools and data (`business/company/direction.md` in the brain repo). The folder is where that shared context lives.

Today accounts creates the folder empty, with git initialized and nothing in it (accounts design, D15). An agent that starts there learns nothing about what the folder is for or how to lay it out. The owner wants every new team to start from a template that tells its agents how to work, and that has them walk their people through finishing the setup.

This first version proves the process end to end: accounts seeds, an agent sees setup is unfinished, asks a few questions, records the answers in the folder and removes the notice. The questions are placeholders.

## The template

The template is built and published: `https://github.com/ikigenba/team-template`, public, MIT licensed, tagged `v1`. A working copy is at `~/projects/brain/code/team-template`.

Only the contents of its `seed/` folder are for the account folder. At `v1` that is:

- `AGENTS.md`: what the folder is, how agents use it, and a Setup section that sends the agent to `setup.md`.
- `setup.md`: three questions, where to write the answers (`team.md`), and the last step, which removes the Setup section and `setup.md` itself.
- `.gitignore`: ignores everything in `data/` except `.keep`.
- `data/.keep`: an empty place for the team's data.

The template's own `README.md` and `LICENSE` describe the template and are not copied.

## Outcomes

1. **A new account's folder is seeded with the template.** When accounts creates an account, `/srv/<account>` holds the contents of `seed/` at the pinned version of the template, and nothing else from the template repository.
2. **It is seeded once.** The seed happens when accounts first creates the folder, and never again. Not on a later apply, not after a restart of accounts or of the host, not on a replacement instance that comes up on the same data volume, and not when an account is created again over a folder a removed account left behind. The owner chose seed once on 2026-11-26: from the first minute the folder is the team's.
3. **A file the team deleted or changed never comes back.** Step 2 holds even when the folder no longer looks seeded. The walk-through ends by deleting `setup.md`, and it must stay deleted.
4. **A folder that already has content is never written to.** Seeding only ever fills a folder accounts has just made.
5. **A seed that was interrupted finishes.** If accounts or the host stops part-way through, the next apply completes the seed, without tripping over step 2. A folder is never left half-seeded for good.
6. **Seeded files belong to the team.** They have the same owner, group and permissions as a file a member creates there, so every member of the account can read, change and delete them, and nobody outside the account can.
7. **The seed is the folder's first commit.** The folder is already a git repository when accounts makes it. After seeding, the seeded files are committed, the working tree is clean, and there is no remote. The template repository's own history does not come along. **[pick]**, including whose name is on the commit; the account's own service account is the natural choice.
8. **Each release seeds one pinned version of the template,** starting at `v1`. Creating an account does not depend on GitHub being reachable. Moving to a newer version of the template is a change in the ikigenba repo and a new release. **[pick]**
9. **It works on a host made before this release.** An account created on `host01` after the release is seeded, without rebuilding the host.
10. **An account that exists before the release is not seeded.** `mg` on `host01` stays exactly as it is. **[pick]**, following from step 4.
11. **A seed that cannot be done is a failure that shows.** The account does not quietly become active with an empty folder; it fails or retries the way any other part of applying an account does. **[pick]**
12. **Nothing else about an account changes:** its group, service account, folder permissions, DNS name, users and the tools that manage them.

## Sequence

1. `accounts`: design, build, sandbox.
2. Release, pushed, and deployed to `us`.
3. Finish line.

## Prerequisites

- An SSO session for the ikigenba account. Renewed on 2026-11-26; check it before starting.
- The owner approved, on 2026-11-26, in these words: "wip1 is free to push changes to ikigenba (completely deliver them) test and verify with a new acme account". So this delivery pushes `main` and the release tag, deploys to `us`, and creates a real account on `host01`.
- `host01` is running on `us` with the account `mg` and its users `mike` and `grok`. It is the owner's team computer, in use. The delivery does not delete, rebuild, stop or resize it, and does not touch `mg`, its users or `/srv/mg`.

## Finish line

The next suite release is on `us`. Through the MCP gateway and SSH, an agent:

1. Creates the account `acme` on `host01` and sees it become active.
2. Adds the user `bugs` to `acme` with a key the delivery generates at `~/.ssh/id_ed25519_host01_bugs`, and adds an entry to `~/.ssh/config` so `ssh bugs@acme.metaspot.org` works as typed, in the form `localhost/AGENTS.md` in the brain repo gives (a `Match host … user …` block above `Host *`). It does not look the name up before the account is active.
3. Signs in as `bugs@acme.metaspot.org` and sees `/srv/acme` hold exactly the `v1` seed: `AGENTS.md`, `setup.md`, `.gitignore` and `data/.keep`, with contents identical to the template's.
4. Sees, as `bugs`, that the files can be edited and deleted; that `git log` shows one commit; that `git status` is clean; that there is no remote; and that a file created in `data/` does not show in `git status`.
5. Deletes `setup.md` and commits, as `bugs`. Then causes the host to apply again, and restarts accounts, and sees `setup.md` still gone and no new commit from the seed.
6. Sees `/srv/mg` unchanged, holding nothing but its `.git`, and `ssh mike@mg.metaspot.org` still working.
7. Leaves `acme` and `bugs` standing, with `setup.md` restored to its seeded state, so the owner can start an agent in `/srv/acme` and take the walk-through. **[pick]**

The report gives what each tool answered, the listing of `/srv/acme`, and how to remove `acme` and `bugs`. The owner then tests it themself by adding an account to `host01`.

## Deferred

- **Skills in the template.** The owner expects the template to carry skills later. `v1` has none.
- **Pushing the folder to a remote,** and the credentials for it. The owner: "we're not doing that part yet". It will become a step of the walk-through.
- **More, or better, setup questions.** The three at `v1` prove the process.
- **Bringing a later version of the template to a folder already seeded,** and recording which version a folder was seeded from.
- **Seeding an account that already exists.**

## Rejected

- **Fetching the template from GitHub when an account is created.** Account creation would fail whenever GitHub is unreachable, and the same release could seed different content on different days.
- **Cloning the template into the folder.** The folder's `origin` would point at our template, and the team's first push would aim at us.
- **Keeping part of the folder updatable by us.** The owner chose seed once: the team will decide where their repository is pushed, and the folder is theirs.
- **Changing the template in this delivery.** It is finished at `v1`. If the delivery finds a fault in the seed's content, it reports it and does not edit the template.
