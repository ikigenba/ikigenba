---
name: draft-design
description: Turn user stories into design using fanout, with verified story coverage and contract consistency. Produces design, not implementation.
---

# Stories into design

Invoke this skill directly. Load [fanout](../fanout/SKILL.md) for execution
and verification, and [spec](../spec/SKILL.md) with its
[design format](../spec/references/design-format.md) for authoring rules,
permanent ids, and consumer-usage review. The root is a fanout coordinator.
This skill supplies the goal below; fanout owns the agent roles,
decomposition, ownership, verification, capacity handling, and repairs.

## Goal and authority

Produce a coherent, testable public contract for one sub-project. For a
command-line program the input is the selected story groups. For a library
it is the public interface agreed with the user in this conversation:
present it at a high level and get agreement before authoring; this
operation locks it in. For an app it is the brief the user or
`deliver` names, or the intent agreed in conversation, together with the
templates under the sub-project's `assets/`, which exist before this
operation starts: each template's name and the data its opening comment
names are inputs, and its words and markup are copy the design never
states (`spec`, "Copy is not contract"). A template a decision needs that
is missing or cannot show a named state is reported to the user, never
designed around. Finish all work
possible from available inputs while carrying unsettled user decisions to
the root.

Resolve the selected sub-project to an absolute directory; ask if context does
not identify it. Read applicable ancestor guidance and its own `AGENTS.md`;
never use the repository root's `AGENTS.md` in its place. Supply that
directory, selected story sources, this skill, and the completion criteria to
the fanout assignments. Missing design may be created.

Stories in `specs/stories/` supply the current intent and may be reconsidered
with the user. Report proposed intent changes for authoring through
`draft-stories`; this operation's output is design. User-supplied external
story sources may be read without broadening output authority. Existing design and relevant code establish the
current target, not a compatibility obligation. Respect spec's sub-project
boundary; do not inspect sibling internals. A sibling's `specs/` and
`AGENTS.md` are precedent: read them to match their patterns, never to cite
them. Design follows the suite's conventions in the repository's `shape/`
and records any departure from an entry there.

Repository writes are limited to `specs/design/`. No source, test, story,
issue, or review-file changes. Do not start `build-spec`.
The root commits the design once verification passes (see "Committing").
Report blockers and unresolved decisions to the user, not `specs/issues/`.

## Authoring and review

The design format is the most important thing an agent working on design
knows, so authoring, review and the other checks stay apart, each done by
agents that do nothing else:

- **An author** writes one design document and nothing else. Its assignment
  begins by naming `spec`'s `references/design-format.md` by path and telling
  the author to read it in full before anything else. The author takes no
  inventory, stubs nothing, runs no gate, counts no coverage and builds
  nothing. A repair to a document is an author's assignment like any other.
- **A design reviewer** judges one document against the design format and does
  nothing else. Its assignment names the format the same way and tells the
  reviewer to read it in full first. It is a fresh
  agent that authored nothing. A requirement that names or describes internal
  code fails the review, and so does any other breach of the format. Every
  new or changed document needs a reviewer's pass, again after each repair,
  and no design is committed before every document has passed.
- **The other verification.** The format criteria below (public contract
  only, observable outcomes, copy, canonical requirement form) are the design
  reviewer's. The rest, coverage, provability, memory bounds, gates and
  agreement across documents, is done by other agents, never by an author or
  a design reviewer.

What is settled ahead of dependent authors is what "Coverage and design
work" names, and no more. No one writes an architecture for authors to
follow: no step order, no storage layout, no algorithm, no code.

## Coverage and design work

Delegate an inventory of the inputs' outcomes: the stories and their
acceptance criteria, or for a library the agreed interface and its consumer
tasks, or for an app the decisions and the templates with their data, using
stable source locators rather than minted ids. For stories without explicit criteria,
identify their stated outcomes and distinguish them from open questions.
Track, for each of those outcomes, its owning scope, requirements, verified
result, exclusion, or pending decision. Partition the inventory when needed;
coordinators retain bounded summaries.

Partition by public contract or design seam; several stories may share one.
An author owns one design document; a change that spans several documents
is several authors. An author reads the requirements it needs, never a
whole document it does not own.
Assign ownership of design numbering and folder-wide padding changes. Shared
vocabulary, ownership, dependency direction, and interfaces must be settled
and verified before dependent authors draft against them. Changes return to
the owning scope and trigger review of affected consumers.

