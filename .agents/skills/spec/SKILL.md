---
name: spec
description: The specs/ system — layout, requirement ids, the canonical gap, the sub-project's AGENTS.md, issue filing, and the story and design formats. Shared foundation for the draft-stories / draft-design / build-spec / audit-spec skills.
---

# specs/

Spec-driven development: designs define the contract, a mechanical gap says what is unbuilt, and every requirement is tracked by an id that names exactly one text.

The specs describe the **current target**, not a commitment to earlier designs. A design iteration may replace names, boundaries, and behavior that earlier iterations established, and the code then realizes that replacement completely. Existing code, tests, and package layout are not compatibility obligations unless a current requirement states one. Superseded requirements are deleted from the design; git holds the history.

## Layout

- `specs/stories/` — user stories, one group per file (`S<int>-<slug>.md`). The intent the designs realise; written first, carry no ids. Present only for a command-line program, whose literal output is its product. Absent for a library, whose intent is the interface agreed in conversation, and for an app, whose intent is the brief that delivers it or the intent agreed in conversation, together with the templates under its `assets/`; `draft-design` locks either in. The sub-project's `AGENTS.md` says which kind it is. Format: `references/story-format.md`.
- `specs/design/` — design documents (`D<int>-<slug>.md`). Authored by `draft-design`, never by the build run.
- `specs/issues/` — escalation channel; one markdown file per open issue, named `<slug>.md` (issues carry no minted id).
- `AGENTS.md` — beside `specs/`; declares the sub-project's toolchain, test files, gates, and commit conventions (below). Authored outside the build run, which treats it as read-only.

Those entries are the whole of `specs/`. Nothing else is created under it: no review, evidence, ledger, or progress files.

## Requirement ids

Designs are never frozen. Any requirement can be replaced at any time, and a requirement is never a reason a design cannot change; only the build run and `audit-spec` treat the design as read-only. The one rule is about ids, not about the design: **an id names exactly one text**. New text means a new id.

- Mint every id with `idgen`; ids have the form `R-XXXX-XXXX`. `idgen` guarantees global uniqueness. Only `draft-design` mints ids; the build run and `audit-spec` never invoke `idgen`, and it is not part of the toolchain `AGENTS.md` declares.
- Never hand-author or reuse an id. Once minted, an id is bound to the text it was minted for.
- To change a requirement's text at all — including a pure rewording — delete that requirement and mint a new id for the new text. The gap is computed from id presence alone, so text edited beside an existing id is invisible and never gets applied. See `references/design-format.md`.

## Tagging and the gap (canonical)

Every test marks the requirement id it covers with the id in a comment, or in a string where a comment cannot sit. The id appears verbatim so it is greppable. This is the single source of truth for how ids are tagged and found; every consumer — the build run, `audit-spec`, a human — relies on it identically.

Enumerate ids over two file sets — the design documents, and the sub-project's test files as declared in `AGENTS.md` (the same declared set for every consumer, so all compute the identical gap):

```
design ids: grep -rhoE 'R-[A-Z0-9]{4}-[A-Z0-9]{4}' specs/design            | sort -u
test ids:   grep -rhoE 'R-[A-Z0-9]{4}-[A-Z0-9]{4}' <AGENTS.md test files>  | sort -u
```

The gap is the diff: an id in design but not tests must be **added**; an id in tests but not design must be **removed**. Presence alone defines the gap; adequacy is judged separately (audit, and the adversarial check inside the run). A revision that replaces a requirement therefore appears as a paired add and remove, and the pair is landed together so the old shape is retired, never bridged.

## Tests prove by use

A test proves a requirement by using what it declares: it imports the package, calls the function with the declared signature, constructs the type with the declared fields, runs the command with the declared flag, requests the declared route, and asserts the outcome. A name or shape is verified because using it compiles and behaves as stated. A test never reads the module's source, layout, or `go.mod`, and never parses source to check how something is written. Reflection at run time on a compiled type or value is use, not reading source (owner, 2026-12-31). A requirement is provable only if a test the sub-project's `AGENTS.md` permits can tell a compliant implementation from a non-compliant one. A requirement that use cannot reach is not a requirement.

## Copy is not contract

Text is contract only when a program parses it: a command's stdout, an error line a caller matches, a header, a JSON field, an MCP result's shape. Text only a person or an LLM reads is **copy**: page text, headings, labels, a page's markup and its classes, ids and attributes, a description, a tool's description. Copy lives in exactly one place, a template under `assets/` or a named constant in the source, and nowhere else. One exception: a member description that appkit declares as a constant (the `paging` members `page`, `limit` and `next`) is repeated verbatim in the Go struct tag that carries it, because a tag is a literal; the constant stays the copy's one home and a test proves the tag's value equals it. A requirement never quotes copy; it names the template or the constant. A test never spells copy: it references the constant, or executes the named template with the data the requirement says and compares, or checks that a value it supplied appears in a body. It never looks for a word, a tag, a class or an id. A copy change is then an edit to one asset or one constant, with no id, no gap and no test touched. The design format says how a copy constant is declared.

