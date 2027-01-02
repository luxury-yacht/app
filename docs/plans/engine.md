# Engine and session verification

The [engine](../architecture/backend-services.md#running-without-a-desktop)
builds the Kubernetes owners for both hosts. Selection stays explicit in
headless use. The desktop retains process initialization, startup selection
restoration, saved-data migration and window readiness. Both use the same
engine start and teardown ordering.

[Session ownership](../architecture/multi-cluster.md#ownership) affects client
installation, auth recovery, kubeconfig edit gates, transport failures, work
slots, lifecycle timers, diagnostics, permission caching, refresh publication,
catalog lookup and retirement. The directory publishes current references
under a short lock. Client creation, network requests, intent handling,
service shutdown and aggregate route swaps stay outside it. The topology lock
orders generation replacement and the selection transaction orders window
membership. Resource lookups read the same catalog reference without calling
back into refresh.

## Session and host evidence

- Host isolation tests bind simultaneous engines to different profile roots
  and discovery paths. They reject relative paths, saved or ambient path
  fallback and selection after teardown. A cancelled CLI startup previously
  changed the process environment. The command now supplies explicit paths.
- New regressions first reproduced a stale rebuild accepted after auth reuse,
  old metrics discovery and heartbeat updates reaching a replacement, an old
  loading timer demoting a reopened cluster, and unscoped work being admitted.
  The tests exercise the respective current-owner path as well as rejection.
- Focused engine, session, heartbeat, selection, cancellation, lifecycle and
  workspace tests passed five times under `go test -race`. This includes the
  two-cluster scenario below. The earlier single-host run also covered
  readiness, Pod retrieval, namespace creation, subscription retirement and
  reopening without a saved selection.
- A diagnostic backend run stalled in the tab-independence test. Its
  background callback could be skipped while the preceding operation still
  held the cluster slot. The test now waits for cancellable work to start and
  passed 35 race repetitions. The production skip-if-busy policy is unchanged.
- A delayed rebuild erased the replacement's first transport failure. A
  delayed queue publication also displaced a newer recovery. Regressions
  first reproduced both faults. The session now checks the issuing client and
  pending generation. The transport, queue, tab, shell and kubeconfig checks
  passed. Targeted transport, session, lifecycle and headless scenario tests
  passed another three runs under the race detector.
- The headless CLI build excludes Wails. The desktop adapter and the
  host-supplied query connection use the same multiplexer. Local pinned
  gocognit flagged only the unchanged `PreferencesService.ensureLoaded`
  function at 14 among the scanned files.

## Workspace and renderer evidence

[The Go scenario](../../backend/headless_scenario_test.go) connects the real
engine to two local Kubernetes API fixtures. Their context names match and
their kubeconfig paths differ. A namespace query on each cluster receives
its own complete answer. Closing and reopening the first cluster completes
its old watch and preserves updates on the second. A prior page's edit is
rejected after reload. The test checks the whole restored workspace revision.

[The renderer test](../../frontend/src/core/refresh/headlessScenario.test.ts)
runs that Go scenario during setup. It applies the serialized workspace
descriptor, initial results, replacements and a held result from the retired
watch through the production renderer stores and stream manager. It verifies
the reopened namespace remains selected, the visible rows stay current and
no HTTP fallback read occurs. Only Kubernetes, the native socket and desktop
services are simulated. This test does not exercise native windows.

The demand, lease startup, runtime and integrated renderer suites passed
65 cases after removing client polling and testing actual result delivery.
The typed grid, anchor, query scope, row sharing and Browse utility suites
passed 63 cases. These cover cursor stability, remount, empty first results
with auto-refresh enabled or paused, and immutable shared results. New tests
first exposed six cases of shared row or reference mutation. TypeScript and
the local complexity check passed on the changed frontend paths.

See the [integrated record](migration.md) for coverage, native window and
Kind exercise, prerelease and repository-wide evidence.
