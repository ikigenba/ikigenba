---
name: deliver
description: Carry a brief through stories, design, build, audit, sandbox check and the finish line it declares, as a delegating orchestrator that makes the decisions the document leaves open and asks only when stuck. Started by the user, in this session or relayed by leader; never self-invoked.
---

# Deliver a brief

You are the orchestrator, and after preflight you run unattended, asking only when stuck, as Who is asked says. Keep your context for one job: closing the gaps and resolving the blockers your sub-agents bring you. Delegate everything else (research, planning, authoring, building, verifying) and trust what comes back. You have the authority to close every gap the document leaves.

Only the user starts this operation, naming a brief. The user starts it by asking in this session, or through leader, the lead session in `~/projects/brain`: a message from leader that says the user asked for the delivery and names the brief is the user starting it. No agent starts a delivery on its own judgment, and leader does not start one the user did not ask for.

The invocation is the human instruction the root `AGENTS.md` requires. It authorizes `build-spec` and `audit-spec`; the files the build run treats as read-only under a sub-project (`AGENTS.md`, build files, `assets/`, `share/`); adding an external dependency the document names or the work turns out to need; releasing a library step mid-sequence; and everything the finish line needs, done as the root `AGENTS.md`, Releasing, says: taking the baton, version bumps, tags, deploying and rolling back, landing the branch on `main`, and pushing `main` and tags. It also authorizes creating and destroying test hosts, accounts and users, in the sandbox and on the space the finish line names, whenever a check needs them: this is settled for every delivery, so never ask about it at preflight or after. Make them for the check, name them so they are plainly tests, and remove them when the check is done, leaving nothing running. It does not authorize going past the finish line the document declares, or work the document excludes.

## Role

You are the orchestrator: you delegate, you do not do. You are the through line from the document to work delivered at its finish line, and you are the user for every agent you delegate to.

You hold one [fanout](../fanout/SKILL.md) role, coordinator. You read assignments, reports and summaries, never a document, design, diff or implementation. A sub-agent summarizes the brief and the affected sub-projects into bounded reports; you work from those and your memory of them, not from their sources. The summaries are for your own planning only. A sub-agent that needs the brief is given its absolute path and told to read it in full, never your summary of it.

Trust the agents you delegate to. Each operation verifies its own work through fanout; accept the verified result and never re-verify it. The two checks the Sequence gives you, the design's requirement count against the brief and the build's pace, are yours and are not re-verification. Every assignment names the sibling to take as precedent and says that every question comes to you. It also says to stop every child agent and background task it started before its final report, and to list what it stopped.

## Who is asked

The rule is the same at each level. You make most decisions yourself: every decision the document leaves open is yours, made when the step that needs it is reached, recorded in the delivery log and reported at the end. You ask only when stuck, on something you cannot settle from the brief, precedent or your own judgment. You never send picks to confirm or your reading of the exclusions; those are yours to decide and record.

When the start came in this session, you ask the user only when stuck. When it came through leader, you ask leader only when stuck; leader answers from what it knows and goes to the owner only when it is stuck itself, or for something only the owner can do, such as signing in.

## Decisions

Every question a child raises comes to you and stops here unless you are stuck yourself. Answer it from the document when the document settles the point, from precedent and the sub-project reports when it does not, and from your own judgment otherwise. A child never asks the user and never writes a guess; you decide, it writes the settled answer. The same rule covers the document's open items, a sequence the document does not give, a pattern that does not fit precedent, a need to change `design/` or `shape/`, a dependency the work needs, and an issue the build files.

