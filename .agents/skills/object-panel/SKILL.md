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
| Object actions and their dialogs, or what a denied one shows | [shared action path](../../../docs/architecture/ownership.md#add-an-object-action), [permissions](../../../docs/architecture/permissions.md#object-actions) |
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

## Validation

Focused checks while iterating:

```sh
mise exec -- go test ./backend ./backend/resources/...
mise exec -- npm run typecheck --prefix frontend
mise exec -- npm run test --prefix frontend -- object-panel
```
