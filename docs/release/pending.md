### Added

- Settings → Advanced now lets you choose how many clusters stay live in the background, and how much of your computer's memory cluster data can use before background clusters are paused.

### Changed

- The memory limit for background clusters now depends on how much memory your computer has, instead of a fixed 1 GiB. Above it, clusters are paused one at a time, starting with the one you viewed longest ago.

### Fixed

- Large clusters where many objects are changing use far less CPU, both in view and in the background.
- With two or more very large clusters open, the ones in the background no longer reload over and over.
- Global → Clusters no longer calls a paused cluster Ready. It shows Paused, and a new Updated column shows how old each paused cluster's data is.
- Panels in their own window keep updating while their cluster isn't in view in the main window. Lists such as a workload's Pods could stop updating.
