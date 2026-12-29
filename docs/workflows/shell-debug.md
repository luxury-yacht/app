# Shell And Debug Container Contract

Shell exec and debug container workflows combine RBAC, pod/container identity,
streaming IO, operation lifecycle, and object-panel UI. They are cluster-scoped
runtime operations ([operation-lifecycle.md](operation-lifecycle.md)).

## Rules

- A start request and a session carry the complete target `ResourceRef`, cluster included:
  a Pod with its container, or a Node for a node shell. The Shell tab and the Sessions list
  match and open that reference instead of rebuilding one from names.
- Debug container creation and shell attachment are separate steps; failure in
  either must not leave ambiguous session state.
- Capability gating distinguishes regular exec, debug container creation,
  attach, and unsupported Kubernetes API behavior
  ([permissions.md](../architecture/permissions.md)).
- Closing the tab or panel must remove its listeners. The terminal stream itself must end
  with the session: when the shell exits or its stream fails, on End Session or Stop, at the
  idle and maximum-duration limits, and on cluster removal and app shutdown.
- Closing the Shell tab or panel detaches without ending the session. Users end it with End
  Session or the Sessions list's Stop. The backend reports either as `ended`, so a Shell
  tab in any window treats it as a normal close, never a failed connection.
- Reattach and backlog stay scoped to the originating cluster and session.
- The Shell tab sends its terminal's size when a session opens and when it reattaches, not
  only when the panel is resized. A hidden terminal has no size, so nothing is sent until
  it shows.
- Ephemeral debug containers persist on the Pod until Pod deletion; the app
  does not remove them.

### Node shell

- It is `kubectl debug node/<name> --profile=sysadmin -it`: the app creates kubectl's node
  debug pod in `default`, waits for it, and attaches. It uses the user's own credentials,
  so RBAC and admission decide it as they would for kubectl. `nodes.NewDebugPod` is pinned
  to one kubectl version's spec, plus a `managed-by` label. Importing kubectl's own debug
  package was rejected: it adds modules and hides the privileged spec from review.
- The backend checks every permission it needs before it creates anything, including the
  delete that cleans up. The Node panel's Shell tab must gate on the same set
  (`NODE_SHELL_PERMISSIONS`).
- **The app owns a debug pod from before the create call until a delete succeeds.**
  - Cluster removal and shutdown cancel a start and wait, bounded, until it has deleted its
    pod.
  - A create that fails without a 4xx answer may have happened, so the start deletes the pod
    by its generated name. `AlreadyExists` names another owner's pod, which is never
    deleted.
  - Every way a session ends, and every failed start, deletes the pod. When that fails, the
    session stays listed as `cleanup-failed` and ending it again retries. Cluster removal
    and shutdown make one last attempt and log a pod they could not delete.

## Ownership

- Shell sessions, lifecycle, backlog, executor factories, and cleanup:
  `backend.OperationsCoordinator`, implemented by `backend/shell_sessions*.go`
- Debug container creation: `backend/resources/pods/debug.go`
- Node shell debug pods (build, wait, delete): `backend/resources/nodes/debug_pod.go`;
  start and cleanup wiring: `backend/shell_sessions_node.go`
- Object-panel shell/debug UI: `frontend/src/modules/object-panel`

## Validation

Smoke-test terminal stream behavior by hand.
