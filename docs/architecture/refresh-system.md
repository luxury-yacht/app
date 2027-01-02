# Refresh System Contract

The implementation boundary for per-cluster snapshots, queries, signals, manual
jobs, retained frontend state, and diagnostics. Timing and visibility:
[data-freshness.md](data-freshness.md). Store, ingest, and governor:
[data-layer.md](data-layer.md).

## Domain contract

`backend/refresh/domain/refresh-domain-contract.json` is the join key for backend
and DTO registration, stream routing, source clocks, query timing,
diagnostics, and tests.

- `go generate ./backend` writes `policy_generated.go` and `types.generated.ts`.
  Never edit either by hand. Add no aliases or parallel registration tables.
- Steps: [domain wiring](../../.agents/skills/refresh-subsystem/references/domain-wiring.md).

## Transport boundary

- Mounted pages, details, metadata and aggregates use the Wails named stream
  `refresh-resources`. They receive complete results for the exact query.
  Container logs use `refresh-container-logs`.
- The same-origin `/api/v2` routes serve finite reads, manual rebuild jobs,
  telemetry and metrics activation. Finite reads include exports, pages too
  large for a stream frame, and requests while subscriptions are paused or
  disconnected. They use the same snapshot service. A manual page GET with
  `fresh=true` bypasses the query cache just like a fresh watch. A completed
  manual job is never resubmitted for that GET.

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
- Typed host queries must preserve cluster, selector and query when encoded
  and decoded with the domain grammar. Reject a caller's mismatched selector
  before routing, including a namespace selector on a catalog query.

## Ownership

- `backend.RefreshCoordinator` solely owns handlers, subsystems, routing, governor
  and spill state, catalog runtimes, and telemetry. It may read Cluster Runtime and
  call gateway invalidators; neither calls back
  ([backend-services.md](backend-services.md)).
- `backend/refresh/system` registers domains and gates. `backend/refresh/snapshot`
  builds the list and table payloads.
  `backend/refresh/resourcestream` is the doorbell hub.
- One `backend/refresh/livequery.Engine` belongs to each cluster generation.
  The snapshot service and resource stream share it. The stream observes a
  selector on first subscription and releases it when its last reader leaves.
  Table and Browse pages follow the base selector. A parameterized periodic
  snapshot such as a map observes its complete scope.
- The snapshot service checks cluster identity, permissions and feed readiness
  before asking the engine to read. The exact page, access decision and
  readiness fingerprint partition results. An in-flight build belongs to its
  observation, generation, source revision and period. Release, replacement
  and invalidation fence late results. A forced read supersedes prior builds
  for that exact page. New viewers can join the rebuild. Retired readers
  may finish for their callers but cannot replace its cached answer.
  Cancelling one waiter leaves peers running. Results use the domain cache
  policy and TTL, with an additional limit of 128 entries per generation.
- `orchestrator.ts` translates renderer demand into leases and reads.
  `refreshRuntime.ts` holds window-local state per cluster. Request intent
  enters through `core/data-access`. Headless callers use
  `HeadlessEngine.WatchQuery` or `ReadSnapshot`. A caller owns cancellation
  and must reacquire after its generation closes.
- `HeadlessEngine.ServeQueryStream` takes ownership of an admitted connection.
  Cancelling the host context closes the connection and releases its watches
  even when the peer is idle. The transport must unblock reads and writes on close.

### Scheduling and recovery

The shared domain contract owns `timing`. A periodic selector has one
generation timer. Each period advances the selector and wakes the backend
queries that depend on it. The interval is in milliseconds and the read
deadline is in seconds. Watch and finite query read budgets start after
permission checks and initial feed sync. The caller can cancel throughout.
The first source change starts a fixed 150 ms window. More changes in that
window share one read. A change during a build schedules a follow-up.
Initial reads, periodic ticks and retries bypass the batching delay.

An observed query served by a direct LIST rechecks at the domain interval.
The same timer covers object Events with a mix of stored and listed partitions
and table issues awaiting an initial LIST that might settle empty. Each result
renews it while needed. A working reflector can still deliver changes sooner.

A transient observed build failure schedules one retry per selector,
with exponential delay up to a minute. A failure before admission uses
the watch's own delay. Partial results with unanswered access checks also
use the selector retry. A partial catalog retries after one second.
Retirement releases observers and cancels query contexts. The generation
stop barrier cancels timers and joins running callbacks. No callback
enters the stream hub while holding the query lock.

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
window-local owner of demand, permission epochs, finite requests and stream state.

- The first snapshot lease starts an exact watch. The last release cancels it
  immediately, even if the view keeps the last result for its next visit.
  A finite reader can lease the same state without creating another watch.
  Closing a cluster prunes its runtime and the associated scoped store.
- `ResourceStreamManager` owns socket lifetime, query identities, server
  acknowledgements, per-watch diagnostics and retry on disconnect. The
  orchestrator applies accepted results only to an active lease. The
  runtime rejects events from retired owners. Each viewer reads the current
  answer on attachment. Resuming a watch retires any finite read started
  while the subscription was paused.
