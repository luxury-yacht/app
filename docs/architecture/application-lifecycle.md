# Application Lifecycle

Owns process composition and startup, native windows, chrome and menus,
close/quit/shutdown, named-workspace switching, Factory Reset, and the backend
panel-workspace directory. Owner map: [backend-services.md](backend-services.md).
Renderer placement and handoffs: [dockable-panels.md](../frontend/dockable-panels.md),
with its guard and flush order under [Close ordering](../frontend/dockable-panels.md#close-ordering).

## Composition And Startup

- `main.go` only embeds assets and calls `bootstrap.Run`. Only
  `internal/bootstrap` imports both backend composition and the native window
  registry; the registry bridge never depends on backend implementation types.
- Register refresh streams after the backend, update, and service owners exist
  and before service registration, and native hooks before `application.Run`. A
  behavior that already has an owner never gets a second Wails event subscription.
- `ServiceStartup` runs before any window. It must not touch a window or emit
  events, and an error from it aborts the launch. Its order matters: stderr
  capture and error dedup come before any client or informer, stale atomic-write
  cleanup before any owner can save, and saved-data conversion before the first
  window, which deletes the table layouts of clusters it does not know.
- `WindowRuntimeReady` starts interactive work once per process: kubeconfig
  discovery, the saved tab selection, and background connection. Connectivity
  never holds the native callback. A panel window's ready event only bootstraps
  that panel; it never initializes a workspace or counts toward quit.
- App windows start hidden until ready on macOS and Windows and visible on Linux.
  Panel windows, and windows a workspace switch is restoring, start hidden
  everywhere: a panel window shows once its group is rebuilt.
- Credential-wrapper invocations dispatch before app setup. The updater temp
  root is set before Wails composition or any updater child process
  ([updates](../workflows/application-updates.md#staging-restart-and-recovery)).
- Wails owns the single-instance lock (`app.luxury-yacht.desktop`, matching
  `build/config.yml`). A second launch only focuses the most recent window; its
  arguments and working directory are untrusted and ignored.

## Windows

- Workspace windows are peers named `workspace-N`; none is privileged.
  `appwindow.Registry` owns creation, focus order, readiness, and close
  accounting. Focus only updates recency; it never refreshes or selects.
- An ordinary peer inherits the union of tabs and panel references at
  registration, before renderer startup. A tab that lost its last owner
  can still be disconnecting and must stay out of the new window.
  Search path removal and Factory Reset take the same admission lock
  to identify affected windows. Until the change commits or
  is cancelled, new ordinary peers and new views or panels of those clusters
  are refused. A loading peer that becomes ready during approval cancels it.
- `panelwindow.WorkspaceDirectory` holds each window's ordered cluster IDs,
  [navigation](../frontend/navigation.md#window-navigation), table layouts and
  panel placements under one lock. A descriptor reads one revision. Reload
  keeps it in process memory. Native close drops the window and releases its
  cluster views. Keep credentials, rows, drafts and session content out of it.
- A replacement page withdraws readiness and retires the previous writer
  before reading its descriptor. If withdrawal fails, page startup stops
  before any descriptor read. A renderer may select clusters during
  bootstrap. The selection coordinator rechecks the page after queueing and
  commits membership in the directory. A renderer cannot add members with a
  navigation edit or a panel arrangement.
- A new selection waits for all in-flight closes in its window, including
  those started while it waited. Resume queued selections in request order.
  An activation reply cannot restore membership removed by a later request.
- `ApplyWorkspaceCommand` checks the Wails caller, admitted page and increasing
  sequence. An invalid field rejects the whole edit. A cluster transfer
  validates both participants and commits panels, route, layout and source
  removal together. Events addressed to one window carry its name.
- Reset All Views clears shared defaults and replaces all live table layouts
  with explicit empty layouts before notifying windows. The directory advances
  a table revision that fences late writes, moves and captures across windows.
  Reset leaves saved named workspaces, current routes and page identities intact.
- Tab, window and application close drain queued edits. A rejected navigation,
  tab-order or table checkpoint is reported but cannot veto close. Panel
  placement, close commands and unsaved-work guards still have to succeed.
  Capture and transfer require a successful checkpoint.
- Persist logical position, size, and maximized state, never screen IDs or
  physical pixels, and check them against current work areas on restore.
- Windows and Linux windows are frameless with app-drawn chrome and menus; macOS
  keeps the native frame and menu. Only macOS asks for a transparent window.
- Wails hit-tests the resize edges, so WebView2 non-client regions stay off and
  the root viewport is never zoomed (`ZoomContext`). Zoom scales the body:
  `getBoundingClientRect()` and pointer positions are viewport pixels while
  body content is in zoomed CSS pixels. Convert with `shared/utils/appZoom.ts`,
  and divide `vh`/`vw` by `--app-zoom-factor`.
- Native and app-rendered menus share the typed `ApplicationMenuCommand`
  dispatcher. App-rendered calls name their window. A menu command without a sender
  is rejected, and so is a panel or workspace command whose window name is not its
  sender's. Only native macOS callbacks and dialogs may use Wails' current window.
- Known gap: pinned Wails skips `setTitle` for frameless GTK windows, so Linux
  window managers see the program's file name.

## Frontend Runtime Boundary

Native calls go through `frontend/src/core/desktop-runtime`, and Wails streams
through `frontend/src/core/refresh/streaming`; add no second adapter. Copy and
paste with `writeClipboardText` and `readClipboardText`: the WebView refuses
clipboard writes from a click and puts reads behind a "Paste" callout. Biome
plugins enforce both.

## Cluster-Owned Panel Workspaces

- A cluster owns its panel tabs and panel windows. An app window's cluster tab
  is one view of them, and several windows may show the same cluster
  ([tabs.md](../frontend/tabs.md#shared-cluster-tabs-across-app-windows)).
- `internal/panelwindow.WorkspaceDirectory` is the only authority for which
  panels exist and where each is placed. It holds no object data, React state,
  or drafts.
- A renderer's publication reports its own arrangement. It never opens, closes,
  claims, or moves a panel; those are directory commands.
- A move is recorded as pending in the directory and commits only after the
  destination acknowledges that it rebuilt the panel. Until then nothing else
  can change it, and any other end cancels it.
- The directory has one removal handler, for panel-lifetime state, and
  `PanelMetricsService` holds it. Setting it again replaces that one
  (`SetPanelRemovalHandler`), so a second owner must first make it a list. Moving or
  retaining a panel is not a removal.
- A cluster stays selected and connected while any app view or panel references
  it. A panel window shows only its own cluster.
- Lock order: never enter the selection queue holding the shared workspace
  mutex. Reserve cluster demand before waiting on the backend and revalidate it
  inside the directory commit. An app window's close hook can run synchronously and
  takes the transfer and workspace locks, so release them first. An authorized
  panel-window close returns from its hook at once and may hold them.

## Close, Quit, And Shutdown

- **App window:** closing releases that view's cluster tabs. Docked panels stay
  in the directory and floating panels stay open.
- **Cluster tab:** closing the last view asks every ready panel window of the
  cluster first. Any denial or changed participant cancels the close. After
  waiting in the selection queue, recheck the initiating page, approvals
  and whether a peer still owns the cluster. The last view releases its
  approved panel references with the tab. Acknowledge that selection before
  slow runtime cleanup so another window cannot inherit a closing panel.
- **Panel window:** the native close is cancelled and routed through its
  renderer's guard, then removes its panels from the directory.
- **Quit:** every ready window must approve one preflight before anything
  closes. Approval belongs to that registration of the window's guards.
  Recheck the ready participants before committing quit or replacing the
  current workspace. A late arrival, withdrawal or replacement invalidates
  the approvals. Never quit by closing views one at a time, because each close gives up
  part of the selection the next launch restores.
- A window is asked only while its renderer has announced readiness since its
  last page load. One that cannot answer, such as a crash screen, is closed
  without being asked, and losing readiness after being asked ends the request.
- Geometry is saved before the last app window is destroyed, and the persistence
  flush runs once.
- `ServiceShutdown` stops updates and enters the same teardown as the
  [headless host](backend-services.md#running-without-a-desktop). Stop the
  intent consumer, auth recovery, runtime operations and the kubeconfig watcher
  in that order. Retire refresh and catalog generations before sealing sessions
  and cancelling remaining work and slow-loading timers.

## Named Workspaces

Opening a saved workspace closes the current windows and then loads the saved
ones (`internal/appwindow/named_workspace_restore.go`). Closed windows cannot be
rolled back.

- Everything that can refuse runs before the current windows close: a workspace
  with nothing left to restore, a denied close guard, a window that opened
  meanwhile, or a changed directory. After that a failure is a warning in the
  new workspace, unless no replacement can be shown. A current window that does not
  close also returns an error.
- The saved windows are created hidden before the current ones close, and the
  requesting window stays registered until a replacement is on screen. Windows
  and Linux end the process as soon as no native window is left. On native
  Wayland the compositor chooses window positions.
- What the next launch opens is held during the switch and written from the
  presented windows. Until then cluster closes and tab moves are refused. New windows
  and another switch are refused until cleanup finishes, because a new window takes
  the whole selection.
- Save and switch need every window ready and no cluster view moving. Each
  app window waits for tab admission and flushes queued edits and table saves.
  The workspace writer supplies the confirmed tab order, current selection
  and routes together with the page and sequence for that capture.
  A later edit in a window that already answered invalidates the capture.
  After assembling all windows, recheck the directory revision and every
  participating renderer's page and readiness. A reload can replace a
  renderer without changing the directory contents.
- Restore loads the saved tab order, routes, table layouts and panels into
  the directory before creating the native windows. A Global window keeps its
  selected tab, but only its visible dock can put that cluster in the foreground.
  The same directory projection mounts panels on restore and reload. The
  restore event lists the expected clusters and docks so the renderer can
  verify membership, size the docks and acknowledge mounted groups.
- Replace, rename, delete and open name the saved revision, so a stale
  dialog is refused.

## Factory Reset

`DataManagementCoordinator` holds the workspace selection queue while it
resets the app. Before any owner deletes data, all affected windows must
allow cluster removal. This uses the same panel checks as removing a
kubeconfig search path. A refusal releases the other clusters unchanged.
Approvals belong to the renderer pages that gave them. If a page reloads
while another window or cluster is still deciding, the entire request is
cancelled before the settings change begins.

The UI state owner clears saved table defaults and advances the shared
layout revision under the same lock. It then notifies every window.
An outstanding save or deletion using the old revision cannot change
the new defaults.

After the owners succeed, the coordinator clears the config and cache
roots (`internal/appstate.Manifest`). Only a successful reset retires all
workspace pages and broadcasts `settings:factory-reset`. Each window
stops its checkpoint writer, discards pending table saves, clears its
overrides and browser storage, and reloads. A partial failure keeps
recovery data. Updater artifacts are separate
([updates](../workflows/application-updates.md#factory-reset)).

## Development Inspector On macOS

`DEV=true` macOS builds add Wails' `private_mac_apis` tag so Web Inspector opens;
release builds never do. Check workspace, transferred, and panel windows natively.

## Converting Saved Data

- Prefer a fix that needs no conversion. Before writing one, check that a released
  version really saved the old form.
- Convert files once, at startup (`backend/saved_data_migration.go`). In-memory
  conversion on each read could never be deleted. Two also convert later: settings when a
  missing kubeconfig returns, and favorites when an older version's export is imported.
- Converting twice must change nothing: an unfinished conversion runs again on
  the next launch, as does one after an older version saved.
- Never match a cluster by its older ID alone when the saved data also names its
  kubeconfig path. Many clusters share a file name and context.
- Mark every piece, wiring and tests included, with a `// MIGRATION:` comment.
  `TestMigrationCodeIsRemovedOnTime` lists them once `build/config.yml` reaches
  `migrationRemovalVersion`. Users who skip every release in between lose what it
  converts; raise the version when that is not acceptable.
