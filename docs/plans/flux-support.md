# Flux support: status, managed resources, managed-by links, actions

Temporary plan (2026-12-11). Move any durable contract into its owning doc
before deleting this file.

Status: Phases 1–5 built 2026-12-11; their contracts are in
`docs/frontend/custom-resource-views.md`, `docs/architecture/catalog.md`,
`shared-resource-model.md`, `permissions.md` and `docs/frontend/navigation.md`.
Not yet tried on a live Flux cluster (see Validation).

## Goal

A team that runs Flux can see what Flux deploys and whether it is healthy,
open the objects it manages, see which Flux object manages any object, and ask
Flux to reconcile, suspend or resume, without the `flux` CLI. Changes still go
through Git ([IaC principle](#non-goals)).

## Target model

1. A **Flux** namespace view (namespace and All Namespaces, like Argo CD) lists
   the Flux kinds below in one table with the Kind filter.
2. Each kind has an Overview with its source, revision and status, from the
   same details snapshot as every family.
3. Kustomizations and HelmReleases list the objects Flux applied
   (`status.inventory`) as a Managed Resources section, each opening in the
   panel when this cluster's catalog confirms it.
4. Any object Flux applied shows a Managed By link to its Kustomization or
   HelmRelease.
5. Attention flags Flux objects that are not ready.
6. Flux kinds offer Reconcile, plus Suspend or Resume, as family actions.

Kinds (all namespaced):

| API group | Kinds |
| --- | --- |
| `kustomize.toolkit.fluxcd.io` | Kustomization |
| `helm.toolkit.fluxcd.io` | HelmRelease |
| `source.toolkit.fluxcd.io` | GitRepository, OCIRepository, HelmRepository, HelmChart, Bucket |

## Non-goals

- Creating or editing Flux objects or what they deploy: cluster changes go
  through IaC (John, 2026-12-11).
- Notification (Alert, Provider, Receiver), image automation (ImageRepository,
  ImagePolicy, ImageUpdateAutomation), `ExternalArtifact`, and Flux Operator
  kinds: they keep the generic custom-resource view.
- HelmRelease Force and Reset, and "reconcile with source": the `flux` CLI's
  extra request annotations; plain Reconcile covers the common case.
- Release or apply history lists: like Argo CD, only the latest result
  (John, 2026-12-11).
- Web links: Flux has no web UI of its own.
- Object-map support.
- Remote targets: a Kustomization or HelmRelease with `spec.kubeConfig`
  deploys to another cluster, so its inventory never links here and it never
  claims a local object. After a retarget the inventory stays the old target's
  until Flux applies the current spec (built after review; see
  custom-resource-views).

## Inventory (verified 2026-12-11)

- Families: `backend/resourcekind/family.go` classifies group and kind; Argo CD
  is the namespace-only precedent (`ClusterResourceFamily` excludes it in
  `frontend/src/core/navigation/resourceFamilies.ts`).
- Rows and details: `backend/resources/customresource` (`streamsummary.go`,
  `details.go`, `model.go` `PrimaryStatus`, `links.go`); compact summaries in
  `backend/kind/streamrows`; generated types via
  `backend/internal/genrefreshcontracts/registry.go`.
- Frontend: navigation (`viewRegistry.ts`, `resourceFamilies.ts`), tables
  (`NsViewCustom.tsx`, `namespaceResourceViews.ts`, `operatorColumns.tsx`,
  `gridTableViewRegistry.ts`), diagnostics (`diagnosticsPanelConfig.ts`), and
  Overview descriptors under `Details/Overview/descriptors/`.
- Managed resources: Argo CD's `EnrichManagedResources` with a catalog
  `FindObject` that requires `Confirmed` (`backend/object_detail_custom.go`);
  the frontend groups rows by kind in `ArgoCDSections.tsx`.
- Managed By: `backend/object_managed_by.go` returns a list of
  `snapshot.ObjectManagerLink`, Argo CD only today.
- Attention: declarative rules in
  `backend/refresh/snapshot/cluster_attention_policy.go`; reported statuses
  from `backend/objectcatalog/reported_health.go` and `collect.go`.
- Family actions: `objectaction.FamilyActionDefinition`, listed in
  `customresource.FamilyActions`, applied by `backend/object_family_actions.go`
  (UID and resourceVersion guarded, availability re-checked on the live
  object).
- Test clusters: `test/kind/workloads.sh` installs add-ons by flag
  (`--argocd` etc.), tested by `test/kind/scripts_test.go`.

### Flux facts (Flux v2.10.2 source)

- Conditions: `Ready`, `Reconciling`, `Stalled` (`fluxcd/pkg` `apis/meta/conditions.go`).
- Reconcile: set `reconcile.fluxcd.io/requestedAt` to a new value; the
  controller records it in `status.lastHandledReconcileAt`
  (`apis/meta/annotations.go`, `meta.ReconcileRequestStatus` inlined in each
  status). The CLI refuses a suspended object and skips static ones: a
  HelmRepository with `spec.type: oci` has no reconciler
  (`cmd/flux/reconcile.go`, `reconcile_source_helm.go`).
- Suspend and resume: a merge patch of `spec.suspend` (`cmd/flux/suspend*.go`,
  `resume*.go`).
- Owner labels on applied objects: `kustomize.toolkit.fluxcd.io/name` and
  `/namespace` (kustomize-controller `ssa.Owner` with the API group,
  `fluxcd/pkg/ssa` `SetOwnerLabels`); `helm.toolkit.fluxcd.io/name` and
  `/namespace` (helm-controller `internal/postrender` origin labels).
- Inventory: `status.inventory.entries[]` with `id`
  `<namespace>_<name>_<group>_<kind>` and `v`; RBAC names encode `:` as `__`
  (cli-utils `ParseObjMetadata`). Kustomization has it; HelmRelease has it in
  helm-controller v1.7 (`api/v2/helmrelease_types.go`); older releases report
  none.
- Revisions: Kustomization `status.lastAppliedRevision` /
  `lastAttemptedRevision`; HelmRelease `status.history[0]` (chart, version,
  app version, status, revision, deployed times) and
  `lastAttemptedRevision`; sources `status.artifact.revision` and
  `lastUpdateTime`.

## Phases

### Phase 1 — Flux on the kind test clusters

- `workloads.sh install <env> --flux` applies Flux's release
  `install.yaml` (Flux's documented dev install), waits for its CRDs and
  controllers, then applies samples: a GitRepository, OCIRepository and
  HelmRepository for podinfo; a working Kustomization and HelmRelease into
  `flux-demo`; a Kustomization with a missing path (not ready); and a
  suspended Kustomization.
- `uninstall` deletes the samples while the controllers still run (Flux
  finalizers), then `install.yaml`, then `flux-demo`. Absent Flux is not an
  error.
- Tests in `scripts_test.go`: opt-in and scoped, uninstall order, failure
  aborts, invalid flags. Document in `docs/workflows/kind-clusters.md`.

### Phase 2 — Family, tables and Overviews

- Classify the kinds in `family.go` (`FluxFamily = "flux"`), regenerate
  contracts, and add the namespace view, persistence key and diagnostics.
- `backend/resources/flux`: facts per kind, `PrimaryStatus` from `Ready`
  (`crdfacts.Readiness`), and a compact `FluxSummary`.
- Table columns: Kind, Name, Status, Reconcile (Active / Suspended chips),
  Revision, Source, Interval, Age.
- Overviews: Kustomization (source link, path, target namespace, interval,
  prune, depends-on links, applied and attempted revision), HelmRelease (chart,
  version, source link, release name, target namespace, interval, latest
  release), sources (URL, ref, interval, artifact revision and update time).
  A source reference never resolves across namespaces by guessing: it uses the
  referenced namespace or the object's own.

### Phase 3 — Managed resources and Managed By

- Kustomization and HelmRelease Details get a Managed Resources section from
  `status.inventory`, grouped by kind with the Argo CD section's grouping
  (shared, not copied). A row opens only when the catalog confirms the object
  and the inventory is this cluster's (`flux.appliedHere`: no
  `spec.kubeConfig`, not suspended or Stalled, current spec applied).
- Managed By adds the Flux owner from the labels; it links only when the
  catalog holds exactly one such object, its inventory is this cluster's
  (`flux.appliedHere`), and that inventory includes this object (independent
  evidence, as for Argo CD).

### Phase 4 — Attention

- `Ready=False` (not progressing) on any Flux kind: error, finding
  "Not ready".
- Suspended: info, finding "Suspended" (Flux records no time, so no grace).

### Phase 5 — Reconcile, Suspend, Resume

- Shared mechanism: a family action may declare `Offered`, so an object lists
  only the action that applies (Suspend or Resume); the backend refuses an
  action the live object no longer offers.
- Reconcile on every Flux kind; unavailable while suspended, for static OCI
  HelmRepositories, and while a request is pending (`requestedAt` differs from
  `lastHandledReconcileAt`).

## Open questions

- None blocking. Choices made without a decision from John: the kind list, the
  Reconcile column name, info-level Suspended attention.

## Validation

- Focused Go and Vitest tests per phase (red first), coverage and complexity
  on changed code, `qc:prerelease`.
- Live check on a kind cluster with `--flux` in the native app (John to
  approve starting the clusters).
