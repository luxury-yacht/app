# Service account permissions

Temporary plan (2026-12-13). Move any durable contract into its owning doc
before deleting this file.

Status: Phase 1 built (2026-12-13) except the live check in the native app on
kind, which waits for John to approve starting a cluster. Built: the resolver,
the object-details joiner, the section (after three design rounds: a box per
scope with a count, labelled Binding / Role / Bound to rows, and `resource/name`
rows for named objects), the Overview link switch with the live binding LISTs removed, and the
`--service-account-permissions` kind sample. The durable contract is in
[service-account-permissions.md](../architecture/service-account-permissions.md);
"What exists today" below describes the code before Phase 1. Phase 2 stays
deferred.

## Goal

Answer "what can this service account do, and why?" inside the app. Today users
leave for `kubectl auth can-i --list --as=system:serviceaccount:<ns>:<name>`,
which needs permission to impersonate, or for RBAC plugins such as rakkess or
rbac-tool [unverified: plugin names from general knowledge]. Typical moments:
a pod gets a 403, a security review asks whether an account is too powerful, or
someone is about to change a binding.

The feature is read-only. Fixes go through the user's IaC.

## What exists today

- **Service account Details lists bindings that name the account directly.**
  It lists RoleBindings in the account's own namespace and all
  ClusterRoleBindings live on each fetch
  (`backend/resources/serviceaccount/details.go:41-43`). The relationship index
  matches only `Kind: ServiceAccount` subjects
  (`backend/resourcemodel/relationship_index.go:129`, `:151`). Three gaps:
  1. **Group grants are missed.** Bindings to `system:serviceaccounts`,
     `system:serviceaccounts:<ns>` or `system:authenticated` also grant the
     account access; nothing matches them.
  2. **RoleBindings in other namespaces are missed.** A RoleBinding in
     namespace B can name an account from namespace A [general knowledge of
     RBAC], but only the account's own namespace is listed (`details.go:42`).
  3. **Denied lists look empty.** A failed list is logged and returns nil
     (`details.go:57-73`), so the panel shows no bindings instead of saying it
     couldn't read them.
- **Role and ClusterRole Details have a Permissions section.** It shows one row
  per resource with every verb as a risk-coloured chip
  (`frontend/src/modules/object-panel/components/ObjectPanel/Details/DetailsTabRBACRules.tsx:1-10`),
  built by `buildPermissionRows`
  (`.../Details/rbacPermissionRows.ts:9-26`, `:74`). The rules come from the
  live role read (`backend/resources/role/details.go:64`).
- **Role table rows keep only a rule count**
  (`backend/resources/role/streamsummary.go`, via `RBACRuleSummary`).
- **Bindings are already loaded by ingest.** Their object-map projections keep
  each subject (ServiceAccount with its namespace, User, Group) and the role
  reference (`backend/resourcemodel/rbac_helpers.go:126-153`,
  `backend/resources/rolebinding/objectmapedges.go`). Identities builds its rows
  from those projections with no extra LIST
  (`docs/architecture/cluster-identities.md:11-14`), and each source carries its
  own permission state and readiness
  (`backend/refresh/snapshot/cluster_identities.go:103-113`).
- **RoleBindings follow the namespace scope.** With a scope set, only scoped
  namespaces are loaded (`docs/architecture/namespace-scope.md:3-7`).
- **Details can already join ingest-backed data.** The object-details builder
  joins the Best Practices index into Details through a joiner on the builder
  (`backend/refresh/snapshot/object_details.go:119-125`, `:207-225`).
- **Optional Details reads share a 2-second deadline**
  (`backend/object_managed_by.go:28-31`), and `backend/internal/parallel`
  provides `RunLimited`.
- **The app checks only its own access** (SelfSubjectAccessReview,
  `backend/capabilities/service.go:94-200`). Nothing in the backend uses
  SubjectAccessReview or impersonation.
- **Identities stays as it is.** It "never infers group membership or effective
  access" (`docs/architecture/cluster-identities.md:6-7`); this plan doesn't
  change that.

## Target

A **Permissions** section in service account Details:

- **One merged table:**
  - Resource (with API group), or the URL for non-resource rules.
  - Verbs, with the same chips the role section uses.
  - Where: the namespaces, or Cluster-wide.
  - Granted by: links to the binding and the role.
- **Group grants say so**, for example "via `system:serviceaccounts:prod`".
- **Default grants are folded.** The discovery roles every signed-in identity
  gets go under one collapsed "Every signed-in identity" group, so they don't
  bury the real grants (John, 2026-12-13).
- **Notices, never silent gaps:**
  - "Granted by RBAC": other authorizers can allow more.
  - Partial: names the namespaces whose RoleBindings are outside the scope or
    can't be read.
  - A binding to a role that doesn't exist grants nothing and is shown as such.
  - A role whose rules can't be read is shown as unreadable.
  - Still syncing: shown before the binding stores are ready, never "no
    permissions".
