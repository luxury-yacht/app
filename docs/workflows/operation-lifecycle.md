# Runtime Operation Lifecycle Contract

Runtime operations — shell exec sessions, port-forward sessions, active node
drain jobs, and container file copies — are live cluster-scoped workflows that
are cleaned up when their cluster goes away.

## Ownership

- `backend.OperationsCoordinator` owns the runtime registry, the shell and port-forward
  sessions, drain registration, file copies, and all per-cluster and process cleanup:
  `backend/runtime_operations.go`, `backend/shell_sessions*.go`, `backend/portforward*.go`,
  and `backend/file_transfers.go` ([file-copy.md](file-copy.md)). It never retains the
  composition root or calls back into Workspace or Refresh.
- A port-forward session carries the forwarded object's complete `target`. `podName` names
  only the pod currently serving it, which changes when a workload or Service forward
  reconnects.
- One `backend/nodemaintenance.Store` owns drain jobs, cancellation handles, and bounded
  history. Node actions write it, Operations cancels through it, and Refresh reads it.
- Frontend status rows: `frontend/src/ui/status`.

## Registry And Cleanup Ordering

- The runtime registry alone decides whether an operation is active. Workflow stores add
  row details but cannot create an operation or resurrect one the registry removed.
- Every live workflow registers one entry with its cleanup callback. Cleanup is
  idempotent. Stopping a shell or port forward that is gone, or cancelling a drain that has
  ended, returns an error. Cancelling a file copy never does.
- `StopCluster(clusterId)` advances that cluster's operation epoch, removes its entries, and
  only then runs their callbacks. A shell start, port-forward activation, or drain
  registration from an older epoch is rejected.
- Every path that removes a cluster (tab close, kubeconfig clear, selection pruning,
  removed-client cleanup) calls `StopCluster`, never one workflow's own cleanup. The
  frontend runs none: closing a cluster tab goes through `KubeconfigContext`'s selection
  transition.
- `Shutdown()` closes registration for the process first, then cleans up every cluster
  still in the registry. Its place in the shutdown order is in
  [application-lifecycle.md](../architecture/application-lifecycle.md).

## Status And Drain UI

- The Sessions status filters the process-wide shell and port-forward lists to
  the window's selected cluster. An empty window offers no session controls.
  Reopening a cluster shows its surviving sessions again. A running drain shows
  only in the drain dialog, and closing its cluster cancels it without a warning. A file
  copy shows only in [its own dialog](file-copy.md#requests-and-lifecycle).
- The drain dialog keeps showing the running or most recent attempt. A cluster that is
  reconnecting serves no new `object-maintenance` snapshot, so the dialog also reads the
  store directly (`useNodeDrains`) and shows whichever has the higher version. Starting a
  drain waits for the first read.

## Drain Target Binding

A drain is many writes, so it has no single request to tie to a UID.

- When the target carries the node's UID, as every drain started in the app does once the
  node has loaded, the cordon patch carries it, and it is read again after the pods are
  listed. A node replaced under the same name fails the drain before any pod is removed,
  and the job does not report it as left cordoned.
- Every drain removes only the pods it listed, each by its UID
  (`backend/resources/nodes/drain_listed_pods.go`), because the kubectl drain helper works
  by namespace and name. A pod recreated under the name counts as already removed. A 404
  that does not confirm that pod is gone fails the drain.
- The timeout is how long a drain waits for pods to terminate, and no eviction goes out
  after it passes. A drain that does not wait has no timeout. The cordon and the pod list
  are never under it. A cancelled drain reports cancelled, whatever the helper's error says.
- A second drain of a node that has one running is refused as a `Conflict`.

## Drain Refresh Rule

`object-maintenance` is live app-managed state, not a normal Kubernetes list
snapshot, and must never be satisfied from a stale snapshot cache.

- It may have several active scopes at once, such as a cluster scope and a node-specific
  drain dialog scope. Enabling one must not disable or reset another.
- The snapshot service bypasses its cache and singleflight for it, so a read after
  `startDrain` sees the new operation.

## Validation

Cover startup read, live update, repeated cleanup, and epoch rejection of starts that race
cluster removal or shutdown.
