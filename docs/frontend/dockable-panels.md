# Dockable and Native Panel Windows Contract

Object panels dock on the workspace's right or bottom edge or move, as a whole tab
group, into a native window ("Float"). There is no in-page floating.

This doc owns renderer placement, handoffs, and close sequences. Backend directory,
lock order, and window chrome:
[application lifecycle](../architecture/application-lifecycle.md#cluster-owned-panel-workspaces).
Tabs and drag payloads: [tabs.md](tabs.md). Keyboard: [keyboard.md](keyboard.md).

Code: `frontend/src/ui/dockable` (docked groups), `frontend/src/core/panel-windows`
(native protocol, guards), `frontend/src/modules/object-panel` (identity, caches),
`internal/appwindow` (transfers), `internal/panelwindow` (directory, DTOs).

## Contract

- **Uniqueness:** a cluster workspace holds each object once across docked, native,
  and retained panels. Opening an open object focuses it.
- Open objects through the object-panel boundary. Build object refs with
  `buildObjectPanelRef` and any panel target with `buildPanelTarget`. The directory refuses a known panel ID whose reference
  differs, so a ref built another way breaks reopening.
- A kind panel (API Resources) is identified by cluster, group, and plural resource,
  and names no version. An identity panel keeps the exact User or Group name.
- One native window holds one group of one cluster.
- **The directory determines which window and group hold a panel.** A renderer
  updates its dock immediately. It publishes the order, activation, edge and
  view of its own panels through the [window writer](navigation.md#window-navigation).
  The directory checks ownership before it accepts an arrangement.
- Descriptors and reports hold only serializable identity and view state: no fetched
  data, credentials, drafts, or terminal buffers.
- Workspace status, favorites, and the command palette never render in a panel window.
- Every panel header names its cluster.
- An unmount that is not a close, such as a cluster switch, keeps refresh state and an
  unsaved YAML edit. Evict a panel's caches only after React commits its removal.

## Placement

- A renderer's tab groups are its only placement record. Add no second dock or window
  index. Install group membership before restoring content, or a mounting panel's
  closed state removes its group.
- The saved dock size is the one the user set. `useFittedDockSize` fits only what is
  drawn, so a dock gets its size back when the window grows.
- Tab content portals into a slot its group owns. Moving a tab to another dock remounts
  it, so check lifecycle guards first.
- An open that asks for a view (Map, Logs, YAML) switches the panel there, in whichever
  window shows it (`RequestPanelView`).
- Header controls act on the whole group, and a tab's menu on that tab. Only object
  panels can float, so a group with an app-wide panel stays docked.
- A link to another cluster switches this window to that cluster's tab, or warns when
  this window does not have it open. It never opens in another window, so from a panel
  window it always warns.
- Edge drop targets show only for docks without visible tabs. Previews never resize a
  dock or cover another target.
- On macOS and Windows, dropping a tab outside a window makes a native one. On Linux
  drag-out is deferred; use Float. Reordering, moves between existing panels, Float, and
  dock-back work there and need checking there.

## Acknowledged handoffs

- For every move: check the source's guards, keep the source mounted until the target
  has rebuilt the panel, and commit only then. A failure or timeout keeps the source.
- A move is an intent. The directory records it as pending and checks the panel's
  identity, not the published view. Nothing a renderer publishes can move, claim, or
  commit it.
- Each transfer has exactly one end that releases its pending move. A path that skips
  it leaves the panels moving, and a moving panel cannot be closed.
- `transfer_lifecycle.go` owns phases, deadlines, and replays for all three protocols.
  Adapters keep their own locks.
- Show or close native windows before the commit, so a failure needs no rollback. The
  exception is a window emptied by a tab or cluster-tab move, which closes only after it.
- A cluster-tab move takes every docked panel along. The cluster handoff commits it,
  once those panels are mounted.
- A renderer frozen by one transaction refuses other incoming moves.
- A renderer flushes its queue, close intents first and then the latest arrangement,
  before a close, before giving up a cluster tab, and before acknowledging a move as its
  target. The source of a Float, dock-back, or single-tab move does not flush.
- An object's queued close lands before that object opens again, so a late retry never
  closes the reopened panel.
- After a reload or crash, a window adopts its docked panels from the native
  descriptor, then reconciles against the live directory. Ignore older
  snapshots and preserve outstanding close intents across remounts.
- Known limits: until a failed close lands, other views still show the panel. A
  dock-back that fails to begin can leave behind the app window it created.

## Refresh and runtime state

- Visible content owns refresh demand. Hiding or minimizing releases it and keeps the
  data.
- Identity and view move with a panel; data is fetched again, and shells reconnect by
  session. Unsaved YAML, a save, or a running mutation blocks the move or close.
- The window keeps the mutation guard until the operation settles, even
  when switching tabs unmounts the panel that started it.

## Close ordering

Backend side:
[application lifecycle](../architecture/application-lifecycle.md#close-quit-and-shutdown).

- Check blockers before waiting for a flush. Guards freeze input at once but never
  blank the window; a small status appears after 500 ms.
- Closing a tab is an intent (`closePanelWorkspaceObject`), sent by `closePanel`, never
  by `removeOwnedPanel`. The directory ignores a close for a panel it has moved.
- Before a cluster leaves a window, pause that cluster's directory reads and opens and
  flush its queue. Other clusters keep working.
- **Panel tab:** guard, authorize, remove, then send the close. The last tab stays until
  its window's close commits.
- **Panel window:** guard the group, close the window, then drop its state.
- **Cluster tab:** guard its docked panels. If another window shows the cluster, release
  only this view. Otherwise every ready panel window of the cluster must approve before
  any closes.
- **Search path removal** guards every ready dock and floating window of the affected
  clusters before saving. Approval freezes only those clusters. Docks skip the layout
  checkpoint because it needs the selection queue that owns the settings edit.
- **App window:** guard, keep the shared panels, release the view. Floating panels stay
  open, and every move addressed to the window is declined at once.
- **Quit:** every ready window must approve first, and approved ones stay frozen. Any
  denial or timeout releases them all.

## Keyboard focus

- Panels are open, nonmodal dialogs; the workspace stays usable.
- Dock resize handles are native range inputs. Arrows move the edge 16px along the
  dock's axis, and Home and End go to the limits. Every other range key does nothing.
- `DockablePanelProvider.focusPanel(panelId, clusterId)` owns deferred focus. Pass the
  owning cluster, and never wait for registration inside content the panel replaces.

## Validation

- Prove transfers on the real `WorkspaceDirectory` and registry. Seed panels with
  `Open`: publications cannot create them.
- Cover clean, unsaved, saving, and mutating panels across move, tab close, window
  close, cluster close, and quit.
- Native drag checks need a real drop. A hover or an insertion mark proves nothing; if
  automation cannot drop, do it by hand. Include occupied and empty docks, several
  windows, a cluster shown in two windows, and closing a dock-back's target.
- Known gap: the checks of 2026-09-21 (PR 361) did not establish native reorder or
  drops between docks or windows, and Windows and Linux were not checked. Automation hit
  `noWindowsAvailable` or left placement unchanged; the cause is unknown. Record the
  revision and platform when resolved.
