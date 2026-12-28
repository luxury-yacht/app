# Per-Cluster Namespace Scope ("Accessible Namespaces")

A cluster may have a persisted namespace scope (`allowedNamespaces` in the
per-cluster section of `settings.json`, keyed by `clusterId`). When non-empty,
every namespaced data path for that cluster runs per configured namespace
instead of cluster-wide. This serves identities with only per-namespace
RoleBindings (issue #243) and doubles as a noise/perf scope on large clusters.

## One code path, scope as a value

- There is no "restricted mode". Every enforcement point takes a namespace list;
  empty means cluster-wide, run as the same loop with one cluster-wide entry.
- `PreferencesService` only stores the scope. `WorkspaceCoordinator` owns validation,
  coalescing, and saving before the rebuild, and delegates the rebuild to
  `RefreshCoordinator`.
- A scope change rebuilds exactly that cluster's subsystem, which recreates the
  permission checker and so resets its SSAR cache.

## The source-scope rule

**A permission check's scope must always match its data source's scope.**

- `permissions.Checker.Can` fans out over the scope (any namespace allows;
  per-namespace results cached individually) only for resources whose data path
  is scoped: namespaced and ingest-owned (`scopedResourcePredicate`,
  `backend/refresh/system/manager.go`).
- Cluster-scoped kinds keep cluster-wide checks, so their domains register only
  when the identity can read them: a scoped identity sees honest permission
  denial, never a silently empty view. No namespaced kind is watched
  cluster-wide ([partitioned sources](#partitioned-sources)).
- Per-namespace surfaces use `Checker.CanInNamespace` (the ingest permission
  filter checks each reflector's own namespace).

## Enforcement points

- **Namespaces domain** (`backend/refresh/snapshot/namespaces.go`): a scoped cluster gets
  one row per configured name, with no cluster permission, and Browse namespace groups
  serve the same list. A cached GET per name fills in real status or says why it cannot:
  `not-found` (definitive) or `no-access` (a 403, so existence is unknowable).
  - Every domain has two permission gates: at registration, and again on each snapshot
    request. An exemption must cover both, and `DomainConfig.RuntimePolicyExempt` is its
    single declaration.
  - A row says whether its signals are known. Warning Events tell an authoritative
    zero from loading and from unavailable, per namespace. Quota pressure does too, but
    with one state for the whole cluster. Workload presence is known or unknown, and only a
    known-empty namespace is dimmed. One visible workload settles it. Known-empty needs
    every workload kind to be readable there, as in the Namespace details: a denied kind
    could be the one it runs. The unhealthy count and reservations carry no such state:
    they cover only what is readable.
  - Known gap: a namespace that is denied quotas while another is allowed reads as having
    none.
  - Rollup signatures ignore churn that changes no visible value, and cover changes that no
    namespace `resourceVersion` carries.
  - Utilization is the separate `namespace-metrics` domain
    ([resource-metrics](resource-metrics.md)); metric collections never
    invalidate `namespaces` or ring its doorbell.
- **Ingest** (`backend/refresh/ingest/partition.go`): one reflector per (kind,
  namespace) writes one shared store through partition views, and each defines only its own
  namespace. Rejected: the bulk kind-wide Replace, which wipes sibling namespaces in
  maintained stores. A denied namespace is skipped without blanking or blocking others.
  Restore covers only partitions whose access is confirmed, and only a cluster-wide spill
  resumes a cluster-wide reflector ([data layer](data-layer.md)).
- **Object catalog** (`backend/objectcatalog`): collection and its permission preflight
  both run per namespace, and one forbidden namespace never fails the kind.
- **Runtime-discovered resources**: ingest admits one watch per permitted
  namespace via the same partition filter as registry sources. Catalog LIST
  covers pending and LIST-only namespaces; watch reconciliation preserves those
  rows.
- **Metrics**: pod metrics are polled per namespace and successes are merged; node metrics
  stay cluster-scoped and degrade by permission.
- **Object map**: a kind the identity cannot list and watch is skipped with a warning, and
  HPA ownership stays unknown while any covering HPA partition is not ready. Rejected: a
  per-namespace live LIST fallback, because graph builds issue no LIST calls.
- **UI** (`frontend/src/ui/layout/NamespaceScopeEditor.tsx`): the sidebar
  namespaces section is the editor, and its affordances are deliberately the only "scope
  active" indicator. Its validation is syntactic; the backend validates again.

## Scope-change convergence (the `cluster:scope:changed` event)

- `WorkspaceCoordinator` persists through `PreferencesService`, then rebuilds the
  cluster's subsystem in that cluster's
  [work slot](multi-cluster.md#open-and-selection-ordering). Rapid
  edits coalesce: a queued rebuild absorbs later edits; a started one queues a
  fresh rebuild.
- The frontend must not refetch on save: the rebuild takes seconds and an
  immediate fetch caches the stale pre-rebuild snapshot.
- After the rebuild the backend emits `cluster:scope:changed`. The orchestrator clears that
  cluster's permission-denied latches (a scope rebuild is a permission change within the
  session), restarts its streams, and the namespace list is read again.

## Fail-fast contract for denied domains

A refresh failure whose status reason is `Forbidden` is a settled answer
everywhere it surfaces:

- The orchestrator stamps the scope `permissionDenied` and stops background
  refetches. The stamp is separate from the stored failure, which a stream
  start or resync clears.
- The typed query hook reads the stamp and settles without warm-up retries;
  the shared table shows "Insufficient permissions" (`resolveEmptyStateMessage`),
  not a spinner or generic failure.
- A stream permission error frame blocks that scope's streaming
  (`refresh:resource-stream-permission-denied` → `blockStreaming`) instead of
  resync-looping.

Manual refresh re-asks; otherwise all three latches hold until that cluster's
`cluster:scope:changed`, `cluster:permissions:changed`
([permissions](permissions.md#refresh-permission-rules)), or auth recovery
releases them.

## Partitioned sources

Every namespaced built-in kind is an owned reflector and partitions per
configured namespace under a scope — Events, ReplicaSets, HPAs, Gateway API
kinds, and the Helm release storage on Secrets included — so its permission
checks fan out over the scope with it. Per-namespace GET row enrichment uses the
canonical capability path.
