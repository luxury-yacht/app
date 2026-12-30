### Added

- Settings → Advanced now lets you choose how many clusters stay live, and how much of your computer's memory cluster data can use before background clusters are paused. Clusters shown in a window are never paused.

### Changed

- The memory limit for background clusters now depends on how much memory your computer has, instead of a fixed 1 GiB. Above it, clusters are paused one at a time, starting with the one you viewed longest ago.
- With several windows open, all windows share one limit of three live clusters by default. While a window shows Global, its last cluster can be paused like any other, unless one of its panels is open. The command palette says so when it could not search that cluster's objects.

### Fixed

- Large clusters where many objects are changing use far less CPU, both in view and in the background.
- With two or more very large clusters open, the ones in the background no longer reload over and over.
- Global → Clusters no longer calls a paused cluster Ready. It shows Paused, and a new Updated column shows how old each paused cluster's data is. Global → Namespaces marks the namespaces of paused clusters with a pause symbol.
- Switching to a paused cluster no longer shows an "object catalog service unavailable" or "context canceled" error. The sidebar also no longer misses optional views, such as cert-manager, when their resource types were added or removed while the cluster was paused.
- Diff Objects now works with paused clusters. Match could say "No match found" for an object that exists, and that cluster's lists stayed on "Loading...".
- Match in Diff Objects shows an error when you aren't allowed to list that kind of object, or when it could not be read. It said "No match found".
- The command palette no longer says that nothing was found while a cluster is still loading. It searches again on its own.
- Browse no longer stays empty after you switch to a paused cluster while auto-refresh is off.
- Browse no longer changes your saved Kinds filter while a paused cluster comes back.
- Closing a cluster's tab lets a paused cluster come back right away, also when the tab was not in view.
- With several windows open, a cluster that a window just left is no longer paused before clusters that were left earlier.
- Panels in their own window keep updating while their cluster isn't in view in the main window. Lists such as a workload's Pods could stop updating.
