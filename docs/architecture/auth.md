# Auth Contract

Auth state is per cluster. A failure, retry, or recovery in one cluster never
poisons other selected clusters.

## Agent Contract

- Surface auth failure without clearing unrelated cluster data; pause or block
  only the affected cluster's refresh, streams, actions, and diagnostics.
- Recovery rebuilds the affected cluster's client and dependent subsystems
  before normal refresh resumes.
- Transport errors, missing clusters, and auth failures are distinct states.
- Tests show that unrelated clusters keep refreshing and accepting actions through a
  failure, its recovery, and the removal of the failed cluster.

## Ownership

- Auth state manager: `backend/internal/authstate`.
- Client auth wiring and error classifier: `backend/cluster_runtime_clients.go`,
  `backend/cluster_client_contract.go`.
- Events and recovery lifecycle: `backend/cluster_runtime_auth.go`,
  `backend/refresh_auth.go`, `backend/workspace_auth.go`.
- Frontend: the cluster-workspace store (`frontend/src/core/cluster-workspace`)
  with `AuthErrorContext.tsx` as its selector facade; refresh pause/recovery in
  `frontend/src/core/refresh`.

## State Model

- Durable state lives in the per-cluster auth manager as explicit states, never derived
  from error strings or stderr. Captured stderr is only logged.
- Every `cluster:auth:*` event names its cluster, and a consumer updates only that one.
- State-change callbacks run in commit order after releasing the manager lock.
  Both hosts can read the workspace from a notification.
- Frontend consumers read auth through the store or its facade; never install
  another set of Wails auth listeners or another cluster-keyed auth map
  ([state plane](multi-cluster.md#cluster-workspace-state-plane)).

### Recovery error classification

One recovery loop per cluster owns the retry cadence and exits only on a successful probe
or cancellation. Each failed probe has a class (`authstate.ErrorClass`):

- **auth**: the cluster rejected the credentials or the exec credential plugin failed.
  `MaxAttempts` of these settle the state to `invalid`. That is not a stop: probing
  continues, so credentials fixed outside the app (a fresh SSO login) recover without user
  action.
- **connectivity**: the cluster could not be reached. It never consumes attempts, which
  keeps a cluster upgrade (a multi-minute outage, often with transient 401s) from
  stranding the cluster in `invalid`.

Rules:

- Only the current probe can change the verdict or resume traffic. A request
  sent before rejection may still succeed. `TriggerRetry` probes at once and
  retires the earlier attempt, even if its login helper is still running.
- No public attempt counter. Progress carries `secondsUntilRetry` and the last verdict.
- The blocking auth overlay appears only for confirmed auth verdicts (settled
  `invalid`, or a probe rejected by the cluster), with one message and a
  next-recheck countdown. Connectivity recovery shows as "Reconnecting" in the
  connectivity indicator, as does a cluster whose data services cannot start, or
  whose health checks fail, unless its data is still loading on time.
- Recovery probes always build a fresh client from kubeconfig, never through the
  cluster's wrapped transport, which blocks requests while auth is not valid.
- Expected auth and connectivity outcomes stay in the local log and lifecycle
  UI, not Sentry ([which ones](error-reporting.md#cancellation-and-expected-outcomes)). A
  client-side deadline counts as connectivity for recovery but is still reported.

### Startup and credential-helper diagnostics

- Auth and namespace callbacks wait only for their cluster's work slot, never in the
  selection queue ([multi-cluster](multi-cluster.md#open-and-selection-ordering)), and
  never cancel the client construction that produced them. Before teardown or
  recovery, auth callbacks check that the installed clients still use the
  manager that issued the callback. Publishing an authentication failure
  also checks the session under the same lock as the lifecycle update.
  A late callback cannot recreate a closed session.
- client-go drops a credential helper's stderr. The desktop's exec wrapper forwards it and
  hands back only a recognized diagnostic kind, never provider output or credentials,
  through a private per-cluster file. The file's identity stays the same for the process,
  so client-go's authenticator cache does not grow with each probe. A storage failure
  keeps ordinary auth. Headless engines run the configured provider directly
  because the embedding executable has no desktop wrapper entry point.
- Restricted exec plugin policies keep client-go's original command check and
  are not rewritten for capture; their errors keep the available client-go
  detail. Process-global stderr never supplies a cluster's diagnosis.
- Installation guidance requires `missing-helper`; an exec command or helper
  exit code alone does not prove the executable is missing. Expiry diagnostics
  keep refresh guidance even with an exec helper. A nonexistent AWS SSO token is
  `missing-credentials` (credential-refresh guidance), distinct from expiry and
  a missing executable.

### Rebuild wiring invariant

`rebuildClusterSubsystem` wires rebuilt clients to the cluster's existing auth
manager before discovery (`buildClusterClientsWithManager`). Every client
generation has its own `authstate.ClientTransport`. Replacing or removing the
clients retires that transport's failure reports. Late requests still return
their own errors to the caller.

### Refresh runtime invariant

- Before recovery withdraws a serving cluster's routes, its lifecycle moves
  to `reconnecting`. Even when the first probe succeeds, refresh waits for
  the replacement routes. A successful probe alone cannot resume reads.
- Recovery order: rebuild clients → establish a never-started refresh runtime →
  schedule the rebuilt manager → update aggregate routing → start catalog state
  and streams.
- An initial auth failure can abort selection before refresh setup creates its
  process-level context; recovery may then establish that shared refresh context
  and heartbeat before scheduling the rebuilt manager.
- A deliberately stopped process runtime is a teardown boundary: recovery aborts
  before publishing the rebuilt subsystem. Only an open cluster that connects or
  becomes `reconnecting` may reopen the runtime.
- Failure to schedule the rebuilt manager aborts publication; aggregate routing
  and catalog collection never expose an unscheduled subsystem.
- The recovered cluster then follows the ordinary
  [readiness rules](refresh-system.md#permission-and-readiness).
