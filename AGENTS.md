# AGENTS.md

Luxury Yacht is a Wails v3 desktop app for viewing and managing Kubernetes
resources. The backend is Go; the frontend is React and TypeScript. Scoped
instructions in `backend/AGENTS.md` and `frontend/AGENTS.md` apply when work
touches those trees.

Before your first code change, read the [architecture map](docs/architecture/ownership.md).
Trace the relevant example to the owner, its callers and its regression tests.

## Non-negotiable contracts

- **Prioritize consistency in design and implementation.** Follow the app's
  established UI, shared-component, state-ownership, and lifecycle patterns.
  Before introducing an exception, explain the requirement the existing pattern
  cannot meet and justify the added complexity. Extensibility or fewer lines of
  code alone do not justify a separate implementation pattern.
- **Justify new state and work before editing.** For a new cache, store,
  manager, abstraction, subscription, background task or lifecycle, name the
  existing owner, the requirement it cannot meet, and what you can reuse.
  Explain who creates, cancels and cleans up the work and how another cluster,
  window or replacement session stays isolated. Prefer extending the owner.
- **Protect the checks.** Never make a failure pass by skipping a test, narrowing
  a rule or granting a new exception. When the contract itself changes, follow
  [architecture checks](docs/workflows/architecture-checks.md) and demonstrate
  the replacement catches the failure before retiring the old protection.
- **Verify before you claim.** Check a claim about the code or the app before
  making it, and say plainly what you checked and what you did not. A code path
  is not runtime behavior, a producer is not its consumers, and a microbenchmark
  is not a system test.
- **Keep cluster data cluster-scoped.** Data access, refresh domains, caches,
  commands, persistence keys, navigation, events, and object actions carry
  `clusterId`. Fix touched code that drops, guesses, or ignores it.
- **Use complete object identity.** Boundary-crossing object references include
  `clusterId`, `group`, `version`, and `kind`; concrete objects also include
  `namespace` and `name`. Fix touched violations before building on them.
- **Solve the root contract.** Trace shared behavior, centralize duplicated
  logic, adjust affected consumers and tests, and do not add local workarounds
  or temporary compatibility paths.
- **Keep scope narrow but the affected path sound.** Do not expand into
  unrelated cleanup. If the correct solution is materially larger than the
  request, explain the tradeoff and ask before editing.
- **Use red/green/refactor TDD for behavior changes.** First run a new failing
  test that proves the requested behavior, then make it pass, then refactor
  under green. Documentation, comments, copy, cosmetic styling, and test-only
  pruning are exempt; validate pruning by running the surviving tests.
- **Create only meaningful tests.** Follow
  [the testing standard](docs/workflows/testing.md). Every test must name an
  observable failure in an app workflow or a nontrivial data contract. Do not
  test sentence wording, text formatting, decorative markup, or implementation
  details merely to increase coverage. Preserve assertions about data correctness,
  accessibility, and operational decisions; text used to locate a control is fine.
- **Do not run state-modifying git commands or create PRs unless explicitly
  directed.** Read-only git commands are allowed.

## Cross-layer changes

Before editing a backend/frontend boundary, lifecycle state, refresh domain,
cluster identity, permission, object reference, provider ordering, or
cache/stream contract, identify:

1. the producer and every affected consumer;
2. the ordering/readiness guarantees;
3. any circular-dependency risk; and
4. the regression test proving the real contract.

For gates, prove both that invalid early state is blocked and that the operation
needed to reach ready state remains allowed. Inspect the producer when the
source contract is unclear.

## Working rules

- Read the short [common mistakes](docs/workflows/common-mistakes.md) checklist before editing;
  follow linked guidance only for the affected work. Improve existing guidance
  in its owning doc and keep regression scenarios in tests. Add a checklist item
  only for a broadly recurring failure pattern; remove duplicated or superseded
  guidance instead of appending fix histories.
- Preserve unrelated worktree changes and existing project patterns. Never undo or
  reword an edit the maintainer made by hand, even when a review or a diff against
  `main` flags it; ask first.
- Do not change behavior, appearance, dependencies, or unrelated files unless
  required for the requested contract.
- Check upstream release and migration notes before adding a dependency; use a
  stable version compatible with `mise.toml`. Choosing a new dependency is the
  maintainer's decision: bring the comparison, not the choice.
- Never patch, fork, or vendor-edit an upstream dependency. When an upgrade breaks
  one, hold the upgrade, use a version that supports it, or change our own code.
