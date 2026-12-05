### Added

- Edit YAML in object context menus opens the object's YAML tab ready to edit.
- Open Logs and Open Events in object context menus open the object's Logs or Events tab.
- Open Shell in pod context menus opens the pod's Shell tab without connecting.

### Changed

- Right-clicking a table row now highlights it, so it's clear which row the menu belongs to.
- YAML search improvements.
  - Now shows the number of matches and which match position is currently selected.
  - Improved visibility of highlighted search matches.
  - Improved keyboard support for selecting search matches (Enter and arrow keys work while search has focus)

### Fixed

- It's no longer possible to modify YAML when not in readonly mode.
- Open Map on an object whose panel is open in another window now switches that panel to its map.
