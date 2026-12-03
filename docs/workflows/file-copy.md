# Container File Copy Contract

Copy Files moves files and folders between this computer and a container of a
Pod. It is a cluster-scoped runtime operation
([operation-lifecycle.md](operation-lifecycle.md)) that uses the same
`pods/exec` access as a shell ([shell-debug.md](shell-debug.md)).

## Agent Contract

- A copy is a tar stream over `pods/exec`, the mechanism `kubectl cp` uses, so
  the container needs `tar`. Browsing a container folder asks for its names
  (below), then runs `stat -c` in batches for size, time and real kind. A
  container with neither `find` nor `ls` cannot be browsed and one without
  `stat` lists names only; both are normal outcomes of minimal images and are
  reported as data (`ContainerDirectoryListing.MissingTool`,
  `DetailsAvailable`), never as errors. A copy that fails for lack of a tool
  names it in `FileTransferProgressEvent.MissingTool`: `tar`.
- A listing keeps every name exactly as the container has it, so a row always
  opens and copies the entry it shows:
  - The names come from
    `find <dir>/ -mindepth 1 -maxdepth 1 -print0`
    (`filetransfer.NamesCommand`, `ParseNames`). Each name ends in a NUL, the
    one byte a name cannot hold, so a line break, a tab or a backslash in a
    name arrives as it is. The trailing slash makes a link to a folder list
    what it points to and makes anything that is not a folder an error.
  - `find` exits non-zero when it could not look at one entry (one that
    vanished meanwhile). The names it printed still apply and the listing is
    marked `Truncated`. A folder it could not read at all prints nothing and
    is an error, and so is an exec that was cut off.
  - `stat` separates its records with line breaks, which a name may hold. Its
    output is therefore read in the order the names were asked about, each
    record matched whole against the path it must be for, and accepted only
    when what follows is the end of the output or another record
    (`parseStatOutput`, `statRecord`). Output that stops part-way through a
    record can read as another entry's, so a `stat` whose exec was cut off
    fails the listing, and output longer than is kept is not applied.
  - A container without `stat` is asked which entries are folders with a
    second `find … -type d -print0` (`FoldersCommand`, `MarkFolders`), so
    folders still open.
  - A container without `find` falls back to `ls -1Ap`
    (`listContainerNamesWithLs`). `ls` does not print every name as it is: a
    line break splits a name in two and BusyBox prints `?` for a character it
    will not show, so in such a container an entry with one of those names
    may not open or copy.
  - Not closed: a `find` that is there but does not know `-mindepth`,
    `-maxdepth` or `-print0` reports its own error; only a missing `find`
    falls back to `ls`. GNU find and BusyBox 1.36 (`busybox:stable`) know all
    three.
  - Not closed: a name that is not valid UTF-8 cannot cross to the frontend
    unchanged, because the listing travels as JSON. The dialog's path field
    is a single line, so a folder whose path holds a line break is opened
    from its row, not by typing.
- A listing request without a path opens the container's working directory:
  exec starts commands there, so the backend runs `pwd` and lists what it
  prints. A container that cannot say (no `pwd`, a failing one, output that is
  not one absolute path) is listed from `/`, and so is one whose working
  directory cannot be listed, so the browser never opens on an error while
  `/` is listable. Only this default falls back: a folder asked for by path
  reports its own failure. The listing's `Path` is always the folder that was
  listed.
- Every command receives container paths as arguments, never through a shell.
  Container paths must be absolute (`filetransfer.CleanRemotePath`), which also
  means none can be read as an option; the only character refused is a NUL,
  which no argument can carry. A download archives `./<name>` from the
  folder so names starting with `-` are safe.
- A path is used exactly as it was given, on both sides: the backend trims
  nothing, because a space is part of a name and `/logs ` is not `/logs`. The
  dialog's path field drops only blanks typed before a path, which no path
  starts with; what follows is sent as typed, so Enter on the path a pane
  shows opens that same folder.
