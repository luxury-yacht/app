# Application Lifecycle

Owns process composition and startup, the native window registry, chrome and
menus, close/quit/shutdown, Factory Reset orchestration, and the backend
panel-workspace directory. Owner map and dependency directions:
[backend-services.md](backend-services.md). Renderer placement, handoffs, and
close sequences: [dockable-panels.md](../frontend/dockable-panels.md).

## Composition

- `main.go` holds only the embedded asset filesystem and `bootstrap.Run`.
  `internal/bootstrap` owns startup orchestration and Wails composition,
  `internal/appwindow` window forwarding, `internal/sentry` reporting setup.
- Only bootstrap imports both backend composition and the native window
  registry; the registry bridge must not depend on backend implementation types.
- The Wails application is injected into `backend.NewApplicationRuntime` and
  retained by `backend.DesktopShell`. Bootstrap calls the non-Wails
  `InitializeErrorReporting` before `application.Run`
  ([error reporting](error-reporting.md)).
- `internal/bootstrap/composition.go` registers named refresh streams after
  backend, update, and service construction and before service registration and
  window creation; `NewApplicationRuntime` never touches the stream registry.
- Register native hooks before `application.Run`. Behaviors owned by a service,
  callback, or frontend owner (startup, shutdown, second launch, menu labels,
  appearance, zoom, hidden start) must not gain a second Wails event
  subscription.

## Startup and readiness

- `DesktopService.ServiceStartup` runs synchronously before any native window
  and delegates to `backend.ApplicationLifecycle`. Returning an error aborts
  (Wails cancels the service context and shuts down started services); it must
  not access a window or emit events.
- It installs process-wide Kubernetes stderr capture and unhandled-error dedup
  first, so no client, watcher, or informer starts before its errors can be
  captured; then the cancellation signal, `WorkspaceCoordinator`'s single
  cluster-runtime intent consumer, and `ClusterRuntimeManager` lifecycle
  projection hooks. `NewApplicationRuntime` never replaces stderr or mutates the
  environment. The first selected refresh setup starts the heartbeat under the
  refresh runtime context.
- Before the application context or any runtime owner starts, the static-state
  cleaner deletes direct regular files in the config root matching the atomic
  writer's `.tmp-<digits>` name (no save can be active; a second launch starts no
  backend). Other files and directories are untouched; failures are only logged.
