---
name: app-review
description: Audit broad Luxury Yacht systems or cross-cutting concerns for structural simplification, hardening, optimization, or refactoring; use for app-wide reviews and phased structural plans, not branch readiness or narrow bug scans
---

# App Review

Audit whole systems for changes that remove a class of correctness, stability, consistency,
performance, or development problems. Stay read-only unless the user asks for a plan or an
implementation. Use `branch-review` for merge readiness; this is not for a narrow bug or a
one-package scan. Do not delegate unless the user asks for parallel agents.

## Start

1. Inspect the repository state read-only, untracked files included.
2. Name the review domains before judging candidates. Open the owning docs only for the
   domains you choose.
3. Inventory each domain across producers, consumers, tests, docs, and runtime paths.
4. Read the [settled findings](../../../docs/settled-findings.md) and drop any candidate already
   consolidated, dismissed, or trigger-gated, unless current evidence overturns that verdict.

## Review questions

For each domain, determine:

- every representation and owner of the state or contract;
- producer and consumer ordering, and boundary validation;
- parallel implementations, compatibility branches, or duplicated definitions;
- failures involving identity, freshness, lifecycle, permissions, teardown, or diagnostics;
- whether tests prove the system contract or only local behavior;
- how many files, call sites, registrations, or user surfaces carry the pattern.

Prioritize correctness and data safety, then cross-layer drift, simplification, app-wide
pattern drift, and developer friction. Drop candidates that rest on one local example, style
preference, or a speculative rewrite.

## Output

Each finding gives the current structure with file references, its breadth as counts or an
inventory, the concrete failure or recurring cost, what the change removes or centralizes,
and the tests, docs, and skills it affects. Rank by user-facing safety, breadth, change
frequency, and what it unlocks. When the user asks for a number of areas, treat it as a
maximum: if fewer hold up, return those and say so.

A requested plan is one temporary `docs/plans/<topic>.md` per independent area, with target
model, non-goals, inventory, phased checklist, open questions, and validation. Once
implementation is authorized, work in dependency order and keep the plan current.
