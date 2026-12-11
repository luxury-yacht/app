# Argo CD support: managed resources, actions, managed-by links, history

Temporary plan (2026-12-10). Move any durable contract into its owning doc
before deleting this file.

## Goal

When Attention says an Argo CD Application is out of sync or degraded, the user
can see which objects cause it, open them, refresh the Application, and open it
in Argo CD's own UI to sync it.

## Target model

1. An Application's Details tab lists the resources Argo CD manages, with Argo's
   per-resource sync and health, problems first, each an openable link when its
   identity resolves in this cluster.
2. Add-on families can declare object actions in the backend, through the same
   catalog, permission, generation, and `RunObjectAction` path as built-in
   actions. Argo CD declares Refresh and Hard Refresh.
3. Any object Argo CD tracks by annotation shows a "Managed by" link to its
   Application.
4. An Application's Details tab shows its last sync.
5. An Application offers "Open in Argo CD", which opens it in Argo's web UI.

## Non-goals

- Argo's diff (what a sync would change). It needs manifests rendered by Argo's
  repo server, which are not on the Application, so it would require Argo API
  credentials.
- Sync, Rollback, Terminate, and ApplicationSet refresh (see "Sync dropped"
  below). Argo's UI does these; "Open in Argo CD" takes the user there.
- Calling Argo CD's API server. Every read and write goes through the Kubernetes
  API of the cluster the user is viewing.
- Mapping a remote destination server to a kubeconfig context (see open
  questions). Remote-destination links stay display-only.
- Per-resource object-map edges from an Application. The object map shows
  faithful Kubernetes links only; deciding whether Argo's recorded resource list
  qualifies is a separate decision.

## Inventory (verified 2026-12-10)

- Argo CD is a discovery-backed family: `argoproj.io` kinds Application,
  ApplicationSet, AppProject (`backend/resourcekind/family.go:23-24`).
- Application facts carry spec, sync, health, operation, revisions, the parent
  ApplicationSet link, and only a count of `status.resources`
  (`backend/resources/argocd/facts.go:150-168`); the Overview shows that count
  (`frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/ArgoCDSections.tsx:275`).
- Custom-resource details are built in `customresource.BuildDetails` and their
  versionless links resolved through the catalog
  (`backend/object_detail_custom.go:47-50`,
  `backend/resources/customresource/links.go:7`).
- The catalog resolver skips core-group references (`display.Group == ""`,
  `backend/objectcatalog/related_links.go:17`), so it cannot resolve Services or
  ConfigMaps. The Helm manifest link builder resolves any GVK through the
  cluster's `common.ResourceResolver` and drops the namespace for
  cluster-scoped kinds; unresolved kinds stay display-only unless the manifest
  wrote the namespace (`backend/resourcemodel/helm.go`). The resolver is on the
  gateway deps (`backend/resource_gateway_permissions.go:45`).
- Helm release details already render a managed-resources list and a history
  section (`frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/descriptors/helm.tsx:23-74`).
- Link rule: openable links carry complete identity; partial or unresolved
  references stay display-only
  (`docs/architecture/shared-resource-model.md:150-159`).
- Every object's Details tab renders the shared `FinalizersSection`
  (`frontend/src/modules/object-panel/components/ObjectPanel/Details/DetailsTab.tsx:101`); no "managed by" surface exists.
- Argo Attention rules: out of sync, degraded, missing, sync failed
  (`backend/refresh/snapshot/cluster_attention_policy.go:86-110`).
- Object actions are backend-authored with per-kind eligibility from
  `kindspec.Descriptor`; custom resources have no descriptor
  (`docs/architecture/permissions.md:126-146`,
  `frontend/src/shared/actions/objectActionPolicy.ts:200`).

### Argo CD facts (checked against its docs and CRD)

- `status.resources[]` entries: `group`, `version`, `kind`, `namespace`, `name`,
  `status` (sync), `health.{status,message,lastTransitionTime}`, `hook`,
  `requiresPruning`, `requiresDeletionConfirmation`, `syncWave`
  (argo-cd `manifests/crds/application-crd.yaml`, ResourceStatus).
- `status.resourceHealthSource` is empty (health inline) or `appTree`, in which
  case per-resource health is not on the Application (same CRD). `appTree` is
  the default from Argo CD 3.0; `controller.resource.health.persist: "true"` in
  `argocd-cmd-params-cm` restores inline health (Argo docs, 2.14 to 3.0
  upgrade guide). So on default 3.x installs Managed Resources shows sync only.
- `status.history[]`: `id`, `revision`/`revisions`, `deployedAt`,
  `deployStartedAt`, `initiatedBy`, `source`/`sources` (same CRD).
- Refresh: annotation `argocd.argoproj.io/refresh` = `normal` or `hard`; the
  controller removes it after refreshing (Argo docs, annotations and labels).
- Argo CD's web address: `data.url` of the `argocd-cm` ConfigMap in Argo's
  namespace, http or https only (Argo CD v3.6.6 `util/settings/settings.go`,
  `settingURLKey`, `ValidateExternalURL`). Argo's UI links an Application as
  `applications/<namespace>/<name>` (`ui/src/app/applications/components/utils.tsx`,
  `getAppUrl`), a route it serves beside `applications/<name>`
  (`applications-container.tsx`).