- A request names a folder on each side and the entries of the source folder to
  copy: `RemotePath` is always the container folder, `LocalPath` always the
  folder on this computer, `Names` the entries. Each name must be one entry of
  that folder (`filetransfer.CleanEntryNames`): not empty, `.` or `..`, no path
  separator, none given twice. One transfer copies all of them: one runtime
  operation, one id, one progress stream, one cancel.
- Exec passes a command's arguments in the request, so a download of many
  entries runs one `tar` command per `config.FileTransferDownloadBatch` names,
  one after another, into the destination folder. An upload groups new files,
  new folders and entries approved for overwrite into separate tar streams.
  All streams belong to the same transfer.
- Requests carry the Pod's complete `ResourceRef`, cluster included, plus the
  container. `ListContainerDirectory` and `StartFileTransfer` reject any target
  that is not a core/v1 Pod and check exec permission (get or create on
  `pods/exec`) before running anything.
- The archive a download receives comes from the container and is not trusted:
  - Entries that are absolute or leave the destination are refused
    (`filetransfer.ErrUnsafeArchive`, `safeEntryPath`). So is a name this
    system cannot hold as written (`filepath.Localize`): on Windows a
    backslash or a colon in a container name would be read as a separator, a
    drive or a stream, and the entry would land under another name than the
    one that was checked.
  - Links and special files are never created, so no later entry can be
    redirected through one. Symbolic links and special files are skipped and
    the final event counts them in `Skipped`. A hard-link entry, which is how
    tar archives a second name for a file it already archived, lands as a copy
    of that file: its reference must stay inside the destination like any
    entry name, and only a file the same extraction wrote is copied, never
    one that was in the folder already.
    It is a copy, not a local hard link, so editing one downloaded file never
    changes another.
  - Only the entries that were asked for may be written. A file or folder
    under any other top-level name is refused before it is written
    (`Extract`, `ErrUnsafeArchive`) and fails the copy, whatever was agreed
    to be replaced. What arrived before it stays.
  - Every entry that was asked for must arrive. A `tar` that exits with
    success without sending one of them has not made the copy: the download
    fails and names it (`missingEntries`, `downloadOutcome`); what did arrive
    stays. An entry that arrived and held nothing copyable (a link that
    points at nothing, a special file) did arrive
    (`ExtractResult.SkippedTop`); it is left out and counted in `Skipped`,
    and the copy fails only when nothing at all was written.
  - `tar` leaves a socket out of an archive without failing (GNU and BusyBox
    print "socket ignored" and exit 0), so a socket that was asked for is
    missing from an archive that is complete. Names that did not arrive are
    asked about with `find … -type s -print0` (`SocketsCommand`,
    `skipLeftOutSockets`); the sockets among them are skipped and counted.
    A name the container does not report as a socket, or any when it cannot
    answer, stays an entry it did not send.
  - A selected link the container can follow is fetched by name (below), so
    what it points to must arrive too: that the link itself was in the first
    archive does not count (`mergeFollowedLinks`).
  - Two entries that are one name on this computer's disk (`report.txt` and
    `REPORT.txt`, or `project/logs` and `project/Logs`, on a disk that
    ignores case) land as one, as with `kubectl cp`: the later file is
    written over the earlier and the folders become one. A hard-link entry
    whose second name is the same file on the disk is left as it is, so the
    file is not emptied by being copied onto itself.
