### Added

### Changed

- Cost views have toolbar buttons for "Separate idle costs" and "Round to two decimal places", so you no longer have to open Settings to change them.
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
