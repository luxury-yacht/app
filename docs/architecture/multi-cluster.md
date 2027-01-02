# Multi-Cluster Contract

Every cluster is independent: auth, refresh state, caches, navigation, runtime
operations, permissions, and object actions for one cluster never affect another.

## Agent Contract

- The active tab is foreground selection only. Never infer a cluster from it
  once data crosses a boundary. A missing, ambiguous, or stale cluster identity
  is an error, never a fallback to the current cluster.
- Inactive tabs are retained workspaces, not disposed views, and create no
  producer demand ([data freshness](data-freshness.md)).
- A surface shows only the active cluster's values, or names the cluster beside each
  value. It never mixes clusters without saying so.
- Refresh domains are single-cluster. Views across clusters fan out over
  per-cluster state and never use an aggregate scope.
- Every add, close, replace, or clear goes through `KubeconfigContext`. UI never
  edits selected clusters locally or calls the generated selection commands.
- `KubeconfigContext` sends a window's commands one at a time. They carry no
  sequence number, so its queues are what keep the last tab change last. They
  are not duplicates of the backend's serialization; keep them.
- Adding or removing a cluster uses the live update path, not only initial
  setup. Removal cleans refresh, catalog, runtime operations, streams, and
  cluster-scoped UI state.
- One frontend store holds cluster state (below). Never add another
  cluster-keyed cache in a React context or hook.
- Test the open and close paths for foreground, background, and removed clusters.

## Identity And Scopes

- `clusterId` identifies one kubeconfig file and context. It is a hash of the
  file's cleaned path and the context (`clusterIDFor`), so it is stable across
  runs, and moving or renaming the file makes a new cluster.
- The ID is opaque: never parse or build one. Never show it when the cluster is
  known; use `clusterLabelForID` in the backend and `useClusterNameResolver` or
  `clusterLabels` in the frontend. Callers still report the ID, and error details
  replace it when they render.
- Settings, table layouts, and named workspaces are keyed by the ID. A favorite
  stores its kubeconfig path and context, and its ID is derived on each read.
- A selection's text is `path:context`, made the same way by
  `kubeconfigSelection.String` and `kubeconfigSelectionText`. Never trim, split,
  or display it.
- Desktop and headless `ApplyClusterWorkspace` commands require an explicit
  context for every tab. Restore accepts an older path-only entry only when
  the file contains exactly one context and it has a name.
