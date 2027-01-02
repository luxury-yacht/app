# Resource facts and derived views

## Scope and acceptance

Each cluster's owned reflectors project an object at intake. The catalog retains
existence and discovery authority. Each fact type declares a typed reader, writer
and spill codec together. A kind's facts support independent views with
no private consumer fields on the record. Metrics still join at read time. Keep
the existing exemption for stripped Namespace objects. Do not retain Pod,
Secret or ConfigMap objects or add watches for a join.

Ingest owns source dependencies and publishes derived Pod changes through
normal target-store mutations. The Pod view follows direct ReplicaSet and Job
references. The visible workload index follows metrics attribution. Changes
notify both affected scopes. Incremental views maintain endpoint counts for
Services and autoscaler counts for workloads. A source sink never acquires a
second store lock. Permission-filtered restore must reconcile missing or
changed sources before serving.

## Focused checks

- **Passed** for initial, late, changed, replaced and deleted owners. Before
  implementation, the new system tests observed zero change signals after a
  reassignment and found a Pod under a replacement object's UID. Both now pass.
  The tests drive real stores and subscriptions with Kubernetes API clients
  faked. Snapshot tests also compare late and initial projection, keep Job usage
  on the Job, and verify both Job and CronJob scopes.
- **Passed** for spill, relist, permission loss and cleanup. The re-warm tests
  drive real client-go reflectors against the local test API. The restore test
  uses a denied ReplicaSet permission and verifies the persisted Pod loses
  its Deployment relationship without a watch event. The ingest and system
  suites cover canceled permission review, reflector shutdown and the
  generation stop barrier. The spill schema changes to 6 so older projections
  require a fresh LIST.
- **Passed** for facts that a sample object does not populate. The restore test
  first failed when spill registration relied on a sample projection. The
  declaration now registers the payload independently.
- **Passed** for endpoint and autoscaler additions, reassignments, deletions,
  shared targets, relists and resumed watches. Both production query tests
  failed with their dependencies disconnected. They pass with the views
  registered on the production manager and the API served by a local fixture.
  Runtime access tests check each namespace independently. They cover
  retaining access to a Service or workload while losing the right to read
  its EndpointSlices or autoscalers. A cached workload page drops both the
  revoked status and any row the caller can no longer read.
- **Passed** for dependent views. The snapshot, ingest, resource stream, system
  and Pod resource suites pass, including graph immutability, identity and
  binding permissions, namespace health, workload usage, template checks,
  live details and Service and budget selection. Best Practices survives a
  spill and resumed watches. The catalog, kind, best-practice, ConfigMap,
  Secret, HPA, ResourceQuota and PodDisruptionBudget packages also pass.
  These suites use fixtures and local APIs.
- **Passed** under the Go race detector for targeted ingest, snapshot and
  system tests covering ownership, spill, graph enrichment, identities,
  permission joins and Best Practices.
- **Measured** with `BenchmarkPodIngestStoreRetainedHeap` on 10,000 mixed
  Pods, minimum retained bytes per Pod in three iterations on darwin/arm64.
  Both indexes cost 3,628 B/Pod including the stored observation. The workload
  index alone costs 3,526 B/Pod and no index costs 3,431 B/Pod. This isolates
  Pod storage and excludes the source stores, worker and application heap.
- **Passed** local gocognit at 12 for changed production functions. The file
  scan also reports the untouched `workloadTableQueryAdapter` at 13.
- See the [migration record](migration.md) for integrated coverage, release
  checks and the native Kind exercise.
