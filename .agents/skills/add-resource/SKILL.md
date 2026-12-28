---
name: add-resource
description: Add or extend support for a Kubernetes resource kind across the required catalog, refresh, detail, object-panel, object-map, permission, documentation, and test surfaces
---

# Add Resource

Support for a kind is a set of surfaces to choose from, not one workflow.

| Surface | Steps |
| --- | --- |
| Identity, status, facts, relationships, details, generated binding | [kind and details](references/kind-and-details.md) |
| Discovery, Browse, table rows, live updates, object map | [refresh and tests](references/refresh-and-tests.md) |
| Object-panel rendering, actions, YAML, permissions | [frontend surfaces](references/frontend-surfaces.md) |

## Workflow

1. Identify the group, version, kind, plural resource, and scope.
2. Inspect one comparable package. `backend/resources/deployment` is the first-class
   workload example.
3. List the surfaces and related objects before editing. Say which user-visible surfaces
   you leave out and why.
4. Read only the references for those surfaces, plus
   [resource-kind-registry](../../../docs/architecture/resource-kind-registry.md) and, when
   status, facts, or links change,
   [shared-resource-model](../../../docs/architecture/shared-resource-model.md).
5. Trace every producer and consumer of those surfaces.

## Validation

Run only the checks for changed surfaces while iterating, and inspect generated files:

```sh
mise exec -- go generate ./backend
mise exec -- go test ./backend/resources/... ./backend/resourcemodel ./backend/kind/...
mise exec -- go test ./backend/objectcatalog ./backend/refresh/snapshot ./backend/refresh/system
mise exec -- npm run typecheck --prefix frontend
mise exec -- npm run test --prefix frontend -- <affected module or spec>
```
