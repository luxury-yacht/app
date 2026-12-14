# Service Account Permissions

A service account's Details has a **Permissions** section that answers "what
can this account do, and why?". It shows what RBAC grants the account, never
the outcome of a request: other authorizers can allow more, and admission and
Pod Security still decide what is accepted. It is read-only, it never
impersonates, and it never asks a SubjectAccessReview.

## Resolver

`backend/rbacaccess` is a pure resolver with no client calls.

- **Matching:** a binding applies through one of these subjects:
  - a `ServiceAccount` subject, defaulting to the RoleBinding's own namespace;
  - a `User` named `system:serviceaccount:<ns>:<name>`;
  - the groups `system:serviceaccounts`, `system:serviceaccounts:<ns>` or
    `system:authenticated`.

  A binding counts once, through its most specific subject. Matches are
  sorted by binding kind, namespace and name before they reach the Overview.
- **Scope:** a RoleBinding grants only in its own namespace, even when it names
  a ClusterRole. It excludes non-resource URLs and checks the API group and
  parent resource against the catalog to exclude cluster-scoped targets.
  A ClusterRoleBinding grants cluster-wide.
- **Namespace objects:** Kubernetes looks up RoleBindings in the named
  Namespace for core `namespaces`, `namespaces/status` and `namespaces/finalize`.
  The resolver limits those targets to the binding's own Namespace, subject
  to the role's `resourceNames`. It drops collection verbs (`list`, `create`
  and `deletecollection`) from those targets alone.
- **Rule fidelity:** the resolver preserves wildcards, undiscovered targets
  and the role's other name restrictions. A grant reached twice counts once.
- **Defaults:** `Grant.Default` marks only grants of the built-in
  discovery ClusterRoles (`system:basic-user`, `system:discovery`,
  `system:public-info-viewer`) made through `system:authenticated`. Any other
  `system:authenticated` grant is a real grant.
- **Role problems:** a binding whose role is missing, unreadable or not loaded
  grants nothing that could be read. It is returned as a problem with its
  bindings, not dropped.

## Serving

`backend/refresh/snapshot/object_permissions.go` joins the section into
object details at serve time, for the ServiceAccount GVK only.

- **Bindings** come from the ingest-owned RoleBinding and ClusterRoleBinding
  object-map projections that [Identities](cluster-identities.md) reads, so
  there is no extra LIST. Coverage takes Identities' runtime access check, the
  partitions' readiness and the
  [namespace scope](namespace-scope.md#the-source-scope-rule). Only synced,
  readable partitions supply bindings. Scoped RoleBindings require confirmed
  LIST and WATCH access in that namespace. Each source reports its state:
  - `ready`, `syncing` or `unreadable`;
  - with a scope set, the scoped namespaces and which of them are unreadable
    or still syncing.
- **Roles** are read live, one GET per distinct role. After the primary
  object read, header metadata and the permissions join run concurrently.
  The binding review and role GETs share the header's
  `ObjectDetailsOptionalReadsTimeout` deadline. Only a Kubernetes NotFound
  identifying the requested group, resource and name means missing. A denial
  means unreadable. Other errors, including ambiguous 404s and timeouts,
  leave grants unknown.
- **Freshness:** RoleBinding, ClusterRoleBinding, Role and ClusterRole store
  changes ring every open service account Details through a debounced doorbell.
  A change can reach any account through its groups. Changes to the discovered
  API surface also refresh open accounts to pick up resource scopes.
- **Details LISTs no bindings.** The ServiceAccount Details DTO keeps only the
  pods that use the account. The Overview's binding rows come from the
  section's `bindings`, so the panel has one source.

## Presentation

`ServiceAccountPermissionsSection.tsx` groups grants by where they apply:
Cluster-wide first, then each namespace. Each scope is its own box (the shared
`OperatorCard`) with a Cluster or Namespace chip (namespace boxes add the
namespace's name), how many bindings and permissions it holds, and a line
saying where its grants apply.
Inside, above its rules, each grant has labelled Binding, Role and Bound to
rows. The binding and role links carry their kind and namespace/name, and
Bound to names the account or the group it matched through.

- Rules use the verb chips that Role Permissions also uses.
- A grant limited to named objects shows one row per object. The Resource
  column uses the Role table's name marker style to distinguish a pod called
  `log` (`pods [name: log]`) from the `pods/log` subresource. Within one binding,
  rules naming the same object of the same resource and API group contribute
  their verbs to one row counted once.

- Default grants fold under a "Show default permissions" toggle with the
  sidebar's caret on its right (it reads "Hide default permissions" while
  open), closed at first. Open, they show in a box like a scope's, starting
  with a count of permissions and built-in bindings.
- Notices replace silent gaps:
  - syncing, unreadable or scoped sources;
  - missing, unreadable or not-loaded roles, linking the role and its
    bindings.

  "No grants" shows only when every source is ready and unscoped and every role
  problem is a missing role.
- The Overview's Role Bindings and Cluster Role Bindings rows list only
  bindings that name the account directly or by its username. Group bindings
  appear only in Permissions.

## Regression coverage

- `backend/rbacaccess/rbacaccess_test.go`: each subject form, one count per
  binding, scope, exact rules, non-resource URLs, repeated grants, role
  problems and default grants.
- `backend/refresh/snapshot/object_permissions_test.go`: the role-read states,
  source coverage, the join for ServiceAccounts only, and RBAC change rings.
- `backend/refresh/system/service_account_permissions_test.go`: production
  stores through ingest, before sync, a denied binding source and a scoped
  cluster.
- `backend/resources/serviceaccount/details_test.go`: a Details read gets the
  account and lists pods only.
- `ServiceAccountPermissions.test.tsx` uses the full-app harness. It covers
  where-grouping, scope counts, the labelled facts with kinds, named object rows, links
  that open panels, folded defaults, each notice, each role problem, and the
  Overview binding rows.
- `test/kind/workloads.sh install <env> --service-account-permissions`
  installs a live sample ([kind clusters](../workflows/kind-clusters.md)).
