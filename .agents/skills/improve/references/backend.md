# Backend Checklist

Without an area, sample packages across the Go backend. Example areas: `refresh`,
`resources`, `portforward`, `objectcatalog`. Open frontend contracts only when a candidate
crosses into a frontend consumer.

- **Security**
  - User or API input reaching `os/exec`, `filepath.Join`, label selectors, or Kubernetes
    calls without validation.
  - Tokens, secrets, or kubeconfig credentials that are logged, returned in errors, or stored
    in plain text outside their intended place.
  - Kubernetes writes or operations that skip permission checks.
  - `go.mod` versions with known CVEs.
- **Stability**
  - Shared maps or structs used by several goroutines without synchronization.
  - Swallowed errors.
  - Unclosed response bodies, and watches or goroutines that outlive cancellation or app
    shutdown.
  - Optional Kubernetes pointer fields used without a nil check.
  - Errors returned without saying what failed.
  - Long operations that ignore cancellation, or blocking calls without a timeout.
  - Paths that assume one cluster or ignore `clusterId`.
- **Performance**
  - Kubernetes calls that could be combined, made per item where a list would do, or skipped
    because the object catalog has the data.
  - Repeated expensive work whose result is stable within a refresh cycle.
  - Unsized slices and maps, string building in loops, or large struct copies on hot paths.
- **Simplicity**
  - Exported code with no callers, unreachable branches, and commented-out blocks.
  - Logic copied across handlers or packages, or near-identical small functions.
  - Single-implementation interfaces and wrappers that add nothing.
  - Patterns the rest of the codebase has moved away from.

Note when a fix changes a response shape the frontend relies on, stops sending data it uses,
or lets it cache less.
