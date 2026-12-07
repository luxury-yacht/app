### Added

- New Attention findings:
  - Errors
    - Pod IP allocation failed
    - Pod volume setup failed
    - Volume provisioning failed
    - Persistent volume claim lost
    - External secret sync failed
    - Certificate issuance failed
    - Certificate expired
  - Warnings
    - Pod cannot schedule
    - Service has no ready endpoints
    - Node disk pressure
    - Node memory pressure
    - Node PID pressure
    - Node network unavailable
    - Autoscaler unable to scale
    - Certificate expires soon
    - Karpenter node provisioning stalled

### Changed

- ⚠️ Breaking Change -- minimum supported macOS version is now macOS 13 (Ventura)
- Updated styling of the embedded pods table for better visual grouping.
- Removed blur from modal dialogs app-wide for consistency.

### Fixed
