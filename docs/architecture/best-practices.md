# Best Practices

Best Practices is a cluster-scoped view of workloads whose spec misses security,
reliability or resource best practices. It sits in the cluster sidebar's
Insights section, right after Attention. It is configuration analysis only: no
image, CVE, runtime or node scanning, and no fix actions; fixes go through the
user's IaC.

## Placement rule

Attention reports the running system's current state and clears when the state
changes ("a Service with no endpoints"). Best Practices reports what the spec
says and holds until the spec changes ("pods behind a Service with no readiness
probe"). A new check belongs here only if it names a concrete failure it
prevents.

## Checks

`backend/bestpractices/registry.go` holds the categories and checks in display
order, worst first within each category. Each check also carries a fixed
severity and its guidance: its risk, the steps to fix it, and an optional
manifest example. Check IDs are persisted as ignore-rule finding types, so they
never change once released.

Severity is a property of the check, never of the object:

- **High**: every baseline Security check.
- **Medium**: the restricted Security checks, No controller to recreate it, No readiness probe
  behind a Service, Several replicas no PodDisruptionBudget, No memory limit,
  BestEffort.
- **Low**: Image tag not pinned, No memory request, No CPU request.

`bestpractices.Precedence` (severity, then display order) orders every cause
list and the table's default sort. Severity shows as a chip on each finding;
there is no Severity column or filter.

| Category | Checks, in order | Source |
| --- | --- | --- |
| Security (baseline) | Runs privileged; Runs as a Windows host process; Shares the node's namespaces; Mounts the node's file system; Adds non-default capabilities; Unmasked /proc; Seccomp disabled; AppArmor disabled; Sets custom SELinux options; Unsafe sysctls; Binds ports on the node; Probes or hooks on another host | `k8s.io/pod-security-admission` policy checks, one per registry entry |
| Security (restricted) | Privilege escalation allowed; Can run as root; Runs as UID 0; Capabilities not dropped; No seccomp profile; Uses disallowed volume types; Unmasked /proc in a user namespace | same |
| Reliability | No controller to recreate it; No readiness probe behind a Service; Several replicas, no PodDisruptionBudget; Image tag not pinned | the app's own |
| Resources | No memory limit; No memory request; No requests at all (BestEffort); No CPU request | the app's own: per regular or sidecar container, met by the container or the pod-level `resources`; BestEffort is the pod's QoS class (kubectl's `ComputePodQOS`), which counts init containers and pod-level resources |

Why each of the app's own checks earns its place:

- **No controller to recreate it**: nothing recreates the pod after node loss or eviction.
- **No readiness probe behind a Service**: the Service sends the pod traffic
  before it is ready, and keeps sending it while it is broken. One readiness
  probe on any regular or sidecar container gates the pod. Services that publish
  unready addresses bypass this gate and do not establish this check. A Service
  that selects one pod of a StatefulSet, by its name or index label, counts for
  the StatefulSet while the set still wants that pod.
- **Several replicas, no PodDisruptionBudget**: a node drain can evict every
  replica at once. Only Deployments and StatefulSets with more than one desired
  replica (one when unset) are checked; a drain does not evict DaemonSet pods.
- **Image tag not pinned**: what runs depends on when the pod started, so
  Git no longer says what's deployed.
- **Memory limit, memory request, BestEffort, CPU request**: the container can
  take its neighbours' memory, the scheduler reserves nothing so the node is
  overcommitted, BestEffort pods are evicted first, and CPU-based autoscaling
  can't work. A limit supplies a default request only when the request
  key is absent. An explicit zero still reserves nothing.

Left out on purpose: missing CPU limits (limits throttle), missing liveness
probes (a wrong one causes restart loops), single-replica workloads (usually
intentional), and requests far above usage (live metrics only, no history).

## Data and identity

- **One check function.** `bestpractices.CheckObject` checks a Pod, Deployment,
  StatefulSet, DaemonSet, Job or CronJob. Intake (the pod and workload ingest
  projectors) and Details' live read both call it, so the view and Details
  always agree.
- **Templates, not replicas.** A workload's pod template is checked once. A Pod
  or Job whose controller is one of those kinds, or a ReplicaSet, is
  *delegated*: it is checked through its controller's template and has no
  findings of its own. A ReplicaSet created by another controller (an Argo
  Rollout) is not checked, and neither are its pods.
- **Intake.** The result rides on the bundle's Practices half, which the store
  retains and spills. It holds the failed checks and what the join checks read:
  pod labels, the containers when none has a readiness probe, and the desired
  replicas.
- **Joins at serving.** `backend/refresh/snapshot/cluster_best_practices.go`
  keeps one index per cluster, fed by bundle sinks on the pod, workload,
  namespace, Service and PodDisruptionBudget stores. Namespace levels, Service
  selection and budget coverage are joined when findings are served, so a
  label, Service or budget change needs no re-intake.
  - Services record their selector in the Practices projection when the
    EndpointSlice controller follows it and readiness gates traffic.
    Budgets record theirs through the stream descriptor's
    `PracticesRow`. Selectors match only in the object's own namespace; in
    policy/v1 an empty budget selector covers every pod and a missing one none.
    Scoped relists stage selector changes and publish the whole batch at
    the relist boundary. Readers check partition readiness before copying
    selectors so an initial empty copy cannot inherit a later ready state.
- **Namespace level.** Each of the namespace's `enforce`, `audit` and `warn`
  labels is a policy at its `<mode>-version` (latest when unset), and a
  Security finding shows when any policy fails it, as each mode's admission
  evaluation judges it on its own. Intake evaluates each Security check at
  every policy revision and records the versions each failure holds at, so a
  pinned version is judged by that version's rules, the restricted checks'
  overrides included; `TestSecurityFindingsMatchPodSecurityAdmission` holds
  this to the library's own evaluator. A restricted override drops a baseline
  check only within its own policy, so a baseline mode beside a restricted one
  still reports it. Privileged gets no Security findings; an unlabelled
  namespace is held to baseline, whatever the cluster's admission default;
  restricted findings show only where restricted is declared. No namespace is
  special-cased: system pods in an unlabelled `kube-system` get findings,
  which users ignore once.
- Rows carry complete cluster/GVK identity; Kind and Name open the object.

## Readiness

The `cluster-best-practices` permission entry (`domainpermissions/spec.go`) is
ModeAny: each readable source adds its findings. Every source, including
namespaces, Services and budgets, holds the domain's readiness gate until it
settles; a permission-skipped store counts as settled.

| Store | Still syncing | Can't be listed |
| --- | --- | --- |
| Namespaces | Security findings are withheld | every namespace is held to baseline |
| Services | the readiness probe check is withheld there | that check is skipped there |
| PodDisruptionBudgets | the budget check is withheld there | that check is skipped there |
| Pods and workloads | their restored rows are served | nothing is restored |

Store state comes from the ingest manager's `PartitionReadinessFor`, read per
namespace: a namespace-scoped store relists per namespace and never sends a
full set, and partial RBAC can list one namespace and not another. A
cluster-wide partition covers every namespace; a namespace no partition reads
can't be listed; degraded past the sync deadline counts as syncing. A
re-warm restores only partitions that will relist
([data layer](data-layer.md)), so no store holds rows from a namespace that
can't be listed.

The table reports missing Pod and workload coverage per kind and namespace,
even for an empty result. The Kind and Namespace filters narrow these notices.
Each Service, budget or namespace case adds an issue to the table's
partial-data notice ("Namespace: ...", "Service: ...",
"PodDisruptionBudget: ..."), naming the namespaces when only some are
affected. The namespace sink tracks its own sync, since namespaces are
cluster-scoped and always relist whole. A restored namespace set counts as
synced only when the restore covered the cluster-wide partition; a spill
written before the store listed may be stale, so Security findings wait for
the LIST.

The view and Details decide namespace, Service and budget availability the
same way: the registration and stores, narrowed by the domain's current
access check (`clusterBestPracticesIndex.readable`). A revoked grant is
detected by revalidation, but a failed rebuild leaves the old generation
serving, so registration alone is not enough. The view uses the check the
snapshot service ran before the build; Details, which build in another
domain, run the same check. When a review fails, independent sources
remain usable. An unconfirmed Namespace review withholds Security findings
until policy is known. If no source can be confirmed readable and a review
failed, the table returns the error. Details defer the dependent checks.
For scoped sources, revalidation tracks each partition's LIST and WATCH
grants, including denials. Each read checks both verbs in the same namespace
and includes those decisions in the snapshot cache key. A change in one
namespace can hide its rows or disable its joins while another namespace
stays readable. A failed review keeps only the affected partition pending
until access is confirmed. An expired grant cannot authorize a cached partition.

## Details

The object-details payload carries `bestPractices` for the checked kinds. The
provider checks the object returned by its own read. The table needs LIST and
WATCH access to the workload in that namespace. After either grant is revoked,
the table hides the row while Details can still show findings if the object
read succeeds. Both use the same checks, cards, ignore rules and permitted
namespace, Service and disruption budget data. The Details panel reports
missing coverage only for the object's namespace.

Below the findings, "Restricted policy requirements" lists the additional
Security checks needed to meet Restricted. A namespace that
cannot be listed uses baseline for this comparison. The gaps wait for
namespace levels, stay out of the table and cannot be ignored.
A delegated Pod or Job says why it was skipped. Its controller may be outside
the set of workloads checked. The notice covers only the object's namespace.
The payload counts ignored findings (`ignored`). The section reports a pass
only when every check ran and no finding was ignored. Otherwise, an empty
list means there are no active findings.

## Presentation

- Findings reach the frontend as check IDs, labels and where they fail; the
  severity and guidance never ride on table or Details payloads. They come from
  `frontend/src/shared/bestPractices/bestPracticeChecks.generated.ts`, which
  `backend/internal/genbestpractices` renders from the registry
  (`go generate ./backend`; `TestGeneratedBestPracticeChecksAreCurrent` fails
  when it is stale).
- `frontend/src/shared/bestPractices/BestPracticeFindingCards.tsx` shows one
  object's checks as cards, each with a left stripe in its severity's colour:
  the check, with its severity and category chips at the right, then its
  Cause (where it fails, without the object's name, which Details and the
  table row already show). A card opens to its Risk and Fix sections. Cards
  start closed.
  Restricted gaps carry a Restricted chip. Their heading's help icon
  explains the list.
- Details render the cards in the Best Practices section. The table's Checks
  column is the row's check count and opens the same cards under the row (the
  Workloads/Nodes row-detail pattern: open rows persist per cluster and close
  when their object leaves the table); the Failing column lists the labels and
  sorts by the worst cause.

## Ignores, queries and freshness

- Each check is a finding type in the ignore store Attention uses: this check
  on this object (pinned to its UID), this check in this cluster, or everywhere.
  Each view's Ignored dialog reads saved rules and its check labels from
  `GetClusterFindingIgnores` when opened. It lists and restores only that
  view's types, even if the table is loading or the user lacks list access.
  Rechecking table permissions leaves the dialog open. Restored objects
  cannot supersede UID-specific ignores.
  Live observations can replace an old UID, and a full list can confirm
  deletions. Automatic cleanup updates both views through the shared store.
- The table is a standard query-backed table with the standard filter bar:
  Category and Check facets (options in registry order), Kind, Namespace and
  search. Default sort is each object's first cause by `Precedence` (its worst
  severity, then display order), then name.
