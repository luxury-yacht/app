# Settled Structural Findings

Structural changes that were already made, turned down, or left until a named trigger.
Re-propose one only with current repository evidence that overturns its verdict or meets its
trigger. Decisions about what the app does
are in [product decisions](product-decisions.md).

## Consolidated

- **Object-panel Overview:** one per-kind descriptor registry, a generic renderer, and a
  drift check ([component-structure](frontend/component-structure.md)).
- **Object-panel actions:** the shared `useObjectActionController`; no panel-local reducer
  ([permissions](architecture/permissions.md#object-actions)).
- **Object details:** a tagged `ObjectDetail` union narrowed on `detailType`; consumers never
  cast `details` (#397).
- **Cluster tables:** query-backed tables own their base-scope leases; contexts hold no
  domain data or scope manifest.
- **Log viewers:** Container and Node Logs share one viewer shell. The view mode is
  `LogViewMode`, previous logs live in component state, and the stream manager is the only
  writer of `container-logs` state.
- **Resource kinds:** the registry drives the catalog, table rows, detail dispatch, object
  map, and stream summaries, and generates the frontend kind facets (#404). Remaining
  exceptions are intentional
  ([resource-kind-registry](architecture/resource-kind-registry.md)).
- **Refresh scopes:** each domain authors its `scopeContract`, and one codec per layer builds
  and decodes every scope ([refresh-system](architecture/refresh-system.md); #397).
- **Refresh demand:** leases are the only demand signal, and the orchestrator owns them
  ([refresh-system](architecture/refresh-system.md); #398).
- **Change signals:** maintained stores ring only after applying a change, through one
  pipeline ([data-freshness](architecture/data-freshness.md); #399).
- **Feeds:** every built-in kind, Events included, comes from an owned reflector; the shared
  informer factory is gone ([data-layer](architecture/data-layer.md); #402).
- **Panel placement:** the directory is the only writer of which renderer and group hold a
  panel ([dockable-panels](frontend/dockable-panels.md); #401).
- **App preferences:** one typed store (#400), with keys, defaults, and bounds generated from
  Go ([app-preferences](architecture/app-preferences.md); #405).
- **Theme editing in Settings:** edits show over the saved theme until their saves finish or
  fail. Then the saved theme shows again, with any change from another window
  ([app-preferences](architecture/app-preferences.md#saved-themes-and-window-colors); #435).
- **Frontend tests:** app state owners run for real through `installAppStateHarness()`, and a
  Biome plugin rejects mocking one ([harness](frontend/test-harness.md); #403).

## Investigated and dismissed

- **Snapshot query consolidation:** `typed_table_query.go` is the engine and
  `static_table_query.go` holds thin adapters. They share only numeric sort helpers and
  similar event adapters.
- **Cross-owner mutex consolidation:** owner mutexes protect independent state. Do not
  reintroduce a composition-root lock.
- **Cluster lifecycle state machine:** already central in `cluster_lifecycle.go`. What is
  left is a few inline `authManager.IsValid()` checks that could read that state.
- **One context or cancellation hub:** the separate hierarchies are intentional. Shutdown
  already cancels authentication recovery and the object catalogs. It leaves a running login
  check behind on purpose, because a login helper cannot be interrupted.
- **Permission cache unification:** SSAR booleans, SSRR rules, and transient GET deduplication
  serve different consumers. Only their background-refresh boilerplate could be shared.
- **Table configuration schema:** `useGridTablePersistence`, `useGridTableBinding`, and
  `useResourceGridTableCommon` already hold the shared behavior; the public hooks are thin.
- **Generating Diagnostics from the domain contract (2026-10-20):** about 7,700 frontend lines
  mirror refresh internals by hand, but no drift was found. Revisit only with a concrete
  mismatch.
- **Replacing `KubeconfigContext`'s selection and visibility queues:** deliberate, because
  commands carry no sequence number
  ([multi-cluster](architecture/multi-cluster.md)). Revisit only if
  tab-switch races recur; it needs per-window command sequencing.
- **Wails boundary facade (2026-10-20):** disciplined; one frontend file bypasses
  `@core/backend-api`.
- **Long-lived session lifecycle:** drains, port forwards, and node shells already share
  `runtimeOperationRegistry` and its cleanup.
- **Cluster attention and overview:** large but cohesive; neither re-derives pod or node
  health.
- **Splitting the root `backend` package (2026-10-19):** the warm test rebuild took 4.7 s, AST
  tests already enforce ownership, and the generated Wails binding anchor must stay there.
- **Memory tiering (governor, spill, Cold mmap serving):** measured on 2026-12-29
  ([numbers](architecture/large-data-measurements.md#memory-of-open-clusters)). Both limits
  are user settings. 25% of the computer's memory is a judgment, not a measured optimum.
  The count covers every live cluster: counting only background ones let the total grow with
  each window, and kept a cluster live that Global hides.
  Pausing every background cluster was turned down: a switch then waits 1-4 s for current
  data. Pausing by full teardown frees nearly all of a cluster's memory, but it is a much
  larger change and loses rows while a cluster is unreachable.

## Trigger-gated

- **View-owned live-window fetch:** re-inventory current namespace and cluster data paths
  before reviving it.
- **Persistent on-disk catalog store** (pure Go, never SQLite;
  [data-layer](architecture/data-layer.md)): only after a cluster with
  100k or more objects shows Browse or custom resources slowing down.
- **Object-map build reuse** (resolving edges only for reached objects, or one index per
  cluster): only if `BenchmarkObjectMapBuild` exceeds 100 ms at 10k Pods. It measured about
  57 ms on 2026-10-16.
- **Re-keying `objectMapGraphByKind` by full identity:** the frontend map gate already checks
  the full GVK, so nothing fails today. Do it only when other work touches those lines.