Authors establish relevant existing behavior and reconsider whether the
package owning each exported name still fits. Capture a changed owner as a
structural requirement, proved by importing the name from its new package.
Author structural and behavioral requirements under the canonical rules,
minting ids with `idgen`. Preserve unchanged requirement text byte-for-byte;
changed text gets a new id, and so does every requirement citing a re-minted
id. Tests are not a reason to re-mint: the build rewrites tests the revision
makes stale. Every requirement must trace to a story outcome
(for a library, an agreed consumer task) or a public declaration supporting
one, and must be provable by use.

Supply complete consumer tasks using exactly the proposed contract. For
revisions, show current and proposed usage. Usage review must
expose missing declarations and incoherent interactions, not merely show that
each declaration can be mentioned in isolation.

Prove each external fact a new or changed requirement states, within the
user's authorized scope and according to the design format's proof rules,
before writing that requirement. A requirement already in the design is not
proven again.
Use installed public interfaces and published documentation for sibling tools,
never their source or design; precedent read from a sibling's design proves
nothing about its behavior. Do not invent evidence or claim drafting
performed a check.

## User decisions

Children report unanswered questions and contradictions with source criteria,
evidence, affected decisions, completed work, and what would resolve them.
The root collects and deduplicates these. Correct defects
that available evidence resolves; do not send technical choices to the user
merely because they require work.

Pending user decisions pause only dependent work, following fanout. Finish
and verify independent portions, including those in a partly settled document.
Never mint an arbitrary answer into the contract. A genuine blocker uses
fanout's stop-and-report behavior through the user channel above.

Use [grill-me](../grill-me/SKILL.md) at the root to settle remaining intent,
one question at a time with a recommendation, once available work is exhausted
or when the user requests that interaction. Apply answers as they arrive and
resume affected work. Do not repeatedly redelegate a question without new
evidence or treat an assumption as user-approved.

## Completion criteria

Verification must establish:

- Every new or changed document passed a design reviewer after its last
  change.
- Each assigned outcome is covered by testable normative requirements,
  including relevant failures; id permanence and canonical format hold.
- Public names, shapes, ownership, and behavior are explicit, without hidden
  build-time design decisions, unsupported product behavior, or private
  implementation prescriptions.
- Consumer tasks use the declared surface and accomplish their story outcomes.
- Each new or changed requirement is provable: a verifier can sketch a test
  the sub-project's `AGENTS.md` permits that fails when the behavior is
  missing. No verifier hunts for defects that could slip past such a test,
  and no requirement is added, split or tightened to close one off. A test
  rule a requirement needs goes to the user as a decision. A wrong word,
  tag or hook in a template is not such a defect: copy is the asset's, and
  a requirement that would guard it is removed, not tightened.
- Behavioral requirements state observable outcomes at public seams, never how
  the code produces them.
- Memory is bounded. For every operation a verifier asks what it holds at
  once and which requirement states that bound; one whose answer grows with
  its data, or that no requirement bounds, is redesigned.
- No requirement quotes copy or names a hook, and every copy constant is
  declared without a value (`spec`'s design format, "Copy").
- The contract passes the declared gates. In the worktree the operation was
  started in, never another worktree or a copy of the tree, stub the declared
  public surface, write the consumer tasks as code against it, and run the
  sub-project's gates, then remove every stub and task file so the tree holds
  only the design before anything is committed. A shape the gates reject is
  redesigned; it is never left for the build.
- Contracts agree across documents. Assign each shared boundary and story
  spanning documents as bounded integration work; local coverage alone is
  insufficient.

Every input criterion needs a verified result, explicit user exclusion, or
specific unresolved decision; the last means the design is incomplete.
Verification covers completed portions even when other decisions remain open.
If existing design already satisfies the inputs, verify it without rewriting.

Delegate final coverage reconciliation and, where tests and the
sub-project's `AGENTS.md` exist, canonical gap measurement, including adds and
removals from revised ids. These are bounded report-producing assignments, not
a root review of the whole design. For a new sub-project report absent
implementation; do not invent test results or run build gates against
unwritten code.

## Committing

The operation is not complete until its design changes are committed. Once
the completion criteria hold, the root commits exactly the `specs/design/`
files this operation wrote, and nothing else, on the current branch. The
message follows the sub-project's `AGENTS.md` commit conventions. Its
`Requirements:` trailer lists the ids this operation added, and the message
ends with the repository's attribution trailer. A partial draft is not
committed: report it as partial, with its files left uncommitted.

Report consumer usage first, then design paths, the commit, the number of
requirements added, changed and removed, coverage counts, the implementation gap, and consolidated unresolved work.
Distinguish a partial draft from a complete design. Completion requires
verified coverage, consistent contracts, and no unresolved design decisions. Never claim that the design has been
built.