- Startup ends by converting data that an older version saved
  ([Converting saved data](#converting-saved-data)). It must be over before a
  window exists: the first window deletes the table layouts of clusters it does
  not know.
- Credential-wrapper invocations dispatch before app setup and keep their
  inherited environment.
- The updater temp root
  ([updates](../workflows/application-updates.md#staging-restart-and-recovery))
  is configured before Wails composition or any updater child process so Wails
  staging, helper logs, and children share it. Bootstrap passes it through
  `ApplicationRuntimeOptions`, so `UpdateCoordinator` is complete before
  `application.Run`.
- Each workspace's `events.Common.WindowRuntimeReady` listener calls
  `ApplicationLifecycle.WindowRuntimeReady(name, restoreGeometry)`. The first
  delivery (once per process) enables desktop operations, discovers
  kubeconfigs, restores the durable tab selection, and starts cluster
  connection in the background; connectivity never holds the native callback.
  Each workspace becomes visible independently; only the initial one restores
  saved geometry. New app windows' readiness waits for cluster hydration and
  coordinator subscriptions.
- A panel window's runtime-ready event only lets that webview bootstrap its
  descriptor (identity plus the group the directory moves into it); the panel
  stays hidden until its reconstructed group acknowledges readiness. A panel
  window that reloads is already live and acknowledges with no transfer. It
  never initializes or releases a workspace, restores workspace geometry, or
  counts toward last-workspace quit.
- `windowOptionsForPlatform`: macOS/Windows peers start hidden until runtime
  ready; Linux starts visible.
- A window that a workspace switch is restoring is the exception to both: it
  starts hidden on every platform, and its runtime-ready listener does not call
  `WindowRuntimeReady`, because the switch shows it once it has loaded and been
  placed.

## Process multiplicity and focus

- Single-instance ID `app.luxury-yacht.desktop` must match `build/config.yml`.
  Wails owns the lock, IPC, second-process exit, and callback delivery; there is
  no app-owned launch queue.
- `OnSecondInstanceLaunch` may arrive before any webview is ready and starts no
  second backend. Via Wails window methods it only shows, unminimizes, and
  focuses the most recently focused live peer; its arguments, working directory,
  and data are untrusted and ignored.
- Peer `events.Common.WindowFocus` only updates the registry's recency order
  (second-launch focus, quit geometry, new-peer geometry); it never triggers
  refresh or cluster selection.

## Window identity and geometry

- Workspace windows are peers named monotonic `workspace-N`; none is
  privileged. `appwindow.Registry` owns creation, focus order, readiness, and
  close accounting. Panel window names and roles are process-local.
- The frontend reads its Wails window name before starting refresh work, and
  cluster workspace commands carry it. Foreground demand maps window name to
  cluster ID; cluster-tab ownership maps window name to that peer's selected
  kubeconfig set, so clusters shown in different peers are all Foreground.
  The governor's startup seed picks a default Foreground only while no window
  has reported; after a report it would be a second Foreground nothing clears.
- Process events are broadcasts; window-targeted menu events carry Wails sender
  identity and other peers filter them at the desktop-runtime boundary.
- Persist only logical `x`, `y`, `width`, `height`, `maximized`; never screen
  IDs or physical pixels. On startup validate against Wails logical work areas:
  negative coordinates are valid on a current monitor; clamp inaccessible or
  oversized geometry; center on the primary work area if the monitor is gone.
- A peer created after startup copies the most recently focused peer's live
  size and maximized state on that peer's screen, cascaded 24 logical pixels
  (reversed or clamped to stay in the work area). Creation-only: no ownership or
  per-window persistence. Docking from a panel-only cluster may create an app
  view with the most recent app window's geometry, or defaults if none remains.

## Window chrome and menus

- macOS keeps Wails' native frame, transparent full-size titlebar, traffic
  lights, and application menu. The global native menu is created before
  windows and only on macOS, so Linux cannot inherit it beside the app menu.
- Windows/Linux workspace and panel windows are frameless with no native menu;
  `WindowHeader` supplies the drag surface and window controls. Workspace
  `AppHeader` adds `AppMenuBar`, status indicators, favorites, and the command
  palette; panel renderers import the shared chrome directly so they never load
  workspace-only controls.
- Windows disables WebView2 non-client regions and composition hosting so
  pointer input reaches Wails' DOM resize-before-drag handler.
- Wails hit-tests edges and invokes native resize on Windows, and on Linux for
  frameless windows (ours are), without a CSS opt-in. It collapses eight
  regions into four axis cursors; the shell projects the matching directional
  cursor, including over descendant controls. Column drag cursors use a separate
  body class so Wails cannot restore an expired inline cursor.
- Transparent DOM edge surfaces (platform handle sizes, removed while
  maximized) stop native scrollbars from taking resize gestures.
- Zoom scales the body (including portals), never the root viewport, and
  compensates body height: Wails compares root client size with viewport mouse
  coordinates to exclude scrollbars, which breaks at 200% if the root scales.
  So `getBoundingClientRect()`, pointer `clientX`/`clientY`, and root client
  size stay in viewport pixels while body content lays out in CSS pixels the
  zoom scales: convert with `getAppZoomFactor()` or `readAppContentRect()`
  (`shared/utils/appZoom.ts`) before positioning body content or mixing them
  with `clientWidth`, `scrollTop`, or CSS tokens (overlay scrollbars included).
  Libraries that read the pointer themselves need their own correction: object-map
  panning divides by the zoom (`objectMapG6Behaviors.ts`), and the shell terminal
  is laid out outside the zoom at a zoomed font size (`ShellTab.tsx`).
  Viewport units (`vh`, `vw`) don't zoom, so divide them by `--app-zoom-factor`.
- Linux draws a theme-aware inset outline at the header boundary (Wails removes
  GTK decorations and has no shadow option). Linux panel windows clear the
  framework's initial internal-name title. Known gap: pinned Wails GTK
  `setTitle` skips frameless windows, so configured Linux titles never reach
  the window manager until Wails is fixed.
- Maximize controls query native state on mount and after maximize/restore,
  plus a debounced resize sync for menu or window-manager changes.
- Native macOS and app-rendered menus share the typed `ApplicationMenuCommand`
  dispatcher (`DesktopShell.ExecuteApplicationMenuCommand`). Wails injects the
  caller into the service context and sender-less menu calls are rejected. Only
  native macOS menu callbacks and dialogs may use Wails' current window;
  app-rendered menu, lifecycle, and persistence calls name the window.
- The shell validates the sender through the registry and runs window-local
  commands there. Workspace commands from a panel (authenticated sender, typed
  workspace-command boundary) route to an app window showing the same cluster,
  creating one if needed. Renderer UI commands run locally; process and
  native-window commands use the backend dispatcher.
- Panel renderers keep Windows/Linux menu accelerators disabled until the
  panel's native ready acknowledgement.
- Each renderer's `ZoomContext` owns zoom. Windows/Linux shortcuts dispatch to
  the focused renderer; macOS accelerators target the authenticated calling
  workspace or panel and emit the zoom event.
- `DesktopShell.UpdateMenu` (no Wails event) rebuilds the persistent menu and
  resets the macOS menu after runtime-ready state changes such as sidebar or
  panel visibility. Windows/Linux use neutral labels.
- `AppearanceModeContext` subscribes to the dark-scheme `matchMedia` query and
  the `appearanceMode` preference after mount, applies system changes only while
  the preference is `system`, and unsubscribes on unmount.

## Frontend runtime boundary

- Native browser, clipboard, event, environment, and window calls go through
  `frontend/src/core/desktop-runtime`; `frontend/src/core/refresh/streaming`
  owns the Wails `JSONStream` boundary. No duplicate runtime adapters or
  compatibility services.
- Copy with `writeClipboardText`: the WebView refuses click-initiated browser
  clipboard writes, so `navigator.clipboard` fails from a button or menu but
  works from a shortcut. The `no-direct-clipboard-write` Biome plugin enforces it.
- Paste with `readClipboardText`: the WebView gates `navigator.clipboard`
  reads behind a "Paste" callout the user must click. The
  `no-direct-clipboard-read` Biome plugin enforces it.

## Cluster-owned panel workspaces

- One cluster workspace owns that cluster's panel tabs and native panel
  windows. Each app window's cluster tab is a view of it; one cluster may appear
  in several app windows
  ([tab UI](../frontend/tabs.md#shared-cluster-tabs-across-app-windows)).
  Navigation, namespace selection, and table filters are per view.
- A native panel window holds one same-cluster group with immutable `clusterId`
  and `groupId`; `sourceWindowName` names only a transfer's sender, never a
  parent.
- `internal/panelwindow.WorkspaceDirectory` is the authority for the shared
  panel collection and each tab's placement (docked in an app window, rendered
  in a panel window, or retained without a renderer). Tabs carry complete
  object identity and active view; the directory holds no object data, React
  state, drafts, or mutation state.
- Panel-lifetime state owners (such as the panel metrics buffer) register a
  removal handler and drop state when a panel leaves every window; moves and
  retained placements are not removals.
- Publications report only a renderer's own arrangement; they never open,
  close, claim, or move a panel. A renderer closes a panel with an explicit
  intent (`ClosePanelWorkspaceObject`), which removes it only if the directory
  still places it in that renderer and is not moving it. Whole-group Float and dock-back and single panel-tab
  moves record a pending move in the directory (`BeginGroupTransfer`); a
  cluster-view transfer records one for every docked panel the directory places
  in the source view (`BeginViewTransfer`). Publications and `Open` cannot
  change a pending move, and the owning transfer's terminal cancels it unless
  it committed. The registry commits placement only after the destination
  acknowledges reconstruction (`AcknowledgePanelTransfer`, or the cluster-view
  handoff, whose commit runs inside the selection mutation)
  ([renderer protocol](../frontend/dockable-panels.md#acknowledged-handoffs)).
- `RequestPanelView` asks the window that shows a panel to switch it to a view
  (and start a YAML edit), carried on that window's focus-requested event. It
  never opens, claims, or moves a panel; a closed or retained panel ignores it,
  and the receiving renderer ignores a panel it no longer shows.
- Opening another app view of a cluster uses the move's cluster-selection
  admission and seeded window factory without committing source removal.
- Runtime selection is the union of app views and panel references; panel and
  native-window references keep a cluster selected and connected with no app
  view. A panel renderer projects only its own cluster and never acquires
  unrelated app tabs.
- Backend removal uses the same directory disposal boundary and schedules native
  panel cleanup after the backend mutation, never reentering it synchronously.

Lock ordering:

- Never enter the selection queue while holding the shared workspace mutex.
- Panel opens and publications reserve cluster demand before waiting on the
  backend and revalidate it inside the directory commit; cluster removal
  invalidates reservations.
- Cluster transfers keep transaction serialization separate from the directory
  lock. Native close hooks can run synchronously, so release the transfer lock
  before closing an empty source or cancelled provisional target
  (`finishClusterTransferMutation`,
  `TestCancellingNewClusterTargetAllowsSynchronousCloseHooks`).

## Close, quit, and shutdown

Opening a named workspace closes the current windows and then loads the saved
ones. It is not a transaction: once the current windows start closing, nothing
is rolled back.

1. What can be restored is decided first. Saved clusters that are no longer
   available are dropped, and a workspace with nothing left is refused.
2. Every current app and panel renderer runs its close guards through the quit
   preflight. A denial or a cancelled request leaves everything as it was. Once
   every window approves, the registry replaces the collected preflight, so a
   late collection timeout cannot release the frozen windows, and ending a
   preflight checks and claims it in one hold of the quit mutex.
   A window that has been asked cannot close on its own until the switch ends
   (`switchParticipant`): its close button is ignored and its renderer's own
   close acknowledgement is refused. The switch works from the windows it
   asked and closes them itself.
3. The registry confirms that the windows which approved are still exactly the
   windows that are open and that no cluster close is under way, and from then
   on no new window is admitted and no cluster close or cluster-tab move
   begins until the replacement layout is presented. File > New Window waits
   for cleanup too. A window that opened while the others were
   approving was never asked, so the switch is refused.
4. The restart selection is held (`HoldRestartSelection`): until the switch
   ends, no selection change is written as what the next launch opens. One
   selection then claims every saved cluster, so a cluster both workspaces
   show stays connected.
5. The registry sets the current panels aside in the directory at the revision
   it read after the windows approved. This is the last step that can refuse:
   the directory rejects it if anything changed since, a removed cluster
   included, and the claim on the saved clusters is then given up. Set-aside
   panels still follow their windows and clusters: a window or cluster that
   goes takes its set-aside panels with it, and a cluster with set-aside
   panels keeps its panel workspace.
6. The saved windows are created hidden, as ordinary windows: each gets its
   cluster tabs and its panels in the live directory before it loads.
7. The registry detaches and closes every current window except the one that
   requested the switch. It hides that window and keeps it registered until
   step 9. Windows and Linux end the process the moment no native window is
   left, and the saved windows can still fail to load. On macOS, `ShouldQuit`
   refuses while the switch holds its preflight.
8. The saved windows get a bounded time to load their views. Each answers
   once: its view is mounted, or why it is not. One that can no longer answer
   does so with a failure at that moment: it closed, its page failed to start,
   its cluster was removed, or its renderer went after announcing. The
   registry then settles every window that did not mount its view
   (`settleUnloadedWindows`). A panel window is closed: it has no working
   close button, and it would keep every later save and switch waiting for it.
   An app window that failed, or whose renderer cannot answer, stays open as a
   plain window: its docked panels leave the directory and its restore request
   is withdrawn, so a page that loads late does not apply a view the switch
   gave up on. One that is alive and still applying its view keeps what was
   set up for it and finishes late.
9. The windows are shown and the registry requests their saved size and
   position. Wails' Linux backend can read and set screen coordinates on X11.
   On native Wayland, the compositor chooses where each window appears.
   Fullscreen is entered last and one window
   at a time: on macOS a window maximized during another's fullscreen
   transition is left part-way, and a fullscreen request made during a
   transition is dropped. If no usable saved window was shown, the registry
   tries one plain app window and gives its renderer a bounded time to load. Once
   a replacement is shown, the registry writes the clusters owned by the
   presented app and panel windows (`WriteRestartSelectionOf`) and closes the
   source window. The user can quit while cleanup runs.
10. The preflight ends. Save Workspace, cluster close, and transfers can use
    the presented layout while cleanup runs. Opening another named workspace
    waits until restart-selection cleanup finishes. Backend releases and new
    operations that change cluster ownership can queue behind connections the
    saved workspace started. Cleanup releases the switch's temporary cluster
    claim before `PersistRestartSelection` ends the hold and writes the
    settled selection. An open window with no clusters can produce an empty
    selection. If all windows closed during cleanup, the restart selection
    written at presentation is kept.

Anything that fails after step 5 becomes a warning: a saved window that could
not be created or did not load its view, a previous window that did not close,
a window that did not return to fullscreen, a saved cluster that is
unavailable. The warnings go to one window of the new workspace in a single
`named-workspace:warnings` event, since the window that asked is closed. The
registry picks the window the user is most likely looking at (the last to enter
fullscreen, otherwise one not reopened minimized), preferring one whose
renderer is ready to receive the warning. The command returns an error when closing a previous
window fails or no replacement can be shown.

If no saved window can be created at all, the command fails and leaves the
current windows open. The panels were set aside in step 5, so the registry puts them back
(`RestoreClearedWorkspace`): the current windows keep their docked and floating
panels, and what was recorded for those panels (their metrics history). On a
successful handoff, `CloseClearedWorkspace` reports the panels the replacement
did not reopen after it is usable.

If all replacements fail at presentation, the registry brings the source
window back to show the error, discards the failed replacements, and persists
the cluster selection of the remaining windows. Until then, previous renderers
read from their set-aside layout. The directory restores surviving windows'
panel placements before revealing the source, and discards the placements of
windows the switch already retired.

Because the saved windows are ordinary windows from step 6, the user can close
them all before the switch has finished. While a switch runs, closing the last
app view releases it like any other view instead of starting a quit; the switch
requests the quit itself at its end if no window is left. A cluster close waits
for presentation, and a cluster whose kubeconfig goes ends
whatever its panel windows were asked before it closes them. File > New Window is refused while a switch runs: a new window
takes every selected cluster, and that selection is being replaced. The menu
reports the refusal through the native menu dialog or the app-rendered menu's
notification. The command can be retried once cleanup finishes.

Saved geometry uses the same logical work-area rules as startup. A window is
saved with the bounds it returns to and with its maximized, fullscreen, and
minimized state, and both are applied when it reopens.

Saving a workspace asks every ready app and panel window for one reply: its
view, or the reason it has none. A failure reply ends the capture at once with
that reason, and so does a window that closes before answering; nothing is
written.

A window is ready only while its renderer has announced readiness since its
last page load:

- A renderer announces with `AcknowledgePanelWorkspaceReady` once the handlers
  that answer these requests are subscribed. An app window does so after its
  first kubeconfig load, a panel window after its transfer acknowledgement has
  returned. `useRendererReadiness` is the one caller for both.
- Every readiness call carries its page's number, which only grows for a
  window (`useRendererReadiness`). A page says it has started, before it
  renders anything, by withdrawing with its number, so a reloading window is
  not asked until it announces again. The registry keeps the highest page per
  window (`enterRendererPage`): a call from an earlier page is ignored, because
  it can arrive after one from the page that replaced it, and the first call
  from a later page clears what the earlier page announced.
- When the tree that owns the handlers unmounts (the crash screen), the
  renderer calls `WithdrawRendererReady`. Recovering in the same page announces
  again. A window's readiness calls are sent in the order it made them.
- A window that loses readiness after it was asked ends the request at once
  instead of at its deadline: a save fails, and a quit or switch preflight is
  cancelled and its windows released.

Save and switch only start when every app and panel window is ready and no
cluster view is moving between windows; a save checks the move again before it
writes. A window that cannot answer therefore blocks save and switch until it
is reloaded, recovered, or closed. The quit preflight asks the ready windows
and leaves the others out, since a renderer that cannot answer has no close
guard to run.

Closing a window or a cluster follows the same rule. An app window or a live
panel window whose renderer is not ready closes without being asked, so the
close button of a window showing its crash screen works. A cluster close asks
only the ready panel windows of that cluster and closes them all. A panel
window that loses readiness after a cluster close asked it cancels that close.

After a switch the clusters the new workspace holds become the selection the
next launch opens (`PersistRestartSelection`), including when the workspace is
made of floating panel windows alone. With nothing open, the previous selection
is kept.

Each saved workspace has a revision, assigned when it is saved. The dialogs
list name and revision, and replace, rename, delete, and open are refused when
the snapshot under that name is no longer the one listed.

| Close            | Wails surface                                                                                         | Backend contract                                                                                                                                                                                                                                                    |
| ---------------- | ----------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| App window       | Cancellable `events.Common.WindowClosing` starts a renderer preflight when the renderer is ready      | Denial keeps it open. Releases only that view's cluster tabs and foreground demand; docked panel identities stay in the directory; floating panels stay live. Cancels the transfers it takes part in and declines every directory move addressed to it.             |
| Cluster tab      | `KubeconfigContext` preflight calls the registry's cluster-panel close transaction                    | Requests and acknowledgements carry cluster, window, and transaction identity; denial, cancellation, unavailable windows, or changed participants abort.                                                                                                            |
| Panel window     | Cancellable native hook sends a guard request to that renderer when it is ready                       | Closes through the registry, removes its shared entries, releases the native and any unused shared-panel reference; failure keeps the source.                                                                                                                       |
| Application quit | `application.Options.ShouldQuit` asks every ready app and panel renderer to acknowledge one preflight | Unanimous approval requests Wails Quit; its `ShouldQuit` reentry runs the once-only persistence flush before teardown. Denial, timeout, delivery failure, or rejected handoff cancels; settlement reaches the original participants without holding the quit mutex. |

Renderer guard and flush sequences:
[dockable-panels close ordering](../frontend/dockable-panels.md#close-ordering).

- Only the final native-window close or an approved quit runs the once-only
  persistence flush and `ServiceShutdown`. Save the last app window's geometry
  before native destruction (quit uses the most recently focused live app
  window). The final app view's selection stays saved for restart while panel
  windows keep the process alive.
- An explicit cluster-tab close updates restart selection. Quit keeps every app
  view's selection and must not close views one at a time, since per-view close
  hooks relinquish selection
  (`internal/appwindow/application_quit_persistence_test.go` reloads two
  clusters from disk; only native events and Quit are stubbed).
- After quit acceptance and pre-quit persistence, Wails cancels the service
  context and calls `ServiceShutdown`, delegated to the lifecycle owner, in
  order: `UpdateCoordinator` stops
  ([updates](../workflows/application-updates.md#staging-restart-and-recovery));
  the cluster-runtime intent consumer stops before auth callbacks can publish
  more work; auth recovery stops; runtime operations shut down; the kubeconfig
  watcher stops; `RefreshCoordinator` unpublishes and tears down refresh/catalog
  producers ([refresh-system](refresh-system.md)). The application log stays
  available throughout; the application context is cleared last.

## Factory Reset

- `DataManagementCoordinator` sequences owner-shaped collaborators: quiesce
  installation registration; clear cluster/runtime state; `UpdateCoordinator`
  removes its validated dynamic artifacts
  ([updates](../workflows/application-updates.md#factory-reset)); reset
  favorites, UI state, preferences, and caches; retarget kubeconfig discovery
  under the workspace mutation boundary; clear Attention and shell ephemeral
  state; push defaults through all six settings-effect routes; clear Application
  Logs.
- Failures are aggregated. Success requires every owner to complete; only then
  does the frontend clear browser storage and reload. No native relaunch.
- `internal/appstate.Manifest` is the side-effect-free inventory of the static
  config and cache roots (settings, favorites, UI persistence, update-state
  paths). Only after every owner succeeds does live reset delete both roots,
  sweeping obsolete or unknown state and atomic-write temp files; a partial
  failure keeps recovery data. Offline reset deletes the same roots. Dynamic
  updater paths are not in the manifest.

## Development Inspector on macOS

- `DEV=true` macOS builds opt in to Wails' `private_mac_apis` so the Inspector
  command can open Web Inspector; release builds never add the tag. The public
  Safari-inspection setting alone does not restore Inspect Element.
- The shared window factory registers the setup for workspace,
  transferred-cluster, and panel windows. After `WindowRuntimeReady` it invokes
  Wails' developer-extras bridge on the main thread, takes the native handle
  inside that dispatch, and skips destroyed windows. It never affects backend
  readiness or publication order.
- Validate Inspect Element and the Inspector command in all three window kinds
  after the final rebuild and confirm release builds exclude the opt-in;
  browser previews prove nothing here.

## Starting points

- Wails boundary and lifecycle: `backend/desktop_service.go`,
  `backend/application_lifecycle.go`, `backend/desktop_shell_runtime.go`;
  framework: pinned Wails `pkg/application/{services,application}.go`
- Native shell and menus: `backend/desktop_shell.go`,
  `backend/desktop_shell_ui.go`, `backend/menu.go`,
  `backend/application_menu_commands.go`, `frontend/src/ui/layout/AppMenuBar.tsx`
- Registry and factory: `internal/appwindow/{registry,lifecycle,panel,bridge}.go`,
  `internal/panelwindow/workspace_command.go`
- Renderer close/quit and menu owners:
  `frontend/src/core/panel-windows/{useApplicationQuitPreflight.ts,WorkspacePanelLifecycle.tsx}`,
  `frontend/src/ui/shortcuts/components/{PanelWindowShortcuts.tsx,panelApplicationMenuCommands.ts}`,
  `frontend/src/ui/layout/workspaceApplicationMenuCommands.ts`,
  `frontend/src/core/contexts/{ZoomContext,AppearanceModeContext}.tsx`
- Startup reporting and panic capture: `internal/sentry/startup.go`
- Geometry: `backend/window_restore.go`; identity: `internal/updateidentity`
- Contract tests: `internal/panelwindow/workspace_test.go`;
  `internal/appwindow/{workspace,cluster_tab_transfer,cluster_panel_close,application_quit_persistence,lifecycle,registry}_test.go`;
  `backend/{application_lifecycle,workspace_cluster_transfer,workspace_panel_lifetime,desktop_service_panel_workspace,desktop_shell_ui}_test.go`;
  `cmd/project/wails_project_contract_test.go`

## Converting saved data

Code that reads data saved by an older version is temporary, and the release that
drops it is decided when it is written.

- Convert the files once, at startup, in `backend/saved_data_migration.go`. A
  conversion done only in memory on each read can never be deleted, because
  nothing says when the saved form is gone.
- `schemaVersion` in `persistence.json` records whether it ran. An older version
  stamps 1 whenever it saves that file. The conversion raises it to
  `persistenceSchemaVersion` once every file was converted, and to
  `unfinishedConversionVersion` when another file could not be, or the files still name
  a cluster whose kubeconfig was not found. Below the current version, the next launch
  converts again, so each step must change nothing the second time.
- A cluster can then have settings under both its older and its current ID. After 1
  the older version saved last, so its values win; after
  `unfinishedConversionVersion` this one did, so the current values win.
- A kubeconfig that comes back while the app is open has its cluster's settings
  converted at once (`convertFoundClusters`), because a click can open it: without its
  namespace scope it would be read as a whole. The windows have read the favorites and
  workspaces already, so those wait for the next launch.
- An older ID says only a file name and context. Settings that wait for a missing
  kubeconfig therefore go to the first one found that has both, wherever it is, and
  a second one found later gets none.
- The first window that knows any cluster deletes the table layouts of all others.
  So layouts are lost when their kubeconfig is missing while others are found, or
  appears only after launch.
- Never match a cluster by its older ID alone when the saved data also names its
  kubeconfig path: many clusters share a file name and context.
- Start each piece of this code, including its wiring and tests, with a
  `// MIGRATION:` comment that says what to delete with it.
  `TestMigrationCodeIsRemovedOnTime` (`cmd/project`) fails and lists every
  marked piece once `build/config.yml` reaches `migrationRemovalVersion`.
- A user who skips every release in between sets those things up again. Raise the
  version when that is not acceptable.
