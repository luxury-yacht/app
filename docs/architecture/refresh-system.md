# Refresh System Contract

The implementation boundary for per-cluster snapshots, queries, signals, manual
jobs, retained frontend state, and diagnostics. Timing and visibility:
[data-freshness.md](data-freshness.md). Store, ingest, and governor:
[data-layer.md](data-layer.md).

## Domain contract

`backend/refresh/domain/refresh-domain-contract.json` is the join key for backend
and DTO registration, stream routing, source clocks, frontend scheduling,
diagnostics, and tests.

- `go generate ./backend` writes `policy_generated.go` and `types.generated.ts`.
  Never edit either by hand. Add no aliases or parallel registration tables.
- Steps: [domain wiring](../../.agents/skills/refresh-subsystem/references/domain-wiring.md).

## Transport boundary

- Snapshots, manual refresh, telemetry, and metrics activation use the same-origin
  route `/api/v2` (`backend/refresh/api/`). Doorbells and container logs use the
  Wails streams `refresh-resources` and `refresh-container-logs`.
- Publish or replace a handler only once its owner is ready. Until then requests get
  `RefreshUnavailable`, or `ClusterNotReady` for one cluster.
- Every failure carries the typed error status
  ([error-reporting.md](error-reporting.md#error-status-contract)).
- Rejected: a loopback listener, a runtime base-URL bridge, CORS, a raw browser
  WebSocket, EventSource, HTTP upgrade routes, and any fallback transport.

## Scope and identity

- A scope names exactly one cluster: everything before the first `|` is one opaque
  ID, never a list. Views across clusters fan out over single-cluster scopes.
- Rows and stream identity carry a complete `ResourceRef`.
- Each domain's `scopeContract` declares its selectors, query mode, and example
  tails, which both codecs execute as tests. Build and decode only through the
  codec (`scopeSelector.ts`, `scope_selector.go`), never by hand.
- Only canonical encodings decode, and anything else is a `BadRequest`. Object names
  escape only `%` and `?`, because RBAC names may contain `?`.

## Ownership

- `backend.RefreshCoordinator` solely owns handlers, subsystems, routing, governor
  and spill state, catalog runtimes, and telemetry. It may read Cluster Runtime and
  call gateway invalidators; neither calls back
  ([backend-services.md](backend-services.md)).
- `backend/refresh/system` registers domains and gates. `backend/refresh/snapshot`
  builds the list and table payloads.
  `backend/refresh/resourcestream` is the doorbell hub.
- In the frontend, `orchestrator.ts` owns leases, polls, stream starts, and fetches,
  and `refreshRuntime.ts` holds per-cluster state. Request policy lives in
  `core/data-access`.

### Construction, publication, and teardown

- `buildRefreshSubsystemForSelection` is the only way to build a subsystem, for
  startup, open, recovery, and re-warm. Per-cluster wiring belongs there.
- Every change to the served clusters is one step under `refreshTopologyMu`. Never
  wait for a cluster or a stopping producer while holding it.
- A cluster that answers none of the first permission checks gets no subsystem. It
  would refuse every view, which reads as missing access.
- Construction sets no deadline of its own. Only its caller's context ends it, by
  cancellation or the cluster operation's limit (`config.ClusterOperationTimeout`). A
  cancelled build publishes no permission-denied domains.
- Publish the replacement before stopping the old producers. Teardown unpublishes
  first. Unfinished manual jobs move to the new queue.
- The container-log limiter's mutex is a leaf: never take a settings or subsystem
  lock inside it.

## Frontend runtime state

`ClusterRefreshRuntime` owns one record per `(clusterId, domain, scope)`. It is the
only source of truth for demand, polls, permission epochs, requests, and stream
state.

- Add no parallel maps or sets. Add an event to the state machine and keep I/O in
  the orchestrator. An event from a replaced owner does nothing.
- Leases are the only demand signal. Streams follow leases and never start from a
  fetch.
- A stored `permissionDenied` is presentation. The permission epoch is the retry
  gate.
- `setConnectedClusters` only prunes closed clusters; it creates no demand.
- Resetting a streaming scope that nobody leases also resets its stream owner, so a
  closed panel's data is released.
- A failed snapshot keeps its scope pending even when the stream is healthy.

### Resource-stream protocol

- The reducer (`resourceStreamProtocol.ts`) performs no I/O. `ResourceStreamManager`
  runs its effects.
- Healthy means connected and confirmed by the server, not recently active. Marking
  health on send can stop polling for a domain the server rejected.
- A first RESET without a token completes the handshake. A later RESET or COMPLETE
  subscribes again.
- Permission denial and stopping are terminal for a subscription. Other errors retry
  at most once per resync cooldown.
- Recovery from a gap, error, overflow, or reconnect drops health until the next
  acknowledgement, so polling covers it.

## Behavior classes

- Snapshot domains replace one payload. Table domains refetch pages on a signal.
  Only container logs keep their own reducer.
- A served row matches its kind's `Build*Summary` projection.
  `backend/refresh/snapshot/parity_test.go` checks this, and lists the domains it leaves
  out with the reason. Streams only signal; they carry no rows.
- A new list domain needs a declared push source, or a stated reason to only poll.

## Permission and readiness

- Check permission at the scope the data source reads. A denied domain returns a
  typed, settled state (`RegisterPermissionDeniedDomain`). A check the cluster did
  not answer is not a denial and stays retryable (`RegisterUnansweredDomain`).
- `loading` admits requests and is published only after the routes are. A Ready
  cluster stays Ready through a re-warm, and a late result never demotes it.
- `ready` needs a real sync or a permission skip for every Pod and workload source.
  If the deadline settles one without data the cluster is `degraded` until it
  recovers.
- The backend builds the namespaces snapshot itself. Readiness never waits for the
  frontend to ask.

## Snapshot caches

- Cache only finished batches of cache-tolerant data, never live operation state.
- Invalidation advances a generation, so a build that started earlier cannot fill
  the new cache.
- A domain that joins another store folds that store's revision into its validator.
  Without it the reused per-build store serves stale joined rows.
- The response cache keeps a fetch only if nothing evicted its entry meanwhile. Set
  `DetailListsPods` for a kind whose details embed pods: any pod change in the
  namespace evicts them, because a pod row does not name its workload.
- Evict before ringing `object-details`, or the read returns the old copy.

## Streaming start lifecycle

A view can enable, disable, and re-enable its lease while mounting. A cancelled start
must restart if the scope is enabled again, teardown has one owner, and a stream that
becomes healthy with no retained data fetches once when snapshot demand exists.

This has regressed when first paint takes about one fallback interval, retained data
survives a RESET, or a replacement manager has no subscribers. Harnesses:
`orchestrator.streamingFlap.test.ts`, `resourceStreamManager.test.ts`, and
`backend/refresh_aggregate_resourcestream_test.go`.

## Backend subscription lifetime

- A closed channel always produces COMPLETE, tied to its exact subscription.
  `StopProducers` (cooling) keeps subscriptions; `Stop` (retirement) closes them.
- A replay that does not fit the queue sends ACK then RESET for that scope. An
  overflow of the shared queue closes the session, because the lost frame may belong
  to any scope.
- When a cluster's stream manager is replaced, route to the new one first, then
  complete only that cluster's subscriptions.

## Diagnostics surfaces

- **Cluster Data** is a tree of cluster, domain, and scope. A domain has at most one
  stream, so stream counters are columns on its row.
- **Connections** is flat by design. Its rows share no parent; do not invent one.
- Telemetry is keyed by the complete `(cluster, domain, scope)`. Never copy a domain
  total onto scope rows, and join leaves only within one kind and cluster.
- A failure of one domain goes on that domain's leaf, not on the socket row.
- The orchestrator counts a stream fallback only when a scope polls because its
  stream is not delivering.

## Custom-resource delivery

Custom and family tables are filtered `catalog` queries. `cluster-custom` and
`namespace-custom` are navigation and persistence IDs, not domains. Do not restore
full-list builders under those names
([catalog](catalog.md#watch-to-query-ordering)).
