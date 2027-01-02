# Object Map Contract

The object map shows how Kubernetes objects relate. It is the scoped snapshot domain
`object-map`, not a detail service or a stream. The backend owns identity and
relationships. The frontend owns visibility, layout, rendering, and interaction.

## Rules

- Maps are single-cluster and cluster-prefixed. Openable nodes keep complete refs through
  every action.
- Relationships come from backend resource semantics or catalog-safe identity
  ([links](../architecture/shared-resource-model.md#links)), never from a kind or name
  guess. Partial, stale, external, or deleted identity stays display-only.
  When an owner or target reference provides a UID, a same-name replacement
  cannot inherit that link. Name-based targets without a UID still resolve
  by their declared identity.
- Fix a missing node, ref, or edge in the backend graph, never with a frontend label or a
  renderer patch.
- Filters, collapse, layout, and age text never change backend identity or relationships.
- Kind selection distinguishes `all` (kinds found later too), `some`, and `none` (an empty
  map).
- Truncation and permission warnings stay visible below the canvas, also on an empty map. A
  truncated map never presents its counts as the whole scope.
- Debug snapshots describe the backend graph, the visible graph, and the renderer
  separately.
- User-facing text says Objects and Links.

## Ownership

- Builder: `backend/refresh/snapshot/object_map*.go`. Links and facts:
  `backend/resourcemodel`. Frontend: `frontend/src/modules/object-map`, and the Map tab in
  `modules/object-panel`.
- Map support is per group, version, and kind, declared once by the registry's collectors
  (`kindregistry.ObjectMapIdentities`). The frontend gate and the permission list derive
  from it. A custom resource that shares a built-in kind's name gets no map.
- The other map seed is the app's synthetic Helm release (`object_map_helm.go`). A Flux
  `HelmRelease` gets no map.
- Declare collectors and relationships in the kind's descriptor. Shared edges go in
  `backend/kind/objectmapspec`, so a kind's edge code never imports another kind package or
  the snapshot package.
- Kinds register node projectors before reflectors start, or the first intake has no map
  data.
- The builder uses the snapshot's bounded, concurrent access checks. Respect
  each source's LIST and WATCH grants in the exact namespace, including
  catalog lookups. Repeated identical graph payloads reuse the rendered layout.
- Collected records are the only source of their fields. The catalog supplies only objects
  the map does not collect, looked up on demand. A build never copies the whole catalog.
- Measure build changes with `BenchmarkObjectMapBuild` (`wails3 task qc:benchmark`). The
  budget is under 100 ms per build at 10k Pods.

## Relationships

- **Links are only relationships Kubernetes itself keeps; none is inferred.** A Service
  reaches Pods only through its EndpointSlices, as traffic does, so a Pod it selects that is
  not an endpoint has no link from it. PodDisruptionBudgets and NetworkPolicies select
  Pods. Nothing links any of these to a workload.
- Every link between two objects on a map is drawn, even when another path implies it.
- RoleBindings and ClusterRoleBindings share one `grants` and `binds` projection. A
  ServiceAccount subject without a namespace uses the binding's. User and Group subjects
  stay display-only facts.

## Membership

For an object's map, one rule decides what it contains, and nothing else changes it.

- **An object is on a map if and only if links that all point the same way connect it to the
  seed:** away from it (what it uses or contains) or toward it (what uses or contains it).
  Paths never turn around.
- The same rule drives click highlight and the prune after ReplicaSet collapse
  (`collectLineage`).
- The node cap is the only bound, nearer objects first, and the banner says when it was
  reached. There is no depth limit and no exception for a kind or link.
- So a Deployment's map is its owner chain, what its Pods use, and its HPA. A Pod's map adds
  what acts on the Pod: its EndpointSlice with the Service and Ingress in front, and the
  PDB and NetworkPolicy that select it.
- A map leaves out what is only reached by turning around. Open that object's own map:
  - Services, EndpointSlices, Ingresses, PDBs, and NetworkPolicies on a Deployment's map;
  - an EndpointSlice's other endpoints, and their workloads, on a Pod's map;
  - RBAC that binds a dependency, and a binding's subjects on a Role's map;
  - a route's backends on a Gateway's map.
- **Namespace map:** every object in the namespace of a kind the map collects (no custom
  resources, ResourceQuotas, LimitRanges, or Events), plus the collected cluster-scoped
  objects the rule reaches from them through cluster-scoped objects. Over the cap, objects
  with a link rank first. Known gap: they are then kept in kind order, so when the linked
  objects alone pass the cap, chains can lose members.
- **Helm release map:** exactly the objects its rendered manifest names, and their links.
  What controllers create from them stays off, and there is no release card.
  - Objects match by group, kind, namespace, and name, so a chart that names an older
    served version still finds the live object.
  - An object the cluster confirms it does not have is a display-only missing node, with no
    actions. Absence is confirmed only when this build read the kind completely. A kind
    that is denied or still loading, a namespace outside the scope, or an unserved version
    is a warning, never a missing node.
- The payload is what the map shows before the view controls: Kind filter, link toggles,
  ReplicaSet collapse, and search. The frontend adds no relationship rules.

## Layout and interaction

- Linked objects sit in columns that follow their links, with the seed in column 0. Objects
  without a link form their own block, and never move the linked ones.
- Every wheel gesture zooms around the pointer, and dragging the background pans. Both turn
  off auto-fit. The map registers no G6 wheel behavior, or a wheel would also pan.
- Dragging an object pins it under every Kind filter while it stays on the map, until
  **Reset layout** or the map closes.
- Enter in search centers a match, and repeats cycle through them.
- The canvas menu uses the shared resource-action controller. Partial objects,
  missing objects, and kinds the map does not collect offer no menu actions.
- **Open Map** needs a validated complete ref. **Go to Table View** (Alt-click) opens the
  resource's namespace and table and requests focus for the same ref. A query-backed table
  can use it to find an object outside the loaded page.

## Validation

- New edge semantics need backend tests. Filtering, collapse, selection, and renderer
  changes need object-map Vitest tests, and visual changes are checked in the app.
- RBAC changes cover namespace and object scopes, same-name objects in different
  namespaces, both RoleBinding role kinds, ServiceAccounts in other namespaces, and denied
  permissions
  ([`object_map_rbac_test.go`](../../backend/refresh/snapshot/object_map_rbac_test.go),
  [`ingest_projectors_test.go`](../../backend/refresh/system/ingest_projectors_test.go)).
  Test the table's Open Map and the panel's Map tab separately.
- To measure projection coverage through snapshot or ingest tests, add the kind packages
  with `-coverpkg`.
