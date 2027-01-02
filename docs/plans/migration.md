# Runtime migration verification

The desktop and engine ship together. The resource stream now accepts
`WATCH` and `CANCEL`. Each mounted page receives complete
replacement results. Finite reads and manual jobs keep the same-origin
HTTP API. Container logs still use their own stream.

The saved workspace format is unchanged. An unsaved workspace checkpoint
lasts for the native window's lifetime. Reopening a saved workspace after a
restart is a separate operation. Schema 8 of the local projection cache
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

## Initial migration checks

The initial `mise exec -- wails3 task qc:prerelease` passed. That included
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

## Initial measured scope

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

## Independent review of the cutover

The review compared `8028dd46` with `bcffc024` and followed the changes
into hosting, cluster sessions, queries, resource projections and window
recovery. The following checks cover the subsequent fixes. The review removed the
unnamed selection path that could replace process-wide membership, the
ability to commit panels separately during cluster moves, two obsolete navigation getters
and the separate diagnostics store that retained retired query addresses.

| Area | Status | Evidence |
| --- | --- | --- |
| [Permission changes](../../frontend/src/core/refresh/clusterAccess.ts) | Passed | Browse and typed queries use the same access boundary. The renderer harness holds replacement replies and checks that rows, totals and facets disappear, including after denial. Paused snapshots are evicted before a new read. An unrelated cluster keeps its data. Go permission fixtures revoke one namespace's EndpointSlice access and fail a separate review while preserving readable findings. |
| [Query order and ownership](../../backend/refresh/livequery/results.go) | Passed | Controlled Go builders prove that an old caller can finish without replacing a forced result and an arriving viewer shares the rebuild. The renderer harness holds a finite response across resume and a manual failure across release and reacquisition. Socket fixtures also exercise initial rebuild failure, retired health records and input-only observation gaps. |
| [Log access](../../frontend/src/core/refresh/streaming/containerLogsStreamManager.ts) | Passed | Rendered tests use scripted Wails frames and previous-log RPC answers. They cover denial, access changes while active or paused, reloading previous logs, and preserving unrelated clusters. Buffer tests cover selective denial in a resumed snapshot and in live changes, including same-name init containers. |
| [Cluster lifetime](../../backend/cluster_sessions.go) | Passed | Race tests cover delayed auth teardown, cooldown after client replacement, shutdown with queued selection, shutdown before feed startup and window-specific membership. A local helper and test API exercise exec credentials in the headless command. |
| [Resource identity](../../backend/refresh/snapshot/pod_aggregate.go) | Passed | Pod fixtures distinguish same-name controllers in different APIs and reject recreated ReplicaSets. Registration and permission tests cover Job dependencies, optional HPA inputs and retained Attention evidence. A prior schema marker causes the incompatible Pod cache to be discarded. |
| [Workspace transactions](../../internal/panelwindow/workspace_revision.go) | Passed | Registry tests preserve the existing destination's defaults on reload. Renderer tests delay membership and fail page admission through the Wails test boundary. They verify checkpoint order and that a rejected page cannot read the descriptor. |

### Native review checks

The macOS app used the Wails MCP server. The first review run had two
administrator contexts and one restricted identity on a temporary Kind
cluster. The focused Logs run used a second temporary Kind cluster. Each
run used its own isolated home. Both used the app and Kubernetes API.

| Workflow | Status | Observed result |
| --- | --- | --- |
| Upgrade | Passed | Restarting on the profile produced during the review advanced the local projection marker from 6 to 7. The restricted identity's saved namespace and the three Pods returned. |
| Restricted access | Passed | The cluster-wide read reported insufficient permission. With only the namespace RoleBinding and the sidebar scope set to `review`, Pods showed the three allowed rows. Revoking the binding and changing the namespace scope triggered a rebuild. Browse went from seven rows to none. Restoring the grant and original scope brought all seven back. This exercised explicit scope rebuilds. Background-only revalidation is covered by tests. |
| Transfer, reload and delivery | Passed | The Deployment scaled from two Pods to three. All Pod rows named the correct owner. Moving the cluster to a new window through the tab menu and reloading kept Workloads, the Deployment and its YAML tab. Scaling back down updated both the table and YAML. The peer window retained its own view. |
| Independent consumers | Passed | The headless check observed six namespaces before a seventh was created. Both the command and the native Namespaces table received the addition. Cluster Data diagnostics showed three clusters and zero issues at inspection. |
| Selective log denial | Passed | CoreDNS logs remained visible on pause. Restricting the role to Pod metadata kept the Pod ready. Resuming showed the denial and removed the old lines. Restoring access and resuming returned the lines. A second revocation with a scope rebuild removed the history even before resume. |
| Cleanup | Passed | The app and headless command exited. Both temporary clusters and profiles were deleted. Each run added only two scratch WebKit cache directories to the recorded listings. Both were removed after each run. |

Physical cross-window dragging, window placement, OS focus and other platforms
remain outside the MCP evidence. The existing-destination merge used the
registry and renderer suites. The native menu creates a new destination.

### Review checks

Both coverage tasks passed. Whole production files affected by the review
measured 3,258/3,861 statements in Go (84.38%) and 2,436/2,624 in the
frontend (92.84%). Across the migration relative to `bcffc024`, the same
filter measured 14,384/16,923 in Go (85.00%) and 5,784/6,143 in the
frontend (94.16%). Generated code, bindings and test helpers are excluded.
Local complexity checks found no changed production function over 12.
The two higher-scoring Go functions in the scanned files were unchanged.
There was no pushed Sonar analysis of these edits.

The final `mise exec -- wails3 task qc:prerelease` passed after the native
Logs fix. This included the Go race suite, static checks, bindings,
TypeScript, Vitest, Knip and Trivy. Vitest passed 6,229 tests in 581 files.
The opt-in Logs benchmark was skipped. Biome made no changes. Trivy
reported zero high or critical vulnerabilities in the dependency manifests.

## Second independent review

The second pass started at `59ef5ac2` and included both migration commits
relative to `bcffc024`. Three new reviewers followed cluster lifetime, data
production and window state. A fourth isolated a race caught by the full
coverage suite. The integration pass traced reads from mounted
views through the multiplexer and back to the renderer.

The largest correctness risks were retained data crossing a permission
boundary and callbacks crossing a cluster generation. The source now
determines the permissions and readiness for each read. The session
that owns the source also owns the transition to ready. The other
changes remove redundant ways to publish or consume that state.

| Contract | Status | Evidence |
| --- | --- | --- |
| [Auth and client lifetime](../../backend/internal/authstate/manager.go) | Passed | Go race tests replay a delayed successful response, a retired client's rejection, overlapping probes, close and reopen, and client creation after cancellation. An engine callback reads its own workspace during notification. A reentrant retry observes recovery in commit order. The gateway rejects access before recovery and serves the Pod through the production resolver afterwards. Client responses and probe timing are controlled. |
| [Retained data](../../backend/refresh/snapshot/table_query_issues.go) | Passed | Go tests with production registrations and scripted permission reviews withdraw access after the Pod, Workloads and Nodes tables have loaded. They check rows, owner selectors, counts and restoration without a new source event. A controlled catalog check changes the Attention index after authorization to exercise concurrent publication. |
| [Workspace](../../frontend/src/core/panel-windows/workspaceCheckpoint.ts) | Passed | Registry and renderer tests exercise rejection of an opening tab, late discovery of saved tab order, Global selection, transfers into a Global peer, and missing tabs during named restore. The Wails test harness holds discovery and publication replies. The panel directory reconstructs panels on both restore and reload. |
| [Live delivery](../../backend/refresh/streammux/query.go) | Passed | The Go stream fixture retires one cluster with an undelivered result while another cluster stays live. Only completion survives for the retired query. Manual refresh renews the watch with a new ID. The duplicate in-place refresh command and its renderer path were removed. |
| [Table recovery](../../frontend/src/modules/resource-grid/queryPageRequest.ts) | Passed | The app state harness supplies backend pages. A second-page denial clears rendered content and still allows Refresh Now on that address. Browse can finish a partial manual result after pause without changing its address. A partial page followed by a final answer advances the footer once. |
| [Diagnostics](../../backend/refresh/telemetry/recorder.go) | Passed | A real Go manager and recorder count two Catalog pages on one selector and a separate Events watch, then release each. Renderer fixtures cover cluster isolation and socket totals without a domain match. Catalog and Events report change signals and active queries. |
| [Scoped fallback reads](../../backend/refresh/snapshot/cluster_overview.go) | Passed | Production registrations admit a LIST-only reader. An API fixture rejects one of three namespaces and includes an object outside the scope. Nodes and Overview retain both readable namespaces. Switching grants between siblings changes the cache key. Separate tests reject retained workload counts, warning Events and inferred Deployment usage after grant loss. |
| [Session readiness](../../backend/cluster_sessions_lifecycle.go) | Passed | A held namespace read on the old subsystem initially marked a reopened session ready. The regression and the original close-during-kubeconfig-edit test passed 100 shuffled race runs with subsystem identity checked at transition time. |

### Native checks for the second review

An isolated macOS Wails MCP build used a disposable Kind cluster, two
administrator contexts and a reader allowed in two namespaces.

- **Scoped reads passed.** Before selecting namespaces, the limited reader
  could not list them. The scoped Pods table showed four rows. After removing
  ReplicaSet permission in west and rebuilding the scope, only west showed
  direct ReplicaSet owners. East still showed the Deployment. Removing the
  west Pod grant left the two east rows and a partial-access notice. Attention
  reported the unavailable west sources. Restoring the grants and rebuilding
  brought back all four rows with Deployment owners. These were explicit
  scope rebuilds. The tests above exercise retained data and exact races.
- **Refresh passed.** Scaling a Deployment and waiting for completed Pod
  deletion updated the open table in both directions. With automatic refresh
  disabled, four rows stayed on screen until Refresh Now showed five.
  Re-enabling updates delivered the subsequent deletion. Browse went from
  eight rows to nine after an external Pod creation. It held nine during a
  paused deletion and returned to eight on Refresh Now.
- **Concurrent hosts passed.** Closing and reopening an administrator
  context left the peer on Namespaces. Both the peer and the independent
  headless command saw the eighth namespace arrive. The command exited
  after retiring its subscription.
- **Window recovery passed.** The tab menu changed tab order. Reload and
  opening the named workspace restored the order and Global selection,
  including an empty foreground cluster. Selecting the limited tab revealed
  its Workloads view and saved Deployment panel. A transfer into a second
  window on Global selected the existing Pods view there. After reload it
  still had four Pods and exactly one docked panel. The source kept its peer
  on Namespaces. The transfer used the app's bound command. Physical drag,
  OS focus, placement and other operating systems were outside the check.
- **Diagnostics passed.** Before the fix, three healthy Catalog scopes
  showed zero active sessions. The rebuilt app reported three Catalog
  watches on Browse. Switching to Events showed one discovery watch and
  one Events watch. On Pods, the next diagnostics sample showed zero
  active Events watches. Cluster Data showed zero issues at inspection.
- **Cleanup passed.** All test processes exited. The scratch cluster, profile,
  executables and two new WebKit cache directories were removed. The recorded
  kubeconfig, settings and cache directory names and Docker image inventory
  matched their initial values.

A second isolated macOS build and Kind cluster exercised direct lists with
a service account allowed to list Pods and Deployments in east, west and
outside, without watch access.

- **Direct lists passed.** With east and west configured, Overview showed
  two Pods and two Deployments. Nodes showed two Pods and initially
  reported that neither Pods nor Nodes could be read. After the readiness
  fix, the same two Pods appeared without the spurious warning. Adding
  an inaccessible third namespace kept the count and surfaced just the
  one missing Pod partition. Removing node access and selecting east alone
  left one Pod and one Deployment visible. The rebuilt app explained the
  separate permissions for direct reads and live updates.
