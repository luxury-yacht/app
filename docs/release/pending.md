### Added

- Webhook configurations list their webhooks in the Details tab of the Object Panel, with what each one checks, where it applies, what it calls, and what happens if that fails.
- Linux packages include AppStream metadata, so software centers that support it, such as GNOME Software and KDE Discover, can show the app's icon and screenshots.

### Changed

- Clusters are now identified by their kubeconfig file's full path and context, to prevent conflicts between files that have the same filename but are in different directories.
  - Your saved settings, table layouts, favorites, and workspaces are converted the first time you start this version.
  - Moving or renaming a kubeconfig file now makes it a new cluster.
  - Clusters that share a name now show their kubeconfig file's name, or its full path if those match too, in more places than just their tabs.
- Some numbers and statuses will look different, because they're now correct.
  - CPU and memory totals count sidecars and leave out finished pods. Node pod counts leave out finished pods too.
  - Pod, Job, and CronJob statuses match what's happening. READY counts sidecars, and OOMKilled shows as an error.
  - Each container in a pod shows its own state and restart count.
  - A failed Job's duration stops counting when it fails.
  - "Next Scheduled" uses UTC when a CronJob sets no time zone.
  - Best Practices checks sidecars, and recognizes Services that select a single StatefulSet pod, so you may see new findings.
- Helm releases are now managed with Helm v4.
  - Releases installed with Helm v3 still open, roll back, and delete.
  - If deleting a release leaves objects behind, the app lists them.
- Cost views have toolbar buttons to separate idle costs and to round to two decimal places.

### Fixed

- Connecting to clusters
  - A slow or unreachable cluster no longer holds up the others, and it loads by itself once it answers.
  - An unreachable cluster is no longer shown as connected. Its status says the app is trying to reconnect.
  - Clusters no longer get stuck on "connecting" or "Loading namespaces".
  - A new OpenID Connect login works without a restart, and a renewed one is no longer lost when it can't be saved to the kubeconfig.
- Kubeconfig files
  - Clusters that work with `kubectl` are no longer missing or marked as invalid when the file has "token", "credential" or "cache" in its name, uses relative certificate paths, or has no user because it connects through `kubectl proxy`.
  - Changes are always picked up, and a missing or unreadable file no longer stops you opening or closing other clusters.
  - After you point a file at another server or account, actions wait for the new connection instead of using the old one. They also wait while the file can't be read.
  - Once the new connection is ready, objects from the old server no longer stay in the tables, and lists the old account couldn't read load by themselves.
- Helm releases are always read and changed on the selected cluster, even when Helm environment variables point somewhere else.
- Tables
  - They stay up to date, sort correctly, and remember your layout.
  - Gateway API and custom resources no longer go missing while they're being installed or upgraded.
  - Pressing Enter on a link opens only that link, not its row as well.
  - The Kinds filter lists every kind in the table, and RBAC objects whose names differ only by case are listed separately.
- Namespaces
  - One that looks empty shows "Unknown" for workloads, and is no longer dimmed, when you don't have permission to see everything that could be running in it.
  - If you've limited a cluster to certain namespaces, empty ones no longer stay on "Unknown" or "Loading".
  - An open namespace view stays open when your permissions or namespace scope change.
- YAML editor
  - Unsaved edits are kept when you switch clusters or a refresh fails.
  - Saving no longer changes the wrong port when TCP and UDP share a number, or rounds very large numbers.
  - Saving no longer undoes someone else's changes to a PodDisruptionBudget's selector, or removes labels they added when you delete your last one.
  - When you both changed a field, you can pick their value even after deleting the block it's in, and picking yours again restores what you had.
  - Unfinished list entries show an error instead of being saved, and text such as an unquoted `*.example.com` shows one instead of breaking the editor. Errors point to the right line.
  - There are fewer false warnings, and large objects open faster.
- Workload and node actions
  - If an object is replaced by a new one with the same name while its dialog is open, deleting, restarting, scaling, suspending, cordoning or draining it leaves the new one alone.
  - Confirmation dialogs show when an action is running, can't be confirmed twice, and always use the cluster's name.
  - Rolling back a StatefulSet during a rollout offers the right revision.
  - "Trigger now" works for CronJobs with long names, and more than once in the same second.
  - A running drain can always be cancelled, even while its cluster is reconnecting.
  - Cordoning one node no longer closes another node's dialog.
- Windows, tabs, and workspaces
  - On macOS 26 and later, windows no longer stay blank or show old content while they load.
  - On Linux, closed windows no longer leave web processes running.
  - Docked panels come back after a window reloads, and keep their size.
  - On the Global tab, Close no longer closes a cluster you can't see, and choosing a cluster with a shortcut or the command palette takes you to it.
  - The sidebar keeps its highlight after you visit Global.
  - If a saved workspace can't be opened, the message says why and names the clusters that weren't found.
- Text fields and zoom
  - Copy, Cut, and Paste work in text and number fields.
  - Escape closes the right-click menu or cancels the Settings edit you're in, instead of closing the whole dialog.
  - Resizing, tooltips, and text selection work at every zoom level.
- Shell and logs
  - The shell fits its panel as soon as it opens, and shows non-English characters correctly.
  - Log colors reset correctly, and spaces before or after the filter text are ignored.
  - Changing "Max containers per tab" in Settings applies to live logs right away, including in tabs that are already open.

### Security

- When a kubeconfig file can't be parsed, the app's log and error messages no longer repeat parts of it, which could include secrets.
