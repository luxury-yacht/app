# Custom-resource views

Dedicated presentation for a discovered CRD family reuses the catalog,
GridTable, and Overview infrastructure. Discovery, identity, visibility, query
boundaries, and projection ownership follow the
[catalog contract](../architecture/catalog.md#discovered-resource-families).

## Presentation Contracts

- Each family keeps the per-view lifecycle for cluster, namespace, and All
  Namespaces routes. Reuse ResourceInventoryTable/GridTable; pending actions
  stay with the view that opened them. A shared data adapter never justifies
  retaining a view instance across families.
- One family table (Karpenter included) keeps the existing Kind filter; no
  per-kind tabs for differing fields. Families have independent persistence
  per scope and discovery-gated sidebar and command-palette entries.
- Columns have specific names; each table cell and CSV export value holds one
  value of the same field (including Karpenter's `KarpenterSummary` columns).
  Long configuration lists go in Details.
- Production column builders own sizing; stories use that same path, with no
  layout transformations absent from the live view.
- Overviews use the shared frame, kind-specific summaries, and labeled
  sections. Omit empty sections; keep meaningful zero values.
- A family whose in-depth content outgrows the Overview shows it as its own
  Details-tab sections after the Overview (`Details/FamilySections.tsx`; Argo
  CD only today), each a titled panel section (`FamilyDetailsSection`) from the
  same details snapshot; the Overview keeps status and single-value rows. Other
  families keep everything in the Overview. No family gets its own panel tab
  (John, 2026-12-11).
- Identifiers and values stay selectable and copyable, including repeated
  lists and tooltip content; check selection under the production `.app` CSS
  reset, including text-bearing descendants.
- Conditions and taints follow the Node panel's shared `StatusChip` pattern:
  condition-dependent colors, message/reason tooltips, and original taint
  key/value/effect casing.
- Overviews use titled repeated entries and full-width messages, and add no
  graph topology. Operator actions are family actions, and links to an
  operator's own web UI are family web links: the backend declares
  them, and the panel's Actions menu and table row menus offer what the
  details or hydrated row report
  ([object actions](../architecture/permissions.md#object-actions)); an
  Overview renders none itself.
- Validate with realistic long values, sparse objects, and narrow panels.
  Exercise selection, copy, and tooltip keyboard access directly (screenshots
  do not prove them) and distinguish Storybook fixture previews from
  live-cluster and native Wails validation.

## Karpenter

Owners: `KarpenterSections.tsx`, `KarpenterProgress.tsx`,
`karpenterCapacityFormat.ts`, and `descriptors/karpenter.tsx` under
`frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/`;
columns in `frontend/src/modules/cluster/components/karpenterColumns.tsx`.

### Requirements

Keep the name **Requirements** (matches YAML). Render every source requirement,
including custom keys that look like metadata labels. Show readable labels with
the exact key in the shared interactive Tooltip. Keep operators and
minimum-value constraints; omit only the redundant `In` prefix. Taints and
startup taints are separate groups; long values may wrap.

### Capacity

- Table **Usage** column sits before NodePool. NodePools show capacity ÷
  configured limits as `CPU n% / Mem n%` (same calculation as the Capacity
  section); other kinds show `-`. Missing usage or a missing/zero limit leaves
  that percentage unavailable.
- Memory and ephemeral storage use shared quantity parsing/formatting,
  including Kubernetes milli-byte quantities.
- CPU pairs (total/allocatable, total/limit) compare in whole cores when both
  are whole CPUs, otherwise both in millicores.
- The Capacity section is one small table for every Karpenter kind: one row per
  resource; **Allocatable** (when reported, NodeClaims) before an always-present
  **Capacity** column; **Limit** and **Used** after it when limits exist
  (NodePools). Missing source values show `-`. The table hugs its content, its
  first column matches the panel's label column, and it has no legend.
- **Used** = capacity ÷ limit for CPU and memory only, from parsed quantities
  before display rounding, up to one decimal. Values over 100% stay visible;
  omit when capacity is unavailable or the limit is zero.
- Usage and Used both use the warning text color strictly above 80%.
- Keep the header **Capacity**; its explanation tooltip belongs to the claim
  overview only (pools and overlays have none).
- Resource order: CPU, memory, storage, nodes, pods, pod-eni, hugepages, then
  others alphabetically. `ephemeral-storage` displays as `storage`,
  `vpc.amazonaws.com/pod-eni` as `pod-eni`; hugepage size suffixes stay.

### Condition Progress

NodeClaims and NodePools open with condition progress instead of a trailing
Conditions section. A track lists condition types in Karpenter's order: `True`
is completed, `False` failed, `Unknown`/missing pending. The earliest
incomplete step with a reason or message shows that explanation under the
steps; later messages are not repeated. A track renders only once one of its
prerequisite conditions is reported, so an object reporting only rolled-up
`Ready` keeps it as a chip.

- NodePool **Readiness**: ValidationSucceeded, NodeClassReady, Ready.
- NodeClaim **Provisioning**: Launched, Registered, Initialized, Ready.
  **Termination** (only when a termination condition exists): Drained,
  VolumesDetached, InstanceTerminating.
- Conditions outside rendered tracks (e.g. NodeRegistrationHealthy) stay
  `StatusChip`s: Drifted and DisruptionReason are warning when `True`,
  Consolidatable is info when `True`, all three healthy when `False`; others
  keep `True`=healthy, `False`=unhealthy, otherwise warning.

### Overviews

- NodePool reads top-down: Readiness and remaining chips; NodeClass / Weight /
  Replicas rows; Capacity with Limit and Used; then Scheduling, Disruption,
  and Lifecycle. No trailing Conditions section.
- NodeClaim reads top-down: Provisioning and Termination after the Status row,
  then remaining chips; NodePool, NodeClass, and Node link rows; one
  **Instance** row composing instance type, a capacity-type chip, and
  zone · architecture, followed by Provider ID and Image ID in monospace;
  Requirements, taints, and the expiry/grace-period **Lifecycle** section. No
  trailing Conditions or Provider sections.

## Argo CD

- Covers the namespaced `argoproj.io` Application, ApplicationSet, and
  AppProject CRDs only; other Argo products sharing `argoproj.io` are excluded.
  Namespace and All Namespaces views share one table; `namespace-argocd` has its
  own registered persistence key.
- Scope: every read and write goes through the Kubernetes API of the cluster
  being viewed; the app never calls Argo CD's API server. So there is no diff
  (Argo CD renders manifests in its repo server) and no Sync, Rollback or
  Terminate (John, 2026-12-11). A sync written through the Kubernetes API
  cannot be refused during a sync window: Argo CD's controller parks a blocked
  `operation` and runs it when the window opens (`controller/sync.go`), and
  only its API server refuses. Do not re-propose Sync unless the app gains an
  Argo CD API connection; Open in Argo CD takes the user to Argo CD's own UI.
  Open in Argo CD is for Applications only: ApplicationSet pages need a newer
  Argo CD than some users run (John, 2026-12-11).
- Table columns separate Health, Status (sync status; the column key stays
  `sync`), Auto Sync, Project, Destination, and Target Namespace. Auto Sync is
  an Enabled (green) or Disabled (info) chip for Applications only, from the
  row's `autoSync`, which the backend sets with Argo CD's rule
  (`argocd.SyncPolicy.AutoSyncEnabled`: automated set and not disabled).
  Health and sync are independent backend projections (a synced
  Application can be degraded). ApplicationSet health follows ErrorOccurred and
  ResourcesUpToDate conditions; AppProject has no inferred health.
- Content: Application sources, destination, declared sync policy, resolved
  revisions, last operation; ApplicationSet generators, base template, and
  application-management policy; AppProject repositories, destinations,
  resource permissions, roles, and sync windows. The Details Overview keeps
  single-value rows (plus ApplicationSet conditions); every titled section below is
  its own Details-tab section after the Overview. Application section order:
  Sync, Sources, Managed Resources. Conditions use `StatusChip`
  with backend presentation. Raw Helm values and project JWT token metadata
  never enter display projections.
- Application Overview: rows for Project, Destination (name or resolved name
  with server beside it, else server alone), Namespace and ApplicationSet. No
  Managed Resources count: its section lists them, and conditions are in the
  Sync section (John, 2026-12-11).
- Managed Resources section (details snapshot only; table rows never carry
  it), its title followed by the same Argo CD page icon as Status when the
  details carry that family web link: one row
  per `status.resources` entry, grouped under a heading per API group and kind
  (the group is named only when two groups share a kind name). Each row leads
  with Argo CD's sync and health chips, then the object as a link or plain
  text, hook / requires-pruning markers, and the health message beneath. The
  namespace prefix appears only when it differs from the destination
  namespace. The backend orders rows by the more urgent of sync and health
  presentation (error, warning, progressing, unknown, then the rest), keeping
  Argo CD's order within a level; groups follow their first row, so the view
  never re-sorts. Hooks never carry requires-pruning: Argo CD sets it on every
  live hook because hooks are never in the rendered manifests.
  Kinds without an Argo CD health check show no health, and neither does any
  row when `status.resourceHealthSource` is `appTree` (Argo CD 3.0's default),
  since per-resource health is then not on the Application. No note explains
  this (John, 2026-12-11).
- A managed resource opens only when the destination Argo CD recorded with the
  list (`status.sync.comparedTo.destination`) is the cluster that holds the
  Application and that cluster's catalog confirms the object, core kinds
  included; Argo CD also lists objects its manifests want before they exist,
  and the catalog keeps rows it could not re-list after a discovery failure.
  Rows stay display-only until the catalog's first listing finishes.
  That cluster's servers are
  `https://kubernetes.default.svc` and the API address the app connects to
  (`RestConfig.Host`, case-insensitive), since Argo CD often registers the
  cluster it runs in under its external endpoint. A destination name follows
  Argo CD's lookup: the one server registered under that name, or the local
  cluster for `in-cluster` when no registration claims that name. Remote or
  uncertain destinations (both name and server set, unreadable or ambiguous
  registrations) and objects the catalog does not hold stay display-only. A
  name destination reads the cluster registrations below only when the
  Application records resources. Argo CD records only the name it compared
  against, so a name is resolved through today's registrations: if one is
  re-pointed from another cluster to this one, rows can open same-named
  objects here until Argo CD compares again. Accepted (John, 2026-12-11):
  making name destinations display-only would drop every link for
  Applications that target a cluster by name, such as `in-cluster`.
- Source cards lead with a Git / Helm / OCI chip, then the repository's path
  as the title and its host as meta; the full address is the title's tooltip.
  Name, Path, Chart, Revision and Ref are labelled rows. An `http`/`https`
  repository opens in the browser (shared `ExternalLink`); SSH and OCI
  addresses stay text, so cluster data never hands the system another scheme.
- Revision reads `target → resolved`. `status.sync.revisions` is what Argo CD
  last compared against, one entry per source in the sources' order (argo-cd
  `controller/state.go`), so it is "resolved", never "deployed"; a 40-character
  commit id shortens to 8 with the full id as its tooltip, and an unchanged
  resolution (a Helm version) shows once.
- An Application's Sync section leads with **Health** (chip, message beneath)
  and **Status** (the sync chip, then an external-link icon to the
  Application's Argo CD page when the details carry that family web link),
  then **Conditions** (chips with each message on hover), then its sync
  policy, then a separator and a **Last Sync** subsection (an
  `operator-group` fieldset) for `status.operationState`: Status (phase chip via backend
  `phasePresentation`), Time (finished, or started while still running),
  Synced By (the user, or "Automated" for a sync Argo CD started itself), and
  Message. No sync history and no commit author or message: those need Argo
  CD's API (John, 2026-12-11). Sync policy
  is one `Auto Sync` row of chips plus sync options; Applications always
  show it, templates (Template Sync Policy) only when set. The row is a green
  `Enabled` chip followed by an info chip per active option (Prune, Self Heal,
  Allow Empty, each with Argo CD's meaning as its tooltip), or a single info
  `Disabled` chip: manual sync is a deliberate choice, so it is never red.
- ApplicationSet: template identity (template name, project, destination,
  namespace, Go template) is the Overview's row block; the tab holds generators
  as one-line cards (type, repository, revision), then template sources,
  template sync policy, and management.
- AppProject: the Overview keeps the description; the tab holds source access
  rows, destination cards (name or server, namespace, server),
  resource-permission cards with Allowed/Denied rows, role cards, and
  sync-window cards (kind, schedule · duration, time zone). A project with none
  of these shows an empty-state note instead of a blank tab.
- ApplicationSet owner references keep their source GVK and the Application's
  namespace. Project names stay plain text: Applications can live outside the
  control-plane namespace, so their namespace cannot identify the AppProject.
  Destination names/servers are Argo CD targets, not Luxury Yacht cluster IDs;
  never turn them into local navigation by guessing a cluster.
- Destination name resolution (catalog row hydration and live Details): the
  request's cluster client lists only Secrets labelled
  `argocd.argoproj.io/secret-type=cluster` in `status.controllerNamespace`
  (else the object's namespace), never other namespaces or clusters. Lookups,
  successful or failed, are shared once per namespace per request with a
  two-second timeout. In live Details they also share one deadline with the
  settings read and the Managed By reads (`optionalReadsTimeout`), since the
  Details tab waits for them all. Only decoded names and servers are kept. Explicit names,
  templates, and wildcard policies are unchanged; a denied read, unknown
  server, or conflicting registrations keep the URL. The implicit local
  destination becomes `in-cluster` after a successful lookup unless a
  registration renames it. Raw destination fields stay intact; `resolvedName`
  is display enrichment. The snapshot payload checksum changes the Details
  validator when a registration is renamed or access changes.

## Flux

| API group                     | Kinds                                                         |
| ----------------------------- | ------------------------------------------------------------- |
| `kustomize.toolkit.fluxcd.io` | Kustomization                                                 |
| `helm.toolkit.fluxcd.io`      | HelmRelease                                                   |
| `source.toolkit.fluxcd.io`    | GitRepository, OCIRepository, HelmRepository, HelmChart, Bucket |

Notification and image-automation kinds and `ExternalArtifact` keep the generic
view. The app never runs the `flux` CLI or edits what Flux deploys.

- One `namespace-flux` table (namespace and All Namespaces) after the shared
  status: Reconcile (Active, Suspended as info, or blank for an OCI
  HelmRepository: Flux keeps no reconciler for it and ignores its
  `spec.suspend`), Revision (a trailing
  40/64-character hash shortened to eight characters by `shortRevision`, the
  full value in its title), Source (the deployer's source, a HelmChart's
  source, else a source's URL) and Interval.
- Status follows Flux's own reading (`flux.PrimaryStatus`): Stalled=True is an
  error, Reconciling=True with Ready unset or Unknown is progressing, else
  Ready. Like every condition, a Stalled one recorded for an earlier generation
  no longer holds (`crdfacts.IsCurrent`): Flux has yet to reconcile the new
  spec, so the stale Ready reads Reconciling. A suspended object is the
  exception: Flux does not reconcile it, so the spec change that suspended it
  leaves its conditions as Flux last recorded them
  (`crdfacts.RecordedConditions`).
- Overviews: Status, Reconcile and Interval; then per kind its source and
  depends-on links (a reference without a namespace uses the object's own;
  never guessed), path or chart, target namespace, "Remote (kubeConfig)" for a
  deployer that applies to another cluster, applied and attempted revisions,
  HelmRelease failure counts and latest release, and a source's URL, ref,
  revision and fetch time. Yes/No values share `operatorYesNo` with Argo CD.
- Kustomizations and HelmReleases list `status.inventory` as a Managed
  Resources section in the Details tab, grouped by kind with Argo CD's
  grouping (`ManagedResourceGroups`). Objects in the deployer's target
  namespace, else its own, are named alone. Flux records no status per
  object, so rows have no chips. A row opens only when the catalog confirms
  the object and the inventory is this cluster's (`flux.appliedHere`). Flux
  keeps the inventory of its last apply, wherever that applied, so the deployer
  must have no `spec.kubeConfig` and Flux must have applied its current spec
  (`status.observedGeneration`). Flux also advances that generation without
  applying while the deployer is suspended or Stalled, so their rows stay
  display-only. Accepted gap (John, 2026-12-11): a HelmRelease using the
  RetryOnFailure strategy advances it while waiting to retry a failed action,
  so if its first install after a retarget fails before Helm records a
  release, the old target's inventory can link same-named local objects.
  Requiring Ready=True would close it but unlink every failing HelmRelease.
- Every kind offers Reconcile (sets `reconcile.fluxcd.io/requestedAt` as
  `flux reconcile` does), unavailable while suspended, for an OCI
  HelmRepository (Flux has no reconciler for it) and while a request is
  pending (the annotation differs from `status.lastHandledReconcileAt`). Each
  object offers only the one of Suspend and Resume that changes
  `spec.suspend`, and an OCI HelmRepository neither. Flux has no web UI, so
  there are no web links.

## cert-manager, External Secrets, Prometheus Operator

| Family              | Namespaced kinds                                                     | Cluster kinds                             |
| ------------------- | -------------------------------------------------------------------- | ----------------------------------------- |
| cert-manager        | Certificate, CertificateRequest, Issuer, Order, Challenge            | ClusterIssuer                             |
| External Secrets    | ExternalSecret, SecretStore                                          | ClusterExternalSecret, ClusterSecretStore |
| Prometheus Operator | ServiceMonitor, PodMonitor, PrometheusRule, Prometheus, Alertmanager | None                                      |

Other kinds from these ecosystems keep the generic custom-resource view. API
sources: [cert-manager](https://cert-manager.io/docs/reference/api-docs/),
[External Secrets](https://external-secrets.io/main/api/spec/),
[Prometheus Operator](https://prometheus-operator.dev/docs/api-reference/api/).

- **cert-manager** tables show issuer/Secret links and expiration for
  namespaced resources, issuer type/server for ClusterIssuers. Details group
  validity, certificate identities and usages, private-key configuration,
  issuer settings, and ACME order/challenge progress. Denied
  CertificateRequests override Ready; ACME `ready` means progress, `valid`
  means ready. CSR, certificate, and ACME token/key material are excluded.
- **External Secrets** tables show provider, store, target Secret, and refresh
  interval. Details separate sync policy, remote key mappings, bulk sources,
  store namespace access, distribution failures, and template settings. Target
  names default to the generated ExternalSecret name. Template values and
  provider credentials are excluded; namespaced template references stay
  display values until there is a concrete namespace.
- **Prometheus Operator** tables show endpoint/rule counts, configured
  replicas, and version. Details separate target selectors, scrape endpoints,
  rule groups and expressions, instance settings, and resource selection.
  Empty and missing selectors keep distinct API semantics. Numeric ports and
  expressions project as display strings without changing sources; zero counts
  and replica settings stay visible. ServiceMonitor, PodMonitor, and
  PrometheusRule define no API status, so none is projected: the table Status
  cell shows the placeholder and Details has no Status row (pending deletion
  still reports Terminating). CRD configuration proves neither live scrape
  health nor firing alerts. Endpoint auth and remote-write credentials are
  excluded.
- ServiceMonitor/PodMonitor **Targets** rows: the selector row is labeled
  **Services** or **Pods** by kind (empty selector reads `All`);
  **Namespaces** resolves an empty namespace selector to the object's own
  namespace as `<name> (same namespace)`, lists `matchNames`, or reads
  `All namespaces`; then job label,
  sample/target limits (zero visible), and target/pod target labels.
- Each scrape endpoint is one card: title is the named port, or the numeric
  `targetPort`/`portNumber` with that field name as meta; scheme and path join
  the meta only when set (no invented defaults); interval and timeout form the
  right-aligned `every … · timeout …` tag; only remaining set fields (numeric
  target port beside a named port, honor labels, honor timestamps) become
  inner rows.
