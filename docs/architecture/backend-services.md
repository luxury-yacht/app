# Backend Service Architecture

Canonical map of backend state owners and permitted dependency directions.
Detailed owner behavior lives in the linked domain docs; startup and shutdown
ordering in [application-lifecycle.md](application-lifecycle.md).

## Composition and transport

- `internal/bootstrap` creates the Wails application, passes it to
  `backend.NewApplicationRuntime` with updater and peer-window dependencies in
  `ApplicationRuntimeOptions`, builds `DesktopService` from the returned owners,
  and registers only that service.
- `newEngine` constructs the cluster runtime, refresh, workspace, operations,
  resource gateway, attention, node services and per-engine policies. Both hosts
  use this private composition. `ApplicationRuntime` embeds `engineComponents`
  and adds native owners. `HeadlessEngine` exposes commands and reads without
  exporting the underlying services. The two composition structs hold references
  only. Even private methods belong on the owner. The host wires startup and
  shutdown at construction. No domain owner may retain a composition root.
- `NewApplicationRuntime` creates each stateful owner once. Constructors receive
  their complete dependencies before returning. `RefreshCoordinator` and
  `WorkspaceCoordinator` reject an incomplete dependency graph rather than build
  substitutes. Tests use the shared owner fixtures
  instead of weakening constructors.
