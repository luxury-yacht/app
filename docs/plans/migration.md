# Runtime migration verification

The desktop and engine ship together. The resource stream now accepts
`WATCH`, `REFRESH` and `CANCEL`. Each mounted page receives complete
replacement results. Finite reads and manual jobs keep the same-origin
HTTP API. Container logs still use their own stream.

The saved workspace format is unchanged. An unsaved workspace checkpoint
lasts for the native window's lifetime. Reopening a saved workspace after a
restart is a separate operation. Schema 6 of the local projection cache
requires one fresh Kubernetes LIST when the previous spill is incompatible.

## Acceptance

| Area | Status | Evidence |
| --- | --- | --- |
| Cluster ownership | Passed | [Session checks](engine.md) cover late client installation, transport recovery, command admission, independent tabs and selection retirement. Repeated race tests exercise both stale and current owners. |
| Independent engine | Passed | Simultaneous hosts use separate profile and discovery paths. The Wails-free command selected an explicit Kind context, watched namespaces, observed creation and retired its engine. The native running app received the same change. |
| Query lifetime | Passed | Virtual-time Go tests cover changes during a read, cancellation, retries, overflow, manual refresh and generation retirement. A failing regression showed that ordinary activity retried a denied page. It now stays settled until an explicit refresh or a new access generation. Invalid typed scopes are rejected before routing. |
| Page delivery | Passed | The React harness replaces Wails and the snapshot server. It covers acknowledgement without a redundant read, cursor and anchor stability, pause, reconnect, two observers sharing a page, and final release. Browse and typed tables receive replacements independently of base-scope readers. |
| Typed observations and relationships | Passed | [Fact checks](facts.md) cover ownership changes, joins, partial permission, relist and spill. Native EndpointSlice readiness changes updated both the slice and its Service summary in both directions. The workload and autoscaler relationship is verified in automated tests. |
| Workspace | Passed | [Directory and renderer checks](workspace.md) cover stale writers, pending table changes during save and transfer, saved state restoration, and ordering. The native reload check below exercised two contexts and a panel. |
| Integrated headless scenario | Passed | [Go and renderer scenario](engine.md#workspace-and-renderer-evidence) uses two local Kubernetes API fixtures and an in-memory connection. A real engine produces serialized frames and the production renderer applies them. A delayed result cannot overwrite a reopened cluster's page. |

## Native acceptance

The macOS Wails MCP build ran under an isolated home. Both contexts pointed
to one disposable Kind cluster. Checks used the native windows and Kubernetes
API, independent of the renderer test harness.

| Workflow | Status | Observed result |
| --- | --- | --- |
| Empty, populated, missing and restored | Passed | Network started empty. A new Service and EndpointSlice appeared. Deletion emptied the table and the YAML panel showed the missing-object state. Recreating the Service on port 9090 replaced the old 8080 value in both views. |
| Panel transfer and reload | Passed | A Deployment label change appeared in YAML. Floating the panel created a second window. Reloading that window preserved the object and YAML tab. Docking back removed the second window. |
| Window recovery | Passed | Reloading on Global restored both tabs. Returning to one context showed Nodes. The other showed Workloads in the selected namespace, the descending Name sort and the docked YAML panel with current content. |
| Unsaved edit and retirement | Passed | A live label update left an unsaved edit intact. The draft blocked cluster close. Cancelling it revealed the newer label. Closing and reopening the context preserved the peer's Nodes view and left no retired panel. |
| Cleanup | Passed | The native process and headless command exited successfully. The temporary Kind cluster, isolated profile and two scratch WebKit cache directories were removed. No other cluster was used. |

MCP uses synthetic input. These checks do not establish physical dragging,
OS focus behavior, multi-display placement or behavior on other platforms.
The two independent Kubernetes API fixtures cover cross-cluster isolation.
The native run did not use two independent Kubernetes servers.

## Integrated checks

The final `mise exec -- wails3 task qc:prerelease` passed. That included
generated bindings, Go vet, staticcheck, the full Go race suite, Biome,
error-reporting checks, TypeScript, Vitest, Knip and Trivy. Vitest passed
6,212 tests in 581 files. The opt-in Logs benchmark was skipped. Trivy
reported zero high or critical vulnerability findings for the dependency
manifests. The gate applied no Biome changes.

The earlier formatting finding was a blank line left in the Go configuration
after removing replay buffers. Earlier frontend coverage failures included
timeouts under concurrent load and a Go fixture compiling during adapter
removal. The full coverage rerun and the subsequent prerelease run passed.
The removed protocol and timer tests covered contracts that no longer exist.
The replacement suites exercise complete results, stale identities, cancellation,
access changes, shared pages and recovery. The changed-file coverage sample
expanded during the migration, so the percentages below cannot isolate the
effect of removing those suites.

## Measured scope

Both repository coverage tasks passed. The counts include instrumented
production files changed or added in the checkout, excluding generated files,
bindings and test utilities. Each count covers whole files.

| Area | Covered statements | Coverage |
| --- | ---: | ---: |
| Go | 13,727 / 16,173 | 84.88% |
| Go session ownership | 386 / 397 | 97.23% |
| Go live queries | 180 / 207 | 86.96% |
| Go ingest | 972 / 1,173 | 82.86% |
| Headless check command | 79 / 95 | 83.16% |
| Frontend | 5,292 / 5,643 | 93.78% |
| Frontend refresh | 2,191 / 2,344 | 93.47% |
| Frontend navigation | 83 / 86 | 96.51% |
| Frontend panel windows | 705 / 752 | 93.75% |

Local gocognit and Biome checks found no changed production function
above 12. The findings in the file scans were compared against HEAD and
were unchanged. No pushed revision was analyzed by Sonar.