- **Permissions, not outcomes.** A line says that admission and Pod Security
  still decide whether, for example, a created pod is accepted.

## Non-goals

- **No impersonation, ever.** It needs one of the most powerful permissions.
- **No "who can do X?" view** (reverse lookup). It's in Later.
- **No Users or Groups.** Extending this to Identities would reverse that doc's
  rule, so it's in Later as John's call.
- **No risk findings.** RBAC risk checks belong to Best Practices' Later list
  and can reuse this resolver.
- **No RBAC editing.** Changes go through IaC.

## Design

1. **A pure resolver in its own backend package** (name decided in Phase 1, for
   example `backend/rbacaccess`). It takes the subject, the bindings (subjects,
   role reference and namespace) and the roles' rules. It returns the grants:
   each rule with its scope, binding, role, and whether it came directly or
   through a group. It also returns problems: missing roles and unreadable
   roles. It makes no client calls, so table tests cover it, and Best Practices
   risks, a who-can view or Identities can reuse it later.
   - **Matching:**
     - a `ServiceAccount` subject, with a RoleBinding's own namespace as the
       default, as the index already does (`relationship_index.go:132-135`);
     - a `User` subject named `system:serviceaccount:<ns>:<name>` [general
       knowledge: the account's username];
     - the groups `system:serviceaccounts`, `system:serviceaccounts:<ns>` and
       `system:authenticated`.
   - **Scope:** a RoleBinding grants inside its own namespace, even when it
     refers to a ClusterRole. A ClusterRoleBinding grants everywhere.
   - **Exact rules:** wildcards, subresources such as `pods/exec`,
     `resourceNames` limits and non-resource URLs are kept as written.
   - **Aggregated ClusterRoles:** their stored `rules` are read as they are,
     because Kubernetes writes the combined rules into the role [assumed;
     Phase 1 confirms on kind].
2. **Bindings come from the ingest projections Identities uses.** That brings
   cross-namespace RoleBindings, group subjects, permission state, readiness
   and the namespace scope with no new LIST.
   - Rejected alternative: widening the live lists in service account Details.
     That would mean a cluster-wide RoleBinding LIST on every Details poll,
     repeating what ingest already loads and ignoring the scope and readiness.
3. **Roles' rules come from live GETs.** Each distinct Role or ClusterRole the
   matching bindings name is read in parallel when Details is served, under the
   shared optional-reads deadline. A 404 means the role is missing; a denial
   means unreadable; a timeout means not loaded. The number of reads is the
   number of distinct roles, usually small [assumed]. Keeping rules in ingest is
   left for the who-can view, which needs every role anyway.
4. **The join sits next to Best Practices.** A permissions joiner on
   `ObjectDetailsBuilder` runs only for ServiceAccounts and adds the section to
   the Details payload. The frontend gets the type from generated TS.
5. **One source for the panel's binding links.** The Overview's RoleBindings
   and ClusterRoleBindings links (`backend/resources/serviceaccount/dto.go:23-24`)
   come from the same grants, so the panel can't disagree with itself. The live
   binding lists in `serviceaccount/details.go` are then removed; the pod list
   for Used By stays. This also fixes gaps 2 and 3 for those links (John,
   2026-12-13).
6. **Frontend reuses the role section.** It reuses `buildPermissionRows` and
   the verb chips, with rows extended by Where and Granted by. Show 2–3
   Storybook layouts and let John pick before building it.

## Phases

### Phase 1: Permissions section

- Resolver and its table tests: direct, cross-namespace RoleBinding, each group,
  the username form, ClusterRole through a RoleBinding (namespace scope only),
  missing role, wildcard, `resourceNames`, non-resource URL, a grant reached
  twice counted once.
- Join with real stores: still syncing, a denied binding source, a scoped
  cluster, a role GET that fails or times out.
- Storybook layouts, John's pick, then the section, with tests that each
  Granted by link opens the right panel and each notice shows.
- Switch the Overview binding links to the same source and remove the live
  binding lists.
- A kind sample behind a `test/kind` option: an account bound from another
  namespace, through a group, and to a missing role.

### Phase 2 (deferred): one exact check

John left this out for now on 2026-12-13; decide after Phase 1 ships.

- A "Check" box using SubjectAccessReview: "can this account `<verb>`
  `<resource>` in `<namespace>`?". It asks every authorizer, so it's exact.
- It's shown only when the user may create SubjectAccessReviews, through the
  existing capability checks.

### Later, separate decisions

- RBAC risk checks in Best Practices: bound to `cluster-admin`, wildcard rules,
  cluster-wide Secret reads, `escalate`/`bind`/`impersonate`, `pods/exec`.
- A "who can do X?" view, which would keep role rules in ingest.
- Users and Groups in Identities; this reverses the "never infers effective
  access" rule.

## Validation

- Red-first Go and Vitest tests; coverage and complexity on changed code;
  `qc:prerelease`.
- Live check in the native app on kind with the samples; John approves starting
  the cluster.
