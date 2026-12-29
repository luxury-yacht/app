---
name: object-panel
description: Work on Luxury Yacht object-panel details, YAML, actions, tab availability, docked panels, related objects, and tests; not for what the Logs and Shell tabs do (operations-workflows)
---

# Object Panel

Read only the contracts the change selects; follow further links when the changed
path crosses that boundary.

| Change | Read |
| --- | --- |
| Docking, placement, close, handoffs or panel lifetime | [dockable-panels](../../../docs/frontend/dockable-panels.md) |
| Overview descriptors or derived detail sections | [component-structure](../../../docs/frontend/component-structure.md#object-panel-overview-rendering-descriptor-driven) |
| Adding a kind's typed detail fetcher, Overview, or capabilities | [add-resource skill](../add-resource/SKILL.md) |
| YAML editor mechanics | [yaml-editor](../../../docs/frontend/yaml-editor.md) |
| YAML read, save, merge or field ownership | [yaml-editing](../../../docs/architecture/yaml-editing.md) |
| Object refs, status, facts, links, finalizer removal | [shared-resource-model](../../../docs/architecture/shared-resource-model.md); panel ref types under Frontend Reference Types |
| Frontend data reads | [data-access](../../../docs/architecture/data-access.md) |
| Resource Utilization | [resource-metrics](../../../docs/architecture/resource-metrics.md) |
| Object/header/table age display | [live-age](../../../docs/frontend/live-age.md) |
| Logs, shell or debug tab behavior | [operations-workflows skill](../operations-workflows/SKILL.md) |
| Map tab behavior | [object-map skill](../object-map/SKILL.md) |

## Entry Points

- Backend: `backend/object_detail_provider.go`, `backend/resources`,
  `backend/resources/types`, `backend/object_yaml*.go`.
- Frontend: `frontend/src/modules/object-panel` (`components/ObjectPanel` and its
  `hooks`), `frontend/src/shared/components/yaml`,
  `frontend/src/core/resource-metrics`, `frontend/src/ui/dockable`,
  `frontend/src/shared/components/modals`, and
  the `models.ts` files under `frontend/bindings/github.com/luxury-yacht/app/backend`
  when Go DTOs change.

## Panel contracts

- Object actions run through the shared `useObjectActionController`
  (`frontend/src/shared/hooks`), rendered by `ActionsMenu`, as tables and the object map do.
  It owns execution, permission gating, and every action modal. The panel supplies only
  lifecycle callbacks and the Node cordon and drain openers. Rejected: a panel-local action
  reducer, per-action props through `DetailsTab`, and bespoke action modals, which duplicate
  the controller.
- YAML viewing and editing uses `frontend/src/shared/components/yaml/YamlEditor.tsx`. Never add
  another CodeMirror stack to a tab.
- Menu items, and the Shell and container Logs tabs, are left out when denied. A control inside
  a tab stays visible and says why it is unavailable: Edit YAML, Remove finalizer, and debug
  containers. Give it fallback text, because the cluster's reason can be empty
  ([permissions](../../../docs/architecture/permissions.md#object-actions)).

## Validation

Focused checks while iterating:

```sh
mise exec -- go test ./backend ./backend/resources/...
mise exec -- npm run typecheck --prefix frontend
mise exec -- npm run test --prefix frontend -- object-panel
```
