# Navigation Workspace Contract

The app shell has two workspace owners: one independent Global workspace and
one retained workspace per open cluster.

## Workspaces

- `ViewStateContext` owns the active workspace. Global state is never stored in
  the selected cluster's navigation entry.
- Per-cluster navigation is keyed by `clusterId` and stores only Cluster,
  Namespace, and Overview routes.
- `GlobalViewType` and `ClusterViewType` are disjoint. Legacy persisted
  `cluster:fleet` and `cluster:global-namespaces` favorites are normalized at
  the favorite navigation boundary, never in the live route union.
- The synthetic Global tab (`__global__`) shows only while more than one cluster
  is open and is neither closeable nor draggable.
- Entering Global keeps the foreground kubeconfig. Choosing a cluster exits
  Global before activating it, whether by its tab, the previous/next cluster
  shortcuts, or the command palette. Global counts as the tab before the first
  cluster for those shortcuts.
- Close does nothing on Global: it would close the foreground cluster, which
  Global hides (`ui/navigation/closeActiveClusterOrWindow.ts`).
- A link from Global to cluster data stages the target cluster's route and
  sidebar selection, exits Global, then activates the target kubeconfig.
- Below two open clusters, the shell exits Global and restores the foreground
  cluster's retained route.
- Global views fan out over per-cluster refresh scopes; never create an
  aggregate multi-cluster scope.
- Foreground-cluster blocking overlays never cover Global views; each Global
  row presents its own cluster's lifecycle/auth state.

## Active View Title

`core/navigation/activeViewTitle.ts` builds the header title `scope - view`
(cluster tabs already name the cluster). Scope is the namespace on namespace
views (All Namespaces by display name) and `Cluster` on cluster views,
including Overview. Global views show only the view; no title shows without an
open cluster. Default favorite names add the cluster name (except on Global
views) and join parts with ` / `. Panel windows show their cluster name in the
same slot.

## Favorites

- `favoriteRoute.ts` owns persisted route and cluster-target interpretation,
  shared by matching, activation, and menu availability. A non-Global favorite
  is pinned when it carries a `clusterId` or saved kubeconfig selection;
  `clusterId` wins when present.
- Cluster filter values keep exact case across persistence and migration.
  Empty facet values stay distinct from literal labels such as `__empty__`.
- `FavoritesContext` runs the handoff as waiting/restoring phases: it waits for
  the target cluster to be operational (and namespace readiness for namespace
  routes), applies navigation, and only then exposes `favoriteToRestore`. The
  view's table waits for the matching route and its own persistence to hydrate
  before restoring and consuming the request. A waiting request
  stays available to the cluster/navigation work that makes it ready;
  lifecycle progress extends its expiry window.
- Reorder ignores repeated and unknown IDs, appends omitted favorites in their
  current relative order, and assigns contiguous positions; backend and
  frontend cache follow the same rule.
- Favorite clusters are kubeconfig selections (`<kubeconfig path>:<context>`)
  stored in `favorites.json` beside view favorites, so favorites export,
  import, and reset include them. The cluster tab menu toggles one through
  `FavoritesContext`; the command palette lists favorite kubeconfigs first,
  then by context and file. A favorite whose kubeconfig disappears stays saved
  and returns to the top when the context is discovered again.
- Every saved favorites change, view or cluster, broadcasts
  `favorites:library-changed`; each window then force-reloads both lists, as
  preferences do with `settings:preferences-changed`. A reload that overlaps a
  saved change or another forced reload reads `favorites.json` again rather
  than adopting the older copy. A favorites or settings import reloads the
  importing window, then broadcasts so every other window reloads too.

## Sidebar Organization

| Scope | Direct links (in order) | Extensions |
| --- | --- | --- |
| Cluster: Insights | Overview, Attention, Best Practices, API Resources, Identities | — |
| Cluster: Cluster | Browse, Events, Config, Namespaces, Nodes, RBAC, Storage | Custom Resources, then Cert Manager, External Secrets, Karpenter |
| Namespace | Browse, Events, Map, Workloads, Pods, Autoscaling, Config, Network, Quotas, RBAC, Storage | Custom Resources, Argo CD, Cert Manager, External Secrets, Flux, Helm, Prometheus Operator |

- The cluster scope has two headed sections, Insights then Cluster, listed in
  `CLUSTER_SIDEBAR_SECTIONS`; every cluster descriptor names its
  `sidebarSection`, and Overview and Attention lead the first section.
- Insights ends with a Cost group (Nodes, Namespaces, Workloads, Pods). A group
  renders where its first member sits in descriptor order. Grouped views may set a short `sidebarLabel`; the command
  palette, header, and favorites keep the full `label` (Node Cost, Namespace
  Cost, …) so names stay unique outside the group.
- Identities is an observed-subject view, not a resource category, so it sits
  in Insights rather than with the resource views
  ([cluster identities](../architecture/cluster-identities.md)).