- Reuse existing selectors, helpers, hooks, services, classes, and boundaries.
- Add plain-language comments only where logic is not self-evident.
- The object catalog owns object existence, discovery, GVK/GVR identity,
  Browse, namespace metadata, and cluster listings. The ingest-backed (owned
  reflector), permission-gated `namespaces` refresh domain owns namespace LIST
  rows; list denial fails explicitly and there is no catalog-inference fallback.
- Run repository tools through `mise exec --` when Mise is not already active.

## Validation

- Apply the [completion evidence gate](docs/workflows/completion.md) to behavior
  changes. Track requested outcomes and affected adjacent workflows with explicit
  evidence; a required failed, blocked, or unrun check prevents a completion claim.
- Automated checks and native interaction checks prove different things. Do not
  substitute browser previews or mocked native calls for required native window
  behavior. Preserve unfinished verification in the task's completion record.
- In the Codex workspace sandbox, set
  `GOCACHE=/tmp/luxury-yacht-go-build` and
  `STATICCHECK_CACHE=/tmp/luxury-yacht-staticcheck`. Full backend, race, and
  coverage suites—including the prerelease gate—open localhost `httptest`
  listeners, so request escalated sandbox permission on the first invocation
  instead of attempting the known-blocked default sandbox.
- For behavior changes, run focused tests and measure directly affected coverage
  with `mise exec -- wails3 task test:backend-coverage` or
  `mise exec -- wails3 task test:frontend-coverage`; target 80% statement coverage or
  report the measured gap and ask for guidance. Coverage is a diagnostic, not a
  reason to add low-value tests. For test pruning, report the coverage impact;
  do not recreate deleted presentation tests to recover the percentage.
- Check cognitive complexity in every changed production function and new
  helper before the final gate. Follow the [Sonar guide](docs/frontend/sonar.md) for the Go and
  TypeScript checks; target a local score of 12 or lower. Preserve lifecycle and
  ordering contracts when extracting responsibilities. Do not suppress findings
  or raise thresholds. A prerelease pass is not evidence of Sonar closure;
  inspect the PR's current Sonar findings when available and distinguish local
  results from analysis of the pushed revision.
- Base final evidence on the latest worktree. Before reporting
  non-documentation work, run
  `mise exec -- wails3 task qc:prerelease`, then inspect the worktree because the gate
  may format files. Report exact failures. Documentation/comment-only work is
  exempt and must at least pass `git diff --check`; Markdown guidance changes
  also run `mise exec -- wails3 task qc:docs`.
- Rendered UI validation exercises the relevant loading, error, empty,
  populated, navigation, and interaction states. Backend-backed views render
  only in the native window `mise exec -- wails3 dev` opens; the Vite URL it
  prints serves frontend assets only, so a browser or Playwright on that URL
  gets no backend data, bindings, or streams and is not app evidence. Drive
  the native window through the Wails MCP server (`EXTRA_TAGS=mcp`), and use
  Storybook for component visuals. Check every behavior change that is not very
  minor on a temporary Kind cluster with an isolated `HOME`, without asking; ask
  before the app may reach any other cluster. Follow the `native-check` skill.

## Routing and documentation

- Apply root and scoped `AGENTS.md` guidance already in context. Before working
  in a scope whose instructions are missing, read its `AGENTS.md` once; do not
  assume every agent runtime injects it or reread instructions already loaded.
- Use the [skill index](.agents/README.md) only for broad, ambiguous, or cross-layer routing;
  narrow tasks should open the matching skill or owning doc directly.
- Read the [product decisions](docs/product-decisions.md) before suggesting a feature or a redesign.
- Use the [docs index](docs/README.md) when ownership is unclear. Freshness work starts with
  [data freshness](docs/architecture/data-freshness.md).
- Durable contracts live in `docs/architecture`, frontend infrastructure in
  `docs/frontend`, workflows in `docs/workflows`, temporary phased plans in
  `docs/plans`, and release fragments in [pending.md](docs/release/pending.md).
- Change a doc when a rule, an owner, a deliberate decision, or a known gap
  changes. Everything else a change teaches, such as an edge case or how the
  code works, goes in a code comment or a test.
- Move durable guidance out of a finished temporary plan before deleting it.
- Shared guidance belongs in tracked docs, not in agent memory. Never store
  credentials, kubeconfigs, or captured user data in memory.