- **Edited context passed.** After updating the scratch reader token and
  closing its tab, the workspace reported no clusters and no foreground
  ID. Reopening produced a single ready reader and the expected counts.
  Only the automated test controls the exact callback timing.
- **Cleanup passed.** The second cluster, isolated profile, binary and
  both new WebKit cache folders were removed. The same inventory check
  matched the pre-launch snapshot.

### Second review checks

A gateway fixture previously returned an untyped error. The recovery test
now uses the production resolver. The first prerelease run included the
newly added failing diagnostics case before that fix landed. The corrected
producer and card tests passed together. A coverage run concurrent with
native compilation and Go coverage exceeded the five-second timeout in
the YAML draft cluster-switch test. All 16 draft tests passed together
with the existing timeouts.

Backend coverage caught the late readiness transition described above.
A subsequent run overlapped conversion of the cooled routing test fixture
to subsystem identity. The completed fixture passed the focused race runs
and the full backend coverage rerun.

Local complexity checks found no changed production function above 12.
The four Go findings, `retryManualOperation`, `waitForFeedSync`,
`podTableQueryAdapter` and `workloadTableQueryAdapter`, were unchanged.
No remote Sonar analysis covers the local edits.

Both coverage tasks passed. Counts include whole instrumented production
files changed in the indicated range, excluding tests, generated files
and bindings.

| Scope | Go statements | Frontend statements |
| --- | --- | --- |
| Second review from `59ef5ac2` | 5,111 / 5,810 (87.97%) | 3,455 / 3,707 (93.20%) |
| Full migration from `bcffc024` | 15,607 / 18,258 (85.48%) | 6,420 / 6,814 (94.22%) |

The final `mise exec -- wails3 task qc:prerelease` passed, including the
Go race suite, bindings, static checks, TypeScript, Vitest, Knip and Trivy.
Vitest and the separate frontend coverage run each passed 6,235 tests in
581 files. The opt-in Logs benchmark was skipped. Biome made no changes.
Trivy reported no high or critical findings in the dependency manifests.

## Third independent review

Three fresh reviewers traced cluster clients, access decisions and native
workspace state. The integration review followed the query stream through
cancellation and Browse through denied-page recovery. The starting revision
was `1581c9ff`.

### Regression checks

| Contract | Result | Evidence |
| --- | --- | --- |
| A retired client cannot invalidate its replacement or restart a completed recovery | Passed | [Heartbeat tests](../../backend/cluster_runtime_heartbeat_test.go) replace the client from a health observer and finish a successful probe before a simulated 401 returns to the heartbeat. They use the real auth manager and stub the HTTP exchange and probe. |
| Rate limits reach connecting clients and diagnostics | Passed | A [local version endpoint](../../backend/cluster_clients_test.go) changes the settings during preflight. A second update reaches the same limiter while a previously returned config stays unchanged. |
| Retained data requires the current verbs at the same scope | Passed | [Review fixtures](../../backend/refresh/permissions/checker_test.go) distinguish denial, unanswered reviews and split grants. [Snapshot tests](../../backend/refresh/system/replicaset_reflector_test.go) remove WATCH from a resolved parent. [Event tests](../../backend/refresh/system/ingest_permission_test.go) track WATCH even when startup primed only LIST. |
| A cached Attention message cannot disclose an indirectly resolved parent | Passed | [Pod IP failure fixtures](../../backend/refresh/snapshot/cluster_attention_pod_ip_test.go) check that the alert always uses the Pod's direct controller. Authorized tables can still show the Deployment or CronJob. |
| Host cancellation releases an idle query | Passed | The [stream multiplexer](../../backend/refresh/streammux/handler_test.go) runs with a blocking channel transport and a counted input watch. Cancelling the context closes the connection and releases the watch without a peer message. |
| Browse retries a denied later page at its original position | Passed | The [renderer harness](../../frontend/src/modules/browse/hooks/useBrowseCatalog.test.tsx) injects a live denial and a successful manual result. It checks withdrawal of the answer and recovery on page three. |
| Capture includes the latest selection, membership and table edits | Passed | [Workspace tests](../../frontend/src/core/panel-windows/WorkspacePanelSync.test.tsx) hold a desktop write while selection, membership or page size changes. The captured cursor and view must agree. |
| Transfer settlement wins over in-flight work | Passed | [Transfer tests](../../frontend/src/core/panel-windows/ClusterTabTransferCoordinator.test.tsx) delay renderer publication and replay cancelled requests through a simulated desktop bridge. [Queue tests](../../frontend/src/core/panel-windows/publicationQueue.test.ts) hold a close retry while a newer dock placement arrives. |

### Native checks for the third review

The MCP-enabled macOS build ran with an isolated home and three contexts on
one temporary Kind server. The authentication check preceded the last change
to paired permission reviews. The later checks used a fresh build including
that change.

| Workflow | Result | Observation |
| --- | --- | --- |
| Authentication and settings | Passed | The invalid token put one tab in recovery while two stayed ready. Diagnostics for all three changed from 200 QPS and 500 burst to 111 and 222. Repairing the scratch credential returned all three to ready with valid authentication. |
| Owner visibility | Passed | With only ReplicaSet LIST, both sample Pods showed their ReplicaSet. Granting WATCH and rebuilding the scope showed the Deployment. After withdrawing WATCH and rebuilding, both showed the ReplicaSet again. |
| Split grants | Passed | Kubernetes confirmed Pod LIST only in sample and WATCH only in default. Nodes showed 2/110 and identified one unreadable namespace. The live Pods table withdrew both rows. Granting WATCH in sample and selecting that scope restored both. |
| Browse | Passed | An unmatched filter produced the empty state. Namespace Browse showed 120 matching ConfigMaps. Creating one more updated page three to 101–121 of 121. Previous returned to 51–100. |
| Named workspace and transfer | Passed | After saving and selecting the other tab, reopening restored the saved selection, Browse filter and Pods route. Paging restarted at page one. A transfer to a new window and back retained the Pods route and rows. The bridge rejected a request with a mismatched sender before the destination submitted it. |
| Cleanup | Passed | Both app runs exited successfully. The temporary cluster, profile, binary and two new cache folders were removed. The inventory matched its pre-launch snapshot. |

MCP exercised the native windows and transfer commands. It did not simulate
physical dragging, OS focus, multi-display placement or other platforms.
The deterministic tests control the exact cancellation, denial and recovery
timing. A headless host can cancel its engine context in an event callback.
Synchronous worker shutdown from inside the callback was not exercised.

### Third review checks

The first Go coverage run overlapped a rebuild of the embedded frontend
and two failing split-grant regressions. The completed build and corrected
permission checks passed the full rerun. Both coverage tasks passed.
These counts cover whole instrumented production files, excluding generated
files, bindings and tests.

| Scope | Go statements | Frontend statements |
| --- | --- | --- |
| Third review from `1581c9ff` | 1,442 / 1,699 (84.87%) | 647 / 691 (93.63%) |
| Full migration from `bcffc024` | 15,737 / 18,395 (85.55%) | 6,427 / 6,822 (94.21%) |

Local Go and TypeScript complexity checks found no changed function above 12.
GitHub reported no pull request for `rewrite`, so there was no PR Sonar
analysis to inspect.

The final `mise exec -- wails3 task qc:prerelease` passed, including bindings,
Go vet, staticcheck, the Go race suite, Biome, TypeScript, Vitest, Knip and
Trivy. Both Vitest runs passed 6,241 tests in 581 files and skipped the
opt-in Logs benchmark. Biome made no changes. Trivy reported zero high or
critical findings in the two dependency manifests.

## Follow-up on external review

The starting revision was `099349fb`. Three reviewers traced query delivery,
access and map construction, and renderer refresh behavior. The integration
review covered search paths, closing, workspace persistence and route recovery.

### Regression checks

| Workflow | Result | Evidence |
| --- | --- | --- |
| Search paths and tab membership | Passed | The [Settings harness](../../frontend/src/ui/settings/sections/KubeconfigsSection.test.tsx) reproduced a closed tab returning. [Overlapping discoveries](../../frontend/src/modules/kubernetes/config/KubeconfigContext.test.tsx) also reproduced a stale tab after removal. The [Go test](../../backend/cluster_workspace_test.go) reads two windows when discovery emits its notification. Both have already dropped the removed tab. |
| Tab close, window close and quit | Passed | [Lifecycle tests](../../frontend/src/core/panel-windows/WorkspacePanelLifecycle.test.tsx) reject tab-order edits at the desktop boundary. All three actions proceed. Unsaved panel edits and failed panel placement still block closing. Named capture and transfer require a successful flush. |
| Reload and explicit restore | Passed | [Window descriptors](../../internal/appwindow/workspace_views_test.go) distinguish a named restore from a reload. [Table tests](../../frontend/src/shared/components/tables/persistence/useGridTablePersistence.test.tsx) load different shared and window values from fake storage and exercise the real persistence hook, including defaults, changed layouts and the next user edit. |
| Recovery from a crashed route | Passed | A [throwing view](../../frontend/src/ui/errors/RouteErrorBoundary.test.tsx) exercises Go to Home. The real navigation store returns to Overview and checkpoints the recovery without resetting the peer cluster. |
| Busy or slow queries | Passed | [Watch tests](../../backend/refresh/resourcestream/watch_test.go) control source changes and initial sync, including a trailing change during a build and cooling during a read. [Finite reads](../../backend/refresh/api/server_test.go) keep their deadlines. [Internal builds](../../backend/refresh/snapshot/service_test.go) retain their operation budgets. |
| Slow or disconnected windows | Passed | A [blocked transport](../../backend/refresh/streammux/handler_test.go) covers unsent replacements, correlation and retirement. The [renderer](../../frontend/src/core/refresh/orchestrator.demand.test.ts) receives a simulated disconnect before a new view subscribes, then a fresh answer on reconnect. |
| Partial access and permission recovery | Passed | [Workloads and Network](../../backend/refresh/snapshot/permission_recovery_test.go) use controlled reviews and time. The tests check that unanswered kinds show as pending, readable data remains available and the selector retries without a new object event. A failed evaluation cannot become a cached denial. |
| Authentication after close | Passed | [Auth callback tests](../../backend/cluster_auth_event_test.go) retire or replace the issuing manager before delivering its verdict. A valid connecting manager can still report a preflight failure. |
| Browse navigation | Passed | [Page tests](../../frontend/src/modules/browse/hooks/useBrowseCatalog.test.tsx) control cursor failures, follow-up results, metadata and pause during navigation. The visible page keeps receiving changes after a failed move. Page one starts without an old anchor. [Definition navigation](../../frontend/src/modules/browse/components/BrowseView.test.tsx) still lands on the intended object. |
| Paused views | Passed | [Refresh tests](../../frontend/src/core/refresh/orchestrator.test.ts) and [typed tables](../../frontend/src/modules/resource-grid/useTypedResourceQuery.test.tsx) exercise invalidation and denial with the real refresh owner and simulated reads. [Extension discovery](../../frontend/src/core/navigation/useAvailableResourceViews.test.tsx) keeps each cluster's installed APIs across switches. |
| Map work and availability | Passed | [Graph tests](../../frontend/src/modules/object-map/ObjectMap.test.tsx) verify layout reuse. The [permission fixtures](../../backend/refresh/snapshot/permission_recovery_test.go) cover revoked ingest and catalog partitions. [Namespace](../../frontend/src/modules/namespace/components/NsViewMap.test.tsx) and [panel](../../frontend/src/modules/object-panel/components/ObjectPanel/Map/MapTab.test.tsx) tests replace the graph renderer and verify a paused first open waits for a manual read. |