- A link the user selects is copied as the file or folder it points to, under
  the link's name. Links inside a copied folder are not followed. tar can only
  follow every link a command meets (`-h`) or none, and following all of them
  is not safe: a link cycle crashes GNU tar, and one broken link inside a
  folder fails the whole archive. So:
  - A listing runs one more `stat -L -c` for the entries that are links and
    records what each points to in `Entry.LinkTo` (with that target's size and
    time). A link `stat` cannot follow has no `LinkTo`.
  - A download first archives the selection as listed. Requested entries that
    arrive as links are then asked about with `stat -L`, and fetched with
    `tar chf … ./name` when they point to a file or `tar cf … ./name/.` when
    they point to a folder (`filetransfer.LinkedFileCommands`,
    `LinkedFolderCommands`), into the destination folder like the first
    archives. The backend decides this from the container's own answers, not
    from the listing the frontend holds. A link that cannot be followed, or
    any link in a container without `stat`, stays skipped.
  - Only `stat` itself exiting non-zero, or being absent, means "cannot be
    followed" (`filetransfer.IsCommandExit`). An exec that was cut off
    (cancelled, timed out, connection lost) fails the listing or the copy like
    a failure at any other step.
  - An upload archives a named local link as what it points to
    (`filetransfer.WriteTar`); one that points at nothing refuses the upload
    before anything runs. Links inside an uploaded folder are archived as
    links, as before.
- Each download archive is extracted straight into the destination folder
  (`filetransfer.Destination.Extract`). Failed and canceled copies leave any
  changes they made in place.
  - An approved existing folder is merged. Matching files are written over
    and everything else stays. An approved file is truncated and written in place.
  - New folders use `mkdir` and new files use an exclusive create at the
    destination. A conflict that appears after the initial check fails the copy.
  - The download tracks each destination file or directory's filesystem
    identity across batches and followed links. If two source paths land on
    the same entry, it reports both names before writing the second entry.
  - A failed or cancelled download leaves what it had written, a file cut
    short included. The dialog lists the destination again after an
    interrupted copy (`onInterrupted`), so what was left shows.
  - A Replace that fails part-way has already changed the entries it reached.
  - An entry of another kind than what is there (a file where a folder is, or
    the reverse) fails the copy as this computer's refusal and leaves what
    was there. A file is written only over a file: a name taken by a named
    pipe, a device or a socket is refused, since opening a pipe would wait
    for a reader where a cancel cannot reach the copy.
  - The archive path check (`safeEntryPath`) validates archive names. An open
    filesystem root confines extraction to the selected folder, including
    lookups through existing relative links. Absolute link targets and links
    that leave the folder are refused. Links from the archive are skipped or
    copied as contents.
- An existing entry is replaced only when the request lists its name in
  `Replace`: the names the user agreed to replace, never one flag for the
  whole copy. Agreeing to one name is not agreeing to another.
  - `StartFileTransfer` asks the destination itself which of the other names
    it already has (`existingDestinations`: `Lstat` on this computer, `ls -d`
    in the container), after the permission check. The listing on screen
    cannot answer that: it may be out of date or cut short (2000 entries), and
    a disk that ignores case takes `REPORT.txt` for `report.txt`.
  - `ls` does not always print a name as it is. BusyBox prints `?` for a
    character it will not show (a Japanese name comes back as `???.txt`, in
    the listing too), and a newline in a name splits its line. A line that is
    not exactly a name that was asked about, or that has a `?` in it, is never
    read as "not there" (`filetransfer.ReadExisting`): the names not found are
    then asked about one at a time, where `ls -d` succeeds only if the path
    exists. Without this such a name could never be copied over.
  - If it has any, nothing is copied, no copy is registered, and the answer
    (`FileTransferStart.Existing`) lists them all. That is a question for the
    user, not an error. Sending the request again with those names in
    `Replace` starts the copy.
  - A name that appears after the check is refused by the destination's
    create operation unless the user approved overwriting it.
- An upload zeroes ownership in the archive, so a root process in the container
  does not chown files to the local user's uid. A cancelled or failed upload
  may leave partial files in the container; nothing there can roll them back.