- Tracking: the `argocd.argoproj.io/tracking-id` annotation, example value
  `my-app:apps/Deployment:default/my-deployment`; label tracking uses
  `app.kubernetes.io/instance`. Docs disagree on the default method (resource
  tracking page: annotation; apps-in-any-namespace page: label).

## Phases

### Phase 1 — Managed resources (read only)

Done 2026-12-10. Contract now lives in `docs/frontend/custom-resource-views.md`
(Argo CD) and `docs/architecture/catalog.md` (Argo CD family bullet).

- [x] Generalize the Helm manifest link builder into a neutral
      GVK-plus-name resolver used by both Helm and Argo CD
      (`resourcemodel.ResolveResourceIdentity`). Helm keeps its own
      explicit-namespace fallback for unserved kinds in its wrapper; Argo CD
      has none, per the link rule. Helm tests unchanged and green.
- [x] Project `status.resources` into Application facts: link, sync status,
      health status and message, `requiresPruning`, hook flag. Count kept.
      Details only (`DestinationResolver.EnrichManagedResources`), so table
      rows do not rebuild the list on every update.
- [x] Resolve links only when the destination is the cluster being viewed
      (the in-cluster server, the API address the app connects to, or a
      name Argo CD resolves to either). Any other or uncertain destination
      emits display-only links.
- [x] When `resourceHealthSource` is `appTree`, rows show no health. The note
      that explained this was removed 2026-12-11 (John).
- [x] Overview: a Managed Resources section after Sync Policy, in the
      backend's problems-first order, grouped by kind with status chips first
      (picked from Storybook variants for narrow panels).
- [x] Tests: resolved links for core and custom kinds, cluster-scoped kinds
      without a namespace, display-only for unresolved kinds and remote
      destinations, problem-first ordering, gateway wiring.

### Phase 2 — Family actions (shared mechanism)

**Decided 2026-12-10 (John):** families may declare actions. This reverses the
"no operator-specific actions" part of `docs/frontend/custom-resource-views.md:30-31`;
graph topology stays out. Update that doc when this phase lands, not before,
so it keeps matching the code.

Why the existing action pattern cannot carry this:

- Action eligibility is a closed set of booleans in `kindspec.Descriptor`
  (`backend/kind/kindspec/descriptor.go:72-81`), aggregated from
  `kindregistry.All`, which lists built-in kinds only. Family CRDs must never
  enter that registry (`docs/architecture/catalog.md:319-320`).
- The frontend menu is a fixed list of builders and policy fields
  (`frontend/src/shared/actions/objectActionPolicy.ts:421-439`), and the backend
  dispatches through a fixed handler map (`backend/object_actions.go:65-80`).
- Adding Refresh, Hard Refresh and Sync the built-in way means, per action, a
  catalog row, a facets boolean, a policy field, a menu builder, controller
  confirm state and a handler, repeated later for Flux, External Secrets and
  Argo Workflows, plus a family-to-action table on the frontend, which
  `docs/architecture/permissions.md:136-137` forbids.

So add one data-driven slot, used only by families:

- [x] Backend declarations: each family package declares its actions (ID,
      label, kinds, an availability check over the live object that returns a
      disabled reason, and a merge-patch builder).
      A registry package above the family packages aggregates them;
      `backend/resourcekind/family.go` stays a dependency-free leaf.
- [x] Catalog: one generic action (backend action `familyAction`, payload field
      `familyActionId`) with `sourcePermission(..., "patch")`, so the check
      targets the object's own discovered GVK and never pins a version
      (`backend/objectaction/catalog.go:88-90`, `family.go:31-32`). It is the
      same patch-on-object check Edit YAML uses (`catalog.go:126`), so the
      panel needs no new permission query.
- [x] Generator: `genobjectactions` emits the family action vocabulary (ID,
      label) so labels never live in a frontend table.
- [x] Handler: one entry in `objectActionHandlers`, bounded by the existing
      deadline and listed in `objectActionsBoundToUID`. It checks the
      declaration matches the target's family and kind, runs
      `requireResourcePermission` with verb `patch`
      (`backend/resource_permission.go:26`), reads the live object, re-runs the
      availability check (the backend stays the final authority), and applies
      the merge patch.
- [x] UID binding: generalize `SpecPatchForUID`
      (`backend/resources/common/uid_guard.go:34-44`), which takes only a spec,
      into a helper that also carries metadata such as annotations without
      dropping the UID precondition.
- [x] Availability: custom-resource details carry the available family actions
      for this object (`id`, `disabledReason`), so the frontend renders them
      with no per-family logic.
- [x] Frontend: one iterable family-actions section in the policy and the
      Actions menu, running through `RunObjectAction` with `familyActionId` and
      the object's UID.
- [x] Scope: the object panel's Actions menu and custom-resource table row
      menus (hydrated rows carry availability). Batch and Browse rows, which
      carry no live object, come later if wanted.
