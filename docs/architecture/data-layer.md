# Backend data layer — store, ingest, governor, delivery

How cluster object state reaches a table. One per-cluster columnar store and one
`Query → Page` engine serve every typed table and Browse. Detail, object map,
overview, logs, metrics, and permissions are deliberately separate paths
(see [Boundaries](#boundaries-deliberately-not-this-path)).

## Ownership

- **Store and query engine:** `backend/refresh/querypage/`.
- **Ingestion:** `backend/refresh/ingest/`; grants in `backend/refresh/permissions/`.
- **Serving:** `backend/refresh/snapshot/querypage_typed.go`, and
  `backend/objectcatalog/` for Browse.
- **Lifecycle and memory:** `backend.RefreshCoordinator` (`backend/refresh_*.go`),
  policy in `backend/refresh/system/governor.go`, spill in
  `backend/refresh/domain/maintained_stores.go`.

## Invariants

1. **One store, one query language, one delivery model.** Typed tables and Browse
   are the same `querypage` call. Do not add a second query engine or cursor codec.
2. **The webview never holds, sorts, or filters N.** Ordering, filtering, facets,
   and totals are backend-owned. Narrowing the already loaded window with the
   identical predicate during a refetch is allowed. Download is the exception: it walks
   the pages and collects every row ([large data](large-data.md#contract)).
3. **No cgo, no embedded SQL engine.** Any on-disk fallback stays pure Go
   (`bbolt`/Badger), never SQLite.
4. **Object state and metrics are separate sources joined by UID.** Metrics are
   overlaid at serve inside the base table domains, never written to the store, so
   a poll never re-projects a row. There are no per-kind `*-metrics` domains and no
   client-side join; `namespace-metrics` is the one metric-only payload
   ([resource-metrics.md](resource-metrics.md)).

## Store & query engine

- Every sort order must reproduce the live total order, ties included. The oracle
  tests hold store serves byte-identical to the brute list-and-project path.
- A page costs O(log N + page) when most entries match. Sparse filters and exact
  filtered totals are O(N) column scans: 4–18 ms at 100k–250k rows
  ([budget](large-data-measurements.md#current-browse-budget)).
- Typed domains query their maintained store in place (`resolveMaintainedDirect`).
  Domains that join kinds or derive their rows build a store per request
  (`resolveTypedSnapshotPageViaStore`).

## Ingestion

Every built-in kind has an owned reflector; `backend/feed_contract_test.go` keeps the
shared informer factory out. The container logs' own Pod informer, one per session, is not
a feed. The store keeps only the projection, not the object (Namespace is the
exception: its row is joined at serve), and `managedFields` is dropped first, which is
the main memory saving.

- **Locks:** `IngestManager.mu` is a leaf lock, never held across a store call.
  Sinks run under their store's write lock, so a sink never calls back into its
  own store, and work on another store goes through `ingest.AsyncBundleSink`.
- **Bundle sinks see only the new bundle.** One that compares old and new keeps its own
  last-seen state; a Catalog sink implements `UpsertChanger` instead. On an
  unpartitioned relist a `BundleReplacer` gets the full set and no deletes, so one
  whose removals have side effects must diff it.
- **Restores do not reach sinks.** A sink that needs the full set and does not spill
  it implements `BundleSeeder`; one that restores its own spill implements
  `PartitionRetainer`. Restore only rows whose access is confirmed. A failed check
  still runs the reflector, but only its own LIST may fill it.
- **An ingest store and its table restore together.** If either file is missing or
  unreadable, clear that kind's restored rows and force a fresh LIST.
- **Settled is not knowledge.** `HasSyncedFor` is also true after the deadline gave
  up. The deadline only keeps one hung kind from blocking the cluster; its data
  stays marked partial. Treating a missing row as absence needs `Ready` on every
  partition it covers (`ingestRowsComplete`).
- **LIST then WATCH at startup.** client-go's WatchList stays off, and probing for
  support is not enough: a proxy can stream a large first collection far too slowly.
- **No admission queue at cold start.** Every permitted reflector starts at once;
  client-go's rate limiter is the pressure boundary.
- **Decode protobuf.** Build the ingest clientset from `protobufRestConfig`, in
  benchmarks too. A plain config decodes JSON several times slower and has already
  led to a wrong conclusion about reflectors.
- **Another kind's data needs a late-arrival story.** Reflectors never resync, so a
  value baked from an unsynced store stays wrong. This once emptied the Deployment
  Pods tab. Re-join at serve, unless the value never changes once set and filters or
  doorbell routing need it stored. Then bake it and heal on the input kind's events,
  pinned by a test that a healed bundle equals a fresh one (`pod_owner_heal_test.go`). A `New*IngestProjector` that gains another kind's
  store without one of these is a bug.
- **Runtime-discovered kinds** use the same manager. The CRD reflector supplies
  definitions, and a delayed check never restores an older or deleted one.
- **Events:** the store keeps the catalog Summary and a slim fact, not the Event.
  There is deliberately no per-object index: it cost about 725 B per event, and
  scanning 30,000 events takes about 0.9 ms (microbenchmark).
- **Gateway API kinds** get a reflector only when served at `v1`. A change in the
  served kinds replaces the generation, once it has been stable for
  `GatewayKindsSettleDelay`.

## Lifecycle & governor

- Foreground and Background clusters are live. A Cold cluster stops its producers
  and serves frozen, memory-mapped stores, with no discovery or sync loops. Metrics
  polling follows leases, not tiers.
- **Before Cold:** the live generation must have built ready `namespaces` and
  `cluster-overview` snapshots, and every Pod and workload source must have really
  synced or been skipped for permission. Other overview sources need only be settled.
  A cluster is torn down fully instead only when it cannot get there under sustained
  memory pressure, or when cooling fails. Never serve an unsettled store as a Cold baseline.
- **Which clusters are live:** the user's count covers all of them, whatever the number of
  windows. The ones in view take their places first and stay live beyond it, and the most
  recently viewed others fill what is left. A cluster is in view while a window shows its
  tab or one of its panels or compares its objects, and counts as viewed until the window
  leaves it. A window on Global has no cluster in view, except the active one while its
  panels are open there, and the ones it compares.
  When the heap in use passes the user's share of the computer's memory, the governor
  pauses one more background cluster per sample, viewed longest ago first. It never pauses
  one in view, so the share is a threshold, not a cap.
- **A cluster paused for memory never returns by itself.** Pausing it frees the memory that
  coming back needs, so a return on low memory alone would repeat forever. It returns when it
  is opened, another cluster closes, or either setting changes, and it keeps its place in the
  count meanwhile.
- **Telling the windows:** a paused cluster keeps its lifecycle state, usually `ready`.
  `pausedAt` in the workspace state and `cluster:pause:changed` say that its data stopped
  updating, and when. Publishing a live generation clears it.
- **Spill:** bump `spillProjectionSchema` whenever a retained projection changes,
  even if older files still decode. Saved data belongs to one API server
  (`apiServerIdentity`), because a context can be pointed at another one.
- **Mapped files** belong to one generation. Route the replacement first, then
  retire the old one, and close mappings after its readers finish. Replace a cooled
  file, never overwrite it: an older generation may still read that name.
- **Re-warm** belongs to the
  [reconnect loop](multi-cluster.md#connection-work-and-failure), so a slow cluster
  holds up no other tier change. Cooled stores serve until the new routes are live.
- The governor publishes the planned tier before the work and records the applied
  tier after it. Catalog gating reads the plan. Transitions never overlap, and a
  live tier needs both the subsystem and its catalog.

## Delivery — page + refetch-on-signal

`GET /api/v2/snapshots/{domain}` builds a page. The `refresh-resources` stream
carries only a change signal, and the view refetches. No row crosses the stream. A
store rings its own domain after it applies a change, plus every domain that joins it at
serve ([signals](data-freshness.md#signals-and-source-clocks)).

## Boundaries (deliberately NOT this path)

These may share transport but must not be forced onto `querypage`: object detail
and YAML (live GET), object map and overview (aggregations), and logs, shell,
port-forward, permissions, and metrics polling.

## Validation

A sink-fed consumer runs against a real reflector and the `ingest/ingesttest` API
server, with two re-warm tests: a valid resume with no changes still shows the full
set, and an expired version relists to the same consumer. A replacer whose removals
have side effects also deletes an object during the watch gap. Revoked namespaces:
`TestRewarmServesNothingFromNamespacesNoLongerListable`.

## Deliberately not built (do not re-attempt as TODOs)

- Rejected: a positional window-delta protocol and live row merging into client
  collections. Refetch-on-signal is simpler and pages are small.
- Rejected: MessagePack or Web Worker decoding. Pages are small.
- Rejected: one per-cluster LSN clock. Per-payload source clocks remain.
- Rejected: SSAR→SSRR for the remaining callers. SSRR cannot express them.
- Rejected: a `metricsRevision` index. It would only serve the unbuilt delta layer
  or profiled metric-sorted views.
- Rejected: an adapter that presents the ingest contract over informers. It adds a
  third feed shape without partitions, spill, or resume.
- Rejected: projecting a relist in parallel outside the store lock. It did not shorten
  startup, and the pod store of a large cluster then never finished its first sync (June
  2026), so it was reverted.
- Rejected: spreading reflectors over more connections. Forcing HTTP/1.1 gave one small
  gain, then a run past the sync deadline.
- Parked: an order-statistics index. Anchor jumps and numbered pages use a counted
  walk within the page budget; revisit only on a measured regression.