- An upload extracts each archive directly into the final folder
  (`filetransfer.UploadCommand`, `uploadFiles`).
  - New top-level files go to `tar -xmkf`, which fails on existing files with
    GNU and BusyBox tar. New top-level folders are claimed by `mkdir` before
    their archive is sent. Once a folder is claimed, tar populates its tree.
  - Approved top-level names go to `tar -xmf`. Existing folders gain the
    uploaded entries and existing files are written over.
  - If the container lacks `mkdir` for new folders or its tar does not provide
    a verified way to fail on existing files, `FileTransferStart.Unverified`
    lists the affected names. The user can allow overwrites for those names
    before any data is sent. An image without `ls` still uses write-time
    protection when available. A check cut off by the connection fails the copy.
  - An upload that does not complete removes nothing in the container: what
    it wrote stays, and the next try asks before replacing it.
  - An upload completes only if its `tar` read what was sent. `WriteTar`
    writes every entry before the marker that ends an archive, and reports a
    marker that could not be written as `ErrEndMarkerUnwritten`. A command
    that exits with success after it stopped reading earlier than that fails
    the copy as incomplete (`uploadArchive`). Not closed: an archive small
    enough to sit whole in the connection's buffers is written in full
    whether or not the command reads it, so a command that exits 0 without
    reading is not noticed there; a real `tar` given no input exits non-zero.
  - The tar command and the `ls -d` check were run against GNU tools
    (`debian:stable-slim`) and BusyBox (`busybox:stable`) in local
    containers, not only against the test fixture.
- The caller names the copy: `FileTransferRequest.ID` is a UUID it makes up,
  and a request without one is refused. Progress and the single final status
  (`completed`, `failed`, `canceled`) arrive as `file-transfer:progress`
  events carrying that id, so a consumer knows which events are its own
  before the start call answers, and a short copy that ends first is not
  missed. `StartFileTransfer` returns once the copy is registered and running
  (`FileTransferStart.Transfer`), with the names to agree first and no copy
  (`Existing`), or with `Canceled` and no copy. Byte counts are file content,
  not archive framing, so they compare directly with listed sizes. An upload
  knows its total; a download's total is whatever the listing knew.
- A copy can be cancelled by its id from the moment it is asked for, not only
  once it runs (`admitFileTransfer`, `fileTransferCancel`,
  `registerFileTransfer`; one mutex guards all three):
  - `StartFileTransfer` first lets the id in as pending, with the context the
    checks and later the copy run on. A cancel that finds a pending id
    cancels that context: the checks end, no worker starts and the answer is
    `Canceled`.
  - Turning a pending copy into a running one and cancelling take the same
    lock, so a cancel either finds the copy pending, and registration then
    refuses it, or finds it running and stops it.
  - The start call and the cancel are separate requests and the cancel can be
    handled first. A cancel for an id that is neither pending nor running is
    remembered for `config.FileTransferCancelMemory`, and the start call that
    then arrives is answered `Canceled` without running anything.
  - An id that is pending or running cannot be asked for again, and neither
    can the id of any other runtime operation: the registry holds every kind
    of operation by id alone. A request gives up only its own claim to an id
    (`forgetPendingFileTransfer`), so a late cleanup cannot make a newer
    request under the same id unreachable to a cancel.
  - A remembered cancel that is older than the memory no longer refuses its
    id, and old ones are dropped whenever the memory is read or written.
  - Measuring an upload (`uploadSize`) stops when the copy is cancelled, so a
    cancel is not held up by a large local folder.
- A copy registers with the runtime-operation registry at its cluster's
  operation epoch before its stream starts. Cluster removal and shutdown cancel
  it and wait, bounded by `config.FileTransferStopTimeout`, until it has ended
  and writes nothing more. A copy that is still being checked is not registered
  yet; cluster removal and shutdown end it too (`stopPendingFileTransfers`),
  without waiting, since it has written nothing. Its start call is then
  refused as disconnected, not answered as cancelled: the epoch is read
  before the copy is let in, and a newer one says the cluster stopped. `CancelFileTransfer` is idempotent. A cancelled copy
  that had started reports `canceled`, never a failure. The copy's worker cancels its own
  context when it ends, however it ends, after the final event (which reads
  the context to tell cancelled from failed).
