---
name: branch-review
description: Review a Luxury Yacht branch for merge readiness, production readiness, PR-summary quality, or current-diff risk using read-only git state, repo contracts, and validation evidence
---

# Branch Review

Return a merge-readiness verdict from the code, tests, and current validation state: is the
work complete, correct, safe to release, and a real improvement, and was anything important
missed? Stay read-only unless the user asks for fixes.

## Scope the diff

1. Use `origin/main...HEAD` unless the user gives another base or range. If it does not
   resolve, inspect remotes and the default branch read-only and state the base you assumed.
2. Review committed and working-tree changes. An empty branch range does not excuse
   skipping modified, staged, or untracked files:

   ```sh
   git status --short && git branch --show-current
   git diff --stat origin/main...HEAD && git diff --name-only origin/main...HEAD
   git diff --stat && git diff --cached --stat
   git ls-files --others --exclude-standard
   ```

3. A changed doc or plan that claims completion is a hint, not proof.

## Contract audit

For each touched area, open its skill ([router](../../README.md)) or owning doc
([index](../../../docs/README.md)) and check the change against its rules and the root and
scoped `AGENTS.md`. Also look for:

- a frontend/backend enum, descriptor, schema, or registry kept in two places without a
  parity test;
- auth, recovery, operations, streams, or cleanup that reaches beyond the affected cluster;
- a refresh domain whose metadata, timing, registration, diagnostics, and tests disagree;
- a [resource stream](../../../docs/architecture/refresh-system.md#resource-stream-protocol)
  that sends row deltas, omits page metadata, or applies a result to a different query;
- links or navigation rebuilt from a kind and name instead of `ResourceLink.ref`;
- a denied domain that disappears or reads as an empty success. What is left out on purpose and
  what stays visible with a reason is in
  [permissions](../../../docs/architecture/permissions.md#object-actions);
- YAML read, save, or merge that loses the cluster or GVK identity.

## Stateful and concurrent changes

Reading the diff misses most bugs in a flow with several steps and other actors.

- List the operation's steps, and every event that can arrive during them: a window closes or
  reloads, a cluster is removed or stops answering, a destination fails. Check each step
  against each event. A list of scenarios you thought of is not coverage.
- Review the whole feature against its rules, not the diff of the last fix. Use reviewers with
  different angles (Kubernetes behavior, frontend order, one action end to end), and give them
  the code and the owner's decisions, not your conclusions.
- Compare with `origin/main` for lost behavior: before a call is replaced, ask what else it did.
- Read vendored source for what kubectl, client-go, or the API server does. Tests against fakes
  cannot show it.

When fixing findings, fix the whole path and every other place that decides the same thing, then
review again. Never leave a gap you noticed because something later catches it. When fixes keep
adding machinery, question the design, or remove the capability.

## Validation

Run focused checks for the touched areas first. Runtime operations need backend workflow
tests plus the affected frontend lifecycle tests. Broad frontend changes also need
`mise exec -- wails3 task qc:knip`.

A "ready" verdict requires the root final gate plus `git diff --check` and
`git status --short`. In a read-only review, run the tasks `qc:prerelease` lists in
`Taskfile.yml` one by one without `qc:lint-fix`, which rewrites frontend files. `qc:lint` runs
the same checks without writing, and its failures are findings.

Documentation and comment-only branches may skip `qc:prerelease`, not the other two, and run
`mise exec -- wails3 task qc:docs` when Markdown changed. If the gate fails or cannot run, report
the exact command and first concrete failure, and do not call the branch ready.

## Output

- Findings first, by severity: file and line, problem, impact, and fix direction. Then open
  questions, validation state, and a short verdict.
- No findings: say so, with exactly what was validated and what remains untested.
- PR summaries describe user-visible behavior and operational impact from the real diff of the
  whole branch, other people's commits included, in words anyone can read. Start with one or two
  sentences. A small change needs only those and a few bullets. A larger one groups its bullets
  under `### Added`, `### Changed`, `### Fixed`, and `### Docs and agent instructions`, leaving
  out the empty ones, and leads each bullet with its area in bold. Name any limitation a user
  will meet. Keep it to about 20 lines. Omit file inventories, internals, commit hashes, and
  unverified claims. Put testing and what is still unchecked in your reply, not in the summary.
- When a plan has phases, say which are done, partial, or not started.
