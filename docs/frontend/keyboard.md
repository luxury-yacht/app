# Keyboard Contract

Active surfaces and registered shortcuts own keyboard behavior. Never add global document
or window listeners for ordinary app behavior.

## Ownership Model

- Global commands register through the shortcut system, and key ownership through the
  surface APIs (`modal`, `menu`, `dropdown`, `panel`, `region`, `editor`). The command
  palette is a `modal` surface.
  Local `onKeyDown` is only for field and editor behavior.
- The active surface gets a key first, then global shortcuts, then native behavior. Region
  commands are the exception. Modals and the palette own keys before the rest of the app.
- Preserve native text editing in inputs and editors.
- `Tab` moves inside the active surface. App-level shortcuts move between surfaces.

Owners: `frontend/src/ui/shortcuts/{context.tsx,surfaces.ts,hooks.ts}`; the focus trap in
`shared/components/modals` ([modals.md](modals.md)); editors in
[yaml-editor.md](yaml-editor.md); regions in
`ui/layout/{appFocusRegions.ts,AppRegionNavigation.tsx}`.

## Region Navigation

- `Tab` and `Shift+Tab` set focus explicitly in the current region and wrap, because native
  webview preferences can skip buttons. The sidebar list is one stop that arrows move in.
- `Ctrl+Tab` and `Ctrl+Shift+Tab` cycle the header, sidebar, main content, dockable panels,
  and error notifications. Control is literal on macOS.
- Re-entering a region restores its last available control. The sidebar restores a list
  item, never the collapse button. Focusing a panel raises it without changing its tab.
- Region navigation never changes the selected cluster, object, or view. In a tab strip,
  arrows move and Enter selects.
- `data-tab-native="true"` surfaces (shell terminals) keep Tab, and Control+Tab leaves
  them. Dialogs and the palette keep region commands inside themselves.
- App and panel windows both mount `AppRegionNavigation`, so these region commands work in
  each. Shortcut help and the other `GlobalShortcuts` exist only in app windows.

### Focus highlight

- It follows keyboard navigation only: Tab, Control+Tab, or an arrow, Home, End, or Page
  key without Command, Control, or Alt, outside a typing field, that moves focus. Pointer
  use ends it. Shortcuts, typing, and opening or closing a dialog or the palette never
  start it.
- The shared observer marks the focused control `keyboard-programmatic-focus`, and
  `frontend/styles/utilities/focus.css` styles that marker.
- **Never style focus with `:focus-visible`.** WebKit matches it after shortcuts and
  programmatic moves, so it highlights controls the user never navigated to. Text fields
  may use it.
- Menu options, YAML editors, log output, and region roots are excluded. Forced-color mode
  keeps a system outline.
- The first Tab after pointer use, and each region change, briefly outline the region.
  Never change region layout or overflow to show it.
- Clicked buttons and tabs are focused explicitly before they act, because WebKit does not,
  and the next key would land in the old region.

## Rules by Surface

### Dialogs, menus, and dropdowns

- Modals trap focus and own `Escape` unless they delegate it. An inline editor inside one
  registers as an `editor` surface, so Escape cancels the edit first (`useRowEditor` in
  Settings).
- Lists own arrow keys while they have focus. Child buttons keep their Enter and Space.
- In a searchable dropdown, search, Select all, Select none, and the list are separate Tab
  stops. Popups with row buttons use dialog semantics; plain listboxes expose
  `aria-activedescendant`. Focus recovery stays in the shared `Dropdown`.
- A `ContextMenu` names its opener with `setFocusPortalOwner`, so a dialog's trap leaves it
  alone and Control+Tab starts from the opener's region. Handlers that close on an outside
  press check `isOwnedFocusPortalTarget`.
- Restore the invoker before running a menu action, so a new dialog inherits a usable one
  and an action that moves focus keeps it.
- The right-click text menu passes `keepFocus`, because a field that saves on blur would
  settle before Cut or Paste runs. Use that for no other menu: screen readers follow the
  highlighted item through focus.
- Escape, or a focused action that closes or is disabled, returns focus to the trigger or a
  usable control. Do that before removing the focused element.
- A hover popover stays open only when entered by keyboard, never by pointer focus.

### Panels and tables

- DockablePanel owns its Tab order. Consumers keep one roving tab stop and add no walkers.
- **GridTable's focus moves must pass `{ preventScroll: true }`** and reveal the row with
  `revealVertically`, never `scrollIntoView`. WebKit reveals a focused table's whole box,
  which jumps the parent vertically, and lines up a wide row with its scroller's left edge,
  which shifts the parent sideways on every key. Chromium does neither, so a Chromium-only
  check misses both. Convert rects for
  [app zoom](gridtable-interaction.md#interaction-boundaries). Known gap: a row click, closing a row menu, and returning from a
  row's control still focus the table without it. The effect in WebKit is untested.
- Virtualized tables keep DOM focus on the native table, so recycling a row never drops it.
  Tab enters only the current row's controls, and Escape returns to the table. Nested
  tables: [row detail](gridtable-interaction.md#row-detail).
- Panels and tables own focused keys without blocking the rest of the app.
- Adjustable separators handle arrows, Home, and End, and publish their values.

### Editors and help

- App-level `Escape` wins over an editor unless the editor has a documented transient
  reason. An unsaved YAML draft or a running write may refuse a close, and focuses the
  first thing that blocks it.
- Shortcut help comes from the registrations (`shortcutHelp.ts`). `?` and `/` close it,
  except in its filter field.
- Use `NumberInput` for whole numbers, never `type="number"`. A native number input hides
  its selection, so the app's Cut and Paste cannot edit it.

## Application Menu and Windows

- `Cmd/Ctrl+W` is Close. An app window closes its active cluster tab, or itself without
  tabs, and does nothing on Global. A panel window runs its guards and closes the active object tab; the last tab
  closes the window. The panel title bar closes the whole group through the same guards.
- The app-rendered menu on Windows and Linux is a `menu` surface. It restores the earlier
  focus before it runs a command. Only process-wide and native-window work goes to the
  backend.
- `ApplicationMenuShortcuts` is the only accelerator owner on Windows and Linux. On macOS
  the native menu dispatches, and these registrations appear only in help. The exception
  is `backupAccelerators` (the palette's Cmd/Ctrl+Shift+P): they have no menu item, so this
  owner dispatches them everywhere.
- Accelerators offer the active surface the key first, then may cross `suppressShortcuts`.
  They never close a dialog, dropdown, or context menu. One that opens a dialog closes the
  command palette first ([modals](modals.md)).
  The app-rendered menu also closes itself before its own accelerator runs. Ordinary
  shortcuts stay suppressed.
- Panel windows mount `PanelWindowShortcuts`, not `GlobalShortcuts`, and run no menu
  command until the native panel is ready. Close, zoom, inspector, and window commands run
  there. Workspace commands go to an app window that shows the cluster, or a new one when
  none does (`appWindowForCluster`), authorized by the caller's native window.

## Validation Gaps

Test ownership, fallback, cleanup, native editing, and modal, palette, and menu layering
wherever a changed key can fire, and check focus by hand. Recorded checks cover macOS only.
Windows and Linux Control+Tab delivery and spoken VoiceOver or NVDA output are unverified,
and accessibility trees or automated keys do not prove them.
