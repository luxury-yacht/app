### Changed

- Live updates
  - Rows and totals update together for the page you’re viewing. When updates arrive in quick succession, the window skips outdated pages.
  - A view waiting for its first result shows when the connection drops and resumes when it reconnects.
- Workloads
  - Deployment figures now use Kubernetes ownership records. Restart counts, CPU usage and memory usage can be lower if the app previously matched Pods by ReplicaSet name alone.
  - The table explains when missing ReplicaSet access prevents it from matching Pods to Deployments.
- Windows
  - Reloading a window restores its open tabs, views, table layouts and docked panels.
  - Moving a cluster tab brings its panels with it. The destination keeps its own view and table layouts if the cluster is already open there.

### Fixed

- Tables
  - Previous from page two shows new rows that sort ahead of the old first row, including in Browse, Pods and Workloads.
  - If a page change fails, the current page keeps receiving updates and the page number stays in sync.
  - Pod tables explain when missing ReplicaSet or Job access prevents them from finding a Deployment’s or CronJob’s Pods.
  - If a permission check fails to get an answer, the table keeps readable resources visible and retries the check.
- Clusters
  - Changing kubeconfig search paths in Settings updates all windows and keeps closed cluster tabs closed.
  - After access changes, views discard data from the old permissions, including retained log lines.
  - With auto-refresh paused, Refresh Now updates custom resource details even when the same objects are still listed.
