# Backend Checklist

Without an area, sample packages across the Go backend. Example areas:
`refresh`, `resources`, `portforward`, `objectcatalog`. Open frontend contracts
only when a candidate crosses into a frontend consumer.

| Tier | Category | Look for |
| --- | --- | --- |
| Security | Input validation | Unvalidated user/API input reaching `os/exec`, `filepath.Join`, label selectors, or K8s API calls |
| Security | Secret exposure | Tokens, secrets, or kubeconfig credentials logged, returned in errors, or stored in plain text outside the intended persistence layer |
| Security | RBAC gaps | K8s writes or operations that skip permission/capability checks |
| Security | Concurrency | Shared mutable state (maps, structs) touched by several goroutines without synchronization |
| Security | Error handling | Swallowed errors (`_ = f()`) or sensitive details in errors sent to the frontend |
| Security | Dependency risk | `go.mod` versions with known CVEs |
| Stability | Resource leaks | Unclosed HTTP bodies; watchers, informers, or goroutines not stopped on context cancellation |
| Stability | Nil safety | Dereferences of optional K8s pointer fields without nil checks |
| Stability | Error propagation | `return err` without `fmt.Errorf("doing X: %w", err)` context |
| Stability | Context discipline | Long operations ignoring cancellation; blocking calls without timeouts |
| Stability | Graceful shutdown | Goroutines, resources, or watchers that outlive app shutdown or ignore stop channels |
| Stability | Multi-cluster | Paths that assume one cluster or ignore `clusterId` |
| Performance | Redundant K8s calls | Consolidatable calls, or fetching data the object catalog already has |
| Performance | Missing caching | Repeated expensive work whose result is stable within a refresh cycle |
| Performance | Allocation waste | Unsized slices/maps in hot paths, string concatenation in loops, copies of large structs |
| Performance | Blocking bindings | Synchronous work on the Wails binding thread that should be async |
| Performance | N+1 | Per-item API calls where a list call would work |
| Simplicity | Dead code | Exported functions/types with no callers, unreachable branches, commented-out blocks |
| Simplicity | Duplication | Copy-pasted logic across resource handlers or packages |
| Simplicity | Over-abstraction | Single-implementation interfaces, value-free wrappers, needless indirection |
| Simplicity | Consolidation | Near-identical small functions that could be unified |
| Simplicity | Stale patterns | Patterns the rest of the codebase has moved away from |

Cross-boundary effects to note: the frontend assumes a response shape the fix
would change, must stop sending certain data, or could simplify its caching
after the fix.

`gofmt` owns formatting.
