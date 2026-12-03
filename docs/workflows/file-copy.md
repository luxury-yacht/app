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
  names it in `FileTransferProgressEvent.MissingTool`: `tar`, or `mkdir` for
  an upload that has to make a folder.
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
  one after another, into the same staging folder. An upload runs one or two
  `tar` commands (see the upload steps below), whatever the number of names,
  after one `mkdir` for each new top-level folder.
- Requests carry the Pod's complete `ResourceRef`, cluster included, plus the
  container. `ListContainerDirectory` and `StartFileTransfer` reject any target
  that is not a core/v1 Pod and check exec permission (get or create on
  `pods/exec`) before running anything.
- The archive a download receives comes from the container and is not trusted:
  - Entries that are absolute or leave the destination are refused
    (`filetransfer.ErrUnsafeArchive`).
  - Links and special files are never created, so no later entry can be
    redirected through one. Symbolic links and special files are skipped and
    the final event counts them in `Skipped`. A hard-link entry, which is how
    tar archives a second name for a file it already archived, lands as a copy
    of that file: its reference must stay inside the staging folder like any
    entry name, and only a regular file the same extraction wrote is copied.
    It is a copy, not a local hard link, so editing one downloaded file never
    changes another.
  - Only the entries that were asked for may land in the destination. An
    archive holding any other top-level name fails the copy, whatever was
    agreed to be replaced.
  - Every entry that was asked for must arrive. A `tar` that exits with
    success without sending one of them has not made the copy: the download
    fails and nothing lands (`missingEntry`, `commitDownload`). An entry that
    arrived and held nothing copyable (a link that points at nothing, a
    special file) did arrive (`ExtractResult.SkippedTop`); it is left out and
    counted in `Skipped`, and the copy fails only when nothing at all landed.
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
  - A hard-link entry whose second name is the same file on this computer's
    disk under another spelling (`a.txt` linked as `A.txt` on a disk that
    ignores case) cannot land as two files. It fails the copy with
    `ErrNameClash` instead of dropping one name silently. An entry that names
    itself is the same path and is accepted.
  - Two entries that are one name on this computer's disk cannot both land
    (`report.txt` and `REPORT.txt` on a disk that ignores case). The staging
    folder starts empty and files are created with `O_EXCL`, so the second
    file fails the copy with `filetransfer.ErrNameClash` instead of silently
    replacing the first.
  - Folders that are one name on the disk (`project/logs` and `project/Logs`)
    are refused the same way, at any depth, instead of being merged into one.
    Extraction makes every folder itself with `Mkdir`, once, and remembers it
    by the path the archive has for it. A folder or file that is already
    under a name it did not make that way is another entry's, so it is
    `ErrNameClash`. An archive may name one folder again, or after its files;
    that is the same path and is accepted. Each archive of a download holds
    different top-level names, so nothing one archive made is met by another.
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
    `LinkedFolderCommands`), into the same staging folder before the one
    commit. The backend decides this from the container's own answers, not
    from the listing the frontend holds. A link that cannot be followed, or
    any link in a container without `stat`, stays skipped.
  - Only `stat` itself exiting non-zero, or being absent, means "cannot be
    followed" (`filetransfer.IsCommandExit`). An exec that was cut off
    (cancelled, timed out, connection lost) fails the listing or the copy like
    a failure at any other step, and a cancelled copy still leaves nothing
    behind.
  - An upload archives a named local link as what it points to
    (`filetransfer.WriteTar`); one that points at nothing refuses the upload
    before anything runs. Links inside an uploaded folder are archived as
    links, as before.
- A download extracts into a hidden staging folder inside the destination and
  moves the result into place only on success, after the last command
  (`filetransfer.Commit`). A failed or cancelled download leaves nothing
  behind.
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
  - A name that appears after that check is still kept: the download's commit
    refuses it, the upload's tar keeps a file, and the upload's `mkdir`
    refuses a folder (all below).
