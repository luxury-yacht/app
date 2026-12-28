# Best Practices

A cluster-scoped view of workloads whose spec misses security, reliability, or resource
best practices. It analyzes configuration only: no image, CVE, runtime, or node
scanning, and no fix actions. Fixes go through the user's IaC.

**Which view a check belongs in:** Attention reports the running state and clears when
that changes. Best Practices reports what the spec says and holds until the spec changes.
Add a check only if it names a concrete failure it prevents.

## Checks

`backend/bestpractices/registry.go` holds categories, checks, severity, and guidance in
display order. Check IDs are saved in ignore rules, so they never change once released.
Severity belongs to the check, never the object:

- **High:** every baseline Security check.
- **Medium:** the restricted Security checks, No controller to recreate it, No readiness
  probe behind a Service, Several replicas no PodDisruptionBudget, No memory limit, and
  BestEffort.
- **Low:** Image tag not pinned, No memory request, No CPU request.

Security checks are `k8s.io/pod-security-admission` policy checks, one per registry
entry. The app's own checks earn their place this way:

- **No controller to recreate it:** nothing recreates the pod after node loss.
- **No readiness probe behind a Service:** the Service sends traffic before the pod is
  ready and while it is broken. One probe on any regular or sidecar container is enough.
  Services that publish unready addresses do not count.
- **Several replicas, no PodDisruptionBudget:** a drain can evict them all at once. Only
  Deployments and StatefulSets with more than one replica; a drain skips DaemonSets.
- **Image tag not pinned:** what runs depends on when the pod started, so Git no longer
  says what is deployed.
- **Memory limit, memory request, BestEffort, CPU request:** a container can take its
  neighbours' memory, the node is overcommitted, BestEffort is evicted first, and CPU
  autoscaling cannot work. A limit supplies a default request only when the request is
  absent; an explicit zero reserves nothing.

**Left out on purpose:** missing CPU limits (limits throttle), missing liveness probes (a
wrong one causes restart loops), single-replica workloads (usually intended), and requests
far above usage (there is no usage history).

## Data and identity

- **One check function.** `bestpractices.CheckObject` serves both intake and the Details
  read, so the view and Details always agree.
- **Templates, not replicas.** A Pod or Job with a controller the app checks, or a
  ReplicaSet, is delegated to that controller's template. A ReplicaSet owned by another
  controller, such as an Argo Rollout, is not checked, and neither are its pods.
- **Joined at serve.** Namespace levels, Service selectors, and budgets join when findings
  are served, so changing one needs no new intake. Selectors match only in their own
  namespace. In policy/v1 an empty budget selector covers every pod and a missing one
  none.
- **Namespace level.** Each of `enforce`, `audit`, and `warn` is judged by itself at its
  own version, and a finding shows when any of them fails it.
  `TestSecurityFindingsMatchPodSecurityAdmission` holds this to the library's evaluator.
  - Privileged gets no Security findings. An unlabelled namespace is held to baseline,
    whatever the cluster's default. Restricted findings show only where it is declared.
  - No namespace is special. `kube-system` gets findings, which users ignore once.

## Readiness

The domain is ModeAny: each readable source adds its findings, and every source holds the
readiness gate until it settles. A store skipped for permission counts as settled.

| Store | Still syncing | Can't be listed |
| --- | --- | --- |
| Namespaces | Security findings are withheld | Every namespace is held to baseline |
| Services | The readiness probe check is withheld | That check is skipped |
| PodDisruptionBudgets | The budget check is withheld | That check is skipped |
| Pods and workloads | Their restored rows are served | Nothing is restored |

- Read store state per namespace (`PartitionReadinessFor`), because partial RBAC can list
  one namespace and not another. Past the sync deadline still counts as syncing.
- A restored namespace set counts only if it covered the whole cluster. Otherwise it may
  be stale, so Security findings wait for the LIST.
- The table reports missing coverage by kind and namespace even when it is empty. An
  empty list never implies a pass.
- Registration alone does not prove access: after a failed rebuild the old generation
  keeps serving. The view and Details both apply the domain's current access check.

## Details

- Details checks the object it just read. After access to a kind is revoked, the table
  hides its rows while Details can still show findings for an object it can read.
- "Restricted policy requirements" lists what is missing for Restricted. These gaps stay
  out of the table and cannot be ignored.
- The section reports a pass only when every check ran and none was ignored.

## Presentation

- Payloads carry check IDs, labels, and locations. Severity and guidance come from
  `bestPracticeChecks.generated.ts`, generated from the registry
  (`go generate ./backend`).
- `BestPracticeFindingCards` shows one object's checks in both the table and Details.
- Severity is a chip on each finding, with no column or filter.
  `bestpractices.Precedence` orders each object's findings and the default sort. The
  Category and Check filters use registry order.
- No sidebar badge, because a count would never clear.

## Ignores and freshness

- Ignores share Attention's store: this check on this object (by UID), in this cluster, or
  everywhere. The Ignored dialog reads saved rules by itself, so it works while the table
  loads or list access is denied.
- Restored objects cannot replace a UID-specific ignore. A live observation or a full list
  can.
- The doorbell rings when what the table serves can change: a check result, a checked
  object's labels or annotations, a namespace level, a selector, or any shared ignore rule.
  It also rings once for each partition's first relist, even an empty one. Pod status and
  Service label churn never ring.
- Open Details panels get `object-details` signals for namespace, selector, budget, and
  ignore changes even when the table is closed.

## Ownership

- Checks: `backend/bestpractices`, generated by `backend/internal/genbestpractices`
- Index, joins, domain: `backend/refresh/snapshot/cluster_best_practices*.go`
- UI: `ClusterViewBestPractices.tsx`, `Details/BestPracticesSection.tsx`,
  `frontend/src/shared/bestPractices`
