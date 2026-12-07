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

- Pods opened under a Workloads or Nodes row:
  - Slimmer toolbar, so the pods start closer to their row
  - No Kind column, and the table sits inset on both sides
- Dialogs dim the app behind them without blurring it, like the command palette
- Dialogs come in a few standard sizes, so similar dialogs open at the same size

### Fixed
