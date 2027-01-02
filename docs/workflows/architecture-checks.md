# Architecture checks

Start with the [ownership map](../architecture/ownership.md). Use the focused
gate to verify a boundary, then run the normal prerelease checks. Both Go and
frontend dependencies must be available. The tests start local API fixtures
and do not need a kubeconfig.

```sh
mise exec -- wails3 task qc:architecture
```

For a local comparison with the PR base, run
`ARCHITECTURE_BASE=$(git merge-base origin/main HEAD) mise exec -- wails3 task qc:architecture`.
The default local run compares the working copy with `HEAD`. A source archive
without Git history can still run the checks, but has no previous inventory.

## What a passing result means

The task runs the project linter and typechecker on the checkout, including
object identity contracts that the test runner alone cannot check.
The [inventory](../../frontend/scripts/architecture-checks.json) gives each
guarantee a stable ID and a real regression test. Go entries name a package
and test. Frontend entries name a path relative to `frontend/` and a Vitest
case. The [runner](../../frontend/scripts/check-architecture.mjs) checks
individual results because a successful test process can run zero matching
cases. Each ID needs a distinct passing case at a canonical path. Skips and
expected failures do not count. The runner checks the compiler's effective
configuration too, so a test removed from typechecking cannot silently pass.

| When changing | Prove | Where to look |
| --- | --- | --- |
| Engine and desktop | The headless dependency graph stays independent. Commands delegate to the declared owner. | [Headless build](../../cmd/engine-check/main_test.go), [command ownership](../../backend/desktop_service_ownership_contract_test.go) |
| Shared contracts | Generated kind, action, detail, refresh, preference and best practice contracts match their sources. | [Generators](../../backend/generate.go), [shared contracts](../architecture/shared-contracts.md) |
| Sessions and windows | Only the owner mutates the directory. An old login cannot change a reopened cluster. A replaced window cannot save a stale edit. | [Directory access](../../backend/directory_ownership_contract_test.go), [sessions](../../backend/cluster_sessions_test.go), [workspace](../../internal/panelwindow/workspace_views_test.go) |
| Ingest and tables | One feed supplies the rows. Each registered typed table serves a bounded first page, advances with a valid cursor and handles an invalid cursor on the watch path. New tables need enough fixture data for two pages. | [Feed](../../backend/feed_contract_test.go), [table queries](../../backend/refresh/system/typed_query_contract_test.go) |
| Shared reads and delivery | A second reader can share work, a departing reader cannot cancel its peer and a slow window keeps only the newest unsent page per watch. | [Queries](../../backend/refresh/livequery/engine_test.go), [delivery](../../backend/refresh/streammux/handler_test.go) |
| Pause, visibility and permissions | Passive work stops, deliberate reads remain possible and a permission change hides the old page until rechecked. | [Demand](../../frontend/src/core/refresh/orchestrator.demand.test.ts), [access](../../frontend/src/modules/resource-grid/useTypedResourceQuery.test.tsx) |
| Reopen and navigation | A late frame cannot replace the new window's route or data. | [Real engine](../../backend/headless_scenario_test.go) and [renderer](../../frontend/src/core/refresh/headlessScenario.test.ts) with simulated transport |
| Feature code | Use the shared readers, permission checks and workspace state. Keep cluster and Kubernetes identity intact across boundaries. | [Adversarial lint cases](../../frontend/scripts/check-biome-boundaries.test.mjs), [object identity](../../frontend/src/shared/utils/objectIdentity.test.ts) and `qc:typecheck` |

## Changing a protection

1. Compare the previous guarantee with the requirement. Report the reason for
   changing it, the affected callers and the replacement evidence in your
   change summary. Include any widened exception or reduced coverage.
2. Reproduce the forbidden behavior in a disposable copy or a Go overlay. Show
   the intended rule or regression fails for that reason. Run a legitimate
   neighboring case through the same entry point. Keep the regression in the
   normal suite. Never edit a generated output to implement a fix.
3. When moving or replacing a test, retain its inventory ID and update the
   evidence in place. Add a distinct entry for a new architectural guarantee.
   Pull requests compare IDs against the base revision. When introducing the
   inventory for the first time, there are no previous IDs.
4. Review changes to the enforcement itself separately from the feature. Look
   for reduced plugin scope, ignored files, weaker assertions and missing
   lifecycle cases. Run the focused gate and the full prerelease checks.

The PR job warns when it detects edits to the rules or registered tests and
lists the files in the job summary. Review that list even if every test passes.
The warning prompts review. Removing a registered ID or skipping the named
test fails the check.

The static rules catch specific imports, calls, and writes. They cannot
recognize every possible second owner or prove the meaning of a rewritten
assertion. Check that the real consumer still uses the shared path. A passing
headless test cannot establish native window behavior. Follow the
[completion evidence guide](completion.md) for runtime changes.
