### Added

### Changed

- Cost views have toolbar buttons for "Separate idle costs" and "Round to two decimal places", so you no longer have to open Settings to change them.
- Helm releases are now managed with Helm v4. Deleting a release leaves any object that no longer belongs to it or that you can't read, and the app lists what was left, naming the cluster. When a chart hook doesn't finish in time, the error names the hook.

### Fixed

- Helm releases are always read and changed on the selected cluster, even when `HELM_KUBEAPISERVER`, `HELM_KUBETOKEN` or similar variables are set.
- Confirmation dialogs for actions such as delete and rollback show that the action is running and can't be confirmed a second time.
- Clusters opened after launch are named as on their tab in confirmations and notices, instead of by their internal ID.
- Linux packages include AppStream metadata, so software centers show the app's icon and screenshots.