- The index rings the domain's doorbell only when served findings can change:
  a check result, namespace level, selector (namespace or canonical form) or
  ignore rule changes, and each source partition's first completed relist,
  which an empty store marks with no row change. Pod status churn and Service
  label churn never ring.
- Open Details panels receive `object-details` signals even when the table
  is closed. Changes to namespace policy and selectors target checked kinds
  in the affected namespaces. Budget selector updates target Deployments and
  StatefulSets. The first sync also updates the readiness notice. Object
  ignore changes target the named object, and type changes reach all checked
  kinds in that cluster. Each read joins the cached object check with the
  current index.
- No sidebar badge: these findings hold until the spec changes, so a count
  would never clear.

## Ownership

- Checks, registry, severity and guidance: `backend/bestpractices/`
- Generated frontend check table: `backend/internal/genbestpractices/`
- Index, joins and domain: `backend/refresh/snapshot/cluster_best_practices.go`,
  `cluster_best_practices_joins.go`
- Details join: `backend/refresh/snapshot/object_details.go`,
  `backend/object_detail_provider.go`
- View: `frontend/src/modules/cluster/components/ClusterViewBestPractices.tsx`;
  Details section:
  `frontend/src/modules/object-panel/components/ObjectPanel/Details/BestPracticesSection.tsx`;
  finding cards: `frontend/src/shared/bestPractices/BestPracticeFindingCards.tsx`
