### Added

- Copy files to and from containers.
  - Open it from a Pod's Actions menu, or from the Shell tab while a shell is connected.
  - Browse both sides in two panes, select what you want, and copy it to the folder shown on the other side.
  - Asks before replacing files or merging folders, shows progress, and can be cancelled.
  - The container needs `tar`, and `find` or `ls`, so minimal images may not support it.

### Changed

- YAML search shows how many matches there are and which one is current, such as `2/6`.
  - Every match is highlighted, including different-case and regular-expression matches, and the current match has a solid fill.
  - Enter, Shift+Enter and the arrow keys cycle through matches while the search field keeps focus; clicking the count focuses the field.

### Fixed

- Outside edit mode, YAML views no longer show a text cursor or let Backspace, Enter, Tab or drag-and-drop change the text.
