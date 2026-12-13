# Best Practices checks

Temporary plan (2026-12-11). Move any durable contract into its owning doc
before deleting this file.

Status (2026-12-12): Phases 1–3 are built, with backend and frontend tests,
and findings show as cards with a severity, its risk and how to fix it
(Design 9).
The durable contracts are in
[architecture/best-practices.md](../architecture/best-practices.md); this file
keeps the history, the open validation and the later decisions. Still open:

- the live check in the native app on a kind cluster with the samples (needs
  John's approval to start a cluster);
- measuring how many `kube-system` findings kind and a real cluster show
  (Design 4), before release;
- the later, separate decisions at the end.

John answered every open question on 2026-12-11; the answers are recorded where
they apply.

## Goal

Show users where workloads are configured against good practice, so they don't
need Polaris, Kubescape or kube-score alongside the app. Findings fall into three
categories: Security, Reliability and Resources. The app points out the problem;
the fix goes through the user's IaC, not an app action. This is configuration
analysis only: no image or CVE scanning.

## Target model

1. A **Best Practices** view in the sidebar's Insights section, right after
   Attention (name chosen by John, 2026-12-11; not "Issues", which reads as a
   synonym of Attention).
   - A standard query-backed table, like Attention's, with the standard filter
     bar: its Category and Check filters narrow the table to the objects
     failing a check. No summary panel or other layout controls (John chose
     "Filter bar only", 2026-12-11).
   - Severity per check (John, 2026-12-12, replacing "no severity" from
     2026-12-11): a High, Medium or Low chip on each finding and a severity-first
     sort, with no Severity column or filter. Checks within each category keep
     a fixed display order, worst first.
   - No sidebar badge: these findings stay until someone changes the spec, so a
     count would never clear.
2. **Placement rule.** Attention reports the running system's current state: it
   clears when the state changes. Best Practices reports what the spec says: it
   holds until the spec changes. "A Service with no endpoints" belongs in
   Attention; "pods behind a Service with no readiness probe" belongs here.
3. Each check is its own finding type, so users can accept a finding for one
   object, or turn a whole check off for one cluster or every cluster, as with
   Attention's ignore rules.
4. Pod and workload Details show a Best Practices section: each failing check,
   the container and the field.
5. Security checks follow the Kubernetes Pod Security Standards at the level the
   namespace should meet. Reliability and Resources checks are the app's own
   choices, so the list stays short and each check must name a concrete failure
   it prevents.

## Non-goals

- Image, CVE or runtime scanning; node and control-plane benchmarks (CIS, which
  need node access).
- Fixing anything from the app (no "remediate" action), per the IaC principle.
- Custom policy authoring.
- Showing reports from scanners installed in the cluster (Kyverno PolicyReports,
  Trivy Operator); that would be a separate add-on family.
- Checks left out on purpose:
  - missing CPU limits (many teams avoid them because limits throttle
    [assumed]);
  - missing liveness probes (a wrong one causes restart loops, so having none is
    often safer);
  - single-replica workloads (usually intentional);
  - requests far above usage (the app has live metrics only, with no history, so
    one reading can't show overprovisioning).

## Inventory (verified 2026-12-11)

- **Attention's finding model, to reuse.** A finding is one object with one or
  more causes, each with a stable, persisted `Type`
  (`backend/refresh/snapshot/cluster_attention.go:65`). Ignore rules suppress a
  type for one object (pinned to its UID), one cluster, or everywhere
  (`cluster_attention.go:75`, `:83`). Selectable types come from
  `AttentionFindingTypes()` (`cluster_attention_policy.go:262`). Findings is a
  typed query facet (`docs/frontend/navigation.md:150-153`).
- **Attention's presentation, to keep separate.** The sidebar badge shows info,
  warning and error counts (`frontend/src/ui/layout/Sidebar.tsx:517-537`, the
  severity list at `:523`), and the table sorts by severity
  (`ClusterViewAttention.tsx:251`). Attention sits in Insights after Overview
  (`navigation.md:73`).
- **Status rules don't fit.** `attentionClassificationRules` matches a row's
  status (`cluster_attention_policy.go:22-41`); a configuration finding is not a
  status.
- **The spec is only available at intake.** Projectors receive the typed object
  and keep only projections: pods keep a `PodSummary` row and a `PodAggregate`
  (`pod_ingest_projector.go:52-80`; `pod_aggregate.go:1-7` calls it "the SINGLE
  place" that reads raw Pod spec). Workloads keep a `WorkloadSummary` row, a
  catalog summary and an object-map node, with no Aggregate half
  (`workload_ingest_projector.go:79-95`). Check results must be computed at
  intake and carried on a bundle half.
- **Workload kinds** sharing one store: Deployment, StatefulSet, DaemonSet, Job
  and CronJob (`namespace_workloads.go:164-173`).
- **Pod ownership.** `PodAggregate.OwnerKey` names a pod's workload, with Job
  pods attributed to the Job (`pod_aggregate.go:88-101`); standalone pods have
  none (`pod_ingest_projector.go:86`).
- **Namespace labels.** The namespace projector keeps the typed Namespace
  (`namespace_ingest_projector.go:31`), so `pod-security.kubernetes.io/*` labels
  are available.
- **What the backend reads today:**
  - requests and limits, summed at intake (`pod_aggregate.go:104`);
  - QoS class and image pull policy, for Details only (`types.go:382`,
    `pods/helpers.go:151`; `types.go:337`, `workloads/helpers.go:159`);
  - `hostNetwork`, for display and IP allocation (`types.go:394`,
    `pod_aggregate.go:56`);
  - no probes: nothing outside tests reads `LivenessProbe` or `ReadinessProbe`.
- **Joins available.** Attention already tracks which Services have endpoints
  (`cluster_attention_services.go:25`, `:167`). PodDisruptionBudgets have a
  resource package (`backend/resources/poddisruptionbudget/`), and node drain
  respects budgets (`nodes/drain_listed_pods.go:102`). Budgets are loaded into
  a generic ingest store (checked in Phase 3).
- **Details** are descriptor-driven (`OverviewRenderer.tsx:1-7`,
  `descriptorRegistry.ts`, `descriptors/`).
- **Security library (decided by John, 2026-12-11).** Security checks use
  `k8s.io/pod-security-admission`, the admission controller's own code; it is
  not a dependency yet.
  - v0.37.4 (published 2026-12-09, per pkg.go.dev) matches the repo's
    `k8s.io/api v0.37.4` (`go.mod:32`). Its go.mod says `go 1.26.0`; the repo
    uses `go 1.27.0` (`go.mod:3`) with Go 1.27.4 (`mise.toml:4`).
  - The module requires `k8s.io/apiserver`, `client-go` and `component-base`
    v0.37.4, among others; the repo already has `apiserver` and
    `component-base` v0.37.4 as indirect dependencies (`go.mod:148`, `:150`).
  - Go compiles only imported packages. The `policy` package's `checks.go`,
    `registry.go` and `check_privileged.go` import only `k8s.io/api`,
    `k8s.io/apimachinery` and the module's own `api` package (read 2026-12-11
    from the v0.37.4 sources). The rest of `policy` and the `api` package's
    imports are [unverified]; `go list -deps` confirms it when the dependency is
    added.
  - API: `NewEvaluator(checks, emulationVersion)`, `DefaultChecks()` and
    `EvaluatePod(api.LevelVersion, *metav1.ObjectMeta, *corev1.PodSpec)
    []CheckResult` (`Allowed`, `ForbiddenReason`, `ForbiddenDetail`), per
    pkg.go.dev. The `api` level and version types are [unverified].

## Checks

### Security (Pod Security Standards baseline, kubernetes.io v1.37 docs)

Rows in each table are in display order, worst first. The order is a proposal
for John to adjust: by how much access a finding gives (Security), how many
other workloads it can hurt (Resources), or how directly users see the failure
(Reliability).

Read through a summarizing fetch; recheck against the page or the library before
building. Container checks cover init and ephemeral containers too.

| Check | Fields | Allowed |
|---|---|---|
| Privileged containers | `securityContext.privileged` | unset or false |
| HostProcess (Windows) | `windowsOptions.hostProcess` | unset or false |
| Host namespaces | `spec.hostNetwork`, `hostPID`, `hostIPC` | unset or false |
| HostPath volumes | `spec.volumes[*].hostPath` | unset |
| Capabilities | `securityContext.capabilities.add` | a fixed default set |
| /proc mount | `securityContext.procMount` | unset or Default |
| Seccomp | `seccompProfile.type` | not Unconfined |
| AppArmor | `appArmorProfile.type`, legacy annotation | RuntimeDefault, Localhost |
| SELinux | `seLinuxOptions.type`, `user`, `role` | container types only; no user or role |
| Sysctls | `spec.securityContext.sysctls[*].name` | a safe set |
| Host ports | `ports[*].hostPort` | unset or 0 |
| Host probes and lifecycle hooks (v1.34+) | `host` in `httpGet`/`tcpSocket` probes and hooks | unset or empty |

Restricted adds more (volume types, privilege escalation, running as non-root,
seccomp required, dropped capabilities); the fetched page was cut off, so its
full list is not recorded here. The library's default checks include them
(`CheckRunAsNonRoot`, `CheckCapabilitiesRestricted`, `CheckRestrictedVolumes`
and others, per pkg.go.dev). Restricted results appear in the view only for
namespaces that declare `restricted`; for every other namespace they appear in
Details only (John, 2026-12-11), since most workloads don't meet restricted
[assumed].

### Resources (per container; init containers excluded)

| Check | Why it matters |
|---|---|
| No memory limit | The container can take its neighbours' memory until the node runs short. |
| No memory request | The scheduler reserves no memory, so the node can be overcommitted. |
| No requests at all (BestEffort) | Evicted first when a node runs short. |
| No CPU request | The scheduler reserves no CPU, and CPU-based autoscaling can't work. |

### Reliability

| Check | Why it matters | Needs |
|---|---|---|
| Bare pod (no owner) | Not recreated after node loss or eviction. | intake only |
| No readiness probe behind a Service | Gets traffic before it's ready, and while broken. | Services that select the pods |
| Several replicas, no PodDisruptionBudget | A node drain can evict every replica at once. | budgets matched to workloads |
| Image tag `latest` or none | What runs depends on when the pod started; Git no longer says what's deployed. | intake only |

## Design

1. **Check templates, not replicas.** Check each Deployment, StatefulSet,
   DaemonSet and CronJob pod template; a Job only when no CronJob owns it; and a
   Pod only when none of those workloads owns it. A Deployment with 50 replicas
   is one finding.
2. **One check function**, in a new backend package, run at intake and by live
   Details, so the view and Details always agree (table/detail parity). At
   intake it keeps the failed check IDs, each with its level and detail, on a
   bundle half; the view keeps only failures at or below the namespace's level.
3. **Joins at serving.** Namespace levels, Service selection and budget
   coverage are joined when findings are built, not stored at intake, so a label,
   Service or budget change needs no re-ingest, only re-evaluation of the
   affected namespace, as with the serve-time metric join.
4. **Namespace level for Security.** The strictest level across the namespace's
   `enforce`, `audit` and `warn` labels, using `<mode>-version` when set
   (changed 2026-12-13: each mode is its own policy, so a pinned version is not
   lost behind a later one; see the architecture doc). A
   namespace that declares only `privileged` gets no Security findings; the other
   categories still apply. An unlabelled namespace is checked against baseline:
   the app treats baseline as good practice, whatever the cluster's admission
   default. No namespace is special-cased: system pods that must run privileged
   in an unlabelled `kube-system` (CNI, kube-proxy, CSI) get findings, and users
   accept each one once (John, 2026-12-11). Measure how many that is on kind and
   a real cluster before release.
5. **Readiness.** A join's findings wait until its store has synced (namespaces
   for Security; Services and budgets for those Reliability checks), so a
   namespace labelled `privileged` never flashes Security findings. A store that
   can't be listed is shown explicitly, and its checks are skipped rather than
   guessed. The one exception: when namespaces can't be listed, every namespace
   is checked against baseline, as an unlabelled one is (John, 2026-12-11), and
   the view says that levels are unknown. Regression tests prove both halves:
   no findings before sync, and findings once synced; and that denied
   namespaces give baseline findings with the notice.
6. **Its own refresh domain.** A cluster-scoped domain with its own query store
   and facets (Category, Check, Kind, Namespace), so Attention's counts and
   badge are untouched. It reuses Attention's cause and ignore model: one
   persisted ignore store, with finding type IDs unique across both views, and
   each view's Ignored list showing its own types.
7. **Fixed order** (severity added by Design 9). The backend's check registry holds the
   categories and checks in display order and publishes them as finding types,
   as Attention publishes its own (`cluster_attention_policy.go:262`). The
   Category and Check filters list options in that order, and the table sorts
   by the worst check each object fails, then by name. Nothing is ranked in the
   frontend.
8. **Design variants first.** Done: John reviewed three Storybook layouts and
   chose the standard filter bar alone (2026-12-11).
9. **Finding cards with severity** (John, 2026-12-12). Each finding is a card
   headed by its check, opening to the affected object's kind and name, why the
   check matters and how to fix it; the same cards serve Details and the
   table's expandable row (John picked "B, cards" from four Storybook variants).
   Severity is fixed per check in the registry (John chose "Add severity"):
   High for baseline Security, Medium for restricted Security, Bare pod, No
   readiness probe, No PodDisruptionBudget, No memory limit and BestEffort, Low
   for the image tag and the memory and CPU requests. Guidance and severity
   reach the frontend through a generated table keyed by check ID, not the
   wire. Built 2026-12-12; contracts in the architecture doc's Presentation
   section.

## Phases

### Phase 1 — Engine, intake-only checks and the view

- Add `k8s.io/pod-security-admission` after reading its release notes; confirm
  with `go list -deps` that only its `policy` and `api` packages and Kubernetes
  modules already in `go.mod` are compiled in.
- The check function with per-check tests against real pod specs: Security
  (through the library's `policy` package), Resources, image tag, bare pod.
- Intake: pod and workload projectors carry failed checks on a bundle half.
- The Best Practices domain: namespace-level join, the template rule, the
  readiness gate, finding types, facets.
- The view, a standard query-backed table, with its Ignored list.
- Kind test clusters: violating samples behind a `workloads.sh` option (a
  privileged DaemonSet, a pod with no requests, a `latest` image, a namespace
  labelled `privileged`).

### Phase 2 — Details

Built as a section of the Details tab, not an Overview descriptor: the
object-details payload carries the joined result for any checked kind, so one
section serves Pod and the five workload kinds.

- A Best Practices section in the Overview descriptors for Pod and the five
  workload kinds, fed by the same check function on the live object, with a
  parity test against the view's causes.
- Below the findings for the namespace's level, the section lists what the
  object would need to meet restricted, when its namespace is below restricted.
  These are not findings: they never reach the view and can't be ignored.

### Phase 3 — Join checks

- No readiness probe behind a Service; several replicas without a budget. First
  confirm how Services and budgets are loaded, and add the readiness gates.
- Built: Services carry their selector on their own Practices half (their
  object-map edges trace EndpointSlices, not the selector); budgets carry theirs
  through the stream descriptor's `PracticesRow`. Both stores joined the
  domain's readiness list. "Several replicas" counts Deployments and
  StatefulSets only, since a drain does not evict DaemonSet pods [assumed
  intent: John has not ruled on DaemonSets, Jobs or bare pods].

### Later, separate decisions

- RBAC risks (service accounts bound to `cluster-admin`, wildcard rules, Secret
  reads across the cluster), together with the "what can this service account
  do?" gap. Identities reads RoleBinding and ClusterRoleBinding object-map
  projections (`cluster-identities.md:11-12`); whether Role and ClusterRole rules
  are loaded is [unverified].
- Namespace checks, such as no NetworkPolicy (data source [unverified]).
- A small Overview card linking to the view.
- Related to Attention, not this plan: count only warnings and errors in the
  sidebar badge, so deliberate states (Scaled to 0, Idle, Suspended) stop
  showing a permanent info count.

## Validation

- Red-first Go and Vitest tests per phase; coverage and complexity on changed
  code; `qc:prerelease`.
- Live check in the native app on a kind cluster with the violating samples
  (John to approve starting the clusters).
