# Navigation Workspace Contract

The app shell has one independent Global workspace and one retained workspace per open
cluster. Owners: routes in `frontend/src/core/navigation/viewRegistry.ts`, state in
`ViewStateContext`, favorites in `favoriteRoute.ts` and `FavoritesContext`, tabs and
sidebar in `frontend/src/ui/layout`, Global views in `frontend/src/modules/global`.

## Workspaces

- Global state is never stored in a cluster's navigation entry. Per-cluster navigation
  is keyed by `clusterId` and holds only Cluster, Namespace, and Overview routes.
- `GlobalViewType` and `ClusterViewType` are disjoint. Old saved routes are converted at
  launch and on import (`saved_data_migration.go`), never in the live route union.
- The Global tab shows only while more than one cluster is open. Below two, the shell
  exits Global and restores the foreground cluster's route.
- Entering Global keeps the foreground kubeconfig. Choosing a cluster exits Global
  before activating it. Close does nothing on Global, because it would close the
  foreground cluster that Global hides.
- A link from Global prepares the target cluster's route and sidebar selection, exits
  Global, and only then activates the kubeconfig.
- Global views fan out over per-cluster refresh scopes. Never create an aggregate
  multi-cluster scope.
- Overlays that block the foreground cluster never cover Global. Each Global row shows
  its own cluster's state.
- The header title is `scope - view`, without the cluster name, which the tabs already
  show. Global views show only the view (`activeViewTitle.ts`).

## Favorites

- `favoriteRoute.ts` alone interprets a saved route and its cluster, for matching,
  activation, and menus. A non-Global favorite is pinned when it has a `clusterId` or a
  saved kubeconfig selection.
- Cluster filter values keep their exact case. An empty facet value stays distinct from
  a literal label such as `__empty__`.
- Opening one waits for the cluster, and for namespaces on namespace routes, then
  navigates, and only then exposes `favoriteToRestore`. The table waits for its route
  and its own saved state before restoring.
- Reordering ignores repeated and unknown IDs and appends omitted favorites. Backend and
  frontend cache follow the same rule.
- Favorite clusters are kubeconfig selections in `favorites.json`, so export, import,
  and reset include them. One whose kubeconfig disappears stays saved.
- Every saved change broadcasts `favorites:library-changed`, and each window reloads
  both lists. A reload that overlaps another change reads the file again.

## Sidebar Organization

| Scope | Direct links (in order) | Groups |
| --- | --- | --- |
| Cluster: Insights | Overview, Attention, Best Practices, API Resources, Identities | Cost |
| Cluster: Cluster | Browse, Events, Config, Namespaces, Nodes, RBAC, Storage | Extensions |
| Namespace | Browse, Events, Map, Workloads, Pods, Autoscaling, Config, Network, Quotas, RBAC, Storage | Extensions |

- `viewRegistry.ts` owns the ordered descriptors. The sidebar, command palette, and
  favorites all read them. A grouped view may use a short `sidebarLabel`; elsewhere its
  full `label` keeps names unique.
- Filter resource families by discovery before grouping. Map shows only for individual
  namespaces.
- Workloads stays the default namespace view. That lives in `ViewStateContext`, not in
  descriptor order.
- Identities is an observed-subject view, so it sits in Insights. Best Practices has no
  badge: its findings last until the spec changes, so a count would never clear.
- Resource views are top-level rows, so the default view is always visible. Extensions
  and Cost start collapsed, and their state is a saved preference shared across
  namespaces and clusters.
- Icons come from `viewIcons.tsx`, shared with the command palette.
- The whole sidebar is one scroller with sticky section headings. Its
  `scroll-padding-top` must equal the heading height, or focus moves stop underneath.
- Navigating to a grouped view reveals its group and namespace, even when discovery
  arrives later. A restored selection or an unrelated refresh never undoes a manual
  collapse.
- Alt-click opens the view that lists the object, by API group, kind, and scope: its
  family's view, then the view of its kind's list domain, then Browse
  (`kindViewMap.ts`).

## Command Palette Search

- Commands and objects follow one rule: every word must match, in any order. The catalog
  query, the client's scoring, and the commands must stay on it.
- Only a whole kind name, plural, short name, or alias becomes a kind filter. Rejected:
  filtering on the start of a kind name, because `sta` then hid an object named `staging`.
- Objects stay in one group after the commands, so late results never move the selection.
- A cluster that is a favorite shows under both Favorite Clusters and Clusters.

## Cluster Attention

Overview is the capacity landing page. Attention lists the objects that need action.
Resource views remain the place to browse and operate on full inventories.

- Overview pod signals open Attention with Kind and Findings already set. Never link
  Overview's warning events to Cluster Events: they include namespaced objects, and
  Cluster Events does not.
- One row combines an object's active causes and carries its complete identity. Any
  RBAC-visible catalog object can appear. Events come from the event store, not the
  catalog.
- Findings are a backend-owned facet. Requests and saved filters use stable type IDs,
  never labels.
- The index is maintained from reflector bundles and catalog feeds, and a domain timer
  advances grace periods and expiry. The `attention` clock is the only change signal.
- **Policy lives in one place,** `cluster_attention_policy.go`: status rules, grace
  periods, precedence, and order. Shared durations are constants in `cluster_attention.go`
  and `cluster_attention_timing.go`. Never classify in an evaluator. Severity is closed:
  `info`, `warning`, `error`. An object takes its highest.
- Errors, restarts, and info findings show at once. An unhealthy or not-ready Pod shows
  as `info` and becomes a `warning` after its grace period. Transient workload warnings
  and replica mismatches stay hidden until theirs ends.
- **Reported statuses** come from what an object says about itself: Argo CD, Flux,
  Karpenter, HPAs, PVCs, External Secrets, and certificates. The NodePool limit threshold
  lives with the Karpenter facts, so its table, details, and Attention agree.
- A finding that needs two sources, such as a Pod waiting for an IP and its sandbox
  warning, pairs them by UID and clears when either ends.
- **Service has no ready endpoints** needs a complete endpoint list for the namespace.
  An unavailable list is never evidence.
- **Catalog absence never proves deletion.** The catalog feeds publish nothing before its
  first full sync, and a missing catalog object never removes a saved ignore. A reflector
  delete, a full reflector list without the object, or a live object with the same name and
  a new UID does.
- **Ignoring** covers one finding on one object (by UID), a type in this cluster, or a
  type in every cluster. Another active cause keeps the object visible. An object rule goes
  only on that proof, or when the user restores it. Best Practices shares the store, and
  each view lists only its own types.
- Missing permission or data is availability, never a health finding.
- Namespace-level warning, utilization, and quota comparisons belong in Cluster Namespaces,
  not Attention.
