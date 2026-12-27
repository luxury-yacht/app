# Permissions Contract

Permissions gate refresh domains, UI actions, and backend mutations through
three separate evaluators; they share identity rules but differ in cache shape,
failure behavior, and diagnostics.

| Evaluator | Purpose |
| --- | --- |
| Refresh-domain permissions | Whether backend domains can list/watch/build data |
| UI permission/capability reads | Gate visible actions, controls, and diagnostics |
| Backend mutation checks | Final write/operation authorization |

## Agent Contract

- Concrete-object checks carry full object identity plus verb and, when
  applicable, subresource.
- Backend mutation checks stay the final authority before changing cluster
  state; backend write/action paths check before mutating.
- Never authorize cluster-scoped resources from namespace-only SSRR data when
  that can produce false positives.
- Permission-denied state is data: surface it, keep denied domains visible in
  diagnostics aligned with user-visible state, and never present missing data as
  an empty success.
- Changes that keep descriptor catalogs, action matrices, and backend checks
  aligned need parity tests; cover allowed, denied, and resolution-error cases.

## Refresh Permission Rules

- Runtime policies: `backend/refresh/domainpermissions`. Startup registration
  gates and permission-denied placeholders: `backend/refresh/system`
  (`registrations.go`, `permission_gate.go`) and `backend/refresh/snapshot`.
  Checker: `backend/refresh/permissions`. Scope matching:
  [namespace scope](namespace-scope.md#the-source-scope-rule).
- Single-resource domains are all-or-nothing. Multi-resource domains degrade to
  partial data when showing permitted resources is useful; partial builders
  guard nil or missing listers.
- A resource a domain reads but does not require, such as the pods behind
  Nodes' pod counts, is an `Optional` runtime resource. Each read checks it and
  records the result in the domain's allowed resources, so the builder can
  report it as missing; it never denies the domain or joins its feed
  readiness. A builder must not check a resource its policy omits: an
  unevaluated resource reads as denied.
- `namespaces` is deliberately fail-fast with no degraded fallback: the sidebar
  shows an explicit permission message, and a permission-denied build still
  fires the cluster-Ready transition.
- Resource-stream permissions (`backend/refresh/resourcestream/projection_descriptors.go`,
  primary/related resources per descriptor) match the snapshot runtime
  permission contract.
- Discovery-backed custom-resource streams check list and watch at each exact
  informer namespace; denied namespaces start no informer while permitted ones
  keep providing partial change signals.
- Frontend handling of typed denials (stamp, settle, stream block, latch
  release): [fail-fast contract](namespace-scope.md#fail-fast-contract-for-denied-domains).

### Revalidation

- Revalidation compares both allowed and denied decisions against the exact
  scopes used to build the generation. Denied decisions share the normal cache
  so restored grants are detected. A failed admission review stays unresolved
  until a successful review triggers reconstruction. A `ModeAny` domain can
  register and serve independently allowed sources in the meantime.
- The CustomResourceDefinition reflector records admission in the same
  cluster-wide LIST and WATCH grants as preflight. If preflight times out,
  revalidation can still recover a CRD reflector skipped at startup when
  access is restored. Best Practices and Identities track exact LIST and WATCH
  grants per scoped partition. Their cluster-wide sources require a current
  LIST decision, including when a review times out after a cached grant expires.
  Service account Permissions uses the Identities decision for bindings.
  Domain grants drive revalidation for other built-in kinds.
  Every reflector checks its own partition and requires current permission
  before restoring cached rows. Discovery-backed custom sources recheck admission
  during catalog reconciliation.
- Revocation and restoration, and [a change in the Gateway API kinds the cluster
  serves](data-layer.md), delegate replacement to `RefreshCoordinator`; the
  revalidator never stops a still-routed subsystem. A failed replacement leaves
  the old generation serving and revalidating.
- Background revalidation skips a busy cluster instead of canceling its
  foreground operation; client reconstruction receives the operation
  cancellation context.
- An unchanged construction error is logged and captured once per failing stage
  per generation; recovery rearms that stage, and a changed error reports
  immediately. Report suppression never suppresses rebuild attempts.
- After successful publication, `cluster:permissions:changed` clears only that
  cluster's frontend denial and stream latches, and its recorded permission checks are
  asked again (`permissionStore.ts`); it does not change namespace-scope revisions. An
  edited kubeconfig sends it too, because its account can be another one. Checks of
  single actions are only forgotten, and the open menu or toolbar asks again. An
  answer still on its way, or its failure, can be about the old account, so it is
  never recorded: a newer answer can be there already.
- Every window has its own permission store. The app window and each panel window
  attach it to their cluster with `useActivePermissionCluster`, also before the cluster
  has connected; without that a window hears of none of these changes.
- A cluster that is not active answers a check with an error, which is never recorded
  as a denial. The check is asked again once the cluster is ready.

## UI Permission Rules

- `QueryPermissions` is the backend query surface. UI action permissions use
  frontend capability descriptors plus `QueryPermissions`; no ad hoc
  per-component permission calls.
- `ResourceGateway` (`backend/resource_gateway_permissions.go`,
  `backend/response_cache_permissions.go`) owns UI permission evaluation, its
  cluster-scoped SSRR caches, and permission-aware validation of cached
  responses. An SSRR cache lasts as long as the client that filled it (`clusterRules`):
  a new client can belong to another account. The gateway reads the injected
  `PermissionFetchPolicy` and never reads settings or acquires a refresh/subsystem
  lock.
- `PermissionFetchPolicy` (`backend/runtime_setting_policies.go`) owns
  process-wide SSRR fan-out concurrency: backend default at start, then one-way
  pushes from successful preference load, startup fallback, update, and import.
  Permission code never reaches back into `PreferencesService`.
- Permission and mutation checks resolve exact GVK/GVR through the object
  catalog in the request's cluster-scoped dependencies (injected
  `ResourceResolver`); never guess `resource` from kind. Refresh permission
  state is not a shortcut for request-time mutation checks.
- The synthetic Helm release identity (`helm.sh/v3 HelmRelease`) names no API
  resource. `QueryPermissions` evaluates it as the release's storage
  (`helm.StorageGVK`, core/v1 Secrets) in the release namespace, without the
  release name, and reports the result under the release identity. Helm
  mutations check the storage verbs they write (rollback: create and update).
- Capability query types and rule matching: `backend/capabilities`. Frontend
  permission store, specs, hooks, and feature labels:
  `frontend/src/core/capabilities`. Specs and diagnostics filters use stable
  `PERMISSION_FEATURES` keys, never display labels.
- `useCapabilities` sends only descriptors with a `name` to `QueryPermissions`.
  A descriptor without one resolves from the namespace permission store, so its
  kind/verb/subresource must appear in a static spec list and its consumer must
  query that namespace with that list (`queryNamespacesPermissions(...,
  { specLists })`); otherwise it stays unresolved and its control stays hidden.
  The panel queries only the object's own namespace; checks in any other
  namespace (node-scoped pods, the node shell's debug pod namespace) query it
  themselves.
- Permission caches and diagnostics stay cluster-scoped. A cached permission
  may serve several features. Diagnostics matches static permission-spec
  membership at the same scope as well as the last query's feature, so one
  feature's query cannot hide a shared grant from another. The
  row takes the matching view feature's label without changing the cached
  query's provenance; unfiltered views keep the cached feature.
- Telemetry-bound capability summaries and breadcrumbs may include structural
  group/version, resource, verb, and scope type, never the caller-supplied
  permission key, raw namespace, or object name; timing metrics aggregate by
  scope type.

## Object Actions

- Action IDs, labels, backend action names, payload requirements, permission
  templates, and kind eligibility are backend-authored: catalog in
  `backend/objectaction`, per-kind eligibility from
  `backend/kind/kindspec.Descriptor` aggregated through `backend/kind/kindregistry`.
  `go generate ./backend` writes the action vocabulary to
  `frontend/src/shared/actions/objectActions.generated.ts` and per-kind
  eligibility to the kind facets table
  (`frontend/src/shared/kinds/kindFacets.generated.ts`,
  [resource-kind-registry.md](resource-kind-registry.md)). Change the source and
  regenerate; never add a frontend action matrix.
- `frontend/src/shared/actions/objectActionPolicy.ts`
  (`resolveObjectActionPolicy`) projects the generated data for contract,
  policy, and port-forward helpers. Every UI-visible mutating action appears
  there, including derived ids that reuse one backend mutation (fixed-replica
  scale variants), and exposes denied/pending reasons.
- `RunObjectAction` is the execution chokepoint. The generated manifest
  coordinates presentation and request shape; it replaces no evaluator. An
  action that succeeds but leaves work undone says so in its response's
  `warning`, which the action controller shows as an advisory notice that
  stays until dismissed. Producer: a Helm release delete, with the objects
  Helm left in the cluster (kept by resource policy, no longer owned by the
  release, or unreadable to the user); Helm removes the release's history
  either way. A delete that fails after Helm deleted the objects, such as on
  a failed post-delete hook, lists them in its error message instead.
- Family actions are the object actions an add-on family declares
  (`objectaction.FamilyActionDefinition`: ID, label, kinds, availability over
  the live object, and a JSON merge patch), aggregated in
  `customresource.FamilyActions`. They all run as one catalog action,
  `familyAction`, carrying `familyActionId`; the generator emits their labels
  (`FAMILY_ACTION_DEFINITIONS`). Custom-resource details and hydrated
  custom-resource table rows report each declared action with the reason it is
  unavailable, if any, judged on the live object they were built from. The
  object panel's Actions menu and those tables' row menus offer them, labeled
  from the vocabulary and shown disabled with that reason; batch and Browse
  rows (which carry no live object) do not. The gate is patch on the object
  itself, the same answer Edit YAML uses. An action may apply only in some
  states (`Offered`; Flux offers Suspend or Resume, never both, and neither
  for an OCI HelmRepository): details and
  rows list only offered actions. The backend refuses an ID not
  declared for the target's family and kind (`BadRequest`), then checks patch,
  reads the object, and refuses a replaced object or an action it no longer
  offers (`Conflict`) before sending the patch. The patch carries the UID and
  the `resourceVersion` it was judged on (`common.PatchAtVersion`), so a
  concurrent change is never overwritten: when the API server refuses it as
  stale, the backend reads and judges the object again, up to five attempts
  (Argo CD rewrites Application status constantly). The menu sends the UID of
  the object its details or row describe.
- Family web links are pages of an add-on's own web UI
  (`objectaction.FamilyWebLinkDefinition`, listed in
  `customresource.FamilyWebLinks`; the generator emits their labels as
  `FAMILY_WEB_LINK_DEFINITIONS`). The family's per-request resolver builds each
  address from what the cluster holds (Argo CD: `url` in `argocd-cm`), and
  custom-resource details and hydrated rows report a link only when its address
  can be built. Unlike a family action, an unreadable or unset address is not
  shown disabled: the link is left out. The same menus offer them at the end of
  the navigation section. Opening one writes nothing, so no permission gates it
  and it never reaches `RunObjectAction`.
- Copy Files, Edit YAML, Open Logs, and Open Shell are the permission-gated
  actions with no backend action. Copy Files opens a dialog whose own commands check access
  ([file-copy.md](../workflows/file-copy.md)), so it never goes through
  `RunObjectAction` and is not a batch action. Its menu gate is the catalog's
  `PodExecPermissions` (generated as `POD_EXEC_PERMISSIONS`): get and create on
  core/v1 Pod `exec` in the pod's namespace, where either one is enough, the
  same rule as the backend's exec check and the Shell tab. The item is absent,
  not disabled, while that is denied or unanswered. The gate is
  namespace-level like Port Forward's, so a role granting exec only through
  `resourceNames` shows the Shell tab without the menu item.
- Open Shell opens a pod's panel on its Shell tab and never starts a session;
  the user connects from the tab. Table and object-map menus offer it above
  Port Forward for kinds whose `panel.shell` facet is `exec` (pods); the
  panel's own Actions menu does not. It shares Copy Files' `PodExecPermissions`
  gate and is absent while that is denied or unanswered. A fresh panel asked for
  the Shell view keeps it while its own exec check is pending
  (`shellPending`) and falls back to Details only once that check denies it.
- Edit YAML opens the object's panel on its YAML tab in edit mode
  ([YAML editing](yaml-editing.md#opening-in-edit-mode)). Its catalog
  permission is patch on the object itself, the check the YAML save makes;
  `buildEditYamlPermissionDescriptor` builds it for both the menu item and the
  YAML tab's Edit button. Table and object-map menus offer it after Open Events
  for kinds whose panel has a YAML tab (`offersYamlTab`: every kind except core
  Event and the Helm release), absent while patch is denied or unanswered; the
  panel's own Actions menu does not.
- Open Logs and Open Events open the object's panel on that tab. Table and
  object-map menus list Open Details, Open Map, Open Logs, Open Events, and Edit
  YAML, in that order, before Diff; the panel's own Actions menu has neither
  item. Open Events follows the Events tab (`offersEventsTab`: every kind except
  core Event and the Helm release) and needs no grant. Open Logs follows the
  kind's `panel.logs` facet: a node's needs no grant; container logs need the
  catalog's get on core/v1 Pod `log`, which
  `buildViewLogsPermissionDescriptor` builds for both the menu item and the
  Logs tab (the pod's own, or any pod in the namespace for owned pods). The item
  is absent while that is denied or unanswered. The menu's check is
  namespace-level, so a role granting a pod's logs only through `resourceNames`
  shows the Logs tab without the menu item.
- A target may carry the object's `uid`. The action is then held to that object.
  For a delete, patch, or scale the API server does the refusing: the delete
  sends the UID as a precondition (`common.UserDeleteOptions`), the patch sets
  `metadata.uid` (`common.PatchForUID`), and the scale update carries it on
  the Scale (`kindspec.ScaleObject`). A drain compares the node's UID itself;
  its node and pod binding is owned by
  [operation-lifecycle.md](../workflows/operation-lifecycle.md#drain-target-binding).
  Delete, force-delete, restart, scale, suspend, cordon, uncordon, drain,
  start-drain, and family actions bind it (`objectActionsBoundToUID` in
  `backend/object_actions.go`), and a listed action must bind it for every
  target it accepts. Any other action, and any action on a Helm release,
  refuses a UID with `BadRequest` rather than act on whatever now holds the
  name. Without a UID an action goes by name, as single-object actions do.
  Batch select sends one with every write.
- A delete removes what the object owns (background propagation, as
  `kubectl delete` does), so a Job or ReplicationController takes its Pods with
  it.
- A delete's 404 names the object in the error's `ref` only after a read of that
  exact object also finds nothing (`errorstatus.ConfirmsObjectAbsent`). The
  delete's own 404 proves nothing: an admission webhook can answer with any
  status, and an API version no longer served answers 404 to everything. A
  caller that counts "already gone" as done requires `NotFound` with a `ref`.
- Delete, force-delete, restart, scale, suspend, cordon, uncordon, start-drain,
  and family actions run under one deadline, `config.ObjectActionRequestTimeout`
  (70 seconds, `boundedObjectAction`). It is longer than the API server's
  default 60-second request limit, so a write the server gives up on normally
  gets the server's answer first. The deadline covers the whole action: the
  permission check and any reads before the write share it instead of failing
  the action sooner, and take from the time left for the write. An error that
  carries `context.DeadlineExceeded` returns as `DeadlineExceeded`
  (`errorstatus.NoAnswerInTime`): the cluster stopped answering, and the write
  may still have landed. Start-drain bounds only its checks; the drain it
  starts runs under the app's context. A Helm release delete is outside the
  deadline: its permission check keeps the shorter permission-check timeout,
  and Helm's uninstall takes no context. Callers wait for the call and never
  add their own timer, which would free the caller while the call still runs.
