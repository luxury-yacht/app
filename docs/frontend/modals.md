# Modal Contract

Blocking modals use the shared modal foundation; a modal never invents its own
focus trap, backdrop, Escape handling, or app-background blocking.

## Ownership

- Shared modal surface, stack, and focus trap:
  `frontend/src/shared/components/modals`. Two-pane category sidebars
  (Settings, Keyboard Shortcuts) use `ModalSidebarNav` there; the owning modal
  passes `handleModalSidebarKeyDown` to its focus trap so arrows, Home, and End
  move between categories from one Tab stop and Enter/Space select.
- App-owned modal routing/state: `frontend/src/ui/modals`,
  `frontend/src/core/contexts/ModalStateContext.tsx`.
- Modal form state belongs to the modal workflow; focus, backdrop, and Escape
  belong to the shared layer. Add direct document listeners only when the
  shared layer cannot express the behavior.
- Keyboard surface rules: [keyboard.md](keyboard.md).

## Behavior Rules

- Opening moves focus into the modal; closing restores it where practical. The
  topmost modal owns focus and `Escape`, and `Tab`/`Shift+Tab` stay inside it.
- Background content is hidden from pointer and accessibility interaction
  while blocked. Command-palette and ordinary global shortcuts never bypass a
  blocking modal; application-menu accelerators keep their platform command
  semantics without implicitly dismissing it (verify them separately).
- Escape closes only when the workflow permits cancellation; backdrop clicks
  close only when the workflow explicitly allows it.
- A modal draft initializes once on open. Background refreshes may update
  source props while open but never overwrite user-edited form state;
  reopening starts a new draft from the latest props.
- Destructive or long-running actions need clear disabled/loading/error states.
- `ConfirmationModal` can stay open while what it asks changes: `busy` while its
  work runs, then a result, then perhaps a new confirmation, each named by
  `promptId`. Every new question starts with focus on the non-destructive
  action, moved without scrolling (`focusDefaultControl` from the focus trap),
  because the control that held focus may be disabled, gone, or now mean
  something destructive.
- A confirmation of an action on a cluster object passes `target`, so the modal
  names its kind, name, namespace, and cluster (resolved from `clusterId`). Its
  message states the consequence and does not repeat the object.
- The command palette is the one blocking surface whose backdrop does not take
  presses. It uses the shared focus trap, so keys stay blocked; its backdrop
  only dims the app with the shared overlay colors; a press outside closes it
  and is swallowed so it never acts on the app beneath; it sizes with the same
  zoom correction as `--modal-viewport-height`. It never shares the screen with
  a dialog: it does not open over one, and an application-menu command that
  opens a dialog closes it first.
- Nested modals only through the shared stack.
- Every dialog's size lives in the Modal Sizes section of
  `frontend/styles/components/modals.css`, keyed by its `containerClassName`;
  a dialog's own stylesheet sets no width, height, or `--modal-max-height`.
  That section stays after the shared surface rules, so a dialog's size never
  depends on stylesheet load order. A small dialog takes one of the shared
  widths (`--modal-width-sm`, `--modal-width-md`, `--modal-width-lg`); a large
  one joins the shared rule that grows with the window at one fixed height.
- Size modals with the shared `--modal-viewport-height` and
  `--modal-viewport-width`, which account for app zoom; never raw `vh`/`vw`
  under the zoomed body.
- The shared container caps its height to the backdrop's content box
  (excluding the titlebar and outer padding). A dialog that grows with its
  content sets its limit in `--modal-max-height`, never `max-height`, so it
  cannot bypass that cap; a fixed-height dialog sets `height`, which the cap
  still bounds. Content scrolls inside the modal; on very short windows the
  container also scrolls so header and footer controls stay reachable.

## Validation

Test open/close, focus entry, containment, and restore, Escape/backdrop/submit/
cancel/disabled states, and background shortcut and pointer blocking; verify
visual or focus changes manually.

Storybook `Modals/ModalSurface/Sizing` holds tall-content regression stories
for the shared surface and its sizing variants; their play checks assert
bounds, centering, and access to the header, footer, and final field. Run them
at 50%, 100%, 150%, and 200% app zoom, including a short window.
