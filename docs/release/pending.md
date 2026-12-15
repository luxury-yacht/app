### Added

- NEW -- Best Practices view, under Insights, flags workloads that miss security, reliability or resource best practices.
  - Security checks follow the Pod Security Standard each namespace declares, or Baseline if it declares none.
  - Each finding has a severity and explains the risk and how to fix it.
  - Findings can be ignored (like in the Attention view) per object, per cluster, or globally.
  - Pods and workloads also show their findings in the Details tab of the Object Panel.
- NEW -- First-class support for Flux.
  - Kustomizations, HelmReleases, and their sources show their status and revision.
  - Kustomizations and HelmReleases list the objects they deploy, and those objects link back to them.
  - Reconcile, Suspend, and Resume are in the Actions and right-click menus.
  - Attention flags Flux objects that aren't ready.
- NEW -- Service accounts have a Permissions section in the Details tab of the Object Panel, showing what the service account can do, cluster-wide and in each namespace, and which binding and role grant it.
- IMPROVED -- Argo CD support.
  - Applications show the resources they manage, their sources, and their last sync in the Details tab.
  - Applications can be refreshed from the Actions and right-click menus, and opened in Argo CD's web UI.
  - Objects deployed by Argo CD link to the Application that manages them.
  - The Argo CD table added an Auto Sync column.
- NEW -- Linux packages include AppStream metadata, so software centers show the app's icon and screenshots.

### Changed

- The command palette now opens with either Cmd/Ctrl+K or Cmd/Ctrl+Shift+P
- Removed the Resources expandable category from the sidebar. Views that were listed under Resources moved up one level for faster access.

### Fixed

- A row opened in the Nodes and Workloads tables no longer shifts sideways when you scroll the table horizontally.