Removed the unused refresh deadline exception, retry header, renderer stream
helpers, test-only auth methods and obsolete renderer batching waits. Backend
batching now has its own deterministic timing tests.

### Native checks for the follow-up

The MCP-enabled macOS app used an isolated home, three contexts on one
temporary Kind server, and two empty cert-manager API definitions. The first
run covered the changes above and exposed a misleading initial map loading
state. The second build included the fix on both map surfaces.

| Workflow | Result | Observation |
| --- | --- | --- |
| Membership and close | Passed | Opened alpha and beta, duplicated beta in a second window, closed alpha and added a search path through the desktop service. Both windows offered gamma. Alpha stayed closed. Opened gamma in each window and removed its path in Settings. Both showed only beta. Closing the peer, beta and the last window succeeded. |
| Quit after a path edit | Passed | Repeated close, add, open and remove on the second build. The Wails runtime Quit command exited with status zero. The renderer tests separately inject a refused tab-order edit. |
| Table isolation | Passed | Two windows on beta used different filters on the same namespace Browse table. Reloading the first restored its filter and left the second window's value in shared storage. Explicitly reopening a named workspace restored the saved Nodes filter and replaced a later no-match default. |
| First page | Passed | With auto-refresh paused, Browse displayed 120 matching ConfigMaps. On page two, a new object sorted ahead of the first row. Previous showed that object first and a total of 121. |
| Paused discovery and access | Passed | Cert Manager remained in Extensions across cluster switches. Narrowing the namespace scope preserved a readable YAML panel and a map with 130 objects and 11 links. Clearing the restriction repopulated Overview and Details. |
| First map while paused | Passed | On the rebuilt app both map surfaces offered the paused-state guidance. Refresh current view loaded 130 objects and 11 links in the namespace and 12 objects and 19 links in a Pod panel. |
| Cleanup | Passed | Both processes exited. Removed the disposable cluster, isolated profile, binary and new cache folders. The pre-launch inventory matched after cleanup. |

MCP used synthetic window input and desktop commands. It did not exercise
the macOS folder picker or physical menu input, OS focus, dragging, placement
or other operating systems. The deterministic tests supply exact callback
timing, a blocked writer, stream loss and failed access reviews.

The synthetic 10,000-Pod `BenchmarkObjectMapBuild` measured 88.11 ms for an
object and 91.48 ms for a namespace. It excludes API permission latency and
renderer work.

### Follow-up checks

The initial coverage run found a Browse assertion that still expected a
cursor on a return to page one. The test now verifies the actual first row
and absence of a cursor. The initial prerelease run included the two new
failing paused-map tests before the fix landed. Both focused reruns and
the final coverage tasks passed.

Coverage includes instrumented production files in each range, excluding
generated files, bindings, test utilities and tests.

| Scope | Go statements | Frontend statements |
| --- | --- | --- |
| Follow-up from `099349fb` | 3,610 / 4,110 (87.83%) | 2,627 / 2,810 (93.49%) |
| Full migration from `bcffc024` | 16,239 / 18,942 (85.73%) | 6,740 / 7,156 (94.19%) |

Local Go and TypeScript complexity checks found no changed production
function above 12. Two unchanged functions scored 14, `waitForFeedSync` and
`retryManualOperation`. GitHub reported no pull request for `rewrite`, so
there was no remote PR Sonar analysis to inspect.

The final `mise exec -- wails3 task qc:prerelease` passed. That included
bindings, vet, staticcheck, the full Go race suite, Biome, TypeScript, Vitest,
Knip and Trivy. Both the prerelease and coverage runs passed 6,259 frontend
tests in 582 files. The opt-in Logs benchmark was skipped. Biome changed no
files. Trivy found no high or critical issues in the dependency manifests.

## Deployment figures and returning to page one