- The Copy Files dialog owns its copy: closing the dialog (or unmounting it)
  cancels its copy, and nothing else shows its progress. `useFileTransfer`
  makes the id before the start call, so Cancel and Close send
  `CancelFileTransfer` at once, also while the backend is still checking the
  request. A file copy has no Sessions row.
- Failures of the container's commands are the container's outcome
  (`errorstatus.ClusterOutcome`) and carry its own stderr as the message.
  Failures of this computer's filesystem (a missing or unwritable folder, a
  name taken by another kind of entry) are routine too. Neither is an application failure.
- The local pane lists folders through `DesktopShell.ListLocalDirectory`. Its
  path is free text typed by the user, so a path that cannot be listed is a
  routine outcome. An empty path opens `~/Downloads`, or the home folder when
  there is none; a leading `~` is the home folder.
- `LocalDirectoryListing.Path` is always absolute and clean, and the dialog
  builds every local path from it (`joinLocalPath`, `localParent` in
  `fileCopyModel.ts`). A path that starts with `/` is from a system where a
  slash separates; any other starts with a drive or a share, where a
  backslash does. A backslash further in decides nothing: where a slash
  separates, it is an ordinary character of a name. `localParent` is also
  given the path the user typed, for a folder that could not be listed: there
  `~/…` counts as a slash path, a Windows path may use either separator, and
  a network share is a root.

## Browser Rules

- A pod's only container opens by itself. A pod with more than one waits for
  the user to pick a container, and runs nothing in any of them until then;
  init containers never count. An opener may name the container: the Shell tab
  passes the one its shell is connected to, which the user already chose.
- The list of a Pod's containers only fills the picker. When it cannot be
  read and no container is known, the Pod cannot be browsed and the container
  pane gives the reason. When a container is known (the opener named it), its
  folder is listed and copied as usual, and only the Pod's other containers
  are missing from the picker.
- Changing the container drops a row selected in the old one (two containers
  can list the same folder) and keeps a row selected on this computer.
- Two panes, This Computer and Container, each render the shared `GridTable`.
  A pointer click selects a row; the name of a folder, or of a link to a
  folder, opens it; Enter opens a focused one and selects anything else
  ([gridtable-interaction.md](../frontend/gridtable-interaction.md)). A link
  to a file is a file: it is selected and copied, not opened. While a copy
  runs nothing opens: no name is a link and the keys below do nothing.
- Sorted by name, whatever opens as a folder lists ahead of everything else:
  folders and links to folders together, then files, links to files and
  links that point at nothing (`nameSortValue`).
- Below a root, the first row of a pane is the parent folder, `..`
  (`PARENT_ENTRY` in `fileCopyModel.ts`). It is the pane's way up; the path
  bar has no button for it. It is put ahead of the sorted entries, so no
  sort moves it, and it opens like a folder (its name, Enter). It is not an
  entry of the folder: a click on it changes no selection, and ranges,
  select-all, the item count and every copy leave it out. An empty folder
  below a root shows this row in place of the empty message.
- The dialog has its own keys for the panes (`usePaneKeys`):
  Command/Ctrl+A selects every row listed, Backspace or Command/Ctrl+Up opens
  the parent folder, Command/Ctrl+R refreshes, and Command/Ctrl+Shift+period
  turns Show hidden files on or off. The first three act on the pane last
  pressed or focused; refresh takes both panes before either has been used.
  The dialog handles them itself, wherever the keyboard is inside it, because
  a press on a pane's empty space leaves focus on the dialog. A path field
  keeps them. Anywhere else the dialog claims them and stops them there, so
  the webview never selects or scrolls the dialog's text and the app-wide
  shortcut on Command/Ctrl+R does not also refresh the view behind the
  dialog.
