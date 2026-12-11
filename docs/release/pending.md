### Added

- Argo CD objects have their own Argo CD tab in the object panel; the Details tab keeps their status and key facts.
  - Applications list the resources they manage, grouped by kind, with Argo CD's sync and health and problems listed first.
  - Managed resources in the cluster you're viewing open in the object panel.
  - The Details tab shows how many managed resources are out of sync.
  - Sources show each repository, path or chart, and the revision Argo CD resolved; web repositories open in your browser.
- Argo CD Applications can be refreshed from the object panel's Actions menu or a table row's right-click menu.
  - Refresh and Hard Refresh are unavailable while a refresh is still pending.
- Argo CD Applications have an "Open in Argo CD" action that opens them in Argo CD's web UI, using the address set in Argo CD's settings.
  - The Sync status in the Details tab and the Managed Resources heading in the Argo CD tab have a link icon that opens the same page.
- Objects deployed by Argo CD show the Application that manages them in the Details tab.
- Argo CD Applications show when they last synced and who started it, in the Sync section of the Argo CD tab.
  - Each sync shows when it deployed, who started it, and which revisions it deployed.

### Changed

- The command palette now opens with Cmd/Ctrl+K, and the menus show that shortcut.
  - Cmd/Ctrl+Shift+P still opens it too.
