# Container File Copy Contract

Copy Files moves files and folders between this computer and a container of a
Pod. It is a cluster-scoped runtime operation
([operation-lifecycle.md](operation-lifecycle.md)) that needs the same
`pods/exec` access as a shell ([shell-debug.md](shell-debug.md)).

This doc holds the rules, the decisions behind them, and the known gaps. The
code comments explain each container command and parser, and the tests hold the
edge cases.

## Requests And Lifecycle

- Requests carry the Pod's complete `ResourceRef`, cluster included, plus the
  container. Listing and copying reject any target that is not a core/v1 Pod
  and check exec permission before running anything.
- The caller makes up the copy's ID, so it can match events and cancel before
  the start call answers. A cancel works from the moment the copy is asked for,
  even when it is handled before the start request.
- One copy is one runtime operation with one progress stream and one cancel,
  however many entries or tar commands it takes.
- A copy registers at its cluster's operation epoch before its stream starts.
  Cluster removal and shutdown cancel it and wait, bounded, until it writes
  nothing more. They also end a copy that is still being checked.
- The dialog owns its copy. Closing it cancels the copy, and a copy has no
  Sessions row, because nothing else shows its progress.

## Container Commands

- A copy is a tar stream over `pods/exec`, as in `kubectl cp`. Minimal images
  lack tools, so a missing `tar`, `find`, `ls` or `stat` is a normal outcome
  that the result names or marks (`MissingTool`, `DetailsAvailable`).
- A failed container command is the container's outcome and carries its own
  stderr. A failure of this computer's filesystem is routine too. Neither is an
  application failure.
- An exec that was cut off (cancelled, timed out, connection lost) says nothing
  about the container. Fail that step; never read it as "missing" or "not
  there" (`filetransfer.IsCommandExit`). Finding the folder to open on is the
  exception: any failure there falls back to `/`.
- Paths reach commands as arguments, never through a shell, and exactly as
  given. A space is part of a name, so nothing is trimmed. The dialog's path
  field drops only blanks typed before a path.
- `ls` does not print every name as it is, so never treat its output as exact
  or as proof that a name is absent. Listings use `find … -print0` and fall
  back to `ls` only when the container has no `find`.

## What A Copy May Write

- The archive a download receives is not trusted. Only the names that were
  asked for are written, only inside the destination folder, and links and
  special files are never created.
- A download fails when an entry it asked for did not arrive, and an upload
  fails when the container's `tar` stopped reading early, even if `tar` exits
  with success. A download counts entries with nothing to copy (sockets, broken
  links) as skipped, and fails only when nothing at all was written. An upload
  leaves out the special files inside a folder without counting them.
- An existing entry is replaced only when the request lists its name in
  `Replace`. The user agrees per name, never once for the whole copy.
- The backend asks the destination itself which names are taken before anything
  is written, because the listing on screen can be out of date or cut short.
  Unagreed names come back in `Existing`: a question for the user, not an error.
- A name that appears after that check makes the copy fail. Downloads create
  files and folders exclusively; uploads use `tar -xmkf` for new files and
  `mkdir` for new folders. When a container cannot guarantee that, the names
  come back in `Unverified` and the user decides before any data is sent.
- An approved folder is merged. A download overwrites an approved file in
  place; an upload leaves that to the container's `tar`, and GNU and BusyBox
  both put a new file there with the uploaded file's mode.
- A download never replaces an entry with one of another kind, and it fails
  when two names land on the same entry, as on a disk that ignores case.

## Decisions

- Copies write straight into the destination, like `kubectl cp`, with no
  staging folder and no rollback. A failed or cancelled copy leaves what it
  wrote. The dialog says so and lists the destination again. Staging, atomic
  moves, and rollback were built and removed: they grew with every review and
  still did not cover every case.
- Rejected: a form with typed paths. People need to see the files on both sides.
- A selected link is copied as what it points to. Links inside a copied folder
  are not followed: `tar -h` follows every link it meets, a link cycle crashes
  GNU tar, and one broken link fails the whole archive.
- A Pod's only container opens by itself. With several, nothing runs in any of
  them until the user picks one. Init containers never count. An opener may
  name the container, as the Shell tab does.
- The container pane always opens in the container's working directory, or `/`
  when that cannot be listed. Only this default falls back; a folder asked for
  by path reports its own failure. Nothing about a container is remembered.
- The last local folder and the Show hidden files choice are remembered in
  `localStorage` as UI state, not as backend preferences.

## Browser

- Both panes use the shared `GridTable`
  ([gridtable-interaction.md](../frontend/gridtable-interaction.md)). A click
  selects. A folder opens from its name, a double-click or Enter. The `..` row
  is the way up and is never selected, counted or copied.
- Rows are selected on one side at a time, and that side decides the direction.
  A selection ends when its folder is left.
- The Replace question belongs to the exact copy it was asked about. Any change
  to the selection, a folder or the container withdraws it.
- While a copy runs, no folder opens and no row can be selected; Show hidden
  files still works. While a folder loads, the old rows stay on screen and
  ignore input.
- A folder that cannot be listed never leaves a pane without a way out. The
  pane stays where it was and gives the reason, or offers the parent folder
  when the folder on screen is the one that failed.
- Show hidden files changes what is listed, nothing else. A copied folder still
  includes its hidden entries, and a hidden name in the destination still asks
  before it is replaced.
- The dialog handles the panes' keys itself (`usePaneKeys`), because a press on
  a pane's empty space leaves focus on the dialog. It also keeps them from
  reaching app-wide shortcuts such as Command/Ctrl+R.

## Known Gaps

- A `find` that lacks `-mindepth`, `-maxdepth` or `-print0` fails the listing
  instead of falling back to `ls`. GNU find and BusyBox 1.36 have all three.
- In a container without `find`, an entry whose name `ls` cannot print may not
  open or copy.
- A name that is not valid UTF-8 cannot reach the frontend unchanged, because
  listings travel as JSON.
- A folder whose path holds a line break opens from its row, not by typing.
- An upload small enough to fit in the connection's buffers is not noticed as
  incomplete when the container's command exits with success without reading it.
  GNU and BusyBox `tar` both fail when they get no input.
- In a container without `stat`, a folder check that is cut off lists the
  folders as files (`markContainerFolders`).
- No test covers the Windows Hidden attribute (`hidden_windows.go`). The rest of
  the Windows-only code runs in the Checks workflow through
  `wails3 task test:windows`.

## Ownership

- Commands, tar streams and listing parsers: `backend/internal/filetransfer`
- Listing and copy commands, lifecycle and cleanup:
  `backend.OperationsCoordinator`, implemented by `backend/file_transfers.go`
- Local folder listing: `backend/desktop_shell_local_files.go`
- Browser UI: `frontend/src/modules/file-copy`, opened from the Pod Actions
  menu and the Shell tab's session bar

## Validation

Run the backend tests for `backend/internal/filetransfer` and the
`file_transfers` cases in `backend`, and the `file-copy` and Shell frontend
tests. They use a scripted container, so also run a changed container command in
a GNU image and a BusyBox image: their `find`, `ls`, `stat` and `tar` differ.
The `find`, `stat -L`, `ls -d` and `tar` commands were checked that way in
`debian:stable-slim` and `busybox:stable`. Only the GNU tools have been exercised through the app, so
try both kinds of image on a cluster before a release that changes copying.
