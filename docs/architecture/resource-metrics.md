# Resource Metrics Contract

Resource utilization uses the refresh store and the backend metrics poller.
Timing, demand, and failure signalling follow
[data-freshness.md](data-freshness.md#metrics); the store-side overlay rule is
in [data-layer.md](data-layer.md#invariants).

## Data model

- Pod, workload, and node snapshot/query builders join one poller sample onto
  served row copies. Each metric-bearing payload publishes freshness/error
  metadata and stamps the collection revision as its `metric` source clock.
- Rows carry CPU in millicores and memory in bytes (`…Milli`/`…Bytes`), never
  display strings. An absent usage field means no valid sample, distinct from
  a real zero. The frontend formats values; table Download writes plain
  millicores and KiB.
- CPU/memory sorting is backend-owned on the joined numeric values; keyset
  cursors stay query-owned.
- Namespaces are the exception: `namespace-metrics` is a metric-only sibling
  payload that namespace surfaces join with `namespaces` by full Namespace
  `ResourceRef`, never by name alone.
- Requests, limits, capacity, allocatable, and other object-derived reservation
  values stay on object rows; usage stays metric-clocked.
- A table adapter may use a local row shape only inside the table that owns
  it; never cross a module/API/cache boundary with partial identity.

## Frontend ownership

`frontend/src/core/resource-metrics` owns metric selectors, scope resolution,
freshness presentation, and object-panel leases. It is not a second cache.

- Pod panels lease a `pods` namespace scope, workload panels a
  `namespace-workloads` namespace scope, and node panels a `nodes` cluster
  scope.
- Which kinds have panel metrics, and from which domain, is the kind's
  `Metrics` facet in the backend kind registry, generated into
  `shared/kinds/kindFacets.generated.ts` (`metricsDomain`). ReplicaSets have
  none: `namespace-workloads` has no ReplicaSet rows.
- Namespace list/table consumers use the namespace context's object/metric
  composition (`NamespaceContext.tsx`), not `useResourceMetrics`.
- Object detail values may be an initial fallback while refresh data is
  unavailable; they are not the live source.

## Freshness presentation

- A sample older than the object's creation belongs to a prior same-named
  object and renders as no data.
- Payloads include `staleAfterSeconds` and `collectedAt`; a local timer may
  move presentation to stale without refetching. Go builders omit zero
  `collectedAt`, and consumers treat non-positive values as absent.
- No successful sample and no failure renders "Collecting metrics…". A failed
  collection reaches the namespace UI immediately through `namespace-metrics`;
  other metric payloads keep their last sample and rely on the stale timer.
- The app header is the persistent metrics-availability indicator. Table cells
  still receive freshness/error metadata; Cluster Overview may show contextual
  status.

## Object panel Metrics tab

The **Metrics** tab charts CPU and memory from samples collected since the panel opened.
The Details tab has no utilization section and holds no metrics lease.

- **Availability:** `useObjectPanelTabs` offers the tab when the object's kind, matched by
  complete identity, has the `Metrics` facet. Do not gate it with a separate kind list;
  change the kind's descriptor facet.
- **Collection:** `usePanelMetricsCollector`, mounted in `ObjectPanel`, holds the panel's
  one metrics lease for the panel's whole life, whatever tab shows. The utilization bars
  read the store without a lease of their own. Pausing auto-refresh or a cluster switch pauses collection;
  samples stay.
- **Storage:** `PanelMetricsService` keeps samples in backend memory
  (`backend/panelmetrics`), never on disk, keyed by cluster and panel ID. Each panel keeps
  at most 720 samples (an hour at the default 5-second poll); a shorter poll shortens the
  window instead of growing memory.
- **Lifetime:** the panel workspace directory owns it. A sample is accepted only for a panel
  the directory holds, and removing the panel drops its samples. Moving a panel between
  windows, or retaining it after its app window closes, keeps them; snapshots never carry
  them.
- **Reading:** through `dataAccess` (`readPanelMetricSeries`). The first read when a panel is
  shown is `foreground`, so retained samples show while auto-refresh is paused; later
  reads are `stream-signal`.
- A bar means live use. Never draw a fixed amount, such as a node's reservation (capacity less
  allocatable), as one.
- A missing sample is a gap in the chart, never zero. Workload values sum pods that have
  not finished.
- Charts use Recharts, which requires `react-is` to match the installed React version.
- Rejected: stored history and external metrics providers (Prometheus or
  other) — built and removed in October 2026 because per-store auth, cluster
  scoping, query languages, and settings turned the tab into a multi-platform
  dashboard; on-disk storage would also have to follow the pure-Go rule in
  [data-layer.md](data-layer.md).

## Starting points

- Poller and demand: `backend/refresh/metrics`,
  `backend/refresh_aggregate_metrics.go`
- Serve-time joins: `backend/refresh/snapshot`; namespace payload:
  `backend/refresh/snapshot/namespace_metrics.go`
- Frontend selectors/leases: `frontend/src/core/resource-metrics`
- Panel samples: `backend/panelmetrics`, `backend/panel_metrics_service.go`
- Metrics tab: `frontend/src/modules/object-panel/components/ObjectPanel/Metrics`
- Namespace composition:
  `frontend/src/modules/namespace/contexts/NamespaceContext.tsx`
