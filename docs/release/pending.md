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

- Object actions
  - Returning to a panel during a restart or cordon keeps the confirmation busy until the request finishes.
- Tables
  - Page turns keep the right rows when objects are added or removed ahead of a middle page.
  - Go to Table highlights the selected object even when its page is already open.
  - If rows are added or removed while you’re on the last page, the table corrects the range or returns to the first page when the last page disappears.
  - Go to Table opens the page containing the selected custom resource in views such as Argo CD.
  - With auto-refresh paused, opening a custom resource page still loads details such as project and health.
  - Previous from page two shows new rows that sort ahead of the old first row, including in Browse, Pods and Workloads.
  - If a page change fails, the current page keeps receiving updates and the page number stays in sync.
  - Pod tables explain when missing ReplicaSet or Job access prevents them from finding a Deployment’s or CronJob’s Pods.
  - If a permission check fails to get an answer, the table keeps readable resources visible and retries the check.
- Clusters
  - Removing a kubeconfig folder keeps a hidden panel open while its action is still running.
  - With auto-refresh paused, opening a cluster loads its namespaces and installed extensions even when no other cluster is open.
  - Removing a kubeconfig search path waits for you to save or discard unsaved edits in affected windows, including undocked panels.
  - With auto-refresh paused, switching to a cluster that’s still connecting loads its namespaces once it’s ready.
  - Changing kubeconfig search paths in Settings updates all windows and keeps closed cluster tabs closed.
  - After access changes, views discard data from the old permissions, including retained log lines.
  - With auto-refresh paused, Refresh Now updates custom resource details even when the same objects are still listed.