- Best Practices follows Attention without a badge: its findings hold until the
  spec changes, so a count would never clear
  ([best practices](../architecture/best-practices.md)).
- Workloads stays the default namespace view; the default lives in
  `ViewStateContext`, not in descriptor order.
- `viewRegistry.ts` owns ordered view descriptors and their required
  `sidebarGroup`; `primary` views are top-level rows outside any group.
  Filter resource families by active-cluster discovery (and, for namespaces,
  the All Namespaces support filter, so Map appears only for individual
  namespaces) before grouping. Command-palette and favorite view
  choices consume the same ordered descriptors. Grouping changes neither
  stable view IDs nor route-update ordering before entering the Cluster view.
- Both scopes use `SIDEBAR_VIEW_GROUPS` and the shared `SidebarViewGroup`
  renderer with compact rows and no separators. The resource views are
  top-level rows, so the default namespace view is always visible; Extensions
  and Cost start collapsed. A group header ends with a disclosure caret, right
  after its name, that points right while closed and down while open.
- View icons come from `ui/navigation/viewIcons.tsx`, which the sidebar and
  the command palette's cluster and namespace view entries share. Browse and
  Events use one icon in both scopes; a view without an entry uses the generic
  category icon.
- Disclosure state uses three persisted app preferences (Extensions × Cluster
  and Namespace, plus the cluster-only Cost group), each read by its own
  group, and the existing keyboard navigation surface; target parsing accepts only registered group IDs. Namespace group
  disclosure is shared across namespaces and clusters and survives collapsing
  the parent namespace; keyboard targets carry the namespace key and group ID.
  When a subgroup expands, the sidebar scroller rechecks the whole namespace
  group after the animation, treating the pinned heading as covered space.
- The whole sidebar is one scroller (`.sidebar-scroll`); the namespace list
  does not scroll on its own. Each section heading is sticky and stays pinned
  until the next section's heading pushes it out, so the gap after a section
  lives inside it. The scroller's `scroll-padding-top` equals the heading
  height, so focus moves and `scrollIntoView` stop below the pinned heading
  (checked in WKWebView). Headings reserve room for the collapse button.
- Navigating to a grouped view reveals its category and, for namespace views,
  its parent namespace, including repeated Alt-click navigation after a manual
  collapse. Both scopes share this policy and resolve the group from available
  descriptors (keeping discovery gates). Fresh selection requests reveal the
  destination even when discovery arrives later; mounting with a restored
  selection and unrelated refreshes preserve manual collapse.
- Alt-click goes to the view that lists the object, resolved from its API
  group, kind, and scope (`utils/kindViewMap.ts`), in this order:
  - its resource family's view;
  - the view whose `listDomain` (`core/navigation/viewRegistry.ts`) is the
    kind's list domain, a kind facet generated from the backend registry;
  - Browse, for any kind without a dedicated view, in the object's cluster
    or namespace scope.
  A backend test checks that each list domain's table lists the kind, and a
  type check requires a view for every list domain.

## Cluster Attention

Overview is the cluster health/capacity landing surface. Attention, right after
it, is the single-cluster inventory of objects needing operator action;
resource views remain the place to browse and operate on full inventories.

- Overview pod signals open Attention with `Kind = Pod` and Findings staged
  before navigation: starting/terminating → `pod-unhealthy`, failing →
  `error-presentation`, not-ready → `pod-not-ready`, restarts → `restarts`.
  The ready Pod count opens the all-namespaces Pods view.
- Never link Overview's whole warning-event section to Cluster Events: it
  mixes namespaced objects, while Cluster Events holds only events about
  cluster-scoped objects.
- A row combines one object's active typed causes and carries its complete
  cluster/GVR identity; Kind and Name links open it. Any RBAC-visible catalog
  object can appear; Events come from the events store, not the catalog.
- Findings is a backend-owned typed query facet. A row may publish several
  finding type IDs; values OR within Findings and AND with Kind, Namespace,
  Severity, and other filters. Labels come from the centralized finding
  policy; requests and persisted filters use stable type IDs.
- A per-cluster maintained query store holds findings, updated incrementally
  from the Pod, workload, Node, and Event reflector bundles; a domain-owned
  timer advances grace periods and event expiry. The
  `attention` stream clock is the only change signal (catalog subset changes
  update the index, which rings it); the frontend refetches the current page
  and polls only as the stream-down fallback.
