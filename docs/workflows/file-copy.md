# Container File Copy Contract

Copy Files moves files and folders between this computer and a container of a
Pod. It is a cluster-scoped runtime operation
([operation-lifecycle.md](operation-lifecycle.md)) that uses the same
`pods/exec` access as a shell ([shell-debug.md](shell-debug.md)).

## Agent Contract

- A copy is a tar stream over `pods/exec`, the mechanism `kubectl cp` uses, so
  the container needs `tar`. Browsing a container folder runs `ls -1Ap`, then
  `stat -c` in batches for size, time and real kind. A container without `ls`
  cannot be browsed and one without `stat` lists names only; both are normal
  outcomes of minimal images and are reported as data
  (`ContainerDirectoryListing.MissingTool`, `DetailsAvailable`), never as
  errors. A copy that fails for lack of `tar` names it in
  `FileTransferProgressEvent.MissingTool`.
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
  means none can be read as an option. A download archives `./<name>` from the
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
    agreed to be replaced. A requested entry that held nothing copyable (a link that
    points at nothing) is left out; the copy fails only when nothing at all
    landed.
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
  - An upload that does not complete, for any reason (a name was taken, no
    `tar`, a failed tar, a cancel), gives back the folders it made
    (`releaseFolders`): `rmdir`, which removes only an empty folder, a batch
    of folders per exec, so what tar already wrote stays. It runs on its own
    context, bounded by `config.FileTransferReleaseTimeout`, because the
    copy's context is over after a cancel. Without it an empty folder would
    stay and the next try would be asked to replace a folder the app made. A
    `mkdir` that was cut off may or may not have made its folder; that one is
    not removed, because it may not be the upload's.
  - GNU tar leaves the mode of a folder that is already there, so `mkdir`
    sets it: the local folder's, always writable by its owner and never by
    group or others. That is what tar gives an ordinary user under the usual
    umask. It differs in one case: GNU tar running as root keeps group and
    other write bits, which the top folder now lacks while the folders inside
    it still get them. BusyBox tar sets the archive's mode on the folder
    itself, whatever `mkdir` gave it.
  - A container without `ls` cannot answer the start check and the upload goes
    on, protected by `-k` and `mkdir`; a check that was cut off fails it. A
    container without `mkdir` cannot make the claim and the upload goes on
    protected by `-k` alone, which keeps files but adds to a folder that
    appeared since the check.
  - The tar commands, the `ls -d` check and the `mkdir`/`rmdir` claim were run
    against GNU tools (`debian:stable-slim`) and BusyBox (`busybox:stable`)
    in local containers, not only against the test fixture.
- `StartFileTransfer` returns once the copy is registered and running
  (`FileTransferStart.Transfer`), or with the names to agree first and no
  copy (`Existing`). Progress and the single final status (`completed`, `failed`, `canceled`)
  arrive as `file-transfer:progress` events keyed by the returned id. A short
  copy can end before the start call returns, so a consumer subscribes first
  and keeps early events until it knows its id. Byte counts are file content,
  not archive framing, so they compare directly with listed sizes. An upload
  knows its total; a download's total is whatever the listing knew.
- A copy registers with the runtime-operation registry at its cluster's
  operation epoch before its stream starts. Cluster removal and shutdown cancel
  it and wait, bounded by `config.FileTransferStopTimeout`, until it has removed
  its staging folder. `CancelFileTransfer` is idempotent. A cancelled copy
  reports `canceled`, never a failure. The copy's worker cancels its own
  context when it ends, however it ends, after the final event (which reads
  the context to tell cancelled from failed).
- The Copy Files dialog owns its copy: closing the dialog (or unmounting it)
  cancels a running copy, and nothing else shows its progress. A file copy has
  no Sessions row.
- Failures of the container's commands are the container's outcome
  (`errorstatus.ClusterOutcome`) and carry its own stderr as the message.
  Failures of this computer's filesystem (a missing or unwritable folder, a
  name already taken) are routine too. Neither is an application failure.
- The local pane lists folders through `DesktopShell.ListLocalDirectory`. Its
  path is free text typed by the user, so a path that cannot be listed is a
  routine outcome. An empty path opens `~/Downloads`, or the home folder when
  there is none; a leading `~` is the home folder.

## Browser Rules

- A pod's only container opens by itself. A pod with more than one waits for
  the user to pick a container, and runs nothing in any of them until then;
  init containers never count. An opener may name the container: the Shell tab
  passes the one its shell is connected to, which the user already chose.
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
  start call starts a copy or fails.
- The question belongs to the copy it was asked about (`replaceQuestion`:
  container, both folders, names, replaced names). Any change to one of them
  withdraws it, so an answer never agrees to a copy that was not asked about;
  that includes an answer from the backend that arrives after the selection
  changed, or after the copy was cancelled.
- A copy that fails lists the destination folder again (`onFailed` in
  `useFileTransfer`): a failed upload can leave files behind, and a failed
  download may have been refused for a name that appeared while it ran. A
  start call that fails after the dialog has closed lists nothing.
- A selection ends when its pane shows another folder.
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
verify them on Windows before relying on them. The move was run on macOS
(APFS, and an exFAT disk image for the path without a single step) and on
Linux by running the package's tests, built for Linux, in a container.

Run the backend tests for `backend/internal/filetransfer` and the
`file_transfers` cases in `backend`, and the `file-copy` and Shell frontend
tests. They cover listing, both directions, name clashes, cancellation,
cluster removal, missing tools and unsafe archives against a scripted
container. The link commands (`stat -L`, `tar chf`, `tar cf … ./name/.`)
and hard-link entries were checked against GNU tar (`debian:stable-slim`) and
BusyBox tar (`busybox:stable`) in local containers, through `Extract`. Verify
against a real cluster before release: a GNU image and a BusyBox image differ
in `ls`, `stat` and `tar`, and only the GNU tools have been exercised by hand
through the app.