- A double-click on a folder's row opens it, and so does Command/Ctrl+Down
  with the keyboard on it, as Enter does; neither does anything for a file
  (the two clicks of a double-click still select it). A double-click with
  Command/Ctrl, Shift or Alt held is two selection clicks and opens nothing.
  The pane handles both (`useOpenFolderGestures`), since the shared table
  offers neither: the table puts each row's key on the row (`data-row-key`)
  and marks the one that has the keyboard (`data-row-focused`), and the pane
  matches that key to its own rows.
- Opening a folder keeps the last folder's rows on screen until the new one
  arrives. Until then those rows are stale: a click, Enter, double-click or
  dialog key on them does nothing (the handlers ignore it; the rows are not
  disabled, so the table keeps its focus), while the path field and Refresh
  stay usable. Once a load has lasted 200 ms the pane says so
  (`usePaneLoading`): the Refresh button shows a spinner and the status line
  reads "Loading <folder>…". A folder that lists sooner, as this computer's
  do, shows nothing. A pane with no rows yet says "Loading…" at once.
- A folder that cannot be listed (no permission, a typed path that does not
  exist) never leaves a pane without a way out (`useDirectoryPane`):
  - Opening another folder fails: the pane stays in the folder it shows, with
    its rows, selection and path field as they were, and a strip under the
    path field gives the reason (`failedOpen`). The strip has a Dismiss
    button and goes when the next folder lists, including a refresh.
  - The folder on screen stops listing (a refresh fails): its rows are no
    longer true, so they go. The path field keeps the folder, the strip gives
    the reason with no Dismiss button, and the table shows the parent row
    alone. The parent is worked out from the path (`localParent`,
    `remoteParent`), since there is no listing to report it; the parent row
    and the parent keys open it, and Refresh tries the folder again.
  - A pane whose first folder fails, and a root that stops listing, have no
    folder above to offer: the reason takes the pane's body. Refresh and the
    path field still work.
  - Choosing another container drops the first container's report.
- Rows are selected on one side at a time, as in a file browser: a click
  selects one row, Command/Ctrl+click adds or removes a row, and Shift+click
  takes the range from the last row clicked that way (with Command/Ctrl it
  adds the range). Selecting on
  one side clears the other. Keyboard row moves clear the selection, as in
  every table. The side the selection is on decides
  the direction: container rows download into the local folder shown,
  local rows upload into the container folder shown. One button between the
  panes starts the copy, its arrow pointing the way the copy goes (left for a
  download, right for an upload; down and up when a narrow window stacks the
  panes). The footer states the copy in words.
- Several selected rows go in one copy. A link counts as what it points to
  (`copiedKind` in `fileCopyModel.ts`). Special files and links that point at
  nothing are left out and the footer says how many; a selection of nothing
  else cannot be copied.
- Names already present in the destination folder ask once before they are
  replaced, in the footer; the direction button is disabled until that is
  answered. Merge explains the effect on existing folder contents. Replace,
  Merge and Allow Overwrites send the approved names in `Replace`. Keep
  Existing copies nothing.
