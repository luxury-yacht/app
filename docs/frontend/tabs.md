# Tabs Contract

Every tab strip renders through `frontend/src/shared/components/tabs/Tabs.tsx`
(styles: `frontend/styles/components/tabs.css`); drag-capable strips also use
the shared drag coordinator. No feature-local tab components for standard
behavior. Reorder, cross-strip move, and empty-space drop logic belongs in the
consumer wrapper, not `Tabs`.

| Consumer | Wrapper | Drag |
| --- | --- | --- |
| Object Panel | `frontend/src/modules/object-panel/components/ObjectPanel/ObjectPanelTabs.tsx` | no |
| Diagnostics | `frontend/src/core/refresh/components/DiagnosticsPanel.tsx` | no |
| Cluster tabs | `frontend/src/ui/layout/ClusterTabs.tsx` | reorder and cross-window moves |
| Dockable tabs | `frontend/src/ui/dockable/DockableTabBar.tsx` | reorder and cross-strip moves |

## Base tab rules

- The consumer controls selection; `Tabs` owns no active state. Pass close
  callbacks only when the consumer owns the close lifecycle.
- Keep tab ids stable: they may be persisted, used as React keys, and used as
  drag/drop identity.
- Every strip has an accessible `aria-label`. Keyboard follows WAI-ARIA manual activation:
  arrows move focus without activating, and Tab then reaches that tab's Close button.
  Cluster tabs use `tabNavigation="sequential"`, where Tab also visits every tab. In
  object panels `DockablePanelGroup` owns the Tab order, and it visits every tab too.
- Close is a sibling of the `role="tab"` element inside a shared visual shell, which keeps
  their names and roles separate for screen readers.
- The labelled `role="tablist"` owns only tab selectors, via `aria-owns`
  ([ARIA ownership](https://www.w3.org/TR/wai-aria-1.2/#aria-owns)), because the
  DOM interleaves tabs with Close buttons for layout and focus order. To find a strip's
  tabs, go from the tablist to the closest `.tab-strip` and query inside it.
- Reordering, from the context menu or by drag, never activates a tab.
- If a focused tab control disappears, focus a remaining tab. Close a menu whose
  tab disappears instead of reviving it on reopen.
- Use shared overflow, not custom scroll controls. Never override reserved ARIA,
  focus, or keyboard props through escape-hatch props.

## Drag rules

- `DockablePanelProvider` mounts one `TabDragProvider` per native document,
  shared by dockable and cluster tabs; never nest another.
- Payloads carry source kind and stable tab id; dockable cross-window payloads
  add source window/group, cluster, complete object identity, and active view.
- Cross-document dragover reads kind and cluster MIME markers, since protected
  HTML drag data exposes types but not values. Markers drive only the drop preview: the
  destination revalidates the full payload at drop and the backend authorizes the transfer.
- Keep a drop destination mounted until its own drop handler consumes the event; React can
  flush between document capture and target listeners.
- macOS: the shared native drag callback suppresses AppKit's failed-drop return
  animation for both tab kinds, because an outside-drop tear-off reports
  `dropEffect: none`. Keep the native policy tests aligned with both kinds.
- **Dockable tabs** reorder within a strip and move one tab between strips of the same
  cluster, in any window; cross-cluster drops are rejected. Moves keep panel identity, group
  membership, active tab, and object identity. Cross-window drops use the
  [acknowledged transfer](dockable-panels.md#acknowledged-handoffs), which also
  owns dock edge targets and drag-out tear-off.
- **Cluster tabs** reorder locally and move between windows. A tear-off passes its
  screen-space drop point through the native request; its presence, not its value,
  distinguishes a drag at `(0, 0)` from a menu action. Dragged windows open unmaximized near
  the pointer, inside that monitor's work area; menu-created windows cascade from the source.

## Global workspace tab

Global behavior is owned by [navigation.md](navigation.md). The synthetic
`__global__` tab renders through `Tabs` but is outside persisted cluster
ordering, close, reorder, and drag payloads; translate DOM drop indices past it
before updating cluster order. While Global is active no cluster tab is
selected. Clicking Global returns to the last Global view. The Global tab never keeps an empty transfer source open.

## Shared cluster tabs across app windows

A cluster tab is one app window's view of a shared cluster workspace
([lifecycle](../architecture/application-lifecycle.md#cluster-owned-panel-workspaces)).
Its context menu can open the cluster in a new window (another view; the source tab and
shared panel placements stay), move the tab to a new window, or close it, even when the
tab is inactive.

Moves (drag or menu) share one lifecycle:

- A new destination window is seeded with the cluster before its renderer
  starts. The target renderer waits for membership before restoring table
  layouts, then activates the tab and checkpoints the view before
  acknowledging.
- The move carries the source view's navigation, namespace, filters, and docked
  panels. An existing destination tab keeps its navigation, namespace and
  table layouts, even when they are defaults. Incoming docked panels append.
  Floating panel windows keep position and cluster identity.
- The source view stays until the
  [handoff commits](dockable-panels.md#acknowledged-handoffs). The runtime retains both
  views until then, so moving never disconnects the cluster.
- A new target's first page receives the queued move. Replacing either
  renderer before commit cancels the move and releases the surviving
  renderer. The replacement page makes its own decisions about unsaved work.
- A cluster's last tab can move to an existing or new app window; the source
  window then closes only if its authoritative cluster tab set is empty. Release
  the transfer lock before native closure because close hooks can run
  synchronously.

## Validation

Run the tab and consumer Vitest suites, and verify drag/drop with a real drop in the app
([native checks](dockable-panels.md#validation)).