## The sub-project's AGENTS.md

Each sub-project has an `AGENTS.md` beside `specs/` that declares how the sub-project is built and tested: its toolchain, its test files (the file set the gap is computed against), its gates, and its commit conventions. That directory — the parent of `specs/` — is the sub-project's working directory: every gate command and path is relative to it, and a monorepo may hold several such sub-projects below one git root. The git root's own `AGENTS.md` is repo-wide guidance and never stands in for a sub-project's `AGENTS.md`; the sub-project's `AGENTS.md` is always the one that sits beside `specs/`. It is read-only to the run. It must declare:

- **Toolchain**: the tools and versions the gates need. `idgen` is never listed here; it is an authoring tool, not a build tool.
- **Test files**: where the sub-project's tests live (the file set the canonical gap greps for ids).
- **Gates**: an ordered list of exact commands, each of which must exit 0 to pass — there may be several (for example tests, end-to-end tests, and linting). All must pass, with no skips laundering a failure. A per-finding suppression comment (`nolint`, `eslint-disable`, and the like) is a skip: the run never adds one; a finding it cannot fix below the contract seam, or believes is wrong, is filed as an issue for adjudication outside the run.
- **Commit conventions**: the phase-commit message format; attribution is the repository's rule, not the sub-project's. Default:

  ```
  <imperative summary of the phase, <=50 chars>

  <optional: one or two lines on what changed and why>

  Requirements: R-XXXX-XXXX, R-YYYY-YYYY
  ```

  The `Requirements:` trailer lists the phase's ids, so history stays greppable by id like the tests.

If a required tool or version is absent, a gate cannot run; that is an issue (an environment blocker), never a pass or a skip.

## Sub-project independence

A monorepo holds several sub-projects below one git root; each is independent and stays that way. A sub-project's `specs/` govern that sub-project's own directory and nothing else.

- **Never reach into a sibling's tree.** No requirement names a path inside another sub-project, builds or reads another sub-project's source, or writes into another sub-project's directory.
- **A sibling is consumed only as an installed external tool**, with the same standing as `ssh`, `git`, or a compiler: its published interface, never its internals or which release of it to use. See `references/design-format.md`, "Depending on an external tool".
- **Dependencies point one way and are declared.** If two sub-projects would each have to know about the other, one of them is wrong. A need only the other sub-project can satisfy is filed in `specs/issues/` for adjudication outside the run, never designed around by reaching across the boundary.

## Filing an issue

`specs/issues/` is the escalation channel for friction that cannot be resolved in-role — a wrong seam, contradictory requirements, a missing dependency, broken tooling. It is distinct from a gap a builder can close within the current contract. Only the unattended runs file issues: `build-spec` and `audit-spec`. An interactive skill such as `draft-design` has the user present and asks instead.

- One markdown file per issue, named `specs/issues/<slug>.md`. Issues carry no minted id; nothing outside `draft-design` invokes `idgen`.
- Contents: filing context, the requirement id(s) involved, the friction, why it is unresolvable in-role, evidence (conflicting ids, failing command output), and a suggested resolution.
- An issue must carry proof; a vague "cannot proceed" issue is invalid.
- Resolve by deleting the file (git holds history). The gate is simply whether `specs/issues/` is empty.
- Any open issue halts the build run.

## Operations

Each operation is a sibling skill. All five load this one for the shared rules above.

- `draft-stories` — turn the user's intent into stories under `specs/stories/`, new or updated, grilling the user for what the intent leaves open. The format is `references/story-format.md` in this skill.
- `draft-design` — author a design by recursive delegation from user stories, for one sub-project at a time. The design format and id rules it authors against are `references/design-format.md` in this skill.
- `build-spec` — close the mechanical gap by recursive delegation.
- `audit-spec` — audit adequacy of tests for ids already proved on both sides.

`draft-stories`, `draft-design`, `build-spec`, and `audit-spec` each load
`fanout` for delegation and independent verification. Invoke the desired
operation directly; naming `fanout` separately is unnecessary. Each operation
supplies its own goal, completion criteria, authority, and reporting channel.

`build-spec` and `audit-spec` are gated: only the user starts one, directly or through `deliver`, and no operation starts one on its own. Each commits, edits tests, or both.