- [x] Docs: update the object-actions section of `permissions.md`, the rule in
      `custom-resource-views.md`, and the adding-a-family steps in `catalog.md`.
- [x] Tests: the handler refuses a declaration for another family or kind,
      refuses without `patch` (typed denial), refuses when availability fails
      at run time, refuses a UID mismatch; the generated catalog stays current;
      the panel shows an available action, shows a disabled one with its
      reason, and sends the ID and UID; denied patch shows none.

### Phase 3 — Argo CD Refresh and Hard Refresh

- [x] Refresh and Hard Refresh (Application): merge-patch
      `metadata.annotations["argocd.argoproj.io/refresh"]` to `normal` or
      `hard`. No confirmation. Disabled with a reason while the annotation is
      already present (a refresh is pending). Built with Phase 2 as its first
      user; not yet exercised against a live Argo CD.
- Sync dropped 2026-12-11 (John). A sync from outside Argo CD cannot honor
  sync windows the way Argo's UI does: the controller enforces windows for an
  `operation`-field sync but parks a blocked one Running ("Sync operation
  blocked by sync window", `controller/sync.go`) and runs it when the window
  opens, while only Argo's API server (Argo credentials) refuses outright.
  Refusing first would mean reimplementing Argo's window rules (about 100–220
  lines of `CanSync` logic); deleting or terminating a parked request edits
  Argo-owned status or records a Failed sync. None was acceptable. Do not
  re-propose Sync unless the app gains an Argo CD API connection.

### Phase 4 — "Managed by Argo CD" link

- [x] Backend: read `argocd.argoproj.io/tracking-id` on the viewed object and
      resolve the Application through the cluster's catalog by name. Link only
      on exactly one match; otherwise display-only. (`managedBy` on the
      object-details envelope, `backend/object_managed_by.go`.)
- [x] Do not use `app.kubernetes.io/instance`. Many charts set it without Argo
      CD, so it would create false links.
- [x] Frontend: a shared Details-tab section beside `FinalizersSection`, fed by
      a generic backend field so no per-kind branch is added. (Managed By,
      after the Overview.)
- [x] Tests: single match links, no match and multiple matches stay
      display-only, label-only objects show nothing. Confirmed on a live Argo
      CD cluster 2026-12-10.

### Phase 5 — Sync history

- [x] Show the last sync, not a history. The full Sync History section was
      removed 2026-12-11 (John): without Rollback it had nothing to act on.
      The Sync section's Last Sync subsection shows the last operation
      (`status.operationState`): phase, time, who started it, message. Argo
      CD's commit author and message need its API, so they are not shown.

### Phase 6 — Open in Argo CD

- [x] Backend: for an Application, read `argocd-cm` in its controller
      namespace once per request (`argocd.Resolver`, which also reads the
      cluster registrations) and build `<url>/applications/<namespace>/<name>`,
      keeping any path in `url`. When the ConfigMap is unreadable or missing, or
      `url` is unset or not http or https, no link is offered (John,
      2026-12-11: hide it rather than show it disabled).
- [x] A generic family web link (`objectaction.FamilyWebLinkDefinition`,
      `FAMILY_WEB_LINK_DEFINITIONS`) on custom-resource details and hydrated
      rows. The object panel's Actions menu and the custom-resource row menus
      offer it at the end of the navigation section. It opens the browser and
      writes nothing, so it needs no `patch` permission.
- [x] Tests: the URL with and without a path in `url` and from the
      control-plane namespace; missing, forbidden, unset and non-http settings
      offer no link; one settings read per namespace; details and hydrated
      rows carry it; both menus open it, without patch access.
      Not yet tried against a live Argo CD.

### Layout — Details sections

- [x] Argo CD objects show their in-depth parts as their own Details-tab
      sections after the Overview (`Details/FamilySections.tsx`). The Overview
      keeps single-value rows (and ApplicationSet conditions); an
      Application's health, sync status, conditions and last sync are in its
      Sync section, and the Managed Resources count row was dropped. Application section order: Sync,
      Sources, Managed Resources. A separate Argo CD panel tab was built and
      removed 2026-12-11 (John): with less data, Details holds it all.

## Open questions

- Remote destinations: match `destination.server` to a kubeconfig context's
  server URL to make those links openable, or keep them display-only?
- Large Applications: is a sorted list enough, or does Managed Resources need
  filtering beyond a few hundred entries?
- ~~Apps in any namespace~~ Resolved from Argo CD's source: the app part is
  `Application.InstanceName`, the bare name in the control-plane namespace and
  `<namespace>_<name>` elsewhere (`pkg/apis/application/v1alpha1/types.go`);
  Kubernetes names cannot contain `_`, so the split is unambiguous.

## Validation

- Red/green tests per phase as listed; focused coverage for the touched
  packages; complexity at or below 12; `mise exec -- wails3 task qc:prerelease`.
- Native check against a cluster running Argo CD (ask which cluster first): an
  out-of-sync Application shows its offending resource, links open the right
  objects, Refresh clears, Open in Argo CD opens the Application, and a
  user without `patch` on Applications sees the actions disabled with a reason.
