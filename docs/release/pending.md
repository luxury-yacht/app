### Added

- Argo CD objects show more in the object panel's Details tab, with each part in its own section.
  - Applications list the resources they manage, grouped by kind, with Argo CD's sync and health and problems listed first.
  - Managed resources in the cluster you're viewing open in the object panel.
  - Sources show each repository, path or chart, and the revision Argo CD resolved; web repositories open in your browser.
- Argo CD Applications can be refreshed from the object panel's Actions menu or a table row's right-click menu.
  - Refresh and Hard Refresh are unavailable while a refresh is still pending.
- Argo CD Applications have an "Open in Argo CD" action that opens them in Argo CD's web UI, using the address set in Argo CD's settings.
  - The sync status and the Managed Resources heading in the Details tab have a link icon that opens the same page.
- Objects deployed by Argo CD show the Application that manages them in the Details tab.
- Argo CD Applications show their last sync (result, time, who started it and Argo CD's message) in the Details tab's Sync section.
- The Argo CD table has an Auto Sync column showing whether each Application syncs automatically.
- Flux support, in a new Flux view under each namespace.
  - Kustomizations, HelmReleases and their sources show their status, revision, source and interval, with an Overview for each.
  - Kustomizations and HelmReleases list the objects they deploy; those in the cluster you're viewing open in the object panel.
  - Objects deployed by Flux show the Kustomization or HelmRelease that manages them in the Details tab.
  - Attention flags Flux objects that are not ready, and notes suspended ones.
  - Reconcile, Suspend and Resume are in the Actions menu and a table row's right-click menu.
- A Best Practices view, in the sidebar's Insights section after Attention, lists workloads whose configuration misses security, reliability or resource best practices.
  - Security checks follow the Kubernetes Pod Security Standards at the level each namespace declares; namespaces without a level are checked against Baseline.
  - Reliability checks flag bare pods, `latest` or missing image tags, pods behind a Service without a readiness probe, and workloads with several replicas but no PodDisruptionBudget.
  - Resources checks flag containers without a memory limit or without memory or CPU requests.
  - Each finding has a High, Medium or Low severity, and the table lists the worst first.
  - Open a row, or a finding in the Details tab, to see its risk and how to fix it, with an example where one helps.
  - A finding can be ignored for one object, for one cluster or everywhere, as in Attention.
- Pods and workloads have a Best Practices section in the Details tab, with what they would also need to meet the Restricted standard.
- Service accounts have a Permissions section in the Details tab that shows what RBAC lets the account do, grouped by where it applies.
  - Cluster-wide permissions and each namespace's are in separate boxes, each saying how many bindings and permissions it holds.
  - Each grant names the binding and role behind it and how the account is bound to it, including bindings in other namespaces and bindings through groups such as `system:serviceaccounts`.
  - A permission limited to named objects lists each object, such as `secrets/registry`.
  - The permissions every signed-in identity gets are folded into one collapsed group.
  - Notices say when bindings are still loading, can't be read or are outside the namespace scope, and when a binding's role is missing or can't be read.
  - The Overview's Role Bindings and Cluster Role Bindings now include bindings from other namespaces.

### Changed

- The sidebar no longer has a Resources group: views like Nodes, Workloads and Pods are listed directly under Cluster and under each namespace, in the same order.
  - The Cost and Extensions groups show a caret after their name that points down when the group is open.
  - The pod counts that open a pod list in the Nodes and Workloads tables use the same caret.
  - Browse, Events and Map have their own icons.
  - Icons are dimmed except on the selected item and on an expanded namespace or group.
- The Argo CD table's Sync column is now called Status.
- The command palette now opens with Cmd/Ctrl+K, and the menus show that shortcut.
  - Cmd/Ctrl+Shift+P still opens it too.

### Fixed

- A row opened in the Nodes and Workloads tables no longer shifts sideways when you scroll the table horizontally.
