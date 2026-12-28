# Shared Resource Model Contract

The backend shared resource model owns Kubernetes object identity, primary status, durable
facts, and relationship links. Frontend code shows projected DTO fields and never
reinterprets what they mean.

## Rules

- Start from Kubernetes API semantics, not from current display strings.
- Never guess `apiVersion`, group, plural resource, or scope from `kind`. Use typed
  sources, discovery, owner references, involved objects, HPA targets, Helm manifests, or
  the catalog.
- Keep facts typed until the final formatting boundary. No generic fact buckets and no
  empty slots for later.
- Raw YAML, Secret data, logs, manifests, and shell output stay in workflow and detail
  DTOs, never in shared facts.
- Details cells in multi-kind tables are `resourcemodel.DetailSegment` lists, built by
  each kind from typed facts, never a formatted sentence.
- Project a family's status and links into every surface that shows it (snapshot and
  stream rows, details, object map, panel overview), then remove the duplicate
  interpretation. Parity tests cover the projections and link navigation.
- Settings, auth, app logs, diagnostics, port-forward sessions, shell output, and drain
  history stay out of the model unless they show Kubernetes resource semantics.

## Identity

- A canonical ref is `clusterId`, `group`, `version`, and `kind`, plus `namespace` when
  namespaced and `name` when concrete.
- The plural `resource` comes only from discovery, typed code, or the catalog. Table rows
  require it, because their producers know the GVR.
- Every concrete row carries its identity in a backend-owned `ref`, and never repeats it
  as flat fields. Keys, filters, columns, navigation, permissions, and actions read `ref`.
  Never add a row-local GVK mapper. A flat field that looks like identity is allowed only
  with another meaning, such as an Event's involved-object kind.
- `ClusterMeta` is payload metadata, once per scope. Rows never embed it.
- An Event's `ref` is the Event, and `involvedObject` is what it describes. Never
  substitute one for the other.
- Helm rows use the synthetic release identity (`helm.sh/v3`, `HelmRelease`).
- The [Identities view](cluster-identities.md) holds observed subjects, not objects. User
  and Group keys keep exact authentication names and carry no invented GVK.

The canonical row inventory is code: `backend/internal/genrefreshcontracts/canonical_rows.go`
lists the row types, and `canonical-resource-row-wire.json` holds one entry per family from
the production projectors. Add an entry for each new family. Never hand-build a JSON field
to satisfy a frontend test.

### Frontend reference types

Carry the narrowest type the boundary allows:

- `KubernetesObjectReference` (`types/view-state.ts`): loose, for raw payloads and mixed
  inputs. It must not pass a validation boundary.
- `ResolvedObjectReference` (`shared/utils/objectIdentity.ts`): group, version, kind, and
  name are known.
- `ClusterObjectReference` (same module): `clusterId` too. `ObjectPanelRef` is an alias.
  Never widen panel-internal types back to the nullable shape.

`assertObjectRefHasRequiredIdentity`, called in `useObjectPanel.openWithObject`, is the
runtime check for opening a panel from a loose reference. Restored and transferred panels
validate through `buildObjectPanelRef`. The boundaries before it (`useNavigateToView`,
`useObjectLink`, `ObjectPanelLink`, `useObjectActionController` inputs,
`buildGridTableFocusRequest`) accept the loose type on purpose, because they collect many
producers. Do not spread the conversion into the producers. It keeps the original object,
so optional fields may still be `null`; the builders normalize them.

`fallbackClusterId` is a producer's explicit choice in a cluster-scoped view. Never bake a
selected-cluster default into a shared helper.

## Status

- Backend model code computes status once and projects `status` (label), `statusState` (raw
  state for diagnostics), `statusPresentation` (style token), and optional `statusReason`.
  The frontend only maps the token to CSS.
- A missing `statusPresentation` shows as `unknown`, so incomplete projection is visible.
  `statusState` is never a styling fallback.
- Deletion takes precedence over reason-derived labels and keeps the source state.
- Namespace is the exception for finalizers: `spec.finalizers` count too
  (`ResourceLifecycle.FinalizerBlocked`).

### Managed By

`managedBy` in the object-details envelope lists what deploys an object: the Argo CD
Application in its tracking ID, and the Flux Kustomization or HelmRelease in its owner
labels (`backend/object_managed_by.go`).

- A name alone never proves it, because a same-named manager elsewhere writes the same
  mark. It links only when the catalog holds exactly one match, and reading that object
  shows its own list for this cluster includes this object (`argocd.Resolver.Credits`,
  `flux.Credits`). Otherwise it stays plain text.
- `app.kubernetes.io/instance` is never read.
- An Application links only when the installation IDs match exactly, which is stricter
  than Argo CD.
- Every writer of the cached header uses `objectDetailProvider.headerMetadata`, so it is
  never cached without `managedBy`.
- The lookups share one deadline (`config.ObjectDetailsOptionalReadsTimeout`), because the
  Details tab waits for them.

### Finalizer removal

- It is offered only for objects being deleted, and removes only the chosen finalizer.
- Metadata finalizers use a JSON Patch with a `test` operation, so a concurrent change is
  not overwritten. This needs `patch` on the object.
- Namespace `spec.finalizers` use the `/finalize` subresource. This needs
  `update namespaces/finalize`.
- Within five minutes of the deletion timestamp, the confirmation says to give the
  controller more time.

## Links

- Relationships are `resourcemodel.ResourceLink`. An openable link has a complete `ref`,
  and a display-only link has `display`. Never both.
- Use the constructors in `backend/resourcemodel`. The helpers in
  `backend/resources/types` do not infer `resource` from `kind`, on purpose.
- Only a source with complete identity makes a link openable. External, stale, deleted, or
  partial references stay display-only unless the catalog resolves them safely.

## Ownership

- Per-kind model, facts, details, and DTOs: `backend/resources/<kind>`, registered once in
  `backend/kind/kindregistry` ([resource-kind-registry.md](resource-kind-registry.md))
- Shared primitives and the relationship index: `backend/resourcemodel`; DTO field types:
  `backend/resources/types`
- Table and object-map projections: `backend/refresh/snapshot`
- Existence and catalog identity: `backend/objectcatalog` ([catalog.md](catalog.md))
- Frontend status and links: `backendStatusPresentation.ts` and `resourceLinkIdentity.ts`
  in `frontend/src/shared/utils`
