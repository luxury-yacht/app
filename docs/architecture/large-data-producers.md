# Large Data Producer Reference

Per-family producer and consumer facts; search for the affected family. Shared
rules: [large data](large-data.md); query mechanics, including single-namespace
`baseScope` paging: [query contract](large-data-query.md).

- Config, RBAC, storage, network, quotas, autoscaling, and Helm expose typed
  backend query pages for cluster, all-namespaces, and single-namespace
  surfaces.
- Status, Owner, and Node are provider-owned query facets, not fixed
  typed-query fields; Pods, Workloads, and Nodes publish them as capability
  descriptors ([query facets](../frontend/gridtable-filtering.md#query-facets)).
  Their options describe the full structural scope, not the current page or the
  active selection.

## Pods

`backend/refresh/snapshot/pods.go` feeds the pod tables. They are `Query Backed Dynamic`:
search, filters, health predicates, pagination, and CPU/memory sort are backend-owned. One
frontend `PodsTable` (`NsViewPods.tsx`) serves the Pods view and the Pods table attached
under a Workloads or Nodes row. The object panel's Pods tab (`PodsTab.tsx`) is a separate
table on the same domain.

When a scope or Owner filter selects a Deployment or CronJob, the query
also checks access to ReplicaSets or Jobs in the selected namespaces.
Missing access makes the result partial even when no Pods match. A Pod's
direct owner comes from the Pod itself.

## Workloads

`backend/refresh/snapshot/namespace_workloads.go` feeds `Query Backed Dynamic` tables. Pod
aggregates, HPA, and metrics join at serve. Deployment figures depend on readable
ReplicaSets in the same namespace. While that source is loading or unreadable,
queries that include Deployments keep readable rows visible and explain which
figures may be incomplete.
Status options stay available when a Status selection or fixed health predicate
narrows results.

A Workloads or Nodes row opens its pods in a Pods table attached under it
([row detail](../frontend/gridtable-interaction.md#row-detail)). Each attached table is its
own query-backed table with its own filter, sort, cursor, page size, and diagnostics:

- Its table state lives in memory only and starts fresh each time it opens. It is never
  saved or in favorites, and never changes the view's own table.
- The row narrows it through a request-only selection facet: Owner for a workload, whose
  values carry full object identity, or Node for a node. Deployments resolve
  through ReplicaSets, CronJobs through Jobs, and an ownerless Pod uses its own identity;
  no generated-name parsing.
- It shows no Namespaces, Owner, or Node control, and leaves out the columns that would only
  repeat its row. It closes when its row leaves the table. Open rows are kept per cluster,
  view, and namespace, so they open again when the user returns.
- A workload's pods use the namespace scope; a node's pods use `namespace:all`,
  which streams while the Nodes view is active.

## Nodes

`backend/refresh/snapshot/nodes.go` feeds a `Query Backed Dynamic` cluster table.

## Custom resources

- Cluster and namespace custom tables take their row universe from the catalog
  query with `customOnly=true`; the catalog contract owns search, kind filters,
  sort, paging, counts, and facets.
- Resource family tables use the same catalog query with a family filter. Go to
  Table uses the exact object anchor and cursor handoff used by Browse.
- The frontend hydrates only the current page through `HydrateCatalogCustomRows`
  (status, readiness, conditions, labels, annotations). CSV export hydrates all
  matching rows through the same live API path; catalog membership is not a rich
  detail payload.
- Opening a page reads its details even while auto-refresh is paused. If the
  catalog delivers a partial page, that read also covers the rows that arrive
  as it finishes. Passive replacements follow the auto-refresh preference.
- Access changes discard cached details and fence off outstanding reads for the
  affected cluster. The table waits for fresh catalog membership before reading
  details again. Refresh Now and resuming auto-refresh reread details even when
  membership is unchanged.
- `cluster-custom` and `namespace-custom` are
  [not refresh domains](refresh-system.md#custom-resource-delivery).
- What a CRD change recollects: [catalog](catalog.md#watch-to-query-ordering).

## Events

Cluster and namespace event tables are `Query Backed Static` typed query pages
over the current event set. Object-panel events are object-scoped recent/capped
windows, visibly `Local Partial`.

- Both tables share `projectEventRow` (`backend/refresh/snapshot/event_rows.go`). Fields
  carry the Event's own values, empty when absent; a blank message never
  repeats the reason. Object Type and Object Name come from the involved object, not
  display text.
- Every Events surface judges recency and orders by the latest observation
  (`EventTimestamp` in `backend/resources/events`), covering `events.k8s.io`
  series that keep `eventTime` at their first occurrence.
- The object-panel window keeps the most recently observed events when it
  truncates and matches the involved object by API group, not version.
- Every Events surface opens an involved object only from the backend's
  `involvedObject` link, never guessing group or version from the kind. Without
  an openable link, the Events tables, Events tab, and Recent Events fall back
  to a catalog lookup by UID; the Event detail panel shows it as text.
