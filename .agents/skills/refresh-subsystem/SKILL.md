---
name: refresh-subsystem
description: Modify Luxury Yacht refresh domains, snapshots, streams, doorbells, periodic reads, diagnostics, retained data, or refresh lifecycle while preserving cross-layer ordering and recovery contracts
user-invocable: false
---

# Refresh Subsystem

Choose the changed contract first; do not load every refresh document for a narrow
task.

| Change | Read |
| --- | --- |
| Domain, scope, payload, registration, generated types | [domain wiring](references/domain-wiring.md), [refresh-system](../../../docs/architecture/refresh-system.md) |
| Transport, construction, teardown, runtime state, readiness, caches, stream health, diagnostics | [refresh-system](../../../docs/architecture/refresh-system.md) |
| Signals, doorbells, periodic reads, retention, leases, request intents | [data-freshness](../../../docs/architecture/data-freshness.md) |
| Store, ingest, governor, Cold/retained serving | [data-layer](../../../docs/architecture/data-layer.md) |
| Metrics joins, staleness, metric clock | [resource-metrics](../../../docs/architecture/resource-metrics.md) |
| Frontend read brokers and correlation | [data-access](../../../docs/architecture/data-access.md) |
| Cross-cluster scope or selection | [multi-cluster](../../../docs/architecture/multi-cluster.md) |

## Workflow

1. Identify the domain, scope, producer, signal source, cache owner, and every
   frontend consumer. Treat snapshot cache keys, invalidation, source clocks,
   signal clocks, and query revisions as one ordering contract.
2. Change backend and frontend mappings together when the shared contract moves.
3. Exercise restricted RBAC and multiple connected clusters when affected; check
   diagnostics, teardown, and fallback behavior.
4. Verify payload and cache claims against the real snapshot response in the running
   app, not only in tests.

## Debugging

- For a stale page, trace the committed store change through invalidation,
  the observed selector, the replacement result, and the renderer's active
  query ID. An acknowledgement alone cannot establish delivery.
- For metrics, trace the collection observer through the domain's source
  clock to the next backend build. The renderer receives the result directly.
  Staleness is a separate client timer.
- For a freeze, capture a goroutine dump before changing synchronization
  ([goroutine-dump](../native-check/references/goroutine-dump.md)).

## Focused checks

Choose packages/specs matching the change:

```sh
mise exec -- go test ./backend/refresh/snapshot ./backend/refresh/system
mise exec -- go test ./backend/refresh/resourcestream/...
mise exec -- npm run test --prefix frontend -- refresh streaming
mise exec -- npm run typecheck --prefix frontend
```
