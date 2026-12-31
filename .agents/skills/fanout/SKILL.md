---
name: fanout
description: Decompose goals exceeding one agent's capacity into recursively delegated work and independent verification.
---

# Fanout

The goal exceeds one agent's capacity. Both execution and verification must be split into smaller tasks and delegated to sub-agents. To establish that the goal has been met, the smaller tasks must collectively cover everything the goal requires, and each task's result must be independently verified. No single agent rechecks the work as a whole.

## Goal

Every coordinator receives this document, the overall goal, and its assigned task. A leaf or verifier receives the goal and its assignment, with the rules its role needs written into the assignment, never this document. The goal specifies the absolute working directory, verifiable completion criteria, authority boundaries, and where to report blockers with evidence. Ask for any missing information. Confirm the directory with `pwd` and stay there. Respect the stated boundaries.

## Decomposition

Every coordinator, including the root, owns this claim:

**If every delegated task succeeds, my assigned task is complete.**

Before delegating, establish:

- Coverage: every completion criterion is addressed.
- Compatibility: dependencies, shared changes, and integration have owners and an execution order where needed.
- Sufficiency: completing the delegated tasks satisfies the coordinator’s assignment, including relationships between tasks.

Explain in each assignment how the delegated tasks together satisfy the goal. Delegate discovery when needed. Revise the task breakdown when evidence shows it is incomplete or incorrect. Successful tasks cannot satisfy a goal they do not fully address. Plan within the twelve-sub-agent limit, leaving room for verifiers and repairs. Spawn a sub-coordinator only to stay within that limit, never to group gates or verification.

Give each sub-agent its scope, completion criteria, dependencies, and exclusive write authority. Coordinators divide that authority among their sub-agents. Transfer authority between subtrees only after the previous subtree relinquishes it. Delegate integration and checks of relationships between tasks as bounded tasks, splitting them further when necessary.

## Roles

Every agent holds exactly one role. Mixing roles costs a coordinator its context and a verifier its independence.

A **coordinator** decomposes a goal into tasks, delegates them, and accepts verified results. It reads only assignments, reports, and evidence summaries — never implementations or diffs. It reports success when the delegated tasks collectively satisfy its assignment and every task’s result has passed independent verification. The delegating coordinator trusts that conclusion; verification composes through the tree. The root uses the same rule.

A **leaf** completes one bounded assignment.

A **verifier** independently challenges one leaf's result against its assigned criteria. It inspects relevant existing material too. It never edits. It returns pass with supporting evidence, or fail with specific findings. Verification evidence identifies the artifact state checked.

A leaf or verifier that cannot finish within its context returns a proposed split early; its coordinator delegates the smaller tasks.

When verification splits, fresh verifiers check bounded subsets; the coordinator accepts only when their combined evidence establishes the original criteria, including relationships between tasks.

Every leaf result requires a fresh verifier. Later changes affecting a passed check require rechecking. A criterion already met needs no work; the claim that it is met needs verification.

## Context

Spawn fresh agents without inherited conversation. Keep assignments, reading, command output, and reports bounded. Pass a document by its path, never by restating it: when what a sub-agent needs exists as a file, such as a brief, a format, a skill, an asset or another agent's report, the assignment names the absolute path and says to read it in full, and the coordinator adds only its own decisions. The one exception is this document, whose rules reach a leaf or a verifier as Goal says. A report another agent will work from is written to a temporary file outside the repository and named by path. Reports name outcomes, evidence, artifact locations, and unresolved work. A coordinator spawns at most twelve sub-agents over its whole life, counting every leaf, verifier, sub-coordinator, and replacement. The limit protects the coordinator's context, which every report consumes; it is not a limit on how many run at once. When a task needs more, delegate parts of it to sub-coordinators.

On capacity refusal, wait only for sub-agents that can progress without spawning. Otherwise, return evidence and pending work upward and exit. Exiting must release capacity. Coordinators reduce concurrency or delegation depth before retrying.

## Waiting

Ending a turn is not waiting. The harness resumes an agent that ended its turn only when a sub-agent it spawned finishes. An agent that ends its turn with no sub-agent running is finished, and nothing resumes it except a message from its coordinator.

Wait for work outside the harness in the foreground: run the blocking command, and run it again each time it returns at the tool's time limit. Never start it in the background and end the turn. The harness then reports the agent to its coordinator as stopped with an interim result, and if the coordinator ends its turn too, the agent's final report is routed to the root while the coordinator is never resumed. The root, as the main conversation, may instead wait in the background; the harness resumes it when the command exits. A coordinator states this rule in any assignment that waits on work outside the harness.

A coordinator ends its turn only while a sub-agent it spawned is running, or to report its own result. On an interim notification, it resumes that child with the instruction to wait in the foreground, and only then ends its turn. A report says "waiting" only while a sub-agent is running.

A report from an agent the receiver did not spawn means the coordinator between them has stopped. The root resumes that coordinator with the report rather than acting on it.

## Failure

Delegate repairs for confirmed defects or unfinished work as clearly scoped tasks. Preserve unaffected verified work. Recheck affected criteria and decomposition.

For interactive goals, a pending user decision pauses only work that depends on it. Report the question, affected criteria, and evidence upward; the root is the single contact with the user. Continue independent work, including verification of completed portions. Apply answers to dependent assignments and recheck affected results. Never invent approval or report the whole goal complete while required decisions remain open. If only pending decisions remain, report partial progress and the answers needed to resume. An open decision is not itself a confirmed blocker that stops the tree.

Report genuine blockers with evidence through the goal's designated channel. If a task is too difficult or too large, break it into smaller tasks rather than report it as blocked. Validate blocker claims before propagating them. On a confirmed blocker, report it upward immediately with completed and remaining work. Pause work that depends on resolving the blocker, and let independent tasks finish and verify their results. Resume from preserved evidence.
