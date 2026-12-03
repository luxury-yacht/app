### Added

- Copy files to and from containers.
  - Open it from a Pod's Actions menu, or from the Shell tab while a shell is connected.
  - Browse both sides in two panes, select what you want, and copy it to the folder shown on the other side.
  - Asks before replacing files or merging folders, shows progress, and can be cancelled.
  - The container needs `tar`, and `find` or `ls`, so minimal images may not support it.
