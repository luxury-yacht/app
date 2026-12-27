# Multi-Cluster Contract

Every cluster is independent: auth, refresh state, caches, navigation, runtime
operations, permissions, and object actions for one cluster never affect another.

## Agent Contract

- Besides the root `AGENTS.md` list, APIs, stores, and diagnostics carry
  `clusterId`.
- The active tab is foreground selection only; never infer a cluster from it
  after data crosses a boundary. Missing, ambiguous, or stale cluster identity is
  an error, never a fallback to the current cluster.
- Open inactive tabs are retained workspaces, not disposed views. Activation and
  inactive-tab demand follow [data freshness](data-freshness.md); selection adds
  no readiness delay and never turns inactive tabs into producer demand.
- Refresh domains are single-cluster; cross-cluster views fan out over
  per-cluster state, never aggregate scopes.
- Every add/close/replace/clear goes through `KubeconfigContext`'s unified
  selection transition (`openKubeconfig`, `closeKubeconfig`,
  `setSelectedKubeconfigs`). UI never splices selected clusters locally or calls
  generated backend selection/close commands.
- A window sends its `ApplyClusterWorkspace` commands one at a time through
  `KubeconfigContext`'s selection and visibility queues. Each command is its own
  request with no sequence number, and the backend applies a window's commands
  in arrival order, so the queues are what keep the last tab change last. Do
  not remove them as duplicates of the backend's serialization.
- Add/remove updates aggregate refresh handlers and object-catalog services via
  the live update path, not only initial setup. Removal cleans refresh
  subsystems, catalog state, runtime operations, stream subscriptions, and
  cluster-scoped UI state.
- Frontend lifecycle, auth, health, namespace-scope revision, selection, and
  visible-cluster state project one cluster-workspace state plane; never add
  another cluster-keyed cache in a React context or hook.
- Test open/add and close/remove/clear paths, distinguishing foreground,
  background-open, and removed-cluster states.

## Identity And Scopes

`clusterId` is the app's identity for a kubeconfig context; the same context name
in two kubeconfig files is two clusters, even when the file names match.

- The ID is a hash of the kubeconfig file's cleaned path and the context
  (`clusterIDFor` in `cluster_runtime_kubeconfig_selection.go`). It depends on
  nothing else, so it is the same in every run and does not change when other
  files appear or disappear. Moving or renaming the file makes a new cluster.
- The ID is opaque. Never parse it or build one: the backend derives it, and the
  frontend reads it. `KubeconfigInfo.clusterId` covers the contexts discovery
  lists; the workspace state's `kubeconfig` covers every open tab, including one
  whose file cannot be read, and lifecycle events carry it for a cluster opened
  after the window. The frontend keeps each one seen since launch, so an
  open cluster outlives a failed or shorter discovery.
- Never show the ID when the cluster is known. Text shows the cluster name, or
  the kubeconfig file and context where two clusters share a name
  (`clusterLabels` for a list of selections, `kubeconfigFileName` for the file
  alone, `useClusterNameResolver` for an ID,
  `clusterLabelForID` in the backend). Error details and Diagnostics tooltips
  replace IDs when they render (`nameClustersInText`), so callers still report
  the ID. Logs pass the ID in the cluster slot, not in the message
  (`describeScopeForLog` splits a scope).
- Settings, table layouts, and named workspaces saved per cluster are keyed by
  this ID. A favorite is not: its kubeconfig path and context say which cluster
  it opens, and the backend derives the ID from them on every read.