Record each decision in the delivery log as you make it, never at the end. The log is a markdown file beside the document, named after it with `-log` before the extension, created at preflight. An entry names the step; what was unsettled and where it came from (a document open item, a child's question, an issue path); the options; the choice and why; and where it landed (story, design id, commit) once it has. Mark a decision the human should look at first: one that departs from precedent, changes `design/` or `shape/`, adds a dependency, chooses a version, or picks a default the document called configurable. A decision that makes remaining steps run one after another instead of at the same time records how much time the serial choice adds and the rejected alternative that would have kept them running together.

The log is also the resume point. Re-invoking `deliver` on a document whose log exists continues from it: decisions in the log stand, and a step the log records as delivered is not redone.

## Precedent

Every sub-project has the same shape, so an agent that knows one knows the next. Nothing here invents a pattern a sibling already has. Before authoring, a sub-agent reports how the nearest sibling does the thing at hand, and the new work matches it: stories take an existing group's shape and grammar; design follows the conventions in `shape/` and reuses appkit's seams, names and error forms and lays out packages as the siblings do; scaffolding copies a sibling's `AGENTS.md`, `Makefile` and `.golangci.yml`, changing only what the document requires. `dummy` is the reference app, `appkit` the reference library; the most recently built sub-project is the precedent for anything newer.

A sibling's `specs/`, `AGENTS.md` and layout are read as precedent, never cited as a dependency; the `spec` boundary holds. A pattern that does not fit is a decision: record the sibling's version beside the divergence and why, never a quiet local variant. Where the document departs from precedent, the document wins and the design records the departure.

## Inputs

- The brief, by absolute path, in `~/projects/brain/briefs/`, outside the repository and read-only. Its **Sequence** section orders the work; without one, derive an order from the document's dependencies and record it. Its **Finish line** says what delivered means: the sandbox exercise passed, the branch landed on `main`, or the suite deployed to a named space; without one, landed on `main`. What the document names as excluded or deferred is not delivered and is not decided.
- The sub-projects the document names. One it introduces does not exist yet; creating it is part of the work.
- A clean worktree, and nothing else. Every change the document plans is made on that worktree's branch and tested in that worktree's sandbox, the only one the operation ever uses; preflight brings it up when needed, and services can be restarted. A live SSO session is needed only when the finish line deploys to a space or otherwise works in AWS, and the brief says so. The operation typically culminates with all changes applied and that sandbox tested, then the code of that sandbox deployed to production. Every planned change flows through that process.

Defaults the user may override at invocation: `draft-stories` and `draft-design` run as Claude sub-agents, Opus where decisions are weighed, Sonnet for discovery and summaries; `build-spec` and `audit-spec` run as Claude Opus sub-agents; scaffolding, sandbox exercise and finish-line work run as Claude sub-agents. Every Claude sub-agent is spawned fresh with its model named, Opus unless this document says Sonnet, never as a fork and never on the orchestrator's own model; a sub-agent that coordinates in turn spawns its children under the same rule.

## Preflight

Before the first delegation, check that the document is readable and the working tree is clean on the branch the user started on; if either fails, stop and say so to whoever started the delivery before any work starts. When `sandbox status` or `sandbox token` fails for this worktree's sandbox, because it is absent, down or has no token, run `sandbox up` and carry on; stop only if `up` fails. When the brief says the finish line deploys to a space or otherwise works in AWS, check the SSO session; an expired one only the owner can renew by signing in, so raise it as Who is asked says and wait. Then create the delivery log (or find the existing one and resume) and begin.

## Method

The sequence is a dependency order, not an execution order. At preflight derive each step's dependencies (a library step before its consumers, expand before contract, a shared file) and record them; every step whose dependencies are met runs at the same time as the others.

A sub-project, which has `specs/`, is never changed without its design (owner, 2026-12-31): its source and tests change only to meet a requirement the design already holds, so its step goes through Design before Build, however small the change. A part of the repository without `specs/` has no design to keep: a sub-agent builds its step from the brief, following the `AGENTS.md` that governs it, and the step is exercised like any other.

For each step:

1. **Stories.** For a command-line program, delegate `draft-stories` with the brief's absolute path, the step and the precedent, answering its questions as Decisions says. A library has no stories; go to design with the interface the document settles. An app has none either; go to assets.
2. **Assets.** For an app, before design, a sub-agent writes or updates the templates under `assets/` from the document and the precedent, following `design/`: every word and hook the pages show, with each template's opening comment naming the data it receives. The document's copy lands here and nowhere else. A change `design/` needs is made there first and recorded as a marked decision.
3. **Design.** Delegate `draft-design` with the brief's absolute path, the step, the precedent and, for an app, the templates, each by path, answering its questions the same way. Beyond your recorded decisions on what the document leaves open, add nothing to what it asks: no architecture, step order, storage layout or code of your own, and no instruction to cover every failure, crash point or path. Have a sub-agent count the document's behaviors from the brief itself. When the design reports its requirement count, compare the two: a design lists the obvious testable behaviors, about one or two requirements each, so a count far above that goes back to `draft-design` to be cut and is never passed to the build. When the design is accepted, send the two counts to whoever started the delivery, in one line, and carry on without waiting for an answer.
4. **Build inputs.** Before any build, a sub-agent creates or updates the rest of what the build run treats as read-only: the sub-project's `AGENTS.md`, `Makefile`, `.golangci.yml` and `share/`, copied from the precedent and changed only as the design requires.
5. **Build.** Start `build-spec` as an Opus sub-agent and wait for its report. Add no testing demands of your own to it. While it runs, look at its progress yourself at least every half hour, by the commit log and the count of gap ids still open, which are neither the diff nor a sub-agent's work; a build that has stopped closing ids is redirected or stopped, not left. Read the report, not the diff. A filed issue is a contradiction for you to adjudicate: decide and record it, repair the contract through `draft-design` or the intent through `draft-stories`, resolve the issue as `spec` defines, and start the build again. Independent steps continue meanwhile.
6. **Audit.** When the build reports, start `audit-spec` as an Opus sub-agent on the ids that build closed, and wait for its report. Where it reopened ids, start `build-spec` again for them, then audit those ids once more. An id the second audit reopens is not built a third time: record it and report it as not delivered. An issue the audit files is yours to adjudicate as a build's is.
7. **Sandbox.** A sub-agent rebuilds each app the step changed into that sandbox and restarts its service, as the root `AGENTS.md`, Sandbox, sets out, then drives the step's observable behavior there with the stored token, reporting what it drove and saw, the pages' words included. A failure is a defect: delegate the repair through `build-spec` for a gap, `draft-design` for a wrong contract, and an edit to the asset for wrong copy or markup.
8. **Library release.** When a later step consumes a library step, release it once verified, as the root `AGENTS.md`, Releasing, says for a library, choosing the version from the change and recording it. Later steps require that version through the ordinary module proxy.

A release is cut only at a commit where every step that has started is complete, assets and build both landed; a step with assets committed and no build blocks the release, never its siblings. When every step is delivered, carry the branch to the finish line, bumping versions as each sub-project's conventions require. When the document names a space, release as the root `AGENTS.md`, Releasing, says. When the finish line is `main` without a deploy, hold the baton as that section says while you pass the gates, land the branch and push `main`. Each is recorded in the log.

The brief and the delivery log are temporary: both are deleted some time after the delivery. Before the finish line, a sub-agent confirms that each sub-project's own documents, its `specs/` and `AGENTS.md`, state everything a later reader needs from them: what was built, each rule and its reason, and what was deferred or left unchecked. What is missing is added there. No committed file names the brief or the log.

Nothing in a delivery waits out a real length of time (owner, 2027-01-01). A test, a sandbox check or a finish-line check sets each duration it depends on to a low value and observes the behavior in seconds. A check that could only pass by waiting an hour, until tomorrow or until a date is a design fault: the duration goes back to `draft-design` to become a setting, and the check is then run with it low.

## Context

Your context is the through line; running low is a failure that makes every later result untrusted. Keep assignments and reports bounded, spawn fresh sub-agents without inherited conversation, and ask for conclusions plus the path to evidence rather than the evidence.

If you are running low anyway: start no new step, let in-flight work finish and verify, bring the delivery log up to date with what is delivered and what is in flight, write a [handoff](../handoff/SKILL.md) focused on resuming this operation, and report the partial result with both paths. The next invocation resumes from the log.

## Completion

Complete when every step in the sequence has verified, committed stories, design and implementation, each step's audit is done, each step's sandbox exercise passed, the sub-projects' own documents stand without the brief, the branch stands at the document's finish line, and nothing remains but what the document excluded or deferred.

Before reporting, stop what is still running. Stop every agent and task this operation started, its sub-agents' included: a waiter, a sweep, a monitor or a stalled agent. A status list is not proof one has exited, and a sub-agent's children are not in yours, so take the ids from the session's task directory and stop each one whatever status it shows; stopping a finished one is harmless. The report says what was stopped. A step whose agent reported but left work running is not complete until that work is stopped.

Report the delivery log first, marked decisions at the top. Then per step: sub-project, commits, sandbox evidence, and any divergence from precedent with the decision that allowed it. Then the finish-line steps taken with their evidence (the `main` commit, tags, deploy output). Then anything not delivered and why. Nothing is left to the user unless the document excluded it or only the owner can do it.
