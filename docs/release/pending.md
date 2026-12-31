### Added

- Control over paused clusters. To save memory and CPU, the app keeps a limited number of open clusters updating and pauses the rest until you switch to them.
  - Settings → Advanced sets how many clusters stay live, and how much memory cluster data can use before more are paused. Clusters in view are never paused.
  - Global → Clusters shows which clusters are paused and how old their data is. Global → Namespaces marks their namespaces.

### Changed

- Default max memory use for cluster data is now 25% of your computer's memory instead of 1 GiB.
- Up to 10 clusters now stay live by default, across all windows. Before, only the clusters in view and two others did.
- Tables that are missing data say what is missing in a note below the table, instead of showing "Partial". They also say when some of a cluster's namespaces can't be read.

### Fixed

- Large clusters
  - Clusters where many objects are changing use far less CPU, both in view and in the background.
  - Very large clusters in the background no longer reload over and over.
- Switching to a paused cluster
  - It no longer shows "object catalog service unavailable" or "context canceled" errors.
  - Browse no longer stays empty while auto-refresh is off, or changes your saved Kinds filter.
  - The sidebar picks up optional views, such as cert-manager, that were added or removed while the cluster was paused.
- Diff Objects
  - Comparing with a paused cluster works: Match finds its objects, and its lists load.
  - Match shows an error when it isn't allowed to look or the lookup fails, instead of "No match found".
- The command palette says when a cluster's objects can't be searched yet, instead of finding nothing, and searches again by itself.
- Windows and tabs
  - Panels in their own window keep updating while the main window shows another cluster.
  - Clusters are paused in the right order when you use several windows.
  - Closing a cluster lets a paused one resume right away.
- Edit YAML, debug containers, and Remove finalizer say clearly when you don't have permission.
- Colors
  - Text on a custom accent color is white or near-black, whichever is easier to read.
  - In dark mode, warnings stay amber instead of taking on your accent color.