Refresh scopes are cluster-prefixed (`clusterId|`,
`clusterId|namespace:default`, `clusterId|<domain-specific-scope>`), built and
decoded only by the scope codec
([refresh-system.md](refresh-system.md#scope-and-identity)). The prefix is one
opaque `clusterId`, never a list; unprefixed scope
strings are rejected.

## Ownership

Owner map and dependency directions: [backend-services](backend-services.md).

- Beyond that map: `ClusterRuntimeManager` also owns watcher retargeting,
  cluster metadata and lifecycle state, dependency resolution, and heartbeat
  probes; `WorkspaceCoordinator` owns supersession generations, selection
  diagnostics, and namespace-scope rebuild coalescing; `RefreshCoordinator` owns
  aggregate routing. Neither Cluster Runtime nor Refresh calls back into
  Workspace.
- `ClusterWorkspaceProjection` is a leaf: source owners write through narrow
  methods; it owns no clients, selections, or refresh subsystem.
- Watcher, auth, and transport producers publish typed `ClusterRuntimeIntent`
  values to an owner-local queue, non-blocking and coalesced by intent kind plus
  `clusterId`; a coalesced kubeconfig intent keeps the changed paths of every
  intent it replaced. Workspace, the single consumer, rejects stale generations
  per kind/cluster and routes accepted work through the serialized selection
  boundary. Shutdown stops the consumer before auth recovery and the watcher can
  publish more.
- `ClusterRuntimeManager` stores pushed QPS/burst for future clients and retimes
  existing mutable limiters and API-metrics entries; it never reads Preferences.
- `ClusterAttentionService` (`backend/cluster_attention_service.go`,
  `cluster_attention_rules.go`) owns the Attention lock, six Ignore/Restore
  commands, and the cluster-indexed live target registry; it persists through a
  narrow `PreferencesService` repository and never reaches through Refresh.
- Frontend (`frontend/src/`): `core/cluster-workspace/clusterWorkspaceStore.ts`
  (state, runtime-event reconciliation),
  `modules/kubernetes/config/KubeconfigContext.tsx` (selection UI),
  `core/refresh/clusterScope.ts`, `ui/layout/ClusterTabs.tsx`,
  `core/contexts/ViewStateContext.tsx` (Global/per-cluster navigation).
- Backend starting points:
  [cluster-auth-lifecycle skill](../../.agents/skills/cluster-auth-lifecycle/SKILL.md).

## Cluster Workspace State Plane

### Backend snapshot

- `GetClusterWorkspaceStateForWindow` returns the peer's selected contexts and
  foreground intent plus process-wide, cluster-indexed lifecycle, auth, health,
  and namespace-scope revisions.
- `ApplyClusterWorkspace` updates the peer's complete tab set before
  visible-cluster activation and returns the authoritative per-window snapshot;
  selection UI uses it instead of chaining selection/auth/lifecycle reads.
- Each workspace-visible state writer advances the workspace revision under its
  own lock, in the same commit; capture retries if the revision moves.
- Public reads take the peer-selection lock, not the serialized selection-work
  boundary, so unreachable clusters cannot block hydration.
- Visibility-only `ApplyClusterWorkspace` bypasses the selection boundary without
  advancing or cancelling its generation. Tab-set changes stay ordered (no
  window supersedes another's mutation) and capture their snapshot before
  releasing the boundary.
- The connection generation is replaced only when the process-wide selection
  changes; panel retain/release, view moves, and duplicate-view open/close keep
  in-flight clients and auth results.

### Process selection union

- The backend keeps one cluster-tab set per app window plus cluster-scoped panel
  references; their deterministic union owns process-wide selected kubeconfigs,
  clients, refresh subsystems, catalogs, and runtime operations. Teardown
  requires that no app view or panel reference retains the cluster.
- Closing a tab releases only that view while another app window shows the
  cluster. Closing the final app tab first guards and closes its native panel
  windows and discards its shared panels; closing an app window instead keeps
  docked panels and leaves floating panels open.
- The native close command records a view's removal before another close
  decides finality; renderer selection reconciles that result.
- Cluster-tab moves stage the target before removing the source. A panel-only
  renderer projects its fixed cluster without an app-view tab set
  ([panel workspaces](application-lifecycle.md#cluster-owned-panel-workspaces)).
- Adding a panel reference to an owned selection, or releasing one while another
  owner remains, takes only the short workspace-ownership lock. Check and update
  are atomic, so no reference bypasses retirement after the last owner leaves.
  Final-reference release stays serialized with teardown; both join the
  shutdown drain.

### Open and selection ordering

- Commands run one at a time in the selection queue, but none of them waits for
  a cluster that is connecting. The policy of a command
  (`selectionQueuePolicy`) says what happens to the connection in progress:

  | Policy | Used for | Connection in progress |
  | --- | --- | --- |
  | Replacing | The process tab set | Cancelled |
  | Preempting | Search paths | Cancelled |
  | Tab change | A window's tabs | Cancelled |
  | Ordered | Window and panel ownership, a kubeconfig context that is gone | Goes on outside the queue; closing the tab of that context then cancels it |
  | Connect | The rest of a connection that was cut short | Waited for |

  Every command runs, except that a newer replacement drops an older one that is
  still waiting.
- Connection work that is cut short queues the rest itself
  (`executeSelectionChangeWork`), so no command has to. It is cut short when it is
  cancelled, when a newer command makes it obsolete, or when a command is already
  waiting as it starts. A cancelled connection leaves the queue at once, even when a
  credential helper ignores the cancellation; what the helper returns later is
  discarded. One such job is queued at a time, and it does nothing once another
  command has connected the open clusters. Startup and an edited kubeconfig connect
  outside the queue: they queue that job when they are cancelled, unless newer
  connection work has run since (`continueConnections`), and only work in the queue
  may decide that nothing is left to connect. A client build that failed, rather
  than being cut short, is not retried.
- Work on one connected cluster (kubeconfig edits, transport rebuilds, login
  recovery or loss, namespace scope) runs in the background and not in the
  selection queue, so no tab command waits for it.
- Each cluster has one work slot (`clusterOperationCoordinator`), and everything
  that builds its clients or data services runs in it, so an older result never
  replaces a newer one. How work enters depends on what it is:

  | Work | When the cluster is busy |
  | --- | --- |
  | Client build, kubeconfig edit | Ends the older work, but waits for a credential helper, which cannot be interrupted |
  | Starting data services after a client build | Waits; newer work ends it |
  | Login recovery or loss, namespace scope change | Waits; no other work ends it |
  | Transport rebuild, permission revalidation, reconnect loop | Skipped |

  Work that is cancelled before it enters ends nothing. The governor does not use the
  slot: moving a cluster out of memory excludes only the final stop of the same data
  services (`Subsystem.StopMu`). Closing the tab ends all work in the slot. The time
  limit covers the work, not the wait. A client build that reaches it keeps its clients
  (`timedOutOnInit`), and like data services that reach it, leaves the cluster
  `reconnecting`. A context keeps its first error, so past the limit only
  `clusterOperationCancelled` still tells whether the tab closed or newer work took over.
- Selection acknowledgement follows the membership and restart-selection
  commit, before connecting; the connection work after it stays inside the
  serialized mutation and shutdown drain.
- The renderer serializes membership RPCs in user order and paints tab identity
  immediately; foreground commands use an independent ordered lane, so a later
  tab switch beats an earlier membership ack.
- Reopens wait for close guards and accepted removal. Discovery hydration and
  delayed command snapshots never overwrite newer selection intent or lifecycle
  events; discovery reads deferred by a membership change or close rerun after
  it settles, reconciling discovered removals against the latest backend
  selection.

### Close

- A close click removes the tab and selects its neighbor immediately, even with
  a pending open ack or native close.
- `selectedKubeconfigs`/`selectedClusterIds` are visible tabs;
  `managedKubeconfigs`/`managedClusterIds` keep closing clusters until native
  removal is accepted. Persisted tab order, panel publication and ownership,
  navigation (including Global), sidebar, and namespace retention use the
  managed set, so denial restores position and state.
- Local close guards run before switching away can unmount their controls;
  native removal waits for the prior tab admission. Each close captures its
  preflight participants before awaiting them; later foreground changes cannot
  add a second native close to that transaction.
- Native close is that close's sole membership mutation. A participant must
  report a native commit for the requested cluster, or the close fails and the
  tab returns. After acceptance the renderer adopts the removal without another
  full-set membership write.
- A sibling close may be committed while its response is in flight; renderer
  snapshots cannot order it. No exclusion set survives a close, so transfer
  hydration can readmit the cluster.
- Panel directory reads, object opens, and docked publication require confirmed
  membership; optimistic tab visibility never authorizes native panel access.
  This gate neither waits for connection readiness nor blocks the membership
  command.
- The renderer holds the cluster's request gate before native preflight, aborts
  its requests and streams, and prunes its refresh runtime on acceptance. Denial
  or failure releases the hold, resumes retained work, and restores the tab
  without overriding a newer foreground choice. Only accepted removal disposes
  retained state.
- Panel guards and publication flushes finish before acceptance. The close ack
  precedes client, refresh, and catalog cleanup, which stays inside the
  serialized selection mutation and shutdown drain; reopens and later mutations
  wait for it. Cleanup failures go to selection diagnostics and cluster-scoped
  logs without restoring the tab.
- Catalogs of surviving clusters persist across selection changes; catalog
  teardown belongs to removal or replacement of the owning refresh generation.
- Frontend stream/snapshot continuations belong to the runtime instance that
  started them; once removal retires it, queued work cannot recreate it, late
  subscriptions are disposed, and late failures cannot republish. Reopen
  creates a new runtime.

### Connection work and failure

- A process-selection change may cancel obsolete connection work before
  waiting for the selection mutation; ownership changes that leave the union
  unchanged keep in-flight authentication.
- Admitted tabs report later connection failure through lifecycle state and
  selection diagnostics. Open, close, release, and startup share
  `startConnections`, which connects each cluster on its own: build its clients,
  then start and publish its data services. A quick cluster serves its data while
  a slow one still connects, and a failure stays with its cluster.
- The connection owns a cluster's data services until its first attempt to start
  them ends. Then the governor and the rebuild paths own them, or the reconnect
  loop when the attempt failed. The governor therefore leaves a `connecting`,
  `connected`, or `reconnecting` cluster alone, and a later selection change
  leaves a loaded, cooled, or `reconnecting` cluster alone.
- A cluster whose first data services cannot start, because it does not answer, is
  `reconnecting`, never `ready`. `clusterReconnector` asks it every
  `ClusterReconnectInterval` through its current clients and rebuilds it once it
  answers. Clients that lag behind the kubeconfig (`clientsAreOutdated`) are not asked,
  because the server they know may be gone: the loop builds new ones. The same loop
  re-warms a cooled cluster that the user returns to (`reconnectSoon` wakes it at
  once); until the cluster answers, its retained data stays on screen. The loop skips a cluster that waits for a login, because the
  login starts its data services. It does not use the health check, which a
  working API server can fail. The loop belongs to the refresh runtime, which is
  open whenever a cluster is `reconnecting`.
- Clients are replaced only while the tab they were built for is still open
  (`replaceClusterClient`). A tab that was closed and opened again is another one.
- Discovery checks a tab when a window opens it. An open tab stays valid when
  its kubeconfig later goes missing or unreadable, so it never blocks opening or
  closing another cluster.
- A kubeconfig file change is matched to open tabs, not to connected clients.
  Discovery runs at once under its own lock. Each open cluster whose own entries
  changed then reconnects at once in its own slot, whether it has clients or not
  (`reconnectEditedCluster`), so an edit neither waits for nor restarts another
  cluster's connection. A cluster that was serving is `reconnecting` until it loads
  again, because the file can name another server now. Only tabs whose context is
  gone close in the queue. Replacing or renaming the file's folder counts as a change
  to the file.
- A cluster's entries (`kubeconfigEntries`) include its context, server, user, and
  both the resolved path and contents of its certificate authority file. Changing
  to another file with the same contents or embedding the certificate rebuilds
  the clients because client-go reloads the named file when certificates rotate.
  A renewed client certificate is no change, because client-go reads its file
  again by itself. While a file that they name is missing, the kubeconfig counts as
  unreadable. Clients are built from the same reading of the file as the entries they
  carry (`kubeconfigReading`), so a write in between cannot make the two differ. Helm
  uses the connection settings of these clients too and never opens the file.
- A change that leaves the entries as they were restarts nothing: a
  credential helper can write its kubeconfig each time its cluster connects, and other
  programs add contexts to a shared file. A build that failed forgets them, so saving
  the file again retries it.
- Any rebuild can be the first to read an edit, and the report of the edit is then
  ignored. Clients therefore carry the entries they were built from, and a rebuild that
  read others applies them even when it fails (`endFailed`): it ends the old data
  services and leaves the cluster to the reconnect loop. A cancelled one leaves them to
  the work that cancelled it, or to the re-warm of a cluster that was cooled meanwhile.
- Actions on a cluster are refused as `ClusterNotReady` while its clients were built
  from other entries than the ones that count for it (`actionEntries`): they can belong
  to a server or an account that the user no longer means. Every action resolves its
  clients through `ResolveClusterDependencies`, which checks this. Another server or
  account, or a kubeconfig that cannot be read, counts as soon as the app sees it, also
  when the edit is applied later. The app looks at an unreadable one again every
  `ClusterReconnectInterval`, because the watcher can miss what mends it. Recognized
  renewals count once they are applied. Undoing the edit ends the
  wait. If no reconnect follows, `cluster:permissions:changed` is sent then
  (`askPermissionsAgain`), because permission checks waited too.
- `kubeconfigAccounts` compares the certificate subject and the issuer and subject
  of a JSON Web Token. A new password or key alone counts as a renewal. For an
  opaque bearer token or an OpenID Connect login without a known account, the app
  compares the token digest or login key. A change makes new actions wait immediately
  but keeps the ordinary reconnect interval. If a helper rewrites an opaque token
  at every connection, actions can stay blocked until the token stabilizes.
- client-go keeps one OpenID Connect login (`auth-provider: oidc`) per server, issuer,
  and client ID until the app ends. `openIDLogins` gives each login in a kubeconfig its
  own, so new clients use the one that the file holds. Clients with the same login share
  it, also after the app has renewed it, because an issuer can accept a refresh token
  only once. Just before the app writes a renewed login back, it checks that the file
  still holds that login. If it cannot write, only this app has the renewed one, until
  it quits or a later write succeeds.
- What was started before the edit goes on with its old clients: shells, port
  forwards, and drains. A port forward that lost its pod waits for the new clients
  without using up its attempts. Cancelling a drain asks the cluster nothing, not even
  for permission (`CancelDrainNodeJob`): it only ends requests of this app.
- Clients built from an edited kubeconfig can belong to another account. Once their data
  services are published, `cluster:permissions:changed` announces them
  (`announcePermissions`), also when a later attempt is the first that succeeds.
- Entries that do change each time are applied at most once every
  `KubeconfigChangeInterval` per file. A later change within that time is applied
  when it is over, and the interval doubles up to `KubeconfigChangeMaxInterval` while
  changes keep coming, so that a slow cluster can finish loading in between. Another
  server or account has an interval of its own (`kubeconfigChangeKey`), so renewed
  credentials do not hold it up.
- When no cluster has clients left, the refresh runtime stops
  (`stopWithoutClusters`). A tab whose clients could not be built stays admitted and
  `disconnected` until its kubeconfig file changes, another connection command runs,
  or it is closed and reopened; refreshing cannot rebuild missing clients.
- Discovery and preflight propagate the connection context so cancellation
  drains their HTTP requests.
- Closing a canceled connection removes lifecycle and API-diagnostics entries
  that never acquired clients. API diagnostics retire with shared workspace
  state on deselection, pruning, and final-tab clearing; peer-owned clusters keep
  diagnostics and request history.

### Startup and search paths

- Startup runs `PreferencesService.EnsureLoadedForStartup` before entering the
  selection mutation, then restores the immutable selected-kubeconfig snapshot
  inside it. The connections run outside the lock with that generation's
  cancellation context, so a newer selection can cancel them without waiting on
  an unreachable API server. Startup connection work never holds the native
  runtime-ready callback.
- Search-path changes persist first, have Cluster Runtime retarget the watcher
  and rediscover, classify removed selections, then reconcile refresh,
  selections, clients/auth, operations, projection state, and the persisted
  remainder.
- A kubeconfig that works with `kubectl` works in the app. Discovery and the clients
  share one loader and one check, `loadKubeconfigFile` and `confirmContextUsable`. The
  check refuses, for example, a missing certificate file. A missing token file is only
  reported when the cluster connects. Do not use client-go's `clientcmd.ConfirmUsable`
  or `MinifyConfig` functions: they also refuse or drop entries that `kubectl` uses, such
  as a context without a user for an `http` address (`kubectl proxy`). Relative file
  paths start at the kubeconfig's folder.
- A context must have a name, even when it refers to an unnamed cluster or user.
  Discovery marks an unnamed context invalid. Reject an empty context after a
  selection delimiter. Older saved selections can be bare paths, so if the file
  contains an unnamed context, require an explicit name to avoid opening a
  different cluster.
- Over `https`, `kubectl` asks for a name and password when a context has no user. The
  app cannot, so it marks such a context `Invalid`. The command palette and the
  favorite dialog do not offer an `Invalid` context, and a saved workspace does not open
  it; the backend refuses to build its clients. Other known differences: a login command
  that needs a terminal, `KUBECONFIG` (which the app does not read), variables that
  only the user's shell sets, and a context without a cluster or server, for which
  `kubectl` tries `http://localhost:8080`.
- A folder scan leaves out hidden files and copies such as `config.old`, and judges every
  other file by its contents (`shouldSkipKubeconfigName`). It reads files that may hold
  secrets, and a parse error can repeat them, so load every kubeconfig with
  `loadKubeconfigFile`, whose errors do not.
- The watcher starts a new scan for every change it accepts by name, including files that
  login helpers rewrite. Do not compare the path with those that kubeconfigs name: they
  can name a file through a link. An open cluster reconnects only if its own
  kubeconfig changed what the cluster uses.
- `kubeconfigSelection.String` and the frontend's `kubeconfigSelectionText` produce the
  same text for a context, `path:context`. A path that has a colon of its own ends in a NUL
  character instead. Never trim, split or display that text; use the helpers beside them.
- Every rediscovery retargets the watcher first, so a folder created after
  launch is watched before it is read. A watched folder that was removed or
  renamed starts a new fsnotify watcher, because on macOS the old one keeps
  following the renamed folder's files. A changed file permission is an event like an
  edit: the app may no longer read the kubeconfig, or may again.

### Frontend store

- The React-free `clusterWorkspaceStore` subscribes to runtime events before
  initial hydration. Live fields beat only hydration responses already in flight
  when the event arrived; later snapshots heal missed state.
- It owns the foreground activation/serviceability boundary and immutable
  snapshots. `AuthErrorContext`, `ClusterLifecycleContext`, health hooks, and
  refresh readiness are selector facades; internal event-bus emissions are
  wake-ups, never a second cache.
- Initial hydration publishes discovered kubeconfigs and the restored tab set
  before awaiting foreground activation, whose hold gates cluster-data refresh;
  activation failure cannot erase discovery or tab selection.
- The `no-direct-cluster-workspace` Biome plugin restricts the combined
  workspace RPC and lifecycle/auth/health/namespace-scope Wails events to
  `frontend/src/core/cluster-workspace`.

## Global Clusters View

Global workspace rules (entry/exit, staged links, fan-out) live in
[navigation](../frontend/navigation.md). Multi-cluster specifics:

- While Global is selected the foreground kubeconfig keeps backend priority but
  its tab is not visually active.
- **Global → Clusters** fans out `cluster-overview` over one `clusterId|` scope
  per eligible open cluster. Rows keep the originating `clusterId` and use
  overview-owned readiness, capacity, workload, metrics, and
  unavailable-resource projections.
- Each eligible cluster has its own keyed lease owner; adding or removing one
  touches only its lease, never cycling survivors' leases or startup fetches.
  Global table persistence, pagination, and replay-cache ids are fixed per
  Global view, never derived from membership.
- Lifecycle, failed health checks, and confirmed auth failures stay per row
  (ready, loading, reconnecting, connection degraded, disconnected, auth-required
  together); no overview refresh
  starts for a cluster whose lifecycle cannot activate that domain.
- Only the Cluster link is interactive: it prepares the destination's
  navigation and sidebar, activates its kubeconfig, and opens its Overview. The
  Needs Attention cell (not-ready nodes, failing pods) is not a link.
- The internal `fleet` route and `cluster-fleet` table-persistence id are
  compatibility identities for **Global → Clusters**.
- **Global → Namespaces** reads each open cluster's `namespaces` entry (no
  aggregate scope), uses **Cluster → Namespaces** columns plus cluster name, and
  keeps full row identity. Row navigation stages that cluster's namespace,
  namespace Browse view, and sidebar before activating it. Any open cluster
  without a namespace snapshot (denied or unavailable) marks the table partial.