This pass starts at `b374578d`. The [producer inventory](../architecture/large-data-producers.md)
and [table modes](../architecture/large-data.md#table-modes) still apply. Only
the Previous action changes the page address. Typed grids and Browse share the
rule, including the catalog pages used for custom resources. The two direct
detail readers have no Previous control. Bounded tables, query limits, sort,
filters, row identities, selection, export and actions are unchanged.

| Workflow | Status | Evidence |
| --- | --- | --- |
| Restricted Deployment figures | Passed | A [simulated access review](../../backend/refresh/snapshot/permission_recovery_test.go) denies only ReplicaSet watch. The Deployment remains visible. Before the fix its page reported complete. Now the result identifies the missing source and a Pod-only query stays clear. |
| Namespace coverage | Passed | The first backend coverage run exposed six summaries for one missing namespace. The [local API tests](../../backend/refresh/system/table_namespace_gaps_test.go) now verify a single summary with or without ReplicaSet access, plus a separate ReplicaSet gap confined to one namespace and the affected kinds. |
| Previous and live inserts | Passed | The [typed query test](../../frontend/src/modules/resource-grid/useTypedResourceQuery.test.tsx) supplies pages through the renderer harness. A simulated insert was skipped on return to page one. The corrected request has no cursor and still uses the backend cursor from page three to two. [Browse tests](../../frontend/src/modules/browse/hooks/useBrowseCatalog.test.tsx) cover live inserts and failed navigation. |
| Native Workloads | Passed | In the macOS Wails window an account with ReplicaSet list and no watch saw the running Deployment and a notice explaining the restart, CPU and memory gaps. The administrator saw no notice. Granting watch and refreshing access through a namespace scope change cleared it for the reader. This verified the notice and recovery. We did not measure live CPU or memory values. |
| Native paging | Passed | After an empty search, a filtered Pods table showed 112 results. Inserting a leading Pod while on page two kept the current first row stable. Previous showed the new row first and 113 results. A second insert on page two of Workloads returned first with 114 results. |
| Isolation and cleanup | Passed | Wails MCP drove both native builds with an isolated home and two contexts on one temporary Kind cluster. Both processes exited. The cluster, profile, binaries and new caches were removed. The original inventory matched. |
| Review and release guidance | Passed | The branch checklist follows the [resource stream protocol](../architecture/refresh-system.md#resource-stream-protocol). The previous pending notes were identical to the v2.15.2 tag. The [new notes](../release/pending.md) cover the user-facing changes since that release. |

Both coverage tasks passed on the final code. The two affected Go files
covered 300 of 330 statements (90.91%). The three frontend files covered
578 of 611 (94.60%). Across the migration from `bcffc024` the same measure
was 16,244 of 18,948 (85.73%) in Go and 6,781 of 7,197 (94.22%) in the
frontend. Local complexity checks found no changed production function above
12. The unchanged `workloadTableQueryAdapter` scored 13. There was no open
pull request for `rewrite` to check for remote Sonar results.

The final `mise exec -- wails3 task qc:prerelease` passed, including the Go
race suite, TypeScript, 6,259 frontend tests in 582 files, Knip and Trivy.
The opt-in Logs benchmark was skipped. Biome applied no edits.

## Review of recovery across windows, tables and refresh

Starting from `e83c78d5`, three fresh reviewers followed tab membership,
page navigation and resource ownership. The integration pass checked how
those paths interact with access changes, paused refresh and cleanup.

| Workflow | Result | Evidence |
| --- | --- | --- |
| Competing window updates | Passed | [Renderer tests](../../frontend/src/modules/kubernetes/config/KubeconfigContext.test.tsx) supply a rejected command with empty membership and a failed discovery alongside a successful membership read. Neither brings a closed tab back. The [search path test](../../backend/kubeconfigs_test.go) uses temporary kubeconfigs and seeded clients. Removing a path clears the removed cluster's visibility and comparison demand and preserves the peer's active cluster. |
| Matching Pods to owners | Passed | [Permission tests](../../backend/refresh/snapshot/permission_recovery_test.go) use fixture listers and simulated watch denials. Deployment and CronJob queries report an incomplete answer for the affected namespace. Direct owners, an unrelated API group and a readable namespace stay clear. |
| Numbered navigation | Passed | The [typed query harness](../../frontend/src/modules/resource-grid/useTypedResourceQuery.test.tsx) fails a jump, delivers an update to the restored page and allows a second jump. The [footer test](../../frontend/src/shared/components/tables/TablePaginationControls.test.tsx) checks the displayed page and guards against a second submission on blur. |
| Browse focus and new namespaces | Passed | [Browse](../../frontend/src/modules/browse/components/BrowseView.test.tsx) stays on page one when incoming rows push the focused object to a later page. The first full run caught a repeated request in the [Pod panel](../../frontend/src/modules/object-panel/components/ObjectPanel/Pods/PodsTab.test.tsx) with a simulated answer lacking a focus decision. That watch now waits for the decision. |
| Authentication and startup | Passed | [Demand tests](../../frontend/src/core/refresh/orchestrator.demand.test.ts) interrupt a paused YAML read and simulate both orders of authentication and lifecycle recovery. Only the second signal restarts it. Released work stays cancelled. [Transport tests](../../frontend/src/core/refresh/client.test.ts) and [refresh tests](../../frontend/src/core/refresh/orchestrator.test.ts) inject startup and network failures and check retry, cancellation and exhaustion. |
| Paused discovery and custom rows | Passed | [Discovery tests](../../frontend/src/core/navigation/useAvailableResourceViews.test.tsx) supply an incomplete catalog after a scope change and verify that retries stop after completion. [Custom tables](../../frontend/src/modules/namespace/components/NsViewCustom.test.tsx) refresh the same identities twice. [Delayed detail responses](../../frontend/src/modules/browse/hooks/useHydratedCustomCatalogRows.test.tsx) cannot restore old access. These tests replace the refresh transport and desktop bindings. |

### Native verification on macOS

Wails MCP drove isolated builds against a temporary Kind cluster. Fault
injection for failed navigation, discovery errors and interrupted startup
was confined to automated tests.

| Workflow | Result | Evidence |
| --- | --- | --- |
| Missing ReplicaSet watch | Passed | A reader with list access saw a warning in the expanded Deployment row and the panel's Pods tab. Granting watch and changing namespace scope cleared both notices and displayed the same two running Pods. |
| Live tables | Passed | Pods moved through pages 1, 2, 3 and 2. Adding a namespace and a ConfigMap left All Namespaces Browse on page two with the same leading row. The count rose from 115 to 116. Previous showed the new ConfigMap on page one. |
| Paused access changes | Passed | With a sample Argo CD custom resource, stale details disappeared after a scope change. The sidebar recovered without another action. Refresh Now restored the project and health. After another change, enabling auto-refresh also restored them. |
| Two desktop windows | Passed | Removing a search path through the desktop service cleared the last tab of one window. An initial native check found its old cluster still marked visible. In the rebuilt app both the tab and visible ID cleared. The peer retained its active cluster. Restoring the path left the window empty until explicit reopen. The tab and both windows closed and the process exited. |
| Isolation | Passed | Removed the temporary cluster, isolated home, binaries and new WebKit and cache directories. The original inventory matched after cleanup. |

Both coverage tasks passed. Across the production files changed in this
review, Go covered 773 of 877 statements (88.14%) and the frontend covered
2,042 of 2,189 (93.28%). Across the migration since `bcffc024` the figures
were 16,624 of 19,356 (85.89%) and 6,930 of 7,353 (94.25%). All changed
functions scored at most 12 in the local complexity checks. The unchanged
`podTableQueryAdapter` scored 13. There was no pull request for `rewrite`
to check for remote Sonar results.

The final `mise exec -- wails3 task qc:prerelease` passed. It included
the Go race suite, TypeScript, 6,276 frontend tests in 582 files, Knip
and Trivy. The optional Logs benchmark was skipped. Biome made no edits.

## Native regression review from `c1c49f87`

Three fresh reviewers traced page boundaries, custom resources and window
lifecycle. Wails MCP drove native macOS builds against a disposable Kind
cluster with an isolated home. Three contexts on that cluster provided an
administrator, a restricted reader and a second kubeconfig location.

| Workflow | Status | Evidence |
| --- | --- | --- |
| Editing while another window removes a folder | Passed | Before the fix, removal lost a YAML draft. Afterward, Settings explained the block, both windows kept the cluster and the editor still contained the unsaved value. Repeated with the editor undocked. Canceling the edit let removal close the panel and remove the affected tabs while retaining the unrelated cluster. |
| Concurrent Settings edits | Passed | A change through the peer's native binding updated the open Settings list. Removal used the actual Settings control. The macOS folder picker was bypassed. [Go tests](../../backend/kubeconfigs_test.go) cover interleaved folder edits. [Import tests](../../backend/data_management_import_export_test.go) simulate the dialog and a veto on the second cluster. [Renderer tests](../../frontend/src/core/panel-windows/WorkspacePanelLifecycle.test.tsx) simulate late acknowledgments. |
| Last page disappears | Passed | With 51 matching ConfigMaps, deleting the sole row on page two left Config and Browse stuck. Deleting the first row instead left a stale range. Both cases now return to a populated first page and new rows enable Next again. [Engine tests](../../backend/refresh/querypage/store_cursor_test.go) cover both cursor directions. |
| Last page moves | Passed | Inserting a new first row while viewing page three left a row out of the backward walk. In both Config and Browse the last page then showed rows 101–102 of 102. Walking backward and forward gave continuous boundaries. Deleting the insert restored the single-row last page. Another deletion restored page one. [Typed](../../frontend/src/modules/resource-grid/useTypedResourceQuery.test.tsx) and [Browse](../../frontend/src/modules/browse/hooks/useBrowseCatalog.test.tsx) tests replay keyset responses. |
| Paused custom resources | Passed | Installed an Argo CD Application CRD and 52 sample objects. Paging and returning from Pods retained project and health. Alt-clicking the last application in filtered Browse opened its second Argo CD page. A project change appeared on resume. The [hydration tests](../../frontend/src/modules/browse/hooks/useHydratedCustomCatalogRows.test.tsx) control the detail RPC and permission timing. |
| Paused cluster activation | Passed | Opening the restricted context loaded its allowed namespace without switching away and back. The [renderer harness](../../frontend/src/modules/namespace/contexts/NamespaceContext.test.tsx) delays readiness and checks that only the selected cluster reads once, with no passive stream. |
| Cleanup | Passed | The app exited. Removed the cluster, profile, binary and two new macOS cache directories. The directory and Docker image inventory matched the pre-launch snapshot. |

### Table inventory

The [view registry](../../frontend/src/shared/components/tables/persistence/gridTableViewRegistry.ts),
[producer inventory](../architecture/large-data-producers.md) and
[source adapters](../frontend/gridtable-resource-tables.md#source-adapters)
retain their existing bounds and completeness rules.

- Query Backed Static covers typed inventory and Events, catalog Browse,
  custom resources and family views. Query Backed Dynamic covers Pods,
  including related Pods, Workloads and Nodes. Both consume one page of
  25–1,000 rows per cluster and selector. The backend owns search, sort,
  filters, totals and replacements. Only a settled exact total can trigger
  position repair. The two single-object detail readers never page.
- Local Complete and Local Partial sources keep their existing owner or
  report scope. Fleet, namespace summaries, Cost, related objects and panel
  Events do not use this cursor. Local files, permissions, logs and
  diagnostics have no resource page address. Their limits and local sorting
  are unchanged.
- Selection and actions keep their existing scope and concrete object
  references. Download still walks all matching query pages independently
  of the live page, or the available local rows for bounded tables.

### Verification

Both coverage tasks passed. Across changed instrumented production files,
Go covered 2,467 of 2,847 statements (86.65%) and the frontend covered
1,218 of 1,294 (94.13%). Since `bcffc024` the figures were 17,522 of
20,321 (86.23%) and 7,094 of 7,510 (94.46%). Local checks found no changed
production function above 12. GitHub reported no pull request for
`rewrite` to check for Sonar results.

The final `mise exec -- wails3 task qc:prerelease` passed, including the
Go race suite, bindings, static analysis, TypeScript, Knip and Trivy. Biome
made no edits. Both frontend runs passed 6,287 tests in 582 files. The
opt-in Logs benchmark was skipped.

## Native follow-up from `2398b306`

Three fresh reviewers followed cursor recovery, navigation and panel
lifetimes. Native checks used Wails MCP, an isolated home and multiple
contexts on one disposable Kind cluster. Test objects included two Pods and
two ConfigMaps with identical names in different namespaces.

| Workflow | Status | Evidence |
| --- | --- | --- |
| Middle pages | Passed | In Config, inserting a leading row on page two of 120 matches skipped a row on Previous. After the fix page two ran from 050 through 099 and page three from 100 through 120. In Browse a leading deletion during pause kept the old page until Previous, then both directions covered the correct 120 rows. |
| Recovery under load | Passed | [Typed](../../frontend/src/modules/resource-grid/useTypedResourceQuery.test.tsx) and [catalog](../../frontend/src/modules/browse/hooks/useBrowseCatalog.test.tsx) tests supplied changing pages, delayed responses and failed seeks. A correction during a page turn keeps the controls busy and rolls back on failure. The handoff does not loop. |
| Startup and explicit opens | Passed | With auto-refresh off the restored window remained passive. Closing the last tab and explicitly opening a new context loaded the namespace list and exposed Argo CD under Extensions. The [namespace harness](../../frontend/src/modules/namespace/contexts/NamespaceContext.test.tsx) also checked committed frames while switching tabs with a delayed backend. |
| Hidden draft and concurrent edit | Passed | Removed a folder containing two open contexts while an unrelated tab was active. Settings refused removal and returned to the hidden draft. Saving it preserved an annotation another client added during the edit. Kubernetes confirmed the new value and the other namespace's unchanged value. |
| Logs and shell ownership | Passed | The two mailbox Pods showed distinct log lines. Three shells spanned two contexts. Removing one context stopped its two sessions. The retained shell kept its backlog, accepted a command and closed with End Session. |
| Navigation in a populated table | Passed | Alt-clicking a ConfigMap then pressing Next used to return to page one. Page two now stayed visible. While paused, a jump from Browse to Argo CD page two highlighted the target, then Alt-click and the panel's Go to Table View highlighted its sibling. Choosing one of two same-named applications in All Namespaces showed the correct namespace and project. |
| Removal during an action | Passed | Paused the test control plane during Cordon, dismissed the dialog and switched clusters. Before the fix, removal dropped the panel and the request failed. Afterward Settings reported a conflict, returned to the node and kept both affected contexts. Kubernetes confirmed the cordon on resume. Retrying removal left only the unrelated context. [Settings tests](../../frontend/src/ui/settings/sections/DataManagementSection.test.tsx) simulate an import conflict. |
| Duplicate confirmation | Passed | Reopening Restart on a Deployment after a switch re-enabled the action before the original request finished. On the final build both Restart and Cordon stayed disabled until settlement. Each restart added a single Deployment revision. Repeated both checks with the window visible after a screen lock. [Action](../../frontend/src/shared/components/kubernetes/ActionsMenu.test.tsx) and [node](../../frontend/src/shared/hooks/useNodeMaintenanceActions.lifecycle.test.tsx) tests hold the backend response and check submission counts, retry and cluster isolation. |
| Object Map fixtures | Passed | With the shared window provider installed in Storybook, the Helm and both long-chain stories rendered from fixture data. The large chains need a zoom reset to see individual objects. |
| Cleanup | Passed | The native processes exited. Removed the cluster, test profile, binary and new macOS caches. The directory and Docker image inventory matched the original. |

The [table inventory](#table-inventory) still applies. Only the typed and
catalog page owners repair cursor positions. An exact count change can
require one extra numbered read even if an insertion was after the page,
because the cursor does not carry a rank. Highlighting uses the shared
GridTable interaction layer. Selection, actions, export and local bounds
retain their existing scopes.

Both coverage tasks passed. Changed instrumented production files covered
119 of 124 Go statements (95.97%) and 1,959 of 2,060 frontend statements
(95.10%). Across the migration since `bcffc024`, Go covered 17,523 of
20,321 (86.23%) and the frontend covered 7,766 of 8,218 (94.50%).
Changed production functions scored at most 12 locally. There was no
pull request for `rewrite` to inspect for remote Sonar results.

The final `mise exec -- wails3 task qc:prerelease` passed, including the Go
race suite, bindings, static analysis, TypeScript, Knip and Trivy. Both the
frontend coverage and prerelease runs passed 6,304 tests in 582 files.
The opt-in Logs benchmark was skipped. Biome made no edits.

## Two-cluster native review from `974bf076`

Three fresh reviewers traced navigation, table state and object actions.
The macOS app ran under Wails MCP with an isolated home, up to three
workspace windows and two floating groups. Separate red and blue Kind
control planes served identical object names in `shared`, with distinct
data, replica counts, and namespace inventories. Only red had the test
Argo CD CRD. Settings used the native binding to add temporary search
paths and the rendered panel to remove them. OS drag, placement, focus
and other platforms were outside this check.

| Workflow | Status | Evidence |
| --- | --- | --- |
| Cross-window action | Passed | A second window opened red's docked Deployment, switching the first window away from blue. Before the fix its open CronJob menu still suspended blue. Afterward that menu closed. An explicit fresh Suspend changed red alone. Verified both with kubectl and resumed the CronJob. |
| Scaling | Passed | A Scale form kept the original cluster and replica count when a peer activated the other cluster. Typing zero and using Enter or Scale required confirmation. Cancel kept blue at two replicas. Confirm changed blue to zero, visible in both windows. Restored two from the peer window. |
| Pending writes and errors | Passed | Paused red during Restart. Red remained busy in the initiating window. Blue still offered Restart, served its workload and accepted Scale. The transport failure named red. A temporary authenticated loopback relay then held a successful red PATCH response past the action deadline. Kubernetes showed one new ReplicaSet on red and none on blue. While viewing blue the notification named the red test context, advised verifying the outcome and offered no Retry. |
| Refresh errors | Passed | A background red overview failure had appeared without a cluster on blue. The [overview test](../../frontend/src/modules/cluster/components/ClusterOverview.test.tsx) checks two same-named contexts using a simulated timeout. In the native app an isolated relay failed reads of a single ConfigMap on red. Both Details and YAML errors retained red's label on blue. After recovery, the two windows displayed red-17 and blue-17 for the same name. |
| Paused navigation | Passed | Open in new window on red and Move to new window on blue each loaded the right namespaces. Only red listed Argo CD. Reload stayed passive. Returning from Global and invoking a generic favorite each loaded the restored cluster. Changing tabs during activation kept blue on its own route. A red-only favorite left blue unchanged and became unavailable after the namespace read. |
| Table state and focus | Passed | A DOM observer previously caught unfiltered red rows under the restored search. After the fix it saw only the searched row. Switching from blue page two to the single red result exposed no enabled Next on red. The [typed query](../../frontend/src/modules/resource-grid/useQueryBackedResourceGridTable.test.tsx) and [Browse](../../frontend/src/modules/browse/hooks/useBrowseCatalog.test.tsx) harnesses check the first request and delayed restoration. Alt-click from All Namespaces to shared on Argo CD now highlighted the Application. |
| Panels and removal | Passed | A floating blue YAML draft blocked removal from a red window. Saving changed only blue's Deployment label. Removal then closed the blue group and shell. The red shell retained its backlog and ran another command. A peer's session link selected the existing shell. The [group test](../../frontend/src/modules/object-panel/components/ObjectPanel/ObjectPanel.groupContext.test.tsx) now checks each slot's identity because hidden content can render last. |
| Session isolation | Passed | Logs and interactive shells identified their own control planes. An empty window previously offered End on the other window's shell. After the fix it had no session controls. Reopening red restored its shell entry. Two live forwards for matching Pods used different local ports. Closing the last tab in one window hid both entries there. Reopening red and stopping its forward left blue's running. Stopped both. |
| Cleanup | Passed | All test windows and relays exited. Removed both Kind clusters, the profile, binaries and new WebKit and application cache directories. The settings, kubeconfig and cache directory inventories and Docker image inventory matched the baseline. |

Both coverage tasks passed. Changed production files covered 308 of 367 Go
statements (83.92%) and 2,481 of 2,633 frontend statements (94.23%).
Across the migration since `bcffc024`, Go covered 17,531 of 20,331
(86.23%) and the frontend covered 8,630 of 9,146 (94.36%). Local
complexity checks found no changed production function above 12. There
was no pull request for `rewrite` to inspect for remote Sonar results.

The final `mise exec -- wails3 task qc:prerelease` passed, including the
Go race suite, bindings, static analysis, TypeScript, Knip and Trivy.
Coverage and prerelease each passed 6,321 frontend tests in 582 files.
The opt-in Logs benchmark was skipped. The last Biome run made no edits.

## Workflow review from `8502d22f`

Three fresh reviewers split table behavior, resource details and operations.
A fourth workspace exercised navigation, cross-window state and lifecycle.
The macOS build used Wails MCP and a disposable profile. Two independent
Kind control planes served `shared` with identical names, 120 ConfigMaps
each, different data, replica counts and CRDs. Only red served live metrics.
Restricted contexts used service accounts on those same two clusters.

### What changed in this pass

| Failure | Owner and fix | Regression evidence |
| --- | --- | --- |
| Reset discarded an unsaved peer draft and left favorites and filters in other windows. | The [reset coordinator](../../backend/data_management_coordinator.go) checks every cluster inside one selection change. The [directory](../../internal/panelwindow/workspace_revision.go) retires old pages before [the windows](../../frontend/src/windowBootstrap.ts) clear local state. | [Owner and writer tests](../../backend/data_management_import_export_test.go), [renderer tests](../../frontend/src/ui/settings/sections/AdvancedSection.test.tsx) and the reset cases below. |
| Buffered Pod logs could reappear after a denial. | The [log stream](../../backend/refresh/containerlogsstream/pending.go) drops queued lines for the denied target and keeps peer lines and new lines after recovery. | [Delivery order](../../backend/refresh/containerlogsstream/protocol_test.go), a restricted two-target stream and a grant change. |
| A stale grant survived its first expiry check. Paused refresh could hide menu actions or keep an old answer. | [Grant revalidation](../../backend/refresh/system/permission_revalidator.go) waits for current decisions with bounded concurrency. The [permission store](../../frontend/src/core/capabilities/permissionStore.ts) distinguishes visible actions from deferred background work. | [Expiring cache](../../backend/refresh/system/permission_revalidator_test.go), [permission lifetime](../../frontend/src/core/capabilities/permissionStore.test.ts) and live changes in both directions. |
| A denied Namespace read made permitted resources unreachable. | [Scope selection](../../frontend/src/modules/namespace/constants.ts) separates a missing Namespace from a forbidden read for the sidebar, command palette and Global links. | [Sidebar](../../frontend/src/ui/layout/Sidebar.test.tsx), [Global](../../frontend/src/modules/global/components/GlobalViewNamespaces.test.tsx) and a namespaced Role. |
| Panels could retain a schema after permissions changed, hide a failed manual read or display an omitted automount value as false. | [API Resources](../../frontend/src/modules/object-panel/apiResource/ApiResourcePanel.tsx) discards stale schemas. [Object tab loading](../../frontend/src/modules/object-panel/components/ObjectPanel/hooks/useObjectTabLoading.ts) distinguishes pending and failed reads. ServiceAccount details preserve the unset value. | [Schema refresh](../../frontend/src/modules/object-panel/apiResource/ApiResourcePanel.test.tsx), [paused tabs](../../frontend/src/modules/object-panel/components/ObjectPanel/ObjectPanel.manualRefresh.test.tsx) and [RBAC details](../../frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/RBACOverview.test.tsx). |
| Clearing a filter lost unrelated layout choices. A pending save could undo a reset. Resized columns could revert. | [Table persistence](../../frontend/src/shared/components/tables/persistence/useGridTablePersistence.ts) separates filter clearing from a full reset and cancels pending writes. [Width handling](../../frontend/src/shared/components/tables/hooks/useGridTableColumnWidths.ts) keeps the final resize and restores automatic sizing on reset. | [Persistence tests](../../frontend/src/shared/components/tables/persistence/useGridTablePersistence.test.tsx), [column tests](../../frontend/src/shared/components/tables/hooks/useGridTableColumnWidths.test.tsx) and the layout cases below. |

### Navigation inventory

The [registry](../../frontend/src/core/navigation/viewRegistry.ts) supplies
39 destinations. Overview and 17 additional All Namespaces variants bring
the total to 57. The native route sweep checked selection, heading, table
or view state and visible errors. A route visit establishes reachability.
The workflow tables below record the interactions checked separately.

| Scope | Destinations | Result |
| --- | --- | --- |
| Global | Clusters, Namespaces | Passed. Both clusters appeared. The two shared rows opened the right warning events. A namespace panel kept Global selected. |
| Cluster | Overview, Attention, Best Practices, API Resources, Identities | Passed. Overview opened the HPA. Findings, schemas and identities populated. |
| Cluster | Browse, Events, Config, Namespaces, Nodes, RBAC, Storage, Custom Resources, Cert Manager, External Secrets, Karpenter | Passed. All eleven populated on red. |
| Cost | Nodes, Namespaces, Workloads, Pods | Passed. Checked unsupported and unconfigured states, then a synthetic Azure node with the public provider. All four agreed with Node Details. At full precision the hourly allocation and idle cost were $0.0063 and $0.0897, totaling $0.096. Blue remained unpriced. |
| Single and All Namespaces | Browse, Events, Workloads, Pods, Autoscaling, Config, Network, Quotas, RBAC, Storage, Custom Resources, Argo CD, Cert Manager, External Secrets, Flux, Helm, Prometheus Operator | Passed. Sixteen populated in both scopes and Helm opened empty before installing the fixture. |
| Single namespace | Map | Passed. The graph reported 138 objects and 11 links. All Namespaces omitted Map. |

### Shell, cluster and application workflows

| Workflow | Status | Evidence |
| --- | --- | --- |
| First launch and engine | Passed | Started empty, added a second kubeconfig path and opened both clusters. The standalone headless engine separately read each cluster, observed creation of a new namespace and retired its stream and engine. |
| Ignore and restore | Passed | One warning was hidden for an object, a cluster or both clusters. Restore returned it. Hiding one Best Practices check changed five findings to four and restoring it returned five. |
| Cross-cluster Diff | Passed | Matched twin-017 in both directions. Clear removed one side. Differences showed red-17 and blue-17. A live patch changed only the red side. |
| Favorites | Passed | A pinned favorite opened a closed red tab and restored twin-017. An any-cluster favorite applied twin-111 on both clusters. Reordering persisted across restart. Also saved and deleted a custom favorite. |
| Accessible namespaces | Passed | A namespaced Role could list shared resources and Events while Namespace GET and a second scope were forbidden. Invalid and duplicate names were rejected. The sidebar and picker reached the permitted resources, the warning link targeted that context and a 404 entry remained disabled until removed. |
| Credentials and search paths | Passed | Only the context with an invalid token showed a 401 and Retry Now. Global kept the others ready. Corrected credentials restored node reads. Adding a path left a closed tab closed. A floating YAML draft refused removal, then discarding it let the removal reach both windows. |
| Commands and keyboard | Passed | Cluster, namespace, object alias, view, favorite and workspace commands. Hiding and restoring the sidebar preserved search. Arrows and Enter navigated to RBAC. Zoom went from 100 to 110, 90 and back to 100 percent. |
| Settings | Passed | Opened all eight sections. Saved, matched, renamed and deleted a theme. Mode, short names, dimming, exclusive expansion, panel position, log time zone, cost and per-namespace preferences persisted across relaunch and were restored. Cancelled Factory Reset. File dialogs are listed separately below. |
| Reset refusal | Passed | A floating blue YAML draft blocked both Factory Reset and search-path removal from a red window. The initiating window explained the refusal. The draft, favorite, sessions and filters survived. The backend test simulates a panel refusal and verifies no settings, favorite or updater deletion. |
| Reset and relaunch | Passed | Discarded the draft and retried. The floating panel closed. Both windows reloaded without favorites, session data or stale layouts. Reopening both clusters showed 123 Config rows each and both Global rows. New red searches for twin-019 and twin-101 survived simultaneous reloads independently. Reset from the second window also cleared both. A process restart returned to an empty window with only the default path. Opening red returned red-77 in YAML. |
| Diagnostics and recovery | Passed | Opened K8s API, Cluster Data, Connections, Tables, Cap Checks and Permissions. Filtered, paused, resumed and cleared application logs. Checked About and all five debug overlays. A deliberate render error reached Application Error. Try Recovery brought back the window and the peer kept its filtered row. |
| Windows and panels | Passed | Opened and moved tabs through the native app. A fifth window kept the transferred cluster, filter and dock through reload. Exercised maximize and restore, both docks, floating, close refusal and dock-back. Checked different filters for the same cluster across reload. Closing on Global spared the underlying tab. A dirty peer blocked switching and quitting. Quit succeeded once clean. |
| Named workspaces | Passed | Blank names were disabled. Duplicate rename and deletion from a stale picker reported errors. Saved, renamed, deleted and replaced layouts. After restart the pair restored both windows, red’s dock and blue’s floating panel, each showing its own twin-024. Blue kept two different searches across windows. Removing a path and restoring again reported the missing context and kept the other panels. |
| Pausing and resuming | Passed | A zero background limit left foreground clusters live and marked the background context Paused. Selecting it resumed reads. A cold launch with auto-refresh off deferred passive work. The first explicit tab change loaded namespaces. Pod menus had all ten actions and panels had Logs and Shell on both clusters. |
| Transport interruption | Passed | Pausing blue’s control plane during a YAML read produced Reconnecting and a deadline error. Red served its own live YAML during the outage. After resuming the control plane and refreshing, the blue panel returned blue-58. |
| Tab retirement | Passed | Closed red, added a test folder, then confirmed the other window could find its context and red stayed closed. Removing blue’s folder retired its floating panel and both tabs, leaving one window with a single working context and the other empty. |

### Tables, catalog and refresh

The [table registry](../../frontend/src/shared/components/tables/persistence/gridTableViewRegistry.ts)
has 44 view IDs and a shared namespace filter. The route sweep covers
their host views. The exercises below pair each implementation with
representative data and failure cases. They do not assert every control
on every kind.

| Owner or interaction | Status | Native evidence |
| --- | --- | --- |
| Typed pages | Passed | Config had 123 rows. Jump, clamping, Next, Previous and sizes 25 and 50 agreed on positions. A new first object and a live label change shifted page two. Previous picked up the new first row. |
| Search and facets | Passed | Case-insensitive and empty searches, metadata opt-in, Secret only, none and all returned the expected objects. Global and All Namespaces filters stayed scoped across Browse, Config, Network, Pods and Workloads. |
| Columns and persistence | Passed | Label and annotation columns with the same key showed different values. Rename, hide, reorder and reveal survived navigation. Removing a column then opening a saved favorite kept it removed. Clearing filters kept size 25, descending sort, hidden Age and width 161. |
| Reset | Passed | Reset All Views cleared open Browse and Config layouts, returning to 50 rows and automatic widths. A subsequent filter resized Name from 97 to 93. A real table harness also raced a pending checkpoint against reset using in-memory persistence. |
| Selection and keyboard | Passed | Shift-selected five rows. Replacing a selected UID excluded its successor. Paging hid and restored the action count. Arrows, Home, End, page keys, Shift+F10, Escape, search and page shortcuts kept the expected row or page. |
| Workloads and Nodes | Passed | Expanding a Deployment showed two Pods on red and one on blue. Deployment, ReplicaSet and no-owner filters isolated their Pods. Nine Pods matched a node count of nine. Single-namespace Workloads includes standalone Pods. The aggregate view intentionally joins Pods only to listed controllers. |
| Catalog, custom and add-on views | Passed | Same-name Argo CD Applications retained distinct projects across tab switches. Only blue picked up a blue spec change. Browse Alt-click went to that project and highlighted its row. |
| Limited visibility | Passed | The limited account saw the ReplicaSet notice and missing figures, partial Config and Browse results, and a Network denial. |
| Bounded and local tables | Passed | Global, Namespaces, cost, identity bindings, Jobs, recent events, logs, file listings and RBAC tables were checked in their owning workflows. The suites cover export payloads and failed page requests with controlled transports. |

### Resource details

The kind registry, resource family declarations and panel tab registry
defined the cases. Native Details opened for all 40 built-in kinds, 22
namespaced and six cluster-scoped add-on kinds, eight Gateway API kinds
and a custom Deployment. Add-on and Gateway resources used test CRDs
without controllers. Helm used a real test release.

| Workflow | Status | Evidence |
| --- | --- | --- |
| Workloads, ownership and related objects | Passed | Deployment Pods, ReplicaSets, CronJob Jobs, HPA and Event links resolved their owners. The object map had 13 objects and 25 links. |
| Configuration and policy | Passed | Checked configuration, test secret visibility, admission, quota and limit objects. A Deployment with the same name in another API group retained its own tabs and schema. |
| Storage and networking | Passed | Followed PVC to PV and StorageClass, and HTTPRoute to Gateway, GatewayClass and Service. Checked endpoints, ingress, policy and the remaining Gateway types. |
| RBAC and subjects | Passed | Same-name User and Group opened separately. Removing grants took the User from two to one to zero while the Group stayed at two. An omitted token automount value no longer reads as No. Tests cover explicit true and false. |
| Discovery and schemas | Passed | Compared spec.replicas and spec.note through API Resources. A controlled app test withheld discovery during an access change and returned a denial. Visible and background panels dropped the old Explain schema. |
| Maps | Passed | Checked kind selection, search cycle, pin and reset, cluster scope, object links and Alt-click to the focused HTTPRoute. A restricted identity got a smaller graph with warnings. |
| Metrics | Passed | Red went from unavailable to live after installing metrics-server. All five supported panels rendered CPU and memory charts. Blue remained unavailable. |
| Helm | Passed | Verified a real upgrade from revision one to two, Manifest, Values, resource links and a removed resource. |
| Manual reads | Passed | With auto-refresh off, Events retained an explicit permission denial through a trip to readable YAML and back. Both Helm tabs loaded on demand. A rendered test controlled the responses for failed reads across six tabs. |
| Panel lifetime | Passed | Switched four times between twin-096 panels. Only the selected cluster’s data appeared. Deleting and recreating the object updated its open tab. |
| Permission expiry | Passed | Granted and revoked Events LIST and WATCH. Without manual refresh the retained tab changed from denied to readable and back at consecutive two-minute checks. The open schema discarded and reloaded its rows both times. Tests using a controlled reviewer and a real expiring cache also covered failures, concurrency and cancellation. |

### Writes, logs and sessions

The backend action catalog, family handlers, batch menus, editor and
session commands defined the cases. Writes targeted disposable objects
in blue. Kubernetes state, returned data, operation progress and reopened
sessions were used to check results.

| Workflow | Status | Evidence |
| --- | --- | --- |
| Routing and confirmation | Passed | Menu and panel links reached Details, Map, Events and the target namespace. View Pod from an Event followed by Go to Table focused the involved Pod. Cancel preserved the object. |
| Restart and rollback | Passed | Restart changed the ReplicaSet. The rollback preview isolated the change and revision one restored the original template. Batch restart rolled both eligible Deployments. |
| Scale and HPA | Passed | Nonzero scale changed replicas. Enter at zero prompted for confirmation. Cancel preserved three replicas. An HPA target offered zero and resume, and batch scale skipped it. |
| CronJob and family commands | Passed | Trigger ran a Job. Single and batch suspend and resume changed status. Argo CD refresh and hard refresh wrote the expected annotations. Flux reconcile, suspend and resume respected eligibility. |
| Delete, retry and finalization | Passed | Cancel and confirm on test resources, UID replacement during batch deletion, partial success and retry protected the replacement. Cleared blocking finalizers on a test ConfigMap and namespace. |
| YAML | Passed | Malformed input disabled Save. Cancel restored the source. A disjoint edit survived Save and UID replacement blocked it. A same-field write can still win before the live update arrives, as described in the [editing contract](../architecture/yaml-editing.md). After arrival, the editor offered draft and external versions. |
| Container logs | Passed | Checked live and previous logs, search and a namespaced reader allowed to read only one target. With two denials there were no lines. Restoring one grant cleared only its issue and delivered only its 101 lines. Go tests inject pending batches around denial and recovery to verify snapshot, delivery order and history. |
| Pod and node sessions | Passed | Executed probes in a real Pod shell and the Kind worker shell. Reopening from Sessions retained backlog. Ending the shell removed the session. Checked ephemeral debugging, node log discovery and cleanup. |
| File transfer | Passed | Checked the missing-tool error, uploads, downloads, file contents and cancellation with temporary files. |
| Forwarding | Passed | Pod, Service and Deployment forwards, invalid and occupied ports, duplicate attempts, session isolation and stop. The Service forward reconnected to a different Pod when the first disappeared. |
| Node operations | Passed | Two synthetic Node objects exercised single and batch cordon, uncordon and drain. Retried an unmanaged Pod refusal, hid and reopened progress, cancelled while a Pod was terminating and completed a retry. |

### Verification boundaries

| Check | Status | Evidence |
| --- | --- | --- |
| Window recovery | Passed | The final native reset run logged the expected draft refusal and no rejected workspace edits. A directory test verified that late writes from either prior page were rejected and both replacement pages could write. A renderer test used a simulated backend event to verify that neither page tried to republish layouts on reset. |
| Reconnect concurrency | Passed | The race detector caught a test replacing its fake runtime while the previous reconnect loop could still read it. Installed the delay before opening any cluster and limited it to the intended cluster. Both affected tests and two reset tests passed 20 consecutive runs under the race detector. |
| Data management | Passed in tests | Import and export used real temporary files with controlled open and save dialog results. Application tests exercised success, cancellation, failure and a peer blocking import. |
| macOS interactions | Blocked | The native-check workflow uses Wails MCP. It can run commands and manipulate the real app windows. It cannot establish physical drag, OS focus, native menu tracking, exact screen placement, native file picker acceptance or the system clipboard round trip. |
| Other environments | Outside this run | Linux and Windows builds, installing an update, cloud accounts and reconciliation by third-party controllers were outside the two-cluster macOS setup. |

Both coverage tasks passed. Changed production files in this pass covered
1,481 of 1,608 Go statements (92.10%) and 3,228 of 3,379 frontend statements
(95.53%). Since the merge base `bcffc024`, coverage of changed production
files measured 86.46% in Go and 94.63% in the frontend. Local complexity
checks found no scores over 12 in 36 frontend files or the touched Go
files. The highest Go score was 11. There was no open pull request for
remote Sonar verification.

The final `qc:prerelease` run passed, including Go race checks, generated
bindings, lint, type checking, Knip and the high and critical severity
scan. The frontend ran 6,344 tests across 583 files. The opt-in Logs
benchmark passed separately. The final format check made no edits.

The test app exited and both Kind clusters were deleted. After removing
the scratch app's two cache directories, the recorded file names under
the user's kubeconfig, app settings and WebKit and cache directories and
the Docker image list matched the preflight inventory. The disposable
profile, kubeconfigs, credentials and test binary were removed.

## Workflow review from `da3a4085`

Three fresh reviewers split tables and navigation, resource details,
and operations. A fourth driver covered the shell and cross-window cases.
The pass used the [navigation inventory](#navigation-inventory) and the
workflow tables above, a disposable macOS profile, Wails MCP, two Kind
clusters and up to six app windows plus a floating panel. Both clusters
had 120 identically named ConfigMaps with different values. The checks
below used the native app unless marked as controlled tests. The inventory
ran across the initial and rebuilt binaries. Each fix had a focused
retest, with the final build also covering shutdown and restoration.

### Regressions and retests

| Workflow | Status | Evidence |
| --- | --- | --- |
| Reset All Views | Passed | A resize in a second window used to save an obsolete filter again. After reset, active and inactive tables in both windows lost their filters and widths. Resizing, navigating and reloading did not restore them. Independent edits survived two simultaneous reloads. Controlled persistence tests delayed hydration and checkpoint attachment until after reset. |
| Missing namespaces | Passed | Deleting the selected namespace returned the view to the welcome screen. Pinned and generic favorites could no longer reopen it. A different account denied Namespace GET still opened the permitted Config rows. |
| Filtered failures | Passed | A saved search previously hid a denial behind an empty result. Events and Network showed the denial with a filter, including after reload. Healthy Browse and Custom searches still offered Clear. Controlled transport tests exercised full denial and retry on both catalog views. |
| Scoped Events | Passed | With one grant, only its marker appeared. A denied namespace and its Pod both showed permission errors, including with refresh off. Granting and revoking access on consecutive two-minute checks added and removed just that marker. With a third scope, revoking Event access in default removed all 15 Node events and changed the unavailable count from one to two. A simulated warm list fed both production table registrations. An unsynced store made no cluster-wide request through the fake API client. |
| Permission review load | Passed in tests | A controlled reviewer recorded concurrent API calls during warmup and expiry across 16 requirements and two namespaces. The cluster limit now applies after deduplication, including nested scope checks. |
| Diff and YAML | Passed | During credential replacement a second copy of YAML briefly reappeared after denial. The rebuilt Diff went from two matching values through loading to denial. Reopening stayed denied. After an external update and access restoration, both sides and a second window's YAML tab showed only the new value. Explain cleared and reloaded on an account change. |
| Named actions | Passed | Changing the reader's named grants disabled YAML editing and removed Logs. Restoring them enabled both. The unrestricted context for the same Pod kept both actions. Controlled RPC tests withheld replacement answers, including on background and temporarily disabled panels. |
| Scrolled logs | Passed | A forbidden target previously kept 100 old lines. Revoking one target kept only the other's lines. Revoking both cleared the display. Restoring one brought back 100 distinct messages from it alone. With refresh paused the prompt now explains how to start streaming. Enabling it delivered lines 1 through 100. |
| Quit and workspace switch | Passed | A window could reply after another vetoed, causing a false error. A registry test delivered late approval and rejection, including during a retry. Repeated with docked and floating drafts. A veto preserved all six windows, cancelling the draft allowed quit and the rebuilt process logged no stale replies. |

### Inventory replay

| Workflow | Status | Native evidence |
| --- | --- | --- |
| Startup and routes | Passed | Clean launch, added search folder, Overview, two Global views, 19 other cluster views, 18 single-namespace and 17 All Namespaces views. Checked headings, rows or view state and errors. Map appeared only for a single namespace. Helm started empty. The headless host separately observed namespace creation and shut down on each cluster. |
| Global, costs and findings | Passed | The shared namespace warning link reached blue. Ignoring and restoring changed Best Practices from seven to six to seven. Attention severity changes were reversible. All four cost views on red agreed with the synthetic node's $0.096 hourly rate including $0.0897 idle. Blue stayed unpriced. |
| Navigation and settings | Passed | Pinned favorite reopened red. An unpinned favorite restored its query on either cluster. Reordering and deletion reached peers and persisted. Exercised palette, keyboard navigation, sidebar, zoom, all eight settings sections, theme matching, rename and deletion. Display, panel dock, log time zone and per-namespace preferences survived restart. Checked six diagnostics views, five overlays, About, application log controls and renderer recovery while a peer remained usable. |
| Auth and transport | Passed | A bad token isolated a 401 to one account. Retry after correction restored reads. Zero background capacity paused the clusters while in Global. Selecting blue resumed it. With blue's API server paused, blue reported reconnecting and a read deadline while red showed red-70. Blue recovered with blue-70. A manual refresh with auto-refresh disabled picked up a changed value. |
| Workspaces | Passed | Open, move, dock on both sides, float, maximize, reload and close. Tested blank and duplicate names, stale deletion, save, rename, replace and restore. The two-window snapshot restored red-70 and blue-70. Removing blue's folder reported the missing cluster on restore. Adding it back kept blue closed until opening the six-window snapshot, which restored blue-66 and its filter. |
| Reset and relaunch | Passed | A floating draft blocked folder removal and Factory Reset from another window. Discarding allowed removal. Reset closed a floating panel, cleared session markers and favorites in both windows and restored defaults. Reopened both clusters with 122 Config rows each and two Ready Global entries. Independent red filters survived reload. Reset from the other window and relaunched with no selections or favorites. |
| Tables | Passed | Changed size 50 to 25, jumped past the last page, went back, inserted a leading row and saw page two shift. Previous reached the new first row. Checked search, metadata, facets, namespace filters, custom columns, widths, visibility, sort, favorites, keyboard and nested rows. UID replacement reduced batch selection from five to four. The two Deployments had two Pods and one Pod respectively. A node's 21 running Pods matched the nested table. |
| Catalog and visibility | Passed | The same Argo CD name had different projects. Only blue reflected its project change. Browse Alt-click focused that application. Partial Config and Browse remained usable. Missing ReplicaSet access produced a notice and unavailable Deployment figures. |
| Details and identity | Passed | Checked **69 distinct group/version/kind combinations**. The 40 registered kinds already include eight Gateway kinds. Adding 22 namespaced and six cluster add-ons and a colliding Deployment yields 69, correcting the earlier double count. The two Deployment groups kept distinct tabs, YAML and schemas. Red deletion and recreation showed missing, then the replacement. Blue kept the original. Same-name User and Group bindings changed independently. Verified omitted and explicit token automount. |
| Related views | Passed | Followed HPA, ReplicaSet, CronJob, Event, volume and HTTPRoute links. Opened StorageClass separately for the static volume fixture. Decoded synthetic Secret data. Checked a restricted graph, map filtering, canvas pin and reset, six-match wrap and Alt-click. Red metrics-server supplied charts on all five supported panels. Blue stayed unavailable. Upgraded a real Helm release, followed links, removed a linked resource and manually loaded Manifest and Values. |
| Actions and editors | Passed | Verified Pod, Event and table navigation. Tested scale with zero confirmation and cancellation, HPA eligibility, restart, rollback preview and restore, batch restart and scale, CronJob triggers, suspend and resume, Argo CD refresh and Flux actions. Verified replacement protection during batch deletion and retry, finalizer removal, malformed YAML, cancel, preserving an external field on save and blocking a replacement UID. Red kept its values after blue writes. |
| Sessions | Passed | Live and previous logs, search and invert, Pod and worker shells, session backlog, ephemeral debugging and node log discovery. Uploaded and downloaded a file with spaces and compared bytes. Cancelled a 32 MB transfer and checked missing-tool failure. Tested Pod, Service and Deployment forwards, invalid and occupied ports and target replacement. Concurrent forwards to same-name Pods returned distinct red and blue bodies. Stopping red left blue live. |
| Node operations | Passed | Synthetic nodes exercised single and batch cordon, uncordon and drain. Retried an unmanaged Pod refusal, hid and reopened progress, cancelled during termination and completed a retry. |

### Checks and limits

- Both coverage tasks passed. Changed production files covered 1,096 of
  1,260 Go statements (86.98%) and 1,776 of 1,851 frontend statements
  (95.95%). Relative to `bcffc024` the figures were 86.42% and 94.72%.
- Local complexity checks passed for 18 frontend files. The maximum score
  in the changed Go files was 10. No open branch PR was available for remote
  Sonar analysis.
- The prerelease gate passed, including Go race tests and 6,361 frontend
  tests. The opt-in log benchmark passed separately at 1,000 and 10,000
  lines. The documentation and diff checks passed.
- Native coverage is representative within each workflow. Controlled tests
  supplied delayed and failed responses, export payloads and file dialog
  results. Physical desktop drag, OS focus, native menus, exact placement,
  file picker acceptance and system clipboard round trips remain unverified.
  This run did not cover other operating systems, installing an update,
  live cloud accounts or reconciliation by add-on controllers.
- The app exited and both clusters were deleted. After removing the two
  scratch app caches, the preflight directory listings and Docker image
  inventory matched. The temporary profile and test credentials were removed.

## Native performance checks from `e1d85d70`

Three trials per build used the same macOS production build flags with
Wails MCP, isolated profiles, two windows and two single-node Kind clusters.
Each cluster had 500 seeded ConfigMaps and 12 application Pods. Each restored
session covered 30 seconds idle, 66 interactions and 16 writes per cluster.
The figures below are medians unless marked p95.

| Check | Status | Before and after |
| --- | --- | --- |
| Restore | Passed | Both clusters showed Ready in 759 then 642 ms. The first populated Config page took 1,141 then 751 ms from launch. |
| Work and responsiveness | Passed | The same actions took 6.14 then 5.63 seconds and consumed 7.17 then 6.21 CPU seconds. Cluster switch p95 fell from 79 to 71 ms. |
| Memory | Passed | Combined host and WebKit idle footprint fell from 399 to 358 MiB. Sampled peaks ranged from 620–790 MiB before and 609–614 MiB after. |
| Kubernetes traffic | Passed | The first restored minute used 2,154 then 684 requests. Both had 153 LISTs and 64 WATCHes. The interaction sequence went from 1,260 permission reviews to zero. |
| Update delivery | Passed | All 192 changes reached the intended windows. Median time from API receipt to cell update was about 167 ms on both builds. |
| Access and lifecycle | Passed | With a read-only account on red, Edit YAML, Delete, Cordon and Drain disappeared. Blue kept its Config actions. Red recovered after account restoration, including close and reopen. Controlled RPCs covered expiry, failures and late answers after closure. |
| Rendering and checks | Passed | Controlled module imports covered loading, closure and failure. Rendered table tests covered focus, cell reuse and menu targets after row recycling. Coverage was 882 of 909 statements in the five changed frontend files. All five passed the local complexity check. |

Memory samples were about 100 ms apart. Display timing used the next animation
frame and message turn after the correct DOM result. Fresh launches included
variable first-run overhead. These short local trials do not establish
long-term memory use or performance on remote clusters.

## Merge checks from `b61ec74f`

Two temporary Kind clusters ran alongside an isolated macOS app with two
native windows. These checks cover the affected paths in the
[table inventory](#table-inventory) and the following lifecycle changes.

| Workflow | Status | Evidence |
| --- | --- | --- |
| Workload identity | Passed | A recreated Deployment showed zero restarts while the previous Pod with five restarts was still present. The same name on the other cluster kept its own rows. Ingest tests cover owner UIDs and ReplicaSet chains. |
| Cursor position | Passed | With an insertion before and removal after page two, Config and Browse both moved the first row from 023 to 022 at a constant total. Previous and Next met at rows 021 and 022. |
| Access and reconnect | Passed | A restricted account saw the ReplicaSet notice. A denied Network table stayed at one failed read through reentry, socket reconnect and a refresh toggle. A real grant brought back Service and EndpointSlice rows. |
| Partial results | Passed | A separate native build forced a Deployment watch permission timeout and held the partial page while another namespace changed. With foreground delivery enabled, the live observation retried and all three Deployments appeared. A permanent test uses a controlled permission reviewer, change signal and clock. |
| Removal approvals | Passed | With one window's event delayed, reloading the page that had already approved search path removal cancelled the operation. Both windows retained their tabs. |
| Transfers and saves | Passed | A controlled transfer failure after staging a 100-row layout restored the target's 25-row layout. Stale save revisions during retry left the newer edit eligible for delivery. Transfers used the native command and renderer acknowledgements. |
| Paused refresh | Passed | Moving a tab into a window on Global and returning from Global again each issued one namespace read and one metrics read. Each new namespace appeared in the destination only. |
| Panel operations | Passed | Starting a port forward in a Pod panel gave one session on its cluster and zero on the other. The panel closed after admission settled and the Sessions menu stopped the forward. Modal tests control the completion of drain, rollback and port-forward calls. |
| Factory Reset | Passed | Both windows cleared. Writes and deletions using the previous revision failed before and after saving a fresh 100-row default. |
| Engine lifecycle | Passed | The headless command observed seven namespaces and a new namespace on each cluster. Tests hold a real profile write open to verify that shutdown waits and the next engine reads the committed selection. |
| Stderr capture | Passed | The startup test now waits for the reader to flush its last line at EOF before closing the pipe. The premature close failed the new assertion. All tests in the package passed 200 shuffled runs with the race detector. |

The transfer checks used the native command directly. They did not exercise
pointer dragging. The timeout check used a controlled foreground signal
while the diagnostic WebView was hidden. The paused tab checks ran with
both regular app windows visible.

## Regression checks from `e251e443`

The [table inventory](#table-inventory) still applies. A visible page and
an export may have identical filters, sort, cursor and limit. Only concurrent
finite reads share their answer. Two temporary Kind clusters ran in an
isolated native Wails app with up to three windows. A third context used
restricted permissions on the second cluster.

| Workflow | Status | Evidence |
| --- | --- | --- |
| Large results | Passed | A page of 500 ConfigMaps with 140 KiB annotations read over HTTP. Inserting a row changed the first name and total, and a namespace appeared on the same open stream. The peer cluster's namespace stayed separate. |
| Silent connection | Passed | A WebView probe delivered the real Pods acknowledgement, withheld subsequent frames and answered polls with 503. A Pod created during the outage appeared by 45.4 seconds. Config opened during the outage and the stream reopened after release. |
| Window admission | Passed | New Window returned a conflict during search-path removal. Reloading an approving peer canceled removal and allowed a new window. Retrying removed only the affected tabs. Factory Reset also blocked new admission and cleared all three windows in the disposable profile. |
| Tab merge | Passed | Transferring a 1,000-row descending view to a peer that already held that cluster kept the peer's 50-row ascending default through reload. The native transfer command drove this check. Pointer dragging was outside the changed path. |
| Object Events | Passed | The service account could LIST Events and could not WATCH them. The open Deployment panel displayed the controller Event and a newly created Event. |
| Owner readiness | Passed | A loopback fixture held real ReplicaSet responses. Deployment Pods reported incomplete results. Releasing the responses populated the running Pod without a manual refresh. Reflector tests also cover empty autoscaler lists. |
| Export | Passed | With a 1,000-row limit and live delivery held at 66 rows, the CSV contained the newly inserted 67th row. A failed GET produced no second save. Setting the loading flag on a real Browse result prevented a partial export. Retrying exported all 202 rows. The probe inspected the CSV at the save binding and stopped before opening a system file dialog. |
| Scheduling writes | Passed | With the first native command held before dispatch, a batch reported the duplicate as not started for both Node Uncordon and CronJob Resume. Releasing each sent one write. Kubernetes confirmed a schedulable node and an unsuspended CronJob. |
| Namespace and lazy views | Passed | A saved namespace Config view opened from Global with auto-refresh disabled. The native app loaded Config, Workloads, Pods and Browse. Local type and complexity checks cover the state pair and read-only view props. Cloud analysis covers only pushed code. |

Permanent frontend tests use the application harness with controlled RPC,
snapshot and stream responses. The Wails adapter test supplies the transport
size error. Go tests use controlled window callbacks, test API servers and
real reflectors. The native checks above exercise the integrated app.

## Regression checks from `4c8e19a3`

The macOS Wails app ran in an isolated profile with two separate Kind
clusters and up to three native windows. The [table inventory](#table-inventory)
still applies. Pod queries tied to a specific workload now check its UID before
counting or paging. Browse exports compare the entire matching set across pages.
Neither change alters the selection scope or page limit.

| Workflow | Status | Native evidence |
| --- | --- | --- |
| Live logs | Passed | One container returned 403 followed by two 503s while a peer was slow. The denial cleared the old lines for that container alone. A new line appeared after access returned. |
| Window admission | Passed | Opening windows during the last owner's close of A inherited only B. The remaining windows and process still agreed after the close completed. |
| Previous logs | Passed | With 350 lines, scrolling paused and auto-refresh off, an access change and a denied Pod read removed the old lines. Repeated denial kept them hidden and a grant restored access. |
| LIST without WATCH | Passed | An unanswered WATCH check followed by a denial left Nodes and Overview readable. The restricted cluster reached Ready and its namespace status settled. |
| Partial Event sync | Passed | A Node panel merged Events from two namespaces while one reflector failed. A later edit in that namespace appeared automatically. |
| Direct LIST freshness | Passed | A temporary Node appeared and disappeared in the restricted cluster without WATCH, metrics or a manual refresh. The other cluster was unaffected. |
| Owner replacement | Passed | Replacing a Deployment under the same name excluded its old Pod from counts and the panel. Updating the ReplicaSet owner UID restored both. Restarting with a schema 7 cache rebuilt it at schema 8 and restored both tabs. |
| Late workspace reports | Passed | Removing B's search path emptied one window and selected A in another. A delayed workspace report and stale visibility and comparison updates could not bring B back. |
| Browse export | Passed | A stable export read two pages. One matching edit caused one restart. Two edits produced four reads and one warning. Each CSV contained 10,014 unique rows. |
| Transfer during reload | Passed | Replacing either renderer invalidated the outstanding transfer. A late acknowledgement left the source tab and its new YAML draft intact. A fresh transfer closed the source window and retained both tabs in the destination. |

MCP drove the native controls and application commands. A local proxy delayed
or failed selected Kubernetes requests. The admission check used a build with
a timing barrier. Renderer probes delayed real requests, signalled an access
change and captured CSV data at the save binding before the system file dialog.
These checks cover the transfer protocol and window destruction. Physical
dragging, OS focus and the file picker were outside these checks.

Permanent tests control request timing with test API servers, window callbacks
and renderer bindings. They also cover cancellation, lease release, duplicate
denials, stale reports against an empty window and changes outside an export.

## Regression checks from `e4dd6451`

Two isolated Kind clusters each ran a Deployment called `same/twin`.
Two native macOS Wails windows showed one replica on A and two on B.
Two additional contexts on B exercised different permissions. The
[table inventory](#table-inventory) still applies. Page size, selection,
export scope and navigation controls are unchanged.

| Workflow | Status | Native evidence |
| --- | --- | --- |
| Pods from an owner link | Passed | With Deployment GET denied, the original link left Pods loading. The corrected link displayed both authorized Pods. A restored link without a UID showed the denial, including after a manual read with auto-refresh off. Granting GET and refreshing loaded both Pods. |
| Object map | Passed | An EndpointSlice with a stale Pod UID had one object and zero links. Changing only the target UID to the live Pod connected the graph with nine objects and fifteen links. |
| Save during reload | Passed | A normal save succeeded. Reloading the first window during the second geometry read rejected the save and left the saved list unchanged. Retrying succeeded. |
| Page recovery | Passed | A denied second page cleared the rows. After a leading insert, refreshing Config moved the first row from `row-0050` to `row-0049` and Previous ended at `row-0048`. Browse recovered from `row-0049` to `row-0048` after another insert. |
| Per-namespace access | Passed | Removing ConfigMap access in one namespace and only Secret WATCH in another left five authorized rows and two notices after revalidation. The restricted Helm view showed one release and a notice. Its unrestricted peer still showed both releases. |

MCP drove the native windows. A separate build paused geometry collection
and injected a denied live page at the stream producer. The Kubernetes
objects, role changes and subsequent reads were real. Permanent Go tests
control renderer callbacks, API reviews and clock expiry, including reads
from a retained store before replacement. Renderer tests supply detail and
page responses through the app harness. These checks do not exercise physical
dragging, OS focus or multi-display geometry.

## Regression checks from `98100278`

Two temporary Kind clusters ran the same named objects with different replica
counts. Wails MCP drove two macOS windows and opened a third during cleanup.
The [table inventory](#table-inventory) still applies. Typed pages and Browse
share cursor alignment. Counts and filters stay global, selection and actions
keep their original scope, and export still checks the source revision.

| Workflow | Status | Evidence |
| --- | --- | --- |
| Close and reopen | Passed | Reloading the initiator during close kept its cluster and panel. A new close removed the right tab. While shutdown waited, a new window inherited only the surviving tabs. Reopening reached Ready. |
| Overlapping tab changes | Passed | With both close replies held, a new selection stayed pending after the first reply. After the second reply and reload, only the requested tab remained. The peer retained four tabs. |
| Quit, switch and save | Passed | Replacing an approved page while a peer decided canceled both Quit and Switch. A late ready window invalidated Quit. Reloading after approval stopped Switch before handoff. Reload during geometry collection left no saved entry. Fresh attempts succeeded. |
| Authentication | Passed | A delayed failure resumed after closing and reopening the same cluster. Its replacement and the other window stayed Ready. |
| Pagination | Passed | A leading insert between a jump and its first cursor result moved the first row of page two from `row-0048` to `row-0047` on the next update. The held denial cases above also passed again in Config and Browse. |
| Recovery after a denied page | Passed | In Config and Browse a denial on Next followed by a server error left no rows. Both recovered on page two with `row-0047` through `row-0096`. |
| Live table updates | Passed | Network picked up a new Service and EndpointSlice. Helm changed from revision 1 to 2. An event about a ConfigMap appeared in the namespace and an event about a Node in Cluster Events. Namespace access changes reduced Config from 11 rows to 6 and restored 11. Concurrent relist tests check the actual rows and source versions. |
| Permission and transport recovery | Passed | During a disconnect, the first manual read showed a denial and removed the rows. The next showed a server error with no revoked data. Reconnection restored 50 rows. |
| Manual refresh during pause and resume | Passed | Pausing during a held live update delivered a changed ConfigMap through a fresh read. Starting paused and resuming during the held read let it finish before the replacement watch. |
| Container logs | Passed | A forbidden follower lost its line. The authorized retry displayed that same line again. Changing a running Pod's owner while retaining its job label retired the CronJob follower. Only the replacement Pod remained. |
| Cost | Passed | Recalculation finished while paused through a pending price and a node update. A report calculated offline refreshed after reconnect. A permission event while minimized cleared the old report and made no pricing call until the window returned. |
| Empty Cost report | Passed | A diagnostic build supplied an empty node list and held incoming change signals. Two explicit reads shared one watch and produced no extra calculation in 66 seconds. Permanent tests cover the 15-minute interval, node changes and reconnects. |
| Service endpoint counts | Passed | Twelve changes to a real EndpointSlice produced twelve changes in the Network view. No mismatched Service count appeared in 174 samples. A Go test holds the writer between the two updates. |
| Refused close | Passed | Delaying one tab's refusal until its peer closed left the survivor selected and Ready. |
| Folder removal | Passed | After a folder removal confirmed zero tabs, an earlier activation returned two. Failed discovery left no tabs. With discovery available, a failed open also restored no tabs. A successful retry opened just the requested cluster. |
| Favorites | Passed | On B, where `pager` was absent, the command palette offered only the pinned A favorite. It opened A's Config view. There the same search also offered the generic favorite. |
| Interrupted page switch | Passed | With Next waiting on an answer, an authentication failure and a pause interrupted the watch. The recovery event loaded the requested page through one finite Config read while still paused. |
| Concurrent pages | Passed | Two windows watched different pages of the same 64 Pods. After three deletions both counted 61. The last name on page one was `fixed-051` and the first on page two was `fixed-052`. A race-detector test checks that a partial result cannot change the first request's filter metadata. |
| Last page removed | Passed | Deleting two ConfigMaps while both windows were on page three left the rows and totals in place during a delayed restart. Browse returned to page one of 100 objects and Config to page one of 99. |
| Delayed optional permissions | Passed | With both optional reviews held, Workloads showed a ready Deployment and a pending ReplicaSet notice after five seconds. The notice cleared after the reviews resumed. A race test also verifies that delayed readers reuse the same completed permission check. |
| YAML recovery | Passed | With auto-refresh paused, a ConfigMap changed on the cluster. The job succeeded and its fresh read returned `ClusterNotReady`. The editor showed the new annotation after recovery. The backend received one job and two fresh reads. |
| Successful first login probe | Passed | Before the fix, Config stayed denied after the first successful probe. The same interruption now restores 50 of 235 rows with auto-refresh on or off. While paused, opening another namespace during the interruption loaded 50 of 55 rows when the routes returned. The peer window stayed on B. |
| Initial Cost calculation | Passed | A node changed after the first node read and before pricing finished. In two runs, Overview showed the initial test rate of $2 per hour and then $3 per hour one minute after the first calculation finished. The other window stayed on B. |
| Global to Browse | Passed | Both builds restored B with auto-refresh off. A generic favorite opened 50 rows in each. After the fix the sidebar also showed B's namespaces, and the backend received the namespace, metric and discovery reads. |
| Namespace startup | Passed | With both automatic startup reads forced to time out, watched namespace pages moved both clusters to Ready. On a paused restart, A had no reader. Its automatic read retried every ten seconds and settled after the failure was lifted. Global showed both clusters Ready. |

Separate test builds delayed callbacks and supplied controlled transport,
permission, auth and pricing responses. Node and object changes, native
window lifetimes and Kubernetes log reads used the running app and clusters.
Early checks while the screen was locked supplied visibility events in the
native webview. Later checks used visible windows and actual minimization.
The permanent tests control the exact ordering of callbacks and relist writes.
