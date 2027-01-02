# Data Freshness Contract

The single contract for when cluster data appears, refreshes, and causes
Kubernetes API work. Mechanics and transport:
[refresh-system.md](refresh-system.md). Store and governor:
[data-layer.md](data-layer.md).

## User-visible contract

1. **Paint retained data immediately.** Selecting a tab or view shows its retained
   snapshot in the same render. Never clear it or show a loading screen first.
2. **Reconcile immediately after activation.** A newly leased scope starts one
   non-manual read. While a cooled backend restarts, its saved rows still serve. What it
   cannot serve yet, such as the catalog, answers `ClusterNotReady`: warm-up, so it is
   not reported as an error and gets no retry delay, which would drop the change that
   says the cluster is back.
3. **Keep background work passive.** Only leases create demand. An open inactive
   cluster keeps its snapshots and its `namespaces` lease; nothing else reads it just
   because its tab is open.
4. **A change signal represents a committed change.** Only a declared source can
   advance a clock. The snapshot and query paths own the rows.
5. **The cluster schedules periodic reads.** Each generation shares a clock
   across observations of a selector. It rebuilds active queries as needed.
   Reconnection reopens the exact watches. Acknowledgement and application of
   a payload never trigger an additional read. Hidden or paused views do no
   passive page reads. Container logs have no snapshot.

6. **Manual means the user asked.** Only buttons and commands use manual jobs, show
   manual errors, and drive the refreshing indicator.

## Request intents

| Intent | Meaning | Runs while auto-refresh is paused? |
| --- | --- | --- |
| `startup` | First passive acquisition of a scope | No |
| `foreground` | A retained scope became visible | Yes |
| `background` | Passive upkeep | No |
| `stream-signal` | Engine delivery or a quiet page transition | No |
| `user` | Explicit user action | Yes |

- Activation reads come from the lease. `NamespaceContext` keeps a passive
  startup lease for each open, ready cluster. It also holds the visible
  cluster's lease. Restoring a window's initial cluster is passive. Readiness
  during a hidden interval cannot start a passive finite read. When visibility
  and automatic refresh return, the active leases reconcile once.
  Opening or moving a cluster into a new window marks its first page as a
  foreground visit. Opening in an empty window, switching tabs, returning
  from Global and following a namespace favorite also read namespaces,
  namespace metrics and extension discovery once the cluster is ready,
  even while paused. The layout holds one discovery lease shared by the
  sidebar and command palette.
- The backend receives committed change notifications and publishes replacement
  results. The renderer requests a different page only when its address changes.

- `refreshCluster` reads one cluster's leased scopes and accepts only `user`.

## Retention and leases

- Retained data is keyed by one `clusterId` and scope. Lifecycle and readiness may
  gate work but never remove that key or hide its rows. Closing the cluster, a view or
  kubeconfig reset, and a typed permission denial do clear it. A namespace-scope
  or permission change evicts the affected cluster's active and retained
  snapshots, validators, projected rows, cursors and filter metadata together.
  This also applies while automatic refresh is paused. After cursor owners
  release invalid pages, surviving snapshot leases get one foreground read.
  Pausing during an active first load also lets the page finish with a finite
  read. A manual refresh interrupted by a pause or hidden window also finishes
  with a finite read if the same lease still owns it. Releasing a watch cannot
  count as receiving fresh data. If automatic refresh resumes during a
  manual read, finish that read before reopening its watch.
  A readiness interruption preserves an unanswered foreground or manual read
  only for its current lease. A previously submitted manual job needs a
  fresh result on recovery, without another submission.
- An interrupted foreground read can resume once the cluster both accepts
  credentials and serves requests. A released lease leaves no deferred
  request for the next visit. The runtime drops inactive page addresses
  after cleanup, retaining settled denials until access changes.
- Startup and network failures share the finite snapshot GET retry budget.
  An exhausted read settles inline even during startup toast suppression.
  Retrying a GET never resubmits a manual job.
- Live Logs keeps lines across ordinary pauses and reconnects. A change in
  cluster access discards both retained lines and resume points. A forbidden
  stream also drops its lines. A per-container denial removes that target's
  history and resume point on both ends, leaving its peers intact. A CronJob
  stops following a Pod when it loses its Job controller. A failed lookup
  alone cannot establish that loss. Previous logs are a
  separate finite read and recheck access before publishing a replacement.
- Disabling or switching a scope keeps its last data (`preserveState: true`).
- A view across clusters holds one lease per cluster and touches only the leases
  that change.
- A `snapshot` lease watches a complete scope, including query parameters.
  There is no additional base-scope subscription for a table. The server
  observes the selector before its first read. Changes during a read cause
  one follow-up. Concurrent viewers share work and receive the current result.
- A `query` lease holds a finite read. Concurrent readers of the same page
  share the pending GET. It never reads from or publishes to the viewer's
  snapshot. An access change cancels the cluster's pending reads.

- An open background workspace is not demand for producers that only feed visible
  data.
- **Cost report:** the Cost views and the Overview card share one store and its
  reuse window. Overview reads it only once the cluster serves. Retries run only
  while a view shows it. The active cluster's report observes changes to the
  `nodes` object clock while the cluster serves and passive work is enabled.
  Observation starts before the first node read so a change during pricing
  schedules a recalculation. A known outage allows the read to proceed.
  Only priced or empty reports keep the observer after the read.
  Resuming accounts for changes missed during a pause or disconnection, even
  if observation began offline. A permission change clears the report at once.
  A hidden window waits for visibility to replace it. Automatic recalculation
  for input changes runs at most once a minute. A manual retry survives pauses
  and input changes.
  With unchanged inputs, a loaded report costs at most one node LIST per
  15 minutes, even without a price provider. A failed or unavailable report
  is read on each visit.

