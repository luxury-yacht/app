# Architecture in five minutes

Each route pairs the owner with an implementation and regression examples.
Use [architecture checks](../workflows/architecture-checks.md) to see which
boundaries the repository enforces automatically.

## Where state lives

- **Engine.** [Desktop](../../backend/app.go) and [headless](../../backend/engine.go)
  both compose services through `newEngine`. [DesktopService](../../backend/desktop_service.go)
  delegates Wails commands. Put behavior on the [owning service](backend-services.md#owner-map)
  and coordinate across services in the [allowed direction](backend-services.md#dependency-direction).
  Check [composition](../../backend/application_runtime_contract_test.go)
  and [headless isolation and shutdown](../../backend/engine_test.go).
- **Cluster sessions.** Workspace orders selection, Cluster Runtime manages clients,
  and Refresh publishes generations. [clusterSessions](../../backend/cluster_sessions.go)
  holds each cluster's current client, permission rules, refresh generation and catalog.
  A tab can exist before a client is ready.
  Check the [session transitions](multi-cluster.md#ownership) and
  [late work after replacement](../../backend/cluster_sessions_test.go).
- **Queries.** One [livequery.Engine](../../backend/refresh/livequery/engine.go)
  per cluster generation shares work across readers. The
  [snapshot service](../../backend/refresh/snapshot/service.go) checks access and readiness
  first. The [window runtime](../../frontend/src/core/refresh/refreshRuntime.ts)
  owns demand for each scope. See [query ownership](refresh-system.md#ownership)
  and [what happens when one reader leaves](../../backend/refresh/livequery/engine_test.go).

For frontend reads, [choose the broker](data-access.md#broker-choice) before
adding a reader. The existing wrappers cover [cluster data](../../frontend/src/core/data-access/readers.ts)
and [app state](../../frontend/src/core/app-state-access/readers.ts).

For [shared contracts](shared-contracts.md), edit the source and regenerate
the [Go generator outputs](../../backend/generate.go) with
`mise exec -- go generate ./backend`. Check Wails bindings separately with
`mise exec -- wails3 task qc:bindings` when command signatures or DTOs change.

## Add a resource or relationship

For a built-in, follow [Deployment](../../backend/resources/deployment/descriptor.go)
from its identity and facets into [kindregistry.All](../../backend/kind/kindregistry/registry.go).
Choose the surfaces in [add-resource](../../.agents/skills/add-resource/SKILL.md)
and verify the [generated kind facets](resource-kind-registry.md). For discovered custom
resources, resolve the served identity through the [catalog](../../backend/objectcatalog/lookup.go).

Use the [relationship index](../../backend/resourcemodel/relationship_index.go)
for reverse lookups and [link constructors](../../backend/resourcemodel/resource_link.go)
for [navigation targets](shared-resource-model.md#links). The frontend
[resolves the supplied ref](../../frontend/src/shared/utils/resourceLinkIdentity.ts).
Check [facet coverage](../../backend/internal/genkindfacets/render_test.go) and
[which links can open](../../frontend/src/shared/utils/resourceLinkIdentity.test.ts).

## Add a table or column

Choose the [table mode](large-data.md#table-modes) and [source adapter](../frontend/gridtable-resource-tables.md#source-adapters).
Follow [Workloads](../../frontend/src/modules/namespace/components/NsViewWorkloads.tsx)
from the [row producer](../../backend/refresh/snapshot/namespace_workloads.go) to
[ResourceInventoryTable](../../frontend/src/modules/resource-grid/ResourceInventoryTable.tsx).
Register a new [row family](shared-resource-model.md#identity) and
[view ID](../../frontend/src/shared/components/tables/persistence/gridTableViewRegistry.ts)
when needed. For a column, extend the [view's columns](../../frontend/src/modules/namespace/components/useWorkloadTableColumns.tsx)
with [shared factories](../../frontend/src/shared/components/tables/columnFactories.tsx).
Check [cluster switches and row actions](../../frontend/src/modules/namespace/components/NsViewWorkloads.test.tsx)
or [column interactions](../../frontend/src/modules/namespace/components/useWorkloadTableColumns.test.tsx).

## Add an object action

Declare the [action and permission template](../../backend/objectaction/catalog.go)
and its eligibility on the kind descriptor. Follow the
[action contract](permissions.md#object-actions) for UID binding.
Tables, maps and panels share [menu policy](../../frontend/src/shared/actions/objectActionPolicy.ts)
and [useObjectActionController](../../frontend/src/shared/hooks/useObjectActionController.tsx).
Follow [runObjectScale](../../frontend/src/shared/actions/objectActionClient.ts) through
[ResourceGateway.RunObjectAction](../../backend/object_actions.go) to
[scaleWorkloadAction](../../backend/workload_actions.go). Check
[eligibility](../../frontend/src/shared/actions/objectActionPolicy.test.ts)
and [target validation and dispatch](../../backend/object_actions_test.go).

## Add a permission requirement

Choose each affected [evaluator](permissions.md). Declare refresh sources in the
[domain policy](../../backend/refresh/domainpermissions/spec.go). For UI visibility
use [capabilities](../../frontend/src/core/capabilities/hooks.ts), including
[static specs](../../frontend/src/core/capabilities/permissionSpecs.ts) for background checks.
The write path independently [checks permission](../../backend/resource_permission.go).
For example, [triggering a CronJob](../../backend/workload_actions.go) requires
`create` on Jobs in the target namespace.
Exercise [unanswered reviews](../../backend/refresh/system/unanswered_permissions_test.go),
[named checks](../../frontend/src/core/capabilities/hooks.test.tsx) and
[denied writes](../../backend/resource_permission_test.go) where applicable.

## Add a live data source

Start with [freshness](data-freshness.md) and [domain wiring](../../.agents/skills/refresh-subsystem/references/domain-wiring.md).
Follow `namespace-workloads` from the [domain contract](../../backend/refresh/domain/refresh-domain-contract.json)
to [registration](../../backend/refresh/system/registrations.go) and its builder.
For a maintained table, follow [post-commit invalidation](../../backend/refresh/snapshot/store_doorbell.go)
through the [query watch](../../backend/refresh/resourcestream/watch.go) to an active
[lease](../../frontend/src/core/refresh/orchestrator.ts). A view can acquire that
lease with [useRefreshDomainHandle](../../frontend/src/core/data-access/useRefreshDomainHandle.ts).
Check [watch changes reaching a page](../../backend/refresh/system/paged_table_freshness_test.go)
and [rejection of old results](../../frontend/src/core/refresh/streaming/queryDelivery.test.ts).

## Add a persistent setting

Follow the [app preferences contract](app-preferences.md). Trace `useShortResourceNames`
from the [schema](../../backend/internal/preferenceschema/schema.go)
through [binding](../../backend/preferences_settings_data.go) and
[persistence](../../backend/preferences_settings.go).
Use the [preference store](../../frontend/src/core/settings/appPreferences.ts)
for edits and the [effect dispatcher](../../backend/settings_effect_dispatcher.go)
for runtime changes. Check [save and reload](../../backend/preferences_settings_test.go)
and [rollback after failure](../../frontend/src/core/settings/appPreferences.test.ts).

## Change workspace behavior

- **Membership.** [KubeconfigContext](../../frontend/src/modules/kubernetes/config/KubeconfigContext.tsx)
  queues commands to [WorkspaceCoordinator](../../backend/workspace_state.go).
  The [workspace store](../../frontend/src/core/cluster-workspace/clusterWorkspaceStore.ts)
  merges replies with events. Check [overlapping reads](../../frontend/src/core/cluster-workspace/clusterWorkspaceStore.test.ts)
  against [selection and close ordering](multi-cluster.md#cluster-workspace-state-plane).
- **Routes and panels.** [Window navigation](../frontend/navigation.md) lives in
  [workspaceViews](../../frontend/src/core/navigation/workspaceViews.ts). The native
  [WorkspaceDirectory](../../internal/panelwindow/workspace.go) owns [panel placement](application-lifecycle.md#cluster-owned-panel-workspaces).
  Check [window restoration](../../frontend/src/core/panel-windows/workspaceCheckpoint.test.tsx)
  and [closing the last app tab while a panel remains open](../../backend/workspace_panel_lifetime_test.go).
