# Frontend Resource Surfaces

## Overview and detail sections

[component-structure](../../../../docs/frontend/component-structure.md#object-panel-overview-rendering-descriptor-driven)
owns how descriptors and detail sections work.

- Add or extend the kind's `OverviewDescriptor` under `Details/Overview/descriptors`, reuse
  the shared render helpers, and add a built-in to `BUILTIN_DESCRIPTORS` in
  `descriptorRegistry.ts`. Use a widget only for UI that rows cannot express.
- Declare every DTO key the descriptor reads (`derivedFrom`, a widget's `consumes`), and
  list the rest in `coveredElsewhere`.
- Add a focused render test.

## Built-in GVK, capabilities, and YAML

- The frontend's built-in GVK lookup (`shared/constants/builtinGroupVersions.ts`) reads the
  identity contract JSON. Never add custom resources to it.
- Panel tabs, logs, metrics, list navigation, and display names come from the kind's
  descriptor facets
  ([registry](../../../../docs/architecture/resource-kind-registry.md#agent-contract)).
- For menu actions, follow the [shared action path](../../../../docs/architecture/ownership.md#add-an-object-action)
  from the backend permission template through the controller. Check
  `useObjectPanelCapabilities.ts` for [panel-specific gates](../../../../docs/architecture/permissions.md#object-actions).
- YAML, apply, navigation, and actions use the panel object's full identity, never one
  rebuilt from display labels ([yaml-editing](../../../../docs/architecture/yaml-editing.md)).