- `filetransfer.Commit` replaces only the agreed names and puts the
  destination back as it was if it cannot finish:
  - Before anything moves, every staged name must be there and no two may be
    the same entry (`os.SameFile`), else `ErrNameClash`. The staging folder is
    inside the destination, so names it cannot tell apart are names the
    destination cannot tell apart. A name that was not agreed and is there
    refuses the commit with `ErrDestinationExists`.
  - Every move the commit makes takes a free name only (`moveInto`): it fails
    with `fs.ErrExist` when the name is taken and replaces nothing, so a name
    that was free when it was checked and is taken when the entry arrives
    refuses the commit with `ErrDestinationExists`. That holds for a name
    that was not agreed, and for an agreed one where something new turned up
    after the old entry was moved aside. Check and move are one step:
    `renamex_np(RENAME_EXCL)` on macOS, `renameat2(RENAME_NOREPLACE)` on
    Linux, `MoveFileEx` without the replace flag on Windows.
  - A disk that has no such step (exFAT on macOS answers "not supported")
    takes the name another way that fails if it is taken, so it still
    replaces nothing (`moveWithoutDiskSupport`): a folder is made empty under
    the name and the staged folder moved over it, which the system refuses
    once anything is in it; a file gets a second name (hard link) and loses
    the first; a file on a disk without hard links is copied into a file
    created with `O_EXCL`, which costs a second write of that file and room
    for it; a symbolic link is made again. Anything else there (a socket, a
    device) is refused. If the old name then cannot be removed, the new one
    is given up again, so a move that fails leaves the entry where it was.
  - An entry being replaced is moved into a hidden `.luxury-yacht-replaced-*`
    folder beside it, under the spelling the disk has for it (a name that
    differs only by case; never an unrelated hard link), and is deleted
    only once every new entry is in place. If any step fails, the new entries
    go back to staging and the replaced ones return. One that cannot be
    returned stays in that folder, which is then kept and named in the error;
    an entry that cannot be taken back out is reported too.
  - Undoing touches only what the commit itself put there, as it put it
    there. A move reports the entry it took and the entry that now holds the
    new name (`movedEntry`; they differ only where the disk forced a copy),
    and the commit keeps the second as what landed, with a sum of everything
    the entry held below itself when it was staged (`contentsOf`: each path
    with its mode, size and modification time). Before taking a landed name
    back, `takeBack` looks at what is under it:
    - an entry that is not the same file to the system is another program's
      and is left where it is, silently: it is not the copy's;
    - the landed entry that another program has written to, or a landed
      folder it has added to, removed from or written in at any depth
      (`sameEntry`, `holdsWhatLanded`), holds that program's work. It stays
      where it landed and the failure says so (`ErrChangedKept`), so a failed
      copy that leaves something behind names it.
    What the move back then took is checked the same way, since a name can be
    swapped between the look and the move; an entry that turns out not to be
    the commit's is moved back to its name, or, when that name has been taken
    again, kept in the set-aside folder and named in the error. It is never
    left in the staging folder, which is deleted. The sum costs one more
    walk of what was just extracted per commit, and one on undo.
  - Not closed: a write that leaves a file's size and modification time as
    they were is not seen.
  - The moves that take two steps (a second name, a copy, a remade link or
    folder) follow the same rule: the old name is removed only while it is
    still the entry the move read (`leaveOldName`), and a folder made to hold
    a name is removed only if it is still that folder (`removeFolderIfSame`).
  - Once every entry has landed the copy has happened. Deleting what was
    replaced retries after making its folders writable (a read-only folder
    inside it blocks a plain delete). If it still cannot be deleted the copy
    ends with `ErrReplacedKept`, whose message says the copy finished and
    names the folder that holds what is left.
  - An original that cannot return because its name was taken meanwhile
    stays in the set-aside folder like any other that cannot be returned.
  - Not closed: nothing sweeps a staging or set-aside folder left by a crash; the
    set-aside one holds the user's files, so it is never deleted unasked. A
    folder that is itself read-only cannot be moved aside, so replacing it
    fails with the permission error and changes nothing. A copy that ends
    with `ErrReplacedKept` reports `failed` although its files landed.
- An upload zeroes ownership in the archive, so a root process in the container
  does not chown files to the local user's uid. A cancelled or failed upload
  may leave partial files in the container; nothing there can roll them back.