- `DesktopService` owns Wails command names, generated-binding reachability, the
  `/api/v2` entry point, and lifecycle delegation, but no behavior. Owners are not
  Wails-bound, so they need no `//wails:ignore`. Transport rules:
  [data-access.md](data-access.md#wails-command-boundary).

### Running without a desktop

`backend.OpenEngine(ctx, options)` takes an absolute `EngineOptions.ProfileDir`
for settings and cache storage and an explicit list of absolute
`KubeconfigPaths`. An empty list discovers no contexts. Each engine owns its
search paths independently of the environment and saved desktop settings.
The host may supply a logger, a concurrency-safe event callback and a clock
for lifecycle timers, heartbeat and diagnostics. Kubernetes request deadlines
remain tied to their contexts.

Use `GetKubeconfigs` for discovery. Opening a profile never reconnects its
saved selection. Select an explicit path and context with `SelectCluster`
in the `headless` window, or apply a complete selection to a named window
with `ApplyClusterWorkspace`. Selection updates require `WindowID`. A headless
window acquires tabs only through explicit selection. Reading its status
or changing visibility cannot retain another window's tabs. Membership
can commit before Kubernetes clients are ready. Read projected status with
`GetClusterWorkspaceStateForWindow` and access the authoritative window
revision through `WorkspaceDirectory`.

`WatchQuery` subscribes to an exact cluster-scoped query, including its page
parameters. Consume the first result and subsequent complete replacements
from `Updates`. Reacquire after generation retirement and call `Cancel` when
done. `ReadSnapshot` is a finite read. Treat shared results as immutable.
Hosts supplying their own connection can run the desktop query protocol
through `ServeQueryStream`. The engine opens no listener. Cancelling the
host context starts teardown. Shutdown cancels queued selections and gives pending selection
work the same two seconds as desktop quit. It seals the profile under the
settings writer lock so a stalled login cannot keep other sessions alive
or overwrite the selection after another engine reopens the profile.

The `headless` build tag excludes Wails adapters, event registration, native
window services and the updater. The read-only command below runs with a fresh
temporary profile. Use an isolated Kind kubeconfig and supply its exact context.

```sh
mise exec -- go run -tags=headless ./cmd/engine-check -kubeconfig "$KUBECONFIG" -context "$KIND_CONTEXT"
```

With `-await-namespace NAME`, create that namespace on the disposable cluster
after the command reports its initial count. It checks that a replacement
result includes the new namespace and verifies stream retirement. The command
does not create or delete Kubernetes resources.

### Composition ports

Five bind-once ports resolve construction-order edges:

| Port | Direction | Before its target exists |
| --- | --- | --- |
| Update check | `DesktopShell` to `UpdateCoordinator` | Returns an unavailable error |
| Kubeconfig search-path read | `DesktopShell` to `PreferencesService` | Returns an unavailable error |
| Installation telemetry repository | `ErrorReportingService` to `PreferencesService` | Returns an unavailable error |
| Kubernetes client rate-limit settings | `PreferencesService` to `ClusterRuntimeManager` | Retains the latest QPS/burst, pushes at bind |
| Refresh settings | `PreferencesService` to `RefreshCoordinator` | Retains the latest global-log limit and metrics interval, pushes at bind |

Ports reject a missing target and a second bind, call their target only after
releasing the bridge lock, and are bound inside owner constructors; they are
not general back-pointers or a license for later rewiring.

## Owner map

`internal/bootstrap/composition.go` wires the owners that serve commands into
`DesktopService`; the others are internal.

| Owner | Responsibility |
| --- | --- |
| `ApplicationLifecycle` | Service startup/shutdown, runtime readiness, process context, ordered owner lifecycle |
| `DesktopShell` | Concrete Wails application/window/menu/dialog/clipboard/event/screen access, local folder listing, CSV and log saves, native panel windows; unpersisted process-wide panel visibility for the macOS menu |
| `DesktopService` | Wails transport signatures and delegation only |
| `FavoritesService` | Favorites persistence and ordering |
| `NamedWorkspaceService` | Named workspaces: save, open, list, rename, and delete; stored by `UIStateStore` |
| `UIStateStore` | Persisted grid, cluster-tab, and named-workspace documents; never live visibility flags |
| `PreferencesService` | `settings.json`, themes, zoom, stored search paths, cost providers, coalesced lazy loading |
| `SettingsEffectDispatcher` | Stateless post-commit routing to write-only runtime sinks ([effects](app-preferences.md#loading-and-runtime-effects)) |
| `ErrorReportingService` | Reporter configuration and installation registration |
| `AppLogService` | Process log buffer and log commands |
| `UpdateCoordinator` | Update checks, download, staging, reconciliation, skip state, restart |
| `ClusterAttentionService` | Attention and Best Practices ignore rules, persistence transactions, live targets, its lock |
| `clusterSessions` | Owns per-engine transitions for cluster clients, config barriers, work slots, lifecycle, transport health, API diagnostics, workspace projection values, permission rules and current refresh/catalog generations |
| `ClusterWorkspaceProjection` | Replayable health, pause times, namespace-scope revisions and aggregate workspace revision |
| `ClusterRuntimeManager` | Kubeconfig discovery and watching, clients, lifecycle state, heartbeats, auth/recovery, transport health, API metrics, client rate limits |
| `RefreshCoordinator` | Per-cluster refresh/catalog lifecycles, HTTP/streams, publication, governor/spill state, global log limiter |
| `WorkspaceCoordinator` | Peer selections, serialized selection mutations, search-path changes, namespace-scope rebuilds, foreground demand, workspace assembly |
| `ResourceGateway` | Request-shaped resource reads/actions, permission and response caches, YAML, details, logs |
| `NodeCostService` | Public AWS, Azure, and GCP compute estimates for a node or a cluster-wide report |
| `PanelMetricsService` | Open object panels' in-memory metric samples, dropped when the panel directory reports the panel closed |
| `nodemaintenance.Store` | Cluster-keyed node-drain jobs, cancellation handles, bounded history, its lock |
| `OperationsCoordinator` | Shell, port-forward, container file copy, drain-operation registration, active-operation registry, cleanup |
| `DataManagementCoordinator` | Import/export and owner-directed live Factory Reset ([sequence](application-lifecycle.md#factory-reset)) |
| `ContainerLogsSelectionPolicy` | Shared per-scope container-log selection limit |
| `PermissionFetchPolicy` | Shared SSRR fetch-concurrency limit |

## Dependency direction

Dependencies point toward capabilities, never back to the composition root:

- No owner calls back into `DesktopService`. `ApplicationLifecycle` orders owners at
  startup and shutdown without absorbing their state.
- `WorkspaceCoordinator` sequences `ClusterRuntimeManager` and
  `RefreshCoordinator`. Cluster Runtime publishes typed intents to an
  owner-local queue whose single consumer is Workspace. Neither it nor Refresh
  calls Workspace.
- `RefreshCoordinator` reads Cluster Runtime, registers Attention targets, and
  owns the response-cache eviction handlers, which invoke `ResourceGateway`
  cache invalidators and then ring the `object-details` doorbell. Resource
  requests never call Refresh or take refresh/subsystem locks.
- `ResourceGateway` and `OperationsCoordinator` read the session's published
  catalog through a leaf projection. Retry telemetry remains engine-wide.
  Refresh owns generation and catalog publication. The session directory holds
  the only current catalog reference.
- `OperationsCoordinator` uses narrow cluster, permission, event, logging, and
  projection collaborators and owns all operation cleanup.
- One `nodemaintenance.Store` is a shared leaf keyed by `clusterId` that owns its
  lock and calls no consumer: node actions write drain state, Refresh reads it
  for `object-maintenance` snapshots, Operations lists and cancels through it.
- `DataManagementCoordinator` may sequence owner reset methods and narrow
  Workspace/Refresh functions; it never owns the state it resets.
- `DesktopShell` keeps the concrete Wails application. Never add a generic
  desktop adapter or move native state into `UIStateStore`.
- Cross-owner callbacks are narrow and one-directional. A leaf projection never calls
  its writers or readers, and each value in it has one writing owner. In
  `ClusterWorkspaceProjection`, every owner of shown state also bumps the revision, and
  Workspace removes a closed cluster's values.

## Source placement

A production file holds one state owner's methods and is named for what it does, never
`app_*` (`AppLogService` excepted). Cross-owner workflows belong to the sequencing
coordinator. `application_runtime_contract_test.go` enforces this, for the owners it lists,
and the composition rules above. Add a new state owner to the shared owner list in that test. Do
not swap its guards for exact method or field counts.

## Placing new behavior

1. Frontend-callable signature on `DesktopService`; behavior and state on
   exactly one owner.
2. A lock, cache, persisted document, or lifecycle resource lives with the owner
   of the invariant it protects.
3. A workflow spanning owners belongs on a coordinator that receives narrow
   capabilities, never `ApplicationRuntime` or an all-backend interface.
4. Prefer one-way events, invalidators, or leaf projections when a direct call
   would create a cycle.
5. Route runtime preference changes through a write-only settings-effect sink
   ([app-preferences](app-preferences.md#loading-and-runtime-effects)).