- The catalog publishes two coalesced backend-only subsets, keeping scans off
  the render path and preserving the maintained-store spill/Cold-serving
  contract:
  - Objects deleting behind finalizers → `deletion-blocked-by-finalizer`
    (**Deletion blocked by Finalizer**), merged with health causes for the same
    UID; includes discovered custom resources and Namespace `spec.finalizers`.
  - Objects reporting their own status: Argo CD Applications (sync, health,
    last sync operation phase, active conditions), ApplicationSets (health,
    True conditions), Flux objects (not ready, suspended), and Karpenter
    NodePools (resources over the limit threshold)
    → `argocd-application-out-of-sync`, `argocd-application-degraded`,
    `argocd-application-missing`, `argocd-application-sync-failed`,
    `argocd-application-error`, `argocd-applicationset-error`,
    `flux-not-ready` (error: Ready=False not progressing, or Stalled on the
    current generation; not while deleting), `flux-suspended` (info; never an
    OCI HelmRepository, whose `spec.suspend` Flux ignores),
    `karpenter-nodepool-near-limit`. An aspect may hold several values; a rule
    matches when any does, and each matching rule adds a cause.
    The NodePool threshold lives with the Karpenter facts, so the Karpenter
    table, NodePool details, and Attention flag the same pools.
  - The same status feed covers HPA scaling failures, lost PVCs, ExternalSecret
    sync errors, certificate issuance failures and expiration, and Karpenter
    NodeClaims stuck in a provisioning stage. Certificate expiry warnings begin
    within seven days and honor a later scheduled renewal. NodeClaims have a
    ten-minute startup grace period.
- Neither subset publishes before the catalog's first full sync (a partial view
  would read as deletions). Catalog absence never proves deletion (failed or
  denied listing, removed CRD), so catalog findings never prune per-object
  ignores. A recreated object (same name, new UID) drops the old object's
  ignores once any source sees it, even if the index never saw the old object,
  since Kubernetes allows one object per name.
- Severity is closed (`info`, `warning`, `error`). Status rules,
  restart/replica policies, precedence, and sort order live together in
  `backend/refresh/snapshot/cluster_attention_policy.go`; classify there, not
  in individual evaluators.
  - `info`: Deployment/StatefulSet `Scaled to 0`, CronJob `Idle`, DaemonSets
    with no eligible nodes, transient unhealthy Pods within grace.
  - `warning`: finalizer-blocked deletion, restarts, insufficient ready
    replicas, warning Events, non-ready Pods past grace, non-error workload or
    Node states.
  - `error`: Pod, workload, or Node states whose canonical status presentation
    is `error`.
- Multiple signals take the highest severity and show causes in error, warning,
  then info order. Inactive info findings, restarts, and errors are immediate.
  Transient unhealthy Pods show immediately as `info` (`pod-unhealthy`) and
  become `warning` at their grace deadline; `pod-not-ready` (container
  readiness) transitions the same way. Transient workload warnings and replica
  mismatches stay hidden until grace ends. The Overview count and
  `pod-not-ready` exclude Succeeded Pods and Pods without containers.
- **Pod IP allocation failed** pairs a current Pod waiting for an IP with a
  sandbox creation warning that reports an IP assignment failure for that Pod
  UID. It appears on the Pod with the assigned node and owner, independently of
  generic warning Events. It clears on IP assignment, Pod replacement, or loss
  or expiry of the supporting Event.
- **Pod cannot schedule** reports the scheduler's reason from the current
  PodScheduled condition. **Pod volume setup failed** and **Volume provisioning
  failed** pair warning Events with the current Pod or pending PVC UID.
  These causes have their own ignore rules. Ready nodes can also appear for
  disk, memory, or PID pressure, or an unavailable node network.
- **Service has no ready endpoints** uses readable EndpointSlices for
  selector-backed Services after the startup grace period. It needs a complete
  endpoint list for the Service's namespace. An unavailable list supplies no
  negative evidence, and recovery clears the finding as endpoints become ready.
- Ignore scopes per cause: this finding on this object, this type in this
  cluster (persisted with that cluster), or this type in all clusters (current
  and future). Object rules key
  on cluster, full GVK, namespace/name, UID, and finding type, so they never
  transfer to a replacement. Another active cause can keep the object visible.
  The filter bar's Ignored findings control restores all three. Best Practices
  shares this ignore store with distinct finding type IDs, and each view's
  Ignored dialog lists only its own types. Authoritative
  reflector delete/replace prunes object rules whose UID is gone; unavailable
  inputs never prune (missing permission is not deletion). Type rules persist
  until restored.
- Namespace-level warning, utilization, and quota comparisons stay in Cluster
  Namespaces; the Global Clusters summary is in
  [multi-cluster](../architecture/multi-cluster.md). Permission restrictions
  and unavailable inputs are data-availability states, not resource-health or
  access-comparison columns.

## Ownership

- Route vocabulary: `frontend/src/core/navigation/viewRegistry.ts`,
  `frontend/src/types/navigation/views.ts`
- Workspace state: `frontend/src/core/contexts/ViewStateContext.tsx`
- Tab and sidebar shell: `frontend/src/ui/layout/ClusterTabs.tsx`,
  `frontend/src/ui/layout/Sidebar.tsx`
- Global views: `frontend/src/modules/global/components`
- Favorite normalization: `frontend/src/core/navigation/favoriteRoute.ts`
