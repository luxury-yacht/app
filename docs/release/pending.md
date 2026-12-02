### Added

- Copy Files: copy files and folders between your computer and a container, like `kubectl cp`.
  - Open it from a Pod's Actions menu, or from the Shell tab while a shell is connected.
  - Two panes show a folder on your computer and a folder in the container. Select files or folders on either side and the button copies them to the folder shown on the other.
  - Select several at once as in a file browser: Cmd/Ctrl+click, Shift+click for a range, Cmd/Ctrl+A for everything listed.
  - A pod with more than one container asks which container to browse first.
  - The container side opens in the container's working directory.
  - The folder on your computer is remembered the next time you open it.
  - Hidden files (names starting with a dot, and files your OS marks hidden) are left out until you turn on Show hidden files.
  - Shows progress, can be cancelled, and asks before replacing a file of the same name. A cancelled or failed download leaves no partial file.
  - A symbolic link you select is copied as the file or folder it points to, so the files of a mounted ConfigMap or Secret can be copied. Links inside a copied folder are skipped.
  - The container needs `tar` for copying and `ls` for browsing, so minimal images may not support it.
- A new cluster view, API Resources, lists every object kind the cluster serves, built-in and custom. Similar to using `kubectl api-resources`.
  - Shows each kind's name, short names, API version, and scope, with filters for built-in or custom and for scope. Search also matches short names and API groups.
  - Opening a kind shows its details and a new Explain tab.
    - The Explain tab shows the kind's fields as a tree, with the `kubectl explain` description of the field you select and its allowed values.
    - Custom kinds open their CustomResourceDefinition, which gains the same Explain tab.
- The previous CRDs view has been removed as custom resource definitions are now listed in the API Resources view.
