### Added

- Webhook configurations show what each webhook checks, which namespaces and objects it applies to, what it calls, and whether requests are rejected or allowed when it fails.

### Changed

- Cost views have toolbar buttons for "Separate idle costs" and "Round to two decimal places", so you no longer have to open Settings to change them.
- A cluster is now identified by the full path of its kubeconfig file and its context. What you saved for a cluster (settings, table layouts, favorites and workspaces) is converted the first time you start this version, for every kubeconfig it finds then. From now on, moving or renaming a kubeconfig file makes it a new cluster.
- Helm releases are now managed with Helm v4. Deleting a release leaves any object that no longer belongs to it or that you can't read, and the app lists what was left, naming the cluster. When a chart hook doesn't finish in time, the error names the hook.

### Fixed

- Helm releases are always read and changed on the selected cluster, even when `HELM_KUBEAPISERVER`, `HELM_KUBETOKEN` or similar variables are set.
- Confirmation dialogs for actions such as delete and rollback show that the action is running and can't be confirmed a second time.
- Clusters opened after launch are named as on their tab in confirmations and notices, instead of by their internal ID.
- Linux packages include AppStream metadata, so software centers show the app's icon and screenshots.
- Two kubeconfig files with the same file name and context name are kept apart as separate clusters. Before, both tabs could act on the same cluster.
- Workloads and Nodes no longer keep showing old values after something changes in the cluster.
- Unsaved YAML edits are kept when you switch clusters, when the object is deleted and recreated, and when a refresh fails. Closing a cluster that has unsaved edits takes you to them first.
- Pod details show each container's own state and restart count.
- Rolling back a StatefulSet during a rollout offers the revision before the one being rolled out.
- Copy and Cut work on text selected in text and number fields, from the keyboard, the Edit menu and the right-click menu. Paste works in number fields too, and a Settings field no longer changes its value when you open its right-click menu.
- Escape closes a right-click menu opened inside a dialog, instead of closing the dialog.
- Changing a kubeconfig folder no longer leaves a cluster stuck on "connecting", a missing or unreadable kubeconfig no longer stops you opening or closing other clusters, and changes to kubeconfig files are always picked up. A cluster that couldn't connect tries again when its kubeconfig is repaired.
- A slow or unreachable cluster no longer holds up the other clusters you open with it. An unreachable cluster shows "Reconnecting" instead of "Connected — restricted access", and it loads by itself once it answers.
- A cluster where you can't list namespaces no longer gets stuck on "Loading namespaces", in the sidebar after you reopen its tab or on the Overview.
- Pointing a kubeconfig context at another server no longer leaves the old server's objects in the tables.
- On the Global tab, Close no longer closes a cluster you can't see. Choosing a cluster with a shortcut or the command palette takes you to it.
- CPU and memory totals leave out finished pods and include sidecar containers. A node's pod count leaves out finished pods too, so it matches what counts toward the node's limit.
- Pod, Job and CronJob statuses match what is happening, such as a Job between retries or a pod with one finished container. READY counts sidecars, and OOMKilled shows as an error.
- Tables sort correctly by capacity, node version, storage class, access modes, grant scope, and autoscaling target and replicas. RBAC objects whose names differ only by case are listed separately.
- Resizing, maximizing, tooltips, long logs, diffs, the object map and selecting text in the shell work at every zoom level.
- YAML shows quotes and very large numbers exactly as the cluster stores them, and objects with thousands of keys open without a long wait.
- Saving YAML no longer rounds very large numbers, or says the object has other changes when only the quotes or layout you typed differ.
- Deleting an object's last label or annotation in the YAML editor no longer removes ones that something else added while you were editing.
- Saving an edit to a PodDisruptionBudget no longer undoes changes someone else made to other labels in its selector.
- When you and someone else changed the same field in the YAML editor, you can also pick their value after deleting the block it's in, and picking yours again restores what you had.
- The YAML editor always shows your latest text when you type and then quickly switch a field between their value and yours.
- Saving YAML no longer asks about taking over a field you didn't change, such as a Deployment's revision after someone else updated it.
- Saving YAML now changes the right entry when an object uses the same port number for TCP and UDP. Before, it could change the other port or drop a new one. The same goes for topology spread constraints with the same key.
- The YAML editor now points out an unfinished list entry, such as a `- ` with nothing after it, by its line number instead of saving it or showing raw data. Line numbers in other YAML errors were one too high and are now right.
- The shell uses the size of its panel as soon as it opens, and non-English characters display correctly.
- Gateway API resources appear shortly after you install the Gateway API on a connected cluster, and the Network view no longer keeps waiting when an older version of it is installed.
- Best Practices counts a readiness probe on a sidecar, checks the memory and CPU settings of sidecars, and checks StatefulSets whose Services each select one pod.
- Custom resources stay listed in Browse while their definition is moving to a new version, and the Kinds filter lists every kind in the table.
- The Attention count no longer stays out of date after you switch between clusters.
- An open namespace view stays open when your permissions or namespace scope change, instead of asking you to select a view.
- "Trigger now" works for CronJobs with long names, and "Next Scheduled" uses UTC when the CronJob sets no time zone.
- A table's sort, filter and column changes are saved even if you leave the view right away.
- Docked panels come back after a window reloads or recovers from an error. Before, they were gone, opening the same object did nothing, and saving a workspace failed.
- A docked panel keeps its size when a saved workspace opens maximized, or when you make the window smaller and then larger again.
- The Global Clusters and Namespaces tables keep their columns, sorting and filters after a restart.
- When a saved workspace can't be opened, the message says why and names the clusters that weren't found.
- Smaller fixes: spaces before or after log filter text are ignored, the sidebar keeps its highlight after you visit Global, Escape cancels an edit in Settings instead of closing it, log colors reset correctly, and cordoning one node no longer closes another node's dialog.
