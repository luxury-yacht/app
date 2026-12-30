### Added

- Settings → Advanced now lets you choose how many clusters stay live in the background, and how much of your computer's memory cluster data can use before background clusters are paused.

### Changed

- The memory limit for background clusters now depends on how much memory your computer has, instead of a fixed 1 GiB. Above it, clusters are paused one at a time, starting with the one you viewed longest ago.

### Fixed

- Large clusters where many objects are changing use far less CPU, both in view and in the background.
- With two or more very large clusters open, the ones in the background no longer reload over and over.