- An upload runs one tar per kind of name (`filetransfer.UploadSteps`),
  because tar keeps or replaces for a whole archive:
  - The names that were not agreed go first, to `tar -xmkf`. `-k` keeps every
    file already there and reports it as an error, so a file that appears
    after the start check is still not replaced. GNU tar carries on with the
    other entries and exits non-zero; BusyBox tar stops at the first. A
    failed step ends the copy, so nothing agreed is replaced after it.
  - The agreed names follow, to `tar -xmf`, as `kubectl cp` runs it: files are
    replaced and an existing folder gains the uploaded entries.
  - `-k` keeps files, not folders: both tars add to a folder that is already
    there and exit with success. So before the first tar, each top-level
    folder among the names that were not agreed is made with
    `mkdir -m <mode> <path>`, one exec per folder (`filetransfer.ClaimFolder`,
    `claimNewFolders`). The start check said the name was free, and `mkdir`
    fails if it has been taken since, by a folder, a file or a link. That
    ends the upload with the container's explanation before anything is
    written. One exec per folder is what tells the upload which folders are
    its own, at the cost of one round trip per new top-level folder before
    the first byte is sent.
  - Every new top-level folder that was not agreed must be claimed that way.
    A container without `mkdir` cannot take a name, so an upload that has to
    make a folder there is refused before anything is written
    (`MissingTool: "mkdir"`); an upload of files only, or into agreed
    folders, needs no `mkdir` and goes on.
  - The `-xmkf` step is sent a folder only under a name the upload claimed
    (`UploadStep.Keeps`, `TarSource.MayBeFolder`, `uploadSource`). A name
    that was a file when the upload was checked and is a folder when it is
    archived has no claim, and stops the step with
    `filetransfer.ErrBecameFolder` before anything of it is sent.
  - An upload that does not complete removes nothing in the container, the
    folders it made included: they stay, empty or part-filled, and the next
    try asks before replacing them. A command removes by name, and between
    `mkdir` and a later `rmdir` another writer can put its own folder under
    that name.
  - Not closed: `tar` also writes by name. A writer that replaces a claimed
    folder after its `mkdir` gets the upload's entries in its replacement.
    Closing that needs the upload to write into a folder of its own in the
    container and move the result into place, which is a different design.
  - An upload completes only if its `tar` read what was sent. `WriteTar`
    writes every entry before the marker that ends an archive, and reports a
    marker that could not be written as `ErrEndMarkerUnwritten`. A command
    that exits with success after it stopped reading earlier than that fails
    the copy as incomplete (`uploadArchive`). Not closed: an archive small
    enough to sit whole in the connection's buffers is written in full
    whether or not the command reads it, so a command that exits 0 without
    reading is not noticed there; a real `tar` given no input exits non-zero.
  - GNU tar leaves the mode of a folder that is already there, so `mkdir`
    sets it: the local folder's, always writable by its owner and never by
    group or others. That is what tar gives an ordinary user under the usual
    umask. It differs in one case: GNU tar running as root keeps group and
    other write bits, which the top folder now lacks while the folders inside
    it still get them. BusyBox tar sets the archive's mode on the folder
    itself, whatever `mkdir` gave it.
  - A container without `ls` cannot answer the start check and the upload goes
    on, protected by `-k` and `mkdir`; a check that was cut off fails it.
  - The tar commands, the `ls -d` check and the `mkdir` claim were run
    against GNU tools (`debian:stable-slim`) and BusyBox (`busybox:stable`)
    in local containers, not only against the test fixture.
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
  it and wait, bounded by `config.FileTransferStopTimeout`, until it has removed
  its staging folder. A copy that is still being checked is not registered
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
  name already taken) are routine too. Neither is an application failure.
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
  answered. Replace sends exactly those names in `Replace`; Keep Existing
  copies nothing.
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
  after it started: an upload stopped part-way can leave files and folders
  behind, and a failed download may have been refused for a name that
  appeared while it ran. A copy cancelled before it started wrote nothing and
  lists nothing. A start call that fails after the dialog has closed lists
  nothing.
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

- Commands, tar streams, listing parsers and local staging:
  `backend/internal/filetransfer`
- Listing and copy commands, lifecycle and cleanup:
  `backend.OperationsCoordinator`, implemented by `backend/file_transfers.go`
- Local folder listing: `backend/desktop_shell_local_files.go`
- Browser UI: `frontend/src/modules/file-copy`. It opens from the Pod Actions
  menu and from the Shell tab's session bar, which passes the connected
  container.

## Validation

The Windows Hidden attribute path (`hidden_windows.go`) and the Windows move
that takes a free name only (`move_windows.go`) are compile-checked only;
verify them on Windows before relying on them. The move, and the undo that
takes back only the commit's own entries, were run on macOS (APFS, and an
exFAT disk image for the path without a single step, where a move is a copy
and the entry in staging is not the file that landed) and on Linux by
running the package's tests, built for Linux, in a container.

Run the backend tests for `backend/internal/filetransfer` and the
`file_transfers` cases in `backend`, and the `file-copy` and Shell frontend
tests. They cover listing, both directions, name clashes, cancellation,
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
