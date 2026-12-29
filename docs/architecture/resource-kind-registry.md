# Resource Kind Registry Contract

Each built-in Kubernetes kind is defined in exactly one place. Every subsystem
that needs per-kind behavior loops a single registry and derives what it needs;
no subsystem spells out kind names for dispatch.

## Agent Contract

- A kind declares itself once: `resources/<kind>/identity.go` (its
  `resourcekind.Identity`) and `resources/<kind>/descriptor.go` (its
  `kindspec.Descriptor`: identity plus every typed facet), registered as one
  entry in `kindregistry.All`.
- Dispatch comes only from that entry. If a dispatch path forces you to name a kind
  elsewhere, fix the generic mechanism. A new kind also needs a row in each data table
  below that applies to it; the
  [add-resource skill](../../.agents/skills/add-resource/SKILL.md) has the steps.
- Registry-driven surfaces: object catalog (ingest collection and sinks),
  resource-stream, snapshot stream-summary, object-map (collectors + edges), App
  bindings + generated detail dispatch, response-cache invalidation, container-log
  targets (`kindregistry.LogTargets`), and the frontend kind facets table.
- Frontend kind facets: `go generate ./backend` writes
  `frontend/src/shared/kinds/kindFacets.generated.ts` (`internal/genkindfacets`)
  with one row per registered kind. It carries every per-kind decision the
  frontend makes: panel tabs (`Panel`), the logs source (`Logs` /
  `Panel.NodeLogs`), the metrics domain (`Metrics`), action eligibility, object-map
  support, the list domain (`Stream.Domain` or `ListDomain`), and display names
  (`Display`). The frontend reads it through `shared/kinds/kindFacets`:
  `lookupKindFacets` (exact group, a served version, kind in any case) for
  behavior, `lookupKindMetadata` (group and kind) for display names and list
  navigation. Never add a frontend per-kind table or kind-name branch; add or
  change the facet. Sections that read a DTO because of a facet are mapped types
  over `DetailTypesWhere<…>`, so TypeScript rejects a missing or stale accessor.
  Display-only frontend tables (badge colors, Overview layouts) are the
  exception and stay presentation.
- `resourcekind.Identity` is a dependency-free leaf that imports nothing else in
  the repo, so `resourcecontract` and every kind package use it without import
  cycles. Do not add repo imports to it.
- The descriptor vocabulary (`backend/kind/*`) is consumed backend-wide and
  aggregates facets from catalog, streaming, object-map, detail, and operations,
  so it sits above all of them: it must not live under, or depend on, a
  consuming subsystem such as `refresh/`.
- `builtin-resource-identities.json` and `kindregistry.All` are contracts:
  unknown or duplicate entries fail a test, never degrade silently.
- `CatalogSource` is the catalog-participation boundary. `CatalogNone` keeps
  high-churn or separately managed kinds such as Event out of the general object
  catalog while their detail binding, cache invalidation, and other facets stay
  registry-driven.

## Package Families

Keep the two families distinct. `backend/resourcemodel` (refs, status, facts,
links) is a separate concern: [shared-resource-model.md](shared-resource-model.md).

- **Identity & contract** — what kinds exist.
  - `backend/resourcekind`: the shared `Identity` leaf (group/version/kind,
    resource, scope).
  - `backend/resourcecontract`: aggregates per-kind identities into the
    authoritative `BuiltinResources` table, authored alongside
    `builtin-resource-identities.json`.
- **Descriptor vocabulary** (`backend/kind/`) — how each kind behaves.
  - `kindspec`: the per-kind `Descriptor`; `kindregistry`: `All`.
  - `logspec`: the container-log target a kind declares (`Descriptor.Logs`):
    how to find its pods and the watch that follows them. A leaf, so kind
    packages and `internal/containerlogs` share it.
  - `streamspec`, `streamrows`: streaming row descriptor and row DTOs.
  - `objectmapnode`, `objectmapspec`, `objectmap`: object-map collector, edge
    declarations, and neutral node status/action facts.

## Sanctioned Exceptions

A subsystem may name a kind only when the kind name *is* the data, not a
dispatch shortcut: cross-kind relationships (e.g. a workload→ConfigMap edge),
the kinds that stream through their own paths instead of a stream descriptor
(listed at `TestStreamDescriptorKindsDoNotDrift`), Go type switches over shared
leaf types, tests, and data tables such as these:

- `BuiltinResources` and `builtin-resource-identities.json`, which a test keeps equal;
- `refresh-domain-contract.json` and the domain that serves the kind's table;
- the permission lists in `refresh/domainpermissions/spec.go`, `permissionSpecs.ts`, and
  `objectaction/catalog.go`;
- the kinds a Best Practices check (`bestpractices/checks.go`) or an Attention rule
  (`refresh/snapshot/cluster_attention_policy.go`) applies to;
- `streamingResourcePriority` in `objectcatalog/service.go`.

Dispatch by kind name anywhere else violates this contract. Scale,
restart, rollback, and port-forward are descriptor facets, so they never name a
kind; only a Helm release's rollback has its own branch.

`resourcemodel`'s RBAC and Gateway helpers name kinds on purpose. Every kind
package imports `resourcemodel`, so it cannot import theirs, and passing in each
related kind's `Identity` makes `role` and `rolebinding` import each other.

## Starting Points and Proof

- Identity leaf: `backend/resourcekind/identity.go`; built-in table:
  `backend/resourcecontract/builtin_resources.go`; descriptor shape:
  `backend/kind/kindspec/descriptor.go`; registry:
  `backend/kind/kindregistry/registry.go`; representative kind:
  `backend/resources/deployment/{identity,descriptor}.go`.
- The registry, identity-sourcing, drift, and facet-agreement tests keep each dispatch
  surface registry-driven. `backend/internal/genkindfacets/render_test.go` pins every facet
  for every kind.