## Signals and source clocks

The domain contract declares which clocks can change a payload: `object`, `metric`,
`event`, `catalog`, and `attention`.

- Versions are opaque equality tokens. A replacement carries a separate
  sequence within one query identity. Never treat the source version of a
  delivered payload as a request for another read.
- Only the source that owns a payload advances its clock. Invalidation
  signals are internal to the engine except for changes-only observers.

- **Invalidate, then deliver.** `Ring` clears the domain's cache first, even with no
  subscriber. Otherwise the read it triggers can return the old page, and no later
  signal comes.
- **Only the store that changed rings,** after its mutation. A domain that joins
  another store at serve rings from that store's sink, which runs under that store's
  write lock, so a read after the ring waits for the commit. `resourcestream` rings
  nothing itself. `Ring` takes only leaf locks and never calls back into a store.
- Ring every scope the row was in before and after the change, for its domain and
  each derived one, so the window it left refreshes too.
- Only real changes ring. A row delivered again with the same `resourceVersion`
  applies silently. A relist rings each affected scope once, after its commit, and
  never delays another source's rings.
- A signal during a read latches exactly one trailing read, and a resync during a
  resync or its cooldown latches one trailing resync. Never drop them: a Helm
  upgrade rings several times within milliseconds, and only the last carries the
  final status.
- Producers schedule timers through `Bell.AfterFunc`. `Manager.Stop` is a barrier:
  nothing rings or invalidates after it returns.
- A reconnect replaces query identities and reads the current page again.
  Previously painted data can remain until the new answer arrives.

- A healthy transport does not prove that every collection supplies changes. Prove
  it with the real state owners.

## Metrics

Payload and presentation: [resource-metrics.md](resource-metrics.md).

- The poller owns the cadence and runs only for clusters with an active metric
  consumer. Client timers may mark data stale but never fetch.
- A sample rings every metric doorbell. A failed attempt rings only
  `namespace-metrics`, which owns the utilization error state.
- The active cluster leases `namespace-metrics`; inactive tabs do not. Global
  Namespaces leases it for each cluster it shows.

## Errors and readiness

- Retained data stays visible through a refresh or a passing failure, with the
  error attached. Never replace it with an empty payload.
- Retries are per scope and back off, so one scope's failures never delay another.
  A read its owner cancels records nothing. A scheduled retry survives another
  window succeeding or cancelling. The last reader releases it.
- Activation stops the cluster's streams and reads before the backend replaces
  producers. Afterwards leased reads replay with their original intent; only
  `background` reads are dropped. An export keeps its place in the page walk.
  The interrupted page and requests made during activation wait for readiness.
  Cluster removal, auth failure or changed access cancels those requests.
  The backend then returns its current state even without a transition,
  so a missed event cannot leave the tab stuck.
- A typed permission denial is settled until a manual refresh, a namespace-scope or
  permission change, or an auth recovery for that cluster. Browse and typed
  tables clear the denied answer and paging controls while keeping the
  requested address leased. Refresh Now can retry the same page and restore
  its position. A transient failure on retry follows normal recovery while
  revoked rows stay absent. A change to cluster access invalidates the address too.
- A failure notifies once per scope until it clears. Reselecting the scope does not
  notify again.
- After 45 seconds without any frame on an open resource stream, the renderer
  closes that connection and starts normal outage recovery. There is no
  timer on an acknowledged page waiting for its first result.
- During a resource stream outage, a new page, an interrupted first read and
  Refresh Now use finite reads immediately. An already displayed page waits
  one domain interval for reconnection. A prolonged outage repeats the finite
  read one interval after each completion while the page remains leased and
  active. A partial catalog retries after one second. A finite failure keeps
  retained rows visible with the error. Permission denials stay settled.
- A page too large for a stream frame uses a finite read on each sequenced
  notification. A failed read retries after one domain interval and a
  partial catalog after one second. A settled page waits for the next
  notification. The same permission and lease rules apply.

## Change checklist

### Required evidence for resource-source changes

Adding a table, or changing its source, watch, cache, or signal wiring, needs
freshness evidence even when the table looks the same:

- Trace a Kubernetes change through the real state owner, cache invalidation,
  signal, and table adapter, using production registrations. A test that connects
  its own source cannot prove production wiring.
- With the view open, a healthy stream, and a collection below any watch-promotion
  threshold, exercise create, update, and completed deletion. Rows and counts must
  change before a periodic resync, without manual refresh or navigation. Changes
  made outside the app must arrive the same way.
- Tell a requested deletion from a completed one. Exercise startup and reconnect
  races and scope isolation. Retained or unauthorized data never becomes absence.
- Show that the test fails with the connection removed.

Record which seams tests cover and which need the native app.

### Seam checks

Test at the producer/consumer seam, not per side. Commonly missed: an inactive scope
creating demand; an acknowledgement adding a read; a stream replacement touching
other clusters; activation queueing passive work; every open cluster unavailable at
once; and Cold preparation under sustained memory pressure.
