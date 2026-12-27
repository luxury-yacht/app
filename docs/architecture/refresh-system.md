# Refresh System Contract

The implementation boundary for per-cluster snapshots, queries, signals, manual
jobs, retained frontend state, and diagnostics. Timing and visibility rules
live in [data-freshness.md](data-freshness.md); store, ingest, and governor in
[data-layer.md](data-layer.md).

## Domain contract

`backend/refresh/domain/refresh-domain-contract.json` is the join key for
backend registration, DTO registration
(`backend/internal/genrefreshcontracts/registry.go`), stream routing, source
clocks, `refreshPayloadType`, and frontend registration, scheduling,
diagnostics, and tests.

- `go generate ./backend` writes `backend/refresh/domain/policy_generated.go`
  and `frontend/src/core/refresh/types.generated.ts` after rejecting duplicate
  domains/orders and unknown vocabulary; never hand-edit either. The
  stale-artifact and domain-inventory parity tests enforce them.
- Backend registration and frontend orchestration stay keyed callbacks ordered
  by the generated policy; no aliases or parallel registration tables.
- Wiring steps: [domain wiring](../../.agents/skills/refresh-subsystem/references/domain-wiring.md).

## Transport boundary

- `backend/refresh/api/` owns mount-relative handlers, published atomically
  (`backend/refresh_transport.go`) through the same-origin Wails service route
  `/api/v2`. The route owns snapshots and validators, permission-shaped
  failures, manual-refresh enqueue/status, telemetry summaries, metrics
  activation, correlation identity, and request-context cancellation.
- Resource doorbells and container logs use the named Wails JSON streams
  `refresh-resources` and `refresh-container-logs`, with structured frames in
  both directions. They own replay/reset, log delivery, backpressure,
  cancellation, manager replacement, and shutdown.
- A handler is published or replaced only after its owning aggregate is ready;
  an earlier request gets a `RefreshUnavailable` status (503), and a request
  for a cluster without an active subsystem `ClusterNotReady` (503). Preserve
  cluster scoping, complete identity, RBAC, and request validation.
