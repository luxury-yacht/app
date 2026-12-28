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
- rows, totals, or page metadata carried on a resource stream, which may only signal a change;
- links or navigation rebuilt from a kind and name instead of `ResourceLink.ref`;
- a denied domain that disappears or reads as an empty success. Menus and tabs leave denied
  actions out on purpose ([permissions](../../../docs/architecture/permissions.md));
- YAML read, save, or merge that loses the cluster or GVK identity.

## Validation

Run focused checks for the touched areas first. Runtime operations need backend workflow
tests plus the affected frontend lifecycle tests. Broad frontend changes also need
`mise exec -- wails3 task qc:knip`.

A "ready" verdict requires the root final gate plus `git diff --check` and
`git status --short`. Documentation and comment-only branches may skip `qc:prerelease`, not
the other two, and run `mise exec -- wails3 task qc:docs` when Markdown changed. If the gate fails or cannot run, report the exact command and first concrete
failure, and do not call the branch ready.

## Output

- Findings first, by severity: file and line, problem, impact, and fix direction. Then open
  questions, validation state, and a short verdict.
- No findings: say so, with exactly what was validated and what remains untested.
- PR summaries describe user-visible behavior and operational impact from the real diff.
  Omit file inventories, commit hashes, and unverified claims.
