---
name: permissions-capabilities
description: Work on Luxury Yacht RBAC permission checks, capability descriptors, permission-denied diagnostics, object action availability, YAML/edit/delete/scale/restart gating, and capability tests
---

# Permissions And Capabilities

Read only the contracts the change selects; follow further links when the changed
path crosses that boundary.

| Change | Read |
| --- | --- |
| RBAC checks and capability policy | [evaluators](../../../docs/architecture/ownership.md#add-a-permission-requirement), [permissions](../../../docs/architecture/permissions.md) |
| Object actions, eligibility and execution | [shared action path](../../../docs/architecture/ownership.md#add-an-object-action), [action rules](../../../docs/architecture/permissions.md#object-actions) |
| Object identity, reference construction or resolution | [shared-resource-model](../../../docs/architecture/shared-resource-model.md#identity) |
| Permission-denied domains, stream gates or readiness | [refresh-system](../../../docs/architecture/refresh-system.md#permission-and-readiness), [fail-fast contract](../../../docs/architecture/namespace-scope.md#fail-fast-contract-for-denied-domains) |
| Namespace-scoped identities, check scope vs source scope | [namespace-scope](../../../docs/architecture/namespace-scope.md#the-source-scope-rule) |
| Permission diagnostic surfaces | [refresh-system](../../../docs/architecture/refresh-system.md#diagnostics-surfaces) |

## Entry Points

- Backend: `backend/capabilities`, `backend/resource_gateway_permissions.go`,
  `backend/resource_permission.go`, `backend/runtime_setting_policies.go`
  (`PermissionFetchPolicy`), `backend/refresh/permissions/resource_requirement.go`,
  `backend/refresh/snapshot/permission.go`,
  `backend/refresh/system/registrations.go`,
  `backend/refresh/system/permission_gate.go`,
  `backend/refresh/resourcestream/projection_descriptors.go`.
- Backend action/operation services: `backend/resources`,
  `backend/object_yaml*.go`, `backend/portforward*.go`,
  `backend/shell_sessions.go`.
- Frontend: `frontend/src/core/capabilities` (incl. `permissionFeatures.ts`),
  `frontend/src/shared/actions/objectActionPolicy.ts`,
  `frontend/src/shared/hooks/useObjectActions.tsx`,
  `frontend/src/shared/components/kubernetes/ActionsMenu.tsx`,
  `frontend/src/modules/object-panel/components/ObjectPanel/hooks/useObjectPanelCapabilities.ts`,
  `frontend/src/modules/object-panel/components/ObjectPanel/constants.ts`,
  `frontend/src/core/refresh/components/diagnostics/diagnosticsPanelConfig.ts`.

## Procedure

- Name which evaluator the change touches (refresh domain, UI capability,
  backend mutation, or several) before editing; each has its own cache and
  failure behavior.
- For multi-resource domains, decide all-or-nothing versus partial data
  explicitly.
- A denied domain stays visible and never reads as an empty success. Denied menu items
  and the Shell and container Logs tabs are left out, but a control inside a tab stays visible
  with a reason
  ([permissions](../../../docs/architecture/permissions.md#object-actions)).
- A restricted kind cluster is in
  [kind-clusters](../../../docs/workflows/kind-clusters.md#restricted-access).

## Validation

Use focused checks while iterating:

```sh
mise exec -- go test ./backend/capabilities ./backend/refresh/domainpermissions ./backend/refresh/snapshot ./backend/refresh/system ./backend
mise exec -- npm run typecheck --prefix frontend
mise exec -- npm run test --prefix frontend -- capabilities objectAction ObjectPanel ActionsMenu diagnostics
```
