### Added

- Argo CD Applications list the resources they manage in the Overview.
  - Grouped by kind, each shows Argo CD's sync and health, with problems listed first.
  - Resources in the cluster you're viewing open in the object panel.
- Argo CD Applications can be refreshed from the object panel's Actions menu or a table row's right-click menu.
  - Refresh and Hard Refresh are unavailable while a refresh is still pending.
- Objects deployed by Argo CD show the Application that manages them in the Details tab.
- Argo CD Applications show their recent sync history in the Overview.
  - Each sync shows when it deployed, who started it, and which revisions it deployed.

### Changed

- The command palette now opens with Cmd/Ctrl+K, and the menus show that shortcut.
  - Cmd/Ctrl+Shift+P still opens it too.