- The question is asked first from the listing, which costs nothing. When the
  backend answers that the destination has other names of the selection
  (`useFileTransfer`'s `start` resolves with them), the dialog asks again
  about those too (`withKnownExisting` in `fileCopyModel.ts`) and the next
  request agrees to both sets. What the backend reported is kept for that
  container, destination folder and direction only, and dropped when the next
  start call starts a copy, is cancelled or fails. Only the answer for the
  latest copy asked for is acted on: a short copy can end through its events
  before its start call answers, and that late answer must not withdraw what
  the next copy asked.
- The question belongs to the copy it was asked about (`replaceQuestion`:
  container, both folders, names, replaced names). Any change to one of them
  withdraws it, so an answer never agrees to a copy that was not asked about;
  that includes an answer from the backend that arrives after the selection
  changed, or after the copy was cancelled.
- A copy that does not complete lists the destination folder again
  (`onInterrupted` in `useFileTransfer`), whether it failed or was cancelled
  after it started. The dialog also reports that a started copy may have left
  partial files or changed existing files. A copy cancelled before it started
  wrote nothing and lists nothing. A start call that fails after the dialog
  has closed lists nothing.
- A selection belongs to one visit to a folder (`PaneSelection.visit`,
  `liveSelection` in `FileCopyModal.tsx`). A pane counts a visit each time a
  listing arrives for a folder other than the one on screen
  (`DirectoryPane.visit`), so leaving a folder ends its selection and coming
  back shows nothing selected. Within a visit the selection is read against
  the listing on screen: a row a refresh no longer lists is no longer
  selected, and when none is left there is nothing to copy. That is for
  good: a later refresh that lists the row again selects nothing. The mark on
  the rows a copy brought (`ArrivedEntries`) belongs to a visit in the same
  way, so it does not follow a name into another folder.
- Select-all with nothing to select (no folder listed, or an empty one) is
  not a selection and leaves the other pane's selection alone.
- Hidden entries are left out of both panes until Show hidden files is turned
  on. It starts off and the choice is remembered. The backend marks them (`Entry.Hidden`): a name
  starting with a dot on either side, plus, on this computer, the macOS hidden
  flag (`UF_HIDDEN`, as on `~/Library`) and the Windows Hidden attribute (as on
  `AppData`). Dot-names count on Windows too, so both panes follow one rule on
  every OS. The switch changes what is listed, nothing else:
  - listings always return hidden entries, and a pane says how many it leaves
    out;
  - a copy of a folder includes the hidden entries inside it;
  - a typed path to a hidden folder opens it;
  - a hidden entry of the same name in the destination still asks before it is
    replaced;
  - a selected hidden row is taken out of the selection when the switch turns
    off, and stays out: turning the switch on again lists the row without
    selecting it. Select-all takes only the rows listed.
- The local pane reopens in the folder it last listed. That and the Show
  hidden files choice are frontend-owned UI state in `localStorage`
  (`fileCopyRemembered.ts`), like the last Settings tab, not backend
  preferences. A remembered folder that can no longer be
  listed opens the default folder instead and is forgotten. The container pane
  opens at the container's working directory, asked for with an empty path
  each time the dialog opens or another container is chosen; nothing about a
  container is remembered.

## Ownership

- Commands, tar streams and listing parsers:
  `backend/internal/filetransfer`
- Listing and copy commands, lifecycle and cleanup:
  `backend.OperationsCoordinator`, implemented by `backend/file_transfers.go`
- Local folder listing: `backend/desktop_shell_local_files.go`
- Browser UI: `frontend/src/modules/file-copy`. It opens from the Pod Actions
  menu and from the Shell tab's session bar, which passes the connected
  container.

## Validation

The Windows Hidden attribute path (`hidden_windows.go`) and the refusal of
names Windows would read as another path (`archive_windows_test.go`) are
compile-checked only; verify them on Windows before relying on them.
Extracting a download over entries that are already there has been run on
macOS only.

Run the backend tests for `backend/internal/filetransfer` and the
`file_transfers` cases in `backend`, and the `file-copy` and Shell frontend
tests. They cover listing, both directions, existing names, cancellation,
cluster removal, missing tools and unsafe archives against a scripted
container. The link commands (`stat -L`, `tar chf`, `tar cf … ./name/.`)
and hard-link entries were checked against GNU tar (`debian:stable-slim`) and
BusyBox tar (`busybox:stable`) in local containers, through `Extract`. The
`find … -print0` listing was run in both images too: each prints a name with
a line break, a tab or a backslash as it is, follows a link to a folder,
exits 0 for an empty folder and fails for a path that is not a folder.
Verify against a real cluster before release: a GNU image and a BusyBox image
differ in `find`, `ls`, `stat` and `tar`, and only the GNU tools have been
exercised by hand through the app.
