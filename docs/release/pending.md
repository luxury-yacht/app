### Added

- A Best Practices view, under Insights, flags workloads that miss security, reliability or resource best practices.
  - Security checks follow the Pod Security Standard each namespace declares, or Baseline if it declares none.
  - Each finding has a severity and explains the risk and how to fix it.
  - Findings can be ignored, as in Attention.
  - Pods and workloads show their findings in the Details tab.
- Flux support, in a new Flux view under each namespace.
  - Kustomizations, HelmReleases and their sources show their status and revision.
  - Kustomizations and HelmReleases list the objects they deploy, and those objects link back to them.
  - Reconcile, Suspend and Resume are in the Actions and right-click menus.
  - Attention flags Flux objects that aren't ready.
- Improved Argo CD support.
  - Applications show the resources they manage, their sources and their last sync in the Details tab.
  - Applications can be refreshed from the Actions and right-click menus, and opened in Argo CD's web UI.
  - Objects deployed by Argo CD link to the Application that manages them.
  - The Argo CD table added an Auto Sync column.
- Service accounts have a Permissions section in the Details tab showing what the account can do, cluster-wide and in each namespace, and which binding and role grant it.

### Changed

- The sidebar no longer has a Resources group: views like Nodes, Workloads and Pods are listed directly under Cluster and under each namespace.
- The Argo CD table's Sync column is now called Status.
- The command palette opens with Cmd/Ctrl+K; Cmd/Ctrl+Shift+P still works.

### Fixed

- A row opened in the Nodes and Workloads tables no longer shifts sideways when you scroll the table horizontally.
