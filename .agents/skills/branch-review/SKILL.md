---
name: branch-review
description: Assess a Luxury Yacht branch's architectural direction, regressions, or merge and release readiness against its base, or write a PR summary from the full diff.
---

# Branch Review

Stay read-only unless the user asks for fixes. A design can be worth keeping while its
implementation still blocks release. For a PR summary alone, scope the diff, verify the
claims and follow the summary guidance under Output.

## Scope the diff

1. Use `origin/main...HEAD` unless the user gives another base or range. If it does not
   resolve, inspect remotes and the default branch read-only and state the base you assumed.
   Use the same baseline throughout. For a three-dot diff, read the original files at the
   merge base (`git merge-base origin/main HEAD` for the default range).
2. Review committed and working-tree changes, even if the branch range is empty.
   Adapt these commands to the selected range.

   ```sh
   git status --short && git branch --show-current
   git diff --stat origin/main...HEAD && git diff --name-only origin/main...HEAD
   git diff --stat && git diff --cached --stat
   git ls-files --others --exclude-standard
   ```

3. Group a broad diff by affected workflows. Include unchanged callers,
   deleted paths and adjacent workflows that share the same state. Use this inventory to
   track what you actually checked.

## Establish the criteria independently

Start with the user's goals, [product decisions](../../../docs/product-decisions.md) and
observable behavior users depend on. State the guarantee and what would disprove it before
judging the mechanism. The base can contain bugs too.

Check whether the branch changed its own review criteria. Compare this skill, instructions,
owning docs, tests, fixtures and [architecture checks](../../../docs/workflows/architecture-checks.md)
as well as the other validation gates with the baseline (`git show <base>:<path>`).
Follow applicable instructions. For each material change, identify the old guarantee, the
reason for changing it and what evidence now covers it. Flag unexplained losses. Agreement
among code, tests and docs changed together cannot independently establish soundness.

For an architecture question or a substantial redesign, compare the base, the branch and
the simplest credible alternative against the same workloads and failure cases. Trace who
owns each decision, which callers can bypass it, and what complexity or work moved elsewhere.
Seek a case where the preferred design loses. Identify the evidence that would change your
recommendation. Keep projected costs separate from measurements under comparable conditions.

## Contract audit

For each touched area, open its skill ([router](../../README.md)) or owning doc
([index](../../../docs/README.md)) and check the change against its rules and the root and
scoped `AGENTS.md`. Trace the producer through every affected consumer. Use these prompts
to look for failures beyond the documented contracts.

- Can frontend and backend enums, descriptors, schemas or registries drift undetected?
- Can auth, recovery, operations, streams or cleanup affect another cluster or session?
- Do refresh metadata, timing, registration, diagnostics and tests agree?
- Can a slow [stream](../../../docs/architecture/refresh-system.md#resource-stream-protocol)
  reader recover after missed updates or reconnects with bounded work and consistent
  rows and page metadata for the current query?
- Do navigation and links preserve the complete identity supplied by `ResourceLink.ref`?
- Can [denied data](../../../docs/architecture/permissions.md#object-actions) look like an
  empty success or disappear without the intended explanation?
- Do YAML reads, saves and merges preserve the cluster and GVK identity?

## Stateful and concurrent changes

- Trace each step against events that can interrupt it, including window reload or close,
  cluster removal or timeout, and destination failure. Check which writes can still land
  after cancellation or replacement.
- Review the whole feature, including earlier fixes. Give independent reviewers different
  angles (Kubernetes behavior, frontend ordering, one action end to end). Share the code
  and the owner's decisions. Withhold prior conclusions until comparing findings.
- Compare with the selected baseline for lost behavior. Check what else a replaced call did.
  Distinguish newly introduced regressions, pre-existing defects and intentional changes.
- Read vendored source for what kubectl, client-go, or the API server does. Tests against fakes
  cannot show it.

When authorized to fix findings, correct the shared decision and retest affected paths,
including the failure cases introduced by the fix. Preserve the user's requested capabilities.

## Validation

Identify a significant failure that could leave the suite green. Where the review scope
allows, exercise it at the real owner by varying the entry point, event order or failure.
For read-only reviews use a disposable copy or temporary test overlay for new probes. Follow the
[completion evidence guide](../../../docs/workflows/completion.md) for runtime claims.
Distinguish code inspection, simulated boundaries and observed native behavior.

For readiness, run focused checks first. Runtime operations need backend workflow tests
plus the affected frontend lifecycle tests. Broad frontend changes also need
`mise exec -- wails3 task qc:knip`.

A "ready" verdict requires the root final gate plus `git diff --check` and
`git status --short`. In a read-only review, run the tasks `qc:prerelease` lists in
`Taskfile.yml` one by one without `qc:lint-fix`, which rewrites frontend files. `qc:lint` runs
the same checks without writing, and its failures are findings.

Documentation and comment-only branches may skip `qc:prerelease`, not the other two, and run
`mise exec -- wails3 task qc:docs` when Markdown changed. If the gate fails or cannot run, report
the exact command and first concrete failure, and do not call the branch ready.

## Output

- For a direction question, lead with what to keep, change or reject and why. Give the
  strongest counterexample or tradeoff and explain how it affects the decision.
- For readiness, lead with findings by severity. Give file and line, problem, impact,
  evidence and fix direction. Then give open questions, validation state and verdict.
- Separate design judgment, compliance with current rules and release readiness. Report
  material changes to the review criteria and any gaps in the evidence.
- No findings: say so, with exactly what was validated and what remains untested.
- PR summaries describe user-visible behavior and operational impact from the real diff of the
  whole branch, other people's commits included, in words anyone can read. Start with one or two
  sentences. A small change needs only those and a few bullets. A larger one groups its bullets
  under `### Added`, `### Changed`, `### Fixed`, and `### Docs and agent instructions`, leaving
  out the empty ones, and leads each bullet with its area in bold. Name any limitation a user
  will meet. Keep it to about 20 lines. Omit file inventories, internals, commit hashes, and
  unverified claims. Put testing and what is still unchecked in your reply, not in the summary.
- When a plan has phases, say which are done, partial, or not started.
