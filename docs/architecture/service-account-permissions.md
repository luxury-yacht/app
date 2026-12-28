# Service Account Permissions

A service account's Details has a **Permissions** section that answers "what
can this account do, and why?". It shows what RBAC grants the account, never
the outcome of a request: other authorizers can allow more, and admission and
Pod Security still decide what is accepted. It is read-only, it never
impersonates, and it never asks a SubjectAccessReview.

## Resolver

`backend/rbacaccess` is a pure resolver with no client calls.

- A binding applies when it names the account, the account's username
  (`system:serviceaccount:<ns>:<name>`), or one of the groups every service account is in.
  It counts once, through its most specific subject.
- A RoleBinding grants only in its own namespace, even when it names a ClusterRole, so
  non-resource URLs and cluster-scoped resources are left out. The one exception is
  Kubernetes' own: a RoleBinding can grant access to its own Namespace object.
- Wildcards, resources the catalog has not discovered, and name restrictions are kept as
  the role states them. A grant reached twice counts once.
- `Grant.Default` marks only the built-in discovery ClusterRoles granted through
  `system:authenticated`. Any other `system:authenticated` grant is a real grant.
- A binding whose role is missing, unreadable, or not loaded is returned as a problem,
  never dropped.

## Serving

`backend/refresh/snapshot/object_permissions.go` joins the section into
object details at serve time, for the ServiceAccount GVK only.

- **Bindings** come from the ingest-owned projections that
  [Identities](cluster-identities.md) reads, so there is no extra LIST. Only synced,
  readable partitions supply them, and each source reports whether it is ready, syncing,
  or unreadable, per namespace when a
  [namespace scope](namespace-scope.md#the-source-scope-rule) is set.
- **Roles** are read live, one GET per distinct role, under the details header's
  optional-read deadline. Only a NotFound that names the requested role means missing, and
  a denial means unreadable. Anything else leaves the grants unknown.
- **Freshness:** a change to any binding, role, or the discovered API surface rings every
  open service account Details, because a change can reach any account through its groups.
- The section's `bindings` are the only source for the Overview's binding rows; the Details
  DTO lists none.

## Presentation

- A gap never reads as "no permissions": every source that is syncing, unreadable, or
  scoped, and every role problem, gets a notice. "No grants" shows only when every source
  is ready and unscoped and every role problem is a missing role.
- Default grants are counted apart and folded at first.
- The Overview's binding rows list only bindings that name the account itself. Group
  bindings appear only in Permissions.

`test/kind/workloads.sh install <env> --service-account-permissions` installs a live
sample ([kind clusters](../workflows/kind-clusters.md)).