- Refresh scopes start with one `clusterId|` and are built and decoded only by
  the scope codec ([refresh-system.md](refresh-system.md#scope-and-identity)).

## Ownership

Owners and which may call which: [backend-services](backend-services.md#owner-map).
Beyond it:

- Watcher, auth, and transport producers publish `ClusterRuntimeIntent` values
  without blocking. The queue retains the newest generation per cluster
  and kind even if publications arrive out of order. Workspace drops stale
  work. Transport outcomes name the issuing Kubernetes client. A transport
  rebuild starts its cooldown on admission. Replacing the client resets
  failure history and keeps the cooldown until it expires or the tab closes.
- One `clusterSessions` directory per engine indexes the current session by
  opaque cluster ID. The session holds clients, config and action barriers,
  transport health, lifecycle timer, work slot, API metrics, permission rules,
  replayable workspace values, refresh generation and catalog. A disconnected
  tab can have a session before client construction succeeds.
- The session owns one Kubernetes rate limiter from discovery onward.
  Preference changes reach connecting clients, installed clients and diagnostics
  through the same limiter. Published REST configs retain their initial values.
- Only `clusterSessions` mutates directory entries. Its transitions check the
  expected client, work slot, lifecycle entry or refresh generation and commit
  visible changes with their workspace revision. Auth recovery can reuse a
  manager across client generations. A stale rebuild, heartbeat, metrics
  discovery or slow timer must never update its replacement. Preflight and
  heartbeat report credential failures through the issuing transport and skip
  errors it already reported, even if recovery has since completed.
- Session transitions release the lock before waiting, doing I/O, delivering
  events or stopping services. `ClusterWorkspaceProjection` exposes replayable
  health, pause and revision values. The refresh topology lock still orders
  aggregate route changes.
- Retirement clears connection state even when client construction failed.
  A cancelled slot or a routed generation can drain after retirement. A
  replacement catalog can only be removed by its own generation. Empty sessions
  leave the directory. Shutdown seals it against late producers.

## Cluster Workspace State Plane

- `ApplyClusterWorkspace` updates a window's whole tab set and returns the
  authoritative snapshot. Use it instead of chaining selection, auth, and
  lifecycle reads. Every visible state change advances the revision in the same
  commit.
- Reads never wait for selection work, so an unreachable cluster cannot block
  hydration.
- The process connects the union of every window's tabs and every panel
  reference. A cluster is torn down only when nothing references it. Closing one
  view of a cluster shown elsewhere releases only that view.
- The React-free `clusterWorkspaceStore` subscribes to events before it hydrates.
  Contexts and hooks are selectors over it. The `no-direct-cluster-workspace`
  Biome plugin keeps the raw events in `core/cluster-workspace`. Known gaps: it does
  not catch a direct `GetClusterWorkspaceStateForWindow` call, or a subscription to
  `cluster:permissions:changed`.

### Open And Selection Ordering

- Selection commands run one at a time but never wait for a connecting cluster.
  `selectionQueuePolicy` says what each does to the connection in progress. Work
  that is cut short queues the rest itself, so no command has to.
- Everything that builds a cluster's clients or data services runs in that
  cluster's one work slot (`clusterOperationCoordinator`), so an older result
  never replaces a newer one. Work on one connected cluster stays out of the
  selection queue.
- A tab is acknowledged once its membership is committed, before it connects.
- Discovery and delayed snapshots never overwrite a newer selection or event.
- Settings displays the discovery snapshot shared by the window. Each folder
  edit applies to the latest saved paths, even if another window edited them
  while the folder picker was open. Before saving an edit or import, every
  view of each cluster outside the new search roots must approve closing.
  A failed read of a file still inside a root does not remove its tab.
- A successful edit refreshes discovery and prunes the affected tabs before
  notifying every window. Each window rereads its own membership. Only startup
  can reuse the original workspace hydration. Initial admission requires
  discovery. Later, a successful membership read remains authoritative
  even when discovery fails. A rejected selection command can also report
  an empty window.
- A window may report foreground and comparison demand for its own tabs
  as soon as membership commits, even while the clients are connecting.
  Removing a tab clears that window's demand. The renderer supersedes
  queued reports even when the window becomes empty, and the backend
  checks membership again when recording a report already in flight.

### Close

- A close hides the tab at once. The managed set (`managedKubeconfigs`,
  `managedClusterIds`) keeps the cluster until native removal is accepted, and
  everything persisted or owned uses that set, so a denial restores the tab.
- Close guards run before switching away can unmount their controls. The native
  close is the only membership change; the renderer never writes a second one.
- Panel reads, opens, and publication need confirmed membership. A visible tab
  never authorizes them.
- Requests and streams stop before the native close is asked
  (`holdClusterRequests`), because the backend can retire their producers once it
  accepts. A denial resumes them. After acceptance late results cannot recreate the
  cluster, and reopening creates a new runtime once the cleanup is done.
- Catalogs of the remaining clusters survive a selection change.

### Connection Work And Failure

- Clusters connect independently (`startConnections`). A slow or failed one never
  holds up another, and its failure stays with it.
- The connection owns a cluster's data services until its first attempt to start
  them ends. Then the governor, the rebuild paths, or the reconnect loop own them.
- A cluster whose first data services cannot start, because it does not answer, is
  `reconnecting`, never `ready`. One `clusterReconnector` asks it again. It does not
  use the health check, which a working API server can fail. A loaded cluster that
  stops answering stays `ready` with `degraded` health.
- An edited kubeconfig reconnects only the open clusters whose own entries
  changed. A change that leaves the entries alone restarts nothing, because login
  helpers rewrite their files. Clients carry the entries they were built from.
- Actions resolve clients through `ResolveClusterDependencies`, which refuses them
  while the clients may belong to a server or account the user has replaced. A
  renewed credential is not a new account (`kubeconfigAccounts`), but an opaque
  token that changes at every connection can keep actions waiting.
- Shells, port forwards, and drains started before an edit keep their old clients.
- When clients may belong to another account, `cluster:permissions:changed` makes
  the windows ask again.
- client-go keeps one OpenID Connect login per server, issuer, and client ID.
  `openIDLogins` separates them, and clients with the same login share it because
  an issuer can accept a refresh token only once.
- A tab whose clients could not be built stays open as `disconnected`. Refreshing
  cannot rebuild them. Saving the kubeconfig again or reopening the tab retries, and so
  does any change to the open clusters, which connects every one without clients.

### Startup And Search Paths

- **A kubeconfig that works with `kubectl` works in the app.** Discovery and
  clients share `loadKubeconfigFile` and `confirmContextUsable`. Do not use the
  package functions `clientcmd.ConfirmUsable` or `MinifyConfig`: they refuse or drop
  entries `kubectl` uses, such as a context without a user for `kubectl proxy`.
- Known differences: the app cannot ask for a name and password, run a login
  command that needs a terminal, read `KUBECONFIG` or variables only the user's
  shell sets, or fall back to `http://localhost:8080`. A context must have a name.
- Kubeconfig parse errors can repeat secrets. `loadKubeconfigFile` strips them, so
  load every kubeconfig through it.
- A folder scan skips hidden files, except `.kubeconfig`, and copies such as `config.old`, and judges every
  other file by content. The watcher rescans on every accepted change; do not filter
  by the paths kubeconfigs name, which can be links.
- Search-path changes are saved first, then retarget the watcher before reading,
  so a folder created after launch is watched.

## Global Clusters View

- Global views read each open cluster's own scope with its own lease, so a change
  to one never restarts another. Rows keep their `clusterId`, and a denied or
  failed cluster stays visible in its row or marks the table partial.
- **Global → Clusters** shows a paused cluster as Paused, with the age of its data under
  Updated. A login or connection problem outranks Paused, and the age stays. Updated says
  Live only while the cluster is connected and loaded, and auto-refresh is on.
- **Global → Namespaces** marks a paused cluster's rows with the pause chip beside the cluster
  name. The chip stays whatever the connection does, because it is about the row's age.
- In **Global → Clusters** only the Cluster link navigates. Every Global link
  prepares the destination before activating its kubeconfig
  ([navigation](../frontend/navigation.md)).
- `fleet` and `cluster-fleet` are saved IDs for **Global → Clusters**; keep them.
