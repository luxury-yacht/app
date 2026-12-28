# Frontend Resource Surfaces

## Overview and detail sections

[component-structure](../../../../docs/frontend/component-structure.md#object-panel-overview-rendering-descriptor-driven)
owns how descriptors and detail sections work.

- Add or extend the kind's `OverviewDescriptor` under `Details/Overview/descriptors`, reuse
  the shared render helpers, and add a built-in to `BUILTIN_DESCRIPTORS` in
  `descriptorRegistry.ts`. Use a widget only for UI that rows cannot express.
- Declare every DTO key the descriptor reads (`derivedFrom`, a widget's `consumes`), and
  list the rest in `coveredElsewhere`.
- Never add per-kind slots to `ObjectPanel.tsx` or `DetailsTabProps`, or pass per-kind
  fields through `DetailsTab.tsx`. The panel carries one tagged `ObjectDetail`.
- Add a focused render test.

## Built-in GVK, capabilities, and YAML

- The frontend's built-in GVK lookup (`shared/constants/builtinGroupVersions.ts`) reads the
  identity contract JSON. Never add custom resources to it.
- Panel tabs, logs, metrics, list navigation, and display names come from the kind's
  descriptor facets
  ([registry](../../../../docs/architecture/resource-kind-registry.md#agent-contract)).
- When an action needs different verbs, subresources, or targets, change
  `useObjectPanelCapabilities.ts` and the backend permission and action path together
  ([permissions](../../../../docs/architecture/permissions.md)).
- YAML, apply, navigation, and actions use the panel object's full identity, never one
  rebuilt from display labels ([yaml-editing](../../../../docs/architecture/yaml-editing.md)).
