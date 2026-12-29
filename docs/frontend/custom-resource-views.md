# Custom-resource views

How a discovered CRD family is presented. Discovery, identity, and which references
may open: [catalog](../architecture/catalog.md#discovered-resource-families).

## Presentation Contracts

- Reuse ResourceInventoryTable, GridTable, and the Overview frame. Sharing a data
  adapter never justifies sharing a view instance between families.
- One table per family with the Kind filter; no tabs per kind. Each scope has its own
  saved layout.
- A cell and its CSV value hold one value of the named field. Long lists go in Details.
- Stories use the production column builders, with no layout of their own.
- Overviews omit empty sections but keep zero values, and add no graph.
- A family adds Details-tab sections (`Details/FamilySections.tsx`) only when its
  in-depth content outgrows the Overview, as Argo CD and Flux do. No family gets its own
  panel tab (John, 2026-12-11).
- Values stay selectable and copyable under the production `.app` CSS reset, tooltips
  and nested text included.
- Conditions and taints use the Node panel's `StatusChip`.
- Actions and links to an operator's web UI are declared by the backend
  ([object actions](../architecture/permissions.md#object-actions)). An Overview's own
  fields render none. A family's Details sections may repeat the backend's web links, as
  Argo CD's do.
- Check long values, sparse objects, and narrow panels. Try selection, copy, and
  tooltip keys by hand: screenshots do not prove them.

## Karpenter

Overview code: `Karpenter*`, `karpenterCapacityFormat.ts` (units and resource order), and
`descriptors/karpenter.tsx` under
`object-panel/components/ObjectPanel/Details/Overview/`. Columns:
`frontend/src/modules/cluster/components/karpenterColumns.tsx`.

- Keep the name **Requirements**, as in YAML. Show every source requirement, custom
  keys included, with the exact key in the tooltip.
- **Used** is capacity ÷ limit for CPU and memory, from parsed values before rounding.
  Values over 100% stay visible, and it warns strictly above 80%. A missing value or a
  zero limit shows `-`, never 0% or a guess. The table's **Usage** column uses the same
  calculation.
- Capacity is one small table for every kind, without a legend. Keep the header
  **Capacity**.
- NodeClaims and NodePools open with condition progress, not a Conditions section. A
  track shows only once one of its earlier conditions is reported.
- Outside the tracks, Drifted and DisruptionReason warn when `True`, and Consolidatable
  is only information.

## Argo CD

Covers Application, ApplicationSet, and AppProject only.

- **The app never calls Argo CD's API server.** It reads and writes only through the
  cluster's Kubernetes API, so there is no diff.
- **No sync history and no commit author or message (John, 2026-12-11).**
  `status.history` is deliberately not read.
- **No Sync, Rollback, or Terminate (John, 2026-12-11).** A sync written through the
  Kubernetes API cannot be refused during a sync window: the controller parks it and
  runs it when the window opens. Do not propose it again unless the app gains an Argo
  CD API connection.
- **Open in Argo CD** is for Applications only: ApplicationSet pages need a newer Argo
  CD than some users run (John, 2026-12-11).
- Health and sync are independent. An AppProject has no inferred health. Disabled auto
  sync is a deliberate choice, so it is never red.
- `status.sync.revisions` is what Argo CD last compared against. Call it "resolved",
  never "deployed".
- An Application's Overview has no Managed Resources count, and its conditions live in
  the Sync section (John, 2026-12-11). An ApplicationSet's stay in its Overview.
- **Managed Resources** appear in Details only, in the backend's order. The view never
  sorts them again. Per-resource health is missing under Argo CD 3's default
  `appTree` setting, and no note explains it (John, 2026-12-11). Hooks never show
  requires-pruning, because Argo CD sets it on every live hook.
- **When one opens:** the recorded destination
  (`status.sync.comparedTo.destination`) is this cluster, by `kubernetes.default.svc`
  or the address the app connects to, and the catalog confirms the object. Argo CD
  also lists objects that do not exist yet.
- **Accepted gap (John, 2026-12-11):** a destination name resolves through today's
  registrations. If one was pointed at another cluster and now names this one, rows can
  open same-named objects here until Argo CD compares again. Making names display-only
  would unlink every Application that uses `in-cluster`.
- Resolving names lists only Argo CD's labelled cluster Secrets in its own namespace,
  once per request with a short timeout, and keeps only names and servers. A denied or
  conflicting lookup keeps the URL.
- Project names stay plain text: an Application can live outside the control-plane
  namespace, so its namespace does not identify the AppProject.
- Only `http` and `https` repositories open in the browser, so cluster data never hands
  the system another scheme.
- Raw Helm values and project tokens never enter display data.

## Flux

Covers Kustomization, HelmRelease, GitRepository, OCIRepository, HelmRepository,
HelmChart, and Bucket. Other kinds keep the generic view. The app never runs the `flux`
CLI or edits what Flux deploys.

- Status follows Flux's own reading (`flux.PrimaryStatus`). A condition from an older
  generation no longer counts, except on a suspended object, which Flux does not
  reconcile.
- A reference without a namespace uses the object's own; never guess another.
- Managed Resources come from `status.inventory` and have no chips, because Flux
  records no status per object. A row opens only when the catalog confirms it and
  `flux.appliedHere` holds.
- **Accepted gap (John, 2026-12-11):** a HelmRelease with RetryOnFailure advances its
  generation while it waits to retry. If its first install after a retarget fails, the
  old inventory can link same-named local objects. Requiring Ready=True would close
  the gap but unlink every failing HelmRelease.
- Reconcile writes the annotation `flux reconcile` does, and is unavailable while
  suspended or pending. An OCI HelmRepository offers neither Suspend nor Resume,
  because Flux ignores its `spec.suspend`, and shows Reconcile disabled, because Flux
  has no reconciler for it. Flux has no web UI, so there are no web links.

## cert-manager, External Secrets, Prometheus Operator

API sources: [cert-manager](https://cert-manager.io/docs/reference/api-docs/),
[External Secrets](https://external-secrets.io/main/api/spec/),
[Prometheus Operator](https://prometheus-operator.dev/docs/api-reference/api/).

- **cert-manager:** a denied CertificateRequest overrides Ready. An ACME `ready` means
  progress; `valid` means ready. CSRs, certificates, and ACME keys and tokens are
  never shown.
- **External Secrets:** the target name defaults to the ExternalSecret's. Template
  values and provider credentials are never shown.
- **Prometheus Operator:** ServiceMonitor, PodMonitor, and PrometheusRule have no API
  status, so show none except Terminating. Their configuration proves neither scrape health nor firing
  alerts. An empty selector and a missing one mean different things. Invent no
  defaults, and never show endpoint or remote-write credentials.
