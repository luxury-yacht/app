# Data Access Contract

Frontend reads go through one of two brokers; components and feature hooks
never call backend read transports directly. Timing, retention, and request
intents are owned by [data-freshness.md](data-freshness.md).

## Broker Choice

| Broker | Package | Use for |
| --- | --- | --- |
| `dataAccess` | `frontend/src/core/data-access` | Refresh domains, cluster/resource RPC reads, permission/capability reads |
| `appStateAccess` | `frontend/src/core/app-state-access` | Settings, kubeconfig inventory, app info, app logs, session lists, persisted UI state |

- Feature components never call generated cluster-data Wails read bindings,
  `QueryPermissions`, `fetchScopedDomain`, or refresh manual-trigger helpers.
  Add a typed reader wrapper under the owning broker (`readers.ts`) and call
  through it, declaring diagnostics labels, adapter type, request reason, and
  scope.
- Commands and mutations may use action-specific bindings with full cluster and
  object identity.
- `dataAccess` honors paused auto-refresh: passive reads are blocked while user
  reads run ([request intents](data-freshness.md#request-intents)). A blocked
  read is not an error and shows no passive loading spinner.
- `appStateAccess` stays independent of refresh-domain lifecycle policy.
  Settings schema, mutations, rollback, and runtime effects follow the
  [app preferences contract](app-preferences.md).
- Other starting points: refresh HTTP client
  `frontend/src/core/refresh/client.ts`; settings metadata cache
  `frontend/src/core/settings/appPreferences.ts`.

## Request correlation

- Every executed `dataAccess` read gets a `broker-read-N` request id; do not
  create a second correlation id.
- Refresh reads forward it as `X-Correlation-ID` on manual-refresh, job-status,
  and snapshot requests. The backend reuses it as the snapshot-build and queued
  manual-refresh operation identity, so diagnostics, structured errors, and
  breadcrumbs name the same request.
- The refresh orchestrator presents handled failures before the broker call
  completes, so it passes the live id into the shared error boundary. Telemetry
  resolves only ids still registered as active broker requests, never an
  arbitrary caller-supplied id.

## Wails command boundary

Composition and dependency directions are owned by
[backend-services.md](backend-services.md).

- `backend.DesktopService` is the sole registered Wails service. Each command
  delegates to exactly one owner-shaped interface (table below); lifecycle and
  `/api/v2` handling are separate collaborators. Rejected: one interface with
  every command, and a `DesktopService` back-pointer to the composition root.
- `backend.ApplicationRuntime` is not a service and has no methods, so owners
  need no `//wails:ignore` directives.
- Wails generates the callable module at
  `frontend/bindings/github.com/luxury-yacht/app/backend/desktopservice.ts` and
  shared DTOs in the adjacent `models.ts`; DTOs from nested Go packages stay in
  matching generated subdirectories.

| Owner | Commands | Responsibility |
| --- | ---: | --- |
| `FavoritesService` | 5 | Favorites persistence |
| `UIStateStore` | 7 | Grid and cluster-tab UI persistence |
| `PreferencesService` | 16 | Settings, themes, zoom, kubeconfig search-path reads, cost providers, and cluster provider assignments |
| `DataManagementCoordinator` | 5 | Import, export, and factory reset |
| `ClusterAttentionService` | 6 | Attention ignore and restore rules |
| `WorkspaceCoordinator` | 6 | Window selection, namespace scope, diagnostics, and search-path mutation |
| `ClusterRuntimeManager` | 3 | Kubeconfig inventory, client diagnostics, and auth retry |
| `ResourceGateway` | 19 | Resource reads, permissions, YAML, logs, explain, and object actions |
| `NodeCostService` | 2 | Public AWS and Azure compute estimates for a node or cluster-wide report |
| `OperationsCoordinator` | 10 | Shell, port-forward, drain, and live-operation lifecycle |
| `UpdateCoordinator` | 6 | Update checks, download, skip, and restart |
| `AppLogService` | 5 | Process log reads, writes, and clear |
| `DesktopShell` | 6 | Native dialogs, CSV and log save, workspace-menu dispatch, and process UI visibility |
| `DesktopShell` (`PanelWindowCommands`) | 25 | Native panel-window and shared panel-workspace protocol: open, dock, close, tab/cluster transfer, quit preflight |
| `PanelMetricsService` | 2 | Object panels' live metric samples: append and series reads |

### ResourceGateway

- Owns request-shaped resource work: exact catalog resolution, capability
  queries, typed details, YAML, object actions, Helm and node-log operations,
  response and SSRR caches, and permission-aware cache validation. It receives
  narrow collaborators and never stores the composition root; cluster-client,
  dependency-resolution, and transport-health collaborators point directly to
  `ClusterRuntimeManager`.
- The object catalog is its only production GVK-to-GVR and object-existence
  resolver; the generated kind registry is the per-kind vocabulary. Resource
  requests never fall back to kind-only discovery, infer a cluster, or read
  preferences. It reads the shared `ContainerLogsSelectionPolicy` and
  `PermissionFetchPolicy`, which successful settings operations push into.
- Cache-invalidation rules: [refresh-system.md](refresh-system.md#snapshot-caches).

### Compute cost estimates

Node Overview requests estimates through `dataAccess` after the node details mark
the node eligible. `NodeCostService` uses the complete panel reference to read
the node through `ResourceGateway`, including its permission check, then resolves
the cluster's explicit provider, or the first saved provider for the node's
cloud, through `PreferencesService`. Any provider change can change which provider a cluster
uses, so every change notifies all open estimates and cost reports after the
new settings are saved. The estimate has its own request deadline and
failure state. Kubernetes details stay available when pricing is unavailable.
A node labelled Spot (by Karpenter, an EKS managed node group, an AKS node
pool, or GKE) is estimated at its cloud's current Spot price: AWS sets it per
availability zone and serves it from EC2, which needs
`ec2:DescribeSpotPriceHistory`; Azure lists it beside the pay-as-you-go rate;
GCP lists Spot vCPU and memory rates beside the on-demand ones.
An unavailable estimate or report carries a typed pricing issue: credentials,
access denied, missing rate, or request failed. The UI names what to fix, and
`NodeCostService` writes the cloud's detail to the application log once per cluster,
provider, and issue for the session.

The Costs view requests reports through `dataAccess`. The window retains each
open cluster's last successful report for its current namespace scope revision.
Costs reuses a report younger than 15 minutes without another read unless its
inputs have changed. The active cluster shares the Nodes domain's object change
signal once it has a ready or empty report. That signal covers both Node objects
and scheduled pods. Metric signals leave the report alone. A change recalculates
the report at most once a minute after the last check, so pod churn coalesces
into one read. If Costs is closed, a change marks the cached report for its next
visit, and the Nodes lease stays held until the active cluster's report stops
qualifying or the cluster changes. While Costs is visible and auto-refresh is
enabled, a 15-minute fallback reconciles quiet clusters. The previous report
stays visible during refresh, and revisits share an in-flight read. An explicit
refresh bypasses the age check and the minute interval. Provider, permission, and namespace scope changes
invalidate affected reports. Closing a cluster drops its report. A reply from
an invalidated request cannot restore the old report.

The read is scoped to `clusterId` in data-access diagnostics. The backend checks
the user's namespace scope before reading anything from the cluster. It lists
nodes first and lists pods only when a node can be priced and a provider opens
its price lookup, so unsupported, unconfigured, and credential-failure reports
never read pods. `ResourceGateway` requires cluster-wide node and pod list
permission. It uses ReplicaSet and Job list permission when available to
attribute pods to Deployments and CronJobs.
Kubernetes reads and pricing requests share a 30-second deadline. The GCP
catalog cannot be filtered, so its read (the whole Compute Engine price list)
is shared per API key, runs up to two minutes past that deadline, and is kept
for six hours; a stale catalog answers while a newer one is read. The report
calculates both allocation modes from the same inputs so changing the algorithm
or breakdown only changes the local table. The table projects hourly USD over
24 hours for a day and 730 hours for a month.

### Generated binding anchor

The generated internal `BindingModelAnchor` method on `*DesktopService` carries
a type-level `wails:inject` directive that keeps every resource detail DTO
reachable for the Wails models. The object-details payload tags each detail
with its `detailType`, and `genrefreshcontracts` types `details` from those
models (`ObjectDetailTypes`, generated from the same detail-fetcher table).
`genappbindings.Render` emits the anchor in package `backend`, so
`DesktopService` and the generated file must stay there; moving it first
requires a tested target-package option in that generator.