- A disconnected page watch keeps its lease and delegates finite reads to the
  orchestrator at the [outage cadence](data-freshness.md#errors-and-readiness).
  An acknowledgement timeout does this for the affected watch only, then retries
  the subscription. Reconnection, replacement and release cancel the finite read
  and timer before a new query can publish. Both delivery paths check the exact
  scope and domain. Changes-only observers wait for reconnection.
- `clusterAccess.ts` joins permission and namespace scope changes for
  consumers with retained data. A local projection invalidates pending
  callbacks synchronously and rechecks access even at the same address.
- A manual job retires the old delivery identity before asking the backend
  to rebuild. Even before the first subscription, the job owns a watch that
  pause or release can retire. Only the current job can renew its watch.
  Resource tables can request a fresh page directly. A permission denial
  is a settled answer.

### Resource-stream protocol

- `WATCH` identifies one cluster, domain, canonical scope and connection-local
  query ID. The server subscribes before building. `ACK` confirms admission.
  It never triggers a second read. Each `RESULT` has an increasing sequence
  and carries a snapshot, a typed failure or a request to read the page.
  `PENDING` indicates an attempt to recover a previously failed page.
- When Wails rejects a page with `ErrStreamTooLarge`, the mux sends the same
  sequenced `RESULT` with `readSnapshot: true` in place of the payload.
  That watch keeps observing its selector and sends the same notice on
  changes and periodic ticks. The finite endpoint owns subsequent builds.
  The renderer waits for the GET before settling readers. Another notice
  during the GET schedules one trailing read. A replacement watch starts
  with ordinary page delivery.
- The mux sends a `HEARTBEAT` every 15 seconds. The connection owner measures
  silence across the entire socket because Wails can retry a failed poll
  without notifying the renderer. A heartbeat or any other frame keeps the
  connection live while a page is quiet or its first feed is syncing.
- `CANCEL` ends a watch. A manual refresh replaces it with a new
  `WATCH` carrying `fresh: true` and its own query ID. A transient failure
  keeps the cache bypass through retries, including finite delivery. Only a
  successful page records manual completion. Repeated admission failures
  back off per watch from one to thirty seconds. A successful page resets
  the delay. On a generation
  change, the server detaches affected watches before cancelling their
  producers and sending `COMPLETE`. Buffered pages cannot follow retirement.
  A new connection opens fresh watches only for current demand. A late
  result from a different query ID or an older sequence is ignored.
- The Cost report has a changes-only watch on its node inputs. That observer
  receives clock notifications without building or sending a node table.
  After a delivery gap the next acknowledgement invalidates those inputs
  once, subject to the report's normal recalculation interval.

## Behavior classes

- Each table page is an independent subscription. Filter, sort, cursor and
  anchor are part of the page address. After a seek, the landed self cursor
  keeps replacements on that page. Container logs retain their own reducer.
- A served row matches its kind's `Build*Summary` projection.
  `backend/refresh/snapshot/parity_test.go` checks this and documents exclusions.
- A new list domain needs a declared change source or a reason for periodic reads.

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
  frontend to ask. If that read fails, the subsystem schedules a retry even on
  a quiet cluster. A watched page or a finite read can also settle readiness.
  The session checks the subsystem that produced the answer and commits the
  transition under the same lock. Closing or replacing that subsystem retires
  its authority to mark the cluster ready.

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

Mounting can enable, disable and re-enable a lease before its first
read. Cleanup cancels a speculative start. A new lease gets its own
answer. See `orchestrator.streamingFlap.test.ts`, `resourceStreamManager.test.ts`,
`headlessScenario.test.ts` and `backend/refresh_aggregate_resourcestream_test.go`.

## Backend subscription lifetime

- A closed channel always produces COMPLETE, tied to its exact subscription.
  `StopProducers` (cooling) keeps subscriptions; `Stop` (retirement) closes them.
- Each watch can have one unsent result in the shared queue. A replacement
  retains the opening correlation ID. Retiring a watch drops its pending
  result before the same query ID can be reused.
- Overflow of the shared queue closes the session because a lost frame may
  belong to any query. Reconnection obtains fresh pages for all remaining leases.

- When a cluster's stream manager is replaced, route to the new one first, then
  complete only that cluster's subscriptions.

## Diagnostics surfaces

- **Cluster Data** is a tree of cluster, domain, and scope. A domain has at most one
  stream, so stream counters are columns on its row.
- The Catalog and Events cards count active page watches in the selected
  cluster, including distinct pages that observe one selector. Only socket
  rows report physical connections. Domain delivery totals count input
  signals, which a busy query can combine into one result.
- **Connections** is flat by design. Its rows share no parent; do not invent one.
- Telemetry is keyed by the complete `(cluster, domain, scope)`. Never copy a domain
  total onto scope rows, and join leaves only within one kind and cluster.
- A failure of one domain goes on that domain's leaf, not on the socket row.
- List each subscribed result at its exact scope, including table page and
  Browse metadata parameters. Selector demand alone has no result stream.
  Show the server cadence only for a leased periodic result. A disconnected
  stream recovers by resubscribing. A quiet result never arms a fallback poll.
- Pending results count live subscriptions awaiting the first answer for
  the selected cluster. Resync totals belong to the cluster and domain.

## Custom-resource delivery

Custom and family tables are filtered `catalog` queries. `cluster-custom` and
`namespace-custom` are navigation and persistence IDs, not domains. Do not restore
full-list builders under those names
([catalog](catalog.md#watch-to-query-ordering)).
