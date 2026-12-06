### Added

- Added "Open Logs", "Open Events", "Edit YAML", and "Open Shell" to right-click context menus for objects that support those operations
- Added a "Preserve background" theme option (Settings → Appearance) that keeps the tint off the main background so text stays readable. It's on by default, and light and dark mode each have their own setting.

### Changed

- Right-clicking a table row now highlights it, so it's clear which row the menu belongs to.
- YAML search improvements.
  - Now shows the number of matches and which match position is currently selected.
  - Improved visibility of highlighted search matches.
  - Improved keyboard support for selecting search matches (Enter and arrow keys work while search has focus)
  - Search no longer clears while you edit or when the YAML refreshes.
- Theme improvements.
  - Each window now properly uses the theme that matches its own cluster. Switching clusters in one window no longer changes another window's colors.
  - Color changes apply automatically (no longer prompts to save as default). Use the reset buttons to undo changes.
  - The theme tint is now picked with color swatches and Strength and Brightness presets. Turn on Fine-tune colors to show Tint, Strength, and Brightness sliders for values between the presets.

### Fixed

- It's no longer possible to modify YAML in readonly mode.
- Colors now update right away when you change the appearance.
  - Pod colors in merged logs follow light/dark mode switches.
  - Log and shell terminals pick up tint and accent changes.