- Every failure answers with the typed error status
  ([error-reporting.md](error-reporting.md#error-status-contract)): the HTTP
  body (plus `correlationId`) with its `code` as the response status, a failed
  manual-refresh job's `error`, and stream frames' `errorDetails`. Requests the
  API rejects itself are `BadRequest` (400); an unknown job is `NotFound`.
- Rejected: an application loopback listener, runtime base-URL bridge, CORS
  layer, raw browser WebSocket, EventSource, HTTP upgrade or event-stream
  routes, and any fallback transport.

## Scope and identity

Every API scope names exactly one cluster: the prefix before the first `|` is
one opaque cluster id, never a list (format:
[multi-cluster.md](multi-cluster.md#identity-and-scopes)). Aggregate handlers
route by that id through the per-cluster mux, and cross-cluster views fan out
over single-cluster entries above refresh state. Concrete rows carry a complete `ResourceRef`
(cluster-scoped objects omit namespace); stream identity crosses the wire in
the top-level full `ref`.

Scope tails are one executable contract:

- Each domain's `scopeContract` authors its `selectors` (`cluster`,
  `namespace`, `all-namespaces`, `node`, `workload`, `object`,
  `helm-release`), its `query` mode (`none`, `typed-table` `?query`,
  `object-map` `?maxNodes`, or a `catalog` tail that is the query), and
  canonical `valid`/`invalid` example tails. The generator emits the grammar
  into both policy tables.
- Build and decode scopes only through the codec: `frontend/src/core/refresh/scopeSelector.ts`
  (`buildRefreshScope`, `parseRefreshScope`) and `backend/refresh/scope_selector.go`
  with `domain.ParseDomainScope`/`ParseDomainScopeTail`/`ParseDomainSelector`.
  Never assemble or prefix-sniff a tail by hand; tests use
  `frontend/src/test-utils/refreshScope.ts` to state wire strings.
- Only canonical encodings decode: no bare namespaces, `*`/`cluster`
  aliases, unprefixed scopes, or selected-cluster fallback. The refresh API
  answers anything else with `BadRequest` before a build or job runs, and the
  orchestrator throws on entry.
- Object names stay literal except `%` and `?`, which the name field escapes as
  `%25` and `%3F`: RBAC names may contain `?`, the query delimiter. Only that
  canonical escape decodes.
- Both codecs execute every domain's examples
  (`backend/refresh/domain/scope_contract_test.go`, `scopeSelector.test.ts`);
  doorbell producers encode with the same selectors subscribers key on.

## Ownership

- `backend.RefreshCoordinator` (`backend/refresh_*.go`) solely owns the
  published handler, per-cluster subsystems, streams and aggregate routing,
  governor/spill state, object-catalog runtimes, refresh telemetry,
  Attention-target registration, teardown, and the global container-log
  limiter. Refresh may read Cluster Runtime and invoke gateway invalidators;
  neither calls back into Refresh. Dependency directions (including the leaf
  `refreshResourceProjection`) are in [backend-services.md](backend-services.md).
- Backend: `backend/refresh/system` (registry, permission gates, manual jobs;
  `ManualQueue` in `backend/refresh/types.go`), `backend/refresh/snapshot`
  (list/table payloads, never `backend/resources`),
  `backend/refresh/resourcestream` (the generation's doorbell hub:
  subscriptions, resume buffers, fan-out). Stores and producers ring it and
  own their row-to-scope translation in `backend/refresh/snapshot`.
- Frontend (`frontend/src/core/refresh`): `orchestrator.ts` owns leases, poll
  scheduling, stream starts, signal refetch, and fetch execution;
  `refreshRuntime.ts` holds per-cluster runtimes; `store.ts` and `hooks/`.
  Request policy lives in `frontend/src/core/data-access`.

### Construction, publication, and teardown

- `buildRefreshSubsystemForSelection` is the one construction chokepoint for
  startup, selector open, auth recovery, and governor re-warm; per-cluster
  readiness, invalidation, and lifecycle wiring belong there.
- Per-cluster order: permission checker and grant tracking
  (`permissions.Grants`), owned reflectors, snapshot service and resource stream (the doorbell every producer receives at
  construction), permission preflight and ordered domain registration, the
  stream's owner-heal sources, queue, manager start, then revalidation.
- Every change to the published clusters (subsystem, clients, aggregate routes,
  refresh service) is one step under `refreshTopologyMu`, so clusters that connect
  side by side cannot drop each other's routes. Nothing waits for a cluster or a
  stopping producer while holding it. Publication first checks that the tab it
  was built for is still open.
- A cluster that answers none of the first permission checks gets no subsystem
  (`requireClusterAnswer`); it would only refuse every view, which reads as
  missing access. Only a decision of the API server is an answer
  (`errorstatus.ClusterAnswered`): a rejected login, an overloaded server, or an
  error on the way to it is not.
- Construction uses the caller's context and sets no total deadline (a slow
  reachable cluster still connects); only that context ends it, by cancellation
  or by the [cluster operation's time limit](multi-cluster.md#open-and-selection-ordering),
  and a cancelled build publishes no permission-denied fallback domains. The
  context is separate from the process refresh lifetime. `PermissionPrimeTimeout` and
  `PermissionPreflightTimeout` bound only their priming batches; registration
  checks reviews a batch left uncached; `PermissionCheckTimeout` bounds each
  review.
- Replacement publishes the new handler/stream generation before stopping old
  producers. Teardown, including Factory Reset before clearing spill/cache,
  unpublishes first, then stops producers. Stopping the resource stream is the
  producer barrier: it waits for running rings and timed producer callbacks
  ([data-freshness.md](data-freshness.md#signals-and-source-clocks)).
- Replacement moves queued or running manual jobs to the new queue; succeeded,
  failed, and cancelled jobs stay terminal.
- Preferences effects arrive through two write-only sinks
  ([app-preferences.md](app-preferences.md)). The metrics interval is kept for
  future construction; a live update snapshots subsystem pointers under the
  registry read lock, releases it, then retimes their managers. The global
  container-log limit mutates one shared limiter; its mutex is a leaf init lock
  that must never nest a settings or subsystem lock.

## Frontend runtime state

`ClusterRefreshRuntime` owns one record per `(clusterId, domain, scope)`: the
only source of truth for activation and query/snapshot demand counts, the poll
timer, deferred readiness intent, the scoped permission epoch, snapshot request
ownership, trailing reads, pending reconciliation and backoff, and stream
policy, initialization, start retry, connection ownership, cancellation, and
health.

- Add no parallel maps or sets for those fields; add an event to the relevant
  discriminated state and keep network, timer, store, and cleanup work in the
  orchestrator. Async events carry their request or task identity; an event
  from a replaced owner is a no-op.
- Snapshot request ownership is a per-scope `idle`/`fetching` machine: only the
  owning request may settle or cancel, and repeated signals latch one trailing
  fetch.
- Cluster auth availability lives on that cluster's `ClusterRefreshRuntime`.
  Auth recovery and namespace-scope or permission rebuilds reset only that
  cluster runtime's permission epoch before reconciling enabled scopes. Store
  `permissionDenied` is presentation, not the retry gate; the epoch reset
  clears it. It is kept apart from the stored failure, which stream starts and
  resyncs clear.
- Leases are the only demand signal. Each leased scope owns one poll timer,
  armed at its contract interval after the previous poll settles and bounded
  by its contract timeout. The pause input is the auto-refresh preference plus
  window visibility (`app:visibility-hidden`/`app:visibility-visible`), which
  each window root publishes when it mounts and on every change. A pause
  change cancels every poll and re-arms leased scopes when passive work
  resumes; a repeat of the current state changes nothing. Streams follow leases: they start on the first lease, readiness,
  auth recovery, the end of an auto-refresh pause, or a cleared block, never
  from a fetch path. Active subscriptions always equal the leased streaming
  scopes that are serviceable, not blocked, and not one-shot queries, while
  auto-refresh is on and the window is visible. The orchestrator separately reduces global metrics demand
  (`metricsDemandState.ts`) as `idle`/`requesting`/`waiting-retry`; only the
  matching demand key completes or schedules a retry.
- A scope change releases the old lease, which cancels its poll and in-flight
  work, then acquires the new one, even when rapid. The pause blocks passive
  work only.
- `setConnectedClusters` only prunes runtimes of closed clusters; it creates
  no demand. A pruned cluster's stream subscriptions end at once, including
  any a released lease left inside the unsubscribe debounce, so reopening the
  cluster subscribes afresh instead of reclaiming its old runtime's stream.
- `preserveState` disable keeps stream-owned data for a remount. Resetting a
  streaming scope no consumer has enabled also resets its owner
  (`stop(scope, { reset: true })`) so closed-panel data is released; an
  enabled scope keeps its stream and resets only store state.
- One-shot broker reads hold independent leases through completion; overlapping
  reads coalesce without aborting owners, and a caller arriving mid-read waits
  for the trailing snapshot. Manual refresh commands keep their separate
  stream-refresh behavior.
- A failed snapshot keeps that scope's reconciliation pending even with a
  healthy stream; its polls retry with a backoff of at most 60 seconds until
  success or a settled permission denial. A failed stream start retries per
  scope with `streamReconnectDelay` (1 s doubling, 30 s cap). Typed query errors surface while displayed rows stay; missing
  warm-up data is a separate state.

### Resource-stream protocol

Each `(clusterId, domain, scope)` subscription owns one protocol state.
Source-clock signals and legacy typed frames normalize into acknowledged,
heartbeat, changed, reset, and error events. Phases: connecting, awaiting
acknowledgement, synchronized, resyncing, permission-blocked, stopping.

- The reducer (`streaming/resourceStreamProtocol.ts`) owns replay-token
  progression, initial-versus-later reset meaning, update coalescing, resync
  admission, synchronization, and health classification, and performs no I/O.
  `ResourceStreamManager` executes the effects: sends, timers, source-clock and
  store writes, health publication, telemetry, and permission events.
- Health means connected plus server-confirmed synchronized, not recent
  delivery. `computeSubscriptionHealth` derives it from descriptor metadata,
  never hardcoded domain lists; marking health on send can suppress polling for
  a rejected domain.
- An ACK makes a quiet subscription healthy; advancing sequences reject
  replayed changes. A token-less first RESET completes the handshake, and
  confirms a retained tail only when it advances a declared clock. A later
  RESET or manager-replacement COMPLETE re-arms the subscription. Pending
  clocks are emitted before resync clears coalescing state.
- Permission denial is terminal until the owning scope/auth/permission
  lifecycle replaces the subscription; stopping is terminal so late frames or
  timers cannot affect a replacement.
- Initial and manual resubscriptions keep confirmed health while awaiting their
  next ACK. Gap, error, overflow, visibility, and reconnect recovery do not, so
  snapshot polling provides fallback.
- A non-permission ERROR leaves the scope unsubscribed and unhealthy until an
  ACK. Its retry honors the resync cooldown, so a scope the server keeps
  rejecting re-subscribes at most once per cooldown, never per round trip.

## Behavior classes

Snapshot domains replace one scoped payload. Resource-stream table domains
render snapshot/query pages and use signals only as refetch identity.
Doorbell-snapshot domains have no streamed rows; the signal tells their
snapshot consumer to refetch. Complete-resync streams send scope-level
reconciliation signals. Log, detail, graph, Helm, YAML, and operation domains
keep specialized reducers and payload rules. Snapshot and stream rows share
projection helpers; the row parity rule (`backend/refresh/snapshot/parity_test.go`)
is in [domain wiring](../../.agents/skills/refresh-subsystem/references/domain-wiring.md#streamed-tables).

A new domain defines scope, identity, permission, cache, source clocks, signal
behavior, fallback polling, diagnostics, and merge/replace semantics; a new
list/table domain needs a declared push source or an explicit fallback-only
reason. Typed table domains embed the normalized `ResourceQueryEnvelope` and
typed `Rows` ([large-data.md](large-data.md), [GridTable](../frontend/gridtable.md)).

## Permission and readiness

- Permission checks match the data source's scope; gates align with
  `backend/refresh/system/permission_gate.go`. Denied domains
  (`RegisterPermissionDeniedDomain`) return typed settled state with
  `PermissionIssue` diagnostics instead of vanishing or retrying forever.
  Permission and discovery failures keep distinct diagnostics. A list or watch
  review the cluster did not answer is not a denial: its domain (`RegisterUnansweredDomain`)
  returns a retryable cluster-not-ready error until permission revalidation
  replaces the generation.
- Each completed cluster client is published `connected` inside its
  per-cluster operation without waiting for siblings; startup selection
  ordering is in [multi-cluster.md](multi-cluster.md#startup-and-search-paths).
  Late `connecting`/`connected` results never demote `loading`,
  `loading_slow`, `degraded`, or `ready`, and an older `degraded` snapshot
  never demotes a latched `ready` (`backend/cluster_lifecycle.go`).
- `loading` admits frontend requests. `startPublishedClusterReadiness`
  (`backend/refresh_setup.go`) emits it only when a generation commits after
  HTTP and aggregate route publication (never during construction) and starts
  the server-owned namespace readiness build, repairing doorbells rung before
  routing existed. Startup, selector opens, auth recovery, and governor
  rebuilds share this boundary; `transitionClusterToLoading` keeps a Ready
  cluster Ready through re-warm and continuously served replacement.
- `ready` requires a real initial sync or explicit permission skip for every
  tracked Pod/workload source. When the startup deadline settles every source
  with one incomplete, the namespaces snapshot marks the cluster `degraded`:
  operational, partial-data labels kept, promoted by background LIST+WATCH
  recovery. Governor Cold admission still requires actual sync.
- The backend self-builds the namespaces snapshot on each pending/degraded
  namespaces doorbell (`runNamespacesReadinessSelfBuild` via
  `Subsystem.NamespacesDoorbell`), never waiting for a frontend request.
  Post-settle notify is one-shot, aggregate refresh is atomic, and
  permission-denied builds still notify ready. Idle re-arm ticks inspect only
  source readiness; workload rollups rebuild on an ingest event, a readiness
  edge, or a throttled pending change.
- The frontend holds requests while lifecycle is unknown or not serving;
  workspace-state publication (live event, hydration, or command response)
  resumes them. Foreground activation holds last until their own completion.

## Snapshot caches

- Cache only cache-tolerant data; live app-managed operation state bypasses
  snapshot/singleflight caches. Only final batches are cached, never truncated
  or partial ones.
- `backend/refresh/snapshot/service.go` singleflights by cache key; same-key
  callers keep independent wait contexts, and the build is cancelled only when
  every waiter leaves.
- Invalidation advances a domain generation as well as deleting entries: new
  requests cannot join pre-invalidation builds, which cannot populate the new
  generation's cache.
- Generation retirement rotates the service's cancellation epoch, cancelling
  permission, readiness, and build work without closing the service (cooled
  subsystems keep serving from retained stores).
- A domain joining another store folds that store's revision into its
  validator watermark (nodes and workloads with pods), or joined updates can
  get a wrong `304`.
- The `ResourceGateway` response cache (details, header metadata, Helm content;
  `backend/response_cache.go`) stores a fetch only if its entry was not evicted
  after the fetch began. Helm manifest and values content come from one
  release read and are cached with that read's revision, since every Helm
  storage read lists and decodes all stored revisions. Kinds whose details
  embed pods set `DetailListsPods`;
  any pod change in a namespace evicts their cached details there, since a pod
  row does not name its workload (a stale pod list hides a new pod's logs).
- Refresh owns the response-cache eviction handlers
  (`backend/refresh_response_cache_invalidation.go`). Each evicts through the
  gateway invalidator, then records the change in the subsystem's
  `ObjectDetailsChangeNotifier`, which rings the `object-details` doorbell, so
  a signal-triggered read never returns the pre-change copy. Resync echoes
  still evict but do not ring.

## Streaming start lifecycle

A view lease can flap enable/disable/re-enable during mount. An obsolete
cancellation must restart if the scope is enabled again, teardown has exactly
one owner, and a newly healthy stream with no retained data performs one
immediate non-manual reconciliation fetch when snapshot demand exists.
Snapshotless streams are exempt. Query-only acknowledgement rules are in
[retention and leases](data-freshness.md#retention-and-leases); reconnect
replay-or-reset rules in
[signals and source clocks](data-freshness.md#signals-and-source-clocks).

Regression harnesses: `frontend/src/core/refresh/orchestrator.streamingFlap.test.ts`
(lease flaps), `frontend/src/core/refresh/streaming/resourceStreamManager.test.ts`
(resume/reset gaps), and `backend/refresh_aggregate_resourcestream_test.go`
(manager replacement). First paint near a fallback interval, retained data
surviving a non-replayable reset without a clock change, or a replacement
manager with zero subscribers means this contract regressed.

## Backend subscription lifetime

- A closed update channel always produces COMPLETE, even if its reason channel
  closes at the same time. Delivery is tied to the exact subscription owner so
  an old frame or COMPLETE cannot affect its replacement. `StopProducers`
  (cooling) only ends rings and producer callbacks. `Stop` (generation
  retirement) also closes subscribers, rejects new subscriptions, and
  serializes channel closure with delivery. A rejected subscribe is logged once
  per generation and reason; telemetry counts every rejection.
- A replay that cannot fit the remaining outgoing queue sends ACK then RESET for
  that scope instead of a partial replay; other scopes' queued updates stay.
- Live-delivery overflow of the shared session queue closes the session, so
  every scope whose queued signal may have been lost reconciles through resume
  or reset. Resetting only the incoming frame's scope cannot repair an evicted
  frame from another scope.
- When a governor re-warm or recovery replaces a cluster's stream manager, the
  aggregate router points at the replacement first, then sends COMPLETE for
  only that cluster's subscriptions. Clients re-subscribe through the current
  adapter and the ACK/replay/reset handshake re-establishes trust; the
  aggregate named stream and other clusters' subscriptions stay connected.

## Diagnostics surfaces

- **Cluster Data** is a `cluster -> refresh domain -> scope` tree. A domain has
  at most one stream, so delivery, resync, and fallback counters are columns on
  the domain row, never a level above it; broker reads that fetch a domain
  (`adapter: refresh-domain`) hang off that row.
- **Connections** is flat by design: socket rows, stream children whose keys
  are not refresh domains, and reads belonging to no domain, with a Cluster
  column. They share no parent; do not invent a hierarchy.
- The telemetry summary reports every open cluster's streams, snapshots, and
  metrics polling, tagged by cluster; summary cards describe only the active
  cluster, combining a stream's socket entry with its delivery entries
  (catalog and event-table domains, log targets).
- Snapshot telemetry is keyed by complete `(cluster, domain, scope)`; never
  copy a domain aggregate onto scope rows. Each recorder keeps the 512 most
  recently updated snapshot identities.
- `telemetry.StreamStatus` carries `Leaf` and `LeafKind` (resources key by
  refresh domain, container logs by pod target); join only leaves of the same
  kind and cluster. Leaf-less rows are socket level, for transport-wide
  problems only; a one-domain failure such as a rejected subscribe goes on that
  domain's leaf.
- Broker-read rows are keyed by cluster, broker, resource, adapter, and reason;
  a scope naming several clusters stays an app-level row.
- A stream fallback is counted where decided: the orchestrator reports it when
  a scope polls only because its stream is not delivering, including
  query-only consumers before they advance their reconciliation identity. No
  other snapshot counts as a fallback.

## Custom-resource delivery

Custom and resource-family tables are filtered catalog queries on the existing
`catalog` domain, its shared resource-stream doorbell, and live page hydration.
`cluster-custom` and `namespace-custom` are navigation/table persistence
identifiers, not refresh domains; do not restore separate full-list snapshot
builders under those names. Source ownership and reconciliation follow
[the catalog contract](catalog.md#watch-to-query-ordering).
