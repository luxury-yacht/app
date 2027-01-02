# Cluster Identities

Identities is a cluster-scoped view of User and Group subjects observed in
readable RoleBindings and ClusterRoleBindings. ServiceAccounts are excluded (they stay in
the RBAC tables). It is not an account directory and never infers group membership
or effective access.

## Data and identity

- `backend/refresh/snapshot/cluster_identities.go` derives rows from the
  ingest-owned RoleBinding/ClusterRoleBinding object-map projections and their
  canonical subject links. No extra LIST/watch, catalog inference, or frontend
  join.
- Subject key = `clusterId`, kind, exact name. Names are opaque and
  case-sensitive. Subjects have no namespace field, filter, or sort.
- The Details predicate is a JSON array `[clusterId, kind, name]`, which the backend
  decodes and compares exactly, because Go and JavaScript escape JSON differently.
- Subject rows are not Kubernetes object rows. `bindings` carries complete
  resource references, each with its projected role reference when available.
  Duplicate subjects within a binding count once.
- Grant scope is the RoleBinding's namespace or the ClusterRoleBinding's
  cluster-wide scope; it never describes the role's rules.

## Queries and freshness

- The `cluster-identities` domain is a Query Backed Static table over the shared backend
  query envelope. It has no custom metadata columns: subjects have no labels or
  annotations.
- The raw source revision fingerprints the complete subject set, its provenance, and the
  source coverage before filtering and paging, so the export walker rejects mixed-source
  results.
- Admission accepts either readable binding source; ServiceAccount permissions
  and readiness never affect coverage. An unavailable or pending namespace makes totals and
  facets partial even when it contributes no rows.
- Diagnostics uses the `cluster.identities` feature with only the two cluster-wide binding
  `list` checks.
- Projectors and notification sinks register before ingestion starts. Intake
  commits retained projections before it notifies the snapshot invalidator and
  subscribers. A binding with only a deletion timestamp stays.

## Identity panels

- User and Group names open read-only identity panels on the shared panel, directory, tab,
  and table components. The `identity` tab target holds only `clusterId`, subject kind, and
  exact name; it never invents a GVK. ServiceAccounts keep resource panels.
- A visible panel watches its exact subject in `cluster-identities`. The backend
  shares the selector with other queries and publishes only that subject's page
  to this panel. The destination of a transfer takes the lease again. Closing
  the panel releases its watch without evicting other readers.
- The panel shows direct bindings and their grant scopes, in Local Partial mode when
  coverage is incomplete. An identity removed from all bindings stays open with an empty
  list. No YAML, mutations, group membership, or effective permissions.
