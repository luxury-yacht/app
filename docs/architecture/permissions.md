# Permissions Contract

Three separate evaluators share identity rules, but not caches, failure behavior, or
diagnostics. Never use one in place of another.

| Evaluator | Decides | Code |
| --- | --- | --- |
| Refresh-domain permissions | Whether a domain can list, watch, and build data | `backend/refresh/{domainpermissions,permissions,system}` |
| UI permission reads | Which actions and controls show | `backend/resource_gateway_permissions.go`, `backend/capabilities`, `frontend/src/core/capabilities` |
| Backend mutation checks | Whether a write may run; the final authority | The write and action paths |

## Rules for Every Check

- A concrete-object check carries full object identity plus verb and, where it applies,
  subresource. Resolve the resource through the object catalog; never guess it from kind.
- Never authorize a cluster-scoped resource from namespace-only SSRR data.
- Denied is data. Show it, keep the domain visible in diagnostics, and never present
  missing data as an empty success.
- A rejected review is an answer. An unanswered review leaves the source
  unavailable until the next check. Refresh treats a negative result with
  `evaluationError` as unanswered, as do mutations and catalog list checks.
  The UI permission checker still treats it as a denial.
- Changes to descriptor catalogs, action matrices, or backend checks need parity tests
  for allowed, denied, and failed checks.

## Refresh Permission Rules

Scope matching: [namespace scope](namespace-scope.md#the-source-scope-rule). Frontend
handling of a denial:
[fail-fast contract](namespace-scope.md#fail-fast-contract-for-denied-domains).

- A domain with no readable primary source fails explicitly. A domain with
  several kinds or namespaces can serve the readable subset.
  Tables keep readable kinds visible and show pending sources as loading.
  An observed partial page retries unanswered checks even without a data change.
- Tables backed by reflectors apply current LIST and WATCH grants to each
  source and namespace before resolving anchors, rows, totals and facets.
  This also applies to retained rows during a rebuild. A Helm release
  inherits access from its storage Secret in that Secret's namespace.
- An `Optional` source cannot deny the domain. Optional checks share one
  five-second budget that starts alongside the primary checks for each read.
  Unconfirmed sources contribute no data. Their grants and partition readiness
  still reach the builder and partition the cache. A builder must declare each
  source it checks in its policy.
- Concurrent readers of the same permission share a review. The checker
  caches the answer before releasing waiters so a delayed reader can reuse it.
- `namespaces` fails fast on purpose, with no degraded fallback. A denied build still
  completes the cluster's Ready transition.
- Resource-stream permissions must match the snapshot runtime contract.
- A scoped Events query checks the Event's own namespace. This also applies
  to events about cluster-scoped objects. A denied namespace fails explicitly.
  Combined tables exclude unreadable rows before counting or paging and
  report which part of the scope is unavailable.
  The Object Panel can also read Events directly with LIST alone. It uses
  retained Events only with current LIST and WATCH grants in the same
  partition. For a cluster-scoped object, a scoped reader merges stored
  rows and direct lists from the permitted Event namespaces.
- Custom-resource streams check list and watch in each exact informer namespace.

### Revalidation

- Compare allowed and denied decisions against the exact scopes that built the
  generation, so restored grants are found too. A failed review stays unresolved until
  the authorizer answers. Before the first regular revalidation, retry only
  unanswered admissions with exponential backoff. A confirmed denial can also
  replace a pending domain and settle cluster readiness.
- Revalidation uses current decisions, including for cluster-wide grants. Review
  independent grants concurrently and stop on the first confirmed change.
  The cluster's checker enforces the warmup limit on actual API requests
  after deduplication, including each namespace checked for a single grant.
  Callers share one review for each grant. Each caller can stop waiting
  independently. When the last caller leaves, queued or active work is
  cancelled and its eventual result cannot update the cache.
- Every reflector needs a current permission before it restores cached rows.
- The revalidator never stops a subsystem that is still routed. `RefreshCoordinator`
  replaces it, and a failed replacement leaves the old generation serving. After an
  edited kubeconfig the old one is torn down instead, because the user has replaced what
  it uses.
- Background revalidation skips a busy cluster; it never cancels foreground work.
- An unchanged construction error is reported once per stage and generation. That never
  suppresses the rebuild attempts.
- `cluster:permissions:changed` clears that cluster's frontend snapshots and
  permission decisions and asks its recorded checks again. An edited kubeconfig sends it too, because its account can be
  another one. Never record an answer that was on its way when it arrived.
- Every window has its own permission store. App and panel windows attach theirs with
  `useActivePermissionCluster`, even before the cluster connects, or they hear of no
  change.

## UI Permission Rules

- `QueryPermissions` is the only backend query. Components use capability descriptors,
  never their own permission calls.
- A window can reuse a complete cluster permission batch for two minutes from
  its answer. Selecting a tab never extends that interval. An activation replay
  wakes permission consumers only if the window missed a lifecycle transition.
  A real recovery or account change requires new answers. Closing a cluster
  retires its scheduled checks and pending responses, even across an immediate
  reopen. These answers govern UI visibility only. The backend still checks
  each action.
- While auto-refresh is off, defer background permission checks until resume.
  Menus and object panels can still request the checks needed to show actions.
  A deferred check supplies no permission decision and cannot extend a grant.
- An SSRR cache lasts as long as the client that filled it, because a new client can
  belong to another account.
- The gateway reads its injected `PermissionFetchPolicy`. It never reads settings or
  takes a refresh or subsystem lock.
- A Helm release names no API resource. It is checked as its storage (core/v1 Secrets
  in the release namespace), and a mutation checks the storage verbs it writes. A
  release delete also accepts delete on ConfigMaps.
- `useCapabilities` queries named descriptors directly. The shared permission map answers
  unnamed descriptors. While auto-refresh is paused, a visible panel asks for its missing
  checks on demand through `queryPermissionChecks`, just as menus do. For background
  refresh, each check needs a static spec list and a consumer that queries that namespace
  with the list (`queryNamespacesPermissions`). The object panel queries its object's
  namespace. A node's panel also queries the debug-pod namespace, and the Pods tab queries
  each visible pod's.
  On a permission change, discard named answers for that cluster immediately.
  A kind-wide answer cannot stand in for a pending named check.
- Specs and diagnostics use `PERMISSION_FEATURES` keys, never labels. One cached
  permission can serve several features, so one feature's query must not hide a shared
  grant from another.
- Telemetry may carry group, version, resource, verb, and scope type, never the
  permission key, a namespace, or an object name.

## Object Actions

- The backend authors actions: the catalog in `backend/objectaction` and each kind's
  eligibility in its descriptor. Change the source and run `go generate ./backend`.
  Never add a frontend action matrix.
- `resolveObjectActionPolicy` projects them for menus and leaves out what is denied or
  unanswered. The object panel gates finalizer removal and debug containers itself.
- **One controller runs an object's menu actions:** `useObjectActionController`, for tables,
  the object map, and the object panel. It owns execution, permission gating, and the
  dialogs. `useNodeMaintenanceActions` adds cordon and drain, `useBatchObjectActions` runs a
  selection, and the Shell tab starts its own debug container and opens Copy Files itself.
  The panel supplies only lifecycle callbacks and the Node cordon and drain openers. Rejected
  for its menu: a panel-local action reducer, a prop per action through `DetailsTab`, and
  copies of the controller's dialogs.
- A window shares pending confirmations between its tables and panels. The mutation
  guard admits one request at a time for the same confirmed action, cluster and object.
  Every route to scale shares that guard, including Resume from 0 and each object in a batch.
  Only the panel that started the action blocks disposal. Scale
  identifies the target cluster. Setting replicas to zero by any input
  route requires the same confirmation as the Scale to 0 shortcut.
- `RunObjectAction` is the only execution path, and the generated catalog replaces none
  of its checks. An action that succeeds but leaves work undone says so in `warning`.
- **Tabs and dialogs:** Copy Files, Edit YAML, Open Logs, Open Events, and Open Shell
  have no backend action. They are absent, not disabled, while their permission is
  denied or unanswered.

  | Item | Permission |
  | --- | --- |
  | Copy Files, Open Shell | get **or** create on Pod `exec` (`PodExecPermissions`) |
  | Edit YAML | patch on the object, the check its save makes |
  | Open Logs | get on Pod `log`; none for a node |
  | Open Events | none |

  The panel's Shell tab is left out too. Its container Logs tab is left out only once
  denied, and shows while the check is unanswered. Inside an open tab a denied
  control stays visible and says why: the YAML tab's Edit button, Remove finalizer, and
  starting a debug container. A plain denial comes with no reason from Kubernetes, so each
  such control has its own message, and shows the cluster's reason instead when there is one.
  The backend's "no matching rule" is a note for diagnostics, never shown on a control
  (`capabilityState.ts`).

  Exec and log checks are namespace-level, so a role granting them only through
  `resourceNames` shows the tab but not the menu item. Open Shell never starts a
  session. The panel's own Actions menu has none of the four that open a tab.
- **Family actions** are declared by an add-on family (`FamilyActionDefinition`) and all
  run as `familyAction`, gated by patch on the object. Details and hydrated rows list
  what the live object offers; batch and Browse rows have no live object and offer none.
  The backend judges the object again and patches the exact version it judged
  (`common.PatchAtVersion`), so a concurrent change is never overwritten.
- **Family web links** open an add-on's own web UI. They write nothing, so no permission
  gates them and they never reach `RunObjectAction`. A link whose address cannot be
  built is left out, not disabled.
- **UID binding:** a target with a `uid` is held to that object, by the API server where
  it can. Any action that cannot enforce it, and every Helm release action, refuses the
  UID instead of acting on whatever now holds the name. `BindsUID` in the action catalog
  says which can. Rows send their own UID, and a panel sends the UID its details
  describe, because it stays open by name while its object is replaced. The frontend
  leaves the UID out of the other actions, which go by name. Drains:
  [target binding](../workflows/operation-lifecycle.md#drain-target-binding).
- A delete removes what the object owns, as `kubectl delete` does.
- A delete's own 404 proves nothing. "Already gone" needs `NotFound` with a `ref`, set
  only after a read of that exact object also finds nothing.
- **Deadline:** bounded actions share one deadline, `ObjectActionRequestTimeout`. It is
  longer than the API server's own limit, so the server normally answers first. After it
  the write may still have landed. A Helm release delete, trigger, rollback, finalizer
  removal, port forward, debug container, and the backend-only `drain` are outside it,
  and start-drain bounds only its checks. Callers never add their own timer: that would free them while
  the call still runs.
